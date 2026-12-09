package reconcile

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Found by the independent review of step 13d, each failing against the
// change as it was reviewed.

// A file too long to merge by lines (3,001 lines, two
// edits far apart) is kept whole; the reason, "too long to merge by lines
// here", is said among the notes on paths, not dropped with the note a kept
// path no longer repeats.
func TestWhyAPathWasKeptWholeIsSaid(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	lines := make([]string, 3001)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i)
	}
	edit := func(at int, to string) string {
		l := slices.Clone(lines)
		l[at] = to
		return strings.Join(l, "\n") + "\n"
	}
	apart(t, laptop, pc, "notes.md", strings.Join(lines, "\n")+"\n", edit(5, "edited near the top"), edit(2995, "edited near the end"))
	r := pc.cycle(t)
	if !slices.Equal(r.Kept, []string{"notes.md"}) || len(r.Copies) != 1 {
		t.Fatalf("the PC's merge: kept %v, merged %v, copies %v", r.Kept, r.Merged, r.Copies)
	}
	said := slices.ContainsFunc(r.Notes, func(n string) bool {
		return strings.HasPrefix(n, "notes.md: ") && strings.Contains(n, "too long to merge by lines here")
	})
	if !said {
		t.Errorf("why notes.md was kept whole is not said: notes %q", r.Notes)
	}
}

// A whole decision whose conflict copy is already a head (the
// PC's person put the copy's content back at the path and left the copy;
// the laptop edited the path meanwhile) is kept whole, not merged, though
// copyAt makes no copy.
func TestAWholeDecisionWithItsCopyThereIsKeptWhole(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	apart(t, laptop, pc, "n.bin", "base\n", "the laptop's\n", "the PC's\n")
	r := pc.cycle(t)
	if len(r.Kept) != 1 || len(r.Copies) != 1 {
		t.Fatalf("the first merge: %+v", r)
	}
	copyPath := r.Copies[0]
	laptop.cycle(t)
	other := pc.files(t)[copyPath]
	// The PC's person takes the copy's content at the path, the copy left.
	pc.put(t, "n.bin", other)
	pc.cycle(t)
	// The laptop's person edits the path to a content kept before the other,
	// so the copy of this decision is the one already there.
	var mine string
	for i := 0; ; i++ {
		c := fmt.Sprintf("the laptop's edit %d\n", i)
		if contentNameOn(t, laptop.Machine, c) < contentNameOn(t, laptop.Machine, other) {
			mine = c
			break
		}
	}
	laptop.put(t, "n.bin", mine)
	lr := laptop.cycle(t)
	if files := laptop.files(t); files["n.bin"] != mine || files[copyPath] != other {
		t.Fatalf("the laptop holds %v", files)
	}
	if !slices.Equal(lr.Kept, []string{"n.bin"}) || slices.Contains(lr.Merged, "n.bin") {
		t.Errorf("a whole decision, its copy already there: kept %v, merged %v, notes %q", lr.Kept, lr.Merged, lr.Notes)
	}
}

// A conflict copy whose file is already here with its content
// (the laptop never applied the PC's removal of it; the conflict comes back
// with the same content in the same cycle) is put in place through wrote,
// not written, and is said as here, not as not written yet.
func TestACopyAlreadyInPlaceIsSaidAsHere(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	apart(t, laptop, pc, "n.bin", "base\n", "the laptop's\n", "the PC's\n")
	r := pc.cycle(t)
	if len(r.Kept) != 1 || len(r.Copies) != 1 {
		t.Fatalf("the first merge: %+v", r)
	}
	copyPath := r.Copies[0]
	laptop.cycle(t)
	other := pc.files(t)[copyPath]
	// The PC's person resolves: the copy's content back at the path, the
	// copy removed.
	pc.remove(t, copyPath)
	pc.put(t, "n.bin", other)
	pc.cycle(t)
	// The laptop's person meanwhile edits the path to a content kept before
	// the other: the same copy is made again, its file still on the laptop.
	var mine string
	for i := 0; ; i++ {
		c := fmt.Sprintf("the laptop's edit %d\n", i)
		if contentNameOn(t, laptop.Machine, c) < contentNameOn(t, laptop.Machine, other) {
			mine = c
			break
		}
	}
	laptop.put(t, "n.bin", mine)
	lr := laptop.cycle(t)
	if files := laptop.files(t); files["n.bin"] != mine || files[copyPath] != other {
		t.Fatalf("the laptop holds %v", files)
	}
	if !slices.Equal(lr.Kept, []string{"n.bin"}) {
		t.Fatalf("the laptop's merge: kept %v, merged %v", lr.Kept, lr.Merged)
	}
	if !slices.Equal(lr.Copies, []string{copyPath}) || slices.Contains(lr.CopiesLater, copyPath) {
		t.Errorf("a copy in place said as not here: copies %v, later %v, written %v", lr.Copies, lr.CopiesLater, lr.Written)
	}
}

// A path three machines changed apart keeps one content whole, the two
// others beside it: said as kept whole, not merged, and its note, which
// says no more, not said again.
func TestAPathThreeMachinesChangedIsKeptWhole(t *testing.T) {
	t.Parallel()
	laptop, pc, desk := threeStations(t)
	laptop.put(t, "a.bin", "base\n")
	laptop.put(t, "z.bin", "base z\n")
	laptop.cycle(t)
	pc.cycle(t)
	desk.cycle(t)
	laptop.put(t, "a.bin", "the laptop's\n")
	laptop.put(t, "z.bin", "the laptop's z\n")
	desk.put(t, "a.bin", "the desk's\n")
	desk.put(t, "z.bin", "the desk's z\n")
	pc.put(t, "a.bin", "the PC's\n")
	laptop.cycle(t)
	// The desk publishes and holds its merges back (two copies past its cap
	// of one), so the PC merges a.bin over three heads.
	if r := cappedCopies(t, desk, 1, false); len(r.Copies)+len(r.Kept) != 0 {
		t.Fatalf("the desk: %+v", r)
	}
	r := pc.cycle(t)
	if !slices.Equal(r.Kept, []string{"a.bin", "z.bin"}) || len(r.Merged) != 0 || len(r.Copies) != 3 || len(r.CopiesLater) != 0 {
		t.Fatalf("the PC: %+v", r)
	}
	if slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "one kept") }) {
		t.Errorf("a path kept whole said again among the notes: %q", r.Notes)
	}
}
