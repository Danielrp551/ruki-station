package pathspell

import "testing"

const home = `C:\Users\me`

func TestHomeTail(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path, want string
		ok         bool
	}{
		{`C:\Users\me\Documents\Projects\companies`, `Documents\Projects\companies`, true},
		{`c:\users\me\OneDrive\CV`, `OneDrive\CV`, true},
		{`C:\Users\me`, "", false},
		{`C:\Users\me0\x`, "", false},
		{`C:\src\acme\billing`, "", false},
	} {
		got, ok := HomeTail(home, tc.path)
		if got != tc.want || ok != tc.ok {
			t.Errorf("HomeTail(%q) = %q, %v; want %q, %v", tc.path, got, ok, tc.want, tc.ok)
		}
	}
}

// Every case is a sentence found in a real memory or document after a move
// out of the home folder.
func TestAMentionBelowTheHomeFolderIsRewritten(t *testing.T) {
	t.Parallel()
	tail := `Documents\Projects\companies`
	abs := `C:\src\personal\ventures`
	for _, tc := range []struct{ in, want string }{
		{"Its key goes only to `Documents/Projects/companies/Lumen/secrets/`, never to",
			"Its key goes only to `C:/src/personal/ventures/Lumen/secrets/`, never to"},
		{`**Lives in ` + "`" + `Documents\Projects\companies\Lumen\70-technology\bot-tests` + "`",
			`**Lives in ` + "`" + `C:\src\personal\ventures\Lumen\70-technology\bot-tests` + "`"},
		{"data source in Documents/Projects/companies/Lumen", "data source in C:/src/personal/ventures/Lumen"},
		{"in ~/Documents/Projects/companies.", "in C:/src/personal/ventures."},
		{`set X=%USERPROFILE%\Documents\Projects\companies\NORTH`, `set X=C:\src\personal\ventures\NORTH`},
		{`cd $env:USERPROFILE\Documents\Projects\companies`, `cd C:\src\personal\ventures`},
		{"(Documents/Projects/companies)", "(C:/src/personal/ventures)"},
	} {
		got, n := RewriteRelative(tc.in, tail, "", abs)
		if got != tc.want || n != 1 {
			t.Errorf("RewriteRelative(%q)\n got %q (%d)\nwant %q (1)", tc.in, got, n, tc.want)
		}
		if c := CountRelative(tc.in, tail); c != n {
			t.Errorf("%q: CountRelative = %d, RewriteRelative replaced %d", tc.in, c, n)
		}
	}
}

// What only looks like a mention stays: the absolute path, which Rewrite
// handles; the same tail under another folder or another user; a longer name.
func TestWhatIsNotAMentionBelowTheHomeFolderStays(t *testing.T) {
	t.Parallel()
	tail := `Documents\Projects\companies`
	for _, in := range []string{
		`C:\Users\me\Documents\Projects\companies\Lumen`,
		`C:/Users/other/Documents/Projects/companies`,
		`D:\backup\Documents\Projects\companies`,
		`/home/me/Documents/Projects/companies`,
		`Documents/Projects/companies-old/x`,
		`Documents\Projects\companies.bak`,
		`MyDocuments/Projects/companies`,
		`https://example.com/Documents/Projects/companies`,
	} {
		if got, n := RewriteRelative(in, tail, "", `C:\src\personal\ventures`); got != in || n != 0 {
			t.Errorf("rewrote what is not a mention: %q became %q", in, got)
		}
	}
}

// Counting and rewriting agree on any text, and rewriting what was rewritten
// changes nothing when the new place is outside the home folder.
func FuzzRelativeCountAgreesAndRewriteIsIdempotent(f *testing.F) {
	for _, s := range []string{
		"en Documents/Projects/companies/x.", "~/Documents\\Projects\\companies", "%USERPROFILE%\\Documents\\Projects\\companies",
		"C:\\Users\\me\\Documents\\Projects\\companies", "\xffDocuments/Projects/companies", "Documents/Projects/companies/Documents/Projects/companies",
		"see work and ~/work ~\\work", "~/work/~/work",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		// Tails of several names and of one, the case a review found.
		for _, tail := range []string{`Documents\Projects\companies`, "work"} {
			got, n := RewriteRelative(in, tail, "", `C:\src\personal\ventures`)
			if c := CountRelative(in, tail); c != n {
				t.Fatalf("tail %q: CountRelative = %d, RewriteRelative replaced %d, in %q", tail, c, n, in)
			}
			if again, m := RewriteRelative(got, tail, "", `C:\src\personal\ventures`); m != 0 || again != got {
				t.Fatalf("tail %q: a second rewrite replaced %d more in %q", tail, m, got)
			}
		}
	})
}

// A new place on a POSIX system has one spelling, whatever separator the
// mention used.
func TestANewPOSIXPathKeepsItsSlashes(t *testing.T) {
	t.Parallel()
	got, _ := RewriteRelative(`in Documents\Projects\companies\Lumen`, `Documents\Projects\companies`, "", "/srv/ventures")
	if want := `in /srv/ventures\Lumen`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A folder right below the home folder has a one-word tail. Found by an
// independent review: the two separators made the same needle, every mention
// was found twice, and the rewrite cut the text out of order and panicked.
// And a bare "work" is a word, not a path: only an anchor makes it one.
func TestAOneWordTailIsAMentionOnlyAfterAnAnchor(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in, want string
		n        int
	}{
		{"The work is done. See work/plan", "The work is done. See work/plan", 0},
		{"see ~/work and ~\\work\\x", "see C:/src/work and C:\\src\\work\\x", 2},
		{`cd %USERPROFILE%\work`, `cd C:\src\work`, 1},
		{"workshop ~/workshop", "workshop ~/workshop", 0},
	} {
		got, n := RewriteRelative(tc.in, "work", "", `C:\src\work`)
		if got != tc.want || n != tc.n {
			t.Errorf("RewriteRelative(%q) = %q, %d; want %q, %d", tc.in, got, n, tc.want, tc.n)
		}
		if c := CountRelative(tc.in, "work"); c != n {
			t.Errorf("%q: CountRelative = %d, RewriteRelative replaced %d", tc.in, c, n)
		}
	}
}

// A move that stays inside the home folder keeps mentions relative, anchors
// and all.
func TestAMoveInsideTheHomeFolderKeepsMentionsRelative(t *testing.T) {
	t.Parallel()
	got, n := RewriteRelative("see ~/OneDrive/CV and OneDrive\\CV\\x", `OneDrive\CV`, `dev\cv`, `C:\Users\me\dev\cv`)
	if want := "see ~/dev/cv and dev\\cv\\x"; got != want || n != 2 {
		t.Errorf("got %q (%d), want %q (2)", got, n, want)
	}
}
