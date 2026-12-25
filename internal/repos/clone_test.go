package repos

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

const (
	machineA = "0123456789abcdef0123456789abcdef"
	machineB = "fedcba9876543210fedcba9876543210"
)

// labMachine is a machine of the lab's, with its root, its folder and a disk
// that has room.
func labMachine(t *testing.T, l *lab, g Git) Machine {
	t.Helper()
	return Machine{ID: machineB, Root: t.TempDir(), Dir: t.TempDir(), ConfigRoot: t.TempDir(), Others: []string{machineA},
		Git: g, Free: func(string) (uint64, error) { return 1 << 40, nil }, base: l.base}
}

func choiceOf(owner, name, at string) Choice {
	r := Remote{Owner: owner, Name: name}
	return Choice{Kind: ToClone, Repo: Repo{Path: at, URL: r.URL(), By: ByOwner, Git: 1 << 10, Tree: 1 << 10},
		Remote: r, Owner: Owner{Name: owner, Account: "lab-reader"}}
}

func open(t *testing.T, m Machine) *Session {
	t.Helper()
	s, err := Open(m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// A clone is made beside its place, with the mark in it, set as its record
// says, and renamed into place: the URL names the account, pushing is off,
// the user is the repository's own, and nothing of the staging folder is
// left.
func TestLabClones(t *testing.T) {
	l := newLab(t)
	l.serve(t, "example-org", "tool", map[string]string{"README.md": "hello\n", "src/main.go": "package main\n"})
	m := labMachine(t, l, l.git(t, filepath.Join(t.TempDir(), "asked")))
	s := open(t, m)
	ch := choiceOf("example-org", "tool", "work/example/tool")
	ch.Repo.NoPush, ch.Repo.Name, ch.Repo.Email = true, "Some One", "some.one@example.org"
	out := s.Clone(context.Background(), ch, false, time.Minute)
	if !out.Done {
		t.Fatalf("the clone was not made: %+v", out)
	}
	target := filepath.Join(m.Root, "work", "example", "tool")
	if data, err := os.ReadFile(filepath.Join(target, "src", "main.go")); err != nil || string(data) != "package main\n" {
		t.Fatalf("its files are not there: %q %v", data, err)
	}
	cfg := plainGit(t, target, "config", "--local", "--list")
	for _, want := range []string{"remote.origin.url=https://lab-reader@127.0.0.1:", "remote.origin.pushurl=" + NoPush,
		"user.name=Some One", "user.email=some.one@example.org"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("its configuration lacks %q:\n%s", want, cfg)
		}
	}
	if strings.Contains(cfg, "tagopt") || strings.Contains(cfg, "core.hookspath") || strings.Contains(cfg, "fsync") {
		t.Errorf("its configuration holds what only the clone's own git was given:\n%s", cfg)
	}
	if _, err := os.Lstat(target + StagingSuffix); !os.IsNotExist(err) {
		t.Errorf("the staging folder is left: %v", err)
	}
	if len(s.State.Staging) != 0 {
		t.Errorf("the state still names a staging folder: %+v", s.State.Staging)
	}
	if k, ok := s.State.known("work/example/tool"); !ok || k.By != ByRuki {
		t.Errorf("the clone is not known as this program's: %+v %v", k, ok)
	}
	// Made again, it is here already: nothing is done over it. (The lab's
	// server is in GitHub's place; the repository is told to be GitHub's.)
	plainGit(t, target, "remote", "set-url", "origin", "https://lab-reader@github.com/example-org/tool.git")
	if out := s.Clone(context.Background(), ch, false, time.Minute); !out.Done || out.Why != "it is here already" {
		t.Errorf("a second clone did %+v", out)
	}
}

// A path that is taken is never cloned over, whatever is there.
func TestLabNeverOverAnything(t *testing.T) {
	l := newLab(t)
	l.serve(t, "example-org", "tool", map[string]string{"a.txt": "a\n"})
	m := labMachine(t, l, l.git(t, filepath.Join(t.TempDir(), "asked")))
	s := open(t, m)
	for _, make := range []func(p string) error{
		func(p string) error { return os.Mkdir(p, 0o700) },
		func(p string) error { return os.WriteFile(p, []byte("x"), 0o600) },
		func(p string) error { return os.WriteFile(p+StagingSuffix, []byte("not ours"), 0o600) },
	} {
		root := t.TempDir()
		s.M.Root = root
		target := filepath.Join(root, "tool")
		if err := make(target); err != nil {
			t.Fatal(err)
		}
		out := s.Clone(context.Background(), choiceOf("example-org", "tool", "tool"), false, time.Minute)
		if out.Done || out.Failure != FailPath {
			t.Errorf("a clone over what is there did %+v", out)
		}
		entries, _ := os.ReadDir(root)
		if len(entries) != 1 {
			t.Errorf("the root holds %d entries after it, not only what was there", len(entries))
		}
	}
}

// The rename puts a clone in place only while its path is free: something
// put there after the checkout keeps it out, and the clone is taken away.
func TestLabRenameOnlyWhenFree(t *testing.T) {
	l := newLab(t)
	l.serve(t, "example-org", "tool", map[string]string{"a.txt": "a\n"})
	target := filepath.Join(t.TempDir(), "taken")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := renameNew(t.TempDir(), target); err == nil {
		t.Fatal("a folder was renamed over another, empty")
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := renameNew(t.TempDir(), file); err == nil {
		t.Fatal("a folder was renamed over a file")
	}
}

// What the remote refuses (401, 404) is told as no account here that reads
// it, at once, with nothing shown: the askpass fails at once, and nothing is
// left at its path.
func TestLabRefusalsAskNothing(t *testing.T) {
	l := newLab(t)
	l.serve(t, privateOwner, "secret-tool", map[string]string{"a.txt": "a\n"})
	asked := filepath.Join(t.TempDir(), "asked")
	m := labMachine(t, l, l.git(t, asked))
	s := open(t, m)
	for _, owner := range []string{privateOwner, goneOwner} {
		began := time.Now()
		out := s.Clone(context.Background(), choiceOf(owner, "secret-tool", owner), false, 2*time.Minute)
		if out.Done || out.Failure != FailAccess {
			t.Errorf("%s: the refusal did %+v", owner, out)
		}
		if took := time.Since(began); took > time.Minute {
			t.Errorf("%s: the refusal took %v", owner, took)
		}
		if _, err := os.Lstat(filepath.Join(m.Root, owner)); !os.IsNotExist(err) {
			t.Errorf("%s: something is left at its path: %v", owner, err)
		}
		if _, err := os.Lstat(filepath.Join(m.Root, owner+StagingSuffix)); !os.IsNotExist(err) {
			t.Errorf("%s: the staging folder is left: %v", owner, err)
		}
		if tr := s.State.Tries[workspace.Fold(owner)]; tr.Kind != FailAccess || tr.again(time.Now().Add(48*time.Hour)) {
			t.Errorf("%s: the try is remembered as %+v, which the turn would try again", owner, tr)
		}
	}
	// The 401 was asked of the askpass, which failed: git asked nothing else.
	data, err := os.ReadFile(asked)
	if err != nil || !strings.Contains(string(data), "Password for") {
		t.Errorf("the askpass was not what git asked: %q %v", data, err)
	}
}

// A clone that does not end in its time is ended whole: git, git-remote-https
// and the credential helper it waits for (84, B4), and the staging folder is
// taken away.
func TestLabTimeOutLeavesNothingRunning(t *testing.T) {
	l := newLab(t)
	l.serve(t, privateOwner, "slow", map[string]string{"a.txt": "a\n"})
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pids := t.TempDir()
	g := l.git(t, filepath.Join(t.TempDir(), "asked"), "[credential]", "\thelper = \"!'"+filepath.ToSlash(exe)+"'\"")
	g.env = append(g.env, helperEnv+"="+pids)
	m := labMachine(t, l, g)
	s := open(t, m)
	began := time.Now()
	out := s.Clone(context.Background(), choiceOf(privateOwner, "slow", "slow"), false, 8*time.Second)
	if out.Done || out.Failure != FailTime {
		t.Fatalf("the clone did %+v", out)
	}
	if took := time.Since(began); took > time.Minute {
		t.Errorf("it took %v to end", took)
	}
	found, _ := filepath.Glob(filepath.Join(pids, "helper-*.pid"))
	if len(found) == 0 {
		t.Fatal("the credential helper was never started: the test proves nothing")
	}
	for _, f := range found {
		data, _ := os.ReadFile(f)
		pid, _ := strconv.Atoi(string(data))
		deadline := time.Now().Add(30 * time.Second)
		for alive(pid) {
			if time.Now().After(deadline) {
				t.Fatalf("the credential helper %d is still running after its git was ended", pid)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	if _, err := os.Lstat(filepath.Join(m.Root, "slow"+StagingSuffix)); !os.IsNotExist(err) {
		t.Errorf("the staging folder is left: %v", err)
	}
	if tr := s.State.Tries[workspace.Fold("slow")]; tr.Kind != FailTime || !tr.again(time.Now().Add(2*time.Hour)) {
		t.Errorf("a first time out is remembered as %+v", tr)
	}
}

// A server that never answers is a time out too, ended whole.
func TestLabSilentServerTimesOut(t *testing.T) {
	l := newLab(t)
	m := labMachine(t, l, l.git(t, filepath.Join(t.TempDir(), "asked")))
	s := open(t, m)
	out := s.Clone(context.Background(), choiceOf(slowOwner, "tool", "tool"), false, 5*time.Second)
	if out.Done || out.Failure != FailTime {
		t.Fatalf("the clone did %+v", out)
	}
}

// The disk's floor keeps a clone out before it starts, and ends one under
// way when the disk reaches it, whatever the record said of its size.
func TestLabFloor(t *testing.T) {
	l := newLab(t)
	l.serve(t, "example-org", "tool", map[string]string{"a.txt": "a\n"})
	m := labMachine(t, l, l.git(t, filepath.Join(t.TempDir(), "asked")))
	m.Floor = 10 << 30
	m.Free = func(string) (uint64, error) { return 10<<30 + 1<<20, nil }
	s := open(t, m)
	out := s.Clone(context.Background(), choiceOf("example-org", "tool", "tool"), false, time.Minute)
	if out.Done || out.Failure != FailDisk || out.Short == 0 {
		t.Fatalf("a clone past the floor did %+v", out)
	}
	if _, err := os.Lstat(filepath.Join(m.Root, "tool")); !os.IsNotExist(err) {
		t.Errorf("something is at its path: %v", err)
	}
	// Under way: the slow server keeps it running, and the disk fills.
	free := make(chan uint64, 1)
	free <- 1 << 40
	m.Free = func(string) (uint64, error) {
		select {
		case f := <-free:
			return f, nil
		default:
			return 1 << 20, nil
		}
	}
	s.M = m
	c := s.cloner()
	c.Git, c.watch = s.M.git(), 100*time.Millisecond
	out = c.Clone(context.Background(), choiceOf(slowOwner, "tool", "slow").Repo, Remote{Owner: slowOwner, Name: "tool"}, "lab-reader", time.Minute)
	if out.Done || out.Failure != FailDisk {
		t.Fatalf("a clone under way as the disk filled did %+v", out)
	}
	if _, err := os.Lstat(filepath.Join(m.Root, "slow"+StagingSuffix)); !os.IsNotExist(err) {
		t.Errorf("the staging folder is left: %v", err)
	}
}

// A power cut mid-clone leaves a staging folder: the next command takes it
// away, as it holds the mark of the token its state named, and leaves a
// folder of that name that is not this program's.
func TestPowerCutMidClone(t *testing.T) {
	m := Machine{ID: machineB, Root: t.TempDir(), Dir: t.TempDir(), ConfigRoot: t.TempDir()}
	ours := Staging{Path: "a/tool" + StagingSuffix, Token: "11112222333344445555666677778888", URL: "https://github.com/example-org/tool"}
	theirs := Staging{Path: "b/tool" + StagingSuffix, Token: "99990000999900009999000099990000", URL: "https://github.com/example-org/tool"}
	empty := Staging{Path: "c/tool" + StagingSuffix, Token: "aaaabbbbccccddddaaaabbbbccccdddd"}
	for _, st := range []Staging{ours, theirs, empty} {
		dir := filepath.Join(m.Root, filepath.FromSlash(st.Path))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Ours: the mark, and a clone half made, its pack read-only as git
	// leaves one.
	oursDir := filepath.Join(m.Root, filepath.FromSlash(ours.Path))
	if err := writeMark(oursDir, ours); err != nil {
		t.Fatal(err)
	}
	pack := filepath.Join(oursDir, stagingRepo, ".git", "objects", "pack")
	if err := os.MkdirAll(pack, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pack, "pack-1.pack"), make([]byte, 1000), 0o400); err != nil {
		t.Fatal(err)
	}
	// Not ours: the owner's own folder by that name, with a mark of another
	// token.
	theirsDir := filepath.Join(m.Root, filepath.FromSlash(theirs.Path))
	other := theirs
	other.Token = "00000000000000000000000000000000"
	if err := writeMark(theirsDir, other); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(theirsDir, "notes.md"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := State{Format: stateFormat, Staging: []Staging{ours, theirs, empty}}
	if err := st.Save(m.Dir); err != nil {
		t.Fatal(err)
	}
	s := open(t, m)
	if _, err := os.Lstat(oursDir); !os.IsNotExist(err) {
		t.Errorf("this program's staging folder is left: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(m.Root, filepath.FromSlash(empty.Path))); !os.IsNotExist(err) {
		t.Errorf("the empty staging folder is left: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(theirsDir, "notes.md")); err != nil || string(data) != "mine" {
		t.Errorf("a folder that is not this program's was touched: %q %v", data, err)
	}
	if len(s.State.Staging) != 1 || s.State.Staging[0].Path != theirs.Path {
		t.Errorf("the state names %+v", s.State.Staging)
	}
}

// A clone put in place before a power cut, its staging folder left with its
// mark alone, is known as this program's at the next command.
func TestPowerCutAfterTheRename(t *testing.T) {
	l := newLab(t)
	l.serve(t, "example-org", "tool", map[string]string{"a.txt": "a\n"})
	m := labMachine(t, l, l.git(t, filepath.Join(t.TempDir(), "asked")))
	s := open(t, m)
	if out := s.Clone(context.Background(), choiceOf("example-org", "tool", "tool"), false, time.Minute); !out.Done {
		t.Fatalf("%+v", out)
	}
	s.Close()
	st, err := LoadState(m.Dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Known = nil
	left := Staging{Path: "tool" + StagingSuffix, Token: "12341234123412341234123412341234", URL: "https://github.com/example-org/tool"}
	st.Staging = []Staging{left}
	if err := st.Save(m.Dir); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(m.Root, left.Path)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeMark(dir, left); err != nil {
		t.Fatal(err)
	}
	// The lab's remote is in GitHub's place: the repository there names
	// it, as the record's URL is GitHub's.
	plainGit(t, filepath.Join(m.Root, "tool"), "remote", "set-url", "origin", "https://github.com/example-org/tool")
	s = open(t, m)
	if k, ok := s.State.known("tool"); !ok || k.By != ByRuki {
		t.Errorf("the clone put in place is known as %+v %v", k, ok)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("the staging folder is left: %v", err)
	}
}

// The environment of a git that runs by itself asks nothing of anybody.
func TestNothingCanAsk(t *testing.T) {
	t.Setenv("GIT_ASKPASS", "someone-elses-askpass")
	t.Setenv("SSH_ASKPASS", "someone-elses-askpass")
	t.Setenv("GCM_INTERACTIVE", "always")
	t.Setenv("GIT_DIR", "elsewhere")
	env := Git{Askpass: "fails"}.environ()
	has := func(v string) bool {
		for _, e := range env {
			if e == v {
				return true
			}
		}
		return false
	}
	for _, want := range []string{"GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=fails", "SSH_ASKPASS=fails", "GCM_INTERACTIVE=never",
		"GCM_GUI_PROMPT=false", "GIT_ALLOW_PROTOCOL=https", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_LFS_SKIP_SMUDGE=1", AskpassEnv + "=1"} {
		if !has(want) {
			t.Errorf("the environment lacks %s", want)
		}
	}
	for _, gone := range []string{"GIT_ASKPASS=someone-elses-askpass", "SSH_ASKPASS=someone-elses-askpass", "GCM_INTERACTIVE=always", "GIT_DIR=elsewhere"} {
		if has(gone) {
			t.Errorf("the environment keeps %s", gone)
		}
	}
	console := Git{Askpass: "fails", Console: true}.environ()
	for _, e := range console {
		if strings.HasPrefix(e, "GIT_TERMINAL_PROMPT=") || strings.HasPrefix(e, "GCM_INTERACTIVE=") || strings.HasPrefix(e, "GIT_ASKPASS=") {
			t.Errorf("the owner's console is given %s: the credential helper could not ask there", e)
		}
	}
	args := strings.Join(Git{Hooks: "H"}.with(), " ")
	for _, want := range []string{"core.fsmonitor=false", "core.hooksPath=H"} {
		if !strings.Contains(args, want) {
			t.Errorf("git is not given %s: %s", want, args)
		}
	}
}

// alive tells whether a process runs.
func alive(pid int) bool {
	if runtime.GOOS == "linux" {
		data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return false
		}
		_, rest, _ := strings.Cut(string(data), ") ")
		return !strings.HasPrefix(rest, "Z")
	}
	return processAlive(pid)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A repository the owner made at the path meanwhile is here already: it is
// not cloned over, and not taken for this program's clone.
func TestLabTheOwnersIsNotTakenForAClone(t *testing.T) {
	l := newLab(t)
	m := labMachine(t, l, l.git(t, filepath.Join(t.TempDir(), "asked")))
	own := repoAt(t, m.Root, "tool")
	plainGit(t, own, "remote", "add", "origin", "https://github.com/example-org/tool")
	s := open(t, m)
	out := s.Clone(context.Background(), choiceOf("example-org", "tool", "tool"), false, time.Minute)
	if !out.Done || !out.Already {
		t.Fatalf("a clone over the owner's repository did %+v", out)
	}
	if k, ok := s.State.known("tool"); ok && k.By == ByRuki {
		t.Errorf("the owner's repository is taken for this program's clone: %+v", k)
	}
}

// Something put at the path while the clone was made keeps it out: the
// clone is taken away, and what came is left as it is (the rename itself
// never replaces either: TestLabRenameOnlyWhenFree).
func TestLabSomethingCameMeanwhile(t *testing.T) {
	l := newLab(t)
	l.serve(t, "example-org", "tool", map[string]string{"a.txt": "a\n"})
	m := labMachine(t, l, l.git(t, filepath.Join(t.TempDir(), "asked")))
	s := open(t, m)
	target := filepath.Join(m.Root, "tool")
	c := s.cloner()
	c.Git = s.M.git()
	c.placing = func() {
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, "mine.txt"), []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out := c.Clone(context.Background(), choiceOf("example-org", "tool", "tool").Repo, Remote{Owner: "example-org", Name: "tool"}, "lab-reader", time.Minute)
	if out.Done || out.Failure != FailPath {
		t.Fatalf("a clone was put over what came at its path: %+v", out)
	}
	if data, err := os.ReadFile(filepath.Join(target, "mine.txt")); err != nil || string(data) != "mine" {
		t.Errorf("what came at the path was touched: %q %v", data, err)
	}
	if _, err := os.Lstat(target + StagingSuffix); !os.IsNotExist(err) {
		t.Errorf("the staging folder is left: %v", err)
	}
}
