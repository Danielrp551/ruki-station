package skills

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// listOf is the list of files holding what is said, by path.
func listOf(t *testing.T, files map[string]string) List {
	t.Helper()
	var fs []File
	for p, s := range files {
		fs = append(fs, File{Path: p, Hash: hashOf(s)})
	}
	l, err := NewList(fs)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func opener(files map[string]string) func(File) (io.ReadCloser, error) {
	return func(f File) (io.ReadCloser, error) {
		s, ok := files[f.Path]
		if !ok {
			return nil, fs.ErrNotExist
		}
		return io.NopCloser(strings.NewReader(s)), nil
	}
}

func packed(t *testing.T, l List, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := Pack(&b, l, false, opener(files)); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func put(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x.zip")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAZipGivesBackWhatWasPacked(t *testing.T) {
	files := map[string]string{"SKILL.md": "---\nname: x\n---\n", "references/año.md": "ñ", "a/b/c.bin": strings.Repeat("\x00\x01", 1000), "empty": ""}
	l := listOf(t, files)
	i := slices.IndexFunc(l, func(f File) bool { return f.Path == "a/b/c.bin" })
	l[i].Zone = 3
	data := packed(t, l, files)
	if again := packed(t, l, files); !bytes.Equal(data, again) {
		t.Error("the same list gave other bytes")
	}
	z, err := OpenZip(put(t, data))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = z.Close() }()
	if !slices.Equal(z.List, l) {
		t.Errorf("got %v, want %v", z.List, l)
	}
	for _, f := range z.List {
		r, err := z.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		if err != nil || string(got) != files[f.Path] {
			t.Errorf("%s: %q, %v", f.Path, got, err)
		}
		_ = r.Close()
	}
	if _, err := z.Open(File{Path: "none"}); err == nil {
		t.Error("a file that is not there was opened")
	}
}

func TestPackRefusesWhatChanged(t *testing.T) {
	files := map[string]string{"SKILL.md": "a", "b": "b"}
	l := listOf(t, files)
	files["b"] = "other"
	if err := Pack(io.Discard, l, false, opener(files)); !errors.Is(err, ErrChanged) || !strings.Contains(err.Error(), "b") {
		t.Errorf("changed: %v", err)
	}
	delete(files, "b")
	if err := Pack(io.Discard, l, false, opener(files)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("gone: %v", err)
	}
}

// The zip is held open while it is read: whoever replaces or removes it
// meanwhile, as the group's cycle, is not kept from it.
func TestAnOpenZipCanBeReplaced(t *testing.T) {
	files := map[string]string{"SKILL.md": "a"}
	p := put(t, packed(t, listOf(t, files), files))
	z, err := OpenZip(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = z.Close() }()
	if err := os.Remove(p); err != nil {
		t.Errorf("not removed: %v", err)
	}
}

type zipEntry struct {
	name, data, comment string
	mode                fs.FileMode
}

func zipOf(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Comment: e.comment, Method: zip.Deflate}
		if e.mode != 0 {
			h.SetMode(e.mode)
		}
		to, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(to, e.data); err != nil && !strings.HasSuffix(e.name, "/") {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestAZipMadeToHarmIsRefused(t *testing.T) {
	main := zipEntry{name: "SKILL.md", data: "x"}
	good := zipOf(t, main)
	for name, data := range map[string][]byte{
		"not a zip":                  []byte("hello"),
		"empty file":                 nil,
		"cut short":                  good[:len(good)-5],
		"no SKILL.md":                zipOf(t, zipEntry{name: "a.md", data: "x"}),
		"SKILL.md below":             zipOf(t, zipEntry{name: "a/SKILL.md", data: "x"}),
		"no file":                    zipOf(t),
		"out of it":                  zipOf(t, main, zipEntry{name: "../a", data: "x"}),
		"out of it, further":         zipOf(t, main, zipEntry{name: "a/../../b", data: "x"}),
		"from the root":              zipOf(t, main, zipEntry{name: "/a", data: "x"}),
		"a drive":                    zipOf(t, main, zipEntry{name: "C:/a", data: "x"}),
		"a stream":                   zipOf(t, main, zipEntry{name: "a:b", data: "x"}),
		"other slashes":              zipOf(t, main, zipEntry{name: `a\..\b`, data: "x"}),
		"a device":                   zipOf(t, main, zipEntry{name: "nul", data: "x"}),
		"a folder":                   zipOf(t, main, zipEntry{name: "a/", mode: fs.ModeDir | 0o755}),
		"a link":                     zipOf(t, main, zipEntry{name: "a", data: "/etc", mode: fs.ModeSymlink | 0o777}),
		"twice":                      zipOf(t, main, zipEntry{name: "a", data: "1"}, zipEntry{name: "a", data: "2"}),
		"twice by case":              zipOf(t, main, zipEntry{name: "a", data: "1"}, zipEntry{name: "A", data: "2"}),
		"two SKILL.md":               zipOf(t, main, zipEntry{name: "skill.MD", data: "y"}),
		"a file and a folder":        zipOf(t, main, zipEntry{name: "a", data: "1"}, zipEntry{name: "a/b", data: "2"}),
		"a file and a folder, case":  zipOf(t, main, zipEntry{name: "a/b", data: "1"}, zipEntry{name: "A/B/c/d", data: "2"}),
		"a name too long to be kept": zipOf(t, main, zipEntry{name: strings.Repeat("a/", 3000) + "a", data: "x"}),
	} {
		t.Run(name, func(t *testing.T) {
			z, err := OpenZip(put(t, data))
			if err == nil {
				_ = z.Close()
				t.Fatalf("taken: %d files", len(z.List))
			}
			if !errors.Is(err, ErrPack) {
				t.Errorf("not said as a bad zip: %v", err)
			}
		})
	}
	if _, err := OpenZip(filepath.Join(t.TempDir(), "none.zip")); !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrPack) {
		t.Errorf("one that is not there: %v", err)
	}
}

// A zip may hold so many files and bytes, and what an entry says of its size is
// not believed: one that unpacks to more is left at the limit.
func TestAZipHasItsLimits(t *testing.T) {
	zeros := strings.Repeat("\x00", 1<<20)
	p := put(t, zipOf(t, zipEntry{name: "SKILL.md", data: zeros}, zipEntry{name: "a", data: zeros}, zipEntry{name: "b"}))
	for _, c := range []struct {
		files int
		bytes int64
		ok    bool
	}{{3, 2 << 20, true}, {2, 2 << 20, false}, {3, 2<<20 - 1, false}, {3, 1 << 20, false}, {3, 0, false}} {
		z, err := openZip(p, c.files, c.bytes)
		if (err == nil) != c.ok || err != nil && !errors.Is(err, ErrPack) {
			t.Errorf("%d files, %d bytes: %v", c.files, c.bytes, err)
		}
		if err == nil {
			_ = z.Close()
		}
	}
	if maxFiles < 5000 || maxBytes < 200<<20 {
		t.Error("a real skill would not go")
	}
}

func TestAMarkOfTheWebIsKeptAndNeverInvented(t *testing.T) {
	for comment, want := range map[string]int{"": 0, "zone=3": 3, "zone=4": 4, "zone=0": 0, "zone=99": 3, "zone=x": 3, "a note": 0} {
		z, err := OpenZip(put(t, zipOf(t, zipEntry{name: "SKILL.md", data: "x", comment: comment})))
		if err != nil {
			t.Fatal(err)
		}
		if got := z.List[0].Zone; got != want {
			t.Errorf("%q: zone %d, want %d", comment, got, want)
		}
		_ = z.Close()
	}
}

func TestSum(t *testing.T) {
	base := map[string]string{"SKILL.md": "a", "b/c": "d"}
	with := func(change func(m map[string]string)) string {
		m := maps.Clone(base)
		change(m)
		return listOf(t, m).Sum()
	}
	was := listOf(t, base).Sum()
	if was == "" || List(nil).Sum() != "" {
		t.Error("an empty list is told by its empty sum alone")
	}
	for name, got := range map[string]string{
		"another content": with(func(m map[string]string) { m["b/c"] = "e" }),
		"another name":    with(func(m map[string]string) { delete(m, "b/c"); m["b/d"] = "d" }),
		"one more":        with(func(m map[string]string) { m["e"] = "" }),
		"one less":        with(func(m map[string]string) { delete(m, "b/c") }),
		"swapped":         with(func(m map[string]string) { m["SKILL.md"], m["b/c"] = "d", "a" }),
	} {
		if got == was {
			t.Errorf("%s: the same sum", name)
		}
	}
	if got := with(func(m map[string]string) { delete(m, "b/c"); m["B/C"] = "d" }); got != was {
		t.Error("another case alone: another sum")
	}
	marked := listOf(t, base)
	marked[0].Zone = 3
	if marked.Sum() != was {
		t.Error("a mark alone: another sum")
	}
	if _, err := NewList([]File{{Path: "a"}, {Path: "A"}}); err == nil {
		t.Error("two names that are one file were taken")
	}
}
