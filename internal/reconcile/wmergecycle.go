package reconcile

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The workspace's merge phase (design, step 10, sub-step 10b): every path
// whose heads two machines made apart is merged by its type (wmerge.go),
// the merge and the copies it gives published as versions this machine
// made, not as what its disk holds, then written as any head is.

// mergedFile is a merge's content, on no disk of the root: kept in a temp
// file of the state's folder until the cycle stores its blob and writes it.
type mergedFile struct {
	path string
	size int64
	sum  [sha256.Size]byte
}

// mergeDone is what a merge tells, once it is published: its path, its
// version, whether conflicts were left between markers, the copies it made
// and its note.
type mergeDone struct {
	path, id  string
	conflicts bool
	// kept is a path that kept one content whole, the others beside it as
	// conflict copies: not merged (design, step 13d).
	kept bool
	// copies are the conflict copies made, copyIDs their versions.
	copies, copyIDs []string
	note            string
}

// mergeAll merges every path with more than one head that this machine
// may merge (none frozen, held, gone whole or of two names here) and
// publishes the merges with their copies. They go into the graph and the
// log without moving Local, which says what the disk holds: found by the
// independent review of step 10's design, a merge published as the disk's
// was never written, and the next cycle undid it.
//
// A cycle past its deadline merges no more, publishes what it merged, and
// is cut: the next goes on with the paths left. Found by the independent
// review of step 10b: what was merged before the deadline was dropped by a
// publish that refused to start past it, and every cycle merged the same
// first paths again.
func (c *wrun) mergeAll(ctx context.Context) error {
	s := c.s
	// What a cycle stopped mid-merge left: one cycle runs at a time.
	_ = os.RemoveAll(filepath.Join(s.m.State, "merges"))
	guarded := s.guarded()
	// A path let through that needs no merge now (merged elsewhere, or
	// resolved) is let no more.
	s.state.CopiesLet = slices.DeleteFunc(s.state.CopiesLet, func(p string) bool { return len(s.graph.Heads(p)) < 2 })
	c.copiesOf = map[string]int{}
	for _, cp := range s.copies() {
		c.copiesOf[cp.Of]++
	}
	var groups [][]Version
	var done []mergeDone
	cut := false
	for _, path := range s.graph.Paths() {
		heads := s.graph.Heads(path)
		if len(heads) < 2 || !c.mergeable(path) {
			continue
		}
		if c.late() {
			cut = true
			break
		}
		group, d, err := c.mergePath(ctx, path, heads)
		if err != nil {
			return err
		}
		if group != nil {
			groups, done = append(groups, group), append(done, d)
		}
	}
	// The cap per cycle, and what it decided saved before anything is
	// published on it (wcopies.go).
	groups, done = c.capCopies(groups, done, !cut)
	if s.guarded() != guarded {
		if err := s.save(); err != nil {
			return err
		}
	}
	if len(groups) > 0 {
		// The root's marker again, before this publish as before the other
		// (found by the review of the design).
		if err := c.rootStill(); err != nil {
			return err
		}
		c.groups, c.merging = groups, true
		err := c.publish(ctx)
		c.merging = false
		// The merges published before a stop are said: found by the
		// independent review of step 12a, they were not.
		if err == nil || errors.Is(err, errCut) {
			c.tell(done)
		}
		if err != nil {
			return err
		}
	}
	if cut {
		return errCut
	}
	return nil
}

// tell reports the merges of done that were published: found by the
// independent review of step 10b, merges a publish dropped (a blob not
// stored) were reported as made.
func (c *wrun) tell(done []mergeDone) {
	for _, d := range done {
		if _, ok := c.s.graph.Version(d.id); !ok {
			continue
		}
		// A path kept whole is said as such, not as merged; its note, if
		// it says no more than the list does, is not said again (design,
		// step 13d).
		if d.kept {
			c.r.Kept = append(c.r.Kept, d.path)
		} else {
			c.r.Merged = append(c.r.Merged, d.path)
		}
		c.s.state.CopiesLet = slices.DeleteFunc(c.s.state.CopiesLet, func(p string) bool { return p == d.path })
		if d.conflicts {
			c.r.Conflicts = append(c.r.Conflicts, d.path)
		}
		c.r.Copies = append(c.r.Copies, d.copies...)
		for i, p := range d.copies {
			c.copyIDs[p] = d.copyIDs[i]
		}
		if d.note != "" && (!d.kept || d.note != noteWhole && d.note != noteWholeMany) {
			c.r.Notes = append(c.r.Notes, d.path+": "+d.note)
		}
	}
}

// mergeable tells whether this machine may merge path: none of its reasons
// to leave it as it is holds.
func (c *wrun) mergeable(path string) bool {
	_, frozen := c.frozen[path]
	_, hold := c.hold[path]
	return !frozen && !hold
}

// mergePath merges the heads of path and returns the merge with the copies
// it makes, as one group, and what it tells once published: no group when
// the path is left as it is, said.
func (c *wrun) mergePath(ctx context.Context, path string, heads []string) ([]Version, mergeDone, error) {
	s := c.s
	got := map[string][]byte{} // the contents read, by name: each once
	read := func(side *wside) error {
		if b, ok := got[side.Content]; ok {
			side.Bytes = b
			return nil
		}
		b, err := c.bytesOf(ctx, path, side.Content)
		if err != nil {
			return err
		}
		got[side.Content], side.Bytes = b, b
		return nil
	}
	m, err := c.foldHeads(path, kindFor(s.m.Class, path), heads, read)
	if err != nil {
		if !mergeReadFailed(err) {
			return nil, mergeDone{}, err
		}
		// Not arrived, or damaged: another machine that can read it merges
		// it; a whole merge here would be another (found by the review of
		// the design).
		c.freeze(path, "its versions made apart cannot be read to merge now: "+err.Error())
		return nil, mergeDone{}, nil
	}
	v := Version{Path: path, Parents: slices.Sorted(slices.Values(heads))}
	switch {
	case m.Delete:
	case m.Lines:
		f, err := c.keepMerged(m.Keep.Bytes)
		if err != nil {
			return nil, mergeDone{}, err
		}
		v.Content, v.Size, v.Zone = s.contentName(f.sum), f.size, m.Keep.Zone
		// A content of its own: the time it is made, so tools that trust
		// a file's time see it changed (found by the review of the design).
		v.Time = time.Now().UnixNano()
		c.mergedFiles[v.Content] = f
	default:
		v.Content, v.Size, v.Zone, v.Time = m.Keep.Content, m.Keep.Size, m.Keep.Zone, m.Keep.Time
	}
	group := []Version{v}
	d := mergeDone{path: path, id: s.graph.ID(v), conflicts: m.Conflicts > 0, note: m.Note}
	for _, cp := range m.Copies {
		copyPath := workspace.CopyName(path, cp.Content)
		copyVersion, made, refused := c.copyAt(copyPath, cp)
		if refused != "" {
			c.freeze(path, refused)
			return nil, mergeDone{}, nil
		}
		if made {
			group = append(group, copyVersion)
			d.copies = append(d.copies, copyPath)
			d.copyIDs = append(d.copyIDs, s.graph.ID(copyVersion))
		}
	}
	// The cap per file: a merge that would take its path past maxCopies
	// copies is not made (design, step 10, decision 8; found by the
	// independent review of step 10c, a merge of three heads took a path of
	// four copies to six). Markers are not capped.
	if n := c.copiesOf[path]; len(d.copies) > 0 && n+len(d.copies) > maxCopies {
		c.freeze(path, fmt.Sprintf("%d conflict copies of it wait: resolve them first", n))
		return nil, mergeDone{}, nil
	}
	// Kept whole by the decision, whether its copies are made now or were
	// there (found by the independent review of step 13d: a copy already
	// a head made the path "merged").
	d.kept = !m.Lines && len(m.Copies) > 0
	return group, d, nil
}

// foldHeads merges versions ids of path: folded in the order of their
// contents' names, each step over the best common ancestor of the versions
// folded so far and the next (baseOf), a content that gives way in a whole
// decision judged against its own with the others (design, step 10, as
// revised after the independent review of step 10b: one base for every
// head, the ancestor of them all, lost an edit two heads made over a newer
// one, a line changed back taken as unchanged).
func (c *wrun) foldHeads(path string, kind mergeKind, ids []string, read func(*wside) error) (wmerged, error) {
	g := c.s.graph
	sides := make([]wside, len(ids))
	for i, id := range ids {
		v, _ := g.Version(id)
		sides[i] = wside{ID: id, Content: v.Content, Time: v.Time, Zone: v.Zone, Size: v.Size}
	}
	baseOf := func(set []wside, next wside) (*wside, error) {
		of := make([]string, len(set))
		for i, s := range set {
			of[i] = s.ID
		}
		return c.baseOf(path, kind, g.BestCommon(of, []string{next.ID}), read)
	}
	return foldOver(path, kind, sides, baseOf, read)
}

// baseOf returns the base a merge goes over whose best common ancestors are
// best: none for none or a deletion (design, revision item 4); the one;
// or, after a criss-cross, their merge, as git's recursive strategy makes
// it, when it is one content (item 3).
func (c *wrun) baseOf(path string, kind mergeKind, best []string, read func(*wside) error) (*wside, error) {
	s := c.s
	var sides []wside
	for _, id := range best {
		v, _ := s.graph.Version(id)
		if v.Content == "" {
			return nil, nil
		}
		sides = append(sides, wside{ID: id, Content: v.Content, Time: v.Time, Zone: v.Zone, Size: v.Size})
	}
	switch len(sides) {
	case 0:
		return nil, nil
	case 1:
		return &sides[0], nil
	}
	m, err := c.foldHeads(path, kind, best, read)
	switch {
	case err != nil:
		return nil, err
	case m.Delete || len(m.Copies) > 0 || m.Conflicts > 0:
		return nil, nil
	case m.Lines:
		sum := sha256.Sum256(m.Keep.Bytes)
		return &wside{Content: s.contentName(sum), Size: int64(len(m.Keep.Bytes)), Bytes: m.Keep.Bytes}, nil
	}
	return &m.Keep, nil
}

// copyAt returns the version that puts content cp at copyPath, a conflict
// copy: made is false when a head there holds it already. refused says why
// the copy is not made, and the path stays as it is: a name no machine can
// hold, one the rules here would hold (found by the independent review of
// step 10's design: a copy of .env.example was a secret's name), or one
// that holds another content.
func (c *wrun) copyAt(copyPath string, cp wside) (v Version, made bool, refused string) {
	s := c.s
	if err := workspace.CheckPath(copyPath); err != nil {
		return Version{}, false, "its conflict copy cannot be named: " + err.Error()
	}
	if why := c.rules.Path(copyPath); why != workspace.Kept {
		return Version{}, false, fmt.Sprintf("its conflict copy %s would be held here as %s: left as it is", copyPath, why)
	}
	heads := s.graph.Heads(copyPath)
	for _, h := range heads {
		hv, _ := s.graph.Version(h)
		switch {
		case hv.Content == cp.Content:
			return Version{}, false, ""
		case hv.Content != "":
			return Version{}, false, "its conflict copy's name " + copyPath + " holds another content: left as it is"
		}
	}
	return Version{Path: copyPath, Parents: heads, Content: cp.Content, Size: cp.Size, Zone: cp.Zone, Time: cp.Time}, true, ""
}

// bytesOf returns the bytes of content, a content some version of path
// holds: read from the file here when it holds it, else fetched; checked
// to be that content either way.
func (c *wrun) bytesOf(ctx context.Context, path, content string) ([]byte, error) {
	s := c.s
	var v Version
	found := false
	for _, id := range s.graph.byPath[path] {
		if cand := s.graph.versions[id]; cand.Content == content {
			v, found = cand, true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("%w: no version of %s holds that content", errBlobUnread, path)
	}
	if f, on := c.disk[path]; on {
		if sum, err := hexSum(f.Hash); err == nil && s.contentName(sum) == content {
			data, err := readLimit(filepath.Join(c.p.Root, filepath.FromSlash(f.Path)), mergeLimit)
			if err == nil && s.contentName(sha256.Sum256(data)) == content {
				return data, nil
			}
		}
	}
	hard, end := c.hardContext(ctx)
	defer end()
	rc, _, err := s.openBlob(hard, v.Blob, mergeLimit)
	err = asUntried(hard, err)
	c.answered(err)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, mergeLimit+1))
	if err != nil {
		return nil, err
	}
	if s.contentName(sha256.Sum256(data)) != content {
		return nil, errNotItsContent
	}
	return data, nil
}

// mergeReadFailed tells whether err, met reading a merge's content, leaves
// the path as it is this cycle rather than stopping it: a content not
// arrived, damaged, too large, or not the one its version names.
func mergeReadFailed(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, errBlobUnread) || errors.Is(err, remote.ErrTooLarge) ||
		errors.Is(err, errNotItsContent) || unanswered(err)
}

// readLimit reads the file at full, at most limit bytes.
func readLimit(full string, limit int64) ([]byte, error) {
	f, err := os.Open(full) //nolint:gosec // a file of the root the scan listed
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = errors.New("it is larger than a merge takes")
	}
	return data, err
}

// keepMerged writes a merge's bytes to a temp file of the state's folder,
// where storeAll reads them to store their blob, and the writer to write
// them here.
func (c *wrun) keepMerged(data []byte) (mergedFile, error) {
	dir := filepath.Join(c.s.m.State, "merges")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return mergedFile{}, fmt.Errorf("reconcile: %w", err)
	}
	f, err := os.CreateTemp(dir, "merge-*")
	if err != nil {
		return mergedFile{}, fmt.Errorf("reconcile: %w", err)
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return mergedFile{}, fmt.Errorf("reconcile: %w", err)
	}
	return mergedFile{path: f.Name(), size: int64(len(data)), sum: sha256.Sum256(data)}, nil
}

// dropMerged removes the temp files of this cycle's merges.
func (c *wrun) dropMerged() {
	for _, f := range c.mergedFiles {
		_ = os.Remove(f.path)
	}
}
