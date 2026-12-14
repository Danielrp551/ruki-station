package station

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/plugins"
)

// fakeInstalls is a Claude Code that installs, as it does: from the copy of
// the marketplace in the plugins folder it is given, what the settings it is
// given have on, and what that needs. FAKE_INSTALLS is the folder of its world:
// what each plugin does there, a line each in <id>, and the calls it was given.
func fakeInstalls(world string, args []string) int {
	dir := os.Getenv("CLAUDE_CODE_PLUGIN_CACHE_DIR")
	var settings struct {
		On map[string]bool `json:"enabledPlugins"`
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "settings.json"))
	if err != nil || json.Unmarshal(data, &settings) != nil || dir == "" {
		return 3
	}
	f, err := os.OpenFile(filepath.Join(world, "calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return 3
	}
	// The note is there by now.
	note, _ := os.ReadFile(filepath.Join(world, "note"))
	tries, _ := os.ReadFile(strings.TrimSpace(string(note)))
	fmt.Fprintf(f, "%s on=%d tries=%s limit=%s\n", strings.Join(args, " "), len(settings.On), regexp.MustCompile(`"tries":\d+`).FindString(string(tries)), os.Getenv("CLAUDE_CODE_PLUGIN_GIT_TIMEOUT_MS"))
	_ = f.Close()
	id := args[1]
	if args[0] == "marketplace" {
		id = "refresh"
	}
	does, _ := os.ReadFile(filepath.Join(world, id))
	for _, line := range strings.Split(strings.TrimSpace(string(does)), "\n") {
		what, with, _ := strings.Cut(line, " ")
		switch what {
		case "fails":
			fmt.Printf(`{"outcome":"failed","failureCode":%q,"message":"https://u:hunter2@h"}`+"\n", with)
			return 1
		case "waits":
			d, _ := time.ParseDuration(with)
			time.Sleep(d)
		case "until": // the test lets it go on
			for range 1200 {
				if _, err := os.Stat(filepath.Join(world, with)); err == nil {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
		case "nothing":
			fmt.Println(`{"outcome":"ok"}`)
			return 0
		case "writes": // another program, meanwhile
			path, text, _ := strings.Cut(with, " ")
			if os.WriteFile(filepath.FromSlash(path), []byte(text), 0o600) != nil {
				return 3
			}
		case "unrecords": // an uninstall, meanwhile, that a look sees
			if recorded(dir, func(m map[string][]plugins.Install) { delete(m, with) }) != nil {
				return 3
			}
			time.Sleep(4 * recordsEvery)
		case "needs":
			if place(dir, with, true) != nil {
				return 3
			}
		case "sees": // the notes as they are by now
			if os.WriteFile(filepath.Join(world, with), tries, 0o600) != nil {
				return 3
			}
		case "goes": // the program, as one that updates itself may: no call after this one begins
			if exe, err := os.Executable(); err != nil || os.Rename(exe, exe+".old") != nil {
				return 3
			}
		}
	}
	switch args[0] {
	case "install":
		err = place(dir, args[1], false)
	case "uninstall":
		err = unplace(dir, args[1])
	}
	if err != nil {
		return 3
	}
	fmt.Println(`{"outcome":"ok"}`)
	return 0
}

func place(dir, id string, auto bool) error {
	name, market, _ := strings.Cut(id, "@")
	files := filepath.Join(dir, "cache", market, name, "1.0.0")
	if err := os.MkdirAll(files, 0o700); err != nil {
		return err
	}
	return recorded(dir, func(m map[string][]plugins.Install) {
		m[id] = []plugins.Install{{Scope: "user", Version: "1.0.0", At: time.Now().Format(time.RFC3339Nano), Path: files, Auto: auto}}
	})
}

func unplace(dir, id string) error {
	name, market, _ := strings.Cut(id, "@")
	if err := os.WriteFile(filepath.Join(dir, "cache", market, name, "1.0.0", ".orphaned_at"), []byte(fmt.Sprint(time.Now().UnixMilli())), 0o600); err != nil {
		return err
	}
	return recorded(dir, func(m map[string][]plugins.Install) { delete(m, id) })
}

func recorded(dir string, do func(map[string][]plugins.Install)) error {
	r, err := plugins.Read(filepath.Dir(dir))
	if err != nil {
		return err
	}
	do(r.Installed)
	data, err := json.Marshal(map[string]any{"version": 2, "plugins": r.Installed})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "installed_plugins.json"), data, 0o600)
}

// installing is a machine whose scheduled cycle is over the profile work,
// which has a, b and c of the marketplace m on, with a copy of it there.
type installing struct {
	Station
	t     *testing.T
	world string
	dir   string // work's
}

func newInstalling(t *testing.T) installing {
	t.Helper()
	all := members(`"a@m":true,"b@m":true,"c@m":true`, "m")
	p := installing{t: t, world: t.TempDir(), Station: pluginStation(t, map[string]string{"": "{}", "default": "{}", "work": all, "work-2": "{}"})}
	p.dir = filepath.Dir(settingsOf(p.Station, "work"))
	p.known(`"m":` + fmt.Sprintf(gh, "m"))
	p.offers("a", "b", "c")
	_, machine, err := p.ConfigDeclarations()
	if err != nil {
		t.Fatal(err)
	}
	root, err := p.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(root, "machines", machine, "apply.json"), `{"loop":["work"]}`)
	p.write(filepath.Join(p.run().Dir, "state.json"), `{"version":1,"state":{},"applied":"2026-12-13T00:00:00Z"}`)
	p.write(filepath.Join(p.run().Dir, "seen"), "")
	p.write(filepath.Join(p.world, "note"), notedPath(p.run()))
	return p
}

func (p installing) run() apply.Run {
	p.t.Helper()
	r, err := p.ProfileRun("work", "claude")
	if err != nil {
		p.t.Fatal(err)
	}
	return r
}

func (p installing) write(path, text string) {
	p.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		p.t.Fatal(err)
	}
}

// known writes the marketplaces that the profile has met as Claude Code does:
// indented, the kind of a source before the rest of it, each with its copy where
// it keeps them.
func (p installing) known(members string) {
	p.t.Helper()
	var known map[string]struct {
		Source struct {
			Source string `json:"source"`
			Repo   string `json:"repo,omitempty"`
			Path   string `json:"path,omitempty"`
		} `json:"source"`
		Copy string `json:"installLocation"`
		At   string `json:"lastUpdated"`
	}
	if err := json.Unmarshal([]byte("{"+members+"}"), &known); err != nil {
		p.t.Fatal(err)
	}
	for name, m := range known {
		m.Copy, m.At = filepath.Join(p.dir, "plugins", "marketplaces", name), "2026-12-13T06:01:56.034Z"
		known[name] = m
	}
	data, _ := json.MarshalIndent(known, "", "  ")
	p.write(filepath.Join(p.dir, "plugins", "known_marketplaces.json"), string(data))
}

func (p installing) catalogue(names ...string) (path, text string) {
	var each []string
	for _, n := range names {
		each = append(each, fmt.Sprintf(`{"name":%q}`, n))
	}
	return filepath.Join(p.dir, "plugins", "marketplaces", "m", ".claude-plugin", "marketplace.json"), `{"plugins":[` + strings.Join(each, ",") + `]}`
}

func (p installing) offers(names ...string) {
	p.t.Helper()
	path, text := p.catalogue(names...)
	p.write(path, text)
}

// does says what becomes of a call for the plugin id, or for a refresh.
func (p installing) does(id string, lines ...string) {
	p.t.Helper()
	p.write(filepath.Join(p.world, id), strings.Join(lines, "\n"))
}

// settings writes work's settings file, and its layer too.
func (p installing) settings(text string, layer bool) {
	p.t.Helper()
	writeOld(p.t, settingsOf(p.Station, "work"), text)
	if layer {
		root, err := p.Config().Root()
		if err != nil {
			p.t.Fatal(err)
		}
		writeOld(p.t, filepath.Join(root, "profiles", "work", "settings.json"), text)
	}
}

func (p installing) claude() plugins.Claude {
	p.t.Helper()
	exe, err := os.Executable()
	if err != nil {
		p.t.Fatal(err)
	}
	return plugins.Claude{Exe: exe, Dir: p.PluginCalls(), Env: []string{"FAKE_INSTALLS=" + p.world}}
}

// another is the program exe at a path of its own. On Windows it is a copy: a
// link to a program that runs cannot be taken out. Elsewhere it is a link: a
// copy may be found open for writing by what another test starts.
func (p installing) another(exe string) string {
	p.t.Helper()
	to := filepath.Join(p.world, "claude.exe")
	if runtime.GOOS != "windows" {
		if err := os.Link(exe, to); err != nil {
			p.t.Fatal(err)
		}
		return to
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o600); err != nil {
		p.t.Fatal(err)
	}
	return to
}

// turn is one of the scheduled cycle's, a cycle that began ago; calls are what
// Claude Code was asked in it.
func (p installing) turn(ago time.Duration) (out Installs, calls []string) {
	p.t.Helper()
	told := 0
	asked := 0
	if err := p.InstallLoop(p.t.Context(), time.Now().Add(-ago), p.claude(), func(ctx context.Context) error {
		last, ok := ctx.Deadline()
		if asked++; !ok || asked > 1 || time.Until(last) > 3*time.Minute {
			p.t.Errorf("asked %d times, with until %v", asked, last)
		}
		return nil
	}, func(i Installs) { out = i; told++ }); err != nil || told > 1 {
		p.t.Fatalf("told %d times: %v", told, err)
	}
	if calls = p.calls(); asked > 0 && len(calls) == 0 {
		p.t.Error("asked whether it can be, with nothing to do")
	}
	return out, calls
}

func (p installing) noted() noted {
	p.t.Helper()
	n, err := notedOf(p.run())
	if err != nil {
		p.t.Fatal(err)
	}
	return n
}

// calls are what Claude Code was asked since the last time.
func (p installing) calls() []string {
	p.t.Helper()
	path := filepath.Join(p.world, "calls")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	if err := os.Remove(path); err != nil {
		p.t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func whole(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// later has every last try that long before.
func (p installing) later(d time.Duration) {
	p.t.Helper()
	n := p.noted()
	for id, t := range n.Tries {
		t.At = t.At.Add(-d)
		n.Tries[id] = t
	}
	for id, l := range n.Out {
		l.At = l.At.Add(-d)
		n.Out[id] = l
	}
	if err := n.keep(p.run(), slices.Concat(slices.Collect(maps.Keys(n.Tries)), slices.Collect(maps.Keys(n.Out)))...); err != nil {
		p.t.Fatal(err)
	}
}

func ready(context.Context) error { return nil }

func left(i Installs) string {
	var out []string
	for _, l := range i.Left {
		out = append(out, fmt.Sprintf("%s %s%d %s", l.ID, l.Hurdle, l.Tries, l.Code))
	}
	return strings.Join(out, "; ")
}

// What is on and not there is installed, one call for each, with nothing on
// but that one: no record, or a record with no files. Nothing is done twice.
func TestInstallLoop(t *testing.T) {
	t.Parallel()
	p := newInstalling(t)
	file := whole(t, settingsOf(p.Station, "work"))
	here := filepath.Join(p.dir, "here")
	p.write(filepath.Join(here, "x"), "")
	p.write(filepath.Join(p.dir, "plugins", "installed_plugins.json"), fmt.Sprintf(
		`{"version":2,"plugins":{"a@m":[{"scope":"user","version":"0.9","installPath":%q}],"b@m":[{"scope":"user","version":"1","installPath":%q}],"c@m":[{"scope":"project","projectPath":"p","version":"1","installPath":%q}]}}`,
		filepath.Join(p.dir, "gone"), here, here))
	out, calls := p.turn(0)
	if out.Profile != "work" || out.Err != nil || !slices.Equal(out.Done, []Brought{{"a@m", "1.0.0"}, {"c@m", "1.0.0"}}) || len(out.Left)+len(out.Undone) > 0 {
		t.Errorf("%+v", out)
	}
	if want := []string{`install a@m --scope user --json on=1 tries="tries":1 limit=60000`, `install c@m --scope user --json on=1 tries="tries":1 limit=60000`}; !slices.Equal(calls, want) {
		t.Errorf("asked %q", calls)
	}
	if whole(t, settingsOf(p.Station, "work")) != file {
		t.Error("the settings file was written")
	}
	if len(p.noted().Tries) > 0 {
		t.Errorf("remembered: %v", p.noted().Tries)
	}
	if out, calls = p.turn(0); len(calls)+len(out.Done)+len(out.Left) > 0 || out.Profile != "work" {
		t.Errorf("again: %+v, %q", out, calls)
	}
}

func either(a, b string) string {
	return `{"generation":0,"values":[{"value":` + a + `},{"value":` + b + `}]}`
}

// What is in the way of each is told apart, and only what can be installed is
// tried.
func TestWhatIsMissing(t *testing.T) {
	t.Parallel()
	const on = `"a@m":true`
	source := fmt.Sprintf(gh, "m")
	itself := `{"autoUpdate":true,"source":{"repo":"o/m","source":"github"}}`
	for name, tc := range map[string]struct {
		file, layer, known string // the second as the file, when ""
		offers             string
		want               string
	}{
		"installable":                    {file: members(on, "m"), want: "a@m "},
		"off":                            {file: members(`"a@m":false`, "m")},
		"on here alone":                  {file: members(on, "m"), layer: members("", "m")},
		"off in the group":               {file: members(on, "m"), layer: members(`"a@m":false`, "m")},
		"not here yet":                   {file: members("", "m"), layer: members(on, "m")},
		"of no marketplace":              {file: members(`"a@builtin":true`, "m")},
		"a name that is not plain":       {file: members(`"a b@m":true,"--all@m":true`, "m"), want: "--all@m name; a b@m name"},
		"undeclared":                     {file: members(on), want: "a@m undeclared"},
		"in conflict in the group":       {file: members(on, "m"), layer: `{"$ruki":{"conflicts":{"/enabledPlugins/a@m":` + either("true", "false") + `}},"extraKnownMarketplaces":{"m":` + source + `}}`},
		"whose marketplace is":           {file: members(on, "m"), layer: `{"$ruki":{"conflicts":{"/extraKnownMarketplaces/m":` + either(source, fmt.Sprintf(gh, "z")) + `}},"enabledPlugins":{` + on + `}}`, want: "a@m marketplace"},
		"undeclared here":                {file: members(on), layer: members(on, "m"), want: "a@m marketplace"},
		"declared here alone":            {file: members(on, "m"), layer: members(on), want: "a@m marketplace"},
		"from elsewhere than the group":  {file: members(on, "m"), layer: `{"enabledPlugins":{` + on + `},"extraKnownMarketplaces":{"m":` + fmt.Sprintf(gh, "z") + `}}`, want: "a@m marketplace"},
		"never met":                      {file: members(on, "m"), known: " ", want: "a@m session"},
		"met from elsewhere":             {file: members(on, "m"), known: `"m":` + fmt.Sprintf(gh, "z"), want: "a@m session"},
		"a folder":                       {file: `{"enabledPlugins":{` + on + `},"extraKnownMarketplaces":{"m":{"source":{"path":"C:\\d","source":"directory"}}}}`},
		"met as a folder":                {file: members(on, "m"), known: `"m":{"source":{"path":"C:\\d","source":"directory"}}`},
		"not in its copy":                {file: members(on, "m"), offers: "z", want: "a@m copy"},
		"not in its copy, which updates": {file: `{"enabledPlugins":{` + on + `},"extraKnownMarketplaces":{"m":` + itself + `}}`, offers: "z", want: "a@m stale"},
		"the official one":               {file: members(`"o@claude-plugins-official":true`), known: `"claude-plugins-official":{"source":{"repo":"anthropics/claude-plugins-official","source":"github"}}`, want: "o@claude-plugins-official "},
		"the official one, which declares otherwise": {file: members(`"o@claude-plugins-official":true`, "claude-plugins-official"), layer: `{"enabledPlugins":{"o@claude-plugins-official":true},"extraKnownMarketplaces":{"claude-plugins-official":` + fmt.Sprintf(gh, "z") + `}}`,
			known: `"claude-plugins-official":` + fmt.Sprintf(gh, "claude-plugins-official"), want: "o@claude-plugins-official marketplace"},
		"the official one, in conflict": {file: members(`"o@claude-plugins-official":true`), layer: `{"$ruki":{"conflicts":{"/extraKnownMarketplaces/claude-plugins-official":` + either(source, fmt.Sprintf(gh, "z")) + `}},"enabledPlugins":{"o@claude-plugins-official":true}}`,
			known: `"claude-plugins-official":` + fmt.Sprintf(gh, "claude-plugins-official"), want: "o@claude-plugins-official marketplace"},
		"the official one, never met": {file: members(`"o@claude-plugins-official":true`), want: "o@claude-plugins-official session"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newInstalling(t)
			p.settings(tc.file, true)
			if tc.layer != "" {
				p.settings(tc.layer, true)
				p.settings(tc.file, false)
			}
			if tc.known != "" {
				p.known(strings.TrimSpace(tc.known))
			} else {
				p.known(`"m":` + source)
			}
			if tc.offers != "" {
				p.offers(tc.offers)
			}
			// What the official one's copy has is the install's to fetch.
			p.write(filepath.Join(p.dir, "plugins", "marketplaces", "claude-plugins-official", ".claude-plugin", "marketplace.json"), `{"plugins":[{"name":"z"}]}`)
			list, err := missing(p.run())
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, m := range list {
				got = append(got, m.ID+" "+string(m.Hurdle)+map[bool]string{true: "stale", false: ""}[m.Stale])
			}
			if s := strings.Join(got, "; "); s != tc.want {
				t.Errorf("%q, and not %q", s, tc.want)
			}
			if _, calls := p.turn(0); (len(calls) > 0) != (strings.HasSuffix(tc.want, "@m ") || strings.HasSuffix(tc.want, "official ") || strings.HasSuffix(tc.want, "stale")) {
				t.Errorf("asked %q", calls)
			}
		})
	}
}

// One that fails is tried again after a wait that grows, whatever the clock
// does; its code is kept, and no text of Claude Code's.
func TestTriesWait(t *testing.T) {
	t.Parallel()
	p := newInstalling(t)
	p.settings(members(`"a@m":true,"b@m":true`, "m"), true)
	p.does("a@m", "fails error_network")
	p.does("b@m", "nothing")
	out, calls := p.turn(0)
	if left(out) != "a@m 1 error_network; b@m 1 not_there" || len(calls) != 2 || out.Err != nil {
		t.Fatalf("%+v, %q", out, calls)
	}
	since := p.noted().Tries["a@m"].Since
	if data := whole(t, notedPath(p.run())); strings.Contains(data, "hunter2") || since.IsZero() {
		t.Errorf("kept %s", data)
	}
	for i, wait := range []time.Duration{15 * time.Minute, time.Hour, 4 * time.Hour, 24 * time.Hour, 24 * time.Hour} {
		p.later(wait - time.Minute)
		if _, calls = p.turn(0); len(calls) > 0 {
			t.Errorf("try %d came a minute early", i+2)
		}
		p.later(time.Minute)
		if out, calls = p.turn(0); len(calls) != 2 || out.Left[0].Tries != i+2 || !out.Left[0].Since.Equal(since) {
			t.Errorf("try %d: %+v, %q", i+2, out, calls)
		}
	}
	p.later(-48 * time.Hour) // the clock was ahead then
	n := p.noted()
	for id, t := range n.Tries {
		t.Since = time.Now().Add(48 * time.Hour)
		n.Tries[id] = t
	}
	if err := n.keep(p.run(), "a@m", "b@m"); err != nil {
		t.Fatal(err)
	}
	if out, calls = p.turn(0); len(calls) != 2 || out.Left[0].Since.After(time.Now()) {
		t.Errorf("with the last try yet to come: %+v, %q", out, calls)
	}
	// Those tried least go first, and what is no longer missing is forgotten.
	p.settings(members(`"a@m":true,"b@m":true,"c@m":true`, "m"), true)
	p.later(25 * time.Hour)
	p.does("a@m", "")
	p.does("b@m", "needs a@m")
	if out, calls = p.turn(0); len(calls) < 2 || !strings.HasPrefix(calls[0], "install c@m") || len(out.Left) > 0 || len(p.noted().Tries) > 0 {
		t.Errorf("%+v, %q", out, calls)
	}
	// Notes that do not read are begun again.
	p.settings(members(`"d@m":true`, "m"), true)
	p.offers("d")
	p.write(notedPath(p.run()), "\x00\x00")
	if out, _ = p.turn(0); !slices.Equal(out.Done, []Brought{{"d@m", "1.0.0"}}) {
		t.Errorf("%+v", out)
	}
}

// The owner may turn one off, or uninstall it, while it comes: it stays as
// they left it, and an uninstall is one by what the records say.
func TestTheOwnerMeanwhile(t *testing.T) {
	t.Parallel()
	file := func(p installing) string { return filepath.ToSlash(settingsOf(p.Station, "work")) }
	p := newInstalling(t)
	p.settings(members(`"a@m":true`, "m"), true)
	off := members(`"a@m":false`, "m")
	p.does("a@m", "writes "+file(p)+" "+off)
	out, calls := p.turn(0)
	if len(calls) != 1 || len(out.Left)+len(out.Undone) > 0 || whole(t, settingsOf(p.Station, "work")) != off {
		t.Errorf("turned off: %+v, %q", out, calls)
	}
	if n := p.noted(); len(n.Tries)+len(n.Needs)+len(n.Out) > 0 {
		t.Errorf("turned off, and remembered: %+v", n)
	}
	// With the record of one whose files are gone, and that came or did not.
	for _, ends := range []string{"", "fails error_network"} {
		p = newInstalling(t)
		p.settings(members(`"a@m":true`, "m"), true)
		p.write(filepath.Join(p.dir, "plugins", "installed_plugins.json"), fmt.Sprintf(`{"version":2,"plugins":{"a@m":[{"scope":"user","version":"1","installedAt":"then","installPath":%q}]}}`, filepath.Join(p.dir, "gone")))
		p.does("a@m", "writes "+file(p)+" "+off, ends)
		if out, calls = p.turn(0); len(calls) != 1 || (len(out.Done) == 1) != (ends == "") || len(out.Left) > 0 || out.Err != nil {
			t.Errorf("turned off, %q: %+v, %q", ends, out, calls)
		}
		if n := p.noted(); len(n.Tries)+len(n.Needs)+len(n.Out) > 0 {
			t.Errorf("turned off, %q, and remembered: %+v", ends, n)
		}
	}

	// Its record goes with an uninstall, and is taken out again: what the
	// engine knows one by. With the member alone gone, as a session with an old
	// copy of the file writes it, nobody uninstalled it.
	gone := members("", "m")
	for _, uninstalled := range []bool{true, false} {
		p = newInstalling(t)
		p.settings(members(`"a@m":true`, "m"), true)
		p.write(filepath.Join(p.dir, "plugins", "installed_plugins.json"), fmt.Sprintf(`{"version":2,"plugins":{"a@m":[{"scope":"user","version":"1","installedAt":"then","installPath":%q}]}}`, filepath.Join(p.dir, "gone")))
		does := []string{"writes " + file(p) + " " + gone}
		if uninstalled {
			does = append(does, "unrecords a@m")
		}
		p.does("a@m", does...)
		out, calls = p.turn(0)
		r, err := plugins.Read(p.dir)
		if err != nil || out.Err != nil || len(p.noted().Tries) > 0 {
			t.Fatalf("%+v, %v", out, err)
		}
		if uninstalled && (len(calls) != 2 || !strings.HasPrefix(calls[1], "uninstall a@m --scope user --keep-data --json on=0") || !slices.Equal(out.Undone, []string{"a@m"}) || len(out.Done)+len(r.Installed["a@m"]) > 0 || r.Left["a@m"].IsZero()) {
			t.Errorf("uninstalled: %+v, %q, %+v", out, calls, r)
		}
		if !uninstalled && (len(calls) != 1 || len(out.Undone) > 0 || len(r.Installed["a@m"]) != 1) {
			t.Errorf("gone from the file alone: %+v, %q, %+v", out, calls, r)
		}
	}

	// With the next one, turned off before its call, nothing is asked.
	p = newInstalling(t)
	p.does("a@m", "writes "+file(p)+" "+members(`"a@m":true,"b@m":false,"c@m":true`, "m"))
	if out, calls = p.turn(0); len(calls) != 2 || !strings.HasPrefix(calls[1], "install c@m") || len(out.Done) != 2 || len(p.noted().Tries) > 0 {
		t.Errorf("%+v, %q, %+v", out, calls, p.noted())
	}
}

// What a marketplace's copy does not have is fetched again by itself only when
// its author is trusted, as a part of the try.
func TestACopyThatIsBehind(t *testing.T) {
	t.Parallel()
	p := newInstalling(t)
	p.settings(strings.Replace(members(`"a@m":true`, "m"), `{"source"`, `{"autoUpdate":true,"source"`, 1), true)
	p.offers("z")
	out, calls := p.turn(0)
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "marketplace update m --json on=0") || left(out) != "a@m 1 not_offered" {
		t.Errorf("%+v, %q", out, calls)
	}
	if out, calls = p.turn(0); len(calls) > 0 || left(out) != "a@m 1 not_offered" {
		t.Errorf("fetched again at once: %+v, %q", out, calls)
	}
	p.later(time.Hour)
	p.does("refresh", "fails error_network")
	if out, calls = p.turn(0); len(calls) != 1 || left(out) != "a@m 2 error_network" {
		t.Errorf("%+v, %q", out, calls)
	}
	p.later(time.Hour)
	path, text := p.catalogue("a")
	p.does("refresh", "writes "+filepath.ToSlash(path)+" "+text)
	if out, calls = p.turn(0); len(calls) != 2 || !strings.HasPrefix(calls[1], "install a@m") || len(out.Done) != 1 {
		t.Errorf("%+v, %q", out, calls)
	}
}

// A turn ends when its time does, or with a program that cannot be run, which
// is no try; a call that outlives it is one, and is let finish.
func TestWhatEndsATurn(t *testing.T) {
	t.Parallel()
	p := newInstalling(t)
	if out, calls := p.turn(taskTime - callTime + time.Second); len(calls) > 0 || left(out) != "a@m 0 ; b@m 0 ; c@m 0 " || out.Err != nil {
		t.Errorf("with no time: %+v, %q", out, calls)
	}
	if _, calls := p.turn(taskTime - callTime - 90*time.Second); len(calls) != 3 {
		t.Errorf("with some: %q", calls)
	}

	p = newInstalling(t)
	old := errors.New("too old")
	asked := 0
	var out Installs
	loop := func(c plugins.Claude, err error) {
		t.Helper()
		if err := p.InstallLoop(t.Context(), time.Now(), c, func(context.Context) error { asked++; return err }, func(i Installs) { out = i }); err != nil {
			t.Fatal(err)
		}
	}
	if loop(p.claude(), old); !errors.Is(out.Err, old) || asked != 1 || len(p.calls()) > 0 || out.Left[0].Tries != 0 {
		t.Errorf("a Claude Code too old: %+v, asked %d times", out, asked)
	}
	// The time may be over once it is known whether it can be asked.
	if err := p.InstallLoop(t.Context(), time.Now().Add(-(taskTime - callTime - time.Second)), p.claude(), func(context.Context) error { time.Sleep(1500 * time.Millisecond); return nil }, func(i Installs) { out = i }); err != nil || len(p.calls()) > 0 || out.Err != nil || len(out.Left) != 3 {
		t.Errorf("with no time by then: %+v, %v", out, err)
	}
	none := p.claude()
	none.Exe = filepath.Join(p.world, "none.exe")
	asked = 0
	if out, _ := installMissing(t.Context(), p.run(), none, func() error { asked++; return nil }); asked != 1 || !errors.Is(out.Err, plugins.ErrNotBegun) {
		t.Errorf("it went on after %v: %d times", out.Err, asked)
	}
	if loop(none, nil); !errors.Is(out.Err, plugins.ErrNotBegun) || out.Left[0].Tries != 0 || len(out.Left) != 3 {
		t.Errorf("a program that is not there: %+v", out)
	}
	// Each outlives its call here, and the next is begun all the same.
	slow := p.claude()
	slow.Most = 300 * time.Millisecond
	ids := []string{"a@m", "b@m", "c@m"}
	for _, id := range ids {
		p.does(id, "until go "+id)
	}
	if loop(slow, nil); out.Err != nil || left(out) != "a@m 1 ; b@m 1 ; c@m 1 " || len(out.Done) > 0 {
		t.Errorf("slow ones: %+v", out)
	}
	for _, id := range ids { // one at a time, as they write one file
		p.write(filepath.Join(p.world, "go "+id), "")
		for range 600 {
			if list, err := missing(p.run()); err == nil && !slices.ContainsFunc(list, func(m Missing) bool { return m.ID == id }) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	if loop(p.claude(), nil); len(out.Left)+len(out.Done) > 0 {
		t.Errorf("after it ended by itself: %+v", out)
	}
	// With no note there is no call.
	p = newInstalling(t)
	if err := os.MkdirAll(filepath.Join(notedPath(p.run()), "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if loop(p.claude(), nil); out.Err == nil || len(p.calls()) > 0 {
		t.Errorf("with no note: %+v", out)
	}
}

// The loop is over the profiles it is told to, each applied whole once, and
// says nothing of one that does not read.
func TestWhoseInstalls(t *testing.T) {
	t.Parallel()
	p := newInstalling(t)
	state := filepath.Join(p.run().Dir, "state.json")
	kept := whole(t, state)
	told := func() (n int) {
		t.Helper()
		if err := p.InstallLoop(t.Context(), time.Now(), p.claude(), ready, func(Installs) { n++ }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for what, spoil := range map[string]func(){
		"never applied":            func() { _ = os.Remove(state) },
		"records that do not read": func() { p.write(filepath.Join(p.dir, "plugins", "installed_plugins.json"), "{") },
		"settings that do not":     func() { p.write(settingsOf(p.Station, "work"), "{") },
	} {
		p.write(state, kept)
		p.write(filepath.Join(p.dir, "plugins", "installed_plugins.json"), `{"version":2,"plugins":{}}`)
		p.settings(members(`"a@m":true`, "m"), true)
		if spoil(); told() > 0 || len(p.calls()) > 0 {
			t.Errorf("%s: told of it", what)
		}
	}
	// With the time over nothing is asked, and nothing counts as tried.
	p = newInstalling(t)
	over, stop := context.WithCancel(t.Context())
	stop()
	var out Installs
	if err := p.InstallLoop(over, time.Now(), p.claude(), ready, func(i Installs) { out = i }); err != nil || len(p.calls()) > 0 || len(out.Left) != 3 || out.Left[0].Tries != 0 {
		t.Errorf("%+v, %v", out, err)
	}
}

// At the owner's word one is installed now in each profile applied here, its
// marketplace fetched again first, whatever its tries and its copy.
func TestInstallPlugin(t *testing.T) {
	t.Parallel()
	p := newInstalling(t)
	p.settings(members(`"a@m":true,"u@u":true`, "m"), true)
	p.offers("z")
	p.does("refresh", "fails error_network")
	// work-2 is applied by nobody here: it is not this program's to install in.
	writeOld(t, settingsOf(p.Station, "work-2"), members(`"a@m":true`, "m"))
	root, err := p.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(root, "profiles", "work-2", "settings.json"), members(`"a@m":true`, "m"))
	p.write(filepath.Join(p.UserHome, ".claude-work-2", "plugins", "known_marketplaces.json"), whole(t, filepath.Join(p.dir, "plugins", "known_marketplaces.json")))
	var got []Placed
	install := func(id string) error {
		got = nil
		return p.InstallPlugin(t.Context(), p.claude(), id, func(i Placed) { got = append(got, i) })
	}
	if err := install("a@m"); err != nil || len(got) != 1 || got[0].Profile != "work" || got[0].Code != "error_network" || got[0].Tries != 1 || got[0].Did.Version != "" {
		t.Errorf("%+v, %v", got, err)
	}
	p.does("refresh", "")
	if err := install("a@m"); err != nil || got[0].Code != NotOffered || got[0].Tries != 2 {
		t.Errorf("%+v, %v", got, err)
	}
	p.calls()
	path, text := p.catalogue("a")
	p.does("refresh", "writes "+filepath.ToSlash(path)+" "+text)
	if err := install("a@m"); err != nil || got[0].Did.Version != "1.0.0" || got[0].Err != nil {
		t.Errorf("%+v, %v", got, err)
	}
	if calls := p.calls(); len(calls) != 2 || !strings.HasSuffix(calls[0], "limit=600000") || !strings.HasSuffix(calls[1], "limit=600000") {
		t.Errorf("asked %q", calls)
	}
	if err := install("a@m"); !errors.Is(err, ErrNotMissing) {
		t.Errorf("there already: %v", err)
	}
	if err := install("u@u"); err != nil || got[0].Hurdle != Undeclared || len(p.calls()) > 0 {
		t.Errorf("whose marketplace waits: %+v, %v", got, err)
	}

	// What is said of each tells whose it is, and a record with no files from none.
	uses := func(id string) map[string]PluginUse {
		t.Helper()
		report, err := p.Plugins()
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]PluginUse{}
		for _, s := range report.Plugins {
			for _, u := range s.Uses {
				if s.ID == id {
					out[u.Profile] = u
				}
			}
		}
		return out
	}
	p.settings(members(`"a@m":true,"b@m":true`, "m"), true)
	if err := os.RemoveAll(filepath.Join(p.dir, "plugins", "cache")); err != nil {
		t.Fatal(err)
	}
	a, b := uses("a@m"), uses("b@m")
	if m := a["work"].Missing; m == nil || !m.Cycle || !m.Applied || !a["work"].NoFiles {
		t.Errorf("in the loop, with a record and no files: %+v", a["work"])
	}
	if m := a["work-2"].Missing; m == nil || m.Cycle || m.Applied || a["work-2"].NoFiles {
		t.Errorf("applied by nobody, with no record: %+v", a["work-2"])
	}
	if b["work"].Missing == nil || b["work"].NoFiles {
		t.Errorf("with no record: %+v", b["work"])
	}
	// In the loop, and not applied yet: no cycle installs in it.
	if err := os.Remove(filepath.Join(p.run().Dir, "seen")); err != nil {
		t.Fatal(err)
	}
	if m := uses("a@m")["work"].Missing; m == nil || m.Cycle || m.Applied {
		t.Errorf("never applied: %+v", m)
	}
}

// What a call brings of others, as one needs it, and that is off here, or in no
// layer, leaves no record: it would be taken for an install, or keep an
// uninstall from being one. What was here keeps its own, and what is on stays.
func TestWhatAnotherNeeds(t *testing.T) {
	t.Parallel()
	const own = `{"version":2,"plugins":{"n@m":[{"scope":"user","version":"1","installedAt":"then"}]}}`
	for name, tc := range map[string]struct {
		file, layer string // the second as the file, when ""
		records     string // at the look before, when looked
		looked, now string
		taken, kept bool // the record of n@m
		needs       bool
	}{
		"off here":                       {file: `"a@m":true,"n@m":false`, taken: true, needs: true},
		"in no layer":                    {file: `"a@m":true`, taken: true, needs: true},
		"on here":                        {file: `"a@m":true,"n@m":true`, kept: true},
		"on here alone":                  {file: `"a@m":true,"n@m":true`, layer: `"a@m":true`, kept: true},
		"off here, with a record of its": {file: `"a@m":true,"n@m":false`, now: own, kept: true, needs: true},
		"lost by the file alone":         {file: `"a@m":true`, layer: `"a@m":true,"n@m":true`, kept: true, needs: true},
		"uninstalled since the look":     {file: `"a@m":true`, layer: `"a@m":true,"n@m":true`, looked: "n@m", now: `{"version":2,"plugins":{}}`, taken: true, needs: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newInstalling(t)
			p.settings(members(tc.file, "m"), true)
			if tc.layer != "" {
				p.settings(members(tc.layer, "m"), true)
				p.settings(members(tc.file, "m"), false)
			}
			if tc.now != "" {
				p.write(filepath.Join(p.dir, "plugins", "installed_plugins.json"), tc.now)
			}
			if tc.looked != "" {
				p.write(filepath.Join(p.run().Dir, "state.json"), `{"version":1,"state":{"plugins":{"installed":{"`+tc.looked+`":"at then"}}},"applied":"2026-12-13T00:00:00Z"}`)
			}
			p.offers("a", "n")
			p.does("a@m", "needs n@m")
			out, calls := p.turn(0)
			if tc.file == `"a@m":true,"n@m":true` {
				if len(out.Left) > 0 {
					t.Errorf("%+v", out)
				}
			} else if !slices.Equal(out.Done, []Brought{{"a@m", "1.0.0"}}) {
				t.Errorf("%+v", out)
			}
			r, err := plugins.Read(p.dir)
			if err != nil {
				t.Fatal(err)
			}
			if took := len(calls) == 2 && strings.HasPrefix(calls[1], "uninstall n@m"); took != tc.taken || (len(r.Installed["n@m"]) == 1) != tc.kept || len(r.Installed["a@m"]) != 1 {
				t.Errorf("%q, %+v", calls, r.Installed)
			}
			if n := p.noted().Needs["a@m"].IDs; slices.Equal(n, []string{"n@m"}) != tc.needs || !tc.needs && len(n) > 0 {
				t.Errorf("noted that it needs %q", n)
			}
			if (len(out.Unloaded) == 1 && slices.Equal(out.Unloaded[0].Needs, []string{"n@m"})) != tc.needs {
				t.Errorf("not loaded: %+v", out.Unloaded)
			}
			report, err := p.Plugins()
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range report.Plugins {
				for _, u := range s.Uses {
					if s.ID == "a@m" && u.Profile == "work" && (len(u.Needs) == 1) != tc.needs {
						t.Errorf("said: %+v", u)
					}
				}
			}
			// Once it is on, nothing is in the way.
			p.settings(members(`"a@m":true,"n@m":true`, "m"), true)
			if out, _ = p.turn(0); len(out.Unloaded)+len(out.Left) > 0 {
				t.Errorf("once it is on: %+v", out)
			}
		})
	}
}

// A moment with no file of the records is one in which it is being written,
// and no record went.
func TestRecordsBeingWritten(t *testing.T) {
	t.Parallel()
	p := newInstalling(t)
	records := filepath.Join(p.dir, "plugins", "installed_plugins.json")
	p.write(records, `{"version":2,"plugins":{"z@m":[{"scope":"user","version":"1.0.0","installedAt":"then"}]}}`)
	for what, do := range map[string]func() error{
		"no file": func() error {
			if err := os.Rename(records, records+".old"); err != nil {
				return err
			}
			time.Sleep(3 * recordsEvery)
			return os.Rename(records+".old", records)
		},
		"cut": func() error {
			kept := whole(t, records)
			p.write(records, kept[:20])
			time.Sleep(3 * recordsEvery)
			p.write(records, kept)
			return nil
		},
	} {
		if began, went, err := wentMeanwhile(p.dir, nil, do); len(began) != 1 || len(went) > 0 || err != nil {
			t.Errorf("%s: began %v, went %v, %v", what, began, went, err)
		}
	}
	// Nor does it say anything as the call begins.
	if err := os.Rename(records, records+".old"); err != nil {
		t.Fatal(err)
	}
	if began, went, err := wentMeanwhile(p.dir, map[string]bool{"z@m": true}, func() error { return os.Rename(records+".old", records) }); len(went) > 0 || err != nil {
		t.Errorf("as it begins: began %v, went %v, %v", began, went, err)
	}
	// It is waited for, a second at the most, and then what goes while the call
	// runs is seen. A machine that is busy may write it later than that: one of
	// some times is enough.
	seen := false
	for range 5 {
		if err := os.Rename(records, records+".old"); err != nil {
			t.Fatal(err)
		}
		written := make(chan error, 1)
		go func() {
			time.Sleep(recordsEvery / 2)
			written <- os.Rename(records+".old", records)
		}()
		began, went, err := wentMeanwhile(p.dir, map[string]bool{"z@m": true}, func() error {
			if err := <-written; err != nil {
				return err
			}
			kept := whole(t, records)
			p.write(records, `{"version":2,"plugins":{}}`)
			time.Sleep(3 * recordsEvery)
			p.write(records, kept)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if seen = len(began) == 1 && went["z@m"]; seen {
			break
		}
	}
	if !seen {
		t.Error("the records were not waited for")
	}
	// One that the profile had at its last look, and that there is no more, went.
	if _, went, err := wentMeanwhile(p.dir, map[string]bool{"a@m": true, "z@m": true}, func() error { return nil }); err != nil || !maps.Equal(went, map[string]bool{"a@m": true}) {
		t.Errorf("%v, %v", went, err)
	}
}

// What gets in the way while another comes is looked at before each call.
func TestWhatGetsInTheWay(t *testing.T) {
	t.Parallel()
	const on = `"a@m":true,"b@m":true`
	for name, writes := range map[string]func(installing) string{
		"its marketplace comes from elsewhere": func(p installing) string {
			return filepath.ToSlash(settingsOf(p.Station, "work")) + ` {"enabledPlugins":{` + on + `},"extraKnownMarketplaces":{"m":` + fmt.Sprintf(gh, "fork") + `}}`
		},
		"its copy lost it": func(p installing) string {
			path, text := p.catalogue("a")
			return filepath.ToSlash(path) + " " + text
		},
	} {
		p := newInstalling(t)
		p.settings(members(on, "m"), true)
		p.does("a@m", "writes "+writes(p))
		if out, calls := p.turn(0); len(calls) != 1 || out.Err != nil || len(out.Left) != 1 || out.Left[0].Tries != 0 || out.Left[0].Hurdle == NoHurdle {
			t.Errorf("%s: %+v, %q", name, out, calls)
		}
	}
	// And after its marketplace was fetched again, which is no try then.
	p := newInstalling(t)
	itself := strings.Replace(members(`"a@m":true`, "m"), `{"source"`, `{"autoUpdate":true,"source"`, 1)
	p.settings(itself, true)
	p.offers("z")
	p.does("refresh", "writes "+filepath.ToSlash(settingsOf(p.Station, "work"))+" "+strings.Replace(itself, "o/m", "o/fork", 1))
	if out, calls := p.turn(0); len(calls) != 1 || out.Err != nil || out.Left[0].Tries != 0 || out.Left[0].Hurdle != OfItsMarket {
		t.Errorf("%+v, %q", out, calls)
	}
	// With too little time left after it, the next cycle goes on.
	p = newInstalling(t)
	p.settings(itself, true)
	p.offers("z")
	path, text := p.catalogue("a")
	p.does("refresh", "waits 11s", "writes "+filepath.ToSlash(path)+" "+text)
	if out, calls := p.turn(taskTime - callTime - 10*time.Second); len(calls) != 1 || out.Err != nil || out.Left[0].Tries != 0 {
		t.Errorf("%+v, %q", out, calls)
	}
	if out, calls := p.turn(0); len(calls) != 1 || len(out.Done) != 1 {
		t.Errorf("the next: %+v, %q", out, calls)
	}
}

// What a person does in the profile while a call runs is theirs: one that they
// install, though off, and one that they turn off, stay.
func TestAPersonsDoingMeanwhile(t *testing.T) {
	t.Parallel()
	p := newInstalling(t)
	p.settings(members(`"a@m":true`, "m"), true)
	file := filepath.ToSlash(settingsOf(p.Station, "work"))
	p.does("a@m", "writes "+filepath.ToSlash(filepath.Join(p.dir, "plugins", "installed_plugins.json"))+` {"version":2,"plugins":{"z@m":[{"scope":"user","version":"1.0.0","installedAt":"now"}]}}`,
		"writes "+file+" "+members(`"a@m":true,"z@m":false`, "m"))
	out, calls := p.turn(0)
	if r, err := plugins.Read(p.dir); err != nil || len(r.Installed["z@m"]) != 1 || len(calls) != 1 || len(out.Unloaded) > 0 {
		t.Errorf("installed: %q, %+v, %v", calls, out, err)
	}

	// Its record was gone since the last look, and it is turned off, not out.
	p = newInstalling(t)
	p.settings(members(`"a@m":true`, "m"), true)
	p.write(filepath.Join(p.dir, "plugins", "installed_plugins.json"), `{"version":2,"plugins":{}}`)
	p.write(filepath.Join(p.run().Dir, "state.json"), `{"version":1,"state":{"plugins":{"installed":{"a@m":"at then"}}},"applied":"2026-12-13T00:00:00Z"}`)
	p.does("a@m", "writes "+filepath.ToSlash(settingsOf(p.Station, "work"))+" "+members(`"a@m":false`, "m"))
	if out, calls = p.turn(0); len(out.Undone) > 0 || len(calls) != 1 {
		t.Errorf("turned off: %+v, %q", out, calls)
	}
}

// A record that could not be taken out is taken out later: before the settings
// are brought together, at once the first time and then as an install is tried.
// It keeps nothing else from being installed, and what came is said at once.
func TestARecordToTakeOut(t *testing.T) {
	t.Parallel()
	before := func(p installing) []string {
		p.t.Helper()
		if err := p.TakeOutLoop(p.t.Context(), p.claude(), ready); err != nil {
			p.t.Fatal(err)
		}
		return p.calls()
	}
	stuck := func() installing {
		t.Helper()
		p := newInstalling(t)
		p.settings(members(`"a@m":true`, "m"), true)
		p.offers("a", "b", "n")
		p.does("a@m", "needs n@m")
		p.does("n@m", "fails error_locked")
		out, calls := p.turn(0)
		if l := out.Leftovers["n@m"]; len(calls) != 2 || len(out.Done) != 1 || len(out.Unloaded) != 1 || out.Err != nil || l.Tries != 1 || l.Code != "error_locked" || l.Record == "" || l.Since.IsZero() {
			t.Fatalf("%+v, %q", out, calls)
		}
		return p
	}
	p := stuck()
	p.settings(members(`"a@m":true,"b@m":true`, "m"), true)
	if calls := before(p); len(calls) != 1 || !strings.HasPrefix(calls[0], "uninstall n@m") || p.noted().Out["n@m"].Tries != 2 {
		t.Errorf("the next cycle: %q, %+v", calls, p.noted())
	}
	if out, calls := p.turn(0); len(calls) != 1 || len(out.Done) != 1 || len(out.Leftovers) != 1 {
		t.Errorf("the rest: %+v, %q", out, calls)
	}
	if calls := before(p); len(calls) > 0 {
		t.Errorf("at each cycle: %q", calls)
	}
	p.later(16 * time.Minute)
	p.does("n@m", "")
	if calls := before(p); len(calls) != 1 || len(p.noted().Out) > 0 {
		t.Errorf("later: %q, %+v", calls, p.noted())
	}
	if out, calls := p.turn(0); len(calls)+len(before(p)) > 0 || len(out.Unloaded) != 1 || len(out.Leftovers) > 0 {
		t.Errorf("again: %+v, %q", out, calls)
	}

	// On by then, or another record, which is a person's: it stays.
	p = stuck()
	p.settings(members(`"a@m":true,"n@m":true`, "m"), true)
	if calls := before(p); len(calls)+len(p.noted().Out) > 0 {
		t.Errorf("turned on: %q", calls)
	}
	p = stuck()
	if err := place(filepath.Join(p.dir, "plugins"), "n@m", false); err != nil {
		t.Fatal(err)
	}
	p.settings(members(`"a@m":true,"n@m":false`, "m"), true)
	if calls := before(p); len(calls)+len(p.noted().Out) > 0 {
		t.Errorf("installed since: %q", calls)
	}

	// With a program that does not run it is no try, and nothing is asked for
	// when nothing is left.
	p = stuck()
	none := p.claude()
	none.Exe = filepath.Join(p.world, "none.exe")
	if err := p.TakeOutLoop(t.Context(), none, ready); err != nil || p.noted().Out["n@m"].Tries != 1 {
		t.Errorf("%v, %+v", err, p.noted())
	}
	if err := newInstalling(t).TakeOutLoop(t.Context(), none, func(context.Context) error { t.Error("asked for nothing"); return nil }); err != nil {
		t.Error(err)
	}

	// Where no cycle is over the profile, it is the owner's next word that does.
	p = stuck()
	before(p) // it fails again, and its next turn is in a while
	p.does("n@m", "")
	if err := p.InstallPlugin(t.Context(), p.claude(), "a@m", func(Placed) {}); !errors.Is(err, ErrNotMissing) || len(p.noted().Out) > 0 {
		t.Errorf("%v, %+v", err, p.noted())
	}

	// Cut in the middle, all that is to be taken out is known, and what was tried.
	p = newInstalling(t)
	p.settings(members(`"a@m":true`, "m"), true)
	p.does("a@m", "needs n@m", "needs z@m")
	p.does("n@m", "sees then")
	p.turn(0)
	var then noted
	if err := json.Unmarshal([]byte(whole(t, filepath.Join(p.world, "then"))), &then); err != nil || then.Out["n@m"].Tries != 1 || then.Out["z@m"].Record == "" || len(then.Needs["a@m"].IDs) != 2 {
		t.Errorf("noted by then: %+v, %v", then, err)
	}

	// What keeps it from being taken out is said, whatever became of the call.
	for _, ends := range []string{"", "fails error_network"} {
		p = newInstalling(t)
		p.settings(members(`"a@m":true`, "m"), true)
		p.does("a@m", "needs n@m", "goes", ends)
		c := p.claude()
		c.Exe = p.another(c.Exe)
		out, _ := installMissing(t.Context(), p.run(), c, func() error { return nil })
		if calls := p.calls(); len(calls) != 1 || !errors.Is(out.Err, plugins.ErrNotBegun) || (len(out.Done) == 1) != (ends == "") || out.Leftovers["n@m"].Record == "" || out.Leftovers["n@m"].Tries != 0 {
			t.Errorf("%q: %+v, %q", ends, out, calls)
		}
	}

	// A name that is given to no command is left where it is, and is in
	// nobody's way.
	p = newInstalling(t)
	p.settings(members(`"a@m":true`, "m"), true)
	p.does("a@m", "needs n n@m")
	if out, _ := p.turn(0); out.Err != nil || len(out.Leftovers) > 0 || len(out.Unloaded) != 1 {
		t.Errorf("%+v", out)
	}
}

// What one needs is what that install of it needs: another may not.
func TestNeedsOfAnotherVersion(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*plugins.Install){
		"another version": func(i *plugins.Install) { i.Version = "2.0.0" },
		"another install": func(i *plugins.Install) { i.At = "later" },
		"turned off":      nil,
	} {
		p := newInstalling(t)
		p.settings(members(`"a@m":true,"n@m":false`, "m"), true)
		p.does("a@m", "needs n@m")
		if out, _ := p.turn(0); len(out.Unloaded) != 1 {
			t.Fatalf("%+v", out)
		}
		if change == nil {
			p.settings(members(`"a@m":false,"n@m":false`, "m"), true)
		} else if err := recorded(filepath.Join(p.dir, "plugins"), func(m map[string][]plugins.Install) { change(&m["a@m"][0]) }); err != nil {
			t.Fatal(err)
		}
		if out, _ := p.turn(0); len(out.Unloaded) > 0 {
			t.Errorf("%s: %+v", name, out.Unloaded)
		}
	}
}

// Two commands over the notes of one profile keep each other's.
func TestNotesOfAnotherCommand(t *testing.T) {
	t.Parallel()
	p := newInstalling(t)
	p.settings(members(`"a@m":true`, "m"), true)
	p.does("a@m", "writes "+filepath.ToSlash(notedPath(p.run()))+` {"tries":{"q@m":{"since":"2026-12-13T00:00:00Z","tries":3}},"needs":{"p@m":{"ids":["n@m"]}},"out":{"o@m":{"record":"t"}}}`)
	p.turn(0)
	if n := p.noted(); len(n.Needs) != 1 || n.Out["o@m"].Record != "t" || n.Tries["q@m"].Tries != 3 || len(n.Tries) != 1 {
		t.Errorf("%+v", n)
	}
	// And of one plugin too: what the owner's word did of b while the cycle was
	// at a is what is so.
	p = newInstalling(t)
	p.settings(members(`"a@m":true,"b@m":true`, "m"), true)
	p.does("a@m", "writes "+filepath.ToSlash(filepath.Join(p.dir, "plugins", "installed_plugins.json"))+` {"version":2,"plugins":{"b@m":[{"scope":"user","version":"1.0.0","installedAt":"t"}]}}`,
		"writes "+filepath.ToSlash(notedPath(p.run()))+` {"tries":{},"needs":{"b@m":{"version":"1.0.0","at":"t","ids":["n@m"]}}}`)
	if out, calls := p.turn(0); len(calls) != 1 || len(out.Unloaded) != 1 || len(p.noted().Needs) != 1 {
		t.Errorf("%+v, %q, %+v", out, calls, p.noted())
	}
	p = newInstalling(t)
	p.settings(members(`"a@m":true,"b@m":true`, "m"), true)
	p.does("a@m", "writes "+filepath.ToSlash(notedPath(p.run()))+` {"tries":{"b@m":{"since":"2026-12-13T00:00:00Z","tries":2,"at":"`+time.Now().UTC().Format(time.RFC3339)+`"}}}`)
	if out, calls := p.turn(0); len(calls) != 1 || len(out.Left) != 1 || out.Left[0].Tries != 2 {
		t.Errorf("tried a moment ago: %+v, %q", out, calls)
	}
	// With the notes lost meanwhile, it is missing since when it was.
	p = newInstalling(t)
	p.settings(members(`"a@m":true,"b@m":true`, "m"), true)
	p.write(notedPath(p.run()), `{"tries":{"b@m":{"since":"2026-12-12T00:00:00Z"}}}`)
	p.does("a@m", "writes "+filepath.ToSlash(notedPath(p.run()))+` {"tries":{}}`)
	p.does("b@m", "fails error_network")
	if out, calls := p.turn(0); len(calls) != 2 || len(out.Left) != 1 || out.Left[0].Since.Format(time.DateOnly) != "2026-12-12" {
		t.Errorf("with the notes lost: %+v, %q", out, calls)
	}
	// What cannot be written is said in the same words each time.
	p = newInstalling(t)
	if err := os.MkdirAll(filepath.Join(notedPath(p.run()), "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	a, _ := p.turn(0)
	b, _ := p.turn(0)
	if a.Err == nil || a.Err.Error() != b.Err.Error() || strings.Contains(a.Err.Error(), "tmp") {
		t.Errorf("%v\n%v", a.Err, b.Err)
	}
	// What cannot be read is not taken for nothing: a session says nothing then.
	if report, err := p.Plugins(); err != nil || report.Unread["work"] == nil {
		t.Errorf("%+v, %v", report.Unread, err)
	}
	if out, behind := p.absent(p.run(), false, time.Now()); len(out)+len(behind) > 0 {
		t.Errorf("%v, %v", out, behind)
	}
	if _, err := os.Stat(p.absentPath()); err == nil {
		t.Error("it was remembered")
	}
}

// One of the official marketplace is asked for at once: the install fetches it.
func TestInstallPluginOfTheOfficialOne(t *testing.T) {
	t.Parallel()
	p := newInstalling(t)
	p.settings(members(`"o@claude-plugins-official":true`), true)
	p.known(`"claude-plugins-official":` + fmt.Sprintf(gh, "c"))
	var got Placed
	if err := p.InstallPlugin(t.Context(), p.claude(), "o@claude-plugins-official", func(i Placed) { got = i }); err != nil || got.Did.ID == "" || len(p.calls()) != 1 {
		t.Errorf("%+v, %v", got, err)
	}
}

// What is said of one the owner asked for is how it stands after the call.
func TestWhatBecameOfWhatWasAsked(t *testing.T) {
	t.Parallel()
	var got []Placed
	ask := func(p installing) Placed {
		t.Helper()
		got = nil
		if err := p.InstallPlugin(t.Context(), p.claude(), "a@m", func(i Placed) { got = append(got, i) }); err != nil || len(got) != 1 {
			t.Fatalf("%+v, %v", got, err)
		}
		return got[0]
	}
	p := newInstalling(t)
	p.settings(members(`"a@m":true`, "m"), true)
	p.offers("z")
	path, text := p.catalogue("a")
	p.does("refresh", "writes "+filepath.ToSlash(path)+" "+text)
	p.does("a@m", "fails error_network")
	if i := ask(p); i.Hurdle != NoHurdle || i.Code != "error_network" {
		t.Errorf("%+v", i)
	}
	// Nobody is told any more to say the word that they said.
	p = newInstalling(t)
	p.settings(members(`"a@m":true`, "m"), true)
	p.offers("z")
	if _, behind := p.absent(p.run(), true, time.Now()); len(behind) != 1 {
		t.Errorf("before: %v", behind)
	}
	ask(p)
	if out, behind := p.absent(p.run(), true, time.Now()); len(out)+len(behind) > 0 {
		t.Errorf("after: %v, %v", out, behind)
	}
	if out, _ := p.absent(p.run(), true, time.Now().Add(25*time.Hour)); len(out) != 1 {
		t.Errorf("a day on: %v", out)
	}
	// Once its copy has it, it waits for nothing.
	p.offers("a")
	p.calls()
	if out, calls := p.turn(0); len(calls) != 1 || len(out.Done) != 1 {
		t.Errorf("offered: %+v, %q", out, calls)
	}
	// By the time it is asked, the cycle may have done it, or the owner turned it off.
	p = newInstalling(t)
	p.settings(members(`"a@m":true`, "m"), true)
	p.does("refresh", "writes "+filepath.ToSlash(settingsOf(p.Station, "work"))+" "+members("", "m"))
	if i := ask(p); !i.Gone || i.Already || i.Did.ID != "" || i.Err != nil {
		t.Errorf("gone: %+v", i)
	}
	p = newInstalling(t)
	p.settings(members(`"a@m":true`, "m"), true)
	p.does("refresh", "writes "+filepath.ToSlash(filepath.Join(p.dir, "plugins", "installed_plugins.json"))+` {"version":2,"plugins":{"a@m":[{"scope":"user","version":"1.0.0"}]}}`)
	if i := ask(p); i.Gone || !i.Already && i.Did.ID == "" || i.Err != nil {
		t.Errorf("already: %+v", i)
	}
	// One whose marketplace nobody declares waits for no word, and is told.
	p = newInstalling(t)
	p.settings(members(`"a@m":true`), true)
	p.turn(0)
	if out, _ := p.absent(p.run(), true, time.Now().Add(25*time.Hour)); len(out) != 1 {
		t.Errorf("undeclared: %v", out)
	}
}

// A session says of a profile that the scheduled cycle is over what that one
// saw, and remembers nothing of its own; what waits for a word is said as that.
func TestWhatASessionSaysOfTheLoops(t *testing.T) {
	t.Parallel()
	p := newInstalling(t)
	p.settings(members(`"a@m":true`, "m"), true)
	p.does("a@m", "fails error_network")
	if out, behind := p.absent(p.run(), true, time.Now()); len(out)+len(behind) > 0 {
		t.Errorf("before a cycle saw it: %v, %v", out, behind)
	}
	p.turn(0)
	if out, _ := p.absent(p.run(), true, time.Now().Add(23*time.Hour)); len(out) > 0 {
		t.Errorf("before a day: %v", out)
	}
	if out, _ := p.absent(p.run(), true, time.Now().Add(25*time.Hour)); len(out) != 1 {
		t.Errorf("after a day: %v", out)
	}
	if _, err := os.Stat(p.absentPath()); err == nil {
		t.Error("a session remembered it too")
	}
	p.settings(members(`"a@m":true`, "m"), true)
	p.settings(members(`"a@m":true`), false) // its marketplace waits
	p.turn(0)
	for _, loop := range []bool{true, false} {
		if out, behind := p.absent(p.run(), loop, time.Now().Add(25*time.Hour)); len(out)+len(behind) > 0 {
			t.Errorf("whose marketplace waits: %v, %v", out, behind)
		}
	}
}
