package station

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/remote/s3fake"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// approvedIn approves a preview of the next cycle of g, a group with a
// root, as a person does.
func approvedIn(t *testing.T, g Station) {
	t.Helper()
	m, err := g.member()
	if err != nil {
		t.Fatal(err)
	}
	root, err := g.Root()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := reconcile.WorkspacePreview(ctx, m, reconcile.WorkspacePolicy{Root: root, BlobLimit: WorkspaceBlobLimit})
	if err != nil {
		t.Fatal(err)
	}
	if err := reconcile.Approve(m, root, plan.Manifest, plan.Manifest.Code()); err != nil {
		t.Fatal(err)
	}
}

// writeOld writes content at path, older than a cycle's racy window.
func writeOld(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	back := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path, back, back); err != nil {
		t.Fatal(err)
	}
}

// The config group's root is fixed, in its own folder: set up with none
// named, recorded, marked; another root named is refused, and so is a
// workspace root that would hold it.
func TestTheConfigRootIsFixed(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	c := s.Config()
	want := filepath.Join(s.Home, "config", "root")
	if _, err := c.InitWorkspace(ctx, Folder(t.TempDir()), workspaceRoot(t)); err == nil || !strings.Contains(err.Error(), "never named") {
		t.Errorf("a config group set up with a root named: %v", err)
	}
	if _, err := c.InitWorkspace(ctx, Folder(t.TempDir()), ""); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Root(); err != nil || got != want {
		t.Errorf("the config root is %q, %v; want %q", got, err, want)
	}
	if _, err := os.Stat(filepath.Join(want, workspace.RootMarker)); err != nil {
		t.Errorf("the config root is not marked: %v", err)
	}
	if _, err := s.InitWorkspace(ctx, Folder(t.TempDir()), want); err == nil || !strings.Contains(err.Error(), "hold one another") {
		t.Errorf("the workspace was set up at the config root: %v", err)
	}
	if _, err := c.checkRoot(filepath.Join(s.Home, "config")); err == nil {
		t.Error("the config group's folder was taken for its root")
	}
	if _, err := c.checkRoot(filepath.Join(s.Home, "config", "state")); err == nil {
		t.Error("the config group's state was taken for its root")
	}
}

// A config root under a home that is a repository is refused, as a
// workspace root there is (design 28).
func TestTheConfigRootRefusesAHomeInARepository(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	s.Home = filepath.Join(s.UserHome, ".ruki-station")
	if err := os.MkdirAll(filepath.Join(s.UserHome, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Config().InitWorkspace(ctx, Folder(t.TempDir()), ""); err == nil || !strings.Contains(err.Error(), "repository") {
		t.Errorf("a config root in a repository was taken: %v", err)
	}
	// The root it made for the check is not left behind (found by the
	// independent review of step 14c3).
	if _, err := os.Lstat(filepath.Join(s.Home, "config", "root")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused config root was left: %v", err)
	}
}

// A relative folder for this program is refused before anything is made
// where the command runs (found by the independent review of step 14c3).
// It runs in a folder of its own: a folder made would outlive the test.
func TestARelativeProgramFolderIsRefused(t *testing.T) {
	s := machineAt(t)
	t.Chdir(t.TempDir())
	s.Home = "ruki-relative"
	if _, err := s.Config().InitWorkspace(ctx, Folder(t.TempDir()), ""); err == nil || !strings.Contains(err.Error(), "not an absolute path") {
		t.Errorf("a config group under a relative folder: %v", err)
	}
	if _, err := os.Lstat("ruki-relative"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a folder was made where the command runs: %v", err)
	}
}

// Another group's recorded root is kept clear of, though this program's
// folder is not: a config root inside the workspace's, with this program's
// folder moved there since, is refused (found by the independent review of
// step 14c3: no test needed the check).
func TestTheConfigRootKeepsClearOfTheWorkspaceRoot(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	work := workspaceRoot(t)
	s.Home = filepath.Join(work, "ruki")
	if err := os.MkdirAll(filepath.Join(s.Home, "workspace"), 0o700); err != nil {
		t.Fatal(err)
	}
	rec, err := json.Marshal(rootRecord{Format: rootFormat, Root: work})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Home, "workspace", "root.json"), rec, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Config().InitWorkspace(ctx, Folder(t.TempDir()), ""); err == nil || !strings.Contains(err.Error(), "hold one another") ||
		!strings.Contains(err.Error(), work) {
		t.Errorf("a config root inside the workspace root: %v", err)
	}
}

// The config group's folder led elsewhere by a junction does not take its
// root out of the guards: one that lands in memory's folder is refused, and
// the folder made for the check is taken away (found by the independent
// review of step 14c3).
func TestTheConfigRootThroughAJunctionIsJudgedWhereItLeads(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("junctions are Windows'")
	}
	t.Parallel()
	s := machineAt(t)
	sync := filepath.Join(s.Home, "sync")
	if err := os.MkdirAll(sync, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", filepath.Join(s.Home, "config"), sync).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v: %s", err, out)
	}
	if _, err := s.Config().InitWorkspace(ctx, Folder(t.TempDir()), ""); err == nil || !strings.Contains(err.Error(), "hold one another") {
		t.Errorf("a config root in memory's folder: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(sync, "root")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused root was left in memory's folder: %v", err)
	}
}

// The config root keeps its exemption however this program's folder is
// spelled now: in capitals, on a system that folds case (found by the
// independent review of step 14c3: every cycle was refused).
func TestTheConfigRootIsKnownInAnotherSpelling(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("case folds on Windows")
	}
	t.Parallel()
	s := machineAt(t)
	if _, err := s.Config().InitWorkspace(ctx, Folder(t.TempDir()), ""); err != nil {
		t.Fatal(err)
	}
	root, err := s.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	shout := s
	shout.Home = strings.ToUpper(s.Home)
	if _, err := shout.Config().checkRoot(root); err != nil {
		t.Errorf("the config root in another spelling of the program's folder: %v", err)
	}
	if shout.Config().isFixedRoot(filepath.Join(s.Home, "config")) {
		t.Error("the group's folder was taken for its root")
	}
}

// Words of a group with a root come from its description: the config
// group's are its own, still ErrNoRoot to a program.
func TestTheConfigGroupSaysItsOwnWords(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	_, err := s.Config().Root()
	if !errors.Is(err, ErrNoRoot) || !strings.Contains(err.Error(), "config root") || !strings.Contains(err.Error(), "ruki-station config request") ||
		strings.Contains(err.Error(), "--root") {
		t.Errorf("no config root: %v", err)
	}
	if _, err := s.Root(); err != ErrNoRoot { //nolint:errorlint // the workspace's words are its own, unchanged
		t.Errorf("no workspace root: %v", err)
	}
	if _, err := belowRoot("config", t.TempDir(), filepath.Join(t.TempDir(), "x")); !errors.Is(err, errNotBelowRoot) ||
		!strings.Contains(err.Error(), "the config root") {
		t.Errorf("not below the config root: %v", err)
	}
	if err := s.Config().Join(ctx, "fingerprint"); err == nil || !strings.Contains(err.Error(), "config group") {
		t.Errorf("a config group joined as memory's: %v", err)
	}
	if _, err := s.Config().lastPreview(); err == nil || !strings.Contains(err.Error(), "ruki-station config preview") {
		t.Errorf("no config preview: %v", err)
	}
}

// threeGroups sets up laptop and pc in the three groups through one bucket,
// each in its own prefix, and returns their workspace roots.
func threeGroups(t *testing.T, laptop, pc Station) (string, string) {
	t.Helper()
	c, laptopRoot, pcRoot := bothGroups(t, laptop, pc)
	conf := prefixed(c, "c1/")
	laptopFP, err := laptop.Config().InitWorkspace(ctx, Bucket(conf, s3fake.Secret), "")
	if err != nil {
		t.Fatal(err)
	}
	id, pcFP, err := pc.Config().RequestWorkspace(ctx, Bucket(conf, s3fake.Secret), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.Config().Enroll(ctx, id, pcFP); err != nil {
		t.Fatal(err)
	}
	st, err := laptop.Config().Status()
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.Config().JoinWorkspace(ctx, laptopFP, st.Group); err != nil {
		t.Fatal(err)
	}
	approvedIn(t, laptop.Config())
	approvedIn(t, pc.Config())
	return laptopRoot, pcRoot
}

// The three groups run side by side on two machines through one bucket: a
// declaration made on the laptop reaches the PC's config root, and nothing
// of it reaches the workspace or memory; each group keeps its own state.
func TestThreeGroupsRunSideBySide(t *testing.T) {
	t.Parallel()
	laptop, pc := machineAt(t), machineAt(t)
	_, pcRoot := threeGroups(t, laptop, pc)
	settings := filepath.Join(laptop.Home, "config", "root", "profiles", "work", "settings.json")
	normal, err := decl.Normal("profiles/work/settings.json", []byte(`{"language":"es"}`))
	if err != nil {
		t.Fatal(err)
	}
	writeOld(t, settings, string(normal))
	if r, err := laptop.Config().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || r.Published != 1 {
		t.Fatalf("the laptop's config cycle published %d: %v %v", r.Published, err, r.Notes)
	}
	if r, err := pc.workspaceSync(ctx); err != nil || len(r.Written) != 0 {
		t.Fatalf("the PC's workspace cycle wrote %v: %v", r.Written, err)
	}
	if r, err := pc.Config().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || len(r.Written) != 1 {
		t.Fatalf("the PC's config cycle wrote %v: %v %v", r.Written, err, r.Notes)
	}
	got, err := os.ReadFile(filepath.Join(pc.Home, "config", "root", "profiles", "work", "settings.json"))
	if err != nil || !bytes.Equal(got, normal) {
		t.Errorf("the PC's config root holds %q, %v", got, err)
	}
	for _, name := range []string{"profiles", "machines"} {
		if _, err := os.Stat(filepath.Join(pcRoot, name)); err == nil {
			t.Errorf("a declaration reached the workspace root, in %s", name)
		}
	}
	for _, dir := range []string{"sync", "workspace", "config"} {
		if _, err := os.Stat(filepath.Join(pc.Home, dir, "state")); err != nil {
			t.Errorf("the PC keeps no state in %s: %v", dir, err)
		}
	}
	// Each group lists the others' remotes as its own to keep clear of.
	if got := laptop.Config().recordedFolders(); len(got) != 0 {
		t.Errorf("bucket groups recorded folders %v", got)
	}
}

// No two groups share a remote: the config group refuses the workspace's.
func TestTheConfigGroupRefusesAnotherGroupsRemote(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	remote := t.TempDir()
	if _, err := s.InitWorkspace(ctx, Folder(remote), workspaceRoot(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Config().InitWorkspace(ctx, Folder(remote), ""); err == nil || !strings.Contains(err.Error(), "workspace group's remote") {
		t.Errorf("the config group took the workspace's remote: %v", err)
	}
}

// Leaving the config group moves its root aside with its state, whole, and
// leaves the other groups as they were: a new config group starts from an
// empty root, marked, with no doubt.
func TestLeavingTheConfigGroupThenStartingAnother(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	if _, err := s.InitWorkspace(ctx, Folder(t.TempDir()), workspaceRoot(t)); err != nil {
		t.Fatal(err)
	}
	c := s.Config()
	if _, err := c.InitWorkspace(ctx, Folder(t.TempDir()), ""); err != nil {
		t.Fatal(err)
	}
	root, _ := c.Root()
	writeOld(t, filepath.Join(root, "shared", "settings.json"), "{}\n")
	_, kept, err := c.Leave(ctx, nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(kept, "root", "shared", "settings.json")); err != nil {
		t.Errorf("the config root was not moved aside: %v", err)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the config root is still there: %v", err)
	}
	if _, err := s.WorkspaceStatus(); err != nil {
		t.Errorf("the workspace group after the config group left: %v", err)
	}
	if _, err := c.InitWorkspace(ctx, Folder(t.TempDir()), ""); err != nil {
		t.Fatalf("a new config group: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != workspace.RootMarker {
		t.Errorf("the new config root holds %v, %v", entries, err)
	}
}

// A request the bucket refuses says so, as the access key's, not as a folder
// that is not a remote; it takes back the root it made, and the request with
// the key's own secret then goes. A root made again by a refused request of a
// machine set up already is the group's, and kept. Found in the first real run
// of the config group (14c5).
func TestARequestTheBucketRefusesSaysSoAndTakesBackItsRoot(t *testing.T) {
	t.Parallel()
	laptop, pc := machineAt(t), machineAt(t)
	_, c := fakeBucket(t)
	conf := prefixed(c, "c1/")
	if _, err := laptop.Config().InitWorkspace(ctx, Bucket(conf, s3fake.Secret), ""); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(pc.Home, "config", "root")
	_, _, err := pc.Config().RequestWorkspace(ctx, Bucket(conf, "not the secret"), "")
	if err == nil || errors.Is(err, reconcile.ErrNotARemote) || !strings.Contains(err.Error(), "the remote refused the request") ||
		!strings.Contains(err.Error(), "SignatureDoesNotMatch") || !strings.Contains(err.Error(), "not this access key's") {
		t.Errorf("a request with another secret: %v", err)
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused request left its root: %v", err)
	}
	if _, err := pc.Config().recorded(); !errors.Is(err, ErrNotSetUp) {
		t.Errorf("the refused request kept the remote: %v", err)
	}
	if _, _, err := pc.Config().RequestWorkspace(ctx, Bucket(conf, s3fake.Secret), ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pc.Config().RequestWorkspace(ctx, Bucket(conf, "not the secret"), ""); err == nil {
		t.Error("a request with another secret went")
	}
	if _, err := os.Stat(root); err != nil {
		t.Errorf("the root of a machine set up already was taken away: %v", err)
	}
}

// An init the bucket refuses says so, and takes back the root it made; a
// root that was there before it is kept.
func TestAnInitTheBucketRefusesSaysSoAndTakesBackItsRoot(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	_, c := fakeBucket(t)
	conf := prefixed(c, "c1/")
	root := filepath.Join(s.Home, "config", "root")
	_, err := s.Config().InitWorkspace(ctx, Bucket(conf, "not the secret"), "")
	if err == nil || errors.Is(err, reconcile.ErrNotARemote) || !strings.Contains(err.Error(), "the remote refused the request") {
		t.Errorf("an init with another secret: %v", err)
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused init left its root: %v", err)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Config().InitWorkspace(ctx, Bucket(conf, "not the secret"), ""); err == nil {
		t.Error("an init with another secret went")
	}
	if _, err := os.Stat(root); err != nil {
		t.Errorf("a root that was there before the init was taken away: %v", err)
	}
}

// A request while the config group's own leave stopped midway is refused,
// and takes back the root it made: the group is not set up there.
func TestARequestWhileTheConfigLeaveStoppedTakesBackItsRoot(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	c := s.Config()
	if err := os.MkdirAll(c.syncDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	mark, err := json.Marshal(leaving{Dir: filepath.Join(c.leftDir(), "x")})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.leavingPath(), mark, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.RequestWorkspace(ctx, Folder(t.TempDir()), ""); !errors.Is(err, ErrLeaving) {
		t.Errorf("a request while the config leave stopped midway: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(s.Home, "config", "root")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the refused request left its root: %v", err)
	}
}

// unmake takes away an empty folder, never a file put where the folder was
// made (found by the independent review of the 14c5 fixes).
func TestUnmakeTakesAwayOnlyAnEmptyFolder(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "root")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	unmake(dir)
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an empty folder made was left: %v", err)
	}
	if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	unmake(dir)
	if _, err := os.Lstat(dir); err != nil {
		t.Errorf("a file where the folder was made was taken away: %v", err)
	}
}
