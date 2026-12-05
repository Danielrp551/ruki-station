//go:build windows

package reconcile

import (
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// A file a rule held, which cannot be read in the cycle that first judges by
// the rules that let it in (a database a program holds open, the reason it
// was ignored), is unknown there: its hold is taken out of the store, and
// once the program lets it go it goes up, never said, never let in. The
// hold is the folder above it.
func TestAFileUnreadableAsItsRuleGoesStillWaits(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".rukiignore", "data/\n")
	laptop.put(t, "data/app.db", "rows\n")
	if r := laptop.cycle(t); r.Published != 1 {
		t.Fatalf("published %d, want the ignore file alone", r.Published)
	}
	laptop.put(t, ".rukiignore", "# no rule left\n")
	laptop.cycle(t) // publishes the new ignore file, still holding by the old
	laptop.cycle(t) // the old rule holds one cycle more: the last kept scan was judged by it
	name, err := syscall.UTF16PtrFromString(filepath.Join(laptop.root, "data", "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	r := laptop.cycle(t) // the program holds the database open
	if err := syscall.CloseHandle(h); err != nil {
		t.Fatal(err)
	}
	if r.Published != 0 {
		t.Fatalf("published %d while the file was held", r.Published)
	}
	r = laptop.cycle(t)
	if r.Published != 0 || !slices.Equal(r.Waiting, []string{"data/app.db"}) {
		t.Errorf("once let go: published %d, waiting %v", r.Published, r.Waiting)
	}
	pc.cycle(t)
	if _, ok := pc.files(t)["data/app.db"]; ok {
		t.Error("what the old rule kept out went up, never let in")
	}
}
