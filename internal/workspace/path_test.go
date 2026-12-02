package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCheckPathTakesWhatEveryMachineHolds(t *testing.T) {
	t.Parallel()
	for _, path := range []string{
		"acme/billing/exports/2026-09/snapshot.json",
		"personal/cv/notes.md",
		".rukiignore",
		"acme/clinics/.env.example",
		"a/b c/d e.txt",
		" leading space.md",
		"x.tar.gz",
		"Ñandú/año 2026/señal.csv",
		"emoji/😀.png",
		"nul-ish/nullable.txt",
		"console.log",
		"com10/lpt10.txt",
		"tilde~/x~y.md",
		"long-name~1-not-short.txt",
		"abcdefg~1.md",         // a stem of 9 is no short name
		"a~1.json",             // nor an extension of 4
		"a~b.md",               // nor "~" before something else than a digit
		"a~1.b.c",              // nor a name of two dots
		"a~1~b.long-extension", // nor an extension of more than 3
		"folder.with.dots/file",
		"..hidden-ish",
		"precio ¥ 2026.csv",            // a yen sign stays: only some Asian code pages read it as \
		strings.Repeat("ñ", 118) + "a", // 237 bytes in one name: room for a conflict copy
		pathOf(MaxPath),
	} {
		if err := CheckPath(path); err != nil {
			t.Errorf("CheckPath(%q) = %v, want nil", path, err)
		}
	}
}

func TestCheckPathRefusesWhatSomeMachineCannotHold(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ path, why string }{
		{"", "the path is empty"},
		{"/abs/path", "empty"},
		{"a//b", "empty"},
		{"a/b/", "empty"},
		{"../outside", "by its place"},
		{"a/./b", "by its place"},
		{"a/../b", "by its place"},
		{`a\b`, "forbids"},
		{"C:/x", "forbids"},
		{"a/b:stream", "forbids"},
		{"trailing.", "ends with a dot"},
		{"trailing ", "ends with a dot"},
		{"dir./x", "ends with a dot"},
		{"PROGRA~1", "short 8.3"},
		{"docume~2/x", "short 8.3"},
		{"ABCDEF~1.TXT", "short 8.3"},
		{"a~1.md", "short 8.3"},
		{"abc~0", "short 8.3"},
		{"bad\xffutf8", "not UTF-8"},
		{strings.Repeat("ñ", 119), "longer than 237 bytes"},
		{pathOf(MaxPath + 1), "231 characters long"},
		{strings.Repeat("a", 256), "256 characters long"},
	} {
		path, why := c.path, c.why
		err := CheckPath(path)
		if !errors.Is(err, ErrPath) || !strings.Contains(err.Error(), why) {
			t.Errorf("CheckPath(%q) = %v, want ErrPath saying %q", path, err, why)
		}
	}
}

func TestEveryControlForbiddenAndDeviceNameIsRefused(t *testing.T) {
	t.Parallel()
	for r := rune(0); r < 0x20; r++ {
		if err := CheckPath("a" + string(r) + "b"); err == nil || !strings.Contains(err.Error(), "control") {
			t.Errorf("CheckPath with U+%04X = %v", r, err)
		}
	}
	if err := CheckPath("del\x7f"); err == nil || !strings.Contains(err.Error(), "control") {
		t.Errorf("CheckPath with DEL = %v", err)
	}
	for _, c := range `\:*?"<>|` {
		if err := CheckPath("a" + string(c) + "b"); err == nil || !strings.Contains(err.Error(), "forbids") {
			t.Errorf("CheckPath with %q = %v", c, err)
		}
	}
	devices := []string{"con", "prn", "aux", "nul", "conin$", "conout$", "com¹", "com²", "com³", "lpt¹", "lpt²", "lpt³"}
	for i := range 10 {
		devices = append(devices, "com"+string(rune('0'+i)), "lpt"+string(rune('0'+i)))
	}
	for _, d := range devices {
		for _, name := range []string{d, strings.ToUpper(d), d + ".txt", d + " .log", "dir/" + d} {
			if err := CheckPath(name); err == nil || !strings.Contains(err.Error(), "device") {
				t.Errorf("CheckPath(%q) = %v, want a device", name, err)
			}
		}
	}
}

// Aliases NTFS gave long names holding a "~" of their own, on this laptop's
// C: (Windows 11, 2026-12-02): the first "~" is not the one before the
// digit. Found by the independent review.
func TestShortNamesWithATildeOfTheirOwn(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"A~BLON~1.TXT", "X~YZ-R~1.MD", "~QLONG~1.TXT", "~Q72C1~1.TXT", "a~b~9.c"} {
		if err := CheckPath(name); err == nil || !strings.Contains(err.Error(), "short 8.3") {
			t.Errorf("CheckPath(%q) = %v, want it refused as a short name", name, err)
		}
	}
}

// Found by the independent review: names that show another path than they
// are, to a legacy code page, to the eye, or to macOS.
func TestLookalikesInvisiblesAndForksAreRefused(t *testing.T) {
	t.Parallel()
	for path, why := range map[string]string{
		"..\uff0f..\uff0fx":      "legacy code page",
		"a\uff3cb":               "legacy code page",
		"a\uff1astream":          "legacy code page",
		"a\u2215b":               "legacy code page",
		"a\u2044b":               "legacy code page",
		"a\u2236b":               "legacy code page",
		"\uff0e\uff0e":           "legacy code page",
		"a\uff02b":               "legacy code page",
		"a\uff0ab":               "legacy code page",
		"a\uff1fb":               "legacy code page",
		"a\uff1cb":               "legacy code page",
		"a\uff1eb":               "legacy code page",
		"a\uff5cb":               "legacy code page",
		"c\u200b":                "shows nothing",
		".gi\u200ct":             "shows nothing",
		"a\u202egnp.exe":         "shows nothing",
		"x\ufeff":                "shows nothing",
		"x\u00ad":                "shows nothing",
		"x\u2060":                "shows nothing",
		"x\u061c":                "shows nothing",
		"x\u206f":                "shows nothing",
		"x\u200e":                "shows nothing",
		"x\u200f":                "shows nothing",
		"x.txt/..namedfork/rsrc": "fork",
		"..NamedFork":            "fork",
	} {
		if err := CheckPath(path); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("CheckPath(%q) = %v, want it refused: %s", path, err, why)
		}
	}
}

// MaxPath counts UTF-16 code units, as Windows does: a character outside
// the basic plane counts twice.
func TestMaxPathCountsAsWindowsDoes(t *testing.T) {
	t.Parallel()
	// One emoji is one rune, four bytes, two UTF-16 code units.
	if err := CheckPath(pathOf(MaxPath-2) + "😀"); err != nil {
		t.Errorf("a path of %d units ending in an emoji = %v", MaxPath, err)
	}
	if err := CheckPath(pathOf(MaxPath-1) + "😀"); err == nil {
		t.Errorf("a path of %d units ending in an emoji was taken", MaxPath+1)
	}
}

// pathOf returns a path of n ASCII characters, of names of at most 46.
func pathOf(n int) string {
	var b strings.Builder
	for b.Len()+47 <= n {
		b.WriteString(strings.Repeat("x", 45) + "/")
	}
	b.WriteString(strings.Repeat("y", n-b.Len()))
	return b.String()
}

func TestPathOf(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1, 46, 47, 228, MaxPath, MaxPath + 1} {
		p := pathOf(n)
		if len(p) != n || strings.HasSuffix(p, "/") || strings.Contains(p, "//") {
			t.Errorf("pathOf(%d) = %q, %d long", n, p, len(p))
		}
	}
}

func TestFoldIsOneFileToWindows(t *testing.T) {
	t.Parallel()
	for _, pair := range [][2]string{
		{"Data/x.csv", "data/X.CSV"},
		{"Ñandú/Año", "ñANDÚ/aÑO"},
		{"acme/billing/Exports-Q3", "ACME/BILLING/exports-q3"},
	} {
		if Fold(pair[0]) != Fold(pair[1]) {
			t.Errorf("Fold(%q) = %q, Fold(%q) = %q: one file to Windows", pair[0], Fold(pair[0]), pair[1], Fold(pair[1]))
		}
	}
	for _, pair := range [][2]string{{"data/x", "data/y"}, {"a/b", "a.b"}, {"ab/c", "a/bc"}} {
		if Fold(pair[0]) == Fold(pair[1]) {
			t.Errorf("Fold takes %q and %q for one file", pair[0], pair[1])
		}
	}
}

// Found by the independent review: APFS takes a name and its canonical
// equivalent for one file; so must Fold, and still keep different names
// apart.
func TestFoldTakesNormalizationAsOne(t *testing.T) {
	t.Parallel()
	for _, pair := range [][2]string{
		{"caf\u00e9", "cafe\u0301"},
		{"\u212a", "k"},       // KELVIN SIGN
		{"\u2126", "\u03c9"},  // OHM SIGN and omega
		{"\u212b", "\u00e5"},  // ANGSTROM SIGN and a with a ring
		{"\u017f", "s"},       // long s: upper case S
		{"\u01f0", "J\u030c"}, // j with a caron has no upper case of its own
		{"Ma\u00f1ana/A\u00d1O", "man\u0303ana/an\u0303o"},
	} {
		if Fold(pair[0]) != Fold(pair[1]) {
			t.Errorf("Fold(%q) = %q and Fold(%q) = %q: one file", pair[0], Fold(pair[0]), pair[1], Fold(pair[1]))
		}
	}
	for _, pair := range [][2]string{{"caf\u00e9", "cafe"}, {"a\u00f1o", "ano"}} {
		if Fold(pair[0]) == Fold(pair[1]) {
			t.Errorf("Fold takes %q and %q for one file", pair[0], pair[1])
		}
	}
}

// What CheckPath takes, this system holds as written: made in a folder and
// listed back, each name is the same.
func TestNamesTakenAreHeldAsWritten(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, path := range []string{
		" leading space.md", "x.tar.gz", "Ñandú/año 2026/señal.csv", "emoji/😀.png", "tilde~/x~y.md",
		"long-name~1-not-short.txt", "folder.with.dots/file", "nul-ish/nullable.txt", "com10/lpt10.txt",
		"precio ¥ 2026.csv", strings.Repeat("ñ", 118) + "a", pathOf(MaxPath),
	} {
		if err := CheckPath(path); err != nil {
			t.Fatalf("CheckPath(%q) = %v", path, err)
		}
		disk := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(disk), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(disk, []byte(path), 0o600); err != nil {
			t.Fatalf("%q: %v", path, err)
		}
		entries, err := os.ReadDir(filepath.Dir(disk))
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range entries {
			found = found || e.Name() == filepath.Base(disk)
		}
		if !found {
			t.Errorf("%q was not listed back under its own name", path)
		}
	}
}

// Anything CheckPath takes stays below the root, on this system's terms.
func FuzzCheckPath(f *testing.F) {
	for _, seed := range []string{"a/b", "../x", "NUL", "a/b:c", "PROGRA~1", "x.", " a", "Ñ/ñ", "a//b", "😀", "a~b~1.x", "caf\u00e9"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, path string) {
		err := CheckPath(path)
		if err != nil {
			if !errors.Is(err, ErrPath) {
				t.Fatalf("CheckPath(%q) = %v, not ErrPath", path, err)
			}
			return
		}
		if !filepath.IsLocal(filepath.FromSlash(path)) {
			t.Fatalf("CheckPath took %q, which filepath.IsLocal refuses", path)
		}
		folded := Fold(path)
		if strings.Count(folded, "/") != strings.Count(path, "/") || Fold(folded) != folded || !utf8.ValidString(folded) {
			t.Fatalf("Fold(%q) = %q: not the same names, or not stable", path, folded)
		}
	})
}
