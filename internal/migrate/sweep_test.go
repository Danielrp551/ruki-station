package migrate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// movedWithLeftovers applies the fixture's migration and then puts references
// to the old folder back in the three places they come back from: a running
// Claude Code writing its copy of the state over the rewritten one, command
// output in a transcript that an earlier version did not recognise, and a
// project file written after the move. It returns the files that mention the
// old folder again.
func movedWithLeftovers(t *testing.T) (fixture, []string) {
	t.Helper()
	f := newApplyFixture(t)
	if _, err := Apply(applyOpts(t, f)); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	state := filepath.Join(f.home, ".claude.json")
	write(t, state, `{"projects":{"`+filepath.ToSlash(f.from)+`":{"allowedTools":[]}},"machineID":"keep-me"}`)

	session := filepath.Join(f.projects, pathspell.ProjectKey(f.to), "s1.jsonl")
	b, err := os.ReadFile(session)
	if err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","toolUseResult":"Mode  Name\r\n` + jsonEsc(f.from) + `\\pipelines\\run.py"}` + "\n"
	write(t, session, string(b)+line)

	notes := filepath.Join(f.to, "notes.md")
	write(t, notes, "The pipelines live in "+f.from+`\pipelines`+"\n")
	return f, []string{state, session, notes}
}

func sweepOpts(t *testing.T, f fixture) ApplyOptions {
	t.Helper()
	return ApplyOptions{Options: Options{Home: f.home, From: f.from, To: f.to}, StateDir: t.TempDir()}
}

func TestSweepRewritesWhatAMoveLeftBehind(t *testing.T) {
	t.Parallel()
	f, left := movedWithLeftovers(t)

	p, err := BuildSweep(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("BuildSweep: %v", err)
	}
	planned := map[string]bool{}
	for _, r := range append(append([]Rewrite{}, p.Rewrites...), p.InsideTree...) {
		planned[r.Path] = true
	}
	for _, l := range left {
		if !planned[l] {
			t.Errorf("the sweep plan misses %s", l)
		}
	}

	// A sibling of the new folder whose key shares the prefix and which
	// happens to mention the old folder is somebody else's project.
	sibling := f.to + "-old"
	siblingSession := filepath.Join(f.projects, pathspell.ProjectKey(sibling), "s9.jsonl")
	transcript(t, siblingSession, sibling)
	write(t, siblingSession+".note.md", "copied from "+f.from)
	if p, err = BuildSweep(Options{Home: f.home, From: f.from, To: f.to}); err != nil {
		t.Fatalf("BuildSweep: %v", err)
	}
	for _, r := range p.Rewrites {
		if strings.Contains(r.Path, pathspell.ProjectKey(sibling)) {
			t.Errorf("the sweep would rewrite the sibling's %s", r.Path)
		}
	}

	res, err := Sweep(sweepOpts(t, f))
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if res.Rewritten != len(left) {
		t.Errorf("Rewritten = %d, want %d", res.Rewritten, len(left))
	}
	for _, l := range left {
		b, err := os.ReadFile(l)
		if err != nil {
			t.Fatal(err)
		}
		if n := pathspell.Count(string(b), f.from).Total(); n != 0 {
			t.Errorf("%s still mentions the old folder %d times", l, n)
		}
	}
	var state map[string]any
	b, _ := os.ReadFile(left[0])
	if err := json.Unmarshal(b, &state); err != nil || state["machineID"] != "keep-me" {
		t.Errorf("state after the sweep = %s (%v), want valid JSON that keeps machineID", b, err)
	}
	if exists(f.from) {
		t.Error("the sweep recreated the old folder")
	}
}

// A sweep finishes a move. Run on a folder that has not moved, it would rewrite
// references to a folder that still exists.
func TestSweepRefusesUnlessTheMoveIsFinished(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	if _, err := BuildSweep(Options{Home: f.home, From: f.from, To: f.to}); err == nil {
		t.Error("BuildSweep accepted a source folder that still exists")
	}
	moved, _ := movedWithLeftovers(t)
	if _, err := BuildSweep(Options{Home: moved.home, From: moved.from, To: moved.to + "-nowhere"}); err == nil {
		t.Error("BuildSweep accepted a destination that does not exist")
	}
}

func TestSweepRefusesWhileASessionRunsInTheDestination(t *testing.T) {
	t.Parallel()
	f, _ := movedWithLeftovers(t)
	reg := `{"pid":` + itoa(os.Getpid()) + `,"sessionId":"x","cwd":` + quote(f.to) + `,"name":"busy"}`
	write(t, filepath.Join(f.home, ".claude", "sessions", itoa(os.Getpid())+".json"), reg)
	before := snapshot(t, filepath.Dir(f.home))

	_, err := Sweep(sweepOpts(t, f))
	if err == nil || !strings.Contains(err.Error(), "running inside "+f.to) {
		t.Fatalf("Sweep = %v, want a refusal naming the session running in %s", err, f.to)
	}
	assertSnapshot(t, filepath.Dir(f.home), before)
}

func TestASweepStoppedAtAnyStepRollsBackExactly(t *testing.T) {
	t.Parallel()
	for k := 1; ; k++ {
		f, _ := movedWithLeftovers(t)
		root := filepath.Dir(f.home)
		before := snapshot(t, root)

		opts := sweepOpts(t, f)
		opts.failAt = k
		_, err := Sweep(opts)
		if err == nil {
			if k < 4 {
				t.Fatalf("the sweep finished after only %d steps; the fixture is too small to mean anything", k-1)
			}
			t.Logf("checked every stop point: %d steps", k-1)
			return
		}
		if !errors.Is(err, errInjected) {
			t.Fatalf("step %d: Sweep failed on its own: %v", k, err)
		}
		assertSnapshot(t, root, before)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
