package station

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/mcp/mcptest"
	"github.com/Danielrp551/ruki-station/internal/plugins"
	"github.com/Danielrp551/ruki-station/internal/render"
)

const gh = `{"source":{"repo":"o/%s","source":"github"}}`

// pluginStation is a laptop with three Claude profiles and codex's, whose
// layers are those of layers, by id ("" the shared one), and whose files say
// the same.
func pluginStation(t *testing.T, layers map[string]string) Station {
	t.Helper()
	s, _ := publishedPair(t)
	for _, id := range []string{"work", "work-2"} {
		_, err := os.Stat(filepath.Join(s.UserHome, ".claude-"+id))
		if err == nil {
			continue // adopted with the rest
		}
		if _, err := s.CreateProfile(ctx, CreateOptions{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	root, err := s.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	for id, text := range layers {
		rel := "profiles/" + id + "/settings.json"
		if id == "" {
			rel = "shared/settings.json"
		}
		writeOld(t, filepath.Join(root, filepath.FromSlash(rel)), text)
		if id != "" && id != "codex" {
			writeOld(t, settingsOf(s, id), text)
		}
	}
	return s
}

func settingsOf(s Station, id string) string {
	if id == "default" {
		return filepath.Join(s.UserHome, ".claude", "settings.json")
	}
	return filepath.Join(s.UserHome, ".claude-"+id, "settings.json")
}

func compactRoot(t *testing.T, s Station, rel string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(readRoot(t, s, rel)), &v); err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	out, _ := json.Marshal(v)
	return string(out)
}

func members(on string, markets ...string) string {
	var ms []string
	for _, m := range markets {
		ms = append(ms, fmt.Sprintf(`"%s":`+gh, m, m))
	}
	return `{"enabledPlugins":{` + on + `},"extraKnownMarketplaces":{` + strings.Join(ms, ",") + `}}`
}

// What every Claude profile has alike is said once, in the shared layer, with
// the marketplaces that those which declare them have alike; the rest stays,
// and a second time moves nothing more.
func TestSharePlugins(t *testing.T) {
	t.Parallel()
	every := `"a@m":true,"o@claude-plugins-official":true`
	s := pluginStation(t, map[string]string{
		"":        "{}",
		"default": members(every+`,"mine@m":true,"off@m":false`, "m"),
		"work":    members(every+`,"off@m":false`, "m", "claude-plugins-official", "extra"),
		"work-2":  members(every+`,"off@m":false,"x@builtin":true`, "m", "claude-plugins-official", "extra"),
		"codex":   members(`"a@m":true,"c@k":true`, "m", "k"),
	})
	before := rootFiles(t, s)
	out, err := s.SharePlugins(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, rootFiles(t, s)) {
		t.Error("a preview changed the config root")
	}
	want := []string{"/enabledPlugins/a@m", "/enabledPlugins/o@claude-plugins-official", "/extraKnownMarketplaces/claude-plugins-official", "/extraKnownMarketplaces/extra", "/extraKnownMarketplaces/m"}
	stays := []Stays{{"/enabledPlugins/mine@m", "work has not got it"}, {"/enabledPlugins/off@m", "off"}, {"/enabledPlugins/x@builtin", "default has not got it"}}
	if !slices.Equal(out.Moved, want) || !slices.Equal(out.Stays, stays) || !slices.Equal(out.Profiles, []string{"default", "work", "work-2"}) {
		t.Errorf("moved %v of %v\nstays %v", out.Moved, out.Profiles, out.Stays)
	}
	for range 2 {
		if _, err = s.SharePlugins(ctx, false); err != nil {
			t.Fatal(err)
		}
		for rel, text := range map[string]string{
			"shared/settings.json":           members(every, "claude-plugins-official", "extra", "m"),
			"profiles/default/settings.json": `{"enabledPlugins":{"mine@m":true,"off@m":false}}`,
			"profiles/work/settings.json":    `{"enabledPlugins":{"off@m":false}}`,
			"profiles/work-2/settings.json":  `{"enabledPlugins":{"off@m":false,"x@builtin":true}}`,
			"profiles/codex/settings.json":   members(`"a@m":true,"c@k":true`, "k", "m"),
		} {
			if got := compactRoot(t, s, rel); got != text {
				t.Errorf("%s is\n%s, not\n%s", rel, got, text)
			}
		}
	}

	// One taken out of a profile since is not "in every one" any more.
	root, _ := s.Config().Root()
	writeOld(t, filepath.Join(root, "profiles", "work", "settings.json"), `{"$ruki":{"removed":["/enabledPlugins/new@m"]}}`)
	writeOld(t, filepath.Join(root, "profiles", "default", "settings.json"), `{"enabledPlugins":{"new@m":true}}`)
	writeOld(t, filepath.Join(root, "profiles", "work-2", "settings.json"), `{"enabledPlugins":{"new@m":true}}`)
	if out, err = s.SharePlugins(ctx, false); err != nil || len(out.Moved) > 0 || len(out.Stays) != 1 || out.Stays[0].Why != "work has it taken out" {
		t.Errorf("%+v, %v", out, err)
	}
}

func TestShareLeavesWhatIsNotAlike(t *testing.T) {
	t.Parallel()
	folder := `{"source":{"path":"` + strings.ReplaceAll(filepath.ToSlash(t.TempDir()), `\`, `/`) + `","source":"directory"}}`
	on := func(market string) string {
		return `{"enabledPlugins":{"a@m":true,"b@d":true},"extraKnownMarketplaces":{"m":` + market + `,"d":` + folder + `}}`
	}
	s := pluginStation(t, map[string]string{"": "{}", "default": on(fmt.Sprintf(gh, "m")), "work": on(fmt.Sprintf(gh, "other")), "work-2": on(fmt.Sprintf(gh, "m"))})
	out, err := s.SharePlugins(ctx, false)
	if err != nil || len(out.Moved) > 0 {
		t.Fatalf("%+v, %v", out, err)
	}
	why := map[string]string{}
	for _, st := range out.Stays {
		why[st.Pointer] = st.Why
	}
	if want := map[string]string{"/enabledPlugins/a@m": "its marketplace stays in the profiles", "/enabledPlugins/b@d": "its marketplace stays in the profiles",
		"/extraKnownMarketplaces/m": "not the same in every profile", "/extraKnownMarketplaces/d": "a folder that is not the same on every machine"}; !reflect.DeepEqual(why, want) {
		t.Errorf("stays %v", why)
	}
	if got := compactRoot(t, s, "shared/settings.json"); got != "{}" {
		t.Errorf("shared: %s", got)
	}
}

func TestTrustMarket(t *testing.T) {
	t.Parallel()
	s := pluginStation(t, map[string]string{"": members("", "m"), "default": "{}", "work": members("", "only"), "work-2": members("", "only")})
	if err := s.TrustMarket(ctx, "m", true); err != nil {
		t.Fatal(err)
	}
	if got, want := compactRoot(t, s, "shared/settings.json"), `{"extraKnownMarketplaces":{"m":{"autoUpdate":true,"source":{"repo":"o/m","source":"github"}}}}`; got != want {
		t.Errorf("shared: %s", got)
	}
	if err := s.TrustMarket(ctx, "only", true); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"work", "work-2"} {
		if got := compactRoot(t, s, "profiles/"+id+"/settings.json"); !strings.Contains(got, `"autoUpdate":true`) {
			t.Errorf("%s: %s", id, got)
		}
	}
	ms := func() map[string]bool {
		r, err := s.Plugins()
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, m := range r.Markets {
			out[m.Name] = m.Levels
		}
		return out
	}
	if got := ms(); !reflect.DeepEqual(got, map[string]bool{"m": true, "only": true}) {
		t.Errorf("%v", got)
	}
	// Taken back, it is said: left out, Claude Code would go by what it had.
	if err := s.TrustMarket(ctx, "m", false); err != nil {
		t.Fatal(err)
	}
	if got := compactRoot(t, s, "shared/settings.json"); !strings.Contains(got, `"autoUpdate":false`) || ms()["m"] {
		t.Errorf("shared: %s", got)
	}
	if err := s.TrustMarket(ctx, "none", true); !errors.Is(err, ErrNoMarket) {
		t.Errorf("%v", err)
	}
}

func TestRemovePlugin(t *testing.T) {
	t.Parallel()
	s := pluginStation(t, map[string]string{"": members(`"a@m":true,"b@m":true`, "m"), "default": `{"$ruki":{"removed":["/enabledPlugins/a@m"]}}`,
		"work": `{"enabledPlugins":{"a@m":false},"language":"es"}`, "work-2": "{}", "codex": `{"enabledPlugins":{"a@m":true}}`})
	root, _ := s.Config().Root()
	own := "machines/" + configID(t, s) + "/work-2/settings.json"
	writeOld(t, filepath.Join(root, filepath.FromSlash(own)), `{"enabledPlugins":{"a@m":true},"model":"opus"}`)
	had, err := s.RemovePlugin(ctx, "a@m")
	if err != nil || !slices.Equal(had, []string{"shared/settings.json", "profiles/default/settings.json", "profiles/work/settings.json", own}) {
		t.Errorf("%v, %v", had, err)
	}
	for rel, want := range map[string]string{"shared/settings.json": members(`"b@m":true`, "m"), "profiles/default/settings.json": "{}", "profiles/work/settings.json": `{"language":"es"}`,
		own: `{"model":"opus"}`, "profiles/codex/settings.json": `{"enabledPlugins":{"a@m":true}}`} {
		if got := compactRoot(t, s, rel); got != want {
			t.Errorf("%s: %s", rel, got)
		}
	}
	if _, err := s.RemovePlugin(ctx, "a@m"); !errors.Is(err, ErrNoPlugin) {
		t.Errorf("again: %v", err)
	}
}

// records writes a profile's of its plugins: id=version/commit, and a
// "+project" for one of a project too.
func records(t *testing.T, s Station, profile string, each ...string) {
	t.Helper()
	out := map[string][]plugins.Install{}
	for _, e := range each {
		id, at, _ := strings.Cut(e, "=")
		at, project, _ := strings.Cut(at, "+")
		version, commit, _ := strings.Cut(at, "/")
		out[id] = append(out[id], plugins.Install{Scope: "user", Version: version, Commit: commit, At: "1"})
		if project != "" {
			out[id] = append(out[id], plugins.Install{Scope: "project", Project: "p", Version: project})
		}
	}
	data, _ := json.Marshal(map[string]any{"version": 2, "plugins": out})
	writeOld(t, filepath.Join(filepath.Dir(settingsOf(s, profile)), "plugins", "installed_plugins.json"), string(data))
}

func TestHowPluginsStand(t *testing.T) {
	t.Parallel()
	all := members(`"a@m":true,"b@m":true,"o@claude-plugins-official":true`, "m")
	s := pluginStation(t, map[string]string{"": "{}", "default": all, "work": all, "work-2": all})
	records(t, s, "default", "a@m=1.0.0/aa", "b@m=1.0.0/aa", "o@claude-plugins-official=1/x")
	records(t, s, "work", "a@m=1.1.0/bb+1.0.0", "b@m=1.0.0/bb", "o@claude-plugins-official=2/x")
	records(t, s, "work-2", "a@m=1.0.0/aa", "b@m=1.0.0/aa", "z@m=1/x")
	r, err := s.Plugins()
	if err != nil || len(r.Unread) > 0 {
		t.Fatalf("%v, %v", r.Unread, err)
	}
	by := map[string]PluginStand{}
	for _, p := range r.Plugins {
		by[p.ID] = p
	}
	if a := by["a@m"]; !a.Differs || a.Edited || a.Levels || len(a.Uses) != 3 || a.Uses[1].Profile != "work" || a.Uses[1].User.Version != "1.1.0" || a.Uses[1].Elsewhere != 1 || a.Uses[1].File != "on" || a.Uses[1].Layers != "on" {
		t.Errorf("a: %+v", a)
	}
	if b := by["b@m"]; b.Differs || !b.Edited {
		t.Errorf("b: %+v", b)
	}
	if o := by["o@claude-plugins-official"]; !o.Levels || !o.Differs || o.Uses[2].User != nil {
		t.Errorf("o: %+v", o)
	}
	if z := by["z@m"]; len(z.Uses) != 1 || z.Uses[0].File != "" || z.Differs {
		t.Errorf("z: %+v", z)
	}

	// A profile whose records do not read is said, and the others still are.
	writeOld(t, filepath.Join(filepath.Dir(settingsOf(s, "work")), "plugins", "installed_plugins.json"), "")
	if r, err = s.Plugins(); err != nil || !errors.Is(r.Unread["work"], plugins.ErrRecords) || len(r.Plugins) != 4 {
		t.Errorf("%v, %v", r.Unread, err)
	}
	// The run over a profile is given them.
	run, err := s.ProfileRun("work", "claude")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Plugins(); !errors.Is(err, plugins.ErrRecords) {
		t.Errorf("%v", err)
	}
}

// fakeClaude is a program that updates what it is told to in the profile its
// environment names, as Claude Code does.
func fakeClaude(t *testing.T, version string) plugins.Claude {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return plugins.Claude{Exe: exe, Dir: filepath.Join(t.TempDir(), "calls"), Env: []string{"FAKE_UPDATES_TO=" + version}}
}

func TestLevelPlugin(t *testing.T) {
	t.Parallel()
	s := pluginStation(t, map[string]string{"": "{}", "default": "{}", "work": "{}", "work-2": "{}"})
	records(t, s, "default", "b@m=1")
	records(t, s, "work", "a@m=1.0.0/aa+1.0.0")
	records(t, s, "work-2", "a@m=1.1.0/bb")
	var got []Leveled
	writeOld(t, settingsOf(s, "work"), `{"enabledPlugins":{"a@m":true,"needed@m":false}}`)
	writeOld(t, settingsOf(s, "work-2"), `{"enabledPlugins":{"a@m":true,"needed@m":true}}`)
	if err := s.LevelPlugin(ctx, fakeClaude(t, "1.2.0"), "a@m", func(l Leveled) { got = append(got, l) }); err != nil {
		t.Fatal(err)
	}
	if besides := got[0].Besides; len(got[1].Besides) > 0 || !slices.Equal(besides, []string{"needed@m"}) {
		t.Errorf("turned on with it: %v", besides)
	}
	if len(got) != 2 || got[0].Profile != "work" || got[0].Err != nil || got[0].Before.Version != "1.0.0" || got[0].After.Version != "1.2.0" || got[0].Behind != 1 ||
		got[1].Profile != "work-2" || got[1].After.Version != "1.2.0" || got[1].Behind != 0 {
		t.Errorf("%+v", got)
	}
	if err := s.LevelPlugin(ctx, fakeClaude(t, "1"), "none@m", func(Leveled) { t.Error("told of one") }); !errors.Is(err, ErrNoPlugin) {
		t.Errorf("%v", err)
	}
	// The default one is named by no variable.
	got = nil
	c := fakeClaude(t, "2")
	c.Env = append(c.Env, "FAKE_HOME="+s.UserHome)
	if err := s.LevelPlugin(ctx, c, "b@m", func(l Leveled) { got = append(got, l) }); err != nil || len(got) != 1 || got[0].After.Version != "2" {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestPluginsFromAFolder(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the path is one of Windows")
	}
	t.Parallel()
	all := `{"enabledPlugins":{"d@d":true},"extraKnownMarketplaces":{"d":{"source":{"path":"C:\\src\\d","source":"directory"}}}}`
	s := pluginStation(t, map[string]string{"": "{}", "default": all, "work": all, "work-2": "{}"})
	records(t, s, "default", "d@d=1/aa")
	records(t, s, "work", "d@d=2/bb")
	r, err := s.Plugins()
	if err != nil {
		t.Fatal(err)
	}
	if d := r.Plugins[0]; !d.Folder || d.Differs || d.Edited || render.MarketFolder(`{"source":{"path":"x","source":"file"}}`) != "x" {
		t.Errorf("%+v", d)
	}
}

// TestMain lets the test program be Claude Code, updating a plugin.
func TestMain(m *testing.M) {
	if world := os.Getenv("FAKE_INSTALLS"); world != "" && len(os.Args) > 1 && os.Args[1] == "plugin" {
		os.Exit(fakeInstalls(world, os.Args[2:]))
	}
	if version := os.Getenv("FAKE_UPDATES_TO"); version != "" && len(os.Args) > 1 && os.Args[1] == "plugin" {
		os.Exit(fakeUpdate(version, os.Args[2:]))
	}
	if os.Getenv("FAKE_MCP") != "" && len(os.Args) > 1 && os.Args[1] == "mcp" {
		os.Exit(mcptest.Claude(os.Args[2:], os.Stdin, serverKey))
	}
	os.Exit(m.Run())
}

func fakeUpdate(version string, args []string) int {
	if args[0] == "update" {
		dir := os.Getenv("CLAUDE_CONFIG_DIR")
		if dir == "" {
			dir = filepath.Join(os.Getenv("FAKE_HOME"), ".claude")
		}
		file := filepath.Join(dir, "plugins", "installed_plugins.json")
		r, err := plugins.Read(dir)
		if err != nil {
			return 1
		}
		for i := range r.Installed[args[1]] {
			if r.Installed[args[1]][i].Scope == "user" {
				r.Installed[args[1]][i].Version = version
			}
		}
		data, _ := json.Marshal(map[string]any{"version": 2, "plugins": r.Installed})
		if os.WriteFile(file, data, 0o600) != nil {
			return 1
		}
		// What it needs now is turned on with it.
		if os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"enabledPlugins":{"a@m":true,"needed@m":true,"off@m":false}}`), 0o600) != nil {
			return 1
		}
	}
	fmt.Println(`{"outcome":"ok"}`)
	return 0
}

// What came, and what went, is told by a profile's file: what is on its way, or
// waits, did neither, and is not new once it is there.
func TestWhatCameAndWent(t *testing.T) {
	t.Parallel()
	on := func(ids ...string) render.Values {
		out := render.Values{"/language": `"es"`, "/enabledPlugins/x@builtin": "true"}
		for _, id := range ids {
			id, off := strings.CutPrefix(id, "-")
			out[render.PluginAt(id)] = fmt.Sprint(!off)
		}
		return out
	}
	for name, tc := range map[string]struct {
		before            []string
		file, says        render.Values
		conflict          map[string]bool
		there, came, went []string
	}{
		"came":                 {file: on("a@m"), says: on("a@m"), there: []string{"a@m"}, came: []string{"a@m"}},
		"came, off":            {file: on("-a@m"), says: on("-a@m"), there: []string{"a@m"}},
		"off here":             {file: on("-a@m"), says: on("a@m"), there: []string{"a@m"}},
		"here alone":           {file: on("a@m"), says: on(), there: []string{"a@m"}},
		"waits":                {file: on(), says: on("a@m"), there: []string{}},
		"there before":         {before: []string{"a@m"}, file: on("a@m"), says: on("a@m"), there: []string{"a@m"}},
		"went":                 {before: []string{"a@m"}, file: on(), says: on(), there: []string{}, went: []string{"a@m"}},
		"gone, and to be back": {before: []string{"a@m"}, file: on(), says: on("a@m"), there: []string{"a@m"}},
		"gone, in conflict":    {before: []string{"a@m"}, file: on(), says: on(), conflict: map[string]bool{"/enabledPlugins/a@m": true}, there: []string{"a@m"}},
	} {
		there, came, went := since(tc.before, tc.file, tc.says, tc.conflict)
		if !slices.Equal(there, tc.there) || !slices.Equal(came, tc.came) || !slices.Equal(went, tc.went) {
			t.Errorf("%s: there %v, came %v, went %v", name, there, came, went)
		}
	}
	some, last := parted(map[string][]string{"still@m": {"work", "test"}, "last@m": {"work"}, "removed@m": {"work", "test"}}, map[string]bool{"still@m": true})
	if !reflect.DeepEqual(some, map[string][]string{"still@m": {"work", "test"}}) || !reflect.DeepEqual(last, map[string][]string{"last@m": {"work"}}) {
		t.Errorf("%v, %v", some, last)
	}
}

// A marketplace of this machine's alone is said to be so, and another
// machine's is not said.
func TestMarketplacesOfOneMachine(t *testing.T) {
	t.Parallel()
	s := pluginStation(t, map[string]string{"": members("", "m"), "default": "{}", "work": "{}", "work-2": "{}"})
	root, _ := s.Config().Root()
	for machine, name := range map[string]string{configID(t, s): "mine", "0f0f": "theirs"} {
		writeOld(t, filepath.Join(root, "machines", machine, "work", "settings.json"), members("", name))
	}
	r, err := s.Plugins()
	if err != nil {
		t.Fatal(err)
	}
	if want := []MarketStand{{Name: "m", Shared: true}, {Name: "mine", Here: true}}; !reflect.DeepEqual(r.Markets, want) {
		t.Errorf("%+v", r.Markets)
	}
}

// "A profile that says nothing, or otherwise, does not agree" (design 38,
// --share). One with no layer of its own says nothing.
func TestShareWithAProfileThatSaysNothing(t *testing.T) {
	t.Parallel()
	all := members(`"a@m":true`, "m")
	s := pluginStation(t, map[string]string{"": "{}", "default": all, "work": all, "work-2": "{}"})
	out, err := s.SharePlugins(ctx, true)
	if err != nil || len(out.Stays) == 0 {
		t.Fatalf("%+v, %v", out, err) // with a layer that says nothing, it stays
	}
	root, _ := s.Config().Root()
	if err := os.Remove(filepath.Join(root, "profiles", "work-2", "settings.json")); err != nil {
		t.Fatal(err)
	}
	if out, err = s.SharePlugins(ctx, true); err != nil || slices.Contains(out.Moved, "/enabledPlugins/a@m") {
		t.Errorf("work-2 says nothing of it, and it would be every profile's: moved %v of %v, %v", out.Moved, out.Profiles, err)
	}
}
