package plugins

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A call apart is given settings of its own, with one plugin on, over the
// plugins folder of the profile: never the profile's own settings.
func TestCallsApart(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "another's")
	t.Setenv("CLAUDE_CODE_PLUGIN_CACHE_DIR", "another's")
	const market = `{"source":{"repo":"o/m","source":"github"}}`
	profile := t.TempDir()
	if err := os.WriteFile(filepath.Join(profile, "settings.json"), []byte("the owner's"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		do       func(Claude) error
		args     []string
		settings string
	}{
		"install": {func(c Claude) error { return c.Install(t.Context(), profile, Wanted{"a@m", market}) },
			[]string{"install", "a@m", "--scope", "user", "--json"}, `{"enabledPlugins":{"a@m":true},"extraKnownMarketplaces":{"m":` + market + `}}`},
		"with no member of its marketplace": {func(c Claude) error { return c.Install(t.Context(), profile, Wanted{ID: "a@m"}) },
			[]string{"install", "a@m", "--scope", "user", "--json"}, `{"enabledPlugins":{"a@m":true}}`},
		"refresh": {func(c Claude) error { return c.Refresh(t.Context(), profile, Wanted{"a@m", market}) },
			[]string{"marketplace", "update", "m", "--json"}, `{"enabledPlugins":{},"extraKnownMarketplaces":{"m":` + market + `}}`},
		"take out": {func(c Claude) error { return c.TakeOut(t.Context(), profile, "a@m") },
			[]string{"uninstall", "a@m", "--scope", "user", "--keep-data", "--json"}, `{"enabledPlugins":{}}`},
	} {
		c, dir := claude(t)
		c.Clone = 2 * time.Second
		if err := tc.do(c); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		got := calls(t, dir)
		if len(got) != 1 || !slices.Equal(got[0].Args, tc.args) || got[0].Settings != tc.settings {
			t.Errorf("%s: ran %+v", name, got)
			continue
		}
		env := got[0].Env
		if in := env["CLAUDE_CONFIG_DIR"]; filepath.Base(in) != "config" || !strings.HasPrefix(in, c.Dir) {
			t.Errorf("%s: over %s", name, in)
		}
		if env["CLAUDE_CODE_PLUGIN_CACHE_DIR"] != filepath.Join(profile, "plugins") || env["CLAUDE_CODE_PLUGIN_GIT_TIMEOUT_MS"] != "2000" || len(got[0].Login) > 0 {
			t.Errorf("%s: with %v", name, env)
		}
		if left, _ := os.ReadDir(c.Dir); len(left) > 0 {
			t.Errorf("%s: left %v", name, left)
		}
	}

	c, dir := claude(t, `FAKE_SAYS_INSTALL={"outcome":"failed","failureCode":"error_network","message":"https://u:secret@h"}`)
	var f Failed
	if err := c.Install(t.Context(), profile, Wanted{"a@m", market}); !errors.As(err, &f) || f != (Failed{"install", "error_network"}) {
		t.Errorf("%v", err)
	}
	for _, w := range []Wanted{{ID: "--all@m"}, {ID: "a"}, {ID: "a@m", Market: "{"}} {
		if err := c.Install(t.Context(), profile, w); err == nil {
			t.Errorf("%+v was taken", w)
		}
	}
	if n := len(calls(t, dir)); n != 1 {
		t.Errorf("%d calls", n)
	}
}

func TestHere(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "x.zip")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{"": true, dir: true, file: true, filepath.Join(dir, "none"): false, filepath.Join(dir, "none", "1.0.0"): false, "a\x00b": true} {
		if got := (Install{Path: path}).Here(); got != want {
			t.Errorf("%q: %v", path, got)
		}
	}
}

func TestOffers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(rel, text string) string {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	const catalogue = `{"plugins":[{"name":"a","source":"./a"},{"name":"b"}],"renames":{"old":"b"}}`
	write("plugins/marketplaces/m/.claude-plugin/marketplace.json", catalogue)
	write("plugins/marketplaces/one.json", catalogue)
	write("elsewhere/.claude-plugin/marketplace.json", catalogue)
	write("plugins/marketplaces/odd/.claude-plugin/marketplace.json", `{"plugins":{"a":1}}`)
	write("plugins/marketplaces/none/.claude-plugin/marketplace.json", `{}`)
	write("plugins/marketplaces/bare/x", ``)
	var known []string
	for name, at := range map[string]string{"m": "plugins/marketplaces/m", "one": "plugins/marketplaces/one.json", "far": "elsewhere", "odd": "plugins/marketplaces/odd", "none": "plugins/marketplaces/none",
		"bare": "plugins/marketplaces/bare", "gone": "plugins/marketplaces/gone", "all": "plugins/marketplaces", "up": "plugins/marketplaces/../../elsewhere"} {
		known = append(known, `"`+name+`":{"source":{"source":"github","repo":"o/r"},"installLocation":"`+filepath.ToSlash(filepath.Join(dir, filepath.FromSlash(at)))+`"}`)
	}
	known = append(known, `"blank":{"source":{"source":"github","repo":"o/r"}}`)
	write("plugins/known_marketplaces.json", "{"+strings.Join(known, ",")+"}")
	r, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string][2]bool{"a@m": {true, true}, "b@one": {true, true}, "c@m": {false, true}, "old@m": {false, false}, "a@far": {}, "a@odd": {}, "a@none": {}, "a@bare": {}, "a@gone": {},
		"a@all": {}, "a@up": {}, "a@blank": {}, "a@nowhere": {}, "a": {}} {
		if offers, known := r.Offers(id); offers != want[0] || known != want[1] {
			t.Errorf("%s: %v %v", id, offers, known)
		}
	}
	if offers, known := (Records{Copies: map[string]string{"m": filepath.Join(dir, "elsewhere")}}).Offers("a@m"); offers || known {
		t.Error("with no folder of the copies")
	}
}
