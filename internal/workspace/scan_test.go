package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

func put(t *testing.T, root, path, content string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return full
}

// age makes every file below root an hour old, so that a scan's hash of it
// is trusted by the next.
func age(t *testing.T, root string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			err = os.Chtimes(p, old, old)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func paths(files []File) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

func held(s Scan) map[string]Reason {
	out := map[string]Reason{}
	for _, n := range s.Held {
		out[n.Path] = n.Why
	}
	return out
}

func problem(s Scan, path string) string {
	for _, n := range s.Problems {
		if n.Path == path {
			return n.Problem
		}
	}
	return ""
}

// accountedOnce checks that every file of last is in exactly one of the
// scan's Files, Held (at or below), Unknown (at or below) and Gone.
func accountedOnce(t *testing.T, last, s Scan) {
	t.Helper()
	under := func(p string, dirs []string) bool {
		for _, d := range dirs {
			if p == d || strings.HasPrefix(p, strings.TrimSuffix(d, "/")+"/") {
				return true
			}
		}
		return false
	}
	var heldPaths []string
	for _, n := range s.Held {
		heldPaths = append(heldPaths, n.Path)
	}
	for _, f := range last.Files {
		n := 0
		if slices.Contains(paths(s.Files), f.Path) {
			n++
		}
		if under(f.Path, heldPaths) {
			n++
		}
		if under(f.Path, s.Unknown) {
			n++
		}
		if slices.Contains(s.Gone, f.Path) {
			n++
		}
		if n != 1 {
			t.Errorf("%s is accounted for %d times: files %v, held %v, unknown %v, gone %v", f.Path, n, paths(s.Files), s.Held, s.Unknown, s.Gone)
		}
	}
}

func TestScanKeepsHoldsAndSays(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "acme/notes.md", "notes\n")
	put(t, root, "acme/data/report.csv", "a,b\n1,2\n")
	put(t, root, "acme/app/.git/HEAD", "ref: refs/heads/main\n")
	put(t, root, "acme/app/main.py", "print(1)\n")
	put(t, root, "acme/web/node_modules/x/index.js", "x\n")
	put(t, root, "acme/.env", "TOKEN=1\n")
	put(t, root, "acme/deploy.txt", "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n")
	put(t, root, "acme/big.bin", strings.Repeat("x", 101))
	put(t, root, "acme/a~1.md", "short-name shaped\n")
	put(t, root, "acme/~$open.docx", "lock\n")
	put(t, root, "acme/cache/CACHEDIR.TAG", "Signature: 8a477f597d28d172789f06886806bc55\n")
	put(t, root, "acme/cache/blob", "cached\n")
	put(t, root, "acme/scratch/.gitignore", "*\n")
	put(t, root, "acme/scratch/state.json", "{}\n")
	put(t, root, "acme/mirror/HEAD", "ref: refs/heads/main\n")
	put(t, root, "acme/mirror/objects/info/packs", "\n")
	put(t, root, "acme/mirror/refs/heads/main", "abc\n")
	s, err := Scanner{Root: root, MaxSize: 100}.Scan(ctx, Scan{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := paths(s.Files), []string{"acme/data/report.csv", "acme/notes.md"}; !slices.Equal(got, want) {
		t.Fatalf("files kept = %v, want %v", got, want)
	}
	if s.Files[1].Hash != sum("notes\n") || s.Files[1].Size != 6 || s.Files[1].ModTime == 0 {
		t.Errorf("notes.md = %+v", s.Files[1])
	}
	if !slices.Equal(s.Read, []string{"acme/data/report.csv", "acme/notes.md"}) {
		t.Errorf("read = %v, want both files, sorted", s.Read)
	}
	h := held(s)
	for path, why := range map[string]Reason{
		"acme/app":              Repository,
		"acme/web/node_modules": Derived,
		"acme/.env":             Secret,
		"acme/deploy.txt":       Secret, // by its content
		"acme/~$open.docx":      Litter,
		"acme/cache":            Derived,    // by its tag, read
		"acme/scratch":          Derived,    // by its .gitignore, read
		"acme/mirror":           Repository, // folders objects and refs, told from files
	} {
		if h[path] != why {
			t.Errorf("held %s = %v, want %v", path, h[path], why)
		}
	}
	// A file larger than kept is held by its size (design, step 9).
	if h["acme/big.bin"] != TooLarge || problem(s, "acme/big.bin") != "" {
		t.Errorf("big.bin: held %v, problem %q", h["acme/big.bin"], problem(s, "acme/big.bin"))
	}
	if p := problem(s, "acme/a~1.md"); !strings.Contains(p, "short 8.3") {
		t.Errorf("a~1.md: %q", p)
	}
	if len(s.Unknown) != 0 || len(s.Gone) != 0 {
		t.Errorf("unknown %v, gone %v", s.Unknown, s.Gone)
	}
	byPath := func(a, b Note) int { return strings.Compare(a.Path, b.Path) }
	if !slices.IsSortedFunc(s.Held, byPath) || !slices.IsSortedFunc(s.Problems, byPath) {
		t.Errorf("not sorted: held %v, problems %v", s.Held, s.Problems)
	}
	if time.Since(s.Started) > time.Minute || s.Started.IsZero() {
		t.Errorf("started %v", s.Started)
	}
}

// Found by the independent review: a root left out by a stray marker, or
// that cannot be listed, gave a scan of nothing, and every file would have
// been taken for deleted. It is an error.
func TestScanOfARootLeftOutIsAnError(t *testing.T) {
	t.Parallel()
	for name, marker := range map[string][2]string{
		"git init":   {".git/HEAD", "ref: refs/heads/main\n"},
		"a venv":     {"pyvenv.cfg", "home = x\n"},
		"a tool's *": {".gitignore", "*\n"},
	} {
		root := t.TempDir()
		put(t, root, "acme/notes.md", "notes\n")
		put(t, root, marker[0], marker[1])
		if s, err := (Scanner{Root: root, MaxSize: 1 << 20}).Scan(ctx, Scan{}); err == nil || !strings.Contains(err.Error(), "nothing below it") {
			t.Errorf("%s at the root: %v, files %v", name, err, s.Files)
		}
	}
}

func TestScanReadsOnlyWhatChanged(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "a.md", "one\n")
	put(t, root, "b.md", "two\n")
	age(t, root)
	sc := Scanner{Root: root, MaxSize: 1 << 20}
	first, err := sc.Scan(ctx, Scan{})
	if err != nil || len(first.Read) != 2 {
		t.Fatalf("first scan read %v, %v", first.Read, err)
	}
	second, err := sc.Scan(ctx, first)
	if err != nil || len(second.Read) != 0 || !slices.Equal(second.Files, first.Files) {
		t.Fatalf("second scan read %v and found %v, %v; want nothing read, the same files", second.Read, second.Files, err)
	}
	put(t, root, "b.md", "two, changed\n")
	third, err := sc.Scan(ctx, second)
	if err != nil || !slices.Equal(third.Read, []string{"b.md"}) || third.Files[1].Hash != sum("two, changed\n") {
		t.Fatalf("third scan read %v, found %v, %v; want b.md read again", third.Read, third.Files, err)
	}
	if third.Files[0].Hash != first.Files[0].Hash {
		t.Error("a.md's hash changed with nothing read")
	}
	accountedOnce(t, second, third)
}

// A file written twice within a tick keeps its time: one changed too close
// to the last scan is read again, whatever its time and size say.
func TestScanReadsAgainWhatChangedNearTheLastScan(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	full := put(t, root, "a.md", "one\n")
	when := time.Now().Add(-time.Minute)
	if err := os.Chtimes(full, when, when); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(full)
	if err != nil {
		t.Fatal(err)
	}
	sc := Scanner{Root: root, MaxSize: 1 << 20}
	// The last scan began a second after the file's time: within racy.
	last := Scan{Started: info.ModTime().Add(time.Second), Files: []File{{Path: "a.md", Size: 4, ModTime: info.ModTime().UnixNano(), Hash: "stale"}}}
	s, err := sc.Scan(ctx, last)
	if err != nil || !slices.Equal(s.Read, []string{"a.md"}) || s.Files[0].Hash != sum("one\n") {
		t.Fatalf("a file of a racy time: read %v, files %v, %v", s.Read, s.Files, err)
	}
	// Long enough after, the last scan's hash stands.
	last.Started = info.ModTime().Add(racy + time.Second)
	s, err = sc.Scan(ctx, last)
	if err != nil || len(s.Read) != 0 || s.Files[0].Hash != "stale" {
		t.Fatalf("a file older than racy: read %v, files %v, %v", s.Read, s.Files, err)
	}
	// A size that differs is read again, whatever the time.
	last.Files[0].Size = 5
	s, err = sc.Scan(ctx, last)
	if err != nil || !slices.Equal(s.Read, []string{"a.md"}) {
		t.Fatalf("a file of another size: read %v, %v", s.Read, err)
	}
	// And so is one whose time differs.
	last.Files[0].Size = 4
	last.Files[0].ModTime++
	s, err = sc.Scan(ctx, last)
	if err != nil || !slices.Equal(s.Read, []string{"a.md"}) {
		t.Fatalf("a file of another time: read %v, %v", s.Read, err)
	}
}

// Found by the independent review: a clock set back while a scan ran made a
// file written after it look older than the scan's start.
func TestStartedForAClockSetBack(t *testing.T) {
	t.Parallel()
	began := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		ended   time.Time
		elapsed time.Duration
		want    time.Time
	}{
		{began.Add(10 * time.Second), 10 * time.Second, began},                                 // as it should
		{began.Add(10*time.Second + 300*time.Millisecond), 10 * time.Second, began},            // a small drift
		{began.Add(10*time.Second - 300*time.Millisecond), 10 * time.Second, began},            // and back
		{began.Add(10 * time.Second).Add(time.Hour), 10 * time.Second, began},                  // set forward: safe
		{began.Add(10 * time.Second).Add(-time.Hour), 10 * time.Second, began.Add(-time.Hour)}, // set back an hour
		{began.Add(-5 * time.Second), 10 * time.Second, began.Add(-15 * time.Second)},
	} {
		if got := startedFor(began, c.ended, c.elapsed); !got.Equal(c.want) {
			t.Errorf("startedFor(ended %v, elapsed %v) = %v, want %v", c.ended, c.elapsed, got, c.want)
		}
	}
}

// A file that is not what it was when read is changing: it is not taken, and
// stands as it was.
func TestScanTakesNoFileChangingWhileRead(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "a.md", "one\n")
	info, err := os.Lstat(filepath.Join(root, "a.md"))
	if err != nil {
		t.Fatal(err)
	}
	w := walk{s: Scanner{Root: root, MaxSize: 1 << 20}, ctx: ctx}
	if _, err := w.hash("a.md", sized{info, 3}); err == nil || !strings.Contains(err.Error(), "changed while it was read") {
		t.Errorf("a file read shorter than it was: %v", err)
	}
	if _, err := w.hash("a.md", sized{info, 4}); err != nil {
		t.Errorf("a file as it was: %v", err)
	}
	if _, err := w.hash("a.md", timed{info, info.ModTime().Add(-time.Second)}); err == nil || !strings.Contains(err.Error(), "changed while it was read") {
		t.Errorf("a file whose time moved while read: %v", err)
	}
}

// sized is a FileInfo saying another size.
type sized struct {
	os.FileInfo
	size int64
}

func (s sized) Size() int64 { return s.size }

// timed is a FileInfo saying another time.
type timed struct {
	os.FileInfo
	at time.Time
}

func (t timed) ModTime() time.Time { return t.at }

// The whole of a file is hashed, not only the start Sniff reads.
func TestScanHashesTheWholeFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	big := strings.Repeat("0123456789abcdef", 4096) + "the end\n" // past sniffSize
	put(t, root, "big.txt", big)
	s, err := Scanner{Root: root, MaxSize: 1 << 20}.Scan(ctx, Scan{})
	if err != nil || len(s.Files) != 1 || s.Files[0].Hash != sum(big) {
		t.Fatalf("files %+v, %v; want the hash of all %d bytes", s.Files, err, len(big))
	}
}

// A file is taken as it is, not as its folder's listing says: changed since
// the folder was listed, it is read as it is now.
func TestScanTakesAFileAsItIs(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "a.md", "one\n")
	des, err := os.ReadDir(root)
	if err != nil || len(des) != 1 {
		t.Fatal(des, err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.md"), []byte("one, and more\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := walk{s: Scanner{Root: root, MaxSize: 1 << 20}, ctx: ctx}
	w.file("a.md", des[0])
	if err := w.readPending(); err != nil {
		t.Fatal(err)
	}
	if len(w.out.Files) != 1 || w.out.Files[0].Size != 14 || w.out.Files[0].Hash != sum("one, and more\n") || len(w.out.Unknown) != 0 {
		t.Errorf("files %+v, unknown %v", w.out.Files, w.out.Unknown)
	}
}

// A file gone is Gone; one still there but not kept now is Unknown, never
// Gone. Found by the independent review: a file grown past the largest kept
// size, or meeting another of a name one with it, dropped out of Files and
// would have been taken for deleted.
func TestScanTakesForGoneOnlyWhatIsGone(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "keep.md", "k\n")
	put(t, root, "deleted.md", "d\n")
	put(t, root, "grows.md", "g\n")
	put(t, root, "dir/one.md", "1\n")
	put(t, root, "dir/two.md", "2\n")
	put(t, root, "later-held/x.md", "x\n")
	put(t, root, "later-held/sub/y.md", "y\n")
	put(t, root, "becomes-secret.md", "plain\n")
	age(t, root)
	sc := Scanner{Root: root, MaxSize: 40}
	first, err := sc.Scan(ctx, Scan{})
	if err != nil || len(first.Files) != 8 {
		t.Fatalf("first: %v, %v", paths(first.Files), err)
	}
	if err := os.Remove(filepath.Join(root, "deleted.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "dir")); err != nil {
		t.Fatal(err)
	}
	put(t, root, "grows.md", strings.Repeat("g", 41))
	put(t, root, "later-held/pyvenv.cfg", "home = x\n")
	put(t, root, "becomes-secret.md", "-----BEGIN PRIVATE KEY-----\nx\n")
	second, err := sc.Scan(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(second.Gone, []string{"deleted.md", "dir/one.md", "dir/two.md"}) {
		t.Errorf("gone = %v", second.Gone)
	}
	// A file grown past the size kept is held by its size, never unknown for
	// ever: found by the independent review of step 9's design.
	if len(second.Unknown) != 0 || held(second)["grows.md"] != TooLarge {
		t.Errorf("unknown = %v, held %v", second.Unknown, second.Held)
	}
	if held(second)["later-held"] != Derived || held(second)["becomes-secret.md"] != Secret {
		t.Errorf("held = %v", second.Held)
	}
	accountedOnce(t, first, second)
}

// Names one file to Windows or macOS, by case or Unicode form, are all
// unknown: none pushes out the one kept before.
func TestScanSaysNamesOneFileElsewhere(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "café.md", "nfc\n")
	age(t, root)
	sc := Scanner{Root: root, MaxSize: 1 << 20}
	first, err := sc.Scan(ctx, Scan{})
	if err != nil || len(first.Files) != 1 {
		t.Fatalf("first: %v, %v", first.Files, err)
	}
	put(t, root, "café.md", "nfd\n")
	if entries, _ := os.ReadDir(root); len(entries) != 2 {
		t.Skip("this file system takes them for one file")
	}
	second, err := sc.Scan(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Files) != 0 || len(second.Unknown) != 2 || len(second.Gone) != 0 {
		t.Errorf("files %v, unknown %v, gone %v", second.Files, second.Unknown, second.Gone)
	}
	if !strings.Contains(problem(second, "café.md"), "Unicode form") {
		t.Errorf("problems %v", second.Problems)
	}
	accountedOnce(t, first, second)
}

func TestScanSaysNamesThatDifferOnlyInCase(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "Data.md", "upper\n")
	put(t, root, "data.md", "lower\n")
	put(t, root, "Dir/x.md", "x\n")
	put(t, root, "dir/y.md", "y\n")
	if entries, _ := os.ReadDir(root); len(entries) != 4 {
		t.Skip("this file system takes them for one file")
	}
	s, err := Scanner{Root: root, MaxSize: 1 << 20}.Scan(ctx, Scan{})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Files) != 0 || !slices.Equal(s.Unknown, []string{"Data.md", "Dir/", "data.md", "dir/"}) {
		t.Errorf("files %v, unknown %v", s.Files, s.Unknown)
	}
}

func TestScanNeverFollowsALink(t *testing.T) {
	t.Parallel()
	root, outside := t.TempDir(), t.TempDir()
	put(t, outside, "secret-elsewhere.md", "outside\n")
	put(t, root, "acme/notes.md", "notes\n")
	if err := os.Symlink(outside, filepath.Join(root, "acme", "link")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	s, err := Scanner{Root: root, MaxSize: 1 << 20}.Scan(ctx, Scan{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(paths(s.Files), []string{"acme/notes.md"}) {
		t.Errorf("files = %v: the link was followed", paths(s.Files))
	}
	if p := problem(s, "acme/link"); !strings.Contains(p, "never followed") {
		t.Errorf("the link: %q", p)
	}
}

func TestScanNeedsARootAndASize(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	file := put(t, root, "x.md", "x\n")
	for _, c := range []struct {
		s    Scanner
		want string
	}{
		{Scanner{Root: "relative", MaxSize: 1}, "absolute"},
		{Scanner{Root: root}, "largest"},
		{Scanner{Root: filepath.Join(root, "missing"), MaxSize: 1}, "workspace:"},
		{Scanner{Root: file, MaxSize: 1}, "not a folder"},
	} {
		if _, err := c.s.Scan(ctx, Scan{}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("Scan of %+v = %v, want an error saying %q", c.s, err, c.want)
		}
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := (Scanner{Root: root, MaxSize: 1}).Scan(done, Scan{}); err == nil {
		t.Error("a scan with its context done went on")
	}
}

// A scan stopped while reading returns its context's error, and nothing.
func TestScanStoppedWhileReading(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "a.md", "one\n")
	info, err := os.Lstat(filepath.Join(root, "a.md"))
	if err != nil {
		t.Fatal(err)
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	w := walk{s: Scanner{Root: root, MaxSize: 1 << 20}, ctx: done, pending: []pending{{File{Path: "a.md"}, info}}}
	if err := w.readPending(); err == nil || len(w.out.Files) != 0 {
		t.Errorf("readPending with its context done = %v, files %v", err, w.out.Files)
	}
}

func TestScanRulesFromTheIgnoreFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "acme/temp/run.log", "x\n")
	put(t, root, "acme/keep.md", "k\n")
	rules, _ := ParseRules([]byte("temp/\n"))
	s, err := Scanner{Root: root, Rules: rules, MaxSize: 1 << 20}.Scan(ctx, Scan{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(paths(s.Files), []string{"acme/keep.md"}) || held(s)["acme/temp"] != Ignored {
		t.Errorf("files %v, held %v", paths(s.Files), s.Held)
	}
}

func TestScanSaysWhatCannotBeReadAsUnknown(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("on Windows a file held by another program: see scan_windows_test.go")
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	root := t.TempDir()
	put(t, root, "ok.md", "ok\n")
	full := put(t, root, "closed.md", "closed\n")
	dir := filepath.Join(root, "shut")
	put(t, root, "shut/x.md", "x\n")
	age(t, root)
	first, err := Scanner{Root: root, MaxSize: 1 << 20}.Scan(ctx, Scan{})
	if err != nil || len(first.Files) != 3 {
		t.Fatalf("first: %v, %v", paths(first.Files), err)
	}
	if err := os.Chmod(full, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700); _ = os.Chmod(full, 0o600) })
	// The scan given holds closed.md as of an hour ago: it is read again only
	// because it is not trusted; make it so by its time.
	first.Started = time.Time{}
	s, err := Scanner{Root: root, MaxSize: 1 << 20}.Scan(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(paths(s.Files), []string{"ok.md"}) || !slices.Equal(s.Unknown, []string{"closed.md", "shut/"}) || len(s.Gone) != 0 {
		t.Errorf("files %v, unknown %v, gone %v", paths(s.Files), s.Unknown, s.Gone)
	}
	accountedOnce(t, first, s)
	// A root that cannot be listed is an error, never a scan of nothing.
	if _, err := (Scanner{Root: dir, MaxSize: 1 << 20}).Scan(ctx, Scan{}); err == nil || !strings.Contains(err.Error(), "cannot be listed") {
		t.Errorf("a root that cannot be listed: %v", err)
	}
}

// What a scan returns is sorted by path, though its walk meets "a/b.md"
// before "a.md", and the scan given may list its files in any order.
func TestScanSortsWhatItSays(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "a.md", "1\n")
	put(t, root, "a/b.md", "2\n")
	put(t, root, "a.big", strings.Repeat("x", 20))
	put(t, root, "a/c.big", strings.Repeat("x", 20))
	sc := Scanner{Root: root, MaxSize: 10}
	s, err := sc.Scan(ctx, Scan{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.Read, []string{"a.md", "a/b.md"}) || !slices.Equal(paths(s.Files), []string{"a.md", "a/b.md"}) {
		t.Errorf("read %v, files %v", s.Read, paths(s.Files))
	}
	if len(s.Held) != 2 || s.Held[0].Path != "a.big" || s.Held[1].Path != "a/c.big" {
		t.Errorf("held %v", s.Held)
	}
	last := Scan{Files: []File{{Path: "z.md"}, {Path: "m.md"}, {Path: "a/x.md"}, {Path: "a.x"}}}
	s, err = sc.Scan(ctx, last)
	if err != nil || !slices.Equal(s.Gone, []string{"a.x", "a/x.md", "m.md", "z.md"}) {
		t.Errorf("gone %v, %v", s.Gone, err)
	}
}

// A folder replaced by another between its first look and its listing is
// unknown: its identity is taken at the first look. (Found by the second
// review of the writer: on Windows os.Lstat took it when compared, by its
// path, after the listing, and the two always agreed.)
func TestScanSaysAFolderReplacedWhileListed(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "sub/in.md", "in\n")
	w := walk{s: Scanner{Root: root, MaxSize: 1 << 20}, ctx: ctx}
	w.listing = func(dir string) {
		if dir != "sub" {
			return
		}
		if err := os.Rename(filepath.Join(root, "sub"), filepath.Join(root, "moved")); err != nil {
			t.Fatal(err)
		}
		put(t, root, "sub/other.md", "other\n")
	}
	if err := w.folder("sub"); err != nil {
		t.Fatal(err)
	}
	if err := w.readPending(); err != nil {
		t.Fatal(err)
	}
	if len(w.out.Files) != 0 || !slices.Equal(w.out.Unknown, []string{"sub/"}) {
		t.Errorf("files %v, unknown %v", paths(w.out.Files), w.out.Unknown)
	}
}
