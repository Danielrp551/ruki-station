package reconcile

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Tests of the independent review of sub-step 10c (conflict copies and
// files with conflict markers in sight, the caps on copies), taken in: each
// showed a defect, fixed since, and its comment says the defect as it was.

// cappedCopies runs a cycle on w that makes at most most conflict copies,
// letting through what an earlier cycle said if let.
func cappedCopies(t *testing.T, w wstation, most int, let bool) WorkspaceReport {
	t.Helper()
	p := w.policy()
	p.MaxNewCopies, p.LetCopies = most, let
	r, err := WorkspaceCycle(ctx, w.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// wholeApart puts at each of paths, on the laptop and the PC, a content of
// its own over a base both held: whole files (.bin), each merge a copy. The
// laptop's are published; the PC's are on its disk only.
func wholeApart(t *testing.T, laptop, pc wstation, paths []string, tag string) {
	t.Helper()
	for _, f := range paths {
		laptop.put(t, f, "the laptop's "+tag+" "+f+"\n")
		pc.put(t, f, "the PC's "+tag+" "+f+"\n")
	}
	laptop.cycle(t)
}

// Defect: a file left with conflict markers is never listed, on either
// machine, when the merge that holds them is larger than mergeLimit. A merge
// by lines takes inputs of at most mergeLimit (1 MiB) each, but what it
// gives holds both sides of each conflict, up to about twice that.
// learnMarkers (wcopies.go) reads the file with readLimit(..., mergeLimit),
// which fails past it ("it is larger than a merge takes"); the content is
// never learned, marked() never lists the path, the cycle's notes never
// count it, and every cycle reads 1 MiB of the file again for nothing. What
// should happen: the file is listed as holding conflict markers on both
// machines (the merge knows it made conflicts; or the read takes what a
// merge can give).
func TestAMergeWithMarkersLargerThanMergeLimitIsListed(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	line := func(c string) string { return strings.Repeat(c, 700_000) }
	apart(t, laptop, pc, "big.md", "top\n"+line("x")+"\nbottom\n", "top\n"+line("L")+"\nbottom\n", "top\n"+line("P")+"\nbottom\n")
	r := pc.cycle(t)
	if !slices.Equal(r.Conflicts, []string{"big.md"}) {
		t.Fatalf("the PC's merge left no conflicts between markers: %+v", r.Conflicts)
	}
	if n := len(pc.files(t)["big.md"]); n <= mergeLimit {
		t.Fatalf("the merge holds %d bytes, not more than mergeLimit", n)
	}
	laptop.cycle(t)
	pc.cycle(t)
	for _, w := range []wstation{laptop, pc} {
		st, err := Inspect(w.Identity, w.State)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(st.Marked, []string{"big.md"}) {
			t.Errorf("a file of %d bytes with conflict markers: status lists marked %v", len(w.files(t)["big.md"]), st.Marked)
		}
	}
}

// Defect (cost, same cause as above): a whole-file merge of a markers type
// larger than mergeLimit (a large .md, .html or .js merged whole, as too
// large to merge by lines) is never learned either: learnMarkers' read
// fails past mergeLimit, nothing is kept in state.Markers, and every cycle
// reads 1 MiB of each such file again, for as long as the merge is the
// version here (until someone edits it: for good, for most files). What
// should happen: the content is learned once (a whole merge's content is a
// head's, read or known; or the read is not bounded by mergeLimit).
//
// Taken in with the first answer, as known: a merge that kept one side whole
// made no markers, which the graph tells without a read, and nothing is kept
// of it (learnMarkers, keptWhole).
func TestAWholeMergeOfALargeMarkersFileIsKnownUnread(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	big := func(c string) string { return strings.Repeat(c+"\n", mergeLimit) }
	apart(t, laptop, pc, "big.md", big("x"), big("L"), big("P"))
	r := pc.cycle(t)
	if !slices.Equal(r.Kept, []string{"big.md"}) || len(r.Copies) != 1 {
		t.Fatalf("the PC's merge: kept whole %v, copies %v", r.Kept, r.Copies)
	}
	pc.cycle(t)
	store, st, err := readStore(pc.State, pc.Identity.Machine)
	if err != nil {
		t.Fatal(err)
	}
	g, err := store.graph(ledger.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	v, ok := g.Version(st.Local["big.md"])
	if !ok || len(v.Parents) < 2 {
		t.Fatalf("the PC's version of big.md is %+v, not the merge", v)
	}
	if _, kept := st.Markers[v.Content]; kept || !keptWhole(g, v) {
		t.Errorf("the whole merge's content (%d bytes) is kept as learned (%v), or not known whole", v.Size, kept)
	}
}

// Defect: a let-through of copies outlives the wave it was given for, and
// lets a later wave through that no cycle said. capCopies (wcopies.go) only
// uses CopiesLet when a cycle's count is past MaxNewCopies: a cycle whose
// count is within the cap (here none, the other machine having made those
// copies meanwhile) leaves it as it was, for good; and CopiesSaid is never
// cleared by a cycle that holds nothing. The design (10c in detail, item 5)
// says it is "used by the first cycle whose count is within it", and step
// 9's caps keep a let-through only while the change it was for needs it
// (wcaps.go: Capped and Through are set anew each cycle). What should
// happen: the later wave of 3 copies is held back and said, as the first.
func TestALetThroughOfCopiesIsNotKeptForALaterWave(t *testing.T) {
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
	// The laptop merges them meanwhile; the PC is let through, and finds
	// nothing left to merge.
	if r := laptop.cycle(t); len(r.Copies) != 3 {
		t.Fatalf("the laptop made copies %v", r.Copies)
	}
	if r := cappedCopies(t, pc, 2, true); len(r.Merged)+len(r.Kept) != 0 {
		t.Fatalf("the PC merged %v, kept whole %v, after the laptop did", r.Merged, r.Kept)
	}
	// A later wave, never said.
	wholeApart(t, laptop, pc, later, "later")
	r := cappedCopies(t, pc, 2, false)
	if len(r.Copies) != 0 {
		t.Errorf("a later wave of %d copies, never said, was let through by the let-through of an earlier one: %v", len(r.Copies), r.Notes)
	}
}

// Defect: a person's let-through of copies is lost by a stop while the
// merges it let through are published. capCopies sets CopiesLet to 0 and
// mergeAll saves it before the publish; a cycle stopped there (the blobs
// stored, no record yet) published none of the copies, and the next cycle
// holds them all back again, said again, until a person lets them through
// once more. Step 9 met the same: "found by the independent review of step
// 9b3: decided only where the writes begin, a stop while publishing lost
// it" (wcaps.go letThrough); its Through is kept while it is used, not
// spent before the act. What should happen: the cycle after the stop makes
// the copies the person let through.
func TestALetThroughOfCopiesSurvivesAStopWhileTheyArePublished(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	paths := []string{"x/a.bin", "x/b.bin", "x/c.bin"}
	for _, f := range paths {
		laptop.put(t, f, "base "+f+"\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	wholeApart(t, laptop, pc, paths, "edit")
	if r := cappedCopies(t, pc, 2, false); len(r.Copies) != 0 {
		t.Fatalf("not held back: %+v", r)
	}
	p := pc.policy()
	p.MaxNewCopies, p.LetCopies = 2, true
	_, err := workspaceCycle(ctx, pc.Machine, p, func(step string) error {
		if step == "blob" {
			return errCrash
		}
		return nil
	})
	if !errors.Is(err, errCrash) {
		t.Fatalf("the cycle let through did not stop at its merges' publish: %v", err)
	}
	r := cappedCopies(t, pc, 2, false)
	if len(r.Copies) != 3 {
		t.Errorf("after a stop, the copies a person let through are held back again: copies %v, notes %q", r.Copies, r.Notes)
	}
}

// Defect (the design's letter, not its aim): one merge makes several
// copies when three machines changed a file apart (wholeOver), and the cap
// per file looks only at the copies there were before it (mergePath:
// n >= maxCopies). A path with 4 copies gets 2 more, 6 in all, past the
// "most conflict copies of one path the group keeps" (maxCopies' comment).
// What should happen: a merge whose copies would take P past maxCopies is
// not made (n + len(d.copies) > maxCopies), so P never keeps more than 5.
func TestAPathNeverKeepsMoreThanFiveCopies(t *testing.T) {
	t.Parallel()
	laptop, pc, desk := threeStations(t)
	laptop.put(t, "a.bin", "base\n")
	laptop.put(t, "z.bin", "base z\n")
	laptop.cycle(t)
	pc.cycle(t)
	desk.cycle(t)
	for i := range maxCopies - 1 {
		laptop.put(t, "a.bin", fmt.Sprintf("the laptop's %d\n", i))
		pc.put(t, "a.bin", fmt.Sprintf("the PC's %d\n", i))
		laptop.cycle(t)
		if r := pc.cycle(t); len(r.Copies) != 1 {
			t.Fatalf("conflict %d made copies %v", i, r.Copies)
		}
		laptop.cycle(t)
		desk.cycle(t)
	}
	// Three machines change a.bin apart. The desk publishes its change and
	// holds its merges back (two copies, past its cap of one), so the PC is
	// the first to merge, over three heads.
	laptop.put(t, "a.bin", "the laptop's last\n")
	laptop.put(t, "z.bin", "the laptop's z\n")
	desk.put(t, "a.bin", "the desk's last\n")
	desk.put(t, "z.bin", "the desk's z\n")
	pc.put(t, "a.bin", "the PC's last\n")
	laptop.cycle(t)
	if r := cappedCopies(t, desk, 1, false); len(r.Copies) != 0 {
		t.Fatalf("the desk made copies %v", r.Copies)
	}
	pc.cycle(t)
	st, err := Inspect(pc.Identity, pc.State)
	if err != nil {
		t.Fatal(err)
	}
	var of []string
	for _, c := range st.Copies {
		if c.Of == "a.bin" {
			of = append(of, c.Path)
		}
	}
	if len(of) > maxCopies {
		t.Errorf("a.bin keeps %d conflict copies, more than %d: %v", len(of), maxCopies, of)
	}
}

// Defect (deadline): a let-through is spent whole by a cycle cut at its
// deadline that made only part of what was said. capCopies sets CopiesLet
// to 0 whatever the cycle's count; a cycle cut between merges counts only
// the merges made before the cut. Here 8 copies were said and let through;
// the cycle let through is cut after a few, and the next holds the rest back
// and says them again. On a wave of thousands, each cut cycle spends a
// person's let-through on one part. What should happen: the copies let
// through are as many as were said, across cycles (spend what is made).
func TestALetThroughOfCopiesIsNotSpentByACycleCutAtItsDeadline(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	const n = 8
	name := func(i int) string { return fmt.Sprintf("s%02d.sh", i) }
	for i := range n {
		laptop.put(t, name(i), "1\n2\n3\n4\n5\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	for i := range n {
		// A conflict of lines in a script: a copy, never markers.
		laptop.put(t, name(i), "1\n2\nthe laptop's\n4\n5\n")
		pc.put(t, name(i), "1\n2\nthe PC's\n4\n5\n")
	}
	laptop.cycle(t)
	if r := cappedCopies(t, pc, 2, false); len(r.Copies) != 0 {
		t.Fatalf("not held back: %+v", r)
	}
	slow := slowly(t, pc, 250*time.Millisecond)
	p := slow.policy()
	p.MaxNewCopies, p.LetCopies, p.Deadline = 2, true, 2*time.Second
	r, err := WorkspaceCycle(ctx, slow.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	made := len(r.Copies)
	if !r.Cut || made <= 2 || made >= n {
		t.Skipf("the cycle let through was not cut between merges past the cap (cut %v, copies %d)", r.Cut, made)
	}
	r = cappedCopies(t, pc, 2, false)
	if len(r.Copies) != n-made {
		t.Errorf("%d copies were said and let through, %d made by a cycle cut at its deadline; the next made %d: %q", n, made, len(r.Copies), r.Notes)
	}
}

// Defect (status names the wrong machine): a whole-file merge keeps its
// kept content's own Time (wmergecycle.go mergePath, default case), so the
// version that first held a content at P and every merge that kept it since
// tie on Time; copyStatus (wcopies.go) then picks by id, and names the
// merging machine about half the time. Here the laptop first published X at
// each path, the PC's merge kept X, and the desk's merge put X beside the
// path as a copy: status should say the laptop for each, and says the PC
// for the paths where the merge's id is the smaller. What should happen: a
// version that descends from another holding the same content is never the
// one that first published it (prefer the holders with no holder among
// their ancestors, then time, then id).
func TestACopysMachineIsTheOneThatFirstPublishedItsContent(t *testing.T) {
	t.Parallel()
	laptop, pc, desk := threeStations(t)
	const n = 8
	name := func(i int) string { return fmt.Sprintf("f%d.bin", i) }
	for i := range n {
		laptop.put(t, name(i), "base\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	desk.cycle(t)
	firsts := map[string]string{} // path -> the laptop's content
	for i := range n {
		sides := []string{fmt.Sprintf("one %d\n", i), fmt.Sprintf("two %d\n", i), fmt.Sprintf("three %d\n", i)}
		slices.SortFunc(sides, func(a, b string) int {
			return strings.Compare(contentNameOn(t, laptop.Machine, a), contentNameOn(t, laptop.Machine, b))
		})
		// The desk's is kept by the last merge, the laptop's by the first.
		desk.put(t, name(i), sides[0])
		laptop.put(t, name(i), sides[1])
		pc.put(t, name(i), sides[2])
		firsts[name(i)] = sides[1]
	}
	laptop.cycle(t)
	if r := pc.cycle(t); len(r.Copies) != n {
		t.Fatalf("the PC made copies %v", r.Copies)
	}
	if r := desk.cycle(t); len(r.Copies) != n {
		t.Fatalf("the desk made copies %v", r.Copies)
	}
	st, err := Inspect(desk.Identity, desk.State)
	if err != nil {
		t.Fatal(err)
	}
	for path, content := range firsts {
		copyPath := workspace.CopyName(path, contentNameOn(t, laptop.Machine, content))
		i := slices.IndexFunc(st.Copies, func(c CopyStatus) bool { return c.Path == copyPath })
		if i < 0 {
			t.Errorf("%s is not listed: %+v", copyPath, st.Copies)
			continue
		}
		if c := st.Copies[i]; c.Machine != laptop.Identity.Machine {
			t.Errorf("%s: status names machine %.8s, the PC is %.8s; the laptop, %.8s, first published it", c.Path, c.Machine, pc.Identity.Machine, laptop.Identity.Machine)
		}
	}
}

// Defect (minor): a cycle cut at its deadline, or stopped before its
// writes end, does not count the copies and marked files that wait
// (sayUnresolved runs only after write()). The design says every cycle's
// notes count them until resolved (10c in detail, item 3); a workspace whose
// cycles are cut, as a large one's first synchronization is, never says
// them. What should happen: the count is in every cycle's notes, cut or not.
func TestACycleCutAtItsDeadlineCountsWhatWaitsToBeResolved(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	apart(t, laptop, pc, "a.bin", "base\n", "the laptop's\n", "the PC's\n")
	if r := pc.cycle(t); len(r.Copies) != 1 {
		t.Fatalf("the PC made copies %v", r.Copies)
	}
	p := pc.policy()
	p.Deadline = time.Nanosecond
	r, err := WorkspaceCycle(ctx, pc.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Cut {
		t.Fatal("the cycle was not cut")
	}
	if !unresolved(r) {
		t.Errorf("a cycle cut at its deadline does not count the copy that waits: %q", r.Notes)
	}
}
