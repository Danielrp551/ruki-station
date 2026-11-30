package memory

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/link"
)

func TestPathsThatNameAMemoryFile(t *testing.T) {
	t.Parallel()
	for _, path := range []string{
		"C--src-acme-billing/memory/MEMORY.md",
		"C--src-acme-billing/memory/kam-prod-db-access.md",
		"C--src-acme-billing/memory/_entries.txt",
		"C--src-acme-billing/memory/año-notes.md",
		"C--src-acme-billing/memory/con1.md",
		"C--src-acme-billing/memory/console.md",
		"-home-me-src/memory/notes.md",
	} {
		key, name, err := ParsePath(path)
		if err != nil || Path(key, name) != path {
			t.Errorf("ParsePath(%q) = %q, %q, %v", path, key, name, err)
		}
	}
}

// Paths arrive in other machines' records: none may reach outside a
// project's memory folder, or be one some system cannot store.
func TestPathsThatCouldEscapeOrCannotBeStoredAreRefused(t *testing.T) {
	t.Parallel()
	for _, path := range []string{
		"",
		"notes.md",
		"key/notes.md",
		"key/memory",
		"key/memory/",
		"key/memory/../../.ssh/config",
		"../memory/notes.md",
		"/memory/notes.md",
		"key/memory/sub/notes.md",
		"key/other/notes.md",
		"key/memory/..",
		"key/memory/.",
		"key/memory/.hidden",
		`key/memory/a\b.md`,
		"key/memory/notes.md:hidden",
		"key/memory/c:notes.md",
		"key/memory/a*b", "key/memory/a?b", "key/memory/a\"b", "key/memory/a<b", "key/memory/a>b", "key/memory/a|b",
		"key/memory/a\x01b", "key/memory/a\x7fb", "key/memory/a\nb",
		"key/memory/notes.", "key/memory/notes ",
		"key/memory/nul", "key/memory/NUL.md", "key/memory/Con.txt", "key/memory/com1.md", "key/memory/lpt9", "key/memory/conin$",
		"key/memory/\xff.md",
		"key/memory/" + strings.Repeat("x", 256),
		"bad key/memory/notes.md",
		"key.dot/memory/notes.md",
		"C:/memory/notes.md",
		"nul/memory/x.md", "CON/memory/x.md", "com1/memory/x.md", "lpt9/memory/x.md",
	} {
		if _, _, err := ParsePath(path); !errors.Is(err, ErrPath) {
			t.Errorf("ParsePath(%q) = %v, want ErrPath", path, err)
		}
	}
	if _, err := Locate("/projects", "key/memory/../../x"); err == nil {
		t.Error("Locate accepted a path out of the memory folder")
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestScanFindsTheMemoryOfEveryProject(t *testing.T) {
	t.Parallel()
	projects := t.TempDir()
	write(t, filepath.Join(projects, "C--src-a", "memory", "MEMORY.md"), "index")
	write(t, filepath.Join(projects, "C--src-a", "memory", "notes.md"), "notes")
	write(t, filepath.Join(projects, "C--src-a", "memory", ".draft.md"), "hidden")
	write(t, filepath.Join(projects, "C--src-a", "memory", "sub", "deep.md"), "deep")
	write(t, filepath.Join(projects, "C--src-a", "session.jsonl"), "not memory")
	// A memory folder that is a link to a folder outside, as a shared one is.
	shared := filepath.Join(t.TempDir(), "shared-memory")
	write(t, filepath.Join(shared, "billing.md"), "billing")
	if err := os.MkdirAll(filepath.Join(projects, "C--src-b"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(projects, "C--src-b", "memory"), shared); err != nil {
		t.Fatal(err)
	}
	// Another key whose memory is the same folder.
	if err := os.MkdirAll(filepath.Join(projects, "C--src-c"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(projects, "C--src-c", "memory"), shared); err != nil {
		t.Fatal(err)
	}
	// A project without memory, and a folder that is no project key.
	if err := os.MkdirAll(filepath.Join(projects, "C--src-d"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(projects, "not a key", "memory", "x.md"), "x")

	files, skipped, err := Scan(projects)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range files {
		paths = append(paths, f.Path)
		if got, _ := os.ReadFile(f.Disk); !bytes.Equal(got, f.Content) {
			t.Errorf("%s: Disk and Content disagree", f.Path)
		}
	}
	want := []string{"C--src-a/memory/MEMORY.md", "C--src-a/memory/notes.md", "C--src-b/memory/billing.md"}
	if !slices.Equal(paths, want) {
		t.Errorf("paths = %v, want %v", paths, want)
	}
	reasons := map[string]string{}
	for _, s := range skipped {
		reasons[filepath.Base(filepath.Dir(s.Disk))+"/"+filepath.Base(s.Disk)] = s.Reason
	}
	for _, k := range []string{"memory/sub", "C--src-c/memory", "not a key/memory"} {
		if reasons[k] == "" {
			t.Errorf("%s was not reported as skipped; skipped: %v", k, reasons)
		}
	}
	if !strings.Contains(reasons["C--src-c/memory"], "C--src-b") {
		t.Errorf("the shared folder is not said to be synchronized as the first key: %q", reasons["C--src-c/memory"])
	}
	// Nothing must be written into the second key's folder under its own
	// name: it is reported as unknown, the whole folder.
	for _, s := range skipped {
		if strings.HasSuffix(s.Disk, filepath.Join("C--src-c", "memory")) && (!s.Unknown || s.Path != "C--src-c/memory/") {
			t.Errorf("the second key of a shared folder is reported as %+v, want unknown, the whole folder", s)
		}
	}
	if disk, err := Locate(projects, "C--src-e/memory/new.md"); err != nil || disk != filepath.Join(projects, "C--src-e", "memory", "new.md") {
		t.Errorf("Locate = %s, %v", disk, err)
	}
}

// Found by the independent review: a project's folder that is a link leading
// nowhere hid its memory folder, which looked absent, and its files deleted.
func TestScanReportsAProjectFolderOutOfReachAsUnknown(t *testing.T) {
	t.Parallel()
	projects := t.TempDir()
	target := filepath.Join(t.TempDir(), "project-on-a-drive")
	write(t, filepath.Join(target, "memory", "notes.md"), "notes")
	if err := link.Dir(filepath.Join(projects, "C--src-a"), target); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(projects, "not a key"), target); err != nil {
		t.Fatal(err)
	}
	files, skipped, err := Scan(projects)
	if err != nil || len(files) != 1 || len(skipped) != 1 {
		t.Fatalf("within reach: %d files, skipped %+v, %v", len(files), skipped, err)
	}
	if err := os.Rename(target, target+"-unmounted"); err != nil {
		t.Fatal(err)
	}
	files, skipped, err = Scan(projects)
	if err != nil || len(files) != 0 {
		t.Fatalf("out of reach: %d files, %v", len(files), err)
	}
	var unknown []string
	for _, s := range skipped {
		if s.Unknown {
			unknown = append(unknown, s.Path)
		}
	}
	// The folder that is no project key is never synchronized, so it is not
	// unknown: nothing of it could look deleted.
	if !slices.Equal(unknown, []string{"C--src-a/memory/"}) {
		t.Errorf("out of reach, unknown = %v, want the project's whole memory; skipped %+v", unknown, skipped)
	}
}

func TestProjectsAreTheFoldersOfProjectKeys(t *testing.T) {
	t.Parallel()
	projects := t.TempDir()
	for _, dir := range []string{"C--src-a", "C--src-b/memory", "not a key"} {
		if err := os.MkdirAll(filepath.Join(projects, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(projects, "C--src-file"), "a file, not a folder")
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(projects, "C--src-linked"), target); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.MkdirAll(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(projects, "C--src-gone"), gone); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	keys, err := Projects(projects)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"C--src-a", "C--src-b", "C--src-linked"}; !slices.Equal(keys, want) {
		t.Errorf("Projects = %v, want %v", keys, want)
	}
}

func TestGuards(t *testing.T) {
	t.Parallel()
	g := DefaultGuards()
	big := []byte(strings.Repeat("a memory line\n", 200))
	for name, c := range map[string]struct {
		previous, next []byte
		ok             bool
	}{
		"new file":                 {nil, []byte("notes\n"), true},
		"edited":                   {big, append(big, "more\n"...), true},
		"byte order mark":          {nil, []byte("\xEF\xBB\xBF---\nname: x\n---\n"), true},
		"lost a third":             {big, big[:len(big)*2/3], true},
		"lost more than half":      {big, big[:len(big)/3], false},
		"emptied":                  {big, []byte{}, false},
		"small file emptied":       {[]byte("a short note\n"), []byte{}, false},
		"small file blanked":       {[]byte("a short note\n"), []byte("  \n\n"), false},
		"blank stays blank":        {[]byte("\n"), []byte{}, true},
		"new empty file":           {nil, []byte{}, true},
		"short note cut short":     {[]byte("a short note, kept small\n"), []byte("a\n"), true},
		"NUL where a write failed": {nil, append([]byte("start"), make([]byte, 64)...), false},
		"all zeros":                {big, make([]byte, len(big)), false},
		// A real memory quotes the Exif signature with its two NUL bytes.
		"a quoted signature":    {nil, []byte("3. Check the `Exif\x00\x00` signature.\n"), true},
		"fifteen NULs inside":   {nil, []byte("a" + strings.Repeat("\x00", 15) + "b\n"), true},
		"sixteen NULs inside":   {nil, []byte("a" + strings.Repeat("\x00", 16) + "b\n"), false},
		"one NUL at the end":    {nil, []byte("a line\n\x00"), false},
		"a single NUL, no more": {nil, []byte{0}, false},
		"not UTF-8":             {nil, []byte("caf\xe9\n"), false},
	} {
		err := g.Check(c.previous, c.next)
		if (err == nil) != c.ok {
			t.Errorf("%s: Check = %v, want ok %v", name, err, c.ok)
		}
	}
	strict := Guards{MaxShrink: 0.1, ShrinkFloor: 0}
	if err := strict.Check([]byte("0123456789"), []byte("012345678")); err != nil {
		t.Errorf("losing 10%% under a 10%% guard = %v", err)
	}
	if err := strict.Check([]byte("0123456789"), []byte("01234567")); err == nil {
		t.Error("losing 20% under a 10% guard passed")
	}
}

func TestRulesAreAFreshCopy(t *testing.T) {
	t.Parallel()
	r := Rules()
	r.Follows["metadata.originSessionId"] = "changed"
	r.Latest[0] = "changed"
	if again := Rules(); again.Follows["metadata.originSessionId"] != "metadata.modified" || again.Latest[0] != "metadata.modified" {
		t.Error("changing the rules one caller got changed them for the next")
	}
}
