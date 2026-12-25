package repos

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The tests of what the independent review of 16a found (research 87).

// A1: a record never puts a clone where git, a tool or Claude Code reads the
// folder as its parent's own: x/.git in any case, x/node_modules, x/.claude,
// x/.vscode, a folder below a tool's. Nothing is made there.
func TestA1NoCloneInAFolderRead(t *testing.T) {
	l := newLab(t)
	l.serve(t, "example-org", "tool", map[string]string{"a.txt": "a\n"})
	m := labMachine(t, l, l.git(t, filepath.Join(t.TempDir(), "asked")))
	write(t, m.Root, map[string]string{"work/api/main.go": "package main\n", "work/.husky/x": "x"})
	s := open(t, m)
	for _, p := range []string{"work/api/.git", "work/api/.GIT", "work/api/node_modules", "work/api/.claude", "work/api/.vscode",
		"work/api/.githooks", "work/.husky/hooks", "work/api/.hg", "work/api/.venv"} {
		if seen := s.M.Looker().Look(context.Background(), p, Remote{Owner: "example-org", Name: "tool"}); seen.Here != Fenced {
			t.Errorf("%s is %+v, not fenced", p, seen)
		}
		out := s.Clone(context.Background(), choiceOf("example-org", "tool", p), false, time.Minute)
		if out.Done || out.Failure != FailPath {
			t.Errorf("a clone at %s did %+v", p, out)
		}
		if _, err := os.Lstat(filepath.Join(m.Root, filepath.FromSlash(p))); !os.IsNotExist(err) {
			t.Errorf("something was made at %s: %v", p, err)
		}
	}
	// Chosen so too.
	rec := Record{Machine: machineA, At: 1, Repos: []Repo{{Path: "work/api/.git", URL: "https://github.com/example-org/tool", By: ByOwner}}}
	st := s.State
	st.Approve("example-org", "lab-reader", 1)
	for _, ch := range (Chooser{Looker: s.M.Looker(), State: st, Now: time.Now()}).Choose(context.Background(), []Record{rec}) {
		if ch.Kind != Barred {
			t.Errorf("%s is chosen %v", ch.Repo.Path, ch.Kind)
		}
	}
}

// A2: the floor is kept for the checkout as the clone has it, whatever the
// record said of its size.
func TestA2FloorAtTheCheckout(t *testing.T) {
	l := newLab(t)
	l.serve(t, "example-org", "big", map[string]string{"zeros.bin": strings.Repeat("\x00", 40<<20)})
	m := labMachine(t, l, l.git(t, filepath.Join(t.TempDir(), "asked")))
	m.Floor = 10 << 30
	m.Free = func(string) (uint64, error) { return 10<<30 + 20<<20, nil }
	s := open(t, m)
	ch := choiceOf("example-org", "big", "big") // says 1 KiB of .git and 1 KiB checked out
	out := s.Clone(context.Background(), ch, false, time.Minute)
	if out.Done || out.Failure != FailDisk || !strings.Contains(out.Why, "checkout") {
		t.Fatalf("a checkout past the floor did %+v", out)
	}
	if _, err := os.Lstat(filepath.Join(m.Root, "big")); !os.IsNotExist(err) {
		t.Errorf("something is at its path: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(m.Root, "big"+StagingSuffix)); !os.IsNotExist(err) {
		t.Errorf("the staging folder is left: %v", err)
	}
}

// A3: a clone whose pushing is off never pushes anywhere: its push URL is no
// local path, and reaches no host.
func TestA3PushingOffReachesNothing(t *testing.T) {
	l := newLab(t)
	l.serve(t, "example-org", "tool", map[string]string{"a.txt": "a\n"})
	m := labMachine(t, l, l.git(t, filepath.Join(t.TempDir(), "asked")))
	s := open(t, m)
	ch := choiceOf("example-org", "tool", "tool")
	ch.Repo.NoPush = true
	if out := s.Clone(context.Background(), ch, false, time.Minute); !out.Done {
		t.Fatalf("%+v", out)
	}
	target := filepath.Join(m.Root, "tool")
	// A folder by the old guard's name, shaped as a bare repository, is no
	// way for a push either.
	write(t, target, map[string]string{"no-push/HEAD": "ref: refs/heads/main\n", "no-push/config": "[core]\n\tbare = true\n"})
	for _, d := range []string{"no-push/objects", "no-push/refs"} {
		if err := os.MkdirAll(filepath.Join(target, filepath.FromSlash(d)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "git", "push", "origin", "HEAD:refs/heads/pushed")
	cmd.Dir = target
	cmd.Env = append(cleanEnv(), append(isolated(testConfig(t)), "GIT_SSL_CAINFO="+l.cert, "GIT_TERMINAL_PROMPT=0")...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("a push from a clone whose pushing is off went: %s", out)
	}
	if n := l.pushes.Load(); n != 0 {
		t.Errorf("the push reached the remote %d times", n)
	}
	if !pushOff(NoPush) || !strings.HasPrefix(NoPush, "https://") || !strings.Contains(NoPush, ".invalid/") {
		t.Errorf("the guard %q is not one this program reads back as pushing off, on a name that never resolves", NoPush)
	}
}

// B-F1: a state lost (a program folder made anew) knows from this machine's
// own record what it had and removed: the record keeps its tombstones, and
// what the owner removed is not cloned back after a new yes.
func TestBF1ALostStateKeepsWhatWasRemoved(t *testing.T) {
	l := newLab(t)
	l.serve(t, "example-org", "tool", map[string]string{"main.go": "package main\n"})
	laptop, pc, c := twoMachines(t, l)
	tool := repoAt(t, laptop.Root, "work/tool")
	plainGit(t, tool, "remote", "add", "origin", "https://github.com/example-org/tool.git")
	turn(t, laptop, onAC)
	s := open(t, pc)
	if err := s.Approve("example-org", "lab-reader"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if r := turn(t, pc, onAC); !slices.Equal(r.Cloned, []string{"work/tool"}) {
		t.Fatalf("%+v", r)
	}
	if err := os.RemoveAll(filepath.Join(pc.Root, "work", "tool")); err != nil {
		t.Fatal(err)
	}
	c.pass(7 * time.Hour)
	turn(t, pc, onAC)
	if !goneIn(t, pc, "work/tool") {
		t.Fatal("the PC's record does not say it is gone")
	}
	// The state is lost: a program folder made anew.
	if err := os.Remove(filepath.Join(pc.Dir, stateFile)); err != nil {
		t.Fatal(err)
	}
	s = open(t, pc)
	if err := s.Approve("example-org", "lab-reader"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	c.pass(7 * time.Hour)
	if r := turn(t, pc, onAC); len(r.Cloned) > 0 {
		t.Fatalf("what the owner removed was cloned back: %+v", r)
	}
	c.pass(7 * time.Hour)
	turn(t, pc, onAC)
	if !goneIn(t, pc, "work/tool") {
		t.Error("a record written after the state was lost dropped the tombstone")
	}
}

// goneIn tells whether m's record in the config root says p is gone there.
func goneIn(t *testing.T, m Machine, p string) bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(m.ConfigRoot, filepath.FromSlash(RecordFile(m.ID))))
	if err != nil {
		t.Fatal(err)
	}
	r, err := DecodeRecord(m.ID, data)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(r.Gone, func(g Gone) bool { return g.Path == p })
}

// B-F2: a repository still there is never taken for gone: an index of zeros,
// an orphan branch with no commit yet; one the rules now leave out (an ignore
// line, a virtual environment's marker above it) is dropped, not gone.
func TestBF2NotGoneWhileItIsThere(t *testing.T) {
	l := newLab(t)
	laptop, _, c := twoMachines(t, l)
	zeroed := repoAt(t, laptop.Root, "a/zeroed")
	orphan := repoAt(t, laptop.Root, "a/orphan")
	repoAt(t, laptop.Root, "p1/ignored")
	repoAt(t, laptop.Root, "p2/venv")
	if r := turn(t, laptop, onAC); r.Found != 4 {
		t.Fatalf("%+v", r)
	}
	index := filepath.Join(zeroed, ".git", "index")
	info, err := os.Stat(index)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(index, make([]byte, info.Size()), 0o600); err != nil {
		t.Fatal(err)
	}
	plainGit(t, orphan, "checkout", "-q", "--orphan", "fresh")
	write(t, laptop.Root, map[string]string{".rukiignore": "p1/\n", "p2/pyvenv.cfg": "home = x\n"})
	rules, errs := workspace.ParseRules([]byte("p1/\n"))
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	laptop.Rules = rules
	// The scan alone keeps the one whose index is zeros, its problem said.
	found, err := Scanner{Root: laptop.Root, Rules: rules, Git: laptop.git()}.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(found.Repos, func(r Repo) bool { return r.Path == "a/zeroed" }) ||
		!slices.ContainsFunc(found.Problems, func(p string) bool { return strings.HasPrefix(p, "a/zeroed:") }) {
		t.Errorf("the scan found %+v, said %v", found.Repos, found.Problems)
	}
	c.pass(7 * time.Hour)
	r := turn(t, laptop, onAC)
	if !r.Scanned || !r.Complete {
		t.Fatalf("%+v", r)
	}
	st, err := LoadState(laptop.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Gone) != 0 {
		t.Errorf("taken for gone: %+v", st.Gone)
	}
	var known []string
	for _, k := range st.Known {
		known = append(known, k.Path)
	}
	if !slices.Equal(known, []string{"a/orphan", "a/zeroed"}) {
		t.Errorf("known: %v", known)
	}
	if !slices.ContainsFunc(st.Problems, func(p string) bool { return strings.HasPrefix(p, "a/orphan: its .git is there") }) {
		t.Errorf("the repository kept is not said: %v", st.Problems)
	}
}

// B-F3 and B-F5: the scan's git runs end at its deadline, which cuts it; a
// cut scan counts for nothing, and is tried again an hour later; no scan is
// begun with too little time.
func TestBF3CutScansCountForNothing(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := Machine{ID: machineB, Root: t.TempDir(), Dir: t.TempDir(), ConfigRoot: t.TempDir(),
		Git: Git{Program: exe, env: []string{slowEnv + "=1"}}}
	repoAt(t, m.Root, "a")
	c := &clock{now: time.Now()}
	m.Now = c.Now
	s := open(t, m)
	if scanned, _, _, err := s.Scan(context.Background(), time.Now().Add(time.Minute), false); err != nil || scanned {
		t.Fatalf("a scan was begun with a minute left: %v %v", scanned, err)
	}
	least := scanLeast
	scanLeast = 0
	t.Cleanup(func() { scanLeast = least })
	began := time.Now()
	scanned, cut, _, err := s.Scan(context.Background(), time.Now().Add(2*time.Second), false)
	if err != nil || !scanned || !cut {
		t.Fatalf("scanned %v, cut %v, %v", scanned, cut, err)
	}
	if took := time.Since(began); took > 30*time.Second {
		t.Errorf("the scan ended %v after it began, past its deadline of two seconds", took)
	}
	if s.State.Scanned != 0 || s.State.Cut == 0 {
		t.Errorf("a cut scan counted: scanned %d, cut %d", s.State.Scanned, s.State.Cut)
	}
	c.pass(30 * time.Minute)
	if s.scanDue(c.now, time.Time{}, false) {
		t.Error("a scan is due half an hour after one was cut")
	}
	c.pass(31 * time.Minute)
	if !s.scanDue(c.now, time.Time{}, false) {
		t.Error("no scan is due an hour after one was cut")
	}
}

// B-F4: an entry the record would refuse is left out of it, said, and the
// record is still written.
func TestBF4OneEntryNeverFreezesTheRecord(t *testing.T) {
	root := t.TempDir()
	repoAt(t, root, "work/fine")
	repoAt(t, root, "work/a\u0085b")
	nfc, nfd := "work/caf\u00e9", "work/cafe\u0301"
	repoAt(t, root, nfc)
	alike := os.Mkdir(filepath.Join(root, filepath.FromSlash(nfd)), 0o700) == nil
	if alike {
		repoAt(t, root, nfd)
	}
	found, err := Scanner{Root: root, Git: scanGit(t)}.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, r := range found.Repos {
		paths = append(paths, r.Path)
	}
	if slices.Contains(paths, "work/a\u0085b") || !slices.Contains(paths, "work/fine") {
		t.Errorf("found %q", paths)
	}
	if alike && len(paths) != 2 {
		t.Errorf("two paths alike by Unicode form were both kept: %q", paths)
	}
	if !slices.ContainsFunc(found.Problems, func(p string) bool { return strings.Contains(p, "is left out of the record") }) {
		t.Errorf("what was left out is not said: %v", found.Problems)
	}
	st := State{}
	st.Took(found, 1, nil)
	st.Known = append(st.Known, Repo{Path: strings.Repeat("x", 225), Remote: RemoteNone, By: ByOwner})
	if _, err := st.Record(machineA, 1).Encode(); err != nil {
		t.Errorf("the record does not encode: %v", err)
	}
}

// C3: a clone a person stops is said stopped, and nothing is remembered of
// it: neither a checkout refused nor a try.
func TestC3AStoppedCloneIsNoFailure(t *testing.T) {
	l := newLab(t)
	m := labMachine(t, l, l.git(t, filepath.Join(t.TempDir(), "asked")))
	s := open(t, m)
	ctx, stop := context.WithCancel(context.Background())
	go func() { time.Sleep(time.Second); stop() }()
	out := s.Clone(ctx, choiceOf(slowOwner, "tool", "tool"), true, time.Minute)
	if out.Done || out.Failure != FailStopped {
		t.Fatalf("a stopped clone did %+v", out)
	}
	if len(s.State.Tries) != 0 {
		t.Errorf("a stopped clone is remembered as a try: %+v", s.State.Tries)
	}
}

// A4 and A13: a staging folder is taken away only when it is this
// program's: with its mark, or made after it was named and holding nothing
// but a mark a power cut left unwritten; an empty folder older than that is
// the owner's.
func TestA4StagingFoldersOfThisProgramAlone(t *testing.T) {
	root := t.TempDir()
	c := Cloner{Looker: Looker{Root: root}}
	cut := Staging{Path: "cut" + StagingSuffix, Token: "11111111111111111111111111111111", At: time.Now().Unix()}
	dir := filepath.Join(root, cut.Path)
	write(t, dir, map[string]string{stagingMark: "{\"tok"})
	if err := c.takeAway(cut); err != nil {
		t.Errorf("a staging folder whose mark was cut is left: %v", err)
	}
	old := Staging{Path: "old" + StagingSuffix, Token: "22222222222222222222222222222222", At: time.Now().Add(time.Hour).Unix()}
	if err := os.Mkdir(filepath.Join(root, old.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := c.takeAway(old); err == nil {
		t.Error("an empty folder made before it was named was taken away")
	}
	if _, err := os.Stat(filepath.Join(root, old.Path)); err != nil {
		t.Errorf("the owner's folder is gone: %v", err)
	}
}

// The turn and repos say the same of a path that differs by case.
func TestCaseAlikeIsOneWord(t *testing.T) {
	root := t.TempDir()
	api := repoAt(t, root, "work/api")
	plainGit(t, api, "remote", "add", "origin", "https://github.com/example-org/api")
	st := State{Known: []Repo{{Path: "work/api", URL: "https://github.com/example-org/api", By: ByOwner}}}
	rec := Record{Machine: machineA, At: 1, Repos: []Repo{{Path: "work/API", URL: "https://github.com/example-org/api", By: ByOwner}}}
	l := Looker{Root: root, Git: scanGit(t)}
	turn := (Chooser{Looker: l, State: st, Now: time.Now()}).Choose(context.Background(), []Record{rec})
	look := (Chooser{Looker: l, State: st, Now: time.Now(), Disk: true}).Choose(context.Background(), []Record{rec})
	if len(turn) != 1 || len(look) != 1 || turn[0].Kind != look[0].Kind || turn[0].Kind != Taken {
		t.Errorf("the turn says %+v, repos %+v", turn, look)
	}
}
