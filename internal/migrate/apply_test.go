package migrate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// newApplyFixture is the fixture without the project folder whose path
// cannot be told, which the plan rightly refuses to decide.
func newApplyFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t)
	if err := os.RemoveAll(filepath.Join(f.projects, pathspell.ProjectKey(f.from)+"-mystery")); err != nil {
		t.Fatal(err)
	}
	return f
}

func applyOpts(t *testing.T, f fixture) ApplyOptions {
	t.Helper()
	return ApplyOptions{Options: Options{Home: f.home, From: f.from, To: f.to}, StateDir: t.TempDir()}
}

func TestApplyMovesEverythingAndUndoPutsItBack(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	root := filepath.Dir(f.home)
	before := snapshot(t, root)

	res, err := Apply(applyOpts(t, f))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if exists(f.from) || !exists(f.to) {
		t.Fatalf("after Apply: from exists=%v, to exists=%v", exists(f.from), exists(f.to))
	}
	newKey := filepath.Join(f.projects, pathspell.ProjectKey(f.to))
	if !exists(filepath.Join(newKey, "s1.jsonl")) {
		t.Errorf("the workspace's sessions are not under %s", newKey)
	}
	sibling := filepath.Join(f.projects, pathspell.ProjectKey(filepath.Join(filepath.Dir(f.from), "REPOS-old")))
	if !exists(filepath.Join(sibling, "s4.jsonl")) {
		t.Errorf("the sibling's project folder moved")
	}

	// Nothing Claude Code reads still points at the old folder, and every
	// JSON file is still JSON.
	for path, content := range snapshot(t, f.home) {
		if strings.Contains(path, "REPOS-old") {
			continue
		}
		if n := pathspell.Count(content, f.from).Total(); n > 0 {
			t.Errorf("%s still mentions the old folder %d times", path, n)
		}
		if strings.HasSuffix(path, ".json") && !json.Valid([]byte(content)) {
			t.Errorf("%s is no longer valid JSON", path)
		}
	}
	state := mustRead(t, filepath.Join(f.home, ".claude.json"))
	if !strings.Contains(state, `"machineID":"keep-me"`) || !strings.Contains(state, filepath.ToSlash(f.to)) {
		t.Errorf("~/.claude.json = %s", state)
	}
	script := mustRead(t, filepath.Join(f.to, "pipelines", "run.py"))
	if !strings.Contains(script, f.to) {
		t.Errorf("the project script was not rewritten: %s", script)
	}
	if res.Rewritten == 0 || res.References == 0 {
		t.Errorf("Result = %+v", res)
	}

	if _, err := Undo(f.home, res.Journal); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	assertSnapshot(t, root, before)
	if exists(filepath.Join(root, "src")) {
		t.Errorf("the folders created for the destination were left behind")
	}
}

// The property everything else rests on: a migration stopped after any
// number of steps, then rolled back, leaves every file exactly as it was.
func TestAMigrationStoppedAtAnyStepRollsBackExactly(t *testing.T) {
	t.Parallel()

	for k := 1; ; k++ {
		f := newApplyFixture(t)
		root := filepath.Dir(f.home)
		before := snapshot(t, root)

		opts := applyOpts(t, f)
		opts.failAt = k
		_, err := Apply(opts)
		if err == nil {
			if k < 5 {
				t.Fatalf("the migration finished after only %d steps; the fixture is too small to mean anything", k-1)
			}
			t.Logf("checked every stop point: %d steps", k-1)
			return
		}
		if !errors.Is(err, errInjected) {
			t.Fatalf("step %d: Apply failed on its own: %v", k, err)
		}
		assertSnapshot(t, root, before)
		if exists(f.to) || !exists(f.from) {
			t.Fatalf("step %d: the folder was not moved back", k)
		}
		if exists(filepath.Join(root, "src")) {
			t.Fatalf("step %d: the folders created for the destination were left behind", k)
		}
	}
}

// A bug that panics in the middle of a migration must not leave the folder
// moved and the rest half done. Found by an independent review, where a panic
// in a rewrite left exactly that.
func TestAMigrationThatPanicsAtAnyStepRollsBackExactly(t *testing.T) {
	t.Parallel()
	probe := newApplyFixture(t)
	res, err := Apply(applyOpts(t, probe))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	steps := len(res.Plan.Rewrites) + len(res.Plan.InsideTree) + len(res.Plan.KeyRenames) + len(res.Plan.Worktrees)
	for k := 1; k <= steps; k++ {
		f := newApplyFixture(t)
		root := filepath.Dir(f.home)
		before := snapshot(t, root)
		opts := applyOpts(t, f)
		opts.panicAt = k
		_, err := Apply(opts)
		if err == nil || !strings.Contains(err.Error(), "internal error") || !strings.Contains(err.Error(), "undone") {
			t.Fatalf("step %d: Apply = %v, want the panic reported as undone", k, err)
		}
		assertSnapshot(t, root, before)
	}
}

func TestApplyRefusesWhileASessionRunsInside(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	pid, created := startClaude(t, t.TempDir())
	register(t, f.home, pid, created, "busy", f.from)
	before := snapshot(t, filepath.Dir(f.home))

	if _, err := Apply(applyOpts(t, f)); err == nil || !strings.Contains(err.Error(), "running inside") {
		t.Fatalf("Apply = %v, want a refusal naming the running session", err)
	}
	assertSnapshot(t, filepath.Dir(f.home), before)
}

// A session that crashed leaves its registration behind. It must not block a
// migration forever.
func TestARegistrationWhoseProcessIsGoneDoesNotBlock(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	// A process that has already exited, so its pid is free.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exited := exec.CommandContext(t.Context(), self, "-test.run=^$")
	if err := exited.Run(); err != nil {
		t.Fatalf("running a process to exit: %v", err)
	}
	reg := fmt.Sprintf(`{"pid":%d,"sessionId":"x","cwd":%q}`, exited.ProcessState.Pid(), f.from)
	write(t, filepath.Join(f.home, ".claude", "sessions", "1.json"), reg)

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(p.Live) != 0 {
		t.Errorf("a registration whose process exited counted as live: %+v", p.Live)
	}
}

// On Windows a registration records when its process was created, so a pid
// that another process has since been given is told apart. Elsewhere Claude
// Code does not document that field, and a reused pid errs on the side of
// looking live, which can only delay a move, never break one.
func TestAPidReusedByAnotherProcessDoesNotBlock(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows registrations record a creation time to compare")
	}
	t.Parallel()
	f := newApplyFixture(t)
	reg := fmt.Sprintf(`{"pid":%d,"sessionId":"x","cwd":%q,"procStart":"1"}`, os.Getpid(), f.from)
	write(t, filepath.Join(f.home, ".claude", "sessions", "1.json"), reg)

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(p.Live) != 0 {
		t.Errorf("a pid reused by another process counted as the session: %+v", p.Live)
	}
}

func TestUndoRefusesToLoseWorkDoneAfterTheMigration(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	res, err := Apply(applyOpts(t, f))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	transcript := filepath.Join(f.projects, pathspell.ProjectKey(f.to), "s1.jsonl")
	fh, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(fh, `{"type":"user","message":{"content":"new work"}}`)
	fh.Close()

	if _, err := Undo(f.home, res.Journal); err == nil || !strings.Contains(err.Error(), "changed after the migration") {
		t.Fatalf("Undo = %v, want a refusal", err)
	}
	if !strings.Contains(mustRead(t, transcript), "new work") {
		t.Errorf("the new work was lost")
	}
}

// Real git, real worktrees: one inside the folder, and one outside it whose
// repository is inside. Both must work after the move and after undoing it.
func TestGitWorktreesWorkAfterTheMoveAndAfterUndo(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH; this test needs it to build real worktrees")
	}
	f := newApplyFixture(t)
	outside := filepath.Join(filepath.Dir(f.home), "outside-wt")
	app := filepath.Join(f.from, "app")
	mkdir(t, app)
	git(t, app, "init", "-q", "-b", "main")
	write(t, filepath.Join(app, "README.md"), "hi\n")
	git(t, app, "add", "README.md")
	git(t, app, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "init")
	git(t, app, "worktree", "add", "-q", filepath.Join(f.from, "app-wt"))
	git(t, app, "worktree", "add", "-q", outside)

	res, err := Apply(applyOpts(t, f))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	for _, w := range res.Warnings {
		if strings.Contains(w, "app-wt") || strings.Contains(w, "outside-wt") {
			t.Errorf("warning: %s", w)
		}
	}
	assertToplevel(t, filepath.Join(f.to, "app-wt"))
	assertToplevel(t, outside)
	assertToplevel(t, filepath.Join(f.to, "app"))

	if _, err := Undo(f.home, res.Journal); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	assertToplevel(t, filepath.Join(f.from, "app-wt"))
	assertToplevel(t, outside)
}

func assertToplevel(t *testing.T, dir string) {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "git", "-C", dir, "status", "--porcelain").CombinedOutput()
	if err != nil {
		t.Errorf("git status in %s: %v: %s", dir, err, out)
		return
	}
	top, err := exec.CommandContext(t.Context(), "git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Errorf("rev-parse in %s: %v", dir, err)
		return
	}
	if got := filepath.Clean(filepath.FromSlash(strings.TrimSpace(string(top)))); !strings.EqualFold(got, filepath.Clean(dir)) {
		t.Errorf("%s reports its top level as %s", dir, got)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func assertSnapshot(t *testing.T, root string, want map[string]string) {
	t.Helper()
	got := snapshot(t, root)
	for path, content := range want {
		g, ok := got[path]
		switch {
		case !ok:
			t.Errorf("%s is missing", path)
		case g != content:
			t.Errorf("%s changed:\n got %.120q\nwant %.120q", path, g, content)
		}
	}
	for path := range got {
		if _, ok := want[path]; !ok {
			t.Errorf("%s was left behind", path)
		}
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
