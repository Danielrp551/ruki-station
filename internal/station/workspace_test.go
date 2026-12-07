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

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/remote/s3fake"
)

// workspaceRoot makes a workspace root for a test machine, a folder of its
// own away from the program's folder.
func workspaceRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "src")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return root
}

// prefixed is the bucket c with prefix.
func prefixed(c remote.S3Config, prefix string) remote.S3Config {
	c.Prefix = prefix
	return c
}

// bothGroups sets up laptop and pc in both groups through one bucket, as
// the real ones are (g1/ and w1/), and returns their workspace roots.
func bothGroups(t *testing.T, laptop, pc Station) (remote.S3Config, string, string) {
	t.Helper()
	_, c := fakeBucket(t)
	memory, work := prefixed(c, "g1/"), prefixed(c, "w1/")
	laptopRoot, pcRoot := workspaceRoot(t), workspaceRoot(t)
	laptopFP, err := laptop.Init(ctx, Bucket(memory, s3fake.Secret))
	if err != nil {
		t.Fatal(err)
	}
	if fp, err := laptop.InitWorkspace(ctx, Bucket(work, s3fake.Secret), laptopRoot); err != nil || fp != laptopFP {
		t.Fatalf("InitWorkspace = %s, %v", fp, err)
	}
	id, pcFP, err := pc.Request(ctx, Bucket(memory, s3fake.Secret))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.Enroll(ctx, id, pcFP); err != nil {
		t.Fatal(err)
	}
	if err := pc.Join(ctx, laptopFP); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pc.RequestWorkspace(ctx, Bucket(work, s3fake.Secret), pcRoot); err != nil {
		t.Fatal(err)
	}
	if asking, err := laptop.Workspace().Requests(ctx); err != nil || len(asking) != 1 || asking[0] != id {
		t.Fatalf("the workspace group's requests = %v, %v", asking, err)
	}
	if _, err := laptop.Workspace().Enroll(ctx, id, pcFP); err != nil {
		t.Fatal(err)
	}
	st, err := laptop.Workspace().Status()
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.JoinWorkspace(ctx, laptopFP, st.Group); err != nil {
		t.Fatal(err)
	}
	approved(t, laptop)
	approved(t, pc)
	return c, laptopRoot, pcRoot
}

// Both groups run side by side on two machines through one bucket, each in
// its own prefix: what each publishes reaches the other machine, and
// neither group's cycle reads or touches the other's files.
func TestBothGroupsRunSideBySide(t *testing.T) {
	t.Parallel()
	laptop, pc := machineAt(t), machineAt(t)
	_, laptopRoot, pcRoot := bothGroups(t, laptop, pc)

	writeMemory(t, laptop, "C--src-acme-billing", "notes.md", "---\nname: notes\n---\nA note.\n")
	if err := os.MkdirAll(filepath.Join(laptopRoot, "acme"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(laptopRoot, "acme", "plan.md"), []byte("the plan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	back := time.Now().Add(-time.Minute)
	if err := os.Chtimes(filepath.Join(laptopRoot, "acme", "plan.md"), back, back); err != nil {
		t.Fatal(err)
	}
	if r, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil || r.Published != 1 {
		t.Fatalf("the laptop's memory cycle published %d: %v", r.Published, err)
	}
	if r, err := laptop.workspaceSync(ctx); err != nil || r.Published != 1 {
		t.Fatalf("the laptop's workspace cycle published %d: %v %v", r.Published, err, r.Notes)
	}
	if r, err := pc.workspaceSync(ctx); err != nil || len(r.Written) != 1 {
		t.Fatalf("the PC's workspace cycle wrote %v: %v %v", r.Written, err, r.Notes)
	}
	if r, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil || len(r.Written) != 1 {
		t.Fatalf("the PC's memory cycle wrote %v: %v", r.Written, err)
	}
	if got, err := os.ReadFile(filepath.Join(pcRoot, "acme", "plan.md")); err != nil || string(got) != "the plan\n" {
		t.Errorf("the PC's workspace holds %q, %v", got, err)
	}
	if got, _ := readMemory(t, pc, "C--src-acme-billing", "notes.md"); got != "---\nname: notes\n---\nA note.\n" {
		t.Errorf("the PC's memory holds %q", got)
	}
	// Each group keeps its own: memory's state is not the workspace's.
	for _, dir := range []string{"sync", "workspace"} {
		if _, err := os.Stat(filepath.Join(pc.Home, dir, "state")); err != nil {
			t.Errorf("the PC keeps no state in %s: %v", dir, err)
		}
	}
}

// A memory cycle runs while a workspace cycle holds the workspace's lock,
// and the reverse: each group has its own.
func TestEachGroupHasItsOwnLock(t *testing.T) {
	t.Parallel()
	laptop, pc := machineAt(t), machineAt(t)
	bothGroups(t, laptop, pc)
	for _, held := range []Station{laptop.Workspace(), laptop} {
		l, err := lockfile.Acquire(filepath.Join(held.stateDir(), "lock"))
		if err != nil {
			t.Fatal(err)
		}
		_, memErr := laptop.Sync(ctx, DefaultPolicy(), false)
		_, workErr := laptop.WorkspaceSync(ctx, WorkspaceOptions{Unattended: true}) // as the task runs it: it does not wait
		if err := l.Release(); err != nil {
			t.Fatal(err)
		}
		if held.group == workspaceGroup && (memErr != nil || !errors.Is(workErr, lockfile.ErrHeld)) {
			t.Errorf("with the workspace's lock held: memory %v, workspace %v", memErr, workErr)
		}
		if held.group == memoryGroup && (workErr != nil || !errors.Is(memErr, lockfile.ErrHeld)) {
			t.Errorf("with memory's lock held: memory %v, workspace %v", memErr, workErr)
		}
	}
}

// Leaving one group leaves the other as it was: the workspace's leave moves
// its remote, state and root aside, and memory goes on; then memory's leave
// leaves nothing of the workspace's to move.
func TestLeavingOneGroupLeavesTheOther(t *testing.T) {
	t.Parallel()
	laptop, pc := machineAt(t), machineAt(t)
	bothGroups(t, laptop, pc)
	if _, kept, err := pc.Workspace().Leave(ctx, nil, "", false); err != nil || filepath.Dir(kept) != filepath.Join(pc.Home, "workspace", "left") {
		t.Fatalf("the workspace's leave kept %s: %v", kept, err)
	}
	if _, err := pc.Root(); !errors.Is(err, ErrNoRoot) {
		t.Errorf("after the workspace's leave, its root: %v", err)
	}
	if _, err := pc.workspaceSync(ctx); !errors.Is(err, ErrNotSetUp) {
		t.Errorf("a workspace cycle after leaving: %v", err)
	}
	if _, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Errorf("memory after the workspace's leave: %v", err)
	}
	if _, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Errorf("memory on the laptop: %v", err)
	}
	var there []string
	for _, part := range laptop.Workspace().leftParts() {
		if present(part) {
			there = append(there, part)
		}
	}
	if _, _, err := laptop.Leave(ctx, nil, "", false); err != nil {
		t.Fatal(err)
	}
	for _, part := range there {
		if _, err := os.Stat(part); err != nil {
			t.Errorf("memory's leave took the workspace's %s: %v", filepath.Base(part), err)
		}
	}
	// The workspace group goes on as itself: the PC left it, which its
	// cycle says, not that it is not set up.
	if _, err := laptop.workspaceSync(ctx); !errors.Is(err, reconcile.ErrLeft) {
		t.Errorf("the workspace after memory's leave: %v", err)
	}
}

// Two groups never share a remote: one, or one within the other, is
// refused at init and at request, both ways, before anything is written
// there.
func TestTwoGroupsNeverShareARemote(t *testing.T) {
	t.Parallel()
	t.Run("bucket", func(t *testing.T) {
		t.Parallel()
		_, c := fakeBucket(t)
		laptop := machineAt(t)
		if _, err := laptop.Init(ctx, Bucket(prefixed(c, "g1/"), s3fake.Secret)); err != nil {
			t.Fatal(err)
		}
		same := c
		same.Endpoint = strings.ToUpper(c.Endpoint[:4]) + c.Endpoint[4:] + "/"
		for _, w := range []remote.S3Config{prefixed(c, "g1/"), prefixed(c, "g1/w1/"), prefixed(c, ""), prefixed(same, "g1/")} {
			if _, err := laptop.InitWorkspace(ctx, Bucket(w, s3fake.Secret), workspaceRoot(t)); err == nil || !strings.Contains(err.Error(), "remote of its own") {
				t.Errorf("a workspace group at %s beside memory's at g1/: %v", w, err)
			}
		}
		pc := machineAt(t)
		if _, err := pc.InitWorkspace(ctx, Bucket(prefixed(c, "w1/"), s3fake.Secret), workspaceRoot(t)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := pc.Request(ctx, Bucket(prefixed(c, ""), s3fake.Secret)); err == nil || !strings.Contains(err.Error(), "remote of its own") {
			t.Errorf("a memory request holding the workspace's remote: %v", err)
		}
		if _, err := os.Stat(filepath.Join(pc.Home, "sync", "remote.json")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a refused request kept a record of the remote: %v", err)
		}
	})
	t.Run("folder", func(t *testing.T) {
		t.Parallel()
		laptop := machineAt(t)
		shared := t.TempDir()
		if _, err := laptop.Init(ctx, Folder(shared)); err != nil {
			t.Fatal(err)
		}
		inside := filepath.Join(shared, "w1")
		if err := os.Mkdir(inside, 0o700); err != nil {
			t.Fatal(err)
		}
		folded := shared
		if runtime.GOOS != "linux" {
			folded = strings.ToUpper(shared)
		}
		for _, f := range []string{shared, inside, folded} {
			if _, err := laptop.InitWorkspace(ctx, Folder(f), workspaceRoot(t)); err == nil || !strings.Contains(err.Error(), "remote of its own") {
				t.Errorf("a workspace group at %s beside memory's at %s: %v", f, shared, err)
			}
		}
		// A folder holding memory's (here also the root's: the test's own
		// temporary folder) is refused, whichever check says it first.
		if _, err := laptop.InitWorkspace(ctx, Folder(filepath.Dir(shared)), workspaceRoot(t)); err == nil {
			t.Errorf("a workspace group at %s, holding memory's at %s, was set up", filepath.Dir(shared), shared)
		}
		if _, err := os.Stat(filepath.Join(laptop.Home, "workspace", "remote.json")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a refused remote was kept: %v", err)
		}
		if _, err := laptop.InitWorkspace(ctx, Folder(t.TempDir()), workspaceRoot(t)); err != nil {
			t.Errorf("a workspace group at a folder of its own: %v", err)
		}
	})
}

// A workspace root is a plain folder the scanner takes, in no repository,
// holding neither the program's folder nor a remote, nor in one; else init
// and request refuse it, and keep nothing.
func TestAWorkspaceRootIsChecked(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	remoteDir := t.TempDir()
	repo := workspaceRoot(t)
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	inRepo := filepath.Join(repo, "notes")
	if err := os.Mkdir(inRepo, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	holdingRemote := filepath.Dir(remoteDir)
	if err := os.MkdirAll(s.Home, 0o700); err != nil {
		t.Fatal(err)
	}
	inHome := filepath.Join(s.Home, "src")
	if err := os.Mkdir(inHome, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, root := range map[string]string{
		"relative":            "src",
		"missing":             filepath.Join(t.TempDir(), "none"),
		"a file":              file,
		"a repository":        repo,
		"in a repository":     inRepo,
		"holding the program": filepath.Dir(s.Home),
		"in the program":      inHome,
		"holding the remote":  holdingRemote,
		"the remote":          remoteDir,
	} {
		if _, err := s.InitWorkspace(ctx, Folder(remoteDir), root); err == nil {
			t.Errorf("a root %s, %s, was taken", name, root)
		}
	}
	if _, err := os.Stat(filepath.Join(s.Home, "workspace", "remote.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused root kept a record of the remote: %v", err)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(t.TempDir(), "src")
		if err := os.Symlink(workspaceRoot(t), link); err != nil {
			t.Fatal(err)
		}
		if _, err := s.InitWorkspace(ctx, Folder(remoteDir), link); err == nil {
			t.Error("a root that is a link was taken")
		}
	}
	root := workspaceRoot(t)
	if _, err := s.InitWorkspace(ctx, Folder(remoteDir), root+string(filepath.Separator)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Root(); err != nil || got != root {
		t.Errorf("the root kept is %q, %v; want %q", got, err, root)
	}
}

// The workspace group is set up with a root, memory's without; memory's
// cycle is not the workspace's.
func TestEachGroupIsSetUpAsItIs(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	if _, err := s.Workspace().Init(ctx, Folder(t.TempDir())); err == nil {
		t.Error("a workspace group was set up with no root")
	}
	if _, _, err := s.Workspace().Request(ctx, Folder(t.TempDir())); err == nil {
		t.Error("a workspace group was asked to join with no root")
	}
	if _, err := s.Workspace().Sync(ctx, DefaultPolicy(), false); err == nil {
		t.Error("memory's cycle ran on the workspace group")
	}
}

// An ignore file with a rule this program does not take stops the cycle:
// the rule may have been meant to leave out what would go up for good.
func TestARuleNotTakenStopsTheWorkspaceCycle(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	root := workspaceRoot(t)
	if _, err := s.InitWorkspace(ctx, Folder(t.TempDir()), root); err != nil {
		t.Fatal(err)
	}
	approved(t, s)
	if err := os.WriteFile(filepath.Join(root, ".rukiignore"), []byte("*.csv\n!keep.csv\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "data.csv"), []byte("a,b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := s.workspaceSync(ctx)
	if err == nil || !strings.Contains(err.Error(), "line 2") || r.Published != 0 {
		t.Errorf("a cycle under a rule not taken published %d: %v", r.Published, err)
	}
}

// folderLink makes link lead to the folder target: a junction on Windows,
// as made without privileges; a symbolic link elsewhere.
func folderLink(t *testing.T, link, target string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Skipf("no junction made: %v %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// What the workspace group's init writes is the workspace's: its mark, and
// a genesis signed for the workspace class, not memory's (revision item 7).
func TestTheWorkspaceGroupWritesAsTheWorkspace(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	dir := t.TempDir()
	if _, err := s.InitWorkspace(ctx, Folder(dir), workspaceRoot(t)); err != nil {
		t.Fatal(err)
	}
	if mark, err := os.ReadFile(filepath.Join(dir, "format")); err != nil || string(mark) != `{"format":2,"class":"w1"}`+"\n" {
		t.Errorf("the mark is %q, %v", mark, err)
	}
	id, err := s.identity(false)
	if err != nil {
		t.Fatal(err)
	}
	genesis, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(ledger.Name(id.Machine, 1))))
	if err != nil {
		t.Fatal(err)
	}
	signing := id.Public().Signing
	if _, err := ledger.Workspace.Open(genesis, id.Machine, 1, signing); err != nil {
		t.Errorf("the genesis does not open as the workspace's: %v", err)
	}
	if _, err := ledger.Memory.Open(genesis, id.Machine, 1, signing); err == nil {
		t.Error("the genesis opens as memory's")
	}
}

// A root may not hold, nor lie in, a Claude Code folder of this user,
// whose files memory's group keeps.
func TestAWorkspaceRootKeepsClearOfClaudeCode(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	profile := filepath.Join(s.UserHome, ".claude-work")
	if err := os.MkdirAll(filepath.Join(profile, "notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{s.UserHome, filepath.Join(profile, "notes")} {
		if _, err := s.InitWorkspace(ctx, Folder(t.TempDir()), root); err == nil || !strings.Contains(err.Error(), "Claude Code") {
			t.Errorf("a root at %s: %v", root, err)
		}
	}
}

// A remote reached by another spelling, through a link or a junction, is
// the same folder: refused beside the other group's, and as a root's.
func TestARemoteByAnotherSpellingIsTheSame(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	shared := t.TempDir()
	if _, err := s.Init(ctx, Folder(shared)); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	folderLink(t, alias, shared)
	if _, err := s.InitWorkspace(ctx, Folder(alias), workspaceRoot(t)); err == nil || !strings.Contains(err.Error(), "remote of its own") {
		t.Errorf("a workspace group at memory's remote by a link: %v", err)
	}
	// A memory remote in the workspace's root is refused too.
	other := machineAt(t)
	root := workspaceRoot(t)
	if _, err := other.InitWorkspace(ctx, Folder(t.TempDir()), root); err != nil {
		t.Fatal(err)
	}
	inRoot := filepath.Join(root, "remote")
	if err := os.Mkdir(inRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Init(ctx, Folder(inRoot)); err == nil || !strings.Contains(err.Error(), "workspace root") {
		t.Errorf("a memory remote in the workspace's root: %v", err)
	}
}

// While the other group's leave stopped midway, a group is not set up:
// what that group's remote was cannot be told.
func TestAHalfLeftGroupStopsTheOthersSetUp(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	if _, err := s.Init(ctx, Folder(t.TempDir())); err != nil {
		t.Fatal(err)
	}
	mark, err := json.Marshal(leaving{Dir: filepath.Join(s.leftDir(), "x")})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.leavingPath(), mark, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InitWorkspace(ctx, Folder(t.TempDir()), workspaceRoot(t)); err == nil || !strings.Contains(err.Error(), "memory group's leave stopped midway") {
		t.Errorf("a workspace group set up beside a half-left memory group: %v", err)
	}
}

// The root may be named anew until the machine has a state for the group;
// then it is refused, with how to change it.
func TestAWorkspaceRootIsTheGroupsOnceJoined(t *testing.T) {
	t.Parallel()
	laptop, pc := machineAt(t), machineAt(t)
	dir := t.TempDir()
	laptopFP, err := laptop.InitWorkspace(ctx, Folder(dir), workspaceRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	first, second := workspaceRoot(t), workspaceRoot(t)
	id, pcFP, err := pc.RequestWorkspace(ctx, Folder(dir), first)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := pc.RequestWorkspace(ctx, Folder(dir), second); err != nil {
		t.Fatalf("a request again with another root, before joining: %v", err)
	}
	if got, err := pc.Root(); err != nil || got != second {
		t.Errorf("the root is %s, %v; want %s", got, err, second)
	}
	if _, err := laptop.Workspace().Enroll(ctx, id, pcFP); err != nil {
		t.Fatal(err)
	}
	st, err := laptop.Workspace().Status()
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.JoinWorkspace(ctx, laptopFP, st.Group); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pc.RequestWorkspace(ctx, Folder(dir), first); err == nil || !strings.Contains(err.Error(), "leave the workspace group") {
		t.Errorf("a request with another root once joined: %v", err)
	}
	if got, err := pc.Root(); err != nil || got != second {
		t.Errorf("the root is %s, %v; want %s", got, err, second)
	}
}

// Each workspace cycle judges its root again as init did: a profile made
// since, whose projects lead into the root, stops the cycle before
// anything is read or sent.
func TestAWorkspaceCycleJudgesItsRootAgain(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	root := workspaceRoot(t)
	if _, err := s.InitWorkspace(ctx, Folder(t.TempDir()), root); err != nil {
		t.Fatal(err)
	}
	approved(t, s)
	if _, err := s.workspaceSync(ctx); err != nil {
		t.Fatalf("the first cycle: %v", err)
	}
	data := filepath.Join(root, "claude-data")
	if err := os.MkdirAll(filepath.Join(data, "C--src-app", "memory"), 0o700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(s.UserHome, ".claude-work")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	folderLink(t, filepath.Join(profile, "projects"), data)
	if r, err := s.workspaceSync(ctx); err == nil || r.Published != 0 {
		t.Errorf("a cycle whose root holds a profile's projects: published %d, %v", r.Published, err)
	}
}

// An ignore file larger than any of a thousand rules stops the cycle: it
// arrives from other machines.
func TestAnIgnoreFileTooLargeStopsTheWorkspaceCycle(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	root := workspaceRoot(t)
	if _, err := s.InitWorkspace(ctx, Folder(t.TempDir()), root); err != nil {
		t.Fatal(err)
	}
	approved(t, s)
	if err := os.WriteFile(filepath.Join(root, ".rukiignore"), bytes.Repeat([]byte("# a comment\n"), (1<<20)/12+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.workspaceSync(ctx); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("a cycle under an ignore file too large: %v", err)
	}
}

// A machine that left a group is not one the group still has: a leave that
// took it away from the other group says nothing of this one.
func TestAMachineThatLeftIsNotListed(t *testing.T) {
	t.Parallel()
	laptop, pc := machineAt(t), machineAt(t)
	bothGroups(t, laptop, pc)
	id, err := pc.identity(false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := pc.Leave(ctx, nil, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.Sync(ctx, DefaultPolicy(), false); !errors.Is(err, reconcile.ErrLeft) {
		t.Fatalf("the laptop's cycle after the PC left: %v", err)
	}
	if has, err := laptop.Lists(id.Machine); err != nil || has {
		t.Errorf("memory's group lists the PC that left: %v, %v", has, err)
	}
}

// approved previews s's workspace and approves the preview by its code, as
// a person does before a machine's first synchronization (design, step 12):
// what the root holds then goes as approved, anything later through the
// caps.
func approved(t *testing.T, s Station) {
	t.Helper()
	m, err := s.Workspace().member()
	if err != nil {
		t.Fatal(err)
	}
	root, err := s.Root()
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
