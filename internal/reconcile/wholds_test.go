package reconcile

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// notesFor returns the notes of r that name path.
func notesFor(r WorkspaceReport, path string) []string {
	var out []string
	for _, n := range r.Notes {
		if strings.HasPrefix(n, path+":") {
			out = append(out, n)
		}
	}
	return out
}

// A folder made a repository on one machine is held there: nothing in it is
// published as deleted, nothing written there, each path said once, the
// cycle it is first held, and counted every cycle; the other machine goes on
// with it, keeping it backed up. Once the hold ends, it goes on from where
// this machine left it (design, step 9, revision item 1).
func TestARepositoryMadeOnOneMachineIsHeldThereAlone(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "proj/a.md", "a\n")
	laptop.put(t, "proj/b.md", "b\n")
	laptop.cycle(t)
	pc.cycle(t)
	if err := os.Mkdir(filepath.Join(laptop.root, "proj", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	first := laptop.cycle(t)
	if !slices.Equal(first.Held, []string{"proj/a.md", "proj/b.md"}) || len(notesFor(first, "proj/a.md")) != 1 || first.Published != 0 {
		t.Fatalf("held %v, notes %v, published %d", first.Held, first.Notes, first.Published)
	}
	if !strings.Contains(notesFor(first, "proj/a.md")[0], "a repository") {
		t.Errorf("the note says %q", notesFor(first, "proj/a.md")[0])
	}
	second := laptop.cycle(t)
	if len(second.Held) != 2 || len(notesFor(second, "proj/a.md")) != 0 || len(second.Frozen) != 0 {
		t.Errorf("the second cycle: held %v, frozen %v, notes %v", second.Held, second.Frozen, second.Notes)
	}
	// The PC goes on: its edit is published, and the laptop leaves its own
	// file as it is.
	pc.put(t, "proj/a.md", "a, edited on the PC\n")
	if r := pc.cycle(t); r.Published != 1 {
		t.Fatalf("the PC published %d", r.Published)
	}
	if r := laptop.cycle(t); len(r.Written) != 0 {
		t.Errorf("the laptop wrote %v into its repository", r.Written)
	}
	if got := laptop.files(t)["proj/a.md"]; got != "a\n" {
		t.Errorf("the laptop holds %q", got)
	}
	st, err := Inspect(laptop.Identity, laptop.State)
	if err != nil || len(st.Held) != 2 || st.Held[0].Path != "proj/a.md" || !strings.Contains(st.Held[0].Why, "repository") {
		t.Errorf("status: held %+v, %v", st.Held, err)
	}
	// The hold ends: the laptop's file is what it last took, so the PC's
	// edit is written over it.
	if err := os.Remove(filepath.Join(laptop.root, "proj", ".git")); err != nil {
		t.Fatal(err)
	}
	if r := laptop.cycle(t); !slices.Equal(r.Written, []string{"proj/a.md"}) || len(r.Held) != 0 {
		t.Errorf("after the hold: wrote %v, held %v", r.Written, r.Held)
	}
	same(t, laptop, pc)
}

// A rule that has reached this machine as a head of the ignore file holds
// here at once, though the file here was changed apart and the head is not
// written: nothing the new rule keeps out is published (found by the
// independent review of step 9's design, scenario A).
func TestAnIgnoreRuleHoldsBeforeItsFileIsWritten(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".rukiignore", "*.tmp-cache\n")
	laptop.cycle(t)
	pc.cycle(t)
	pc.put(t, ".rukiignore", "*.tmp-cache\nscratch/\n") // edited here, not yet published
	laptop.put(t, ".rukiignore", "*.tmp-cache\nexports/\n")
	laptop.cycle(t)
	pc.put(t, "exports/2026-12.csv", "a,b\n")
	r, err := WorkspaceCycle(ctx, pc.Machine, pc.policy())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range r.Notes {
		if strings.HasPrefix(n, "exports/") {
			t.Errorf("a note on what the new rule keeps out: %s", n)
		}
	}
	laptop.cycle(t)
	if _, ok := laptop.files(t)["exports/2026-12.csv"]; ok {
		t.Error("the PC published what the laptop's new rule keeps out")
	}
}

// The ignore file's head is written before the scan when the file here is
// what this machine last took, and the scan judges by it in that cycle.
func TestTheIgnoreFilesHeadIsWrittenBeforeTheScan(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".rukiignore", "*.log\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, ".rukiignore", "*.log\nexports/\n")
	laptop.cycle(t)
	pc.put(t, "exports/x.csv", "x\n")
	r := pc.cycle(t)
	if got := pc.files(t)[".rukiignore"]; got != "*.log\nexports/\n" {
		t.Errorf("the PC's ignore file is %q", got)
	}
	if r.Published != 0 {
		t.Errorf("the PC published %d", r.Published)
	}
}

// What a change of rules or markers lets in, that the group never kept,
// waits until let in: a rule taken out of the ignore file, a virtual
// environment's marker removed (found by the independent review of step 9's
// design, scenario B). Then it goes up, and later cycles publish as usual.
func TestWhatAChangeOfRulesLetsInWaits(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".rukiignore", "exports/\n")
	laptop.put(t, "exports/big.csv", "a,b\n")
	laptop.put(t, "env/pyvenv.cfg", "home = x\n")
	laptop.put(t, "env/lib/site.py", "x = 1\n")
	laptop.put(t, "notes.md", "n\n")
	if r := laptop.cycle(t); r.Published != 2 {
		t.Fatalf("published %d, want the ignore file and notes.md", r.Published)
	}
	// The PC takes the old rules, and holds its own exports/ by them.
	pc.put(t, "exports/pc.csv", "p\n")
	if r := pc.cycle(t); r.Published != 0 {
		t.Fatalf("the PC published %d under the old rules", r.Published)
	}
	laptop.put(t, ".rukiignore", "# no rule left\n")
	laptop.remove(t, "env/pyvenv.cfg")
	// The marker's removal lets env/ in at once; the rule's, once its old
	// version is no longer the one this machine last took: the cycle that
	// publishes the new ignore file still holds by the old.
	r := laptop.cycle(t)
	if r.Published != 1 || !slices.Equal(r.Waiting, []string{"env/lib/site.py"}) {
		t.Fatalf("published %d, waiting %v, notes %v", r.Published, r.Waiting, r.Notes)
	}
	// The old rule holds one cycle more: the scan of the cycle before was
	// judged by it, and every rule a kept scan was judged by holds the next.
	if r := laptop.cycle(t); r.Published != 0 || !slices.Equal(r.Waiting, []string{"env/lib/site.py"}) {
		t.Errorf("the next cycle published %d, waiting %v", r.Published, r.Waiting)
	}
	// Then both wait, cycle after cycle: the holds that covered them are kept.
	for range 2 {
		if r := laptop.cycle(t); r.Published != 0 || !slices.Equal(r.Waiting, []string{"env/lib/site.py", "exports/big.csv"}) {
			t.Errorf("a cycle later published %d, waiting %v", r.Published, r.Waiting)
		}
	}
	// The PC takes the new ignore file first, still holds by the old one in
	// that cycle, and then its own files that the old rule kept out wait
	// there too.
	if r := pc.cycle(t); r.Published != 0 || len(r.Waiting) != 0 || !slices.Contains(r.Written, ".rukiignore") {
		t.Errorf("the PC published %d, waiting %v, wrote %v", r.Published, r.Waiting, r.Written)
	}
	if r := pc.cycle(t); r.Published != 0 || !slices.Equal(r.Waiting, []string{"exports/pc.csv"}) {
		t.Errorf("the PC published %d, waiting %v", r.Published, r.Waiting)
	}
	p := laptop.policy()
	p.LetIn = true
	if r, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil || r.Published != 2 || len(r.Waiting) != 0 {
		t.Fatalf("let in: published %d, waiting %v, %v", r.Published, r.Waiting, err)
	}
	laptop.put(t, "env/lib/site.py", "x = 2\n")
	if r := laptop.cycle(t); r.Published != 1 || len(r.Waiting) != 0 {
		t.Errorf("after letting in: published %d, waiting %v", r.Published, r.Waiting)
	}
}

// The ignore file is found by its fold, and never held for what it holds:
// found by the independent review of step 9's design, a .RukiIgnore was no
// rule file to a machine that tells case apart, and an example key in a
// comment held the rules as a secret.
func TestTheIgnoreFileIsFoundByFoldAndNeverSniffed(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".RukiIgnore", "# e.g. aws_secret_access_key = AKIAIOSFODNN7EXAMPLE\nexports/\n")
	laptop.put(t, "exports/a.csv", "a\n")
	r := laptop.cycle(t)
	if r.Published != 1 || len(r.Held) != 0 {
		t.Errorf("published %d, held %v, notes %v", r.Published, r.Held, r.Notes)
	}
	pc.cycle(t)
	files := pc.files(t)
	if _, ok := files["exports/a.csv"]; ok {
		t.Error("the rule of .RukiIgnore did not hold")
	}
	if !strings.Contains(files[".RukiIgnore"], "exports/") {
		t.Errorf("the PC holds %v", files)
	}
}

// A file grown past the size kept is held by its size, said once, never
// unknown for ever (found by the same review).
func TestAFileGrownPastTheSizeKeptIsHeld(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "data.bin", "small\n")
	laptop.cycle(t)
	laptop.put(t, "data.bin", strings.Repeat("x", 200))
	p := laptop.policy()
	p.BlobLimit = 100
	r, err := WorkspaceCycle(ctx, laptop.Machine, p)
	if err != nil || !slices.Equal(r.Held, []string{"data.bin"}) || len(notesFor(r, "data.bin")) != 1 || r.Published != 0 {
		t.Fatalf("held %v, notes %v, published %d, %v", r.Held, r.Notes, r.Published, err)
	}
	if !strings.Contains(notesFor(r, "data.bin")[0], "larger than") {
		t.Errorf("the note says %q", notesFor(r, "data.bin")[0])
	}
	if r, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil || len(notesFor(r, "data.bin")) != 0 || len(r.Held) != 1 {
		t.Errorf("the next cycle: held %v, notes %v, %v", r.Held, r.Notes, err)
	}
}

// What the last scan held is kept by the store, through a reload and a
// compaction, and read without the lock: what is said once, and listed by
// status, survives a stop.
func TestTheStoreKeepsWhatTheScanHeld(t *testing.T) {
	t.Parallel()
	dir, s, _ := newTestStore(t)
	held := map[string]hold{"proj": {Why: workspace.Repository}, "exports": {Why: workspace.Ignored, Waiting: true}, "big.bin": {Why: workspace.TooLarge}}
	rules := map[string][]byte{"c1": []byte("exports/\n")}
	if err := s.saveScan(workspace.Scan{}, held, rules); err != nil {
		t.Fatal(err)
	}
	delete(held, "exports")
	held["env"] = hold{Why: workspace.Derived}
	delete(rules, "c1")
	rules["c2"] = []byte("env/\n")
	if err := s.saveScan(workspace.Scan{}, held, rules); err != nil {
		t.Fatal(err)
	}
	s.close()
	again, _ := openTestStore(t, dir)
	if !maps.Equal(again.lastHolds(), held) || !maps.EqualFunc(again.lastRules(), rules, bytes.Equal) {
		t.Fatalf("reloaded: %v %q, want %v %q", again.lastHolds(), again.lastRules(), held, rules)
	}
	if err := again.compact(); err != nil {
		t.Fatal(err)
	}
	again.close()
	read, _, err := readStore(dir, storeMachine)
	if err != nil || !maps.Equal(read.lastHolds(), held) || !maps.EqualFunc(read.lastRules(), rules, bytes.Equal) {
		t.Errorf("compacted and read without the lock: %v, %v; want %v", read.lastHolds(), err, held)
	}
}

// An ignore file this program cannot take stops the cycle, saying what to
// fix, and nothing goes up: a rule not taken, or a file larger than an
// ignore file may be, would leave out less than its writer meant.
func TestAnIgnoreFileThatCannotBeTakenStopsTheCycle(t *testing.T) {
	t.Parallel()
	for name, content := range map[string]string{
		"a rule not taken": "!keep.md\n",
		"too large":        strings.Repeat("#\n", maxIgnoreFile/2+1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			laptop, pc := workspaceStations(t)
			laptop.put(t, ".rukiignore", content)
			laptop.put(t, "a.md", "a\n")
			if _, err := WorkspaceCycle(ctx, laptop.Machine, laptop.policy()); err == nil || !strings.Contains(err.Error(), ".rukiignore") {
				t.Errorf("the cycle: %v", err)
			}
			pc.cycle(t)
			if files := pc.files(t); len(files) != 0 {
				t.Errorf("the PC holds %v", files)
			}
		})
	}
}

// The ignore file changed here as a head of it arrives is never written
// over by the head: the change made here goes on, merged with the head's as
// a union of lines (design, step 10), and both machines end with it.
func TestAnIgnoreFileChangedHereIsNotWrittenOverByItsHead(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".rukiignore", "a/\n")
	laptop.cycle(t)
	pc.cycle(t)
	pc.put(t, ".rukiignore", "b/\n")
	pc.cycle(t)
	laptop.put(t, ".rukiignore", "c/\n")
	laptop.cycle(t)
	pc.cycle(t)
	same(t, laptop, pc)
	got := laptop.files(t)[".rukiignore"]
	if lines := strings.Split(got, "\n"); len(lines) != 3 || !slices.Contains(lines, "b/") || !slices.Contains(lines, "c/") {
		t.Errorf("the change made here was written over, or not merged: the laptop holds %q", got)
	}
}
