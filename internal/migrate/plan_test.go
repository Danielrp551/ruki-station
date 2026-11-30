package migrate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// fixture builds a home directory with one Claude Code profile and the cases
// a migration has to tell apart, and returns it with the folder to move.
type fixture struct {
	home, from, to, projects string
}

// tempDir is a temporary folder in the canonical form the plan works in, as
// Claude Code, git and the process table report it.
func tempDir(t *testing.T) string {
	t.Helper()
	return canonical(t.TempDir())
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	root := tempDir(t)
	f := fixture{
		home: filepath.Join(root, "home"),
		from: filepath.Join(root, "OneDrive", "ACME", "BILLING", "REPOS"),
		to:   filepath.Join(root, "src", "acme", "billing"),
	}
	f.projects = filepath.Join(f.home, ".claude", "projects")

	mkdir(t, f.from, "pipelines")
	mkdir(t, filepath.Dir(f.from), "REPOS-old")
	write(t, filepath.Join(f.home, ".claude", "settings.json"),
		`{"permissions":{"allow":["Read(`+jsonEsc(f.from)+`\\**)"]}}`)
	write(t, filepath.Join(f.home, ".claude.json"),
		`{"projects":{"`+filepath.ToSlash(f.from)+`":{"allowedTools":[]}},"machineID":"keep-me"}`)

	// The workspace itself: two sessions and a memory file.
	key := pathspell.ProjectKey(f.from)
	transcript(t, filepath.Join(f.projects, key, "s1.jsonl"), f.from)
	transcript(t, filepath.Join(f.projects, key, "s2.jsonl"), f.from)
	write(t, filepath.Join(f.projects, key, "s1", "tool-results", "r.txt"), "listed "+f.from+`\pipelines`)
	write(t, filepath.Join(f.projects, key, "memory", "MEMORY.md"), "Code lives in "+f.from+`\pipelines.`)

	// A session started in a subfolder: a key of its own, under the workspace.
	sub := filepath.Join(f.from, "pipelines")
	transcript(t, filepath.Join(f.projects, pathspell.ProjectKey(sub), "s3.jsonl"), sub)

	// A sibling folder whose key starts the same way. Not part of the move.
	sibling := filepath.Join(filepath.Dir(f.from), "REPOS-old")
	transcript(t, filepath.Join(f.projects, pathspell.ProjectKey(sibling), "s4.jsonl"), sibling)

	// A key with memory but no transcript, whose path cannot be told.
	write(t, filepath.Join(f.projects, key+"-mystery", "memory", "x.md"), "note")

	// A project script that mentions the workspace by path.
	write(t, filepath.Join(f.from, "pipelines", "run.py"), "ROOT = r'"+f.from+`\pipelines'`+"\n")

	// A git worktree inside the workspace: its .git is a file.
	write(t, filepath.Join(f.from, "wt-feature", ".git"), "gitdir: "+filepath.Join(f.from, "pipelines", ".git", "worktrees", "wt-feature"))
	return f
}

func TestPlanRenamesTheWorkspaceAndItsSubfoldersOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	got := map[string]string{}
	for _, r := range p.KeyRenames {
		got[r.OldKey] = r.NewKey
	}
	wantFrom, wantTo := pathspell.ProjectKey(f.from), pathspell.ProjectKey(f.to)
	if got[wantFrom] != wantTo {
		t.Errorf("workspace key: %q -> %q, want %q", wantFrom, got[wantFrom], wantTo)
	}
	subFrom := pathspell.ProjectKey(filepath.Join(f.from, "pipelines"))
	subTo := pathspell.ProjectKey(filepath.Join(f.to, "pipelines"))
	if got[subFrom] != subTo {
		t.Errorf("subfolder key: %q -> %q, want %q", subFrom, got[subFrom], subTo)
	}
	sibling := pathspell.ProjectKey(filepath.Join(filepath.Dir(f.from), "REPOS-old"))
	if _, renamed := got[sibling]; renamed {
		t.Errorf("the sibling folder %q would be renamed, but it is not inside the workspace", sibling)
	}
	if len(p.KeyRenames) != 2 {
		t.Errorf("KeyRenames = %+v, want exactly the workspace and its subfolder", p.KeyRenames)
	}
}

// A key that only has memory carries no record of the folder it belongs to.
// Guessing would risk moving somebody else's memory, so it is reported.
func TestAKeyWhosePathCannotBeToldIsAProblemNotAGuess(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	mystery := pathspell.ProjectKey(f.from) + "-mystery"
	for _, r := range p.KeyRenames {
		if r.OldKey == mystery {
			t.Fatalf("%s was renamed on a guess", mystery)
		}
	}
	if !anyContains(p.Problems, mystery) {
		t.Errorf("Problems = %v, want one naming %s", p.Problems, mystery)
	}
}

func TestPlanCountsEveryReferenceItWouldRewrite(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	kinds := map[string]int{}
	for _, r := range p.Rewrites {
		kinds[r.Kind] += r.Counts.Total()
	}
	for _, k := range []string{KindTranscript, KindToolResult, KindMemory, KindState, KindSettings} {
		if kinds[k] == 0 {
			t.Errorf("no %s references counted; got %v", k, kinds)
		}
	}
	for _, r := range p.Rewrites {
		if strings.Contains(r.Path, "REPOS-old") {
			t.Errorf("the sibling's files would be rewritten: %s", r.Path)
		}
	}
	if len(p.Worktrees) != 1 || !strings.HasSuffix(p.Worktrees[0].Linked, "wt-feature") {
		t.Errorf("Worktrees = %v, want the one inside the workspace", p.Worktrees)
	}
}

// The owner can settle a key the plan cannot attribute: claim it by naming
// its folder, from which the tool derives the key, or leave it on purpose.
func TestTheOwnerSettlesAKeyByClaimingItsFolderOrLeavingIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	mystery := pathspell.ProjectKey(f.from) + "-mystery"

	claimed, err := Build(Options{Home: f.home, From: f.from, To: f.to, Claim: []string{filepath.Join(f.from, "mystery")}})
	if err != nil {
		t.Fatalf("Build with a claim: %v", err)
	}
	want := pathspell.ProjectKey(filepath.Join(f.to, "mystery"))
	found := false
	for _, r := range claimed.KeyRenames {
		if r.OldKey == mystery {
			found = true
			if r.NewKey != want {
				t.Errorf("claimed %s -> %s, want %s", mystery, r.NewKey, want)
			}
		}
	}
	if !found || len(claimed.Problems) != 0 {
		t.Errorf("claimed key renamed: %v; Problems = %v, want none", found, claimed.Problems)
	}

	left, err := Build(Options{Home: f.home, From: f.from, To: f.to, Leave: []string{mystery}})
	if err != nil {
		t.Fatalf("Build leaving a key: %v", err)
	}
	for _, r := range left.KeyRenames {
		if r.OldKey == mystery {
			t.Errorf("%s was renamed although the owner chose to leave it", mystery)
		}
	}
	if len(left.Problems) != 0 || !anyContains(left.Warnings, mystery) {
		t.Errorf("Problems = %v, want none; Warnings = %v, want one naming %s", left.Problems, left.Warnings, mystery)
	}
}

// A claim or a leave that matches nothing is a typo or a stale belief, and
// either way the owner has to hear about it rather than have it ignored.
func TestAClaimOrLeaveThatMatchesNothingIsAProblem(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	mystery := pathspell.ProjectKey(f.from) + "-mystery"

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to,
		Claim: []string{filepath.Join(f.from, "not-a-real-folder")},
		Leave: []string{mystery, "C--no-such-key"}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !anyContains(p.Problems, "not-a-real-folder") || !anyContains(p.Problems, "C--no-such-key") {
		t.Errorf("Problems = %v, want one for the unmatched claim and one for the unmatched leave", p.Problems)
	}
	if _, err := Build(Options{Home: f.home, From: f.from, To: f.to, Claim: []string{filepath.Dir(f.from)}}); err == nil {
		t.Error("a claim outside the folder being moved was accepted")
	}
}

// A Python virtual environment records its own absolute path, in pyvenv.cfg,
// its activate scripts and its launchers, and Python does not support moving
// one. The plan names each one that records the folder and never rewrites part
// of one, whatever it is called.
func TestPlanReportsVirtualEnvironmentsAndLeavesThemWhole(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	env := filepath.Join(f.from, "pipelines", "env")
	write(t, filepath.Join(env, "pyvenv.cfg"), "home = C:\\Python312\ncommand = C:\\Python312\\python.exe -m venv "+env+"\n")
	write(t, filepath.Join(env, "Scripts", "activate.bat"), "set VIRTUAL_ENV="+env+"\n")
	write(t, filepath.Join(env, "Lib", "site-packages", "x.pth"), env+"\n")
	unrelated := filepath.Join(f.from, "tools-env")
	write(t, filepath.Join(unrelated, "pyvenv.cfg"), "home = C:\\Python312\n")

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(p.VirtualEnvs) != 1 || p.VirtualEnvs[0].Path != env {
		t.Errorf("VirtualEnvs = %v, want only %s, the one that records the folder", p.VirtualEnvs, env)
	}
	for _, r := range p.InsideTree {
		if within(r.Path, env) {
			t.Errorf("%s would be rewritten, leaving the environment half moved", r.Path)
		}
	}
}

// Planning reads only. A plan that changed anything would make every later
// guarantee about apply meaningless.
func TestPlanChangesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	before := snapshot(t, filepath.Dir(f.home))

	if _, err := Build(Options{Home: f.home, From: f.from, To: f.to}); err != nil {
		t.Fatalf("Build: %v", err)
	}
	after := snapshot(t, filepath.Dir(f.home))
	if len(before) != len(after) {
		t.Fatalf("file count changed: %d -> %d", len(before), len(after))
	}
	for path, content := range before {
		if after[path] != content {
			t.Errorf("%s changed", path)
		}
	}
}

func TestPlanRefusesWhatItCannotDoSafely(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	cases := map[string]Options{
		"destination exists":   {Home: f.home, From: f.from, To: f.from},
		"destination inside":   {Home: f.home, From: f.from, To: filepath.Join(f.from, "x")},
		"source missing":       {Home: f.home, From: filepath.Join(f.from, "nope"), To: f.to},
		"relative destination": {Home: f.home, From: f.from, To: `src\acme\billing`},
	}
	for name, opts := range cases {
		if _, err := Build(opts); err == nil {
			t.Errorf("%s: Build succeeded, want an error", name)
		}
	}
}

func transcript(t *testing.T, path, cwd string) {
	t.Helper()
	lines := []map[string]any{
		{"type": "session-owner"},
		{"type": "user", "cwd": cwd, "message": map[string]any{"content": "work in " + cwd}},
	}
	var b strings.Builder
	for _, l := range lines {
		raw, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	write(t, path, b.String())
}

func jsonEsc(s string) string { return strings.ReplaceAll(s, `\`, `\\`) }

func mkdir(t *testing.T, parts ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(parts...), 0o755); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		out[path] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func anyContains(list []string, sub string) bool {
	for _, s := range list {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
