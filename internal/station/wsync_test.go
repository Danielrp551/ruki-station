package station

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// Step 12c: the workspace's cycle as a person and the scheduled task run it,
// its preview, and a person's command waiting for a running cycle (design
// 21, decisions 6 to 9, revision R6, "12c in detail").

// soloWorkspace makes a workspace group of s alone, on a folder remote, its
// root a new folder holding files; it returns the root.
func soloWorkspace(t *testing.T, s Station, files map[string]string) string {
	t.Helper()
	root := workspaceRoot(t)
	for name, content := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		back := time.Now().Add(-time.Minute)
		if err := os.Chtimes(full, back, back); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.InitWorkspace(ctx, Folder(t.TempDir()), root); err != nil {
		t.Fatal(err)
	}
	return root
}

// A person's first synchronization: a cycle before a preview is refused; the
// preview keeps its manifest; an approval by another code, or with no
// preview, is refused; by its code the cycle sends what it listed.
func TestAPersonApprovesTheFirstSynchronizationBySync(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	s.Release = "v0.12.0-test"
	soloWorkspace(t, s, map[string]string{"a.md": "a\n", "docs/b.md": "b\n", ".env": "SECRET=1\n"})
	if _, err := s.WorkspaceSync(ctx, WorkspaceOptions{Approve: "0000-0000"}); !errors.Is(err, reconcile.ErrApproval) || !strings.Contains(err.Error(), "no preview") {
		t.Errorf("an approval with no preview: %v", err)
	}
	if _, err := s.WorkspaceSync(ctx, WorkspaceOptions{}); !errors.Is(err, reconcile.ErrNotApproved) {
		t.Errorf("a cycle before an approval: %v", err)
	}
	plan, err := s.WorkspacePreview(ctx, WorkspaceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Manifest.Entries) != 2 || !slices.ContainsFunc(plan.KeptOut, func(k reconcile.KeptOut) bool { return k.Path == ".env" }) {
		t.Fatalf("the preview: %+v", plan)
	}
	manifest, _ := s.PreviewPaths()
	if _, err := os.Stat(manifest); err != nil {
		t.Fatalf("the preview's manifest: %v", err)
	}
	if _, err := s.WorkspaceSync(ctx, WorkspaceOptions{Approve: "0000-0000"}); !errors.Is(err, reconcile.ErrApproval) {
		t.Errorf("another code: %v", err)
	}
	r, err := s.WorkspaceSync(ctx, WorkspaceOptions{Approve: plan.Manifest.Code()})
	if err != nil || r.Published != 2 || r.Approved != 2 {
		t.Errorf("approved: %+v, %v", r, err)
	}
	st, err := s.WorkspaceStatus()
	if err != nil || st.Approved != plan.Manifest.Code() || st.ApprovedLeft != 0 {
		t.Errorf("status: %q, %d left: %v", st.Approved, st.ApprovedLeft, err)
	}
}

// A person's command asks a cycle holding the lock to stop, waits, says it
// waits, and withdraws its request. (A scheduled cycle giving way to it is
// reconcile's to test: a request of this process is not obeyed by it.)
func TestAPersonsCommandWaitsForARunningCycle(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	soloWorkspace(t, s, map[string]string{"a.md": "a\n"})
	approved(t, s)
	ws := s.Workspace()
	held, err := lockfile.Acquire(filepath.Join(ws.stateDir(), "lock"))
	if err != nil {
		t.Fatal(err)
	}
	stop := ws.stopPath()
	asked := make(chan error, 1)
	waiting := make(chan struct{})
	go func() {
		// The running cycle ends once the person's command waits for it,
		// its request written.
		select {
		case <-waiting:
		case <-time.After(time.Minute):
		}
		if _, err := os.Stat(stop); err != nil {
			asked <- errors.New("no stop request while the person's command waited")
		} else {
			asked <- nil
		}
		_ = held.Release()
	}()
	waited := false
	r, err := s.WorkspaceSync(ctx, WorkspaceOptions{Waiting: func() { waited = true; close(waiting) }})
	if err != nil || r.Published != 1 || !waited {
		t.Errorf("a person's cycle after a running one: %+v, %v, waited %v", r, err, waited)
	}
	if err := <-asked; err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(stop); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the request after: %v", err)
	}
	if _, err := s.WorkspaceSync(ctx, WorkspaceOptions{Unattended: true}); err != nil {
		t.Errorf("a scheduled cycle after: %v", err)
	}
}

// A folder no group has yet is previewed: what a first synchronization of
// it would send, and keep out, with nothing written.
func TestAFolderIsPreviewedBeforeAnyGroup(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	root := workspaceRoot(t)
	for name, content := range map[string]string{"a.md": "a\n", "app/.env": "SECRET=1\n", ".rukiignore": "*.log\n", "x.log": "log\n", ".ruki-root": "{}"} {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := s.PreviewRoot(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, f := range plan.Files {
		files = append(files, f.Path)
	}
	kept := map[string]string{}
	for _, k := range plan.KeptOut {
		kept[k.Path] = k.Why
	}
	if _, marker := kept[".ruki-root"]; marker || !slices.Equal(files, []string{".rukiignore", "a.md"}) || !strings.HasPrefix(kept["app/.env"], "a secret") || kept["x.log"] == "" {
		t.Errorf("files %v, kept out %v", files, kept)
	}
	if got, err := os.ReadFile(filepath.Join(root, ".ruki-root")); err != nil || string(got) != "{}" {
		t.Errorf("a preview of a folder changed its marker: %q, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(root, ".rukiignore"), []byte("!bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PreviewRoot(ctx, root); err == nil {
		t.Error("a folder whose ignore file does not read was previewed")
	}
}

// A leave of the workspace moves its last preview aside with its state, and
// removes the copies previews stopped hard left.
func TestAWorkspaceLeaveTakesItsPreviews(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	soloWorkspace(t, s, map[string]string{"a.md": "a\n"})
	if _, err := s.WorkspacePreview(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	left := s.Workspace().stateDir() + ".preview-123"
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	_, kept, err := s.Workspace().Leave(ctx, nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	manifest, _ := s.PreviewPaths()
	if _, err := os.Stat(manifest); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the preview's manifest after the leave: %v", err)
	}
	if _, err := os.Stat(filepath.Join(kept, filepath.Base(manifest))); err != nil {
		t.Errorf("the preview's manifest kept: %v", err)
	}
	if _, err := os.Stat(left); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a preview's copy after the leave: %v", err)
	}
}

// A cycle's policy is a person's or the task's: a person sends what waits
// to settle, the task gives way to a person; both read the stop request and
// carry the release. A preview's is read whole: no deadline, no request.
func TestAPolicyIsAPersonsOrTheTasks(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	s.Release = "v1.2.3"
	person, task := s.policy("C:\\src", WorkspaceOptions{}), s.policy("C:\\src", WorkspaceOptions{Unattended: true})
	if !person.NoWait || person.Scheduled || task.NoWait || !task.Scheduled {
		t.Errorf("a person's: wait %v, scheduled %v; the task's: wait %v, scheduled %v", person.NoWait, person.Scheduled, task.NoWait, task.Scheduled)
	}
	for _, p := range []reconcile.WorkspacePolicy{person, task} {
		if p.StopFile != s.Workspace().stopPath() || p.Release != "v1.2.3" || p.Deadline != WorkspaceDeadline || p.BlobLimit != WorkspaceBlobLimit {
			t.Errorf("a policy: %+v", p)
		}
	}
	if p := s.previewPolicy("C:\\src", WorkspaceOptions{Unattended: true}); p.Deadline != 0 || p.StopFile != "" || p.Scheduled {
		t.Errorf("a preview's policy: %+v", p)
	}
}

// A workspace leave, mark and restore wait for a cycle holding the lock, as
// a person's sync does; offline too.
func TestAPersonsLeaveMarkAndRestoreWaitForACycle(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"mark", "restore", "leave", "leave offline"} {
		s := machineAt(t)
		soloWorkspace(t, s, map[string]string{"a.md": "a\n"})
		approved(t, s)
		if _, err := s.workspaceSync(ctx); err != nil {
			t.Fatal(err)
		}
		held, err := lockfile.Acquire(filepath.Join(s.Workspace().stateDir(), "lock"))
		if err != nil {
			t.Fatal(err)
		}
		waiting := make(chan struct{})
		s.Waiting = func() { close(waiting) }
		go func() {
			select {
			case <-waiting:
			case <-time.After(time.Minute):
			}
			_ = held.Release()
		}()
		switch what {
		case "mark":
			_, err = s.MarkWorkspace(ctx, false)
		case "restore":
			_, err = s.RestoreHeldWorkspace(ctx, "")
		case "leave":
			_, _, err = s.Workspace().Leave(ctx, nil, "", false)
		case "leave offline":
			_, _, err = s.Workspace().Leave(ctx, nil, "", true)
		}
		select {
		case <-waiting:
		default:
			t.Errorf("%s did not wait", what)
		}
		if err != nil {
			t.Errorf("%s once the cycle ended: %v", what, err)
		}
	}
}
