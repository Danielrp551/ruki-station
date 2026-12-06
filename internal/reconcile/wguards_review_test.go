package reconcile

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// Tests of the independent review of step 9b2 (wguards.go), taken in: each
// showed a defect, fixed since, and its comment says the defect as it was.

// filesHolding returns the paths of w's files that hold content.
func filesHolding(t *testing.T, w wstation, content string) []string {
	t.Helper()
	var out []string
	for path, got := range w.files(t) {
		if got == content {
			out = append(out, path)
		}
	}
	slices.Sort(out)
	return out
}

// Defect: kept is counted from Local before local() adopts the deletions
// other machines published, so a root emptied here after another machine
// deleted one of its files counts one deletion short of every file, and
// every other deletion is published: the other machine is emptied too.
func TestEveryFileGoingAfterADeletionElsewhereWaits(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for _, name := range []string{"a.md", "b.md", "c/d.md"} {
		laptop.put(t, name, name+"\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	pc.remove(t, "a.md")
	pc.cycle(t)
	for _, name := range []string{"a.md", "b.md", "c"} {
		if err := os.RemoveAll(filepath.Join(laptop.root, name)); err != nil {
			t.Fatal(err)
		}
	}
	r := laptop.cycle(t)
	if r.Published != 0 || !slices.Equal(r.Vanished, []string{""}) {
		t.Errorf("every file the laptop kept went: published %d, vanished %q", r.Published, r.Vanished)
	}
	pc.cycle(t)
	if got := pc.files(t); len(got) != 2 {
		t.Errorf("the PC holds %v", got)
	}
}

// Defect: kept counts a path the rules hold here by name, which is frozen
// and never a deletion, so on a machine with such a path the deletions can
// never reach kept: a root emptied whole publishes every other deletion.
func TestEveryFileGoingBesideAHeldPathWaits(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for _, name := range []string{"a.md", "b.md", "run.log"} {
		laptop.put(t, name, name+"\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, ".rukiignore", "*.log\n")
	laptop.cycle(t)
	pc.cycle(t)
	pc.cycle(t)
	// Every file here goes, the held log and the ignore file included.
	for _, name := range []string{"a.md", "b.md", "run.log", ".rukiignore"} {
		laptop.remove(t, name)
	}
	r := laptop.cycle(t)
	if r.Published != 0 || !slices.Equal(r.Vanished, []string{""}) {
		t.Errorf("every file the laptop kept went: published %d, vanished %q, notes %v", r.Published, r.Vanished, r.Notes)
	}
	pc.cycle(t)
	if got := pc.files(t); len(got) != 4 {
		t.Errorf("the PC holds %v", got)
	}
}

// Defect: arriving takes only paths with one head, so a rename onto a path
// another machine made apart (two heads, frozen as a conflict here) does not
// hold back the old file's removal: the receiver removes it, and the
// content is nowhere on it.
func TestARenameOntoAConflictKeepsItsContentHere(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "the content\n")
	laptop.put(t, "stays.md", "stays\n")
	laptop.cycle(t)
	pc.cycle(t)
	// The PC's own b.md, of a text whose version sorts before the one the
	// laptop's rename makes there: the arrival is the path's second head,
	// whichever the ids, and a path's heads are all looked at.
	s := openSession(t, pc.Machine)
	idOf := func(text string) string {
		return workspaceID(Version{Path: "b.md", Content: s.contentName(sha256.Sum256([]byte(text)))})
	}
	arrival, own := idOf("the content\n"), ""
	for i := 0; own == ""; i++ {
		if text := fmt.Sprintf("the PC's own b %d\n", i); idOf(text) < arrival {
			own = text
		}
	}
	s.close()
	pc.put(t, "b.md", own)
	pc.cycle(t)
	// The laptop has not read the PC's b.md: its rename makes b.md two heads.
	laptop.rename(t, "a.md", "b.md")
	laptop.cycle(t)
	r := pc.cycle(t)
	if got := filesHolding(t, pc, "the content\n"); len(got) == 0 {
		t.Errorf("the content is nowhere on the PC: removed %v, notes %v", r.Removed, r.Notes)
	}
}

// Defect: holders counts every file here holding the content, also those
// this cycle removes, so two copies of a content renamed into a place held
// here (one moved, one deleted) each count the other, and both go: the
// content is nowhere on the receiver.
func TestTwoCopiesOfAContentMovedIntoAHeldPlaceAreNotBothRemoved(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "same\n")
	laptop.put(t, "b.md", "same\n")
	laptop.put(t, "stays.md", "stays\n")
	laptop.cycle(t)
	pc.cycle(t)
	if err := os.MkdirAll(filepath.Join(pc.root, "keep", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	pc.cycle(t)
	if err := os.Mkdir(filepath.Join(laptop.root, "keep"), 0o700); err != nil {
		t.Fatal(err)
	}
	laptop.rename(t, "a.md", "keep/a.md")
	laptop.remove(t, "b.md")
	laptop.cycle(t)
	r := pc.cycle(t)
	if got := filesHolding(t, pc, "same\n"); len(got) == 0 {
		t.Errorf("the content is nowhere on the PC: removed %v, notes %v", r.Removed, r.Notes)
	}
}

// Defect: holders counts a file this cycle overwrites, so a rename into a
// place held here, beside an edit of another copy of its content, removes
// the old file while the copy is written over: the content is nowhere on
// the receiver.
func TestACopyOverwrittenIsNoHolder(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "same\n")
	laptop.put(t, "b.md", "same\n")
	laptop.cycle(t)
	pc.cycle(t)
	if err := os.MkdirAll(filepath.Join(pc.root, "keep", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	pc.cycle(t)
	if err := os.Mkdir(filepath.Join(laptop.root, "keep"), 0o700); err != nil {
		t.Fatal(err)
	}
	laptop.rename(t, "a.md", "keep/a.md")
	laptop.put(t, "b.md", "edited\n")
	laptop.cycle(t)
	r := pc.cycle(t)
	if got := filesHolding(t, pc, "same\n"); len(got) == 0 {
		t.Errorf("the content is nowhere on the PC: removed %v, written %v, notes %v", r.Removed, r.Written, r.Notes)
	}
}

// Defect: a folder is gone only when Lstat finds nothing there, so a
// folder of a hundred files replaced by a file of its name is not gone
// (Windows tells its files gone; elsewhere the scan says them Unknown), and
// its hundred deletions are published.
func TestAFolderReplacedByAFileIsGoneWhole(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("a path below a file is no path gone here: the scan says it Unknown")
	}
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "proj", 100)
	laptop.put(t, "stays.md", "stays\n")
	laptop.cycle(t)
	pc.cycle(t)
	if err := os.RemoveAll(filepath.Join(laptop.root, "proj")); err != nil {
		t.Fatal(err)
	}
	laptop.put(t, "proj", "now a file\n")
	r := laptop.cycle(t)
	pc.cycle(t)
	if n := len(pc.files(t)); n < 101 {
		t.Errorf("the PC holds %d files: the laptop published %d, vanished %q", n, r.Published, r.Vanished)
	}
}

// Defect: a folder said gone whole is forgotten once a folder of its name
// is back, even empty, as a program that writes there makes it: its
// deletions go without being let go.
func TestAFolderSaidGoneMadeAgainEmptyStillWaits(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "proj", 100)
	laptop.put(t, "stays.md", "stays\n")
	laptop.cycle(t)
	pc.cycle(t)
	if err := os.RemoveAll(filepath.Join(laptop.root, "proj")); err != nil {
		t.Fatal(err)
	}
	if r := laptop.cycle(t); !slices.Equal(r.Vanished, []string{"proj"}) {
		t.Fatalf("vanished %q", r.Vanished)
	}
	if err := os.Mkdir(filepath.Join(laptop.root, "proj"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := laptop.cycle(t)
	pc.cycle(t)
	if n := len(pc.files(t)); n != 101 {
		t.Errorf("the PC holds %d files: the laptop published %d without being let go, vanished %q", n, r.Published, r.Vanished)
	}
}

// Defect: arriving takes every path whose head is not this machine's
// version, also one held here for good that a content reached long ago, so
// a plain deletion of another file of that content (an empty file, as many
// are) is frozen on the receiver for every cycle the hold lasts.
func TestADeletionDoesNotWaitForAContentHeldHereLongAgo(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "pkg/__init__.py", "")
	laptop.put(t, "stays.md", "stays\n")
	laptop.cycle(t)
	pc.cycle(t)
	if err := os.MkdirAll(filepath.Join(pc.root, "keep", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	pc.cycle(t)
	laptop.put(t, "keep/__init__.py", "") // the laptop holds no repository there
	laptop.cycle(t)
	pc.cycle(t)
	pc.cycle(t)
	// A deletion alone, cycles after the empty file reached keep/.
	laptop.remove(t, "pkg/__init__.py")
	laptop.cycle(t)
	var r WorkspaceReport
	for range 3 {
		r = pc.cycle(t)
	}
	if _, ok := pc.files(t)["pkg/__init__.py"]; ok {
		t.Errorf("the PC still holds pkg/__init__.py, the laptop deleted it: notes %v", r.Notes)
	}
}

// Defect (before this change, in write's order, and not covered by the
// guard, which waits only for removals): a swap of two files is two writes
// over files here, each copied from the other's old file; the second copy
// reads what the first wrote, is refused, and one of the two contents is
// nowhere on the receiver until the next cycle fetches it.
func TestASwapKeepsBothContentsHere(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "A\n")
	laptop.put(t, "b.md", "BB\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.rename(t, "a.md", "swap.tmp")
	laptop.rename(t, "b.md", "a.md")
	laptop.rename(t, "swap.tmp", "b.md")
	laptop.cycle(t)
	r := pc.cycle(t)
	if got := filesHolding(t, pc, "A\n"); len(got) == 0 {
		t.Errorf("A is nowhere on the PC after the cycle: written %v, notes %v", r.Written, r.Notes)
	}
}

// Defect: what was said is consulted only to let go, never to hold, so a
// folder said gone whole whose deletions another machine thins below a
// hundred (a few of its files deleted or moved there, adopted here) has the
// rest published without being let go.
func TestAFolderSaidGoneWaitsWhenAnotherMachineThinsIt(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "proj", 120)
	laptop.put(t, "stays.md", "stays\n")
	laptop.cycle(t)
	pc.cycle(t)
	if err := os.RemoveAll(filepath.Join(laptop.root, "proj")); err != nil {
		t.Fatal(err)
	}
	if r := laptop.cycle(t); !slices.Equal(r.Vanished, []string{"proj"}) {
		t.Fatalf("vanished %q", r.Vanished)
	}
	for i := range 30 {
		pc.remove(t, fmt.Sprintf("proj/f%03d.md", i))
	}
	pc.cycle(t)
	r := laptop.cycle(t)
	pc.cycle(t)
	if n := len(pc.files(t)); n != 91 {
		t.Errorf("the PC holds %d files: the laptop published %d without being let go, vanished %q", n, r.Published, r.Vanished)
	}
}

// Defect: deletions are counted by the folder's name in the graph, while
// the folder is told absent and frozen by its fold, so one folder on disk
// that the group names in two cases (each machine made it apart) is counted
// as two folders, each under a hundred, and all its deletions go.
func TestOneFolderNamedInTwoCasesIsCountedOnce(t *testing.T) {
	t.Parallel()
	if !foldsCase(t) {
		t.Skip("two cases are two folders here")
	}
	laptop, pc := workspaceStations(t)
	for i := range 60 {
		laptop.put(t, fmt.Sprintf("Notes/f%03d.md", i), "f\n")
		pc.put(t, fmt.Sprintf("notes/g%03d.md", i), "g\n")
	}
	laptop.put(t, "stays.md", "stays\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.cycle(t)
	pc.cycle(t)
	if n := len(laptop.files(t)); n != 121 {
		t.Fatalf("the laptop holds %d files", n)
	}
	if err := os.RemoveAll(filepath.Join(laptop.root, "Notes")); err != nil {
		t.Fatal(err)
	}
	r := laptop.cycle(t)
	if r.Published != 0 || len(r.Vanished) != 1 {
		t.Errorf("a folder of 120 files gone whole: published %d, vanished %q", r.Published, r.Vanished)
	}
}

// Defect: LetGo holds for one cycle, and a folder let go is dropped from
// what was said at once, so a cycle stopped after its first batch leaves the
// rest of the folder's deletions said again as newly gone, waiting for a
// second letting go.
func TestAFolderLetGoGoesOnAfterAStop(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	putMany(t, laptop, "proj", 120)
	laptop.put(t, "stays.md", "stays\n")
	laptop.cycle(t)
	if err := os.RemoveAll(filepath.Join(laptop.root, "proj")); err != nil {
		t.Fatal(err)
	}
	laptop.cycle(t)
	p := laptop.policy()
	p.LetGo, p.versions = true, 10
	var steps []string
	r, err := workspaceCycle(ctx, laptop.Machine, p, func(step string) error {
		steps = append(steps, step)
		if step == "blob" && slices.Index(steps, "record") >= 0 {
			return errCrash
		}
		return nil
	})
	if !errors.Is(err, errCrash) || r.Published != 10 {
		t.Fatalf("published %d, %v", r.Published, err)
	}
	if r := laptop.cycle(t); r.Published != 110 || len(r.Vanished) != 0 {
		t.Errorf("after the stop: published %d, vanished %q, notes %v", r.Published, r.Vanished, r.Notes)
	}
}
