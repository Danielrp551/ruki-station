package reconcile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The workspace root's marker (design, step 9, revision item 6, after the
// review of its design, finding 7): the file workspace.RootMarker in the
// root names the group, this machine, and a cycle: the number this
// machine's state held when its last cycle began. A cycle reads it before
// it writes anything, the ignore file included, writes it with the state's
// number if it trails by one, then saves its own number, one more, before
// it touches the root. So the marker trails the state by one between
// cycles, never runs ahead of it, and a cycle that changed the root, even
// one stopped midway, left the state two past any marker from before it.
// A cycle stops when the root is not this machine's as it last left it: a
// root
// moved, emptied or not mounted never has its files taken for deleted, a
// copy of another member's root never publishes that machine's files as
// this one's, and a root restored from a backup never takes the group back
// to the backup.

// ErrRoot reports a workspace root that is not this machine's as it last
// left it: a cycle stops at it, nothing written, nothing published.
var ErrRoot = errors.New("reconcile: the workspace root is not as this machine last left it")

// ErrMarkDoubt reports a root that MarkRoot would mark only with force: it
// may not be this machine's as it last left it.
var ErrMarkDoubt = errors.New("reconcile: the workspace root may not be this machine's as it last left it")

// maxRootMark is the most bytes a root's marker may hold.
const maxRootMark = 4 << 10

// rootMark is what a root's marker says.
type rootMark struct {
	Format  int    `json:"format"`
	Group   string `json:"group"`
	Machine string `json:"machine"`
	// Cycle is the last cycle this machine saved when it was written.
	Cycle uint64 `json:"cycle"`
}

// readRootMark reads root's marker; found is false when there is none.
func readRootMark(root string) (m rootMark, found bool, err error) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(root, workspace.RootMarker), maxRootMark)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return rootMark{}, false, nil
	case err != nil:
		return rootMark{}, true, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return rootMark{}, true, fmt.Errorf("it does not read: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return rootMark{}, true, errors.New("it holds more than a marker")
	}
	if m.Format != 1 || m.Group == "" || m.Machine == "" {
		return rootMark{}, true, errors.New("it is not a marker this program writes")
	}
	return m, true, nil
}

// writeRootMark writes m as root's marker, in one step.
func writeRootMark(root string, m rootMark) error {
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	if err := atomicfile.Replace(filepath.Join(root, workspace.RootMarker), append(data, '\n')); err != nil {
		return fmt.Errorf("reconcile: the workspace root's marker cannot be written: %w", err)
	}
	return nil
}

// doubt returns why m, read from root (found, err), says the root is not
// this machine's as it last left it, or "" when it is: of this group and
// machine, of the number the state holds (as mark leaves it) or the one
// before (as a cycle leaves it, stopped or not).
func (s *session) doubt(m rootMark, found bool, err error) string {
	saved := s.state.Cycle
	switch {
	case err != nil:
		return fmt.Sprintf("its marker %s cannot be read: %v", workspace.RootMarker, err)
	case !found:
		return fmt.Sprintf("it has no marker %s: a root moved, emptied, or on a drive not mounted", workspace.RootMarker)
	case m.Group != s.ownGroup():
		return "its marker names another group: a root of another group"
	case m.Machine != s.m.Identity.Machine:
		if _, ok := s.state.Members[m.Machine]; ok {
			return fmt.Sprintf("its marker names machine %s: a copy of that member's root", m.Machine)
		}
		return fmt.Sprintf("its marker names machine %s, not a member here", m.Machine)
	case m.Cycle == saved || saved > 0 && m.Cycle == saved-1:
		return ""
	case m.Cycle < saved:
		return fmt.Sprintf("its marker is of this machine's cycle %d, and this machine has saved cycle %d: a root restored from a backup", m.Cycle, saved)
	}
	return fmt.Sprintf("its marker is of this machine's cycle %d, past the %d this machine has saved: this machine's state restored from a backup", m.Cycle, saved)
}

// checkRoot reads the root's marker before the cycle writes anything, and
// stops the cycle (ErrRoot) when the root is not this machine's as it last
// left it. A marker one behind the state is written with the state's number
// at once, before the cycle saves its own: it trails by one again.
func (c *wrun) checkRoot() error {
	s := c.s
	m, found, err := readRootMark(c.p.Root)
	// A preview runs on a copy of the state, beside cycles that go on: a
	// marker of this machine and group a cycle moved past the copy is the
	// root as it is (found by the independent review of step 12b: it was
	// taken for a root restored, or a state).
	if c.preview && c.aheadOfCopy(m, found, err, s.state.Cycle) {
		c.mark = m
		return nil
	}
	if why := s.doubt(m, found, err); why != "" {
		return fmt.Errorf("%w: %s: %s. Nothing was written or published. If it is this machine's root as it was, `ruki-station workspace mark` compares it with what this machine last saw there, and marks it", ErrRoot, c.p.Root, why)
	}
	if m.Cycle != s.state.Cycle && !c.preview {
		m.Cycle = s.state.Cycle
		if err := writeRootMark(c.p.Root, m); err != nil {
			return err
		}
	}
	c.mark = m
	return nil
}

// rootStill tells, before the cycle publishes or writes, that the root's
// marker is as the cycle read or wrote it: a root swapped while the cycle
// ran (a drive changed, a folder put in its place) stops it.
func (c *wrun) rootStill() error {
	m, found, err := readRootMark(c.p.Root)
	if c.preview && c.aheadOfCopy(m, found, err, c.mark.Cycle) {
		return nil
	}
	if err != nil || !found || m != c.mark {
		return fmt.Errorf("%w: %s: its marker %s changed while the cycle ran. Nothing more was written or published", ErrRoot, c.p.Root, workspace.RootMarker)
	}
	return nil
}

// MarkReport is what marking a workspace root found there.
type MarkReport struct {
	// Cached is how many files this machine last saw in the root: Here
	// are there with the size and time it saw, Missing are gone, Changed
	// differ, or cannot be asked.
	Cached, Here, Missing, Changed int
	// Doubts are why the root may not be this machine's as it last left
	// it; each asks for force.
	Doubts []string
	// Marked is set when the marker was written.
	Marked bool
	// Unapproved is set when a root marked with force, in doubt, took back
	// the approval this machine had: what it holds is to be previewed and
	// approved again before a cycle runs (design, step 12, R14).
	Unapproved bool
}

// MarkRoot writes the marker of root, this machine's workspace root, once
// the root is compared with what this machine last saw there (design, step
// 9, revision item 6): the marker found there, and the files the last scan
// kept, there with the size and time it saw. A root that may not be this
// machine's as it last left it (fewer than nine in ten of those files as
// they were, a marker of another group or member, or of a cycle this
// machine did not leave it at) is marked only with force: found by the
// review of the design (finding 7), a mark that only checked the root
// undid the guard the marker is. The root's other checks are the station's.
func MarkRoot(ctx context.Context, m Machine, root string, force bool) (MarkReport, error) {
	var r MarkReport
	if m.Class != ledger.Workspace {
		return r, fmt.Errorf("reconcile: only a workspace root is marked, not the %s", className(m.Class))
	}
	if !filepath.IsAbs(root) {
		return r, fmt.Errorf("reconcile: the workspace root must be an absolute path, got %q", root)
	}
	s, err := open(m)
	if err != nil {
		return r, err
	}
	defer s.close()
	// No marker is no doubt by itself: a fresh machine has none, and a root
	// emptied shows in its files.
	if mk, found, err := readRootMark(root); found || err != nil {
		if why := s.doubt(mk, found, err); why != "" {
			r.Doubts = append(r.Doubts, why)
		}
	}
	files := s.store.lastScan().Files
	r.Cached = len(files)
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return r, err
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(f.Path)))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			r.Missing++
		case err != nil, !info.Mode().IsRegular(), info.Size() != f.Size, info.ModTime().UnixNano() != f.ModTime:
			r.Changed++
		default:
			r.Here++
		}
	}
	if r.Cached > 0 && r.Here*10 < r.Cached*9 {
		r.Doubts = append(r.Doubts, fmt.Sprintf("of the %d files this machine last saw there, %d are as it saw them, %d missing, %d changed: an empty folder, another one, or one restored from a backup", r.Cached, r.Here, r.Missing, r.Changed))
	}
	if len(r.Doubts) > 0 && !force {
		return r, fmt.Errorf("%w: %s: %s. Look at it; once sure it is this machine's root to synchronize as it is, mark it with force: what it holds then goes to every machine, once a new preview of it is approved", ErrMarkDoubt, root, strings.Join(r.Doubts, "; "))
	}
	// A root in doubt, marked all the same, is no root an approval was
	// given for: its preview is to be approved again.
	if len(r.Doubts) > 0 && s.state.Approved != "" {
		if err := s.store.keepApproved(nil); err != nil {
			return r, err
		}
		s.state.Approved, s.state.ApprovedAt = "", 0
		if err := s.save(); err != nil {
			return r, err
		}
		r.Unapproved = true
	}
	if err := writeRootMark(root, rootMark{Format: 1, Group: s.ownGroup(), Machine: m.Identity.Machine, Cycle: s.state.Cycle}); err != nil {
		return r, err
	}
	r.Marked = true
	return r, nil
}

// UnmarkRoot removes root's marker when it names machine: a machine that
// left its workspace group leaves no marker that would stop a later group.
func UnmarkRoot(root, machine string) error {
	m, found, err := readRootMark(root)
	if err != nil || !found || m.Machine != machine {
		return nil //nolint:nilerr // a marker not this machine's, or unreadable, is left as it is
	}
	if err := os.Remove(filepath.Join(root, workspace.RootMarker)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("reconcile: the workspace root's marker cannot be removed: %w", err)
	}
	return nil
}

// aheadOfCopy tells, in a preview, whether the root's marker is this
// machine's and group's, of a cycle at or past cycle: a cycle that ran
// beside the preview moved it on.
func (c *wrun) aheadOfCopy(m rootMark, found bool, err error, cycle uint64) bool {
	return err == nil && found && m.Format == 1 && m.Group == c.s.ownGroup() && m.Machine == c.s.m.Identity.Machine && m.Cycle >= cycle
}
