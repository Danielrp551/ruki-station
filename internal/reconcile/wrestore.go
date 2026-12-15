package reconcile

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/seal"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Versions and restore (design, step 11, sub-step 11c, revision R8 and R9):
// the remote keeps every version, and a person brings any back, one path
// at a time, or every file the caps held, or every file deleted below a
// folder.

// shortLen is how much of an id or a content's name is shown: as conflict
// copies are named (workspace.CopyName).
const shortLen = 8

func shortName(id string) string {
	if len(id) > shortLen {
		return id[:shortLen]
	}
	return id
}

// VersionInfo is a version of a workspace path, as `workspace versions`
// shows it.
type VersionInfo struct {
	// ID and Content are the first characters of the version's id and of
	// its content's name; Parents, of its parents' ids.
	ID, Content string
	Parents     []string
	// Kind is new, edit, made again, merge, conflict copy or deletion.
	Kind string
	// Machine published it, in its change Change; "" where not known.
	Machine string
	Change  uint64
	// Size and Time are the content's size and the time its version gives
	// the file (the machine's that made it).
	Size, Time int64
	// Here marks this machine's version of the path; Head, a version none
	// descends from; Restorable, one whose content can be had and written
	// here.
	Here, Head, Restorable bool
}

// PathVersions is what this machine knows of a path's versions.
type PathVersions struct {
	// Path is the path as the group names it.
	Path string
	// Versions are in the graph's order, a version before those it
	// descends from, ties newest first.
	Versions []VersionInfo
	// Copies are the path's conflict copies.
	Copies []CopyStatus
	// Deleted are the paths below it, as a folder, whose versions end in
	// deletions: what `workspace restore --deleted` brings back.
	Deleted []string
}

// Versions returns what the machine of id knows of path's versions, path
// named by its fold, from its state in the folder state read without the
// lock, as status is.
func Versions(id *identity.Identity, state, path string, blobLimit int64) (PathVersions, error) {
	s, err := readSession(id, state)
	if err != nil {
		return PathVersions{}, err
	}
	return s.versionsOf(path, blobLimit), nil
}

// readSession returns a session over a workspace machine's state, read
// without the lock, with no remote.
func readSession(id *identity.Identity, state string) (*session, error) {
	m := Machine{Remote: noRemote{}, Identity: id, State: state}
	store, st, err := readStore(state, id.Machine)
	if err != nil {
		return nil, err
	}
	// The class is the store's own, as every class's versions have ids of
	// their own.
	m.Class = st.Class
	key, err := seal.Unwrap(st.Wrap, id.Age)
	if err != nil {
		return nil, fmt.Errorf("reconcile: the epoch key in this machine's state does not open with its identity: %w", err)
	}
	g, err := store.graph(st.Class)
	if err != nil {
		return nil, err
	}
	return &session{m: m, state: st, key: key, graph: g, store: store}, nil
}

// pathNamed returns the path the group knows as p: p itself, else the one
// of p's fold (found by the independent review of step 11c: by fold alone,
// of two names of one fold the first was always taken).
func (s *session) pathNamed(p string) string {
	if _, ok := s.graph.byPath[p]; ok {
		return p
	}
	fold := workspace.Fold(p)
	for _, name := range s.graph.Paths() {
		if workspace.Fold(name) == fold {
			return name
		}
	}
	return ""
}

func (s *session) versionsOf(p string, blobLimit int64) PathVersions {
	g := s.graph
	out := PathVersions{Path: p}
	if name := s.pathNamed(p); name != "" {
		out.Path = name
		ids := slices.Clone(g.byPath[name])
		depth := map[string]int{}
		for _, id := range ids {
			depth[id] = len(g.ancestors(id))
		}
		slices.SortFunc(ids, func(a, b string) int {
			return cmp.Or(cmp.Compare(depth[b], depth[a]), cmp.Compare(g.versions[b].Time, g.versions[a].Time), strings.Compare(a, b))
		})
		heads := g.Heads(name)
		for _, id := range ids {
			v := g.versions[id]
			info := VersionInfo{ID: shortName(id), Content: shortName(v.Content), Kind: s.kindOfVersion(v), Size: v.Size, Time: v.Time,
				Here: s.state.Local[name] == id, Head: slices.Contains(heads, id),
				Restorable: v.Content != "" && v.Blob != "" && v.Size <= blobLimit}
			for _, parent := range v.Parents {
				info.Parents = append(info.Parents, shortName(parent))
			}
			if o, ok := s.store.originOf(id); ok {
				info.Machine, info.Change = o.Machine, o.Cycle
			}
			out.Versions = append(out.Versions, info)
		}
		for _, c := range s.copies() {
			if c.Of == name {
				out.Copies = append(out.Copies, c)
			}
		}
	}
	out.Deleted, _ = s.toBringBack(p, nil)
	return out
}

// kindOfVersion names what version v is.
func (s *session) kindOfVersion(v Version) string {
	if v.Content == "" {
		return "deletion"
	}
	deletedOnly := len(v.Parents) > 0
	for _, parent := range v.Parents {
		if pv, _ := s.graph.Version(parent); pv.Content != "" {
			deletedOnly = false
		}
	}
	switch {
	case deletedOnly:
		return "made again"
	case len(v.Parents) > 1:
		return "merge"
	case s.isCopy(v.Path, v.Content):
		return "conflict copy"
	case len(v.Parents) == 1:
		return "edit"
	}
	return "new"
}

// The reasons a path deleted below a folder is not brought back.
const (
	backHeld   = "held here by the rules"
	backHere   = "a file is there"
	backNone   = "no version of them can be had"
	backCopy   = "conflict copies, resolved by their deletion"
	backMoved  = "moved: what they held lives on at another path"
	backBehind = "deleted on another machine, the deletion not taken in here: run a cycle first"
)

// toBringBack returns, sorted, the paths below folder ("" for the root)
// whose versions end in deletions and that restore --deleted brings back,
// and how many it leaves out, by reason; judged by rules and the disk here
// when they are given. Found by the independent review of step 11c: a
// conflict copy a person resolved by deleting it came back, and a file
// moved came back beside its new path.
func (s *session) toBringBack(folder string, here func(p string) (held, onDisk bool)) ([]string, map[string]int) {
	prefix := strings.TrimSuffix(workspace.Fold(folder), "/")
	if prefix != "" && prefix != "." {
		prefix += "/"
	} else {
		prefix = ""
	}
	live := map[string]bool{} // contents a file the group keeps holds
	for _, p := range s.graph.Paths() {
		for _, h := range s.graph.Heads(p) {
			if v, _ := s.graph.Version(h); v.Content != "" {
				live[v.Content] = true
			}
		}
	}
	var out []string
	left := map[string]int{}
	for _, p := range s.graph.Paths() {
		if !strings.HasPrefix(workspace.Fold(p), prefix) || !s.deletedOnly(p) {
			continue
		}
		last, ok := s.beforeDeletion(p)
		reason := ""
		switch {
		case !ok:
			reason = backNone
		case s.isCopy(p, last.Content):
			reason = backCopy
		case live[last.Content]:
			reason = backMoved
		}
		if lv, _ := s.graph.Version(s.state.Local[p]); reason == "" && lv.Content != "" {
			reason = backBehind
		}
		if reason == "" && here != nil {
			if held, onDisk := here(p); held {
				reason = backHeld
			} else if onDisk {
				reason = backHere
			}
		}
		if reason != "" {
			left[reason]++
			continue
		}
		out = append(out, p)
	}
	return out, left
}

// deletedOnly tells whether path has heads, and every one is a deletion.
func (s *session) deletedOnly(p string) bool {
	heads := s.graph.Heads(p)
	for _, h := range heads {
		if v, _ := s.graph.Version(h); v.Content != "" {
			return false
		}
	}
	return len(heads) > 0
}

// beforeDeletion returns the content the deletions of path deleted: the
// newest of the versions with a content (and a blob) first met going up
// from its heads through deletions. Found by the independent review of step
// 11c: one level up, deletions made apart and merged deleted nothing.
func (s *session) beforeDeletion(p string) (Version, bool) {
	var best Version
	found := false
	seen := map[string]bool{}
	queue := slices.Clone(s.graph.Heads(p))
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		v, ok := s.graph.Version(id)
		switch {
		case !ok:
		case v.Content == "":
			queue = append(queue, v.Parents...)
		case v.Blob != "" && (!found || v.Time > best.Time):
			best, found = v, true
		}
	}
	return best, found
}

// RestorePolicy is what a restore is to do.
type RestorePolicy struct {
	// Root is the workspace root; BlobLimit, the largest file kept.
	Root      string
	BlobLimit int64
	// To, when set, is the absolute path to write the version to, which
	// must not exist; else the version goes to its own path, in place.
	To string
	// Refused are folders a restore never writes into: the program's own,
	// Claude Code's whose files memory keeps, the folder remotes.
	Refused []string
	// RealPath gives where a path finally leads, through links and
	// junctions (filepath.EvalSymlinks follows no junction on Windows);
	// nil is claudestate.RealPath.
	RealPath func(string) (string, error)
}

// RestoreReport is what a restore did.
type RestoreReport struct {
	// Wrote are the files written, below the root as the group names them
	// or To; Removed, the files removed; Failed, those it could not do,
	// each with why in Notes.
	Wrote, Removed, Failed []string
	// Notes are what a person should know.
	Notes []string
}

// ErrRestore is a restore refused: why is said.
var ErrRestore = errors.New("reconcile: not restored")

// Restore writes the version of path whose id begins with version: in
// place, only where this machine's version of path is its only head and
// the file holds it or is gone, or where every head is a deletion this
// machine took in and there is no file, never over a change not sent; or to
// p.To, a file that must not exist. It is written with the time it is
// written, and the next cycle sends it as any change, never held for it by
// the caps, nor waiting to settle.
func Restore(ctx context.Context, m Machine, p RestorePolicy, path, version string) (RestoreReport, error) {
	s, rules, err := openToRestore(m, p)
	if err != nil {
		return RestoreReport{}, err
	}
	defer s.close()
	name, v, err := s.versionByID(path, version)
	if err != nil {
		return RestoreReport{}, err
	}
	if p.To != "" {
		return s.restoreTo(ctx, p, rules, v)
	}
	if why := rules.Path(name); why != workspace.Kept {
		return RestoreReport{}, fmt.Errorf("%w: %s is held here as %s", ErrRestore, name, why)
	}
	expect, err := s.inPlace(p.Root, name)
	if err != nil {
		return RestoreReport{}, err
	}
	if err := s.putInPlace(ctx, p, rules, name, v, expect); err != nil {
		return RestoreReport{}, err
	}
	return RestoreReport{Wrote: []string{name}}, nil
}

// putInPlace writes v at name, its path in the root, where expect is.
func (s *session) putInPlace(ctx context.Context, p RestorePolicy, rules workspace.Rules, name string, v Version, expect string) error {
	w, err := workspace.NewWriter(p.Root, rules)
	if err != nil {
		return err
	}
	defer func() { _ = w.Close() }()
	// Admitted before it is written: a stop between leaves an admission a
	// cycle lets go, never a file the caps hold (found by the independent
	// review of step 11c).
	if err := s.restored(map[string]sendEntry{name: {Content: v.Content, Size: v.Size}}); err != nil {
		return err
	}
	return s.writeVersion(ctx, w, p, name, v, expect)
}

// openToRestore opens m's workspace state for a restore: its lock held, its
// root's marker this machine's and as the state left it, and the rules a
// cycle judges by.
func openToRestore(m Machine, p RestorePolicy) (*session, workspace.Rules, error) {
	if !m.Class.Stored() {
		return nil, workspace.Rules{}, fmt.Errorf("reconcile: a restore is of a workspace, not of the %s", className(m.Class))
	}
	s, err := open(m)
	if err != nil {
		return nil, workspace.Rules{}, err
	}
	mark, found, err := readRootMark(p.Root)
	if why := s.doubt(mark, found, err); why != "" {
		s.close()
		return nil, workspace.Rules{}, fmt.Errorf("%w: %s: %s. Nothing was restored", ErrRoot, p.Root, why)
	}
	rules, err := s.cycleRules(p.Root)
	if err != nil {
		s.close()
		return nil, workspace.Rules{}, err
	}
	return s, rules, nil
}

// cycleRules returns the rules a cycle judges by: every version of the
// ignore file the last scan was judged by, and the one on disk now.
func (s *session) cycleRules(root string) (workspace.Rules, error) {
	var rules workspace.Rules
	texts := s.store.lastRules()
	if data, err := os.ReadFile(filepath.Join(root, workspace.IgnoreFile)); err == nil {
		texts["here"] = data
	} else if !errors.Is(err, fs.ErrNotExist) {
		return rules, fmt.Errorf("reconcile: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(texts)) {
		r, errs := workspace.ParseRules(texts[name])
		if len(errs) > 0 {
			return rules, fmt.Errorf("reconcile: %s: %w; fix it before restoring", workspace.IgnoreFile, errors.Join(errs...))
		}
		rules = rules.Union(r)
	}
	return rules, nil
}

// versionByID returns the path the group knows as p, and its version whose
// id begins with prefix: one, with a content.
func (s *session) versionByID(p, prefix string) (string, Version, error) {
	name := s.pathNamed(p)
	if name == "" {
		return "", Version{}, fmt.Errorf("%w: this machine knows no version of %s", ErrRestore, p)
	}
	var found []string
	for _, id := range s.graph.byPath[name] {
		if prefix != "" && strings.HasPrefix(id, strings.ToLower(prefix)) {
			found = append(found, id)
		}
	}
	switch {
	case len(found) == 0:
		return "", Version{}, fmt.Errorf("%w: %s has no version %q (%s lists them)", ErrRestore, name, prefix, verb(s.m.Class, "versions"))
	case len(found) > 1:
		return "", Version{}, fmt.Errorf("%w: %q names %d versions of %s: give more of its id", ErrRestore, prefix, len(found), name)
	}
	v := s.graph.versions[found[0]]
	if v.Content == "" {
		return "", Version{}, fmt.Errorf("%w: version %s of %s is a deletion: restore the one before it", ErrRestore, shortName(found[0]), name)
	}
	return name, v, nil
}

// cached returns the scan cache's file of name, by its fold where the disk
// names it in another case (found by the independent review of step 11c:
// looked up by the group's name, a file named in another case here was
// taken for one changed, for good).
func (s *session) cached(name string) (workspace.File, bool) {
	if f, ok := s.store.files[name]; ok {
		return f, true
	}
	fold := workspace.Fold(name)
	for p, f := range s.store.files {
		if workspace.Fold(p) == fold {
			return f, true
		}
	}
	return workspace.File{}, false
}

// inPlace returns what the file at name must hold for a restore to write
// over it (workspace.Absent for no file), or why it may not.
func (s *session) inPlace(root, name string) (string, error) {
	heads := s.graph.Heads(name)
	local := s.state.Local[name]
	lv, _ := s.graph.Version(local)
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name)))
	absent := errors.Is(err, fs.ErrNotExist)
	switch {
	case len(heads) == 1 && heads[0] == local && lv.Content != "":
		if absent {
			return workspace.Absent, nil
		}
		f, ok := s.cached(name)
		if sum, err := hexSum(f.Hash); ok && err == nil && s.contentName(sum) == lv.Content {
			return f.Hash, nil // the writer checks the file holds it still
		}
		if ok {
			return "", fmt.Errorf("%w: %s holds a change this machine has not sent (held, or waiting to settle): let it go, or put it back with --held, first; or restore it elsewhere with --to", ErrRestore, name)
		}
		return "", fmt.Errorf("%w: %s changed here since this machine's last cycle: run a cycle first, or restore it elsewhere with --to", ErrRestore, name)
	// Every head a deletion this machine took in (or knew no other version
	// of the path): found by the independent review of step 11c, with this
	// machine's version behind the deletion, the next cycle wrote the
	// deletion over the file restored.
	case s.deletedOnly(name) && absent && (local == "" || lv.Content == "" && slices.Contains(heads, local)):
		return workspace.Absent, nil
	}
	return "", fmt.Errorf("%w: %s has versions this machine has not taken in (another machine's, or two made apart): run a cycle first, or restore it elsewhere with --to", ErrRestore, name)
}

// writeVersion writes v's content at name below the root with w, over a file
// holding expect, checked to be v's content; with the time it is written.
func (s *session) writeVersion(ctx context.Context, w *workspace.Writer, p RestorePolicy, name string, v Version, expect string) error {
	rc, _, err := s.openBlob(ctx, v.Blob, p.BlobLimit)
	if err != nil {
		return err
	}
	if kindFor(s.m.Class, name) == kindDecl {
		if rc, err = s.noConflicts(rc, name); err != nil {
			return err
		}
	}
	_, err = w.Write(workspace.Put{Path: name, Data: rc, Zone: v.Zone, Expect: expect,
		Check: func(sum [sha256.Size]byte) error {
			if s.contentName(sum) != v.Content {
				return errNotItsContent
			}
			return nil
		}})
	if cerr := rc.Close(); err == nil {
		err = cerr
	}
	// The file changed since the last scan saw it: the writer, reading it
	// as it writes, found it; said as what to do.
	if errors.Is(err, workspace.ErrChanged) {
		return fmt.Errorf("%w: %s changed here since this machine's last cycle: run a cycle first, or restore it elsewhere with --to", ErrRestore, name)
	}
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrRestore, name, err)
	}
	return nil
}

// noConflicts reads the declaration name a restore would write in the root,
// from rc, which it closes, and refuses it when it holds settings in
// conflict: a file a person leaves holds none, and the next cycle would hold
// it for good (found by the independent review of step 14c3). It returns
// the declaration to write.
func (s *session) noConflicts(rc io.ReadCloser, name string) (io.ReadCloser, error) {
	data, err := io.ReadAll(io.LimitReader(rc, mergeLimit+1))
	if cerr := rc.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrRestore, name, err)
	}
	if cs, err := decl.Conflicts(name, data); err == nil && len(cs) > 0 {
		return nil, fmt.Errorf("%w: %s, as that version left it, holds settings in conflict, which a file a person leaves never does: restore it elsewhere with --to, and take from it what you need", ErrRestore, name)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

// restoreTo writes v to p.To, judged by where its folder finally leads:
// below the root, as a new file the group does not know, through the root's
// writer; elsewhere, as a file made there, replacing nothing, never in the
// program's own folders, Claude Code's or a remote.
func (s *session) restoreTo(ctx context.Context, p RestorePolicy, rules workspace.Rules, v Version) (RestoreReport, error) {
	real := p.RealPath
	if real == nil {
		real = claudestate.RealPath
	}
	dir, err := real(filepath.Dir(p.To))
	if err != nil {
		return RestoreReport{}, fmt.Errorf("%w: %s: its folder: %w", ErrRestore, p.To, err)
	}
	root, err := real(p.Root)
	if err != nil {
		return RestoreReport{}, fmt.Errorf("reconcile: %w", err)
	}
	if rel, ok := below(root, dir); ok {
		name := path.Join(filepath.ToSlash(rel), filepath.Base(p.To))
		switch {
		case s.pathNamed(name) != "" || s.state.Local[name] != "":
			return RestoreReport{}, fmt.Errorf("%w: the group keeps a file at %s: restore it in place, or name another file", ErrRestore, name)
		case rules.Path(name) != workspace.Kept:
			return RestoreReport{}, fmt.Errorf("%w: %s would be held here as %s", ErrRestore, name, rules.Path(name))
		}
		w, err := workspace.NewWriter(p.Root, rules)
		if err != nil {
			return RestoreReport{}, err
		}
		defer func() { _ = w.Close() }()
		if err := s.restored(map[string]sendEntry{name: {Content: v.Content, Size: v.Size}}); err != nil {
			return RestoreReport{}, err
		}
		if err := s.writeVersion(ctx, w, p, name, v, workspace.Absent); err != nil {
			return RestoreReport{}, err
		}
		return RestoreReport{Wrote: []string{name}, Notes: []string{name + " is a new file of the " + groupName(s.m.Class) + ": the next cycle sends it"}}, nil
	}
	for _, r := range p.Refused {
		if final, err := real(r); err == nil {
			r = final
		}
		if _, in := below(r, dir); in {
			return RestoreReport{}, fmt.Errorf("%w: %s is in %s, a folder this program keeps, or memory's, or a remote's", ErrRestore, p.To, r)
		}
	}
	return s.restoreOutside(ctx, p, v)
}

// restoreOutside writes v to p.To, outside the root: written to a file of
// its own beside it, checked to be v's content, then made at p.To, never
// over a file (found by the independent review of step 11c: written there
// directly, a stop left a part of it that looked restored).
func (s *session) restoreOutside(ctx context.Context, p RestorePolicy, v Version) (_ RestoreReport, err error) {
	if _, err := os.Lstat(p.To); !errors.Is(err, fs.ErrNotExist) {
		return RestoreReport{}, fmt.Errorf("%w: %s is there already: name another file", ErrRestore, p.To)
	}
	rc, _, err := s.openBlob(ctx, v.Blob, p.BlobLimit)
	if err != nil {
		return RestoreReport{}, err
	}
	defer func() { _ = rc.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(p.To), ".ruki-restore-*")
	if err != nil {
		return RestoreReport{}, fmt.Errorf("%w: %s: %w", ErrRestore, p.To, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, h), rc)
	if err == nil && s.contentName([sha256.Size]byte(h.Sum(nil))) != v.Content {
		err = errNotItsContent
	}
	if err == nil {
		err = workspace.MarkZone(tmp, v.Zone)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return RestoreReport{}, fmt.Errorf("%w: %s: %w", ErrRestore, p.To, err)
	}
	// Made at p.To as a second name of the file checked, which fails where
	// a file is there; where no second name can be made (FAT), copied into
	// a file made there.
	if err := os.Link(tmp.Name(), p.To); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return RestoreReport{}, fmt.Errorf("%w: %s is there already: name another file", ErrRestore, p.To)
		}
		if err := copyNew(tmp.Name(), p.To, v.Zone); err != nil {
			return RestoreReport{}, fmt.Errorf("%w: %s: %w", ErrRestore, p.To, err)
		}
	}
	return RestoreReport{Wrote: []string{p.To}}, nil
}

// copyNew copies the file at from into a file made at to, never over one,
// marked with zone; to is removed if the copy fails.
func copyNew(from, to string, zone int) (err error) {
	src, err := os.Open(from) //nolint:gosec // the file this restore wrote
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // a file a person named, made, never replaced
	if err != nil {
		return err
	}
	defer func() {
		if cerr := dst.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(to)
		}
	}()
	if _, err = io.Copy(dst, src); err == nil {
		err = workspace.MarkZone(dst, zone)
	}
	if err == nil {
		err = dst.Sync()
	}
	return err
}

// below returns p relative to base, in p's own case, and whether p is base
// or below it, case folded where the file system folds it. Found by the
// independent review of step 11c: compared lowered, the path was given back
// lowered, and the restored file was admitted under a name the disk did not
// give it.
func below(base, p string) (string, bool) {
	base, p = filepath.Clean(base), filepath.Clean(p)
	same := func(a, b string) bool {
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	if same(base, p) {
		return "", true
	}
	prefix := base
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	if len(p) <= len(prefix) || !same(p[:len(prefix)], prefix) {
		return "", false
	}
	return p[len(prefix):], true
}

// restored keeps that a person puts back paths, each with its content: what
// the next cycle sends of them goes as admitted (Going: never held by the
// caps), said no more, and none waits to settle; then saves. It comes
// before the files are written: an admission of a file not written is let
// go by the next cycle.
func (s *session) restored(paths map[string]sendEntry) error {
	going, said, rw := maps.Clone(s.store.going), maps.Clone(s.store.said), maps.Clone(s.store.rewrites)
	for p, e := range paths {
		going[p] = e
		delete(said, p)
		delete(rw, p)
	}
	if err := s.store.keepSend(going, said); err != nil {
		return err
	}
	if err := s.store.keepRewrites(rw); err != nil {
		return err
	}
	return s.save()
}

// RestoreHeld puts this machine's version back over every file below folder
// ("" for the root) the sender's caps held whose content is still the one
// they held: a mistake caught by the caps is undone, not sent. A move held
// is put back whole, wherever its other end is: the file where it was, the
// new name removed (found by the independent review of step 11c: split by
// the folder, the moved file was on no path, and its deletion went). A new
// file held is left as it is: what it holds was never sent, and a person
// deletes it, keeps it out with a rule, or lets it through.
func RestoreHeld(ctx context.Context, m Machine, p RestorePolicy, folder string) (RestoreReport, error) {
	s, rules, err := openToRestore(m, p)
	if err != nil {
		return RestoreReport{}, err
	}
	defer s.close()
	w, err := workspace.NewWriter(p.Root, rules)
	if err != nil {
		return RestoreReport{}, err
	}
	defer func() { _ = w.Close() }()
	said := maps.Clone(s.store.said)
	// A move held is its deletion and the arrival of what it deleted, one
	// to one, as local() pairs them.
	partner := map[string]string{}
	byContent := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(said)) {
		if said[name].Content == "" {
			if lv, _ := s.graph.Version(s.state.Local[name]); lv.Content != "" {
				byContent[lv.Content] = append(byContent[lv.Content], name)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(said)) {
		if c := said[name].Content; c != "" {
			if ds := byContent[c]; len(ds) > 0 {
				partner[name], partner[ds[0]] = ds[0], name
				byContent[c] = ds[1:]
			}
		}
	}
	chosen := map[string]bool{}
	for _, name := range s.under(folder, slices.Sorted(maps.Keys(said))) {
		chosen[name] = true
		if other, ok := partner[name]; ok {
			chosen[other] = true
		}
	}
	var r RestoreReport
	putBack := map[string]bool{}
	changed, newLeft := 0, 0
	// Deletions first: a move's new name goes only once its file is back.
	names := slices.Sorted(maps.Keys(chosen))
	slices.SortStableFunc(names, func(a, b string) int {
		return cmp.Compare(min(len(said[a].Content), 1), min(len(said[b].Content), 1))
	})
	for _, name := range names {
		e := said[name]
		lv, _ := s.graph.Version(s.state.Local[name])
		f, onDisk := s.cached(name)
		sum, herr := hexSum(f.Hash)
		holds := onDisk && herr == nil && s.contentName(sum) == e.Content
		_, statErr := os.Lstat(filepath.Join(p.Root, filepath.FromSlash(name)))
		var werr error
		switch {
		case e.Content == "" && errors.Is(statErr, fs.ErrNotExist) && lv.Content != "":
			if werr = s.writeVersion(ctx, w, p, name, lv, workspace.Absent); werr == nil {
				r.Wrote = append(r.Wrote, name)
			}
		case e.Content == "" || !holds:
			changed++
			continue
		case lv.Content != "":
			if werr = s.writeVersion(ctx, w, p, name, lv, f.Hash); werr == nil {
				r.Wrote = append(r.Wrote, name)
			}
		case putBack[partner[name]]:
			if werr = w.Remove(name, f.Hash); werr == nil {
				r.Removed = append(r.Removed, name)
			}
		default:
			newLeft++
			continue
		}
		if werr != nil {
			r.Failed = append(r.Failed, name)
			r.Notes = append(r.Notes, name+": "+werr.Error())
			continue
		}
		putBack[name] = true
		delete(said, name)
	}
	if err := s.store.keepSend(s.store.going, said); err != nil {
		return r, err
	}
	if err := s.save(); err != nil {
		return r, err
	}
	if len(r.Wrote)+len(r.Removed) > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("%s put back as this machine last sent them, %d moved files' new names removed: what the changes held was never sent, and is gone", plural(len(r.Wrote), "file", "files"), len(r.Removed)))
	}
	if newLeft > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("%s held left as they are, never sent: delete them, keep them out with a .rukiignore rule, or let them through", plural(newLeft, "new file", "new files")))
	}
	if changed > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("%s changed again since they were held, left as they are: the next cycle judges them", plural(changed, "file", "files")))
	}
	return r, nil
}

// RestoreDeleted brings back every file below folder whose versions end in
// deletions this machine took in and that is not here, as its last version
// before the deletion held it; the next cycle sends them as made again,
// never held for it by the caps. Conflict copies resolved by their deletion,
// files moved (what they held lives on at another path) and paths the rules
// hold here are left out, said. The root is no folder for it: every file
// ever deleted in the workspace is not brought back at once.
func RestoreDeleted(ctx context.Context, m Machine, p RestorePolicy, folder string) (RestoreReport, error) {
	if f := strings.Trim(folder, "/"); f == "" || f == "." {
		return RestoreReport{}, fmt.Errorf("%w: name a folder below the root: every file ever deleted in the workspace is not brought back at once", ErrRestore)
	}
	s, rules, err := openToRestore(m, p)
	if err != nil {
		return RestoreReport{}, err
	}
	defer s.close()
	w, err := workspace.NewWriter(p.Root, rules)
	if err != nil {
		return RestoreReport{}, err
	}
	defer func() { _ = w.Close() }()
	paths, left := s.toBringBack(folder, func(name string) (bool, bool) {
		_, err := os.Lstat(filepath.Join(p.Root, filepath.FromSlash(name)))
		return rules.Path(name) != workspace.Kept, !errors.Is(err, fs.ErrNotExist)
	})
	var r RestoreReport
	for _, reason := range slices.Sorted(maps.Keys(left)) {
		r.Notes = append(r.Notes, fmt.Sprintf("%s left out: %s", plural(left[reason], "file", "files"), reason))
	}
	versions := map[string]Version{}
	put := map[string]sendEntry{}
	for _, name := range paths {
		v, _ := s.beforeDeletion(name)
		versions[name] = v
		put[name] = sendEntry{Content: v.Content, Size: v.Size}
	}
	if len(put) == 0 {
		return r, nil
	}
	// Admitted before they are written (found by the independent review of
	// step 11c: a stop between left them unadmitted, and held by the caps).
	if err := s.restored(put); err != nil {
		return r, err
	}
	for _, name := range paths {
		if err := s.writeVersion(ctx, w, p, name, versions[name], workspace.Absent); err != nil {
			r.Failed = append(r.Failed, name)
			r.Notes = append(r.Notes, name+": "+err.Error())
			continue
		}
		r.Wrote = append(r.Wrote, name)
	}
	return r, nil
}

// under returns, of paths, those below folder ("" for every one), as their
// folds go.
func (s *session) under(folder string, paths []string) []string {
	prefix := strings.TrimSuffix(workspace.Fold(folder), "/")
	if prefix == "" || prefix == "." {
		return paths
	}
	prefix += "/"
	var out []string
	for _, p := range paths {
		if strings.HasPrefix(workspace.Fold(p), prefix) {
			out = append(out, p)
		}
	}
	return out
}
