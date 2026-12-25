package workspace

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

func writer(t *testing.T, root string) *Writer {
	t.Helper()
	w, err := NewWriter(root, Rules{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return w
}

func data(s string) io.Reader { return strings.NewReader(s) }

// content returns the content of the file at path below root, "" for none.
func content(t *testing.T, root, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// tree returns every name below root, folders with a final "/", sorted.
func tree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			rel += "/"
		}
		out = append(out, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func TestWriteMakesTheWayAndLeavesNothingElse(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w := writer(t, root)
	got, err := w.Write(Put{Path: "a/b/c.md", Data: data("hello\n")})
	if err != nil || got.Path != "a/b/c.md" {
		t.Fatalf("Write = %q, %v", got.Path, err)
	}
	if content(t, root, "a/b/c.md") != "hello\n" {
		t.Errorf("content %q", content(t, root, "a/b/c.md"))
	}
	if want := []string{"a/", "a/b/", "a/b/c.md"}; !slices.Equal(tree(t, root), want) {
		t.Errorf("tree %v, want %v", tree(t, root), want)
	}
	got, err = w.Write(Put{Path: "a/b/c.md", Data: data("again\n"), Expect: sum("hello\n")})
	if err != nil || got.Path != "a/b/c.md" || content(t, root, "a/b/c.md") != "again\n" {
		t.Fatalf("overwriting = %q, %v, %q", got.Path, err, content(t, root, "a/b/c.md"))
	}
	if want := []string{"a/", "a/b/", "a/b/c.md"}; !slices.Equal(tree(t, root), want) {
		t.Errorf("tree %v, want %v", tree(t, root), want)
	}
	if _, err := w.Write(Put{Path: "empty.txt", Data: data("")}); err != nil || content(t, root, "empty.txt") != "" {
		t.Errorf("an empty file: %v", err)
	}
	if info, err := os.Stat(filepath.Join(root, "empty.txt")); err != nil || info.Size() != 0 {
		t.Errorf("an empty file is there: %v", err)
	}
}

// A machine writes into the folders and file it has, under the names its
// disk gives them, whatever case or Unicode form another machine's record
// names them by.
func TestWriteTakesTheNamesOnDisk(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cafe := norm.NFD.String("Café")
	put(t, root, "Docs/"+cafe+"/Notes.MD", "old\n")
	w := writer(t, root)
	got, err := w.Write(Put{Path: "docs/" + norm.NFC.String("café") + "/notes.md", Data: data("new\n"), Expect: sum("old\n")})
	if err != nil || got.Path != "Docs/"+cafe+"/Notes.MD" {
		t.Fatalf("Write = %q, %v", got.Path, err)
	}
	if want := []string{"Docs/", "Docs/" + cafe + "/", "Docs/" + cafe + "/Notes.MD"}; !slices.Equal(tree(t, root), want) {
		t.Errorf("tree %q, want %q", tree(t, root), want)
	}
	if content(t, root, got.Path) != "new\n" {
		t.Errorf("content %q", content(t, root, got.Path))
	}
	// A new file in a folder the disk names otherwise.
	got, err = w.Write(Put{Path: "DOCS/new.md", Data: data("n\n")})
	if err != nil || got.Path != "Docs/new.md" {
		t.Errorf("Write = %q, %v", got.Path, err)
	}
}

// Found writing it: names a disk holds as two, that are one by their fold,
// cannot be told apart, so neither is written.
func TestWriteRefusesNamesItCannotTellApart(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "A.md", "upper\n")
	if _, err := os.Stat(filepath.Join(root, "a.md")); err == nil {
		t.Skip("this file system takes them for one file")
	}
	put(t, root, "a.md", "lower\n")
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "a.md", Data: data("x"), Expect: sum("lower\n")}); !errors.Is(err, ErrRefused) {
		t.Errorf("Write = %v, want ErrRefused", err)
	}
	if content(t, root, "A.md") != "upper\n" || content(t, root, "a.md") != "lower\n" {
		t.Error("a file was changed")
	}
}

// A file is replaced or removed only while it holds what this machine
// expects: a change made here since is never lost.
func TestWriteOnlyOverWhatItExpects(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "a.md", "mine\n")
	w := writer(t, root)
	for _, tc := range []struct{ name, path, expect string }{
		{"another content", "a.md", sum("theirs\n")},
		{"one where none was expected", "a.md", Absent},
		{"none where one was expected", "gone.md", sum("x\n")},
	} {
		// A file there where none was expected, or none where one was, is
		// seen before the content is fetched.
		in := data("new\n")
		if tc.expect == Absent || tc.path == "gone.md" {
			in = untouched{t}
		}
		got, err := w.Write(Put{Path: tc.path, Data: in, Expect: tc.expect})
		if !errors.Is(err, ErrChanged) || got.Path != "" {
			t.Errorf("%s: Write = %q, %v, want ErrChanged", tc.name, got.Path, err)
		}
	}
	if content(t, root, "a.md") != "mine\n" {
		t.Errorf("content %q", content(t, root, "a.md"))
	}
	if want := []string{"a.md"}; !slices.Equal(tree(t, root), want) {
		t.Errorf("tree %v, want %v", tree(t, root), want)
	}
}

// changing is content that, while it is read, does something to the disk:
// a program writing the file meanwhile.
type changing struct {
	io.Reader
	then func()
}

func (c *changing) Read(p []byte) (int, error) {
	if c.then != nil {
		c.then()
		c.then = nil
	}
	return c.Reader.Read(p)
}

// The file is checked again, by its content, after the slow writing: one
// changed meanwhile is left as it is, and so is one made meanwhile.
func TestWriteChecksAgainJustBefore(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	full := put(t, root, "a.md", "mine\n")
	w := writer(t, root)
	same := func() {
		// The same size and time: only the content tells.
		info, err := os.Stat(full)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("MINE\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(full, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
	}
	_, err := w.Write(Put{Path: "a.md", Data: &changing{data("new\n"), same}, Expect: sum("mine\n")})
	if !errors.Is(err, ErrChanged) || content(t, root, "a.md") != "MINE\n" {
		t.Errorf("Write = %v, content %q", err, content(t, root, "a.md"))
	}
	made := func() { put(t, root, "b.md", "made here\n") }
	_, err = w.Write(Put{Path: "b.md", Data: &changing{data("new\n"), made}})
	if !errors.Is(err, ErrChanged) || content(t, root, "b.md") != "made here\n" {
		t.Errorf("Write = %v, content %q", err, content(t, root, "b.md"))
	}
	removed := func() {
		if err := os.Remove(full); err != nil {
			t.Fatal(err)
		}
	}
	_, err = w.Write(Put{Path: "a.md", Data: &changing{data("new\n"), removed}, Expect: sum("MINE\n")})
	if !errors.Is(err, ErrChanged) || content(t, root, "a.md") != "" {
		t.Errorf("Write = %v, content %q", err, content(t, root, "a.md"))
	}
	if want := []string{"b.md"}; !slices.Equal(tree(t, root), want) {
		t.Errorf("tree %v, want %v", tree(t, root), want)
	}
}

// A new file is put in place by a hard link, which no file system lets
// replace a name: one made between the last look and the link stays.
func TestWriteCreatesWithoutReplacing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w := writer(t, root)
	folder, err := w.open("", "a.md")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = folder.Close() }()
	temp, _, err := w.temp(folder, Put{Path: "a.md", Data: data("new\n")}, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(temp, atomicfile.TempPrefix) || (Rules{}).File(temp) != Litter {
		t.Errorf("the temp %s is not the engine's own litter", temp)
	}
	put(t, root, "a.md", "made here\n")
	if err := w.create(folder, temp, "a.md", "a.md"); !errors.Is(err, ErrChanged) {
		t.Errorf("create = %v, want ErrChanged", err)
	}
	if content(t, root, "a.md") != "made here\n" {
		t.Errorf("content %q", content(t, root, "a.md"))
	}
	if err := w.create(folder, temp, "b.md", "b.md"); err != nil || content(t, root, "b.md") != "new\n" {
		t.Errorf("create = %v, content %q", err, content(t, root, "b.md"))
	}
}

// failing is content that cannot be read to its end.
type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, errors.New("the content broke off") }

func TestWriteOfContentThatBreaksOffLeavesNothing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "a.md", "mine\n")
	w := writer(t, root)
	for _, p := range []Put{
		{Path: "a.md", Data: io.MultiReader(data("half"), failing{}), Expect: sum("mine\n")},
		{Path: "b.md", Data: failing{}},
	} {
		if _, err := w.Write(p); err == nil || !strings.Contains(err.Error(), "broke off") {
			t.Errorf("Write(%s) = %v", p.Path, err)
		}
	}
	if content(t, root, "a.md") != "mine\n" {
		t.Errorf("content %q", content(t, root, "a.md"))
	}
	if want := []string{"a.md"}; !slices.Equal(tree(t, root), want) {
		t.Errorf("tree %v, want %v", tree(t, root), want)
	}
}

func TestWriteRefusesWhatThisMachineLeavesOut(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "venv/pyvenv.cfg", "home = x\n")
	put(t, root, "repo/.git/HEAD", "ref: refs/heads/main\n")
	put(t, root, "folder.md/x", "a folder where a file would go\n")
	put(t, root, "file.md", "a file where a folder would go\n")
	put(t, root, "cache/CACHEDIR.TAG", "Signature: 8a477f597d28d172789f06886806bc55\n")
	put(t, root, "mirror/HEAD", "ref: refs/heads/main\n")
	put(t, root, "mirror/objects/info/packs", "\n")
	put(t, root, "mirror/refs/heads/main", "0000000000000000000000000000000000000000\n")
	rules, errs := ParseRules([]byte("private/\n"))
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	w, err := NewWriter(root, rules)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	for _, p := range []string{
		"node_modules/x.js", // a derived folder by its name
		"venv/lib/x.py",     // by its marker
		"repo/x.md",         // a repository
		".env",              // a secret by its name
		"x.tmp",             // litter
		"private/x.md",      // the ignore file's
		"a/../b.md",         // no path
		"CON.txt",           // a device
		"folder.md",         // a folder in the way
		"file.md/x.md",      // a file in the way
		"cache/x.bin",       // a cache by its marker's content
		"mirror/x.md",       // a bare repository by its folders
		"work/notes/.git",   // a file named as a repository's folder (16a, W1)
		"work/notes/.GIT",   // in any case
		"work/.hg",          // or another kind's
		".svn",              // at the root too
	} {
		if _, err := w.Write(Put{Path: p, Data: data("x")}); !errors.Is(err, ErrRefused) {
			t.Errorf("Write(%s) = %v, want ErrRefused", p, err)
		}
	}
	for _, p := range []string{"node_modules/", "venv/lib/", "private/", "b.md", "x.tmp", ".env", "work/", ".svn"} {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p))); err == nil {
			t.Errorf("%s was made", p)
		}
	}
	// A root this machine leaves out takes nothing.
	repo := t.TempDir()
	put(t, repo, ".git/HEAD", "ref: refs/heads/main\n")
	w2 := writer(t, repo)
	if _, err := w2.Write(Put{Path: "x.md", Data: data("x")}); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "the root") {
		t.Errorf("Write in a repository = %v", err)
	}
}

func TestWriteNeverFollowsALink(t *testing.T) {
	t.Parallel()
	root, outside := t.TempDir(), t.TempDir()
	put(t, outside, "x.md", "outside\n")
	if err := os.Symlink(outside, filepath.Join(root, "sub")); err != nil {
		t.Skipf("no symbolic link made: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "x.md"), filepath.Join(root, "x.md")); err != nil {
		t.Fatal(err)
	}
	w := writer(t, root)
	for _, p := range []Put{
		{Path: "sub/x.md", Data: data("in"), Expect: sum("outside\n")},
		{Path: "sub/new.md", Data: data("in")},
		{Path: "x.md", Data: data("in"), Expect: sum("outside\n")},
	} {
		if _, err := w.Write(p); !errors.Is(err, ErrRefused) {
			t.Errorf("Write(%s) = %v, want ErrRefused", p.Path, err)
		}
	}
	if err := w.Remove("sub/x.md", sum("outside\n")); !errors.Is(err, ErrRefused) {
		t.Errorf("Remove through a link = %v, want ErrRefused", err)
	}
	if err := w.Remove("x.md", sum("outside\n")); !errors.Is(err, ErrRefused) {
		t.Errorf("Remove of a link = %v, want ErrRefused", err)
	}
	if want := []string{"x.md"}; !slices.Equal(tree(t, outside), want) || content(t, outside, "x.md") != "outside\n" {
		t.Errorf("outside: %v, %q", tree(t, outside), content(t, outside, "x.md"))
	}
}

// A folder swapped for a link while the content is written is found by the
// check just before the replacement; and os.Root would refuse the way out.
// Windows lets no folder above the one written be renamed meanwhile (its
// handle is open), so there the last one is swapped.
func TestWriteNoticesAFolderSwappedForALink(t *testing.T) {
	t.Parallel()
	root, outside := t.TempDir(), t.TempDir()
	put(t, root, "sub/deep/x.md", "inside\n")
	put(t, outside, "deep/x.md", "inside\n")
	probe := filepath.Join(t.TempDir(), "probe")
	if err := os.Symlink(outside, probe); err != nil {
		t.Skipf("no symbolic link made: %v", err)
	}
	w := writer(t, root)
	swap := func() {
		swapped, target := "sub", outside
		if runtime.GOOS == "windows" {
			swapped, target = "sub/deep", filepath.Join(outside, "deep")
		}
		full := filepath.Join(root, filepath.FromSlash(swapped))
		if err := os.Rename(full, filepath.Join(root, "moved")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, full); err != nil {
			t.Fatal(err)
		}
	}
	w.checking = swap
	_, err := w.Write(Put{Path: "sub/deep/x.md", Data: data("new\n"), Expect: sum("inside\n")})
	if !errors.Is(err, ErrRefused) {
		t.Errorf("Write = %v, want ErrRefused", err)
	}
	if want := []string{"deep/", "deep/x.md"}; !slices.Equal(tree(t, outside), want) || content(t, outside, "deep/x.md") != "inside\n" {
		t.Errorf("outside: %v, %q", tree(t, outside), content(t, outside, "deep/x.md"))
	}
}

// A folder the writer listed as one, and that became a link since, is
// refused by asking the disk, not the listing.
func TestWriteAsksTheDiskNotItsListing(t *testing.T) {
	t.Parallel()
	root, outside := t.TempDir(), t.TempDir()
	probe := filepath.Join(t.TempDir(), "probe")
	if err := os.Symlink(outside, probe); err != nil {
		t.Skipf("no symbolic link made: %v", err)
	}
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "sub/a.md", Data: data("a\n")}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "sub"), filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "sub")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(Put{Path: "sub/b.md", Data: data("b\n")}); !errors.Is(err, ErrRefused) {
		t.Errorf("Write = %v, want ErrRefused", err)
	}
	if got := tree(t, outside); len(got) != 0 {
		t.Errorf("outside: %v", got)
	}
}

func TestWriteKeepsTheModeOfWhatItReplaces(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps no mode but read-only")
	}
	root := t.TempDir()
	full := put(t, root, "run.sh", "#!/bin/sh\n")
	if err := os.Chmod(full, 0o750); err != nil {
		t.Fatal(err)
	}
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "run.sh", Data: data("#!/bin/sh\necho\n"), Expect: sum("#!/bin/sh\n")}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(full); err != nil || info.Mode().Perm() != 0o750 {
		t.Errorf("mode %v, %v", info.Mode(), err)
	}
	// Found by the review: the umask cut the mode of what was replaced.
	shared := put(t, root, "shared.md", "x\n")
	if err := os.Chmod(shared, 0o664); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(Put{Path: "shared.md", Data: data("y\n"), Expect: sum("x\n")}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(shared); err != nil || info.Mode().Perm() != 0o664 {
		t.Errorf("mode %v, %v", info.Mode(), err)
	}
	if _, err := w.Write(Put{Path: "new.md", Data: data("x")}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(root, "new.md")); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Errorf("a new file is the owner's only: %v, %v", info.Mode(), err)
	}
}

func TestWriteNeedsContentAZoneAndARoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w := writer(t, root)
	for _, p := range []Put{
		{Path: "a.md"},
		{Path: "a.md", Data: data("x"), Zone: 5},
		{Path: "a.md", Data: data("x"), Zone: -1},
	} {
		if _, err := w.Write(p); err == nil {
			t.Errorf("Write(%+v) took it", p)
		}
	}
	if _, err := NewWriter("relative", Rules{}); err == nil {
		t.Error("a relative root was taken")
	}
	if _, err := NewWriter(filepath.Join(root, "none"), Rules{}); err == nil {
		t.Error("a root that is not there was taken")
	}
	file := put(t, root, "f.md", "x")
	if _, err := NewWriter(file, Rules{}); err == nil {
		t.Error("a file was taken for a root")
	}
}

func TestRemoveOnlyWhatItExpectsAndEmptiedFolders(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "a/b/c.md", "c\n")
	put(t, root, "a/keep.md", "keep\n")
	put(t, root, "d/e.md", "e\n")
	put(t, root, "x.md", "x\n")
	w := writer(t, root)
	if err := w.Remove("a/b/c.md", sum("other\n")); !errors.Is(err, ErrChanged) || content(t, root, "a/b/c.md") != "c\n" {
		t.Errorf("Remove of another content = %v", err)
	}
	for _, p := range []string{"a/b/c.md", "gone.md"} {
		if err := w.Remove(p, Absent); err == nil || !strings.Contains(err.Error(), "needs the hash") {
			t.Errorf("Remove(%s) with no hash = %v", p, err)
		}
	}
	if err := w.Remove("A/B/C.md", sum("c\n")); err != nil {
		t.Fatal(err)
	}
	if err := w.Remove("d/e.md", sum("e\n")); err != nil {
		t.Fatal(err)
	}
	if err := w.Remove("x.md", sum("x\n")); err != nil {
		t.Fatal(err)
	}
	if want := []string{"a/", "a/keep.md"}; !slices.Equal(tree(t, root), want) {
		t.Errorf("tree %v, want %v", tree(t, root), want)
	}
	for _, p := range []string{"x.md", "gone/x.md", "a/b/c.md"} {
		if err := w.Remove(p, sum("x\n")); err != nil {
			t.Errorf("Remove of what is gone (%s) = %v", p, err)
		}
	}
	if _, err := os.Stat(root); err != nil {
		t.Errorf("the root went: %v", err)
	}
	if err := w.Remove("a", sum("keep\n")); !errors.Is(err, ErrRefused) {
		t.Errorf("Remove of a folder = %v, want ErrRefused", err)
	}
}

func TestParseZone(t *testing.T) {
	t.Parallel()
	utf16 := []byte{0xff, 0xfe}
	for _, r := range "[ZoneTransfer]\r\nZoneId=4\r\n" {
		utf16 = append(utf16, byte(r), 0)
	}
	for _, tc := range []struct {
		stream string
		want   int
	}{
		{"[ZoneTransfer]\r\nZoneId=3\r\nHostUrl=https://example.com/a.exe\r\n", 3},
		{"[ZoneTransfer]\nZoneId=2\n", 2},
		{"[ZoneTransfer]\r\n zoneid = 1 \r\n", 1},
		{"[ZoneTransfer]\r\nZoneId=0\r\n", 0},
		{"[ZoneTransfer]\r\nZoneId=9\r\n", 3},
		{"[ZoneTransfer]\r\nZoneId=-1\r\n", 3},
		{"[ZoneTransfer]\r\nZoneId=x\r\n", 3},
		{"[ZoneTransfer]\r\n", 3},
		{"", 3},
		{"\xef\xbb\xbf[ZoneTransfer]\r\nZoneId=4\r\n", 4},
		{string(utf16), 4},
		{string(utf16[:len(utf16)-1]), 3},
	} {
		if got := parseZone([]byte(tc.stream)); got != tc.want {
			t.Errorf("parseZone(%q) = %d, want %d", tc.stream, got, tc.want)
		}
	}
	for zone := zoneNone; zone <= zoneRestricted; zone++ {
		if got := parseZone(zoneStream(zone)); got != zone {
			t.Errorf("zone %d written reads %d", zone, got)
		}
	}
}

// The writer keeps the listings it read true to what it writes and removes,
// rather than list a folder again after each write (40 ms for a folder of
// 20,000 files, measured).
func TestWriteKeepsItsListingsTrue(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w := writer(t, root)
	if got, err := w.Write(Put{Path: "Docs/a.md", Data: data("1\n")}); err != nil || got.Path != "Docs/a.md" {
		t.Fatalf("Write = %q, %v", got.Path, err)
	}
	if got, err := w.Write(Put{Path: "DOCS/A.MD", Data: data("2\n"), Expect: sum("1\n")}); err != nil || got.Path != "Docs/a.md" {
		t.Errorf("Write of the file just written = %q, %v", got.Path, err)
	}
	if err := w.Remove("docs/a.md", sum("2\n")); err != nil {
		t.Fatal(err)
	}
	if got, err := w.Write(Put{Path: "docs/b.md", Data: data("3\n")}); err != nil || got.Path != "docs/b.md" {
		t.Errorf("Write into the folder just removed = %q, %v", got.Path, err)
	}
	if got, err := w.Write(Put{Path: "docs/b.md", Data: data("4\n"), Expect: sum("3\n")}); err != nil || got.Path != "docs/b.md" {
		t.Errorf("Write over it = %q, %v", got.Path, err)
	}
	if err := w.Remove("docs/b.md", sum("4\n")); err != nil {
		t.Fatal(err)
	}
	if got, err := w.Write(Put{Path: "docs/b.md", Data: data("5\n")}); err != nil || got.Path != "docs/b.md" {
		t.Errorf("Write of the file just removed = %q, %v", got.Path, err)
	}
	if want := []string{"docs/", "docs/b.md"}; !slices.Equal(tree(t, root), want) {
		t.Errorf("tree %v, want %v", tree(t, root), want)
	}
	// In a folder that stays, a name removed is free for the record's own.
	if _, err := w.Write(Put{Path: "docs/A.md", Data: data("6\n")}); err != nil {
		t.Fatal(err)
	}
	if err := w.Remove("docs/a.md", sum("6\n")); err != nil {
		t.Fatal(err)
	}
	if got, err := w.Write(Put{Path: "docs/a.md", Data: data("7\n")}); err != nil || got.Path != "docs/a.md" {
		t.Errorf("Write of a name just removed = %q, %v", got.Path, err)
	}
}

// A folder the writer removed, and makes again, is listed again: what it
// held before, as the writer last listed it, is no guide.
func TestWriteListsAgainAFolderMadeAgain(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "d/a.md", "a\n")
	put(t, root, "d/B.md", "b\n")
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "d/a.md", Data: data("a2\n"), Expect: sum("a\n")}); err != nil {
		t.Fatal(err)
	}
	// Another program takes B.md away; the writer's listing still has it.
	if err := os.Remove(filepath.Join(root, "d", "B.md")); err != nil {
		t.Fatal(err)
	}
	if err := w.Remove("d/a.md", sum("a2\n")); err != nil {
		t.Fatal(err)
	}
	if got := tree(t, root); len(got) != 0 {
		t.Fatalf("tree %v", got)
	}
	if got, err := w.Write(Put{Path: "d/b.md", Data: data("new\n")}); err != nil || got.Path != "d/b.md" {
		t.Errorf("Write = %q, %v, want d/b.md", got.Path, err)
	}
}

// untouched is content that must not be read.
type untouched struct{ t *testing.T }

func (u untouched) Read([]byte) (int, error) {
	u.t.Error("the content was read")
	return 0, io.EOF
}

// Found by the review: a write that failed left the folders it made. A file
// that is to be replaced needs its folders there; only a new one makes them,
// and a failure takes them away.
func TestWriteLeavesNoFoldersWhenItFails(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "a/keep.md", "keep\n")
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "a/b/c/x.md", Data: untouched{t}, Expect: sum("y\n")}); !errors.Is(err, ErrChanged) {
		t.Errorf("Write over a file whose folders are gone = %v, want ErrChanged", err)
	}
	if _, err := w.Write(Put{Path: "a/b/c/x.md", Data: failing{}}); err == nil {
		t.Error("Write of content that broke off took it")
	}
	if want := []string{"a/", "a/keep.md"}; !slices.Equal(tree(t, root), want) {
		t.Errorf("tree %v, want %v", tree(t, root), want)
	}
	if got, err := w.Write(Put{Path: "a/b/c/x.md", Data: data("x\n")}); err != nil || got.Path != "a/b/c/x.md" {
		t.Errorf("Write = %q, %v", got.Path, err)
	}
}

// Found by the review: a folder renamed in case after the writer listed it
// made a file still there look gone, and its removal say it was done.
func TestRemoveTellsGoneAfresh(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "Docs/x.md", Data: data("x\n")}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "Docs"), filepath.Join(root, "docs")); err != nil {
		t.Fatal(err)
	}
	// A file system that folds case (Windows, macOS by default) takes the
	// old name for the new; the name the writer gives back is one by its
	// fold, and the next cycle's listing has the new. (Found by CI on
	// macOS: it was allowed on Windows only.)
	_, serr := os.Stat(filepath.Join(root, "DOCS"))
	folds := serr == nil
	if got, err := w.Write(Put{Path: "docs/y.md", Data: data("y\n")}); err != nil || Fold(got.Path) != Fold("docs/y.md") ||
		!folds && got.Path != "docs/y.md" {
		t.Errorf("Write into the renamed folder = %q, %v", got.Path, err)
	}
	if err := w.Remove("docs/y.md", sum("y\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "docs")); err != nil {
		t.Fatalf("a folder still holding x.md went: %v", err)
	}
	// The file itself renamed in case after it was listed.
	if err := os.Rename(filepath.Join(root, "docs", "x.md"), filepath.Join(root, "docs", "X.md")); err != nil {
		t.Fatal(err)
	}
	if err := w.Remove("docs/x.md", sum("x\n")); err != nil {
		t.Fatal(err)
	}
	if got := tree(t, root); len(got) != 0 {
		t.Errorf("tree %v", got)
	}
}

// Found by the review: on Windows a read-only file could never be replaced
// and failed every cycle, while a removal took it. Its owner made it so:
// neither is done.
func TestWriteLeavesAReadOnlyFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	full := put(t, root, "locked.md", "mine\n")
	if err := os.Chmod(full, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(full, 0o600) })
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "locked.md", Data: data("new\n"), Expect: sum("mine\n")}); !errors.Is(err, ErrRefused) {
		t.Errorf("Write = %v, want ErrRefused", err)
	}
	if err := w.Remove("locked.md", sum("mine\n")); !errors.Is(err, ErrRefused) {
		t.Errorf("Remove = %v, want ErrRefused", err)
	}
	if want := []string{"locked.md"}; !slices.Equal(tree(t, root), want) || content(t, root, "locked.md") != "mine\n" {
		t.Errorf("tree %v, content %q", tree(t, root), content(t, root, "locked.md"))
	}
}

// Found by the review: the last check read the file while other programs
// could write it, and a write made meanwhile was lost. On Windows none can
// open it for writing then; elsewhere its size and time tell the change.
func TestWriteKeepsWritersOutWhileItChecks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	full := put(t, root, "a.md", "mine\n")
	w := writer(t, root)
	w.hashed = func() {
		f, err := os.OpenFile(full, os.O_WRONLY|os.O_APPEND, 0)
		if runtime.GOOS == "windows" {
			if err == nil {
				_ = f.Close()
				t.Error("another program could open the file for writing while it was checked")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString("more\n")
		_ = f.Close()
	}
	_, err := w.Write(Put{Path: "a.md", Data: data("new\n"), Expect: sum("mine\n")})
	if runtime.GOOS == "windows" {
		if err != nil || content(t, root, "a.md") != "new\n" {
			t.Errorf("Write = %v, content %q", err, content(t, root, "a.md"))
		}
		return
	}
	if !errors.Is(err, ErrChanged) || content(t, root, "a.md") != "mine\nmore\n" {
		t.Errorf("Write = %v, content %q", err, content(t, root, "a.md"))
	}
}

// A program that puts another file in the place of the one checked, by a
// rename of its own, or removes it, after the check: the name no longer
// names the file checked, and nothing is replaced or removed. (On Windows
// only a rename with POSIX semantics, as os.Root's, gets through while the
// file is checked: a classic one is refused, measured.)
func TestWriteNoticesAFileReplacedAfterItsCheck(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"replaced", "removed"} {
		for _, removing := range []bool{false, true} {
			root := t.TempDir()
			full := put(t, root, "a.md", "mine\n")
			w := writer(t, root)
			w.hashed = func() {
				if how == "removed" {
					if err := os.Remove(full); err != nil {
						t.Fatal(err)
					}
					return
				}
				// Of the same size and time: only its identity tells.
				other := put(t, root, "other.tmp", "MINE\n")
				info, err := os.Stat(full)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(other, info.ModTime(), info.ModTime()); err != nil {
					t.Fatal(err)
				}
				r, err := os.OpenRoot(root)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = r.Close() }()
				if err := r.Rename("other.tmp", "a.md"); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			if removing {
				err = w.Remove("a.md", sum("mine\n"))
			} else {
				_, err = w.Write(Put{Path: "a.md", Data: data("new\n"), Expect: sum("mine\n")})
			}
			want := map[string]string{"replaced": "MINE\n", "removed": ""}[how]
			if !errors.Is(err, ErrChanged) || content(t, root, "a.md") != want {
				t.Errorf("%s, removing %v: %v, content %q", how, removing, err, content(t, root, "a.md"))
			}
		}
	}
}

// A folder renamed while the content is written, and a new one made under
// its name: the path names another folder than the one written in, and
// nothing is written in either.
func TestWriteNoticesItsFolderReplaced(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "sub/x.md", "inside\n")
	w := writer(t, root)
	w.checking = func() {
		if err := os.Rename(filepath.Join(root, "sub"), filepath.Join(root, "moved")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(root, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.Write(Put{Path: "sub/x.md", Data: data("new\n"), Expect: sum("inside\n")}); !errors.Is(err, ErrChanged) {
		t.Errorf("Write = %v, want ErrChanged", err)
	}
	if want := []string{"moved/", "moved/x.md", "sub/"}; !slices.Equal(tree(t, root), want) || content(t, root, "moved/x.md") != "inside\n" {
		t.Errorf("tree %v, content %q", tree(t, root), content(t, root, "moved/x.md"))
	}
}

// Found by the second review: a marker listed but not there (a link to
// nothing named .gitignore) made a file still there look gone, and its
// removal say it was done.
func TestRemoveOfAFileWhoseFolderCannotBeJudged(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "a/x.md", "x\n")
	if err := os.Symlink("nothing", filepath.Join(root, "a", ".gitignore")); err != nil {
		t.Skipf("no symbolic link made: %v", err)
	}
	w := writer(t, root)
	if err := w.Remove("a/x.md", sum("x\n")); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Remove = %v", err)
	}
	if content(t, root, "a/x.md") != "x\n" {
		t.Error("the file went")
	}
}

// Found by the second review: a listed folder removed since was made again
// on the second pass and left for a third that never came.
func TestWriteIntoAFolderRemovedSinceListed(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "a/x.md", Data: data("x\n")}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "a")); err != nil {
		t.Fatal(err)
	}
	if got, err := w.Write(Put{Path: "a/y.md", Data: data("y\n")}); err != nil || got.Path != "a/y.md" {
		t.Errorf("Write = %q, %v", got.Path, err)
	}
}

// A refusal told by the disk keeps the folder's listing; a change found
// drops it. (Found by the second review: every failure listed the whole
// way again, which a tree of read-only files paid for each file.)
func TestWriteDropsAListingOnlyForAChange(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	full := put(t, root, "a/locked.md", "x\n")
	put(t, root, "a/mine.md", "mine\n")
	if err := os.Chmod(full, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(full, 0o600) })
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "a/locked.md", Data: data("y\n"), Expect: sum("x\n")}); !errors.Is(err, ErrRefused) {
		t.Fatalf("Write = %v", err)
	}
	if _, ok := w.listed["a"]; !ok {
		t.Error("a refusal dropped the listing")
	}
	if _, err := w.Write(Put{Path: "a/mine.md", Data: data("y\n"), Expect: sum("theirs\n")}); !errors.Is(err, ErrChanged) {
		t.Fatalf("Write = %v", err)
	}
	if _, ok := w.listed["a"]; ok {
		t.Error("a change kept the listing")
	}
}
