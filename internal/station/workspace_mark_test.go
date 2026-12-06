package station

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Init and join mark each machine's root, so its cycles run; a leave of the
// workspace group takes this machine's marker away, and leaves another's.
func TestInitAndJoinMarkTheRootAndALeaveUnmarksIt(t *testing.T) {
	t.Parallel()
	laptop, pc := machineAt(t), machineAt(t)
	_, laptopRoot, pcRoot := bothGroups(t, laptop, pc)
	for _, root := range []string{laptopRoot, pcRoot} {
		if _, err := os.Stat(filepath.Join(root, workspace.RootMarker)); err != nil {
			t.Errorf("no marker in %s: %v", root, err)
		}
	}
	if _, err := pc.workspaceSync(ctx); err != nil {
		t.Fatalf("a cycle on the PC's marked root: %v", err)
	}
	if _, _, err := pc.Workspace().Leave(ctx, nil, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(pcRoot, workspace.RootMarker)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the PC's marker after its leave: %v", err)
	}
	if _, err := os.Stat(filepath.Join(laptopRoot, workspace.RootMarker)); err != nil {
		t.Errorf("the laptop's marker after the PC's leave: %v", err)
	}
}

// Mark judges the root first, as init did: a root fallen in a repository
// is not marked. And a root not marked stops the cycle until marked.
func TestMarkJudgesTheRootFirst(t *testing.T) {
	t.Parallel()
	laptop, pc := machineAt(t), machineAt(t)
	_, _, pcRoot := bothGroups(t, laptop, pc)
	if err := os.Remove(filepath.Join(pcRoot, workspace.RootMarker)); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.workspaceSync(ctx); !errors.Is(err, reconcile.ErrRoot) {
		t.Fatalf("a cycle on a root not marked: %v", err)
	}
	if err := os.Mkdir(filepath.Join(filepath.Dir(pcRoot), ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if r, err := pc.MarkWorkspace(ctx, true); err == nil || !strings.Contains(err.Error(), "a repository") || r.Marked {
		t.Errorf("a root in a repository marked: %+v, %v", r, err)
	}
	if err := os.Remove(filepath.Join(filepath.Dir(pcRoot), ".git")); err != nil {
		t.Fatal(err)
	}
	if r, err := pc.MarkWorkspace(ctx, false); err != nil || !r.Marked {
		t.Fatalf("a sound root: %+v, %v", r, err)
	}
	if _, err := pc.workspaceSync(ctx); err != nil {
		t.Errorf("a cycle once marked: %v", err)
	}
}
