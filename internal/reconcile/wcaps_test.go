package reconcile

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

// cappedCycle runs a cycle on w with both caps at five, letting through
// what was said if through.
func cappedCycle(t *testing.T, w wstation, through bool) WorkspaceReport {
	t.Helper()
	p := w.policy()
	p.MaxRemoved, p.MaxOverwritten, p.LetThrough = 5, 5, through
	r, err := WorkspaceCycle(ctx, w.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// removeMany removes files from to below dir on w, as putMany names them.
func removeMany(t *testing.T, w wstation, dir string, from, to int) {
	t.Helper()
	for i := from; i < to; i++ {
		w.remove(t, fmt.Sprintf("%s/f%03d.md", dir, i))
	}
}

// One cycle of another machine that would remove more files here than the
// cap has them held back, said once a cycle, until a person lets them
// through; one within the cap goes.
func TestRemovalsPastTheCapWaitUntilLetThrough(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	removeMany(t, laptop, "docs", 0, 5)
	laptop.cycle(t)
	if r := cappedCycle(t, pc, false); len(r.Removed) != 5 || len(r.Capped) != 0 {
		t.Fatalf("five removals: removed %d, capped %v", len(r.Removed), r.Capped)
	}
	// Another change of five goes too: each change is counted alone.
	removeMany(t, laptop, "docs", 11, 16)
	laptop.cycle(t)
	if r := cappedCycle(t, pc, false); len(r.Removed) != 5 || len(r.Capped) != 0 {
		t.Fatalf("five more, another change: removed %d, capped %v", len(r.Removed), r.Capped)
	}
	removeMany(t, laptop, "docs", 5, 11)
	laptop.cycle(t)
	for i := range 2 {
		r := cappedCycle(t, pc, false)
		if len(r.Removed) != 0 || len(r.Capped) != 1 || len(r.Frozen) != 0 || len(notesFor(r, "docs/f005.md")) != 0 {
			t.Fatalf("cycle %d: removed %d, capped %v, frozen %d", i+1, len(r.Removed), r.Capped, len(r.Frozen))
		}
	}
	if n := len(pc.files(t)); n != 10 {
		t.Errorf("the PC holds %d files", n)
	}
	if r := cappedCycle(t, pc, true); len(r.Removed) != 6 || len(r.Capped) != 0 {
		t.Errorf("let through: removed %d, capped %v", len(r.Removed), r.Capped)
	}
	same(t, laptop, pc)
	// Done, nothing of it is kept: said or let through.
	cappedCycle(t, pc, false)
	s := openSession(t, pc.Machine)
	defer s.close()
	if len(s.state.Capped) != 0 || len(s.state.Through) != 0 {
		t.Errorf("kept once done: capped %v, through %v", s.state.Capped, s.state.Through)
	}
}

// Overwrites past the cap are held back the same way; files new here go.
func TestOverwritesPastTheCapWaitButNewFilesGo(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 10)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	for i := 5; i < 10; i++ {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "first\n")
	}
	laptop.cycle(t)
	if r := cappedCycle(t, pc, false); len(r.Written) != 5 || len(r.Capped) != 0 {
		t.Fatalf("five overwrites: written %v, capped %v", r.Written, r.Capped)
	}
	for i := range 6 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	for i := range 3 {
		laptop.put(t, fmt.Sprintf("new/n%d.md", i), "new\n")
	}
	laptop.cycle(t)
	r := cappedCycle(t, pc, false)
	if len(r.Written) != 3 || len(r.Capped) != 1 || pc.files(t)["docs/f000.md"] != "f\n" {
		t.Fatalf("written %v, capped %v", r.Written, r.Capped)
	}
	if r := cappedCycle(t, pc, true); len(r.Written) != 6 {
		t.Errorf("let through: written %v", r.Written)
	}
	same(t, laptop, pc)
}

// A sender's cycle read in parts, as it publishes batch by batch, is
// counted whole: what it removed here already counts with what is left.
func TestASenderCycleReadInPartsIsCountedWhole(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	removeMany(t, laptop, "docs", 0, 6)
	p := laptop.policy()
	p.versions = 2
	read := false
	if _, err := workspaceCycle(ctx, laptop.Machine, p, func(step string) error {
		if step == "record" && !read {
			read = true
			if r := cappedCycle(t, pc, false); len(r.Removed) != 2 {
				t.Errorf("the first part: removed %v", r.Removed)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r := cappedCycle(t, pc, false); len(r.Removed) != 0 || len(r.Capped) != 1 {
		t.Errorf("the rest: removed %v, capped %v", r.Removed, r.Capped)
	}
}

// A rename's removal is no removal: renames past the cap go.
func TestRenamesAreNotCountedAsRemovals(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 10)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	if err := os.Mkdir(filepath.Join(laptop.root, "moved"), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		laptop.rename(t, fmt.Sprintf("docs/f%03d.md", i), fmt.Sprintf("moved/f%03d.md", i))
	}
	laptop.cycle(t)
	if r := cappedCycle(t, pc, false); len(r.Capped) != 0 || len(r.Removed) != 6 {
		t.Errorf("capped %v, removed %d", r.Capped, len(r.Removed))
	}
	same(t, laptop, pc)
}

// Only what was said is let through: a sender cycle past the cap first
// seen in the cycle that lets through waits, said.
func TestLetThroughLetsThroughOnlyWhatWasSaid(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	removeMany(t, laptop, "docs", 0, 6)
	laptop.cycle(t)
	if r := cappedCycle(t, pc, true); len(r.Removed) != 0 || len(r.Capped) != 1 {
		t.Fatalf("first seen: removed %d, capped %v", len(r.Removed), r.Capped)
	}
	if r := cappedCycle(t, pc, true); len(r.Removed) != 6 {
		t.Errorf("said, let through: removed %d", len(r.Removed))
	}
}

// What was let through goes on after a stop midway, unasked again.
func TestWhatWasLetThroughGoesOnAfterAStop(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	removeMany(t, laptop, "docs", 0, 12) // still past the cap after the stop
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	p := pc.policy()
	p.MaxRemoved, p.MaxOverwritten, p.LetThrough = 5, 5, true
	if _, err := workspaceCycle(ctx, pc.Machine, p, func(step string) error {
		if step == "written" {
			return errCrash
		}
		return nil
	}); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	if r := cappedCycle(t, pc, false); len(r.Capped) != 0 {
		t.Errorf("after the stop: capped %v, removed %d, notes %v", r.Capped, len(r.Removed), r.Notes)
	}
	same(t, laptop, pc)
}

// Overwrites read in parts are counted whole too.
func TestOverwritesReadInPartsAreCountedWhole(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 10)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	for i := range 6 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	p := laptop.policy()
	p.versions = 2
	read := false
	if _, err := workspaceCycle(ctx, laptop.Machine, p, func(step string) error {
		if step == "record" && !read {
			read = true
			if r := cappedCycle(t, pc, false); len(r.Written) != 2 {
				t.Errorf("the first part: written %v", r.Written)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r := cappedCycle(t, pc, false); len(r.Written) != 0 || len(r.Capped) != 1 {
		t.Errorf("the rest: written %v, capped %v", r.Written, r.Capped)
	}
}

// Renames taken first, of a sender cycle read in parts, are no removals:
// what is left of that cycle is counted alone.
func TestRenamesTakenFirstAreNotCountedAsRemovals(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	if err := os.Mkdir(filepath.Join(laptop.root, "moved"), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		laptop.rename(t, fmt.Sprintf("docs/f%03d.md", i), fmt.Sprintf("moved/f%03d.md", i))
	}
	removeMany(t, laptop, "docs", 3, 8)
	p := laptop.policy()
	p.versions = 2
	records := 0
	if _, err := workspaceCycle(ctx, laptop.Machine, p, func(step string) error {
		if step == "record" {
			if records++; records == 3 { // the three renames, one record each
				cappedCycle(t, pc, false)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r := cappedCycle(t, pc, false); len(r.Capped) != 0 || len(r.Removed) != 5 {
		t.Errorf("the five removals left: removed %d, capped %v", len(r.Removed), r.Capped)
	}
}

// What each change of another machine removed and wrote over here is kept
// with each write, through a reload and a compaction, and read without the
// lock; the changes of a machine more than ten behind its last are no longer
// counted.
func TestTheStoreKeepsWhatEachChangeDidHere(t *testing.T) {
	t.Parallel()
	dir, s, st := newTestStore(t)
	for i, key := range []string{"m/1", "m/1", "m/5", "m/20", "n/3"} {
		path := fmt.Sprintf("p%d", i)
		if err := s.wroteFor(st, path, "", nil, key, tally{removed: 1, overwritten: i % 2}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.commit(); err != nil {
		t.Fatal(err)
	}
	s.close()
	again, _ := openTestStore(t, dir)
	want := map[string]tally{"m/1": {removed: 2, overwritten: 1}, "m/5": {removed: 1}, "m/20": {removed: 1, overwritten: 1}, "n/3": {removed: 1}}
	if !maps.Equal(again.done, want) {
		t.Fatalf("reloaded: %v", again.done)
	}
	c := &wrun{s: &session{store: again}}
	if err := c.forgetChanges(map[string]*tally{"m/21": {}}); err != nil {
		t.Fatal(err)
	}
	delete(want, "m/1")
	delete(want, "m/5")
	if !maps.Equal(again.done, want) {
		t.Fatalf("forgot: %v", again.done)
	}
	if err := again.compact(); err != nil {
		t.Fatal(err)
	}
	again.close()
	read, _, err := readStore(dir, storeMachine)
	if err != nil || !maps.Equal(read.done, want) {
		t.Errorf("compacted and read without the lock: %v, %v", read.done, err)
	}
}

// Files made and deleted elsewhere, never here, are no removals here: their
// deletions remove nothing, and hold nothing back.
func TestDeletionsOfFilesNeverHereAreNoRemovals(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "stays.md", "s\n")
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	putMany(t, laptop, "brief", 6)
	laptop.cycle(t)
	removeMany(t, laptop, "brief", 0, 6)
	laptop.cycle(t)
	if r := cappedCycle(t, pc, false); len(r.Capped) != 0 {
		t.Errorf("capped %v, notes %v", r.Capped, r.Notes)
	}
}

// LetThrough lets through no more overwrites than were said: six said, a
// change that grew to twelve waits, said again.
func TestLetThroughLetsThroughNoMoreOverwritesThanWereSaid(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	for i := range 12 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	p := laptop.policy()
	p.versions = 6
	records := 0
	if _, err := workspaceCycle(ctx, laptop.Machine, p, func(step string) error {
		if step == "record" {
			if records++; records == 1 { // six of the twelve
				if r := cappedCycle(t, pc, false); len(r.Capped) != 1 {
					t.Errorf("six: capped %v", r.Capped)
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r := cappedCycle(t, pc, true); len(r.Written) != 0 || len(r.Capped) != 1 {
		t.Errorf("twelve, six said: written %v, capped %v", r.Written, r.Capped)
	}
}

// A change held back that no longer needs anything here (the files it
// would remove are gone here too) is forgotten, said no more.
func TestAChangeHeldBackThatNeedsNothingHereIsForgotten(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	removeMany(t, laptop, "docs", 0, 6)
	laptop.cycle(t)
	if r := cappedCycle(t, pc, false); len(r.Capped) != 1 {
		t.Fatalf("capped %v", r.Capped)
	}
	removeMany(t, pc, "docs", 0, 6)
	cappedCycle(t, pc, false)
	s := openSession(t, pc.Machine)
	defer s.close()
	if len(s.state.Capped) != 0 || len(s.state.Through) != 0 {
		t.Errorf("kept: capped %v, through %v", s.state.Capped, s.state.Through)
	}
}

// What a cycle said was held back is saved before it writes: a stop in its
// writes keeps it said, and the next cycle lets it through.
func TestWhatWasSaidSurvivesAStopInTheWrites(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	removeMany(t, laptop, "docs", 0, 6)
	laptop.put(t, "new.md", "new\n") // a write, where the stop comes
	laptop.cycle(t)
	p := pc.policy()
	p.MaxRemoved, p.MaxOverwritten = 5, 5
	if _, err := workspaceCycle(ctx, pc.Machine, p, func(step string) error {
		if step == "written" {
			return errCrash
		}
		return nil
	}); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	if r := cappedCycle(t, pc, true); len(r.Removed) != 6 || len(r.Capped) != 0 {
		t.Errorf("let through after the stop: removed %d, capped %v", len(r.Removed), r.Capped)
	}
}
