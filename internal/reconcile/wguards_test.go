package reconcile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// putMany puts n files below dir on w.
func putMany(t *testing.T, w wstation, dir string, n int) {
	t.Helper()
	for i := range n {
		w.put(t, fmt.Sprintf("%s/f%03d.md", dir, i), "f\n")
	}
}

// letGo runs a cycle on w that lets go what an earlier one said had gone.
func letGo(t *testing.T, w wstation) WorkspaceReport {
	t.Helper()
	p := w.policy()
	p.LetGo = true
	r, err := WorkspaceCycle(ctx, w.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A folder gone here whole with a hundred files or more (deleted, moved out
// of the root, or into a folder held here: the scan cannot tell) has their
// deletions wait, said, nothing written there, until a person lets it go;
// then the other machine removes them.
func TestAFolderGoneWholeWaitsUntilLetGo(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "proj/docs", 100)
	laptop.put(t, "notes.md", "n\n")
	laptop.cycle(t)
	pc.cycle(t)
	if err := os.RemoveAll(filepath.Join(laptop.root, "proj")); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		r := laptop.cycle(t)
		if r.Published != 0 || !slices.Equal(r.Vanished, []string{"proj"}) || len(r.Frozen) != 0 {
			t.Fatalf("cycle %d: published %d, vanished %v, frozen %d", i+1, r.Published, r.Vanished, len(r.Frozen))
		}
		if !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.HasPrefix(n, "proj/: gone here whole, with 100 files") }) {
			t.Errorf("cycle %d says %v", i+1, r.Notes)
		}
	}
	// What another machine changes there is not written here meanwhile.
	pc.put(t, "proj/docs/f000.md", "edited on the PC\n")
	pc.cycle(t)
	laptop.cycle(t)
	if _, err := os.Stat(filepath.Join(laptop.root, "proj")); err == nil {
		t.Error("written into the folder gone here")
	}
	pc.cycle(t)
	if n := len(pc.files(t)); n != 101 {
		t.Fatalf("the PC holds %d files", n)
	}
	// Let go, every deletion goes; the file the PC edited meanwhile is two
	// heads, an edit and a deletion made apart, which the laptop merges as
	// the edit (design, step 10): 100 deletions and the merge.
	if r := letGo(t, laptop); r.Published != 101 || len(r.Vanished) != 0 || !slices.Equal(r.Merged, []string{"proj/docs/f000.md"}) {
		t.Errorf("let go: published %d, vanished %v, merged %v, notes %v", r.Published, r.Vanished, r.Merged, r.Notes)
	}
	pc.cycle(t)
	if files := pc.files(t); len(files) != 2 || files["proj/docs/f000.md"] != "edited on the PC\n" {
		t.Errorf("the PC holds %v", files)
	}
}

// Fewer than a hundred go as any deletions do; and a folder moved within the
// root is a rename of each file, not a folder gone.
func TestAFolderOfFewFilesOrMovedIsNoFolderGone(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "small", 99)
	putMany(t, laptop, "big", 100)
	laptop.cycle(t)
	pc.cycle(t)
	if err := os.RemoveAll(filepath.Join(laptop.root, "small")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(laptop.root, "big"), filepath.Join(laptop.root, "moved")); err != nil {
		t.Fatal(err)
	}
	if r := laptop.cycle(t); r.Published != 299 || len(r.Vanished) != 0 {
		t.Errorf("published %d, vanished %v", r.Published, r.Vanished)
	}
	pc.cycle(t)
	same(t, laptop, pc)
}

// A folder gone first in the cycle a person lets go of what was said waits:
// only what was said is let go.
func TestLetGoLetsGoOnlyWhatWasSaid(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	putMany(t, laptop, "a", 100)
	putMany(t, laptop, "b", 100)
	laptop.put(t, "stays.md", "s\n") // not every file goes
	laptop.cycle(t)
	if err := os.RemoveAll(filepath.Join(laptop.root, "a")); err != nil {
		t.Fatal(err)
	}
	laptop.cycle(t)
	if err := os.RemoveAll(filepath.Join(laptop.root, "b")); err != nil {
		t.Fatal(err)
	}
	if r := letGo(t, laptop); r.Published != 100 || !slices.Equal(r.Vanished, []string{"b"}) {
		t.Errorf("published %d, vanished %q", r.Published, r.Vanished)
	}
}

// A folder moved into one this machine holds (a repository) is gone as far
// as the scan sees: said with where it may have gone.
func TestAFolderMovedIntoAHeldOneIsSaidWithWhereItMayBe(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	putMany(t, laptop, "proj", 100)
	laptop.cycle(t)
	if err := os.MkdirAll(filepath.Join(laptop.root, "repo", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(laptop.root, "proj"), filepath.Join(laptop.root, "repo", "proj")); err != nil {
		t.Fatal(err)
	}
	r := laptop.cycle(t)
	if r.Published != 0 || !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "may have moved") && strings.Contains(n, "repo") }) {
		t.Errorf("published %d, notes %v", r.Published, r.Notes)
	}
}

// A folder back on disk is no longer gone: what was said is forgotten.
func TestAFolderBackIsNoLongerGone(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	putMany(t, laptop, "proj", 100)
	laptop.cycle(t)
	if err := os.Rename(filepath.Join(laptop.root, "proj"), filepath.Join(t.TempDir(), "proj")); err != nil {
		t.Fatal(err)
	}
	laptop.cycle(t)
	putMany(t, laptop, "proj", 100)
	if r := laptop.cycle(t); r.Published != 0 || len(r.Vanished) != 0 {
		t.Errorf("published %d, vanished %v", r.Published, r.Vanished)
	}
	s := openSession(t, laptop.Machine)
	defer s.close()
	if len(s.state.Vanished) != 0 {
		t.Errorf("still said gone: %v", s.state.Vanished)
	}
}

// Every file this machine keeps, going at once, waits until let go (as
// memory's rule): a file made meanwhile does not hide it.
func TestEveryFileGoingWaitsUntilLetGo(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for _, name := range []string{"a.md", "b.md", "c/d.md"} {
		laptop.put(t, name, name+"\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	for _, name := range []string{"a.md", "b.md", "c"} {
		if err := os.RemoveAll(filepath.Join(laptop.root, name)); err != nil {
			t.Fatal(err)
		}
	}
	laptop.put(t, "new.md", "new\n")
	r := laptop.cycle(t)
	if r.Published != 1 || !slices.Equal(r.Vanished, []string{""}) {
		t.Fatalf("published %d, vanished %v, notes %v", r.Published, r.Vanished, r.Notes)
	}
	// Said, it still waits once the new file, published, makes the three
	// deletions fewer than the files kept.
	if r := laptop.cycle(t); r.Published != 0 || !slices.Equal(r.Vanished, []string{""}) {
		t.Fatalf("the next cycle: published %d, vanished %q", r.Published, r.Vanished)
	}
	pc.cycle(t)
	if n := len(pc.files(t)); n != 4 {
		t.Errorf("the PC holds %d files", n)
	}
	if r := letGo(t, laptop); r.Published != 3 {
		t.Errorf("let go: published %d", r.Published)
	}
	pc.cycle(t)
	same(t, laptop, pc)
}

// A rename whose new place this machine holds (a repository here) removes
// nothing: the content stays here until it arrives somewhere else here.
// Found by the review of step 9's design (finding 2, second probe).
func TestARenameIntoAHeldPlaceRemovesNothingHere(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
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
	laptop.cycle(t)
	r := pc.cycle(t)
	if got := pc.files(t)["a.md"]; got != "a\n" || len(r.Removed) != 0 {
		t.Errorf("the PC holds %q, removed %v, notes %v", got, r.Removed, r.Notes)
	}
	if !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.HasPrefix(n, "a.md: its content was to arrive at keep/a.md") }) {
		t.Errorf("notes %v", r.Notes)
	}
	// Once the hold ends and the content arrives, the old file goes.
	if err := os.RemoveAll(filepath.Join(pc.root, "keep", ".git")); err != nil {
		t.Fatal(err)
	}
	pc.cycle(t)
	pc.cycle(t)
	same(t, laptop, pc)
}

// Many files deleted from a folder still here go as any deletions do: only
// a folder gone whole makes them wait.
func TestManyFilesDeletedFromAFolderStillHereGo(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "proj", 150)
	laptop.put(t, "proj/stays.md", "s\n")
	laptop.cycle(t)
	pc.cycle(t)
	for i := range 150 {
		laptop.remove(t, fmt.Sprintf("proj/f%03d.md", i))
	}
	if r := laptop.cycle(t); r.Published != 150 || len(r.Vanished) != 0 {
		t.Errorf("published %d, vanished %v", r.Published, r.Vanished)
	}
	pc.cycle(t)
	same(t, laptop, pc)
}

// A rename whose new place this machine holds removes the old file when
// another file here holds the same content: it is still here.
func TestARenameIntoAHeldPlaceRemovesWhatIsHereElsewhere(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	laptop.put(t, "copy.md", "a\n")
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
	laptop.cycle(t)
	if r := pc.cycle(t); !slices.Equal(r.Removed, []string{"a.md"}) {
		t.Errorf("removed %v, notes %v", r.Removed, r.Notes)
	}
}

// Where each version read from another machine came from is kept by the
// store, through a reload and a compaction, and read without the lock: a
// rename's removal is told by it after a stop (wguards.go).
func TestTheStoreKeepsWhereVersionsCameFrom(t *testing.T) {
	t.Parallel()
	dir, s, _ := newTestStore(t)
	v := Version{Path: "p", Content: "c1", Blob: "b1"}
	id := workspaceID(v)
	want := origin{Machine: "m1", Cycle: 7}
	var w opWriter
	w.version(v)
	w.origin(id, want)
	if err := s.append(&w); err != nil {
		t.Fatal(err)
	}
	if err := s.commit(); err != nil {
		t.Fatal(err)
	}
	s.close()
	again, _ := openTestStore(t, dir)
	if got, ok := again.originOf(id); !ok || got != want {
		t.Fatalf("reloaded: %v, %v", got, ok)
	}
	if err := again.compact(); err != nil {
		t.Fatal(err)
	}
	again.close()
	read, _, err := readStore(dir, storeMachine)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := read.originOf(id); !ok || got != want {
		t.Errorf("compacted and read without the lock: %v, %v", got, ok)
	}
}

// A rename read by a cycle that stops before it writes waits, after the
// stop, for its arrival as it would have: the origins read are kept.
func TestARenameReadBeforeAStopStillWaitsForItsArrival(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	laptop.put(t, "stays.md", "s\n")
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
	laptop.cycle(t)
	if _, err := workspaceCycle(ctx, pc.Machine, pc.policy(), func(step string) error {
		if step == "scan" {
			return errCrash
		}
		return nil
	}); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	if r := pc.cycle(t); len(r.Removed) != 0 || pc.files(t)["a.md"] != "a\n" {
		t.Errorf("after the stop: removed %v, notes %v", r.Removed, r.Notes)
	}
}

// What was let go goes on after a stop before the first of its deletions
// was published: what the guards decided is saved before anything is.
func TestWhatWasLetGoGoesOnAfterAStopBeforeItsFirstRecord(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	putMany(t, laptop, "proj", 100)
	laptop.put(t, "stays.md", "s\n")
	laptop.cycle(t)
	if err := os.RemoveAll(filepath.Join(laptop.root, "proj")); err != nil {
		t.Fatal(err)
	}
	laptop.cycle(t)
	p := laptop.policy()
	p.LetGo = true
	if _, err := workspaceCycle(ctx, laptop.Machine, p, func(step string) error {
		if step == "blob" {
			return errCrash
		}
		return nil
	}); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	if r := laptop.cycle(t); r.Published != 100 || len(r.Vanished) != 0 {
		t.Errorf("after the stop: published %d, vanished %q", r.Published, r.Vanished)
	}
}
