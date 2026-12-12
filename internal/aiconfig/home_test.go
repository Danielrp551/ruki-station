package aiconfig

import (
	"strings"
	"testing"
)

// A home is read in every spelling settings give it, and written back by its
// long name: a home with an 8.3 name, one whose name begins another's, and a
// home with no drive (design 25, R6).
func TestTheHomeInAndOut(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		home Home
		// in is written as declared; out is declared written back.
		in, declared, out string
	}{
		"a path in JSON":                {Home{long: `C:\Users\USER`}, `"C:\\Users\\USER\\a"`, `"Z:\\RUKI-HOME\\a"`, `"C:\\Users\\USER\\a"`},
		"with forward slashes":          {Home{long: `C:\Users\USER`}, `"Read(//c/Users/USER/a)"`, "", `"Read(//c/Users/USER/a)"`},
		"a project's key":               {Home{long: `C:\Users\USER`}, `"projects/C--Users-USER-a"`, "", `"projects/C--Users-USER-a"`},
		"JSON inside JSON":              {Home{long: `C:\Users\USER`}, `"x '{\"p\":\"C:\\\\Users\\\\USER\\\\a\"}'"`, "", `"x '{\"p\":\"C:\\\\Users\\\\USER\\\\a\"}'"`},
		"another home it begins":        {Home{long: `C:\Users\USER`}, `["C:\\Users\\USERDATA\\a","C:/Users/USERDATA"]`, `["C:\\Users\\USERDATA\\a","C:/Users/USERDATA"]`, `["C:\\Users\\USERDATA\\a","C:/Users/USERDATA"]`},
		"its 8.3 name":                  {Home{long: `C:\Users\Person Name`, short: `C:\Users\PERSON~1`}, `"C:\\Users\\PERSON~1\\a"`, `"Z:\\RUKI-HOME\\a"`, `"C:\\Users\\Person Name\\a"`},
		"both, its long one a stem":     {Home{long: `C:\Users\PERSON`, short: `C:\Users\PERSON~1`}, `["C:\\Users\\PERSON~1\\a","C:\\Users\\PERSON\\b"]`, `["Z:\\RUKI-HOME\\a","Z:\\RUKI-HOME\\b"]`, `["C:\\Users\\PERSON\\a","C:\\Users\\PERSON\\b"]`},
		"a short name that is the long": {Home{long: `C:\Users\USER`, short: `c:\users\user`}, `"C:\\Users\\USER\\a"`, `"Z:\\RUKI-HOME\\a"`, `"C:\\Users\\USER\\a"`},
		"a home with no drive":          {Home{long: "/home/me"}, `["/home/me/a","/home/me2/a"]`, "", `["/home/me/a","/home/me2/a"]`},
		"no home in it":                 {Home{long: `C:\Users\USER`}, `{"a":1}`, `{"a":1}`, `{"a":1}`},
	} {
		declared := tc.home.Tokenize(tc.in)
		if tc.declared != "" && declared != tc.declared || tc.declared == "" && !HoldsSentinel(declared) {
			t.Errorf("%s: declared %s", name, declared)
		}
		if out := tc.home.Render(declared); out != tc.out {
			t.Errorf("%s: written back %s, want %s", name, out, tc.out)
		}
	}
	if HomeOf(`C:\nowhere\at all`).long != `C:\nowhere\at all` {
		t.Error("a home that is not there lost its name")
	}
	for text, want := range map[string]bool{`Z:\RUKI-HOME\x`: true, "z:/ruki-home": true, "RUKI": false, "": false} {
		if HoldsSentinel(text) != want {
			t.Errorf("%q: %v", text, !want)
		}
	}
	if s := strings.ToUpper(sentinelName); s != sentinelName {
		t.Errorf("the sentinel's name is compared in capitals: %s", s)
	}
}
