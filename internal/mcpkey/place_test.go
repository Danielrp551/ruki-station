package mcpkey

import (
	"errors"
	"testing"
)

// The places are sealed with the keys on one machine and held, on another and
// by another release, against what is there: these bytes do not change.
func TestThePlacesAreAFormat(t *testing.T) {
	t.Parallel()
	for address, want := range map[string]Place{
		"https://21st.dev/api/mcp":                  "v1 origin https://21st.dev:443",
		"HTTPS://Mcp.Example.COM./x?tools=a#f":      "v1 origin https://mcp.example.com:443",
		"https://mcp.example.com:443/other":         "v1 origin https://mcp.example.com:443",
		"https://mcp.example.com:8443/":             "v1 origin https://mcp.example.com:8443",
		"http://127.0.0.1:18777/mcp":                "v1 origin http://127.0.0.1:18777",
		"http://mcp.example.com":                    "v1 origin http://mcp.example.com:80",
		"wss://mcp.example.com/s":                   "v1 origin wss://mcp.example.com:443",
		"https://[::1]/mcp":                         "v1 origin https://[::1]:443",
		"https://user:word@mcp.example.com/mcp?k=v": "v1 origin https://mcp.example.com:443",
	} {
		if got, err := Origin(address); err != nil || got != want {
			t.Errorf("Origin(%q) = %q, %v, want %q", address, got, err, want)
		}
	}
	if got, err := Origin(" https://h/mcp\n"); err != nil || got != "v1 origin https://h:443" {
		t.Errorf("with spaces about it: %q, %v", got, err)
	}
	windows, posix := `C:\Users\me`, "/home/me"
	for _, c := range []struct {
		program string
		args    []string
		home    string
		want    Place
	}{
		{"zotero-mcp", []string{"serve"}, windows, `v1 command ["zotero-mcp","serve"]`},
		{"npx", []string{"-y", "@a/b@latest"}, posix, `v1 command ["npx","-y","@a/b@latest"]`},
		{"npx", nil, windows, `v1 command ["npx"]`},
		{"npx", []string{""}, windows, `v1 command ["npx",""]`},
		{`C:\Users\me\.local\bin\serena.exe`, []string{"--root", "c:/users/ME/dev"}, windows, `v1 command ["Z:\\RUKI-HOME\\.local\\bin\\serena.exe","--root","Z:/RUKI-HOME/dev"]`},
		{"/home/me/.local/bin/serena", []string{"--root=/home/me/dev", "/home/meg/x"}, posix, `v1 command ["/RUKI-HOME/.local/bin/serena","--root=/RUKI-HOME/dev","/home/meg/x"]`},
		{"p", []string{`a"b`, "<&>", "ñ\u2028"}, windows, `v1 command ["p","a\"b","<&>","ñ\u2028"]`},
	} {
		if got, err := Command(c.program, c.args, c.home); err != nil || got != c.want {
			t.Errorf("Command(%q, %q) = %s, %v, want %s", c.program, c.args, got, err, c.want)
		}
	}
}

func TestWhatIsNoPlace(t *testing.T) {
	t.Parallel()
	for _, address := range []string{"", "mcp.example.com/x", "file:///c/x", "https:///x", "ftp://h/x", "https://h:bad/x", "https://"} {
		if p, err := Origin(address); err == nil {
			t.Errorf("Origin(%q) = %s", address, p)
		}
	}
	if _, err := Origin("https://${HOST}/mcp"); !errors.Is(err, ErrReference) {
		t.Errorf("an address with a reference: %v", err)
	}
	for _, c := range [][]string{{"${P}"}, {"p", "--root", "${WORK:-x}"}} {
		if _, err := Command(c[0], c[1:], "/home/me"); !errors.Is(err, ErrReference) {
			t.Errorf("%q: %v", c, err)
		}
	}
	for _, c := range [][]string{{""}, {"p", `Z:\ruki-home\x`}} {
		if p, err := Command(c[0], c[1:], "/home/me"); err == nil {
			t.Errorf("%q = %s", c, p)
		}
	}
}

// One word more, or the same ones cut elsewhere, is another place.
func TestACommandIsAllOfIt(t *testing.T) {
	t.Parallel()
	seen := map[Place][]string{}
	for _, c := range [][]string{{"npx", "a"}, {"npx", "b"}, {"npx", "a", ""}, {"npx a"}, {"npx", "a", "b"}, {"npx", "a b"}, {"npx", `a","b`}, {"NPX", "a"}} {
		p, err := Command(c[0], c[1:], "/home/me")
		if err != nil {
			t.Fatal(err)
		}
		if other, ok := seen[p]; ok {
			t.Errorf("%q and %q are one place", c, other)
		}
		seen[p] = c
	}
}

func TestAPlaceIsSaidForAPerson(t *testing.T) {
	t.Parallel()
	for p, want := range map[Place]string{"v1 origin https://h:443": "https://h:443", `v1 command ["npx","-y","a"]`: "npx -y a", "v2 x": "an unknown place", "v1 command {": "an unknown place"} {
		if got := p.String(); got != want {
			t.Errorf("%q is said %q, want %q", string(p), got, want)
		}
	}
}
