package station

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// The workspace group (design, step 8): the files under a root, C:\src,
// outside git, in a group of their own beside memory's. Its remote, its
// secret, its state and its root are kept in the workspace folder; its
// requests, enrollments and leave are memory's, on that folder.

// WorkspaceBlobLimit is the largest workspace file synchronized: larger ones
// are left out, said (owner's decision, 09).
const WorkspaceBlobLimit = 64 << 20

// WorkspaceDeadline is how long a workspace cycle may run before it stops
// between durable steps; the system stops a scheduled task at 10 minutes.
const WorkspaceDeadline = 8 * time.Minute

// InitWorkspace makes w a remote of the workspace group, with this machine
// as its first member and root as its workspace root, and returns this
// machine's fingerprint.
//
// The root is then marked as this machine's (reconcile.MarkRoot): a root
// that may not be this machine's as it was is left unmarked, the group set
// up all the same, and the error says so (reconcile.ErrMarkDoubt).
//
// A group whose root is fixed (the config group's) is given none: root is
// "", and the group's own is made and taken (design 28).
func (s Station) InitWorkspace(ctx context.Context, w Where, root string) (string, error) {
	ws := s.rooted()
	root, made, err := ws.rootFor(root)
	if err != nil {
		return "", err
	}
	if root, err = ws.checkRoot(root, ws.folders(w)...); err != nil {
		unmake(made)
		return "", err
	}
	fp, err := ws.initGroup(ctx, w, root)
	if err != nil {
		ws.unmakeUnlessSetUp(made)
		return "", err
	}
	return fp, ws.markRoot(ctx, root)
}

// markRoot marks root as this group's machine's, once it has a state, after
// the root's checks: found by the independent review of step 9b1, join
// marked a root judged only at request, maybe days before, which had since
// fallen in a repository.
func (s Station) markRoot(ctx context.Context, root string) error {
	m, err := s.member()
	if err != nil {
		return err
	}
	if _, err = s.checkRoot(root, s.recordedFolders()...); err == nil {
		_, err = reconcile.MarkRoot(ctx, m, root, false)
	}
	if err != nil {
		return fmt.Errorf("station: the %s group is set up; its root is not marked, so no cycle runs there until it is: %w", s.groupName(), err)
	}
	return nil
}

// MarkWorkspace marks this machine's workspace root as its own, after the
// root's checks, once compared with what this machine last saw there; force
// marks a root that may not be this machine's as it last left it
// (reconcile.MarkRoot, design, step 9). A cycle stops at a root not marked.
func (s Station) MarkWorkspace(ctx context.Context, force bool) (reconcile.MarkReport, error) {
	ws := s.rooted()
	m, err := ws.member()
	if err != nil {
		return reconcile.MarkReport{}, err
	}
	root, err := s.Root()
	if err != nil {
		return reconcile.MarkReport{}, err
	}
	if _, err := ws.checkRoot(root, ws.recordedFolders()...); err != nil {
		return reconcile.MarkReport{}, err
	}
	var r reconcile.MarkReport
	err = s.asPerson(ctx, nil, func() error {
		var err error
		r, err = reconcile.MarkRoot(ctx, m, root, force)
		return err
	})
	return r, err
}

// RequestWorkspace asks to let this machine into the workspace group whose
// remote is w, with root as its workspace root, and returns its id and
// fingerprint.
// A group whose root is fixed is given none, as InitWorkspace says.
func (s Station) RequestWorkspace(ctx context.Context, w Where, root string) (machine, fingerprint string, err error) {
	ws := s.rooted()
	root, made, err := ws.rootFor(root)
	if err != nil {
		return "", "", err
	}
	if root, err = ws.checkRoot(root, ws.folders(w)...); err != nil {
		unmake(made)
		return "", "", err
	}
	machine, fingerprint, err = ws.requestGroup(ctx, w, root)
	if err != nil {
		ws.unmakeUnlessSetUp(made)
	}
	return machine, fingerprint, err
}

// recordedFolders returns the folder remotes of this machine's groups.
func (s Station) recordedFolders() []string {
	var dirs []string
	for _, g := range append([]Station{s}, s.others()...) {
		if c, err := g.recorded(); err == nil && c.Folder != "" {
			dirs = append(dirs, c.Folder)
		}
	}
	return dirs
}

// JoinWorkspace finishes letting this machine into its workspace group, once
// enrolled by the machine whose fingerprint is given, in the group whose
// code was read on that machine's screen, and marks its root as
// InitWorkspace does.
func (s Station) JoinWorkspace(ctx context.Context, fingerprint, group string) error {
	ws := s.rooted()
	id, err := ws.identity(false)
	if err != nil {
		return err
	}
	m, err := ws.machine(id)
	if err != nil {
		return err
	}
	if err := reconcile.JoinWorkspace(ctx, m, fingerprint, group); err != nil {
		return err
	}
	// Marked as init marks it: a root that may not be this machine's is
	// said, the join standing.
	root, err := s.Root()
	if err != nil {
		return err
	}
	return ws.markRoot(ctx, root)
}

// folders returns the folder remotes a root must keep clear of: w's, and
// the other group's.
func (s Station) folders(w Where) []string {
	var dirs []string
	if w.Folder != "" {
		dirs = append(dirs, w.Folder)
	}
	for _, o := range s.others() {
		if c, err := o.recorded(); err == nil && c.Folder != "" {
			dirs = append(dirs, c.Folder)
		}
	}
	return dirs
}

// WorkspaceStatus is what this machine knows of its workspace group.
type WorkspaceStatus struct {
	Status
	Root string
	// Asked is set while this machine has asked to join and has not joined:
	// it waits for a member to enroll it, then for join here; only Machine,
	// Fingerprint, Remote and Root are said.
	Asked bool
	// Last is what the last cycle that returned did, when HasLast; LastErr
	// says a result that does not read (design, step 13, R12).
	Last    reconcile.CycleResult
	HasLast bool
	LastErr error
	// UnderWay is set while a cycle's mark is there: one runs now, or one
	// did not end; Began is when it began, zero for a mark that does not
	// read.
	UnderWay bool
	Began    time.Time
	// KeyConflicts are, for the config group, the settings in conflict in
	// the declarations under its root, read from the root's files (design
	// 28, R9, R12).
	KeyConflicts []KeyConflict
}

// WorkspaceStatus returns what this machine knows of its workspace group,
// from its own state, read without the lock: a workspace cycle holds it for
// minutes.
func (s Station) WorkspaceStatus() (WorkspaceStatus, error) {
	ws := s.rooted()
	id, err := ws.identity(false)
	if err != nil {
		return WorkspaceStatus{}, err
	}
	c, err := ws.recorded()
	if err != nil {
		return WorkspaceStatus{}, err
	}
	root, err := s.Root()
	if err != nil {
		return WorkspaceStatus{}, err
	}
	if !reconcile.Joined(ws.stateDir()) {
		st := Status{Remote: c.where().String()}
		st.Machine, st.Fingerprint = id.Machine, id.Public().Fingerprint()
		return WorkspaceStatus{Status: st, Root: root, Asked: true}, nil
	}
	st, err := ws.Status()
	if err != nil {
		return WorkspaceStatus{}, err
	}
	w := WorkspaceStatus{Status: st, Root: root}
	w.Last, w.HasLast, w.LastErr = reconcile.LastCycle(ws.stateDir())
	w.Began, w.UnderWay = reconcile.CycleUnderWay(ws.stateDir())
	if ws.info().class == ledger.Config {
		w.KeyConflicts = keyConflicts(root)
	}
	return w, nil
}

// ErrBusy is memory's group held by a cycle throughout a status's tries.
var ErrBusy = errors.New("station: memory's group is busy now, a cycle holds its lock: run status again")

// statusTries is how often a status of memory's group, said beside the
// workspace group's, tries its lock, lockWait apart, before it says the
// group is busy: a memory cycle holds it a moment, and a status does not
// wait long (design, step 13, R12).
const statusTries = 10

// StatusNow returns memory's status as Status does, trying its lock a few
// times; ErrBusy when a cycle holds it throughout.
func (s Station) StatusNow() (Status, error) {
	for try := 1; ; try++ {
		st, err := s.Status()
		switch {
		case !errors.Is(err, lockfile.ErrHeld):
			return st, err
		case try == statusTries:
			return Status{}, ErrBusy
		}
		time.Sleep(lockWait)
	}
}

// Lists tells whether this group's state lists machine as a member that has
// neither left nor been taken away: a leave that took a machine away from
// the other group says whether this one still has it (design, step 8,
// revision item 8). A group not set up lists none. Memory's state is read
// under its lock, which a cycle holds a moment: it is waited for, and an
// error says it could not be told (found by the independent review of step
// 8b, which had a held lock read as a no).
func (s Station) Lists(machine string) (bool, error) {
	var st Status
	var err error
	for try := 1; ; try++ {
		st, err = s.Status()
		if !errors.Is(err, lockfile.ErrHeld) || try == lockTries {
			break
		}
		time.Sleep(lockWait)
	}
	switch {
	case errors.Is(err, ErrNotSetUp), errors.Is(err, reconcile.ErrNoState):
		return false, nil
	case err != nil:
		return false, err
	}
	for _, m := range st.Members {
		if m.Machine == machine && !m.TakenAway && !m.Left {
			return true, nil
		}
	}
	return false, nil
}

// maxDeclaration is the largest declaration a status reads: they are a few
// kilobytes.
const maxDeclaration = 16 << 20

// KeyConflict is a setting in conflict in the declaration File, below the
// config root.
type KeyConflict struct {
	File string
	decl.Conflict
}

// keyConflicts lists the settings in conflict in the declarations under
// root: from the files, never the store, so that a status of an older
// program reads the same store (design 28, "Conflicts, status and
// resolve"). A file that does not read is left to the cycle, which holds it
// and says why.
func keyConflicts(root string) []KeyConflict {
	var out []KeyConflict
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil //nolint:nilerr // a folder that does not read is the cycle's to say
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || !decl.Declaration(filepath.ToSlash(rel)) {
			return nil //nolint:nilerr // not a declaration
		}
		data, err := atomicfile.ReadFileLimit(p, maxDeclaration)
		if err != nil {
			return nil //nolint:nilerr // the cycle says it
		}
		if cs, err := decl.Conflicts(filepath.ToSlash(rel), data); err == nil {
			for _, c := range cs {
				out = append(out, KeyConflict{File: filepath.ToSlash(rel), Conflict: c})
			}
		}
		return nil
	})
	return out
}
