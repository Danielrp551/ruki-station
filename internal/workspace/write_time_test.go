package workspace

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// when is a time of last change a version carries: a multiple of 100 ns,
// which NTFS keeps, as every file system here does.
var when = time.Date(2025, 3, 4, 5, 6, 7, 800, time.UTC)

// A file written is given the time its version carries, after its content
// and its zone, so that it keeps it; Write returns it as the disk says it,
// with the hash of what was written. Found by the design's review: the
// writer set no time, so every file written was read again by the next
// scan, 13 GB after a first synchronization.
func TestAFileWrittenKeepsTheTimeItIsGiven(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "b/old.md", "old\n")
	w := writer(t, root)
	for _, c := range []struct {
		name, path, content, expect string
		zone                        int
	}{
		{"new", "a/new.md", "new\n", Absent, 0},
		{"new, marked", "a/marked.md", "marked\n", Absent, 3},
		{"replaced", "b/old.md", "replaced\n", sum("old\n"), 0},
	} {
		got, err := w.Write(Put{Path: c.path, Data: data(c.content), Expect: c.expect, Zone: c.zone, Time: when.UnixNano()})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		want := File{Path: c.path, Size: int64(len(c.content)), ModTime: when.UnixNano(), Hash: sum(c.content), Zone: c.zone}
		if got != want {
			t.Errorf("%s: Write = %+v, want %+v", c.name, got, want)
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(c.path)))
		if err != nil || !info.ModTime().Equal(when) {
			t.Errorf("%s: the file's time is %v, want %v (%v)", c.name, info.ModTime(), when, err)
		}
	}
	// No time given: the time it is written, and the hash all the same.
	before := time.Now().Add(-time.Second)
	got, err := w.Write(Put{Path: "c.md", Data: data("c\n")})
	if err != nil || got.Hash != sum("c\n") || got.ModTime < before.UnixNano() {
		t.Errorf("Write with no time = %+v, %v", got, err)
	}
}

// The reason for the time: the next scan takes a file written with its
// version's time by its size and time, without reading it, as it takes a
// file it read itself; one written with no time it reads again.
func TestAScanTrustsAFileWrittenWithItsTime(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s := Scanner{Root: root, MaxSize: 1 << 20}
	last, err := s.Scan(t.Context(), Scan{})
	if err != nil {
		t.Fatal(err)
	}
	w := writer(t, root)
	kept, err := w.Write(Put{Path: "kept.md", Data: data("kept\n"), Time: when.UnixNano()})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := w.Write(Put{Path: "fresh.md", Data: data("fresh\n")})
	if err != nil {
		t.Fatal(err)
	}
	last.Files = []File{fresh, kept}
	next, err := s.Scan(t.Context(), last)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(next.Read, []string{"fresh.md"}) {
		t.Errorf("the scan after the writes read %q, want only fresh.md", next.Read)
	}
	if !slices.Equal(next.Files, []File{fresh, kept}) {
		t.Errorf("the scan after the writes holds %+v, want %+v", next.Files, []File{fresh, kept})
	}
}

// A content its check refuses is put nowhere: no new file, the file it
// would replace as it was, no temp left. The check is given the SHA-256 of
// what was written.
func TestAContentRefusedByItsCheckIsNotPutInPlace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "b.md", "old\n")
	w := writer(t, root)
	refused := errors.New("not the content its version names")
	var given [sha256.Size]byte
	check := func(s [sha256.Size]byte) error {
		given = s
		return refused
	}
	if _, err := w.Write(Put{Path: "a.md", Data: data("new\n"), Check: check}); !errors.Is(err, refused) {
		t.Errorf("a new file refused by its check = %v", err)
	}
	if given != sha256.Sum256([]byte("new\n")) {
		t.Errorf("the check was given %x", given)
	}
	if _, err := w.Write(Put{Path: "b.md", Data: data("other\n"), Expect: sum("old\n"), Check: check}); !errors.Is(err, refused) {
		t.Errorf("a replacement refused by its check = %v", err)
	}
	if got := tree(t, root); !slices.Equal(got, []string{"b.md"}) || content(t, root, "b.md") != "old\n" {
		t.Errorf("after two refusals the root holds %q, b.md %q", got, content(t, root, "b.md"))
	}
	pass := func([sha256.Size]byte) error { return nil }
	if got, err := w.Write(Put{Path: "a.md", Data: data("new\n"), Check: pass}); err != nil || got.Hash != sum("new\n") {
		t.Errorf("a content its check takes = %+v, %v", got, err)
	}
}

// A file another program changes in the moment after it is put in place is
// returned with no hash, size or time: what this writer wrote is not what
// the file holds, and the next scan reads it, even when the other program
// gave it the time this writer had (found by the independent review: its
// size and time alone were trusted). Size and time are each told apart.
func TestAFileChangedAsItIsPlacedIsLeftToTheNextScan(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, content string
		// back sets the file's time back to the one the writer gave it.
		back bool
	}{
		{"another size and time", "another program's\n", false},
		{"the same size, another time", "NEW\n", false},
		{"another size, its time set back", "another program's\n", true},
	} {
		root := t.TempDir()
		s := Scanner{Root: root, MaxSize: 1 << 20}
		last, err := s.Scan(t.Context(), Scan{})
		if err != nil {
			t.Fatal(err)
		}
		w := writer(t, root)
		path := filepath.Join(root, "a.md")
		w.placed = func() {
			if err := os.WriteFile(path, []byte(c.content), 0o600); err != nil {
				t.Error(err)
			}
			if c.back {
				if err := os.Chtimes(path, time.Time{}, when); err != nil {
					t.Error(err)
				}
			}
		}
		got, err := w.Write(Put{Path: "a.md", Data: data("new\n"), Time: when.UnixNano()})
		if err != nil || got != (File{Path: "a.md"}) {
			t.Errorf("%s: Write of a file changed as it was placed = %+v, %v", c.name, got, err)
		}
		last.Files = []File{got}
		next, err := s.Scan(t.Context(), last)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(next.Read, []string{"a.md"}) || len(next.Files) != 1 || next.Files[0].Hash != sum(c.content) {
			t.Errorf("%s: the next scan read %q and holds %+v", c.name, next.Read, next.Files)
		}
	}
}

// Found by the independent review: a file placed, then an error (its
// folder not flushed, its access list not put back), came back with no
// size, time or hash for the caller to keep. It comes back whole, with the
// error.
func TestAFilePlacedWithAnErrorIsReturnedWhole(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w := writer(t, root)
	unflushed := errors.New("the folder could not be flushed")
	w.flush = func(*os.Root) error { return unflushed }
	got, err := w.Write(Put{Path: "d/a.md", Data: data("a\n"), Time: when.UnixNano()})
	if !errors.Is(err, unflushed) {
		t.Fatalf("Write with its folder not flushed = %v", err)
	}
	want := File{Path: "d/a.md", Size: 2, ModTime: when.UnixNano(), Hash: sum("a\n")}
	if got != want || content(t, root, "d/a.md") != "a\n" {
		t.Errorf("Write with its folder not flushed = %+v, want %+v", got, want)
	}
}

// A file the scan knows with no hash is read, whatever its size and time
// say, by a scan trusting the listing or one asking each file.
func TestAFileKnownWithNoHashIsRead(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "a.md", "a\n")
	full := filepath.Join(root, "a.md")
	if err := os.Chtimes(full, time.Time{}, when); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(full)
	if err != nil {
		t.Fatal(err)
	}
	for _, deep := range []bool{false, true} {
		s := Scanner{Root: root, MaxSize: 1 << 20, Deep: deep}
		last := Scan{Started: time.Now(), Files: []File{{Path: "a.md", Size: info.Size(), ModTime: info.ModTime().UnixNano()}}}
		next, err := s.Scan(t.Context(), last)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(next.Read, []string{"a.md"}) || next.Files[0].Hash != sum("a\n") {
			t.Errorf("deep %v: a file known with no hash: read %q, holds %+v", deep, next.Read, next.Files)
		}
	}
}

// Found by the independent review: given its source's time, a version can
// have the size and time of the one it replaces; were the result of writing
// it lost, the cache's entry for the old one would be trusted for it. Such a
// file takes the time it is written.
func TestAReplacementOfTheSameSizeAndTimeIsNotTakenForTheOld(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s := Scanner{Root: root, MaxSize: 1 << 20}
	last, err := s.Scan(t.Context(), Scan{})
	if err != nil {
		t.Fatal(err)
	}
	w := writer(t, root)
	one, err := w.Write(Put{Path: "a.md", Data: data("one\n"), Time: when.UnixNano()})
	if err != nil || one.Hash == "" {
		t.Fatalf("Write one = %+v, %v", one, err)
	}
	two, err := w.Write(Put{Path: "a.md", Data: data("two\n"), Expect: one.Hash, Time: when.UnixNano()})
	if err != nil || two.Hash != sum("two\n") || two.ModTime == one.ModTime {
		t.Fatalf("Write two = %+v, %v", two, err)
	}
	last.Files = []File{one} // what writing two returned, lost
	next, err := s.Scan(t.Context(), last)
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Files) != 1 || next.Files[0].Hash != sum("two\n") {
		t.Errorf("the next scan holds %+v (read %q), want the hash of two", next.Files, next.Read)
	}
}

// Found by the independent review: a content its check refused dropped its
// folder's listing, which says nothing of the folder, and a batch refused
// there listed it again for each.
func TestAContentRefusedKeepsItsFoldersListing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "d/a.md", Data: data("a\n")}); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.listed["d"]; !ok {
		t.Fatal("d is not listed after a write into it")
	}
	refused := errors.New("not the content its version names")
	check := func([sha256.Size]byte) error { return refused }
	if _, err := w.Write(Put{Path: "d/b.md", Data: data("b\n"), Check: check}); !errors.Is(err, refused) {
		t.Fatalf("Write = %v, want the check's refusal", err)
	}
	if _, ok := w.listed["d"]; !ok {
		t.Error("a content refused by its check dropped its folder's listing")
	}
}
