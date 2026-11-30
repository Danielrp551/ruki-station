package reconcile

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/link"
)

// unreadable makes the file at path impossible to read until the returned
// function is called; it skips the test where the system cannot.
var unreadable func(t *testing.T, path string) (restore func())

// Found by the independent review: a file this machine could not read for a
// moment was published as deleted, and the other machine deleted its good
// copy.
func TestAFileThatCannotBeReadIsNotDeleted(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	disk, _ := laptop.tree.Locate(notesPath)
	restore := unreadable(t, disk)
	r := laptop.cycle(t)
	restore()
	if r.Published != 0 {
		t.Errorf("the laptop published %d versions while it could not read the file", r.Published)
	}
	if rp := pc.cycle(t); slices.Contains(rp.Removed, notesPath) {
		t.Fatal("the PC deleted a file that only could not be read on the laptop")
	}
	if _, ok := pc.read(t, notesPath); !ok {
		t.Fatal("the PC's copy is gone")
	}
	// Readable again, nothing has changed.
	if r := laptop.cycle(t); r.Published != 0 || len(r.Written) != 0 {
		t.Errorf("once readable, the laptop did %+v", r)
	}
}

// Found by the second independent review: one level up from the case below,
// a project's folder that is a link to a place not there for one cycle made
// its memory folder look absent, and every other machine deleted its files.
func TestAProjectFolderBehindALinkThatIsDownIsNotEmptied(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	target := filepath.Join(t.TempDir(), "project-on-a-drive")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(laptop.tree.projects, "C--src-acme-billing"), target); err != nil {
		t.Fatal(err)
	}
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.write(t, "C--src-acme-other/memory/keep.md", "- keep\n")
	laptop.cycle(t)
	pc.cycle(t)

	moved := target + "-unmounted"
	if err := os.Rename(target, moved); err != nil {
		t.Fatal(err)
	}
	r := laptop.cycle(t)
	if err := os.Rename(moved, target); err != nil {
		t.Fatal(err)
	}
	if r.Published != 0 {
		t.Errorf("the laptop published %d versions while its project folder's link led nowhere", r.Published)
	}
	if rp := pc.cycle(t); slices.Contains(rp.Removed, notesPath) {
		t.Fatal("the PC deleted the files of a project folder that was only out of reach")
	}
	if _, ok := pc.read(t, notesPath); !ok {
		t.Fatal("the PC's copy is gone")
	}
	if r := laptop.cycle(t); r.Published != 0 || len(r.Written) != 0 {
		t.Errorf("once within reach, the laptop did %+v", r)
	}
}

// Found by the independent review: a memory folder that is a link to a
// place not there for one cycle, as a drive not mounted, looked emptied, and
// every other machine deleted its files.
func TestAMemoryFolderBehindALinkThatIsDownIsNotEmptied(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	target := filepath.Join(t.TempDir(), "shared-memory")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	mem := filepath.Join(laptop.tree.projects, "C--src-acme-billing", "memory")
	if err := os.MkdirAll(filepath.Dir(mem), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(mem, target); err != nil {
		t.Fatal(err)
	}
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.write(t, "C--src-acme-other/memory/keep.md", "- keep\n")
	laptop.cycle(t)
	pc.cycle(t)

	moved := target + "-unmounted"
	if err := os.Rename(target, moved); err != nil {
		t.Fatal(err)
	}
	r := laptop.cycle(t)
	if err := os.Rename(moved, target); err != nil {
		t.Fatal(err)
	}
	if r.Published != 0 {
		t.Errorf("the laptop published %d versions while its memory link led nowhere", r.Published)
	}
	if rp := pc.cycle(t); slices.Contains(rp.Removed, notesPath) {
		t.Fatal("the PC deleted the files of a memory folder that was only out of reach")
	}
	if _, ok := pc.read(t, notesPath); !ok {
		t.Fatal("the PC's copy is gone")
	}
}
