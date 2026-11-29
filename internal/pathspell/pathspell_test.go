package pathspell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	oldRoot = `C:\Users\me\OneDrive\ACME\BILLING\REPOS`
	newRoot = `C:\src\acme\billing`
)

func TestEverySpellingIsRewritten(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, in, want string
	}{
		{"windows", `cd C:\Users\me\OneDrive\ACME\BILLING\REPOS\pipelines`, `cd C:\src\acme\billing\pipelines`},
		{"json escaped", `{"cwd":"C:\\Users\\me\\OneDrive\\ACME\\BILLING\\REPOS"}`, `{"cwd":"C:\\src\\acme\\billing"}`},
		{"json inside json", `"input":"{\"path\":\"C:\\\\Users\\\\me\\\\OneDrive\\\\ACME\\\\BILLING\\\\REPOS\\\\x\"}"`, `"input":"{\"path\":\"C:\\\\src\\\\acme\\\\billing\\\\x\"}"`},
		{"forward slash", `"C:/Users/me/OneDrive/ACME/BILLING/REPOS": {}`, `"C:/src/acme/billing": {}`},
		{"msys", `cd /c/Users/me/OneDrive/ACME/BILLING/REPOS/x && ls`, `cd /c/src/acme/billing/x && ls`},
		{"wsl", `ls /mnt/c/Users/me/OneDrive/ACME/BILLING/REPOS/x`, `ls /mnt/c/src/acme/billing/x`},
		{"project key", `projects\C--Users-me-OneDrive-ACME-BILLING-REPOS\memory`, `projects\C--src-acme-billing\memory`},
		{"project key of a subfolder", `C--Users-me-OneDrive-ACME-BILLING-REPOS-pipelines`, `C--src-acme-billing-pipelines`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, _ := Rewrite(tc.in, oldRoot, newRoot)
			if got != tc.want {
				t.Errorf("Rewrite:\n got  %s\n want %s", got, tc.want)
			}
		})
	}
}

// A folder whose name only starts with the old one is a different folder.
// Rewriting it would move references to somewhere that does not exist.
func TestALongerNameIsNotTheSameFolder(t *testing.T) {
	t.Parallel()

	for _, in := range []string{
		`C:\Users\me\OneDrive\ACME\BILLING\REPOSITORIES\x`,
		`C:/Users/me/OneDrive/ACME/BILLING/REPOS2`,
		`/c/Users/me/OneDrive/ACME/BILLING/REPOS_old`,
		`C:\Users\me\OneDrive\ACME\BILLING\REPOS.bak`,
		`C--Users-me-OneDrive-ACME-BILLING-REPOSX`,
	} {
		got, n := Rewrite(in, oldRoot, newRoot)
		if got != in || n.Total() != 0 {
			t.Errorf("rewrote a different folder: %q became %q", in, got)
		}
	}
}

// A path at the end of a sentence is followed by its full stop, and Windows
// drops trailing dots from names, so the dot ends the path. Found in real
// migrations: Claude Code's own error text, "Note: your current working
// directory is C:\...\CLINICS-WORK.", was left behind in 61 transcript lines
// of one workspace. A dot that starts an extension still makes another name.
func TestAPathEndingASentenceIsRewritten(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ in, want string }{
		{`directory is ` + oldRoot + `.`, `directory is ` + newRoot + `.`},
		{`"directory is ` + must(spell(oldRoot, JSONEscaped)) + `.","is_error":true`, `"directory is ` + must(spell(newRoot, JSONEscaped)) + `.","is_error":true`},
		{`in ` + oldRoot + `. Then`, `in ` + newRoot + `. Then`},
		{`see ` + oldRoot + `...`, `see ` + newRoot + `...`},
		{`(in ` + must(spell(oldRoot, ForwardSlash)) + `.)`, `(in ` + must(spell(newRoot, ForwardSlash)) + `.)`},
		{`"at ` + must(spell(oldRoot, JSONEscaped)) + `.\n"`, `"at ` + must(spell(newRoot, JSONEscaped)) + `.\n"`},
	} {
		got, n := Rewrite(tc.in, oldRoot, newRoot)
		if got != tc.want {
			t.Errorf("Rewrite(%q)\n got %q\nwant %q", tc.in, got, tc.want)
		}
		if c := Count(tc.in, oldRoot).Total(); c != n.Total() || n.Total() != 1 {
			t.Errorf("%q: Rewrite replaced %d, Count found %d, want 1 and 1", tc.in, n.Total(), c)
		}
	}
	for _, in := range []string{oldRoot + `.bak`, oldRoot + `.old\x`, oldRoot + `..2`, oldRoot + `.-x`} {
		if got, n := Rewrite(in, oldRoot, newRoot); got != in || n.Total() != 0 {
			t.Errorf("rewrote a different folder: %q became %q", in, got)
		}
	}
}

// The same folder spelled inside a longer path is not the same folder either:
// D:\backup\C... is not C:\..., and /home/x/c/Users is not /c/Users.
func TestAMatchMustStartAtAPathBoundary(t *testing.T) {
	t.Parallel()

	for _, in := range []string{
		`/home/me/c/Users/me/OneDrive/ACME/BILLING/REPOS`,
		`xC:\Users\me\OneDrive\ACME\BILLING\REPOS`,
		`AC--Users-me-OneDrive-ACME-BILLING-REPOS`,
	} {
		if got, _ := Rewrite(in, oldRoot, newRoot); got != in {
			t.Errorf("rewrote inside a longer path: %q became %q", in, got)
		}
	}
}

// Command output stored in a transcript is a JSON string, so a path at the
// start of a line comes right after an escaped newline: ...\r\nC:\\Users\\...
// The letter ending the escape is not part of a name. Found in a real
// migration, where 752 such references were left behind in one transcript.
func TestAPathRightAfterAnEscapedNewlineIsRewritten(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ in, want string }{
		{`"a\r\n` + must(spell(oldRoot, JSONEscaped)) + `\\x.docx"`, `"a\r\n` + must(spell(newRoot, JSONEscaped)) + `\\x.docx"`},
		{`"a\t` + must(spell(oldRoot, ForwardSlash)) + `/x"`, `"a\t` + must(spell(newRoot, ForwardSlash)) + `/x"`},
		{`"a\\n` + must(spell(oldRoot, JSONInsideJSON)) + `\\\\x"`, `"a\\n` + must(spell(newRoot, JSONInsideJSON)) + `\\\\x"`},
		{`"a\n` + must(spell(oldRoot, MSYS)) + `/x"`, `"a\n` + must(spell(newRoot, MSYS)) + `/x"`},
		{`"a\n` + must(spell(oldRoot, ClaudeKey)) + `-x"`, `"a\n` + must(spell(newRoot, ClaudeKey)) + `-x"`},
	} {
		got, n := Rewrite(tc.in, oldRoot, newRoot)
		if got != tc.want {
			t.Errorf("Rewrite(%q)\n got %q\nwant %q", tc.in, got, tc.want)
		}
		if c := Count(tc.in, oldRoot).Total(); c != n.Total() || n.Total() != 1 {
			t.Errorf("%q: Rewrite replaced %d, Count found %d, want 1 and 1", tc.in, n, c)
		}
	}
	// Without the backslash the letter is part of a name, as before.
	for _, in := range []string{`n` + oldRoot, `rC--Users-me-OneDrive-ACME-BILLING-REPOS`} {
		if got, _ := Rewrite(in, oldRoot, newRoot); got != in {
			t.Errorf("rewrote inside a longer name: %q became %q", in, got)
		}
	}
}

// Claude Code writes an absolute path in a permission rule with two leading
// slashes, Read(//c/Users/...). Found in a real migration, where a project's
// settings.local.json kept its rules for the old folder. A run of slashes is
// still part of a longer path when a name comes before it.
func TestAPermissionRuleWithTwoLeadingSlashesIsRewritten(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ in, want string }{
		{`Read(//c/Users/me/OneDrive/ACME/BILLING/REPOS/**)`, `Read(//c/src/acme/billing/**)`},
		{`"Edit(//c/Users/me/OneDrive/ACME/BILLING/REPOS/x.md)"`, `"Edit(//c/src/acme/billing/x.md)"`},
		{`Read(//mnt/c/Users/me/OneDrive/ACME/BILLING/REPOS/**)`, `Read(//mnt/c/src/acme/billing/**)`},
		{`file:///c/Users/me/OneDrive/ACME/BILLING/REPOS/a`, `file:///c/src/acme/billing/a`},
	} {
		got, n := Rewrite(tc.in, oldRoot, newRoot)
		if got != tc.want {
			t.Errorf("Rewrite(%q)\n got %q\nwant %q", tc.in, got, tc.want)
		}
		if c := Count(tc.in, oldRoot).Total(); c != n.Total() || c != 1 {
			t.Errorf("%q: Rewrite replaced %d, Count found %d, want 1 and 1", tc.in, n.Total(), c)
		}
	}
	for _, in := range []string{
		`/home/me//c/Users/me/OneDrive/ACME/BILLING/REPOS`,
		`backup//mnt/c/Users/me/OneDrive/ACME/BILLING/REPOS`,
	} {
		if got, _ := Rewrite(in, oldRoot, newRoot); got != in {
			t.Errorf("rewrote inside a longer path: %q became %q", in, got)
		}
	}
}

// Windows paths are case insensitive, and the same folder shows up as
// c:\users\... in some files and C:\Users\... in others. This laptop's own
// permission rules reference a project key with a lowercase drive letter.
func TestCaseDoesNotMatterOnTheOldSide(t *testing.T) {
	t.Parallel()

	in := `c:\users\me\onedrive\acme\billing\repos\x and c--Users-me-OneDrive-ACME-BILLING-REPOS`
	want := `C:\src\acme\billing\x and C--src-acme-billing`
	if got, _ := Rewrite(in, oldRoot, newRoot); got != want {
		t.Errorf("Rewrite:\n got  %s\n want %s", got, want)
	}
}

func TestCountsArePerSpelling(t *testing.T) {
	t.Parallel()

	in := strings.Join([]string{
		`C:\Users\me\OneDrive\ACME\BILLING\REPOS`,
		`C:\Users\me\OneDrive\ACME\BILLING\REPOS\a`,
		`C:/Users/me/OneDrive/ACME/BILLING/REPOS/b`,
		`C--Users-me-OneDrive-ACME-BILLING-REPOS`,
	}, "\n")
	_, n := Rewrite(in, oldRoot, newRoot)
	if n[Windows] != 2 || n[ForwardSlash] != 1 || n[ClaudeKey] != 1 || n.Total() != 4 {
		t.Errorf("counts = %v, want 2 windows, 1 forward slash, 1 project key", n)
	}
}

// Rewriting must not depend on the order the spellings are tried in: a path
// already rewritten must never be matched a second time.
func TestRewriteIsIdempotent(t *testing.T) {
	t.Parallel()

	in := `C:\Users\me\OneDrive\ACME\BILLING\REPOS /mnt/c/Users/me/OneDrive/ACME/BILLING/REPOS`
	once, _ := Rewrite(in, oldRoot, newRoot)
	twice, n := Rewrite(once, oldRoot, newRoot)
	if once != twice || n.Total() != 0 {
		t.Errorf("a second pass changed %q into %q", once, twice)
	}
}

func TestProjectKeyMatchesClaudeCode(t *testing.T) {
	t.Parallel()

	// Verified against Claude Code 2.1.332 on two machines, 2026-11-28.
	if got := ProjectKey(`C:\src\ws-spike\probe`); got != "C--src-ws-spike-probe" {
		t.Errorf("ProjectKey = %q", got)
	}
	if got := ProjectKey(`C:\Users\me\Documents\Projects\tools`); got != "C--Users-me-Documents-Projects-tools" {
		t.Errorf("ProjectKey = %q", got)
	}
}

// Count is what planning trusts, and Rewrite is what applying does. If they
// ever disagree, the plan shown to the owner is not the change made.
func TestCountAgreesWithRewrite(t *testing.T) {
	t.Parallel()

	inputs := []string{
		`cd C:\Users\me\OneDrive\ACME\BILLING\REPOS\x and C:/Users/me/OneDrive/ACME/BILLING/REPOS`,
		`/mnt/c/Users/me/OneDrive/ACME/BILLING/REPOS /c/Users/me/OneDrive/ACME/BILLING/REPOS`,
		`{"a":"C:\Users\me\OneDrive\ACME\BILLING\REPOS","b":"C:\\Users\\me\\OneDrive\\ACME\\BILLING\\REPOS"}`,
		`C--Users-me-OneDrive-ACME-BILLING-REPOS-x C--Users-me-OneDrive-ACME-BILLING-REPOSX`,
		`C:\Users\me\OneDrive\ACME\BILLING\REPOSITORIES xC:\Users\me\OneDrive\ACME\BILLING\REPOS`,
		bigTranscript()[:100000],
	}
	for _, in := range inputs {
		_, want := Rewrite(in, oldRoot, newRoot)
		if got := Count(in, oldRoot); got != want {
			t.Errorf("Count = %v, Rewrite counted %v, for %.80q", got, want, in)
		}
	}
}

func FuzzCountAgreesWithRewrite(f *testing.F) {
	f.Add(`C:\Users\me\OneDrive\ACME\BILLING\REPOS\x`)
	f.Add(`/mnt/c/Users/me/OneDrive/ACME/BILLING/REPOS /c/Users/me/OneDrive/ACME/BILLING/REPOS`)
	f.Add(`C--Users-me-OneDrive-ACME-BILLING-REPOS-a`)
	f.Fuzz(func(t *testing.T, in string) {
		out, want := Rewrite(in, oldRoot, newRoot)
		if got := Count(in, oldRoot); got != want {
			t.Fatalf("Count = %v, Rewrite counted %v, for %q", got, want, in)
		}
		if again, n := Rewrite(out, oldRoot, newRoot); again != out || n.Total() != 0 {
			t.Fatalf("not idempotent: %q -> %q -> %q", in, out, again)
		}
	})
}

func BenchmarkCount50MB(b *testing.B) {
	text := bigTranscript()
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for b.Loop() {
		Count(text, oldRoot)
	}
}

// The fuzzer's find: a byte that lowers to a different length shifted every
// position, so Rewrite would have cut the text in the wrong place.
func TestTextThatChangesLengthWhenLoweredIsRewrittenInPlace(t *testing.T) {
	t.Parallel()

	// Text before the path that lowers to a different length, then a space:
	// the path starts at a boundary and must be rewritten exactly in place.
	for _, prefix := range []string{"İstanbul ", "\xa0 ", "\xff\xfe "} {
		in := prefix + `C:\Users\me\OneDrive\ACME\BILLING\REPOS\x tail`
		got, n := Rewrite(in, oldRoot, newRoot)
		if want := prefix + `C:\src\acme\billing\x tail`; got != want || n.Total() != 1 {
			t.Errorf("Rewrite(%q) = %q, want %q", in, got, want)
		}
	}
	// A non-ASCII byte touching the path may be the end of a name such as
	// "café", so the path is not known to start there: left untouched, and
	// above all not cut in the wrong place, which is what used to happen.
	for _, prefix := range []string{"\xa0", "\xff\xfe", "café"} {
		in := prefix + `C:\Users\me\OneDrive\ACME\BILLING\REPOS\x`
		if got, n := Rewrite(in, oldRoot, newRoot); got != in || n.Total() != 0 {
			t.Errorf("Rewrite(%q) = %q, want it unchanged", in, got)
		}
	}
}

// A reference split across two chunks must be counted once, and a reference
// inside the carried tail must not be counted twice.
func TestCountStreamCountsAcrossChunkEdges(t *testing.T) {
	t.Parallel()

	ref := `C:\Users\me\OneDrive\ACME\BILLING\REPOS`
	dir := t.TempDir()
	for _, offset := range []int{0, 1, len(ref) / 2, len(ref) - 1, len(ref), len(ref) + 7} {
		pad := strings.Repeat("x", 32<<20-offset)
		body := pad + ref + " " + ref + strings.Repeat("y", 100)
		path := filepath.Join(dir, "f.bin")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if n, size := CountStream(path, oldRoot); n != 2 || size != int64(len(body)) {
			t.Errorf("offset %d: CountStream = %d, %d; want 2, %d", offset, n, size, len(body))
		}
	}
}

// must unwraps a spelling the test knows exists for its path.
func must(s string, ok bool) string {
	if !ok {
		panic("spelling does not exist for this path")
	}
	return s
}
