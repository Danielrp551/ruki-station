package reconcile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/merge"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// Tree is a set of files every machine keeps the same, as it is found on
// this machine.
type Tree interface {
	// Scan returns what the tree holds here.
	Scan() (Found, error)
	// Locate returns where path is on this machine, whether or not it
	// exists, and refuses a path that is not one of the tree's.
	Locate(path string) (string, error)
}

// Found is what a tree holds on this machine.
type Found struct {
	Files []File
	// Unknown are the paths, and the folders (ending in "/"), whose state here
	// could not be told: a file that would not open, a folder behind a link
	// that leads nowhere. Nothing at them is taken for deleted, published or
	// written over; they wait until they can be read.
	Unknown []string
	// Notes say what was left out and why.
	Notes []string
}

// File is one file of a tree on this machine.
type File struct {
	Path    string
	Disk    string
	Content []byte
}

// Policy is what a cycle may do unattended. Every field must be set: the
// program that runs cycles says what its defaults are.
type Policy struct {
	// Rules are how the files' frontmatter merges.
	Rules merge.FrontmatterRules
	// Guard returns why next may not be published over previous, the version
	// last agreed on (nil when there was none), or nil when it may.
	Guard func(previous, next []byte) error
	// MaxChanged and ChangedFloor stop a cycle that would change too much of
	// what this machine held after the cycle before: a folder emptied by
	// mistake, or a remote gone wrong, is stopped before it spreads. Files
	// are taken away by deletions made here and by deletions the cycle would
	// apply; a file whose content the cycle brings back under another name
	// is moved, not taken away. A cycle stops when it would:
	//   - take away every file held, or more than MaxChanged of them (one
	//     may always go): the floor does not apply, so a small memory is not
	//     deleted whole, nor nearly whole;
	//   - overwrite and take away more files than the larger of ChangedFloor
	//     and MaxChanged of those held: files overwritten keep their history,
	//     and a few may always change.
	// Files new to this machine are not counted. A MaxChanged of 1 lets any
	// change through.
	MaxChanged   float64
	ChangedFloor int
	// BlobLimit is the most bytes a blob's content may expand to.
	BlobLimit int64
	// aheadBytes, when not 0, stands for aheadBytes: for the tests.
	aheadBytes int64
}

func (p Policy) check() error {
	switch {
	case p.Guard == nil:
		return errors.New("reconcile: the policy has no guard")
	case p.MaxChanged <= 0 || p.MaxChanged > 1:
		return fmt.Errorf("reconcile: the policy's share of files a cycle may change is %v, not in (0, 1]", p.MaxChanged)
	case p.ChangedFloor < 0:
		return errors.New("reconcile: the policy's floor of files a cycle may change is negative")
	case p.BlobLimit <= 0:
		return errors.New("reconcile: the policy allows no blob any content")
	}
	return nil
}

// Report says what a cycle did.
type Report struct {
	// Read counts the records of other machines read.
	Read int
	// Published counts the versions this machine published.
	Published int
	// Written and Removed are the paths written and deleted on this machine.
	Written, Removed []string
	// Merged are the paths whose versions made apart were merged, and
	// Conflicts those of them left with conflict markers to resolve.
	Merged, Conflicts []string
	// Notes say what was left for a later cycle, and why.
	Notes []string
	// Preview is set when nothing was done: the counts and paths are what
	// the cycle would have done.
	Preview bool
}

// ErrTooManyChanges reports a cycle stopped before it changed anything,
// because it would have changed more files than the policy allows.
var ErrTooManyChanges = errors.New("reconcile: the cycle would change more files than allowed, and changed none")

// errWaiting reports content that has not reached the remote yet, as through
// a folder a file-sync tool copies it arrives after the record naming it.
var errWaiting = errors.New("its content has not arrived yet")

// errUnusable reports content that is on the remote but cannot be used: a
// blob that does not open, holds more than the policy allows, or is not the
// content its version names. It stops that one path, never the cycle: a
// hostile remote, or a blob half copied by a file-sync tool, can withhold one
// file, not every other.
var errUnusable = errors.New("its content cannot be used")

// pathOnly tells whether err concerns the content of one path alone, which
// is noted and left for a later cycle while the others go on.
func pathOnly(err error) bool {
	return errors.Is(err, errWaiting) || errors.Is(err, errUnusable)
}

// Cycle runs one synchronization of tree: it reads what the other machines
// published, publishes what changed here, merges what changed apart, and
// writes the result here.
//
// It is safe to stop at any point. Blobs are published first, then the one
// record naming them, then the files are written, then the state is saved:
// a cycle stopped anywhere leaves the state of the last one that finished,
// and the next learns from the remote what this one published.
func Cycle(ctx context.Context, m Machine, tree Tree, p Policy) (Report, error) {
	return cycle(ctx, m, tree, p, nil)
}

// Preview runs a cycle without its effects: it reports what the cycle would
// publish, write, remove and merge, including a stop for too many changes,
// and publishes, writes and saves nothing, nor keeps any content in this
// machine's store. The one thing it may do is what loading the state always
// does: finish the recovery of a cycle that was stopped.
func Preview(ctx context.Context, m Machine, tree Tree, p Policy) (Report, error) {
	return runCycle(ctx, m, tree, p, nil, true)
}

// run is one cycle in progress.
type run struct {
	s       *session
	tree    Tree
	p       Policy
	crash   func(step string) error
	disk    map[string]File
	unknown []string
	// mine is, for each path edited or deleted here this cycle, the version
	// that change made.
	mine  map[string]string
	cache map[string][]byte
	// ahead is what was read of the remote ahead of writing, by blob name.
	ahead  map[string]read
	frozen map[string]bool
	made   []Version
	// held is what this machine held after the cycle before: the version of
	// each path it had agreed on.
	held map[string]string
	r    Report
	// preview is set when the cycle only reports what it would do.
	preview bool
	// writeOnly is set on a remote every other member left, taking nobody
	// away: the cycle writes what they published, and makes nothing.
	writeOnly bool
}

func cycle(ctx context.Context, m Machine, tree Tree, p Policy, crash func(string) error) (Report, error) {
	return runCycle(ctx, m, tree, p, crash, false)
}

func runCycle(ctx context.Context, m Machine, tree Tree, p Policy, crash func(string) error, preview bool) (Report, error) {
	if err := p.check(); err != nil {
		return Report{}, err
	}
	// This cycle holds whole contents and names them as memory does; the
	// workspace class has a cycle of its own.
	if m.Class != ledger.Memory {
		return Report{}, fmt.Errorf("reconcile: this cycle synchronizes memory, not the %q class", m.Class)
	}
	s, err := open(m)
	if err != nil {
		return Report{}, err
	}
	defer s.close()
	c := &run{s: s, tree: tree, p: p, crash: crash, disk: map[string]File{}, mine: map[string]string{}, cache: map[string][]byte{}, frozen: map[string]bool{}, preview: preview}
	if crash == nil {
		c.crash = func(string) error { return nil }
	}
	c.held = maps.Clone(s.state.Local)

	before := map[string]uint64{}
	for machine, pos := range s.state.Logs {
		before[machine] = pos.Seq
	}
	// A remote this machine is done with is not read again. When it is done
	// only because every other member left, taking nobody away, the cycle
	// still writes what they published before leaving, and makes and
	// publishes nothing: see othersLeft.
	left := s.abandoned()
	if left != nil && !s.othersLeft() {
		return c.r, left
	}
	if left == nil {
		if err := s.readLogs(ctx); err != nil {
			return c.r, err
		}
		// Before anything here is scanned or written. What was read is kept,
		// the logs of machines taken away left out of it, so that status says
		// what this machine learned and the next cycle reads nothing.
		left = s.abandoned()
		if left != nil && !s.othersLeft() {
			if preview {
				return c.r, left
			}
			return c.r, errors.Join(left, s.save())
		}
		for machine, pos := range s.state.Logs {
			if machine != m.Identity.Machine {
				c.r.Read += int(pos.Seq - before[machine]) //nolint:gosec // G115: positions only grow
			}
		}
		if left == nil {
			c.r.Notes = append(c.r.Notes, s.departures()...)
			c.otherGeneses(ctx)
		}
	}
	c.writeOnly = left != nil

	found, err := tree.Scan()
	if err != nil {
		return c.r, err
	}
	c.r.Notes = append(c.r.Notes, found.Notes...)
	c.unknown = found.Unknown
	for _, f := range found.Files {
		c.disk[f.Path] = f
	}
	paths := map[string]bool{}
	for _, p := range s.graph.Paths() {
		paths[p] = true
	}
	for p := range c.disk {
		paths[p] = true
	}
	for p := range s.state.Local {
		paths[p] = true
	}
	ordered := slices.Sorted(maps.Keys(paths))

	for _, path := range ordered {
		if err := c.local(path); err != nil {
			return c.r, err
		}
	}
	// A merge is a version made here, which nobody would read on a remote
	// every other member left.
	if !c.writeOnly {
		for _, path := range ordered {
			if err := c.merge(path); err != nil {
				return c.r, err
			}
		}
	}
	plan := c.plan(ordered)
	if err := c.checkChanges(plan); err != nil {
		return c.r, err
	}
	if c.preview {
		r, err := c.rehearse(ctx, plan)
		if err != nil {
			return r, err
		}
		return r, left
	}
	if err := c.publish(ctx); err != nil {
		return c.r, err
	}
	for window := range slices.Chunk(plan, readAhead) {
		c.readAheadOf(ctx, window)
		for _, path := range window {
			if err := c.write(ctx, path); err != nil {
				return c.r, err
			}
		}
	}
	c.ahead = nil
	if err := c.crash("save"); err != nil {
		return c.r, err
	}
	err = s.save()
	if left != nil {
		return c.r, errors.Join(left, err)
	}
	return c.r, err
}

// local takes in what changed at path on this machine since the last cycle:
// an edit, a new file or a deletion becomes a version, once the guard lets
// it through.
func (c *run) local(path string) error {
	s := c.s
	if c.isUnknown(path) {
		c.frozen[path] = true
		return nil
	}
	agreed := s.state.Local[path]
	if _, ok := s.graph.Version(agreed); agreed != "" && !ok {
		c.note(path, "this machine's state names a version it does not have; taken as new here")
		agreed = ""
	}
	f, here := c.disk[path]
	var v Version
	switch {
	case here:
		name := seal.Name(s.key, f.Content)
		if agreed != "" && c.version(agreed).Content == name {
			return nil
		}
		for _, h := range s.graph.Heads(path) {
			if c.version(h).Content == name {
				// What another machine published is already here, as after a
				// cycle stopped between writing a file and saving the state.
				s.state.Local[path] = h
				return nil
			}
		}
		if c.writeOnly {
			// An edit or a new file made here waits for the remote this
			// machine moves to: nobody would read it here.
			c.frozen[path] = true
			return nil
		}
		var previous []byte
		if agreed != "" {
			prev, deleted, err := c.content(context.Background(), agreed)
			if err != nil && !pathOnly(err) {
				return err
			}
			if err != nil {
				c.note(path, "the version agreed on last cannot be read to check the edit against ("+err.Error()+"); left for a later cycle")
				c.frozen[path] = true
				return nil //nolint:nilerr // waiting content leaves this path for a later cycle; the others go on
			}
			if !deleted {
				previous = prev
			}
		}
		if err := c.p.Guard(previous, f.Content); err != nil {
			c.note(path, "not published: "+err.Error())
			c.frozen[path] = true
			return nil //nolint:nilerr // a refused file is noted and left as it is; the others go on
		}
		if int64(len(f.Content)) > c.p.BlobLimit {
			c.note(path, fmt.Sprintf("not published: it is %d bytes, more than the %d any machine would open", len(f.Content), c.p.BlobLimit))
			c.frozen[path] = true
			return nil
		}
		v = Version{Path: path, Content: name, Blob: ledger.BlobName(s.m.Identity.Machine, s.key, f.Content)}
		c.cache[v.withParents(agreed).ID()] = f.Content
	case agreed != "" && c.version(agreed).Content != "":
		if c.writeOnly {
			// A deletion made here waits too.
			c.frozen[path] = true
			return nil
		}
		v = Version{Path: path}
	default:
		return nil
	}
	v = v.withParents(agreed)
	if err := c.add(v); err != nil {
		return err
	}
	s.state.Local[path] = v.ID()
	c.mine[path] = v.ID()
	return nil
}

// withParents returns v with the one parent given, or none for "".
func (v Version) withParents(parent string) Version {
	if parent != "" {
		v.Parents = []string{parent}
	}
	return v
}

// add puts a version this machine made into the graph, and into what it
// publishes unless the graph already had it, as after a cycle stopped once
// it had published.
func (c *run) add(v Version) error {
	if _, known := c.s.graph.Version(v.ID()); known {
		return nil
	}
	if _, err := c.s.graph.Add(v); err != nil {
		return err
	}
	c.made = append(c.made, v)
	return nil
}

// merge merges the heads of path, two at a time in the order of their ids,
// so every machine makes the same merges.
func (c *run) merge(path string) error {
	s := c.s
	heads := s.graph.Heads(path)
	if len(heads) < 2 || c.frozen[path] {
		return nil
	}
	acc := heads[0]
	conflicted := false
	for _, h := range heads[1:] {
		a, err := c.side(acc)
		if err == nil {
			var b Side
			if b, err = c.side(h); err == nil {
				var base *Side
				if id, ok := s.graph.Ancestor(acc, h); ok {
					var bs Side
					if bs, err = c.side(id); err == nil {
						base = &bs
					}
				}
				if err == nil {
					var m Merged
					if m, err = mergeHeads(base, a, b, c.p.Rules); err == nil && int64(len(m.Content)) > c.p.BlobLimit {
						err = fmt.Errorf("%w: the merge is %d bytes, more than the %d any machine would open", errUnusable, len(m.Content), c.p.BlobLimit)
					}
					if err == nil {
						v := Version{Path: path, Parents: slices.Sorted(slices.Values([]string{acc, h}))}
						if !m.Deleted {
							v.Content = seal.Name(s.key, m.Content)
							v.Blob = ledger.BlobName(s.m.Identity.Machine, s.key, m.Content)
							c.cache[v.ID()] = m.Content
						}
						if err := c.add(v); err != nil {
							return err
						}
						conflicted = conflicted || m.Conflicts > 0
						if m.Note != "" {
							c.note(path, m.Note)
						}
						acc = v.ID()
						continue
					}
				}
			}
		}
		if !pathOnly(err) && !errors.Is(err, merge.ErrBinary) {
			return err
		}
		c.note(path, "not merged: "+err.Error())
		c.frozen[path] = true
		return nil
	}
	c.r.Merged = append(c.r.Merged, path)
	if conflicted {
		c.r.Conflicts = append(c.r.Conflicts, path)
	}
	return nil
}

func (c *run) side(id string) (Side, error) {
	content, deleted, err := c.content(context.Background(), id)
	return Side{ID: id, Content: content, Deleted: deleted}, err
}

// plan returns the paths whose single head is not what this machine holds.
func (c *run) plan(paths []string) []string {
	var out []string
	for _, path := range paths {
		if c.frozen[path] {
			continue
		}
		heads := c.s.graph.Heads(path)
		if len(heads) != 1 {
			if len(heads) > 1 {
				c.note(path, "its versions made apart are not merged yet")
			}
			continue
		}
		if heads[0] != c.s.state.Local[path] {
			out = append(out, path)
		}
	}
	return out
}

// checkChanges stops the cycle, before anything is published or written,
// when it would change too many of the files this machine held, or take
// every one of them away.
//
// Found by the first independent review: the share was taken of the files
// left after the deletions made here, and the floor let any memory of up to
// that many files be deleted whole; a machine with 40 memory files whose
// ~/.claude was removed, to reset Claude Code, deleted all 40 on every other
// machine. Found by the second: counting the files on disk let one new file,
// written by Claude Code after the reset, or of the receiving machine's own,
// defeat the rule; and a rename of every file, as when a project's folder
// moves with its memory, was taken for taking every file away, and stopped
// the receiving machine on every cycle. The files counted are now those
// this machine held after the cycle before, and a file is taken away only
// when its content does not come back, under another name, in the same
// cycle.
func (c *run) checkChanges(plan []string) error {
	held := 0
	for _, id := range c.held {
		if c.version(id).Content != "" {
			held++
		}
	}
	if c.p.MaxChanged >= 1 {
		return nil
	}
	// leaving and arriving count, by content, the files the cycle would take
	// away and the files it would bring that were not here.
	leaving, arriving := map[string]int{}, map[string]int{}
	overwritten := 0
	for _, path := range plan {
		head := c.version(c.s.graph.Heads(path)[0])
		f, here := c.disk[path]
		switch {
		case here && head.Content == "":
			leaving[seal.Name(c.s.key, f.Content)]++
		case here:
			overwritten++
		case head.Content != "":
			arriving[head.Content]++
		}
	}
	for _, v := range c.made {
		switch {
		case v.Content == "" && len(v.Parents) == 1:
			leaving[c.version(v.Parents[0]).Content]++
		case v.Content != "" && len(v.Parents) == 0:
			arriving[v.Content]++
		}
	}
	gone := 0
	for content, n := range leaving {
		gone += max(0, n-arriving[content])
	}
	// Found by the third independent review: after a reset, Claude Code
	// writing a project's MEMORY.md anew left 39 of 40 files taken away,
	// short of every one, and the floor let them through.
	if held > 0 && gone >= held {
		return fmt.Errorf("%w: it would take away every one of the %d files here; if that is meant, let it change every file (a share of 1)", ErrTooManyChanges, held)
	}
	if most := max(1, int(c.p.MaxChanged*float64(held))); gone > most {
		return fmt.Errorf("%w: it would take away %d of the %d files here, and at most %d may go; if that is meant, let it change every file (a share of 1)", ErrTooManyChanges, gone, held, most)
	}
	if limit := max(c.p.ChangedFloor, int(c.p.MaxChanged*float64(held))); overwritten+gone > limit {
		return fmt.Errorf("%w: %d files of the %d here, and at most %d may", ErrTooManyChanges, overwritten+gone, held, limit)
	}
	return nil
}

// publish stores the content of every version this cycle made, then the one
// record that names them. The contents are stored several at once: a crash
// meanwhile leaves any of them stored, which the next cycle stores again or
// finds stored.
func (c *run) publish(ctx context.Context) error {
	s := c.s
	if len(c.made) == 0 {
		return nil
	}
	var stored []int
	var contents [][]byte
	for i, v := range c.made {
		if v.Content == "" {
			continue
		}
		content := c.cache[v.ID()]
		if err := s.objects().put(content); err != nil {
			return err
		}
		stored = append(stored, i)
		contents = append(contents, content)
	}
	blobs := make([]string, len(stored))
	done := &steps{crash: c.crash}
	err := each(ctx, len(stored), parallelism, func(ctx context.Context, k int) error {
		blob, err := c.storeBlob(ctx, contents[k])
		if err != nil {
			return err
		}
		blobs[k] = blob
		return done.step("blob")
	})
	if err != nil {
		return err
	}
	for k, i := range stored {
		if blobs[k] != c.made[i].Blob {
			// The record names where the content is: its blob's own name
			// was taken by other content.
			c.made[i].Blob = blobs[k]
			s.graph.setBlob(c.made[i].ID(), blobs[k])
		}
	}
	body, err := json.Marshal(changeBody{Versions: c.made})
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	if err := s.append(ctx, ledger.Change, body); err != nil {
		return err
	}
	c.r.Published = len(c.made)
	var entries []entry
	for path, id := range c.mine {
		entries = append(entries, entry{Path: path, Version: id})
	}
	slices.SortFunc(entries, func(a, b entry) int { return strings.Compare(a.Path, b.Path) })
	if err := s.journal(entries...); err != nil {
		return err
	}
	return c.crash("record")
}

// rehearse reports what publishing and writing would do, doing neither.
func (c *run) rehearse(ctx context.Context, plan []string) (Report, error) {
	c.r.Preview = true
	c.r.Published = len(c.made)
	for i, path := range plan {
		if i%readAhead == 0 {
			c.readAheadOf(ctx, plan[i:min(i+readAhead, len(plan))])
		}
		if _, err := c.tree.Locate(path); err != nil {
			c.note(path, "would not be written: "+err.Error())
			continue
		}
		head := c.s.graph.Heads(path)[0]
		content, deleted, err := c.content(ctx, head)
		switch {
		case pathOnly(err):
			c.note(path, "would not be written: "+err.Error())
		case err != nil:
			return c.r, err
		case deleted:
			if _, here := c.disk[path]; here {
				c.r.Removed = append(c.r.Removed, path)
			}
		default:
			c.r.Written = append(c.r.Written, path)
			c.conflictWritten(path, head, content)
		}
	}
	return c.r, nil
}

// storeBlob stores content and returns the name it is stored at. Sealing
// draws a random nonce, so a blob a stopped cycle already stored holds other
// bytes for the same content; it counts as stored once it opens to that
// content. A name that holds anything else, as a blob the remote damaged, is
// passed by for the next name this machine may store the content at.
func (c *run) storeBlob(ctx context.Context, content []byte) (string, error) {
	s := c.s
	for try := range ledger.BlobTries + 1 {
		if err := ctx.Err(); err != nil {
			return "", err // sealing up to BlobLimit bytes is not done for nothing
		}
		name := ledger.BlobNameAfterTries(s.m.Identity.Machine, s.key, content)
		if try < ledger.BlobTries {
			name = ledger.BlobNameTry(s.m.Identity.Machine, s.key, content, try)
		}
		sealed, err := ledger.SealBlob(s.key, s.state.Epoch, name, content)
		if err != nil {
			return "", err
		}
		err = s.m.Remote.Put(ctx, name, sealed)
		if err == nil {
			return name, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		have, err := s.m.Remote.Get(ctx, name, ledger.SealedLimit(c.p.BlobLimit))
		if err == nil {
			if got, err := ledger.OpenBlob(s.key, s.state.Epoch, name, have, c.p.BlobLimit); err == nil && bytes.Equal(got, content) {
				return name, nil
			}
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("%w: every name this machine tried for one content holds other content", remote.ErrConflict)
}

// write puts the head of path on this machine's disk, but only if the file
// still holds what the scan read: a file changed meanwhile, by Claude Code
// writing it, is left for the next cycle, which takes the change in. The
// window between that check and the rename remains.
func (c *run) write(ctx context.Context, path string) error {
	s := c.s
	head := s.graph.Heads(path)[0]
	disk, err := c.tree.Locate(path)
	if err != nil {
		c.note(path, "not written: "+err.Error())
		return nil //nolint:nilerr // a path this machine cannot hold is noted; the others go on
	}
	content, deleted, err := c.content(ctx, head)
	if pathOnly(err) {
		c.note(path, "not written: "+err.Error())
		return nil
	}
	if err != nil {
		return err
	}
	scanned, wasHere := c.disk[path]
	// Everything slow is done before the check: the copy of what is about to
	// be replaced, and the new file written and flushed beside it. Between
	// the check and the rename nothing is left but the two.
	if wasHere {
		if err := s.objects().put(scanned.Content); err != nil {
			return err
		}
	}
	var pending *atomicfile.Pending
	if !deleted {
		if err := os.MkdirAll(filepath.Dir(disk), 0o700); err != nil {
			c.note(path, "not written: "+err.Error())
			return nil //nolint:nilerr // a folder that cannot be made here is noted; the others go on
		}
		if pending, err = atomicfile.Prepare(disk, content); err != nil {
			c.note(path, "not written: "+err.Error())
			return nil //nolint:nilerr // a file that cannot be written now is noted and tried next cycle
		}
	}
	abort := func() {
		if pending != nil {
			pending.Abort()
		}
	}
	current, err := atomicfile.ReadFile(disk)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		abort()
		c.note(path, "not written: "+err.Error())
		return nil
	}
	if exists != wasHere || (exists && !bytes.Equal(current, scanned.Content)) {
		abort()
		if exists && !wasHere {
			if other, ok := alias(disk); ok {
				if !deleted {
					c.note(path, "not written: this file system takes its name for "+other+", another file here, and cannot hold both")
					return nil
				}
				// The file of this name is not here, only the other: its
				// deletion is done. Found by the second independent review:
				// it was noted on every cycle, forever.
				s.state.Local[path] = head
				return s.journal(entry{Path: path, Version: head})
			}
		}
		c.note(path, "changed while this cycle ran; left for the next")
		return nil
	}
	switch {
	case deleted && exists:
		if err := os.Remove(disk); err != nil {
			c.note(path, "not removed: "+err.Error())
			return nil //nolint:nilerr // a file that cannot be removed now is noted and tried next cycle
		}
		c.r.Removed = append(c.r.Removed, path)
	case !deleted:
		if err := pending.Commit(); err != nil {
			c.note(path, "not written: "+err.Error())
			return nil //nolint:nilerr // a file that cannot be written now is noted and tried next cycle
		}
		c.r.Written = append(c.r.Written, path)
		c.conflictWritten(path, head, content)
	}
	s.state.Local[path] = head
	if err := s.journal(entry{Path: path, Version: head}); err != nil {
		return err
	}
	return c.crash("write")
}

// alias returns the name of the file the system opens for disk, when that is
// not disk's own name: a name differing only in case, where case is ignored;
// an 8.3 short name; a name in another Unicode form. Such a file is another
// file of the tree, and the two cannot both be held here.
//
// Found by the independent review: two memory files whose names differ only
// in case, as a Linux machine holds them, reached a Windows machine, where
// the second can never be written; every idle cycle said it had changed while
// the cycle ran, which nothing had.
func alias(disk string) (string, bool) {
	dir, base := filepath.Dir(disk), filepath.Base(disk)
	target, err := os.Stat(disk)
	if err != nil {
		return "", false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if e.Name() == base {
			return "", false
		}
	}
	for _, e := range entries {
		if info, err := os.Stat(filepath.Join(dir, e.Name())); err == nil && os.SameFile(info, target) {
			return e.Name(), true
		}
	}
	return "", false
}

// content returns a version's content, or that it deletes its file: from
// what this cycle made, from this machine's store, or from the remote.
func (c *run) content(ctx context.Context, id string) ([]byte, bool, error) {
	if data, ok := c.cache[id]; ok {
		return data, false, nil
	}
	s := c.s
	v, ok := s.graph.Version(id)
	if !ok {
		return nil, false, fmt.Errorf("reconcile: version %s is not known", short(id))
	}
	if v.Content == "" {
		return nil, true, nil
	}
	if data, ok := s.objects().get(v.Content); ok {
		c.cache[id] = data
		return data, false, nil
	}
	sealed, err := c.get(ctx, v.Blob)
	// Anything else that keeps a blob from being read, as a folder or a link
	// planted where it belongs, stops its path only: found by the second
	// independent review, a blob replaced by a folder stopped every cycle.
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, errWaiting
	case err != nil:
		return nil, false, fmt.Errorf("%w: %w", errUnusable, err)
	}
	data, err := ledger.OpenBlob(s.key, s.state.Epoch, v.Blob, sealed, c.p.BlobLimit)
	if err != nil {
		return nil, false, fmt.Errorf("%w: %w", errUnusable, err)
	}
	if seal.Name(s.key, data) != v.Content {
		return nil, false, fmt.Errorf("%w: %w: blob %s is not the content of version %s", errUnusable, ErrTampered, v.Blob, short(id))
	}
	if !c.preview {
		if err := s.objects().put(data); err != nil {
			return nil, false, err
		}
	}
	c.cache[id] = data
	return data, false, nil
}

// otherGeneses reports every log in the remote that is no member's and
// opens with a genesis of its own. Found by the independent review: through
// a folder a file-sync tool copies, two machines can each run Init before
// either's genesis reaches the other, and from then on keep two remotes in
// one folder, every cycle clean on both. Nothing can stop that beforehand
// through such a tool; it is said on every cycle until one of them leaves.
//
// Found by the third independent review: every cycle listed all of logs/,
// every record of every machine, so one folder there that could not be
// listed stopped every cycle on every machine, and the names held grew with
// the history, or with what a remote planted. Only the first level is read
// now, one folder for each machine, within a bound; and since this only
// says something, anything that keeps it from looking is said, never a stop.
func (c *run) otherGeneses(ctx context.Context) {
	s := c.s
	machines, err := s.m.Remote.Dirs(ctx, "logs", maxLogs)
	if err != nil {
		c.r.Notes = append(c.r.Notes, "the remote's logs could not be looked through for machines that are not members: "+err.Error())
		return
	}
	seen := map[string]bool{}
	for _, machine := range machines {
		if _, member := s.state.Members[machine]; member || !machineName.MatchString(machine) {
			continue
		}
		seen[machine] = true
		// Found by the second independent review: each log a remote plants
		// cost a read of up to a record's size on every cycle, and a remote
		// may plant any number. A genesis is read within its own size, and
		// only the first few strangers are looked at.
		if len(seen) > maxStrangers {
			continue
		}
		object, err := s.m.Remote.Get(ctx, ledger.Name(machine, 1), maxGenesis)
		if err != nil {
			continue
		}
		if r, err := ledger.Peek(object); err == nil && r.Kind == ledger.Genesis && r.Machine == machine {
			c.r.Notes = append(c.r.Notes, "machine "+machine+" made a remote of its own in this folder: two machines ran init here, and each keeps its own; one of them must leave this folder and join the other")
		}
	}
}

// maxStrangers is how many logs of machines that are not members a cycle
// looks at to tell whether one made a remote of its own.
const maxStrangers = 8

// maxLogs is the most machines' logs a remote is looked through for: far
// more machines than a person keeps the same.
const maxLogs = 1024

// isUnknown tells whether what is at path here could not be told.
func (c *run) isUnknown(path string) bool {
	for _, u := range c.unknown {
		if u == path || (strings.HasSuffix(u, "/") && strings.HasPrefix(path, u)) {
			return true
		}
	}
	return false
}

func (c *run) version(id string) Version {
	v, _ := c.s.graph.Version(id)
	return v
}

func (c *run) note(path, what string) {
	c.r.Notes = append(c.r.Notes, path+": "+what)
}

func (s *session) objects() objects {
	return objects{dir: filepath.Join(s.m.State, objectsDir), key: s.key}
}
