package station

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Tests of the independent review of step 9b1, the root's marker, taken in:
// each showed a defect, fixed since, and its comment says the defect as it
// was.

// Defect: a workspace leave stopped after it moved the root's record
// (root.json) aside, before it took its mark away, is finished by running it
// again, but that run reads the root from the record already moved, finds
// none, and leaves this machine's marker in the root. The next group this
// machine starts or joins at that root is refused its mark ("its marker
// names another group") and told to mark with force.
func TestALeaveFinishedAfterAStopTakesTheMarkerAway(t *testing.T) {
	t.Parallel()
	laptop, pc := machineAt(t), machineAt(t)
	_, _, pcRoot := bothGroups(t, laptop, pc)
	ws := pc.Workspace()
	m, err := ws.member()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reconcile.Leave(ctx, m, nil, ""); err != nil {
		t.Fatal(err)
	}
	// The leave's moves, all made, as moveAside makes them; stopped before
	// its mark is taken away.
	mark, err := ws.newLeaving(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(mark.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range ws.leftParts() {
		if !present(p) {
			continue // a part never made, as a preview's
		}
		if err := os.Rename(p, filepath.Join(mark.Dir, filepath.Base(p))); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := ws.Leave(ctx, nil, "", false); err != nil {
		t.Fatalf("finishing the leave: %v", err)
	}
	if _, err := os.Stat(filepath.Join(pcRoot, workspace.RootMarker)); err == nil {
		t.Error("the leave, finished, left this machine's marker in its root")
	}
	if _, err := pc.InitWorkspace(ctx, Folder(t.TempDir()), pcRoot); errors.Is(err, reconcile.ErrMarkDoubt) {
		t.Errorf("a new group at the root the machine left: %v", err)
	}
}

// Defect: join marks the root without the root's checks (the design has
// the station judge the root before MarkRoot, as MarkWorkspace does). The
// root was judged at request, maybe days before: a root that has since
// fallen in a repository (or that a link now leads elsewhere) gets this
// program's marker written into it at join, where mark would refuse it.
func TestJoinMarksNoRootItNoLongerTakes(t *testing.T) {
	t.Parallel()
	laptop, pc := machineAt(t), machineAt(t)
	dir := t.TempDir()
	laptopFP, err := laptop.InitWorkspace(ctx, Folder(dir), workspaceRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	pcRoot := workspaceRoot(t)
	id, pcFP, err := pc.RequestWorkspace(ctx, Folder(dir), pcRoot)
	if err != nil {
		t.Fatal(err)
	}
	// Since the request, the folder above the root became a repository.
	if err := os.Mkdir(filepath.Join(filepath.Dir(pcRoot), ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.Workspace().Enroll(ctx, id, pcFP); err != nil {
		t.Fatal(err)
	}
	st, err := laptop.Workspace().Status()
	if err != nil {
		t.Fatal(err)
	}
	err = pc.JoinWorkspace(ctx, laptopFP, st.Group)
	if _, serr := os.Stat(filepath.Join(pcRoot, workspace.RootMarker)); serr == nil {
		t.Errorf("join wrote the marker into a root now in a repository (join gave %v)", err)
	}
	if _, merr := pc.MarkWorkspace(ctx, false); merr == nil {
		t.Errorf("mark took the root in a repository")
	}
}
