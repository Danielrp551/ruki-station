package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A junction is reported by Go as irregular, not as a link: it is not
// followed either.
func TestScanNeverFollowsAJunction(t *testing.T) {
	t.Parallel()
	root, outside := t.TempDir(), t.TempDir()
	put(t, outside, "elsewhere.md", "outside\n")
	put(t, root, "acme/notes.md", "notes\n")
	junction := filepath.Join(root, "acme", "junction")
	if out, err := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", junction, outside).CombinedOutput(); err != nil {
		t.Skipf("no junction made: %v %s", err, out)
	}
	s, err := Scanner{Root: root, MaxSize: 1 << 20}.Scan(ctx, Scan{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(paths(s.Files), []string{"acme/notes.md"}) {
		t.Errorf("files = %v: the junction was followed", paths(s.Files))
	}
	if p := problem(s, "acme/junction"); !strings.Contains(p, "never followed") {
		t.Errorf("the junction: %q", p)
	}
}

// A file another program holds without sharing cannot be read: it stands as
// it was, and is said.
func TestScanSaysAFileHeldElsewhereAsUnknown(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "ok.md", "ok\n")
	put(t, root, "zzz.bin", strings.Repeat("x", 2<<20))
	full := put(t, root, "held.md", "held\n")
	p, err := syscall.UTF16PtrFromString(full)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	s, err := Scanner{Root: root, MaxSize: 1 << 20}.Scan(ctx, Scan{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(paths(s.Files), []string{"ok.md"}) || !slices.Equal(s.Unknown, []string{"held.md"}) {
		t.Errorf("files %v, unknown %v, problems %v", paths(s.Files), s.Unknown, s.Problems)
	}
	// held.md is said; zzz.bin, larger than kept, is held by its size.
	if len(s.Problems) != 1 || s.Problems[0].Path != "held.md" || len(s.Held) != 1 || s.Held[0].Why != TooLarge {
		t.Errorf("problems %v, held %v", s.Problems, s.Held)
	}
	if _, err := os.Stat(full); err != nil {
		t.Fatal(err)
	}
}

func hold(t *testing.T, path string) {
	t.Helper()
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(h) })
}

// Found by the independent review: NTFS lists a file another program has
// open for writing with the size and time it had, until it is closed. A scan
// keeps its last hash meanwhile, never one of what it did not read; once the
// writer closes it, the listing catches up and a scan reads it; a deep scan
// reads it at once.
func TestScanSeesAFileStillBeingWritten(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	full := put(t, root, "results.csv", "a,b\n")
	age(t, root)
	sc := Scanner{Root: root, MaxSize: 1 << 20}
	first, err := sc.Scan(ctx, Scan{})
	if err != nil || len(first.Files) != 1 {
		t.Fatalf("first: %v, %v", first.Files, err)
	}
	f, err := os.OpenFile(full, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("1,2\n"); err != nil {
		t.Fatal(err)
	}
	shallow, err := sc.Scan(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if len(shallow.Read) != 0 || shallow.Files[0].Hash != sum("a,b\n") {
		t.Errorf("a file open for writing, by its listing: read %v, files %+v; want its last hash kept", shallow.Read, shallow.Files)
	}
	deep, err := Scanner{Root: root, MaxSize: 1 << 20, Deep: true}.Scan(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(deep.Read, []string{"results.csv"}) || deep.Files[0].Hash != sum("a,b\n1,2\n") {
		t.Errorf("a file open for writing, deep: read %v, files %+v", deep.Read, deep.Files)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	closed, err := sc.Scan(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(closed.Read, []string{"results.csv"}) || closed.Files[0].Hash != sum("a,b\n1,2\n") {
		t.Errorf("the same file closed: read %v, files %+v", closed.Read, closed.Files)
	}
}

// Found by the independent review: a change made through one hard link
// leaves the other's listing as it was: a deep scan sees it.
func TestScanSeesAChangeThroughAnotherHardLink(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	a := put(t, root, "a.md", "one\n")
	if err := os.Link(a, filepath.Join(root, "b.md")); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	age(t, root)
	sc := Scanner{Root: root, MaxSize: 1 << 20}
	first, err := sc.Scan(ctx, Scan{})
	if err != nil || len(first.Files) != 2 {
		t.Fatalf("first: %v, %v", first.Files, err)
	}
	if err := os.WriteFile(a, []byte("one, then two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sc.Deep = true
	second, err := sc.Scan(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Files) != 2 || second.Files[1].Path != "b.md" || second.Files[1].Hash != sum("one, then two\n") {
		t.Errorf("b.md after a change through a.md, deep: %+v", second.Files)
	}
}

// Found by the independent review: a marker that could not be read made its
// folder kept, and what it held was published, then taken for gone.
func TestScanTakesAFolderWhoseMarkerCannotBeReadAsUnknown(t *testing.T) {
	t.Parallel()
	// The tree, and a twin of it with nothing held.
	root, twin := t.TempDir(), t.TempDir()
	for _, r := range []string{root, twin} {
		put(t, r, "acme/scratch/.gitignore", "*\n")
		put(t, r, "acme/scratch/state.json", "{}\n")
		put(t, r, "acme/keep.md", "k\n")
	}
	hold(t, filepath.Join(root, "acme", "scratch", ".gitignore"))
	scan := func(r string) (Scan, time.Duration) {
		t.Helper()
		began := time.Now()
		s, err := Scanner{Root: r, MaxSize: 1 << 20}.Scan(ctx, Scan{})
		if err != nil {
			t.Fatal(err)
		}
		return s, time.Since(began)
	}
	// Timed against the twin, each the quickest of three taken in turn, or of
	// up to twelve while they differ: a scan that waited for the marker took
	// atomicfile's patience, two seconds, more than the twin's every time.
	// Bounds of one and two seconds alone failed under a machine's load (a scan
	// of this tree took 3 s while other tests ran, 0.02 s alone), and so did
	// three scans of each, once.
	var s Scan
	held, free := time.Hour, time.Hour
	for n := 0; n < 3 || held-free >= time.Second && n < 12; n++ {
		var took time.Duration
		s, took = scan(root)
		held = min(held, took)
		_, took = scan(twin)
		free = min(free, took)
	}
	if !slices.Equal(paths(s.Files), []string{"acme/keep.md"}) || !slices.Equal(s.Unknown, []string{"acme/scratch/"}) {
		t.Errorf("files %v, unknown %v, problems %v", paths(s.Files), s.Unknown, s.Problems)
	}
	if held-free >= time.Second {
		t.Errorf("the scan took %v, %v more than its twin's with nothing held: it waited for a file another program holds", held, held-free)
	}
}

// A folder reached as a plain folder must still be one when listed: a
// junction where a folder was is unknown, never entered.
func TestScanEntersNoFolderThatBecameAJunction(t *testing.T) {
	t.Parallel()
	root, outside := t.TempDir(), t.TempDir()
	put(t, outside, "elsewhere.md", "outside\n")
	junction := filepath.Join(root, "sub")
	if out, err := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", junction, outside).CombinedOutput(); err != nil {
		t.Skipf("no junction made: %v %s", err, out)
	}
	w := walk{s: Scanner{Root: root, MaxSize: 1 << 20}, ctx: ctx}
	if err := w.folder("sub"); err != nil {
		t.Fatal(err)
	}
	if err := w.readPending(); err != nil {
		t.Fatal(err)
	}
	if len(w.out.Files) != 0 || !slices.Equal(w.out.Unknown, []string{"sub/"}) {
		t.Errorf("files %v, unknown %v", w.out.Files, w.out.Unknown)
	}
}

// Found by the review of the writer: a scan that took a file's last hash
// after asking the file itself (a deep scan) dropped its zone.
func TestScanKeepsTheZoneOfWhatItDoesNotRead(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	full := put(t, root, "setup.exe", "MZ")
	if err := os.WriteFile(full+":"+zoneStreamName, []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	age(t, root)
	first, err := Scanner{Root: root, MaxSize: 1 << 20}.Scan(ctx, Scan{})
	if err != nil || len(first.Files) != 1 || first.Files[0].Zone != 3 {
		t.Fatalf("first scan %+v, %v", first.Files, err)
	}
	for _, deep := range []bool{false, true} {
		s, err := Scanner{Root: root, MaxSize: 1 << 20, Deep: deep}.Scan(ctx, first)
		if err != nil || len(s.Read) != 0 || len(s.Files) != 1 || s.Files[0].Zone != 3 {
			t.Errorf("deep %v: %+v, read %v, %v", deep, s.Files, s.Read, err)
		}
	}
}
