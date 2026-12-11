package reconcile

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// rewriteCycle runs a cycle on w that waits for files rewritten often, at
// most wait from their last version here.
func rewriteCycle(t *testing.T, w wstation, wait time.Duration) WorkspaceReport {
	t.Helper()
	p := w.policy()
	p.NoWait, p.RewriteWait = false, wait
	r, err := WorkspaceCycle(ctx, w.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// settleSaid returns the note of a cycle that held files back to settle.
func settleSaid(r WorkspaceReport) string {
	for _, n := range r.Notes {
		if strings.Contains(n, "rewritten here in each of the last cycles wait to settle") {
			return n
		}
	}
	return ""
}

// A file changed here in each of the last three cycles waits, unsent and
// said, until a cycle finds it unchanged; then it goes.
func TestAFileRewrittenEveryCycleWaitsToSettle(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for i := range 2 {
		laptop.put(t, "state.json", strings.Repeat("x", i+1))
		if r := rewriteCycle(t, laptop, time.Hour); r.Published != 1 {
			t.Fatalf("change %d: %+v", i+1, r)
		}
	}
	laptop.put(t, "state.json", "xxx")
	r := rewriteCycle(t, laptop, time.Hour)
	if r.Published != 0 || !slices.Equal(r.Rewriting, []string{"state.json"}) || !strings.Contains(settleSaid(r), "1 file rewritten here in each of the last cycles wait to settle (state.json...)") {
		t.Fatalf("the third change in a row: %+v", r)
	}
	if len(r.Frozen) != 0 {
		t.Errorf("what waits to settle is said one by one too: %v", r.Frozen)
	}
	if st, err := Inspect(laptop.Identity, laptop.State); err != nil || !slices.Equal(st.Rewriting, []string{"state.json"}) {
		t.Errorf("status lists %v waiting to settle: %v", st.Rewriting, err)
	}
	pc.cycle(t)
	if got := pc.files(t)["state.json"]; got != "xx" {
		t.Errorf("the PC holds %q while it waits", got)
	}
	if r := rewriteCycle(t, laptop, time.Hour); r.Published != 1 || len(r.Rewriting) != 0 {
		t.Errorf("found unchanged, it goes: %+v", r)
	}
	pc.cycle(t)
	same(t, laptop, pc)
}

// A file a program never stops rewriting goes once the wait has passed
// since its last version here, then waits again.
func TestAFileNeverSettlingGoesOnceAWait(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	const wait = time.Hour
	for i := range 3 {
		laptop.put(t, "log.txt", strings.Repeat("l", i+1))
		rewriteCycle(t, laptop, wait)
	}
	// Its last version past the wait: aged in the store, not slept through
	// (a loaded machine's slow cycle would pass a short wait meanwhile), by
	// twice the wait, so a clock stepped back a moment since still finds it
	// past.
	s, err := open(laptop.Machine)
	if err != nil {
		t.Fatal(err)
	}
	aged := maps.Clone(s.store.rewrites)
	e := aged["log.txt"]
	e.At -= 2 * int64(wait)
	aged["log.txt"] = e
	err = s.store.keepRewrites(aged)
	s.close()
	if err != nil {
		t.Fatal(err)
	}
	laptop.put(t, "log.txt", "llll")
	if r := rewriteCycle(t, laptop, wait); r.Published != 1 {
		t.Errorf("past the wait: %+v", r)
	}
	laptop.put(t, "log.txt", "lllll")
	if r := rewriteCycle(t, laptop, wait); r.Published != 0 || len(r.Rewriting) != 1 {
		t.Errorf("rewritten again at once: %+v", r)
	}
}

// A person's edit after a cycle with none goes at once.
func TestAnEditAfterAQuietCycleGoesAtOnce(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 2 {
		laptop.put(t, "notes.md", strings.Repeat("n", i+1))
		rewriteCycle(t, laptop, time.Hour)
	}
	rewriteCycle(t, laptop, time.Hour) // nothing changed
	laptop.put(t, "notes.md", "nnn")
	if r := rewriteCycle(t, laptop, time.Hour); r.Published != 1 || len(r.Rewriting) != 0 {
		t.Errorf("an edit after a quiet cycle: %+v", r)
	}
}

// A cycle a person runs sends what waits to settle.
func TestNoWaitSendsWhatWaitsToSettle(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 3 {
		laptop.put(t, "state.json", strings.Repeat("x", i+1))
		rewriteCycle(t, laptop, time.Hour)
	}
	laptop.put(t, "state.json", "xxxx")
	if r := laptop.cycle(t); r.Published != 1 || len(r.Rewriting) != 0 {
		t.Errorf("a person's cycle: %+v", r)
	}
}

// A file this machine and another rewrite in turn waits as one rewritten
// here, said as rewritten by both in turn.
func TestAFileTwoMachinesRewriteInTurnIsSaid(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "f.json", "1")
	laptop.cycle(t)
	rewriteCycle(t, pc, time.Hour) // written here
	pc.put(t, "f.json", "2")
	rewriteCycle(t, pc, time.Hour) // changed here
	laptop.cycle(t)
	laptop.put(t, "f.json", "3")
	laptop.cycle(t)
	rewriteCycle(t, pc, time.Hour) // written here
	pc.put(t, "f.json", "4")
	r := rewriteCycle(t, pc, time.Hour)
	if r.Published != 0 || !strings.Contains(settleSaid(r), "rewritten by this machine and another in turn: f.json") {
		t.Errorf("rewritten in turn: %+v", r)
	}
}

// What the store keeps of paths changed lately is forgotten once they rest
// past the wait, and kept through a compaction meanwhile.
func TestPathsChangedLatelyAreKeptThenForgotten(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	const wait = 200 * time.Millisecond
	laptop.put(t, "a.md", "a")
	rewriteCycle(t, laptop, wait)
	s, err := open(laptop.Machine)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := s.store.rewrites["a.md"]
	if err := s.store.compact(); err != nil {
		t.Fatal(err)
	}
	s.close()
	s, err = open(laptop.Machine)
	if err != nil {
		t.Fatal(err)
	}
	_, kept := s.store.rewrites["a.md"]
	s.close()
	if !ok || e.Streak != 1 || !e.Here || e.At == 0 || !kept {
		t.Fatalf("kept %+v (%v), after a compaction %v", e, ok, kept)
	}
	time.Sleep(wait)
	rewriteCycle(t, laptop, wait)
	rewriteCycle(t, laptop, wait)
	s, err = open(laptop.Machine)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if _, ok := s.store.rewrites["a.md"]; ok {
		t.Errorf("a path at rest past the wait is kept: %+v", s.store.rewrites)
	}
}

// A deletion never waits, though its path changed in each of the last
// looks, and the file waited before it was deleted: it is no program's
// rewriting to send twice.
func TestADeletionNeverWaits(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "keep.md", "kept\n") // not every file goes: that waits (wguards.go)
	for i := range 3 {
		laptop.put(t, "state.json", strings.Repeat("x", i+1))
		rewriteCycle(t, laptop, time.Hour)
	}
	if st, err := Inspect(laptop.Identity, laptop.State); err != nil || len(st.Rewriting) != 1 {
		t.Fatalf("the third change in a row does not wait: %v, %v", st.Rewriting, err)
	}
	laptop.remove(t, "state.json")
	if r := rewriteCycle(t, laptop, time.Hour); r.Published != 1 || len(r.Rewriting) != 0 {
		t.Errorf("a deletion of a file that waited: %+v", r)
	}
}

// A look whose scan could not read a file neither changes it nor rests it:
// its streak goes on, and its next change waits.
func TestAScanThatCouldNotReadAFileKeepsItsStreak(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 2 {
		laptop.put(t, "state.json", strings.Repeat("x", i+1))
		rewriteCycle(t, laptop, time.Hour)
	}
	laptop.put(t, "state.json", "xxx")
	cut := laptop.policy()
	cut.NoWait, cut.RewriteWait = false, time.Hour
	cut.Deadline, cut.scanBy = time.Hour, -time.Second
	if r, err := WorkspaceCycle(ctx, laptop.Machine, cut); err != nil || r.Published != 0 {
		t.Fatalf("a cycle whose scan read nothing: %+v, %v", r, err)
	}
	if r := rewriteCycle(t, laptop, time.Hour); r.Published != 0 || len(r.Rewriting) != 1 {
		t.Errorf("the third change in a row, a look between that could not see it: %+v", r)
	}
}

// A cycle cut after it looked keeps what it learned of the paths changed
// here: a file waiting then, changed again, waits again.
func TestACutCycleKeepsWhatItLearnedOfRewrites(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "other.md", "o\n")
	laptop.cycle(t)
	pc.cycle(t)
	for i := range 2 {
		laptop.put(t, "state.json", strings.Repeat("x", i+1))
		rewriteCycle(t, laptop, time.Hour)
	}
	// The PC changes another file; the laptop's next cycle waits with
	// state.json, writes the PC's, and is cut there.
	pc.put(t, "other.md", "the PC's\n")
	pc.cycle(t)
	laptop.put(t, "state.json", "xxx")
	p := laptop.policy()
	p.NoWait, p.RewriteWait = false, time.Hour
	r, err := workspaceCycle(ctx, laptop.Machine, p, func(step string) error {
		if step == "written" {
			return errCut
		}
		return nil
	})
	if err != nil || !r.Cut || len(r.Rewriting) != 1 {
		t.Fatalf("the cut cycle: %+v, %v", r, err)
	}
	laptop.put(t, "state.json", "xxxx")
	if r := rewriteCycle(t, laptop, time.Hour); r.Published != 0 || len(r.Rewriting) != 1 {
		t.Errorf("changed again after the cut: %+v", r)
	}
}
