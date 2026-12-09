package reconcile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// markersOn returns what m's state learned of its merges' conflict markers.
func markersOn(t *testing.T, m Machine) map[string]bool {
	t.Helper()
	s, err := open(m)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	return s.state.Markers
}

// unresolved says whether a cycle's notes count something to resolve.
func unresolved(r WorkspaceReport) bool {
	return slices.ContainsFunc(r.CycleNotes, func(n string) bool { return strings.HasSuffix(n, "to be resolved: workspace status lists them") })
}

// A conflict copy and a file left with conflict markers are in sight on
// every machine until a person resolves them: every cycle's notes count
// them, and status lists them, the copy with the machine that first
// published its content and that version's time. Deleted, and edited, they
// are no longer said.
func TestConflictCopiesAndMarkedFilesAreInSightUntilResolved(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.cycle(t)
	kept, other := keptFirst(t, pc.Machine, "one side\n", "the other side\n")
	laptop.put(t, "a.md", "base\n")
	laptop.put(t, "b.md", "1\n2\n3\n4\n5\n")
	laptop.put(t, "c.json", "{\n\"a\": 1,\n\"b\": 2,\n\"c\": 3\n}\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, "a.md", other)
	laptop.put(t, "b.md", "1\n2\nL\n4\n5\n")
	laptop.put(t, "c.json", "{\n\"a\": 10,\n\"b\": 2,\n\"c\": 3\n}\n")
	pc.put(t, "a.md", kept)
	pc.put(t, "b.md", "1\n2\nP\n4\n5\n")
	pc.put(t, "c.json", "{\n\"a\": 1,\n\"b\": 2,\n\"c\": 30\n}\n")
	laptop.cycle(t)
	r := pc.cycle(t)
	again := laptop.cycle(t)
	if !slices.Contains(r.Merged, "c.json") || len(r.Conflicts) != 1 {
		t.Fatalf("the PC merged %v, with conflicts %v", r.Merged, r.Conflicts)
	}
	// A file that holds what the marked merge holds, but is no merge, is not
	// marked: a person made it.
	laptop.put(t, "d.md", laptop.files(t)["b.md"])
	laptop.cycle(t)
	pc.cycle(t)
	want := "1 conflict copy and 1 file with conflict markers wait to be resolved: workspace status lists them"
	for _, rep := range []WorkspaceReport{r, again} {
		if !slices.Contains(rep.CycleNotes, want) {
			t.Errorf("a cycle says %q", rep.CycleNotes)
		}
	}
	copyPath := workspace.CopyName("a.md", contentNameOn(t, pc.Machine, other))
	for _, w := range []wstation{laptop, pc} {
		st, err := Inspect(w.Identity, w.State)
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Copies) != 1 || !slices.Equal(st.Marked, []string{"b.md"}) {
			t.Fatalf("status lists copies %+v and marked %v", st.Copies, st.Marked)
		}
		if c := st.Copies[0]; c.Path != copyPath || c.Of != "a.md" || c.Machine != laptop.Identity.Machine || c.Time == 0 {
			t.Errorf("status lists the copy as %+v, want %s of a.md from %s", c, copyPath, laptop.Identity.Machine)
		}
	}
	// Learned of the merge by lines here (b.md), and of no other file: a.md's
	// merge kept one side whole, and is not read.
	for _, w := range []wstation{laptop, pc} {
		if m := markersOn(t, w.Machine); len(m) != 1 || !slices.Contains(slices.Collect(mapValues(m)), true) {
			t.Errorf("the state learned %v", m)
		}
	}
	// Resolved: the copy deleted, the markers edited away.
	laptop.remove(t, copyPath)
	laptop.put(t, "b.md", "1\n2\nL and P\n4\n5\n")
	for _, rep := range []WorkspaceReport{laptop.cycle(t), pc.cycle(t)} {
		if unresolved(rep) {
			t.Errorf("resolved, a cycle says %q", rep.Notes)
		}
	}
	for _, w := range []wstation{laptop, pc} {
		if st, err := Inspect(w.Identity, w.State); err != nil || len(st.Copies)+len(st.Marked) != 0 {
			t.Errorf("resolved, status lists copies %+v and marked %v: %v", st.Copies, st.Marked, err)
		}
		// b.md's merge forgotten.
		if m := markersOn(t, w.Machine); len(m) != 0 {
			t.Errorf("resolved, the state keeps %v", m)
		}
	}
}

// mapValues yields m's values.
func mapValues(m map[string]bool) func(func(bool) bool) {
	return func(yield func(bool) bool) {
		for _, v := range m {
			if !yield(v) {
				return
			}
		}
	}
}

// A conflict copy names the first version of its file that held its
// content: the machine that published it, at its time, not a later one
// that held it again.
func TestACopyNamesTheFirstVersionThatHeldItsContent(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.cycle(t)
	// The PC's content smaller in name than the laptop's: the laptop's goes
	// beside it.
	var mine, theirs string
	for i := 0; theirs == ""; i++ {
		c := fmt.Sprintf("the PC's %d\n", i)
		if contentNameOn(t, pc.Machine, c) < contentNameOn(t, pc.Machine, "again\n") {
			mine, theirs = "again\n", c
		}
	}
	first, later := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC), time.Date(2021, 1, 2, 3, 4, 5, 0, time.UTC)
	putAt := func(text string, at time.Time) {
		t.Helper()
		laptop.put(t, "a.md", text)
		if err := os.Chtimes(filepath.Join(laptop.root, "a.md"), time.Time{}, at); err != nil {
			t.Fatal(err)
		}
		laptop.cycle(t)
	}
	laptop.put(t, "a.md", "base\n")
	laptop.cycle(t)
	putAt(mine, first)
	putAt("between\n", time.Now())
	pc.cycle(t)
	pc.put(t, "a.md", theirs)
	putAt(mine, later) // the laptop holds it again, a change made apart from the PC's
	if r := pc.cycle(t); len(r.Copies) != 1 || !slices.Contains(r.CycleNotes, "1 conflict copy waits to be resolved: workspace status lists them") {
		t.Fatalf("the PC's merge: %+v", r)
	}
	st, err := Inspect(pc.Identity, pc.State)
	if err != nil || len(st.Copies) != 1 {
		t.Fatalf("status lists %+v: %v", st.Copies, err)
	}
	if c := st.Copies[0]; c.Time != first.UnixNano() || c.Machine != laptop.Identity.Machine {
		t.Errorf("the copy is said of %v by %s, want %v by %s", time.Unix(0, c.Time), c.Machine, first, laptop.Identity.Machine)
	}
}

// A path with five conflict copies makes no more: its merge waits, said,
// until one is resolved. Markers are not capped: they live in the file.
func TestAPathWithFiveCopiesMakesNoMoreUntilOneIsResolved(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "base\n")
	laptop.cycle(t)
	pc.cycle(t)
	var copies []string
	conflict := func(i int) WorkspaceReport {
		t.Helper()
		laptop.put(t, "a.md", fmt.Sprintf("the laptop's %d\n", i))
		pc.put(t, "a.md", fmt.Sprintf("the PC's %d\n", i))
		laptop.cycle(t)
		return pc.cycle(t)
	}
	for i := range maxCopies {
		r := conflict(i)
		if len(r.Copies) != 1 {
			t.Fatalf("conflict %d made copies %v", i, r.Copies)
		}
		copies = append(copies, r.Copies...)
		laptop.cycle(t)
	}
	r := conflict(maxCopies)
	if len(r.Merged)+len(r.Kept) != 0 || !slices.Contains(r.Notes, "a.md: 5 conflict copies of it wait: resolve them first") {
		t.Fatalf("a sixth conflict: %+v", r)
	}
	// One resolved, the merge is made, a copy with it.
	pc.remove(t, copies[0])
	if r := pc.cycle(t); !slices.Equal(r.Kept, []string{"a.md"}) || len(r.Copies) != 1 {
		t.Fatalf("with one resolved: %+v", r)
	}
	laptop.cycle(t)
	// Five copies again, a conflict of lines still merges, between markers.
	head := pc.files(t)["a.md"]
	laptop.put(t, "a.md", head+"the laptop's line\nend\n")
	pc.put(t, "a.md", head+"the PC's line\nend\n")
	laptop.cycle(t)
	if r := pc.cycle(t); !slices.Equal(r.Conflicts, []string{"a.md"}) || len(r.Copies) != 0 {
		t.Errorf("a conflict of lines with five copies: %+v", r)
	}
}

// When one cycle's merges would make more conflict copies than the policy
// lets one cycle make, every merge that makes one waits, said with its
// folders, cycle after cycle, until a person lets them through; merges that
// make none go.
func TestCopiesPastTheCapPerCycleWaitUntilLetThrough(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	whole := []string{"x/a.md", "x/b.md", "y/c.md"}
	for _, f := range whole {
		laptop.put(t, f, "base\n")
	}
	laptop.put(t, "m.md", "1\n2\n3\n4\n5\n")
	laptop.cycle(t)
	pc.cycle(t)
	for _, f := range whole {
		laptop.put(t, f, "the laptop's\n")
		pc.put(t, f, "the PC's\n")
	}
	laptop.put(t, "m.md", "one\n2\n3\n4\n5\n")
	pc.put(t, "m.md", "1\n2\n3\n4\nfive\n")
	laptop.cycle(t)
	capped := func(let bool) WorkspaceReport {
		t.Helper()
		p := pc.policy()
		p.MaxNewCopies, p.LetCopies = 2, let
		r, err := WorkspaceCycle(ctx, pc.Machine, p)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	held := "this cycle would make 3 conflict copies, more than the 2 one cycle may: held back until let through (x/, y/...)"
	for i := range 2 {
		r := capped(false)
		if len(r.Copies) != 0 || !slices.Contains(r.CycleNotes, held) {
			t.Fatalf("cycle %d: %+v", i+1, r)
		}
		// Said in that one note, not one each.
		for _, f := range whole {
			if slices.Contains(r.Merged, f) || slices.Contains(r.Kept, f) || slices.Contains(r.Frozen, f) {
				t.Errorf("cycle %d: %s merged or said alone: %+v", i+1, f, r)
			}
		}
		if i == 0 && !slices.Equal(r.Merged, []string{"m.md"}) {
			t.Errorf("a merge that makes no copy did not go: %v", r.Merged)
		}
	}
	r := capped(true)
	if len(r.Copies) != 3 || !slices.Contains(r.CycleNotes, "3 conflict copies held back before let through") {
		t.Fatalf("let through: %+v", r)
	}
	laptop.cycle(t)
	same(t, laptop, pc)
	// What was let through is used: another wave waits again.
	for _, f := range whole {
		laptop.put(t, f, "the laptop's again\n")
		pc.put(t, f, "the PC's again\n")
	}
	laptop.cycle(t)
	if r := capped(false); len(r.Copies) != 0 || !slices.Contains(r.CycleNotes, held) {
		t.Errorf("another wave: %+v", r)
	}
}

// A cycle whose merges make as many copies as one cycle may makes them.
func TestACycleMakesAsManyCopiesAsItMay(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for _, f := range []string{"a.md", "b.md"} {
		laptop.put(t, f, "base\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	for _, f := range []string{"a.md", "b.md"} {
		laptop.put(t, f, "the laptop's\n")
		pc.put(t, f, "the PC's\n")
	}
	laptop.cycle(t)
	p := pc.policy()
	p.MaxNewCopies = 2
	if r, err := WorkspaceCycle(ctx, pc.Machine, p); err != nil || len(r.Copies) != 2 {
		t.Errorf("two copies where two may be made: %+v, %v", r, err)
	}
}

// How many copies a cycle held back is kept before its other merges are
// published: a cycle stopped after that publish is let through as said.
func TestCopiesSaidAreKeptThroughAStop(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	whole := []string{"a.md", "b.md", "c.md"}
	for _, f := range whole {
		laptop.put(t, f, "base\n")
	}
	laptop.put(t, "m.md", "1\n2\n3\n4\n5\n")
	laptop.cycle(t)
	pc.cycle(t)
	for _, f := range whole {
		laptop.put(t, f, "the laptop's\n")
		pc.put(t, f, "the PC's\n")
	}
	laptop.put(t, "m.md", "one\n2\n3\n4\n5\n")
	pc.put(t, "m.md", "1\n2\n3\n4\nfive\n")
	laptop.cycle(t)
	// The PC published its edits before: only the merge of m.md is
	// published by the cycle that holds the copies back, and it stops once
	// that merge is stored, before its record (whose publish saves the
	// state).
	stoppedAt(t, pc, "record")
	p := pc.policy()
	p.MaxNewCopies = 2
	_, err := workspaceCycle(ctx, pc.Machine, p, func(step string) error {
		if step == "blob" {
			return errCrash
		}
		return nil
	})
	if !errors.Is(err, errCrash) {
		t.Fatalf("the capped cycle: %v", err)
	}
	p.LetCopies = true
	if r, err := WorkspaceCycle(ctx, pc.Machine, p); err != nil || len(r.Copies) != 3 {
		t.Errorf("let through after the stop: %+v, %v", r, err)
	}
}

// Deleting conflict copies is how a person resolves them: the receivers'
// caps do not count those removals. A file named as a copy by chance, its
// content never its file's, is no copy: neither listed nor let through.
func TestRemovingConflictCopiesIsNotCountedByTheCaps(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	const n = 6
	for i := range n {
		laptop.put(t, fmt.Sprintf("f%d.md", i), "base\n")
		laptop.put(t, fmt.Sprintf("f%d.conflict-0000000%d.md", i, i), "named so by chance\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	for i := range n {
		laptop.put(t, fmt.Sprintf("f%d.md", i), fmt.Sprintf("the laptop's %d\n", i))
		pc.put(t, fmt.Sprintf("f%d.md", i), fmt.Sprintf("the PC's %d\n", i))
	}
	laptop.cycle(t)
	r := pc.cycle(t)
	if len(r.Copies) != n {
		t.Fatalf("the PC made copies %v", r.Copies)
	}
	laptop.cycle(t)
	if st, err := Inspect(pc.Identity, pc.State); err != nil || len(st.Copies) != n {
		t.Fatalf("status lists %d copies: %v", len(st.Copies), err)
	}
	for _, c := range r.Copies {
		pc.remove(t, c)
	}
	pc.cycle(t)
	if held := cappedCycle(t, laptop, false); len(held.Capped) != 0 || len(held.Removed) != n {
		t.Errorf("the copies' removals: removed %v, capped %v", held.Removed, held.Capped)
	}
	for i := range n {
		pc.remove(t, fmt.Sprintf("f%d.conflict-0000000%d.md", i, i))
	}
	pc.cycle(t)
	if held := cappedCycle(t, laptop, false); len(held.Capped) != 1 || len(held.Removed) != 0 {
		t.Errorf("removals of files named as copies by chance: removed %v, capped %v", held.Removed, held.Capped)
	}
}

// The first version that held a content is one none of whose ancestors held
// it, the earliest of those: a merge that kept it since, with its time, is
// not; of two that held it apart, the earlier is.
func TestTheFirstHolderOfAContent(t *testing.T) {
	t.Parallel()
	g := newGraph(ledger.Workspace)
	n := 0
	add := func(content string, at int64, parents ...string) string {
		t.Helper()
		n++
		id, err := g.Add(Version{Path: "a.md", Parents: slices.Sorted(slices.Values(parents)), Content: content, Blob: fmt.Sprintf("b%d", n), Time: at})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	r1, r2 := add("r1", 1), add("r2", 1)
	late := add("x", 5, r1)  // held first by one machine, at 5
	early := add("x", 3, r2) // and apart by another, at 3
	other := add("y", 9, r1)
	kept := add("x", 3, early, other) // a merge that kept it, with its time
	if got := firstHolder(g, []string{kept, late, early}); got != early {
		t.Errorf("firstHolder = %s, want the earlier of two held apart (%s)", got, early)
	}
	if got := firstHolder(g, []string{kept, early}); got != early {
		t.Errorf("firstHolder = %s, want the one the merge of the same time descends from (%s)", got, early)
	}
}

// What a person let through goes, though another wave in the same cycle is
// held back, said anew.
func TestALetGoesThoughAnotherWaveIsHeld(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	first := []string{"x/a.bin", "x/b.bin", "x/c.bin"}
	later := []string{"y/d.bin", "y/e.bin", "y/f.bin"}
	for _, f := range slices.Concat(first, later) {
		laptop.put(t, f, "base "+f+"\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	wholeApart(t, laptop, pc, first, "first")
	if r := cappedCopies(t, pc, 2, false); len(r.Copies) != 0 {
		t.Fatalf("the first wave was not held back: %+v", r)
	}
	// The laptop publishes the later wave, and stops before it merges any.
	for _, f := range later {
		laptop.put(t, f, "the laptop's later "+f+"\n")
		pc.put(t, f, "the PC's later "+f+"\n")
	}
	stoppedAt(t, laptop, "record")
	r := cappedCopies(t, pc, 2, true)
	held := "this cycle would make 3 conflict copies, more than the 2 one cycle may: held back until let through (y/...)"
	if len(r.Copies) != 3 || !strings.HasPrefix(r.Copies[0], "x/") || !slices.Contains(r.CycleNotes, held) {
		t.Errorf("the first let through and the later held: %+v", r)
	}
}

// What a cycle held back is said anew by every cycle: one that holds
// nothing (the other machine merged them meanwhile) says nothing, and a
// later let lets through no later wave there, never said.
func TestACycleThatHoldsNothingSaysNothingToLet(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	paths := []string{"x/a.bin", "x/b.bin", "x/c.bin"}
	for _, f := range paths {
		laptop.put(t, f, "base "+f+"\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	wholeApart(t, laptop, pc, paths, "first")
	if r := cappedCopies(t, pc, 2, false); len(r.Copies) != 0 {
		t.Fatalf("the first wave was not held back: %+v", r)
	}
	laptop.cycle(t) // the laptop merges them
	if r := cappedCopies(t, pc, 2, false); len(r.Merged)+len(r.Kept) != 0 {
		t.Fatalf("the PC merged %v, kept whole %v, after the laptop did", r.Merged, r.Kept)
	}
	wholeApart(t, laptop, pc, paths, "again")
	if r := cappedCopies(t, pc, 2, true); len(r.Copies) != 0 {
		t.Errorf("a wave never said was let through: %+v", r)
	}
}

// A path let through that the other machine merged meanwhile is let no
// more: a later wave there waits, said.
func TestALetIsDroppedWhereNothingIsLeftToMerge(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	paths := []string{"x/a.bin", "x/b.bin", "x/c.bin"}
	for _, f := range paths {
		laptop.put(t, f, "base "+f+"\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	wholeApart(t, laptop, pc, paths, "first")
	if r := cappedCopies(t, pc, 2, false); len(r.Copies) != 0 {
		t.Fatalf("the first wave was not held back: %+v", r)
	}
	laptop.cycle(t) // the laptop merges them
	if r := cappedCopies(t, pc, 2, true); len(r.Merged)+len(r.Kept) != 0 {
		t.Fatalf("the PC merged %v, kept whole %v, after the laptop did", r.Merged, r.Kept)
	}
	wholeApart(t, laptop, pc, paths, "again")
	if r := cappedCopies(t, pc, 2, false); len(r.Copies) != 0 {
		t.Errorf("a wave never said was let through: %+v", r)
	}
}
