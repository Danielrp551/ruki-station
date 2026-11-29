package migrate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withEntries replaces the fixture's ~/.claude.json with one whose projects
// object holds the given entries, in order, around a machine identity that a
// rewrite must never touch.
func withEntries(t *testing.T, f fixture, entries ...[2]string) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("{\n  \"numStartups\": 7,\n  \"projects\": {\n")
	for i, e := range entries {
		k, _ := json.Marshal(e[0])
		b.WriteString("    " + string(k) + ": " + e[1])
		if i < len(entries)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("  },\n  \"machineID\": \"keep-me\"\n}\n")
	path := filepath.Join(f.home, ".claude.json")
	write(t, path, b.String())
	return path
}

func projectKeys(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()
	var doc struct {
		Projects  map[string]json.RawMessage `json:"projects"`
		MachineID string                     `json:"machineID"`
	}
	if err := json.Unmarshal([]byte(read(t, path)), &doc); err != nil {
		t.Fatalf("%s is not valid JSON after the move: %v", path, err)
	}
	if doc.MachineID != "keep-me" {
		t.Errorf("machineID = %q, want it untouched", doc.MachineID)
	}
	return doc.Projects
}

// Found in a real migration: ~/.claude.json had the same workspace twice, as
// .../BILLING/REPOS and .../BILLING/repos, which Windows treats as one folder. Both
// became C:/src/acme/billing, and Claude Code kept whichever it read last. The
// plan now refuses to guess; the owner keeps one and the other is cut out,
// recoverable from the journal.
func TestTwoSpellingsOfTheOldFolderNeedTheOwnerToKeepOne(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	upper := filepath.ToSlash(f.from)
	lower := upper[:len(upper)-len("REPOS")] + "repos"
	state := withEntries(t, f,
		[2]string{upper, `{"lastCost": 0}`},
		[2]string{"C:/elsewhere", `{"allowedTools": ["Bash"]}`},
		[2]string{lower, `{"hasTrustDialogAccepted": true, "allowedTools": ["Read", "Edit"]}`})
	original := read(t, state)

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !anyContains(p.Problems, upper) || !anyContains(p.Problems, lower) || !anyContains(p.Problems, "--keep-entry") {
		t.Fatalf("Problems = %v, want one naming both entries and --keep-entry", p.Problems)
	}
	// What tells them apart is shown, though every key holds a drive colon.
	if !anyContains(p.Problems, "trusted, 2 allowed tools") || !anyContains(p.Problems, "not trusted, 0 allowed tools") {
		t.Errorf("Problems = %v, want each entry described", p.Problems)
	}
	if p.Ready() == nil {
		t.Fatal("a plan with an unsettled collision is ready to apply")
	}

	opts := applyOpts(t, f)
	opts.Keep = []string{lower}
	res, err := Apply(opts)
	if err != nil {
		t.Fatalf("Apply keeping %s: %v", lower, err)
	}
	if res.DroppedEntries != 1 {
		t.Errorf("DroppedEntries = %d, want 1", res.DroppedEntries)
	}
	got := projectKeys(t, state)
	newKey := filepath.ToSlash(f.to)
	if len(got) != 2 || !strings.Contains(string(got[newKey]), "hasTrustDialogAccepted") || got["C:/elsewhere"] == nil {
		t.Errorf("projects after the move = %v, want the kept entry under %s and the unrelated one", got, newKey)
	}
	if _, err := Undo(f.home, res.Journal); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if read(t, state) != original {
		t.Errorf("after undo the state file is not the original")
	}
}

// Opening Claude Code in the new folder before the move leaves an entry for
// it. The old entry would become a second one for the same folder.
func TestAnEntryAlreadyMadeForTheDestinationCollides(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	state := withEntries(t, f,
		[2]string{filepath.ToSlash(f.to), `{}`},
		[2]string{filepath.ToSlash(f.from), `{"allowedTools": ["Read"]}`})

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(p.Problems) != 1 || !strings.Contains(p.Problems[0], "would name the same folder") {
		t.Fatalf("Problems = %v, want one collision", p.Problems)
	}
	opts := applyOpts(t, f)
	opts.Keep = []string{filepath.ToSlash(f.from)}
	if _, err := Apply(opts); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	got := projectKeys(t, state)
	if len(got) != 1 || !strings.Contains(string(got[filepath.ToSlash(f.to)]), "Read") {
		t.Errorf("projects after the move = %v, want only the old entry, under the new folder", got)
	}
}

// --keep-entry names a decision; one that decides nothing is a mistake the
// owner has to see, as is keeping two entries of one collision.
func TestAKeepEntryThatDecidesNothingIsAProblem(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	upper := filepath.ToSlash(f.from)
	lower := upper[:len(upper)-len("REPOS")] + "repos"
	withEntries(t, f, [2]string{upper, `{}`}, [2]string{lower, `{}`})

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to, Keep: []string{upper, lower, "C:/nothing"}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !anyContains(p.Problems, "name exactly one") || !anyContains(p.Problems, `"C:/nothing" matched no project entry`) {
		t.Errorf("Problems = %v, want a double keep and an unused one reported", p.Problems)
	}
}

// A permission rule or any other mention of the new folder is not an entry,
// and two rules for one folder harm nobody. The coarse check this replaced
// refused such a plan.
func TestAMentionOfTheDestinationThatIsNotAnEntryIsFine(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	write(t, filepath.Join(f.home, ".claude", "settings.json"),
		`{"permissions":{"allow":["Read(`+jsonEsc(f.from)+`\\**)","Read(`+jsonEsc(f.to)+`\\**)"]}}`)
	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(p.Problems) != 0 {
		t.Errorf("Problems = %v, want none", p.Problems)
	}
}

// Whatever the plan saw, a state file must never be written with two entries
// for one folder: Claude Code may have changed it since.
func TestNewCollisionsSeesOnlyWhatTheRewriteMade(t *testing.T) {
	t.Parallel()
	before := []byte(`{"projects":{"C:/old/A":{},"C:/new":{},"C:/x":{},"C:/X":{}}}`)
	after := []byte(`{"projects":{"C:/new":{},"C:/new":{},"C:/x":{},"C:/X":{}}}`)
	got := newCollisions(before, after)
	if len(got) != 1 || got[0] != "C:/new" {
		t.Errorf("newCollisions = %v, want only the folder the rewrite doubled", got)
	}
	if got := newCollisions(before, before); len(got) != 0 {
		t.Errorf("newCollisions on an unchanged file = %v, want none", got)
	}
}

// A Claude Code that kept running wrote its old entry back after the move,
// next to the one made for the new folder since. A sweep meets the same
// collision and settles it the same way.
func TestASweepSettlesAnEntryWrittenBack(t *testing.T) {
	t.Parallel()
	f, _ := movedWithLeftovers(t)
	state := withEntries(t, f,
		[2]string{filepath.ToSlash(f.to), `{"allowedTools": ["Read"]}`},
		[2]string{filepath.ToSlash(f.from), `{"lastCost": 1}`})

	p, err := BuildSweep(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("BuildSweep: %v", err)
	}
	if !anyContains(p.Problems, "would name the same folder") {
		t.Fatalf("Problems = %v, want the collision", p.Problems)
	}
	opts := sweepOpts(t, f)
	opts.Keep = []string{filepath.ToSlash(f.to)}
	if _, err := Sweep(opts); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	got := projectKeys(t, state)
	if len(got) != 1 || !strings.Contains(string(got[filepath.ToSlash(f.to)]), "Read") {
		t.Errorf("projects after the sweep = %v, want the new folder's own entry only", got)
	}
	if _, err := os.Stat(state); err != nil {
		t.Fatal(err)
	}
}
