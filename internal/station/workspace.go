package station

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/workspace"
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
func (s Station) InitWorkspace(ctx context.Context, w Where, root string) (string, error) {
	ws := s.Workspace()
	root, err := ws.checkRoot(root, ws.folders(w)...)
	if err != nil {
		return "", err
	}
	return ws.initGroup(ctx, w, root)
}

// RequestWorkspace asks to let this machine into the workspace group whose
// remote is w, with root as its workspace root, and returns its id and
// fingerprint.
func (s Station) RequestWorkspace(ctx context.Context, w Where, root string) (machine, fingerprint string, err error) {
	ws := s.Workspace()
	root, err = ws.checkRoot(root, ws.folders(w)...)
	if err != nil {
		return "", "", err
	}
	return ws.requestGroup(ctx, w, root)
}

// recordedFolders returns the folder remotes of this machine's groups.
func (s Station) recordedFolders() []string {
	var dirs []string
	for _, g := range []Station{s, s.other()} {
		if c, err := g.recorded(); err == nil && c.Folder != "" {
			dirs = append(dirs, c.Folder)
		}
	}
	return dirs
}

// JoinWorkspace finishes letting this machine into its workspace group, once
// enrolled by the machine whose fingerprint is given, in the group whose
// code was read on that machine's screen.
func (s Station) JoinWorkspace(ctx context.Context, fingerprint, group string) error {
	ws := s.Workspace()
	id, err := ws.identity(false)
	if err != nil {
		return err
	}
	m, err := ws.machine(id)
	if err != nil {
		return err
	}
	return reconcile.JoinWorkspace(ctx, m, fingerprint, group)
}

// folders returns the folder remotes a root must keep clear of: w's, and
// the other group's.
func (s Station) folders(w Where) []string {
	var dirs []string
	if w.Folder != "" {
		dirs = append(dirs, w.Folder)
	}
	if c, err := s.other().recorded(); err == nil && c.Folder != "" {
		dirs = append(dirs, c.Folder)
	}
	return dirs
}

// workspaceSync runs one cycle of the workspace group. It stays unexported,
// and no command runs it, until step 12 gives it the approval of a preview
// of what a first cycle would send (09 K): the bucket never deletes. Found
// by the independent review of step 8's design: exported, nothing but the
// commands wired kept a first upload from happening.
func (s Station) workspaceSync(ctx context.Context) (reconcile.WorkspaceReport, error) {
	ws := s.Workspace()
	m, err := ws.member()
	if err != nil {
		return reconcile.WorkspaceReport{}, err
	}
	root, err := s.Root()
	if err != nil {
		return reconcile.WorkspaceReport{}, err
	}
	// The root as init judged it, each cycle: a folder above it may have
	// become a repository, a profile may lead into it (found by the
	// independent review of step 8b). The scan judges the folders above it
	// again, and this machine's folders it does not know.
	if _, err := ws.checkRoot(root, ws.recordedFolders()...); err != nil {
		return reconcile.WorkspaceReport{}, err
	}
	rules, err := readRules(root)
	if err != nil {
		return reconcile.WorkspaceReport{}, err
	}
	return reconcile.WorkspaceCycle(ctx, m, reconcile.WorkspacePolicy{Root: root, Rules: rules, BlobLimit: WorkspaceBlobLimit, Deadline: WorkspaceDeadline})
}

// maxIgnoreFile is the most bytes an ignore file may hold: it arrives from
// other machines, and holds at most a thousand rules.
const maxIgnoreFile = 1 << 20

// readRules reads the rules of the root's ignore file, none when there is
// none. A rule not taken stops the cycle: it may have been meant to leave
// out what would otherwise go up, for good.
func readRules(root string) (workspace.Rules, error) {
	path := filepath.Join(root, workspace.IgnoreFile)
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return workspace.Rules{}, nil
	case err != nil:
		return workspace.Rules{}, fmt.Errorf("station: %w", err)
	case !info.Mode().IsRegular():
		return workspace.Rules{}, fmt.Errorf("station: %s is not a plain file", path)
	case info.Size() > maxIgnoreFile:
		return workspace.Rules{}, fmt.Errorf("station: %s holds %d bytes, more than the %d an ignore file may", path, info.Size(), maxIgnoreFile)
	}
	data, err := atomicfile.ReadFile(path)
	if err != nil {
		return workspace.Rules{}, fmt.Errorf("station: %w", err)
	}
	rules, errs := workspace.ParseRules(data)
	if len(errs) > 0 {
		return workspace.Rules{}, fmt.Errorf("station: %s: %w; fix it before synchronizing", path, errors.Join(errs...))
	}
	return rules, nil
}

// WorkspaceStatus is what this machine knows of its workspace group.
type WorkspaceStatus struct {
	Status
	Root string
	// Asked is set while this machine has asked to join and has not joined:
	// it waits for a member to enroll it, then for join here; only Machine,
	// Fingerprint, Remote and Root are said.
	Asked bool
}

// WorkspaceStatus returns what this machine knows of its workspace group,
// from its own state, read without the lock: a workspace cycle holds it for
// minutes.
func (s Station) WorkspaceStatus() (WorkspaceStatus, error) {
	ws := s.Workspace()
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
	return WorkspaceStatus{Status: st, Root: root}, nil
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
