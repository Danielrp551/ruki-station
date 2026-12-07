package station

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// Test of the independent review of step 11c (versions and restore), taken
// in: it showed a defect, fixed since, and its comment says it as it was.

// Defect: a restore --to elsewhere refuses only the program's own folder
// (restoring: Refused is s.Home alone), while the design (step 11, R8) says
// never in the station's or the memory group's folders, and checkRoot keeps
// the root clear of more: Claude Code's folders, whose memory files the
// memory group sends to every machine, and the groups' folder remotes. A
// version restored --to a memory folder is made there, and the next memory
// cycle publishes it to every machine's memory; one --to the workspace's
// folder remote is made inside the remote itself. Wanted: both refused.
func TestARestoreIsNeverWrittenIntoMemorysFoldersOrARemote(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	root := workspaceRoot(t)
	remoteDir := t.TempDir()
	if _, err := s.InitWorkspace(ctx, Folder(remoteDir), root); err != nil {
		t.Fatal(err)
	}
	approved(t, s)
	file := filepath.Join(root, "a.md")
	if err := os.WriteFile(file, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	back := time.Now().Add(-time.Minute)
	if err := os.Chtimes(file, back, back); err != nil {
		t.Fatal(err)
	}
	if r, err := s.workspaceSync(ctx); err != nil || r.Published != 1 {
		t.Fatalf("the cycle published %d: %v %v", r.Published, err, r.Notes)
	}
	v, err := s.WorkspaceVersions("a.md")
	if err != nil || len(v.Versions) != 1 {
		t.Fatalf("versions %+v, %v", v, err)
	}
	id := v.Versions[0].ID

	memory := filepath.Join(projects(s), "C--src-acme", "memory")
	if err := os.MkdirAll(memory, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{filepath.Join(memory, "a.md"), filepath.Join(remoteDir, "a.md")} {
		if _, err := s.RestoreWorkspace(ctx, "a.md", id, to); !errors.Is(err, reconcile.ErrRestore) {
			t.Errorf("restored to %s: %v", to, err)
		}
		if _, err := os.Stat(to); err == nil {
			t.Errorf("%s was made", to)
		}
	}
}
