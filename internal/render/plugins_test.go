package render

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// desk is a profile whose plugins Claude Code keeps records of.
type desk struct {
	*world
	disk Plugins
	n    int // installs, each with a time of its own
}

func newDesk(t *testing.T, shared, profile, machine, file string) *desk {
	t.Helper()
	b := &desk{world: newWorld(t, shared, profile, machine), disk: Plugins{Installed: map[string]string{}, Known: map[string]bool{}, Left: map[string]time.Time{}}}
	b.live = []byte(file)
	b.plugins = &b.disk
	return b
}

// edit changes the file, as a program that reads it and writes it whole.
func (b *desk) edit(member, name string, value any) {
	b.t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b.live, &m); err != nil {
		b.t.Fatal(err)
	}
	in, _ := m[member].(map[string]any)
	if in == nil {
		in = map[string]any{}
	}
	if value == nil {
		delete(in, name)
	} else {
		in[name] = value
	}
	m[member] = in
	b.live, _ = json.Marshal(m)
}

func (b *desk) record(id string) {
	b.n++
	delete(b.disk.Left, id)
	b.disk.Installed[id] = fmt.Sprintf("2026-12-12T00:00:%02dZ", b.n)
}

// install is `claude plugin install`, add `marketplace add`.
func (b *desk) install(id string) { b.edit("enabledPlugins", id, true); b.record(id) }

func (b *desk) uninstall(id string) {
	b.edit("enabledPlugins", id, nil)
	delete(b.disk.Installed, id)
	b.disk.Left[id] = b.now
}

func (b *desk) add(name string) {
	b.edit("extraKnownMarketplaces", name, from(name))
	b.disk.Known[name] = true
}

func (b *desk) drop(name string) {
	b.edit("extraKnownMarketplaces", name, nil)
	delete(b.disk.Known, name)
	for id := range maps.Clone(b.disk.Installed) {
		if strings.HasSuffix(id, "@"+name) {
			b.uninstall(id)
		}
	}
}

// start is a session's start: what the file has on gets a record.
func (b *desk) start() {
	var m struct {
		EnabledPlugins map[string]any `json:"enabledPlugins"`
	}
	_ = json.Unmarshal(b.live, &m)
	for id, on := range m.EnabledPlugins {
		if on == true && b.disk.Installed[id] == "" {
			b.record(id)
		}
	}
}

func from(name string) map[string]any {
	return map[string]any{"source": map[string]any{"source": "github", "repo": "o/" + name}}
}

// layer is a layer's text.
func (b *desk) layer(l Level) string {
	if b.layers[l].Data == nil {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(b.layers[l].Data, &m); err != nil {
		b.t.Fatal(err)
	}
	out, _ := json.Marshal(m)
	return string(out)
}

// wants checks the file's plugins, and the layers.
func (b *desk) wants(file, shared, profile string) {
	b.t.Helper()
	var m struct {
		EnabledPlugins map[string]any `json:"enabledPlugins"`
	}
	_ = json.Unmarshal(b.live, &m)
	got := ""
	if m.EnabledPlugins != nil {
		text, _ := json.Marshal(m.EnabledPlugins)
		got = string(text)
	}
	if got != file {
		b.t.Errorf("the file has %s, not %s", got, file)
	}
	for l, want := range []string{shared, profile} {
		if got := b.layer(Level(l)); got != want {
			b.t.Errorf("the %s layer is %s, not %s", Level(l), got, want)
		}
	}
}

// held are what waits, by pointer.
func held(p Plan) map[string]Why {
	out := map[string]Why{}
	for _, h := range p.Held {
		out[h.Pointer] = h.Why
	}
	return out
}

func (b *desk) holds1(p Plan, want map[string]Why) {
	b.t.Helper()
	if got := held(p); !maps.Equal(got, want) {
		b.t.Errorf("held %v, not %v", got, want)
	}
}

const (
	mkt   = `"m":{"source":{"repo":"o/m","source":"github"}}`
	onlyM = `{"extraKnownMarketplaces":{` + mkt + `}}`
	withA = `{"enabledPlugins":{"a@m":true},"extraKnownMarketplaces":{` + mkt + `}}`
	ptrA  = "/enabledPlugins/a@m"
	ptrM  = "/extraKnownMarketplaces/m"
)

// ready is a profile that has the marketplace m, as every one has.
func ready(t *testing.T) *desk {
	b := newDesk(t, onlyM, "{}", "", onlyM)
	b.disk.Known["m"] = true
	b.look()
	return b
}

// with is one that has a@m too, installed, by the shared layer.
func with(t *testing.T) *desk {
	b := newDesk(t, withA, "{}", "", withA)
	b.disk.Known["m"] = true
	b.record("a@m")
	b.look()
	return b
}

func TestAPluginInstalledIsEveryProfiles(t *testing.T) {
	b := ready(t)
	b.install("a@m")
	b.look()
	b.wants(`{"a@m":true}`, withA, "{}")

	// The other profile is given it, and Claude Code's own install of it there
	// is nobody's news.
	o := ready(t)
	o.layers[Shared] = b.layers[Shared]
	o.look()
	o.wants(`{"a@m":true}`, withA, "{}")
	o.start()
	o.look()
	o.wants(`{"a@m":true}`, withA, "{}")
}

// The settings are written first, and the record at the end: a look may fall
// between, once or many times.
func TestAnInstallThatTakesLong(t *testing.T) {
	b := ready(t)
	b.edit("enabledPlugins", "a@m", true)
	for range 4 {
		b.holds1(b.look(), map[string]Why{})
		b.wants(`{"a@m":true}`, onlyM, "{}")
	}
	b.record("a@m")
	b.look()
	b.wants(`{"a@m":true}`, withA, "{}")
}

func TestAMarketplaceAndItsPluginAtOnce(t *testing.T) {
	b := newDesk(t, "{}", "{}", "", "{}")
	b.look()
	b.add("m")
	b.install("a@m")
	b.look()
	b.wants(`{"a@m":true}`, withA, "{}")
}

func TestOneUninstalledIsThatProfilesAlone(t *testing.T) {
	b := with(t)
	b.uninstall("a@m")
	b.look()
	b.wants(`{}`, withA, `{"$ruki":{"removed":["/enabledPlugins/a@m"]}}`)

	// Installed again there, it is as it was.
	b.install("a@m")
	b.look()
	b.wants(`{"a@m":true}`, withA, "{}")
}

func TestAMarketplaceRemovedGoesWithItsPlugins(t *testing.T) {
	b := newDesk(t, `{"enabledPlugins":{"a@m":true,"b@m":true},"extraKnownMarketplaces":{`+mkt+`}}`, "{}", "", `{"enabledPlugins":{"a@m":true,"b@m":true},"extraKnownMarketplaces":{`+mkt+`}}`)
	b.disk.Known["m"], b.disk.Known["n"] = true, true
	b.record("a@m")
	b.record("b@m")
	b.look()
	b.drop("m")
	b.holds1(b.look(), map[string]Why{})
	b.wants(`{}`, `{"enabledPlugins":{"a@m":true,"b@m":true},"extraKnownMarketplaces":{`+mkt+`}}`,
		`{"$ruki":{"removed":["/enabledPlugins/a@m","/enabledPlugins/b@m","/extraKnownMarketplaces/m"]}}`)
}

// An old copy of the file brings back what was taken out, or writes away what
// came: neither is anybody's word, and nothing of it is published.
func TestAnOldCopyPublishesNothing(t *testing.T) {
	const removed = `{"$ruki":{"removed":["/enabledPlugins/a@m"]}}`
	t.Run("one uninstalled, back", func(t *testing.T) {
		b := with(t)
		b.uninstall("a@m")
		b.look()
		b.now = b.now.Add(time.Hour)
		b.edit("enabledPlugins", "a@m", true)
		b.holds1(b.look(), map[string]Why{ptrA: OnAgain})
		b.start() // Claude Code follows the file: that is no news either
		b.now = b.now.Add(time.Hour)
		p := b.look()
		b.holds1(p, map[string]Why{ptrA: OnAgain})
		b.wants(`{"a@m":true}`, withA, removed)
		b.take(p, TakeLive)
		b.look()
		b.wants(`{"a@m":true}`, withA, "{}")
	})
	t.Run("one taken out for all, back", func(t *testing.T) {
		b := with(t)
		b.declare(Shared, onlyM)
		b.look()
		b.wants("", onlyM, "{}")
		b.now = b.now.Add(2 * time.Hour)
		b.edit("enabledPlugins", "a@m", true)
		p := b.look()
		b.holds1(p, map[string]Why{ptrA: OnAgain})
		b.wants(`{"a@m":true}`, onlyM, "{}")
		b.take(p, TakeDeclared)
		b.look()
		b.wants("", onlyM, "{}")
		// The owner installs it again. It may be an old copy that Claude Code
		// followed, so it is asked; and the answer is for every profile.
		b.now = b.now.Add(time.Hour)
		b.install("a@m")
		p = b.look()
		b.holds1(p, map[string]Why{ptrA: TakenOut})
		b.take(p, TakeLive)
		b.look()
		b.wants(`{"a@m":true}`, withA, "{}")
	})
	t.Run("one taken out for all, back, and sessions started before the next look", func(t *testing.T) {
		b := with(t)
		b.declare(Shared, onlyM)
		delete(b.disk.Installed, "a@m")
		b.look()
		b.now = b.now.Add(time.Hour)
		b.edit("enabledPlugins", "a@m", true)
		b.start()
		p := b.look()
		b.holds1(p, map[string]Why{ptrA: TakenOut})
		b.holds1(b.look(), map[string]Why{ptrA: TakenOut}) // and for as long as it is so
		b.wants(`{"a@m":true}`, onlyM, "{}")
		state := b.state
		b.edit("enabledPlugins", "a@m", false)
		b.holds1(b.look(), map[string]Why{}) // off, it is nobody's matter
		b.edit("enabledPlugins", "a@m", true)
		b.state = state
		record := b.disk.Installed["a@m"]
		delete(b.disk.Installed, "a@m") // uninstalled, and an old copy again
		b.holds1(b.look(), map[string]Why{ptrA: OnAgain})
		b.disk.Installed["a@m"], b.state = record, state
		b.take(p, TakeKeep)
		b.holds1(b.look(), map[string]Why{})
		b.wants(`{"a@m":true}`, onlyM, "{}")
	})
	t.Run("one that no look saw on, taken out for all, back", func(t *testing.T) {
		b := ready(t)
		b.declare(Shared, withA)
		b.edit("enabledPlugins", "a@m", false) // installed and turned off since
		b.record("a@m")
		b.look()
		b.wants(`{"a@m":false}`, withA, `{"enabledPlugins":{"a@m":false}}`)
		b.declare(Shared, onlyM)
		b.declare(Profile, "{}")
		b.look()
		b.now = b.now.Add(time.Hour)
		b.edit("enabledPlugins", "a@m", true)
		b.holds1(b.look(), map[string]Why{ptrA: OnAgain})
		b.wants(`{"a@m":true}`, onlyM, "{}")
	})
	t.Run("one that came and was not installed yet, gone", func(t *testing.T) {
		b := ready(t)
		old := b.live
		b.declare(Shared, withA)
		b.look()
		b.now = b.now.Add(time.Hour)
		b.live = old
		b.look()
		b.wants(`{"a@m":true}`, withA, "{}")
		b.now = b.now.Add(time.Hour)
		b.live = old
		b.holds1(b.look(), map[string]Why{ptrA: GoneAgain})
		b.wants("", withA, "{}")
	})
	t.Run("a marketplace, back and gone", func(t *testing.T) {
		b := ready(t)
		b.declare(Shared, "{}")
		b.look()
		b.now = b.now.Add(2 * time.Hour)
		b.add("m")
		b.disk.Known["m"] = true
		p := b.look()
		b.holds1(p, map[string]Why{ptrM: OnAgain})
		b.wants("", "{}", "{}")
		b.take(p, TakeLive)
		b.look()
		b.wants("", onlyM, "{}")

		b = ready(t)
		b.edit("env", "X", "1")
		b.look()
		b.edit("extraKnownMarketplaces", "m", nil)
		b.holds1(b.look(), map[string]Why{})
		if !strings.Contains(string(b.live), `"o/m"`) {
			t.Errorf("not written again: %s", b.live)
		}
	})
}

func TestTurnedOffAndOnAgain(t *testing.T) {
	b := with(t)
	b.edit("enabledPlugins", "a@m", false)
	b.look()
	b.wants(`{"a@m":false}`, withA, `{"enabledPlugins":{"a@m":false}}`)
	b.edit("enabledPlugins", "a@m", true)
	b.look()
	b.wants(`{"a@m":true}`, withA, "{}")

	// The other machine's word is the profile's too: the base comes first.
	b.declare(Profile, `{"enabledPlugins":{"a@m":false}}`)
	b.look()
	b.wants(`{"a@m":false}`, withA, `{"enabledPlugins":{"a@m":false}}`)
	b.declare(Profile, "{}")
	b.look()
	b.wants(`{"a@m":true}`, withA, "{}")
}

func TestTwoTurnedOffAtOnceWait(t *testing.T) {
	two := `{"enabledPlugins":{"a@m":true,"b@m":true},"extraKnownMarketplaces":{` + mkt + `}}`
	b := newDesk(t, two, "{}", "", two)
	b.disk.Known["m"] = true
	b.record("a@m")
	b.record("b@m")
	b.look()
	b.edit("enabledPlugins", "a@m", false)
	b.edit("enabledPlugins", "b@m", false)
	p := b.look()
	b.holds1(p, map[string]Why{ptrA: ManyOff, "/enabledPlugins/b@m": ManyOff})
	b.holds1(b.look(), map[string]Why{ptrA: ManyOff, "/enabledPlugins/b@m": ManyOff})
	b.wants(`{"a@m":false,"b@m":false}`, two, "{}")
	b.take(p, TakeLive, ptrA)
	b.look()
	b.wants(`{"a@m":false,"b@m":false}`, two, `{"enabledPlugins":{"a@m":false}}`)
}

func TestOffHereBeforeItCame(t *testing.T) {
	b := ready(t)
	b.edit("enabledPlugins", "a@m", false) // installed off, by its author's default
	b.record("a@m")
	b.holds1(b.look(), map[string]Why{})
	b.wants(`{"a@m":false}`, onlyM, "{}")
	b.declare(Shared, withA)
	b.holds1(b.look(), map[string]Why{})
	b.wants(`{"a@m":false}`, withA, `{"enabledPlugins":{"a@m":false}}`)

	// Turned on before anybody else has it, it may be an old copy of before it
	// was turned off: it is asked, and the answer is every profile's.
	b = ready(t)
	b.edit("enabledPlugins", "a@m", false)
	b.record("a@m")
	b.look()
	b.look()
	b.edit("enabledPlugins", "a@m", true)
	p := b.look()
	b.holds1(p, map[string]Why{ptrA: OnAgain})
	b.wants(`{"a@m":true}`, onlyM, "{}")
	b.take(p, TakeLive)
	b.look()
	b.wants(`{"a@m":true}`, withA, "{}")

	// Off here and taken out for all: both say it is not on.
	b = with(t)
	b.edit("enabledPlugins", "a@m", false)
	b.declare(Shared, onlyM)
	b.holds1(b.look(), map[string]Why{})
	b.wants(`{"a@m":false}`, onlyM, "{}")
	// Turned on there again, with no install, it is asked about.
	b.edit("enabledPlugins", "a@m", true)
	b.holds1(b.look(), map[string]Why{ptrA: OnAgain})
	b.wants(`{"a@m":true}`, onlyM, "{}")

	// One that was installed and never on, turned on: a person did it.
	b = ready(t)
	b.record("a@m")
	b.look()
	b.edit("enabledPlugins", "a@m", true)
	b.look()
	b.wants(`{"a@m":true}`, withA, "{}")
}

func TestASwitchOfWhatNobodyInstalls(t *testing.T) {
	b := ready(t)
	b.edit("enabledPlugins", "x@builtin", false)
	b.edit("enabledPlugins", "y@synced", true)
	b.look()
	b.wants(`{"x@builtin":false,"y@synced":true}`, onlyM, `{"enabledPlugins":{"x@builtin":false,"y@synced":true}}`)
}

func TestAnotherSourceWaits(t *testing.T) {
	b := with(t)
	const moved = `{"enabledPlugins":{"a@m":true,"b@m":true},"extraKnownMarketplaces":{"m":{"source":{"repo":"o/other","source":"github"}}}}`
	b.declare(Shared, moved)
	p := b.look()
	b.holds1(p, map[string]Why{ptrM: NewSource, "/enabledPlugins/b@m": NoMarket})
	if strings.Contains(string(b.live), "other") {
		t.Errorf("written: %s", b.live)
	}
	b.take(p, TakeDeclared, ptrM)
	b.look()
	b.look()
	b.wants(`{"a@m":true,"b@m":true}`, moved, "{}")

	// Changed here and by the group, it waits for that.
	b = with(t)
	b.edit("extraKnownMarketplaces", "m", from("mine"))
	b.declare(Shared, moved)
	b.holds1(b.look(), map[string]Why{ptrM: BothChanged, "/enabledPlugins/b@m": NoMarket})

	// The owner's own change of it goes to who gives it, and waits elsewhere.
	b = with(t)
	b.edit("extraKnownMarketplaces", "m", from("mine"))
	b.look()
	if got := b.layer(Shared); !strings.Contains(got, "o/mine") || b.layer(Profile) != "{}" {
		t.Errorf("shared %s, profile %s", got, b.layer(Profile))
	}
}

func TestTrustIsTheOwnersWord(t *testing.T) {
	auto := func(on bool) map[string]any { m := from("m"); m["autoUpdate"] = on; return m }
	b := with(t)
	b.declare(Shared, `{"enabledPlugins":{"a@m":true},"extraKnownMarketplaces":{"m":{"autoUpdate":true,"source":{"repo":"o/m","source":"github"}}}}`)
	b.look()
	b.now = b.now.Add(3 * time.Hour)
	b.edit("extraKnownMarketplaces", "m", from("m")) // as `marketplace add` leaves it
	b.look()
	if !strings.Contains(string(b.live), `"autoUpdate":true`) && !strings.Contains(string(b.live), `"autoUpdate": true`) {
		t.Errorf("not written again: %s", b.live)
	}
	b.edit("extraKnownMarketplaces", "m", auto(false)) // the switch in the app
	b.look()
	if got := b.layer(Shared); !strings.Contains(got, `"autoUpdate":false`) || b.layer(Profile) != "{}" {
		t.Errorf("shared %s, profile %s", got, b.layer(Profile))
	}
}

// The official marketplace is every machine's with no declaration.
func TestOneOfTheOfficialMarketplace(t *testing.T) {
	b := newDesk(t, "{}", "{}", "", "{}")
	b.disk.Known["claude-plugins-official"] = true
	b.look()
	b.install("o@claude-plugins-official")
	b.look()
	b.wants(`{"o@claude-plugins-official":true}`, `{"enabledPlugins":{"o@claude-plugins-official":true}}`, "{}")
}

// What a person installs over what the profile says stays the profile's, and
// a marketplace whose address has a credential goes nowhere.
func TestWhatIsNotEveryProfiles(t *testing.T) {
	b := newDesk(t, onlyM, `{"enabledPlugins":{"a@m":false}}`, "", `{"enabledPlugins":{"a@m":false},"extraKnownMarketplaces":{`+mkt+`}}`)
	b.disk.Known["m"] = true
	b.look()
	b.install("a@m")
	b.look()
	b.wants(`{"a@m":true}`, onlyM, `{"enabledPlugins":{"a@m":true}}`)

	b = newDesk(t, "{}", "{}", "", "{}")
	b.look()
	b.edit("extraKnownMarketplaces", "p", map[string]any{"source": map[string]any{"source": "git", "url": "https://me:ghp_0123456789abcdefghijABCDEFGHIJ012345@example.com/p.git"}})
	b.disk.Known["p"] = true
	b.install("x@p")
	p := b.look()
	b.holds1(p, map[string]Why{"/extraKnownMarketplaces/p": LooksSecret, "/enabledPlugins/x@p": NoMarket})
	if strings.Contains(b.layer(Shared)+b.layer(Profile), "ghp_") {
		t.Errorf("held %v, shared %s, profile %s", held(p), b.layer(Shared), b.layer(Profile))
	}
	b.wants(`{"x@p":true}`, "{}", "{}")

	// One of a marketplace nobody declares, as an account's own, is this
	// machine's.
	b = newDesk(t, "{}", "{}", "", "{}")
	b.look()
	b.install("x@mine")
	b.look()
	b.wants(`{"x@mine":true}`, "{}", "{}")
	if got := b.layer(Machine); got != `{"enabledPlugins":{"x@mine":true}}` {
		t.Errorf("this machine's layer is %s", got)
	}
}

func TestAPluginWaitsForItsMarketplace(t *testing.T) {
	b := newDesk(t, `{"enabledPlugins":{"a@m":true,"f@m":false,"o@claude-plugins-official":true,"x@builtin":true}}`, "{}", "", "{}")
	b.holds1(b.look(), map[string]Why{ptrA: NoMarket})
	b.wants(`{"f@m":false,"o@claude-plugins-official":true,"x@builtin":true}`, `{"enabledPlugins":{"a@m":true,"f@m":false,"o@claude-plugins-official":true,"x@builtin":true}}`, "{}")
	b.declare(Shared, `{"enabledPlugins":{"a@m":true,"o@claude-plugins-official":true,"x@builtin":true},"extraKnownMarketplaces":{`+mkt+`}}`)
	b.holds1(b.look(), map[string]Why{})
}

func TestAMarketplaceThatIsAFolder(t *testing.T) {
	dir := func(path string) string {
		return `{"enabledPlugins":{"a@d":true},"extraKnownMarketplaces":{"d":{"source":{"path":"` + path + `","source":"directory"}}}}`
	}
	places := func(path string) Folder {
		return map[string]Folder{`C:\src\d`: Everywhere, `D:\mine`: Here, `C:\src\gone`: Missing}[path]
	}
	// One every machine has, but this one.
	b := newDesk(t, dir(`C:\\src\\gone`), "{}", "", "{}")
	b.disk.Folder = places
	b.holds1(b.look(), map[string]Why{"/enabledPlugins/a@d": NoFolder, "/extraKnownMarketplaces/d": NoFolder})
	b.wants("", dir(`C:\\src\\gone`), "{}")

	// One of this machine's alone, and its plugin, go no further.
	b = newDesk(t, "{}", "{}", "", "{}")
	b.disk.Folder = places
	b.look()
	b.edit("extraKnownMarketplaces", "d", map[string]any{"source": map[string]any{"source": "directory", "path": `D:\mine`}})
	b.disk.Known["d"] = true
	b.install("a@d")
	b.look()
	b.wants(`{"a@d":true}`, "{}", "{}")
	if got := b.layer(Machine); !strings.Contains(got, `D:\\mine`) || !strings.Contains(got, `{"a@d":true}`) {
		t.Errorf("this machine's layer is %s", got)
	}

	// One of the workspace is every profile's.
	b = newDesk(t, "{}", "{}", "", "{}")
	b.disk.Folder = places
	b.look()
	b.edit("extraKnownMarketplaces", "d", map[string]any{"source": map[string]any{"source": "directory", "path": `C:\src\d`}})
	b.disk.Known["d"] = true
	b.install("a@d")
	b.look()
	b.wants(`{"a@d":true}`, dir(`C:\\src\\d`), "{}")
}

func TestOneFromTheNetworkIsNeverShared(t *testing.T) {
	b := newDesk(t, "{}", "{}", "", "{}")
	b.disk.Folder = func(string) Folder { return Never }
	b.look()
	b.edit("extraKnownMarketplaces", "d", map[string]any{"source": map[string]any{"source": "directory", "path": `\\host\share`}})
	b.disk.Known["d"] = true
	b.holds1(b.look(), map[string]Why{"/extraKnownMarketplaces/d": NoFolder})
	if b.layer(Shared)+b.layer(Profile) != "{}{}" {
		t.Error("it went into a layer")
	}

	// Nor is one that is shared moved there.
	b = with(t)
	b.disk.Folder = func(string) Folder { return Never }
	b.edit("extraKnownMarketplaces", "m", map[string]any{"source": map[string]any{"source": "directory", "path": `\\host\share`}})
	b.holds1(b.look(), map[string]Why{ptrM: NoFolder})
	if b.layer(Shared) != withA {
		t.Errorf("the shared layer is %s", b.layer(Shared))
	}
}

// With records that do not read, the plugins are left as they are, and what
// is remembered of them stays.
func TestRecordsThatDoNotRead(t *testing.T) {
	b := with(t)
	b.plugins = nil
	b.edit("enabledPlugins", "a@m", nil)
	b.edit("enabledPlugins", "z@m", true)
	b.declare(Shared, `{"enabledPlugins":{"a@m":true,"n@m":true},"extraKnownMarketplaces":{`+mkt+`},"language":"es"}`)
	for range 2 {
		b.holds1(b.look(), map[string]Why{})
		b.wants(`{"z@m":true}`, `{"enabledPlugins":{"a@m":true,"n@m":true},"extraKnownMarketplaces":{`+mkt+`},"language":"es"}`, "{}")
	}
	if !strings.Contains(string(b.live), `"es"`) {
		t.Error("nothing else was written")
	}
	b.plugins = &b.disk
	b.look() // a went with no uninstall, n came, and z has no record yet
	b.wants(`{"a@m":true,"n@m":true,"z@m":true}`, `{"enabledPlugins":{"a@m":true,"n@m":true},"extraKnownMarketplaces":{`+mkt+`},"language":"es"}`, "{}")
}

// What a run that stopped was doing is taken up once the records read again.
func TestAStoppedRunWaitsForTheRecords(t *testing.T) {
	for parts := range all {
		b := with(t)
		b.uninstall("a@m")
		p, err := Look(b.input())
		if err != nil {
			t.Fatal(err)
		}
		b.do(p, parts)
		b.plugins = nil
		b.edit("env", "X", "1")
		b.look()
		b.plugins = &b.disk
		b.look()
		b.wants(`{}`, withA, `{"$ruki":{"removed":["/enabledPlugins/a@m"]},"env":{"X":"1"}}`)

		b = ready(t)
		b.declare(Shared, withA)
		if p, err = Look(b.input()); err != nil {
			t.Fatal(err)
		}
		b.do(p, parts)
		b.plugins = nil
		b.look()
		b.plugins = &b.disk
		b.look()
		b.wants(`{"a@m":true}`, withA, "{}")
	}
}

// One that a run was putting back when it stopped is put back, however many
// runs that cannot read the records, and stop too, come between.
func TestWhatWasBeingPutBackIsPutBack(t *testing.T) {
	for parts := range all {
		b := ready(t)
		old := b.live
		b.declare(Shared, withA)
		b.look()
		b.now = b.now.Add(time.Hour)
		b.live = old
		p, err := Look(b.input())
		if err != nil || len(p.Wrote) != 1 {
			t.Fatalf("writes %v, %v", p.Wrote, err)
		}
		b.do(p, 3)
		b.plugins = nil
		b.edit("env", "X", "1")
		if p, err = Look(b.input()); err != nil {
			t.Fatal(err)
		}
		b.do(p, parts)
		b.look()
		b.plugins = &b.disk
		b.holds1(b.look(), map[string]Why{})
		b.wants(`{"a@m":true}`, withA, `{"env":{"X":"1"}}`)
	}
}

func TestWhatWaitsIsNotForgottenWithTheRecords(t *testing.T) {
	b := with(t)
	b.uninstall("a@m")
	b.look()
	b.edit("enabledPlugins", "a@m", true)
	p := b.look()
	b.holds1(p, map[string]Why{ptrA: OnAgain})
	b.plugins = nil
	b.look()
	b.plugins = &b.disk
	b.holds1(b.look(), map[string]Why{ptrA: OnAgain})
}

// What is remembered of the plugins while the records do not read is what was
// before: what waited, what stays the file's own, and what it held.
func TestWhatIsRememberedWithoutRecords(t *testing.T) {
	without := func(b *desk) {
		b.plugins = nil
		b.edit("env", "X", "1")
		b.look()
		b.plugins = &b.disk
	}
	two := `{"enabledPlugins":{"a@m":true,"b@m":true},"extraKnownMarketplaces":{` + mkt + `}}`
	off := map[string]Why{ptrA: ManyOff, "/enabledPlugins/b@m": ManyOff}
	b := newDesk(t, two, "{}", "", two)
	b.disk.Known["m"] = true
	b.record("a@m")
	b.record("b@m")
	b.look()
	b.edit("enabledPlugins", "a@m", false)
	b.edit("enabledPlugins", "b@m", false)
	b.holds1(b.look(), off)
	without(b)
	b.holds1(b.look(), off)

	// Claude Code's own record of what an old copy brought back is no news,
	// though it came while nothing was read.
	b = with(t)
	b.uninstall("a@m")
	b.look()
	b.edit("enabledPlugins", "a@m", true)
	b.holds1(b.look(), map[string]Why{ptrA: OnAgain})
	without(b)
	b.start()
	b.holds1(b.look(), map[string]Why{ptrA: OnAgain})

	// A profile met with plugins of its own keeps them so.
	six := `{"enabledPlugins":{"a@m":true,"b@m":true,"c@m":true,"d@m":true,"e@m":true,"f@m":true},"extraKnownMarketplaces":{` + mkt + `},"language":"es"}`
	b = newDesk(t, "{}", "{}", "", six)
	b.disk.Known["m"] = true
	for _, id := range []string{"a@m", "b@m", "c@m", "d@m", "e@m", "f@m"} {
		b.record(id)
	}
	b.look()
	seen := maps.Clone(b.state.Seen[ptrA])
	b.plugins = nil
	if p := b.look(); p.Lost() {
		t.Fatalf("lost: %v", p.Gone)
	}
	if !maps.Equal(seen, b.state.Seen[ptrA]) {
		t.Errorf("seen %v, then %v", seen, b.state.Seen[ptrA])
	}
	b.plugins = &b.disk
	if p := b.look(); len(p.Captures)+len(p.Held) > 0 || len(p.Kept) < 7 {
		t.Errorf("captures %v, holds %v, keeps %d", p.Captures, held(p), len(p.Kept))
	}

	// And a repair then misses nothing.
	b = with(t)
	b.plugins = nil
	b.look()
	good := b.live
	b.live = []byte(`{"a":`)
	if r, err := Restore(b.input(), [][]byte{good}, false, false); err != nil || len(r.Missing) > 0 {
		t.Errorf("missing %v, %v", r.Missing, err)
	}
}

// One uninstalled beside one that an old copy took away: each is judged by
// itself.
func TestAnUninstallIsNoPattern(t *testing.T) {
	two := `{"enabledPlugins":{"a@m":true,"b@m":true},"extraKnownMarketplaces":{` + mkt + `}}`
	b := newDesk(t, two, "{}", "", two)
	b.disk.Known["m"] = true
	b.record("a@m")
	b.record("b@m")
	b.look()
	b.uninstall("a@m")
	b.edit("enabledPlugins", "b@m", nil)
	b.holds1(b.look(), map[string]Why{})
	b.wants(`{"b@m":true}`, two, `{"$ruki":{"removed":["/enabledPlugins/a@m"]}}`)
}

// An uninstall that waits is no sign that the next one is a loss of them all.
func TestAnUninstallAfterOneThatWaits(t *testing.T) {
	two := `{"enabledPlugins":{"a@m":true,"b@m":true},"extraKnownMarketplaces":{` + mkt + `}}`
	b := newDesk(t, two, "{}", "", two)
	b.disk.Known["m"] = true
	b.record("a@m")
	b.record("b@m")
	b.look()
	b.uninstall("a@m")
	b.declare(Profile, `{"enabledPlugins":{"a@m":false}}`)
	b.holds1(b.look(), map[string]Why{ptrA: BothChanged})
	b.uninstall("b@m")
	b.holds1(b.look(), map[string]Why{ptrA: BothChanged})
	b.wants(`{}`, two, `{"$ruki":{"removed":["/enabledPlugins/b@m"]},"enabledPlugins":{"a@m":false}}`)
}

// Records made again, or all lost at once, are no uninstall.
func TestRecordsThatWereLost(t *testing.T) {
	two := `{"enabledPlugins":{"a@m":true,"b@m":true},"extraKnownMarketplaces":{` + mkt + `}}`
	for name, lose := range map[string]func(b *desk){
		"remade":      func(b *desk) { b.disk.Aside = []string{"1"}; delete(b.disk.Installed, "a@m") },
		"all at once": func(b *desk) { clear(b.disk.Installed) },
		"all at once, and a session since": func(b *desk) {
			clear(b.disk.Installed)
			b.disk.Left["a@m"], b.disk.Left["b@m"] = b.now, b.now
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newDesk(t, two, "{}", "", two)
			b.disk.Known["m"] = true
			b.record("a@m")
			b.record("b@m")
			b.look()
			lose(b)
			b.edit("enabledPlugins", "a@m", nil)
			b.holds1(b.look(), map[string]Why{ptrA: GoneAgain})
			b.wants(`{"b@m":true}`, two, "{}")
		})
	}
	// All of them uninstalled, one after the other, are no loss.
	all := newDesk(t, two, "{}", "", two)
	all.disk.Known["m"] = true
	all.record("a@m")
	all.record("b@m")
	all.look()
	all.uninstall("a@m")
	all.uninstall("b@m")
	all.look()
	all.wants("{}", two, `{"$ruki":{"removed":["/enabledPlugins/a@m","/enabledPlugins/b@m"]}}`)
	// Nor with their marketplace, though nothing marks them, as a project has
	// each too.
	all = newDesk(t, two, "{}", "", two)
	all.disk.Known["m"] = true
	all.record("a@m")
	all.record("b@m")
	all.look()
	all.drop("m")
	clear(all.disk.Left)
	all.holds1(all.look(), map[string]Why{})
	if strings.Contains(string(all.live), "@m") {
		t.Errorf("put back: %s", all.live)
	}
	// And they are heard again from then on: the ones put aside stay there.
	b := newDesk(t, two, "{}", "", two)
	b.disk.Known["m"] = true
	b.record("a@m")
	b.record("b@m")
	b.look()
	b.disk.Aside = []string{"1"}
	b.look()
	b.uninstall("a@m")
	b.look()
	b.wants(`{"b@m":true}`, two, `{"$ruki":{"removed":["/enabledPlugins/a@m"]}}`)
}

// What was installed goes where it was to go, however a run stops, and
// whatever it waits for first.
func TestAnInstallIsNewsUntilItIsSettled(t *testing.T) {
	for parts := range all {
		b := ready(t)
		b.install("a@m")
		p, err := Look(b.input())
		if err != nil {
			t.Fatal(err)
		}
		b.do(p, parts)
		b.now = b.now.Add(time.Minute)
		b.look()
		b.wants(`{"a@m":true}`, withA, "{}")
	}
	b := ready(t)
	b.policy.HoldWidening = true
	b.install("a@m")
	first := b.look()
	b.holds1(first, map[string]Why{ptrA: Widening})
	for range 3 {
		again := b.look()
		if again.Held[0].ID() != first.Held[0].ID() {
			t.Fatalf("it waits for another reason: %v", again.Held)
		}
	}
	b.take(first, TakeLive)
	b.look()
	b.wants(`{"a@m":true}`, withA, "{}")
}

// A run that stopped before its layers had what it captured is taken up by
// the records as they are now.
func TestAStoppedCaptureGoesByTheRecordsNow(t *testing.T) {
	b := with(t)
	old := b.live
	b.uninstall("a@m")
	gone := b.live
	p, err := Look(b.input())
	if err != nil {
		t.Fatal(err)
	}
	b.do(p, 1)
	b.live = old
	b.record("a@m") // installed again, and an old copy saved over it
	b.live = gone
	b.look()
	b.wants(`{"a@m":true}`, withA, "{}")

	b = ready(t)
	b.install("a@m")
	on := b.live
	if p, err = Look(b.input()); err != nil {
		t.Fatal(err)
	}
	b.do(p, 1)
	b.uninstall("a@m")
	b.live = on
	b.holds1(b.look(), map[string]Why{ptrA: OnAgain})
	b.start()
	b.holds1(b.look(), map[string]Why{ptrA: OnAgain})
	b.wants(`{"a@m":true}`, onlyM, "{}")
}

// What went into the layers has nowhere else to go, wherever the run stopped:
// taken out for all since, an old copy does not bring it back for the others.
// Nor does what was turned off before it went further.
func TestWhatWentIsNoNews(t *testing.T) {
	// Right after the layers have it, the state knows of it what the whole of
	// the look would have left.
	b := newDesk(t, "{}", "{}", "", "{}")
	b.look()
	b.add("m")
	b.install("a@m")
	for _, then := range []func(){func() {}, func() { b.uninstall("a@m") }, func() { b.install("a@m") }, func() { b.drop("m") }} {
		then()
		p, err := Look(b.input())
		if err != nil {
			t.Fatal(err)
		}
		if p.Middle == nil || !reflect.DeepEqual(onDisk(*p.Middle).Plugins, onDisk(p.State).Plugins) {
			t.Errorf("after the layers %+v, and at the end %+v", p.Middle, p.State.Plugins)
		}
		b.do(p, all)
	}
	b = with(t)
	b.uninstall("a@m")
	b.declare(Profile, `{"enabledPlugins":{"a@m":false}}`)
	p := b.look()
	b.holds1(p, map[string]Why{ptrA: BothChanged})
	b.take(p, TakeLive)
	p, err := Look(b.input())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Captures) != 1 || !b.state.Plugins.Gone[ptrA] || p.Middle.Plugins.Gone[ptrA] {
		t.Errorf("captured %v, after the layers %+v", p.Captures, p.Middle.Plugins)
	}

	for parts := 2; parts <= all; parts++ {
		b := ready(t)
		b.install("a@m")
		on := b.live
		p, err := Look(b.input())
		if err != nil {
			t.Fatal(err)
		}
		b.do(p, parts)
		b.declare(Shared, onlyM)
		b.edit("enabledPlugins", "a@m", false)
		b.look()
		b.now = b.now.Add(time.Hour)
		b.live = on
		if p = b.look(); len(p.Captures) > 0 || held(p)[ptrA] == "" {
			t.Errorf("stopped after %d: captured %v, held %v", parts, p.Captures, held(p))
		}
		b.wants(`{"a@m":true}`, onlyM, "{}")

		// The group gave it, and no look saw it on: it was here all the same.
		b = ready(t)
		b.declare(Shared, withA)
		b.edit("enabledPlugins", "a@m", true)
		on = b.live
		b.edit("enabledPlugins", "a@m", false)
		b.record("a@m")
		if p, err = Look(b.input()); err != nil {
			t.Fatal(err)
		}
		b.do(p, parts)
		b.declare(Shared, onlyM)
		b.declare(Profile, "{}")
		b.look()
		b.now = b.now.Add(time.Hour)
		b.live = on
		if b.look(); b.layer(Shared) != onlyM {
			t.Errorf("given, and stopped after %d: the shared layer is %s", parts, b.layer(Shared))
		}

		if parts == 2 {
			continue // it does not know that the layers have it
		}
		b = with(t)
		b.uninstall("a@m")
		if p, err = Look(b.input()); err != nil {
			t.Fatal(err)
		}
		b.do(p, parts)
		b.declare(Profile, "{}") // given back to this profile, from another machine
		b.look()
		b.wants(`{"a@m":true}`, withA, "{}")
	}

	b = ready(t)
	b.edit("extraKnownMarketplaces", "q", map[string]any{"source": map[string]any{"source": "git", "url": "https://u:p@h.example/q.git"}})
	b.disk.Known["q"] = true
	b.install("a@q") // it waits for its marketplace, which waits for a word
	on := b.live
	if p := b.look(); held(p)["/enabledPlugins/a@q"] != NoMarket {
		t.Fatalf("held %v", held(p))
	}
	b.edit("enabledPlugins", "a@q", false)
	b.look()
	b.now = b.now.Add(time.Hour)
	b.live = on
	if p := b.look(); len(p.Captures) > 0 {
		t.Errorf("captured %v", p.Captures)
	}
	if _, ok := b.state.Plugins.Pending["/enabledPlugins/a@q"]; ok {
		t.Error("turned off and on by an old copy, and it is to go further still")
	}
}

// A mark that Claude Code left since the last look on the files of a plugin
// with no record says that it was uninstalled; one from before says nothing.
func TestWhatAMarkSays(t *testing.T) {
	given := func(t *testing.T) *desk {
		b := ready(t)
		b.now = b.now.Add(48 * time.Hour)
		b.declare(Shared, withA)
		return b
	}
	t.Run("since the last look", func(t *testing.T) {
		b := given(t)
		b.look()
		b.now = b.now.Add(time.Minute)
		b.disk.Left["a@m"] = b.now
		b.edit("enabledPlugins", "a@m", nil)
		b.look()
		b.wants("{}", withA, `{"$ruki":{"removed":["/enabledPlugins/a@m"]}}`)
	})
	t.Run("from before", func(t *testing.T) {
		b := given(t)
		b.disk.Left["a@m"] = b.now.Add(-24 * time.Hour)
		b.look()
		b.edit("enabledPlugins", "a@m", nil) // an old copy
		b.look()
		b.wants(`{"a@m":true}`, withA, "{}")
	})
	t.Run("cleared away since, with its files", func(t *testing.T) {
		b := given(t)
		b.disk.Left["a@m"] = b.now.Add(-24 * time.Hour)
		b.look()
		clear(b.disk.Left)
		b.edit("enabledPlugins", "a@m", nil)
		b.look()
		b.wants(`{"a@m":true}`, withA, "{}")
	})
	t.Run("beside records made again", func(t *testing.T) {
		b := given(t)
		b.look()
		b.now = b.now.Add(time.Minute)
		b.disk.Left["a@m"] = b.now
		b.disk.Aside = []string{"1"}
		b.edit("enabledPlugins", "a@m", nil)
		b.holds1(b.look(), map[string]Why{ptrA: GoneAgain})
		b.wants("{}", withA, "{}")
	})
}

// One installed and published by a look that stopped, and uninstalled before
// the next: its record was seen.
func TestUninstalledAfterAStop(t *testing.T) {
	for parts := 1; parts <= all; parts++ {
		b := ready(t)
		b.install("a@m")
		p, err := Look(b.input())
		if err != nil {
			t.Fatal(err)
		}
		b.do(p, parts)
		b.uninstall("a@m")
		clear(b.disk.Left) // a project has it too: nothing marks its files
		b.look()
		if strings.Contains(string(b.live), "a@m") {
			t.Errorf("stopped after %d, the uninstall is undone: %s", parts, b.live)
		}
	}
}

// Where what a person put there goes (D14f-1), and where what nobody did.
func TestTheLayerOfAPlugin(t *testing.T) {
	t.Run("answered, with no record", func(t *testing.T) {
		b := with(t)
		b.declare(Shared, onlyM)
		b.look()
		b.now = b.now.Add(2 * time.Hour)
		delete(b.disk.Installed, "a@m")
		b.edit("enabledPlugins", "a@m", true) // an old copy, and the owner says to keep it
		p := b.look()
		b.holds1(p, map[string]Why{ptrA: OnAgain})
		b.take(p, TakeLive)
		b.look()
		b.wants(`{"a@m":true}`, onlyM, `{"enabledPlugins":{"a@m":true}}`)

		b = ready(t)
		b.declare(Shared, "{}")
		delete(b.disk.Known, "m")
		b.look()
		b.now = b.now.Add(2 * time.Hour)
		b.edit("extraKnownMarketplaces", "m", from("m"))
		p = b.look()
		b.holds1(p, map[string]Why{ptrM: OnAgain})
		b.take(p, TakeLive)
		b.look()
		b.wants("", "{}", onlyM)
	})
	t.Run("the shared layer has it off", func(t *testing.T) {
		const off = `{"enabledPlugins":{"a@m":false},"extraKnownMarketplaces":{` + mkt + `}}`
		b := newDesk(t, off, "{}", "", onlyM)
		b.disk.Known["m"] = true
		b.look()
		b.install("a@m")
		b.look()
		b.wants(`{"a@m":true}`, off, `{"enabledPlugins":{"a@m":true}}`)
	})
	t.Run("the profile's gives its marketplace", func(t *testing.T) {
		b := newDesk(t, "{}", onlyM, "", onlyM)
		b.disk.Known["m"] = true
		b.look()
		b.install("a@m")
		b.look()
		b.wants(`{"a@m":true}`, "{}", withA)
	})
}

// One that had been here, and waits for another reason, waits as what came back
// once no layer says anything of it.
func TestWhatWaitsAndWasHereBefore(t *testing.T) {
	b := with(t)
	b.uninstall("a@m")
	b.look()
	b.wants("{}", withA, `{"$ruki":{"removed":["/enabledPlugins/a@m"]}}`)
	b.now = b.now.Add(2 * time.Hour)
	b.edit("enabledPlugins", "a@m", true)
	b.start() // a session, over an old copy
	b.declare(Profile, `{"enabledPlugins":{"a@m":false}}`)
	b.holds1(b.look(), map[string]Why{ptrA: BothChanged})
	b.declare(Shared, onlyM)
	b.declare(Profile, "{}")
	b.holds1(b.look(), map[string]Why{ptrA: TakenOut})
	b.wants(`{"a@m":true}`, onlyM, "{}")
}

// What a stopped run was publishing for this profile does not go to every one,
// once the group took it out of all meanwhile.
func TestAStoppedCaptureOfWhatCameBack(t *testing.T) {
	b := with(t)
	b.uninstall("a@m")
	b.look()
	b.now = b.now.Add(2 * time.Hour)
	b.edit("enabledPlugins", "a@m", true)
	b.start()
	p, err := Look(b.input())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Captures) != 1 || p.Captures[0].Level != Profile {
		t.Fatalf("captured %v", p.Captures)
	}
	b.do(p, 1)
	b.declare(Shared, onlyM)
	b.declare(Profile, "{}")
	b.holds1(b.look(), map[string]Why{ptrA: TakenOut})
	b.wants(`{"a@m":true}`, onlyM, "{}")
}

// What the group gives was here, though it never went into the file, and
// wherever the look that saw it stopped.
func TestWhatTheGroupGaveWasHere(t *testing.T) {
	for parts := 2; parts <= all; parts++ {
		b := ready(t)
		b.policy.HoldReceived = true
		b.declare(Shared, withA)
		b.edit("env", "X", "1")
		p, err := Look(b.input())
		if err != nil {
			t.Fatal(err)
		}
		b.do(p, parts)
		b.declare(Shared, onlyM)
		b.edit("enabledPlugins", "a@m", true)
		b.start()
		if p = b.look(); held(p)[ptrA] != TakenOut {
			t.Errorf("stopped after %d: held %v", parts, held(p))
		}
		if b.layer(Shared) != onlyM {
			t.Errorf("stopped after %d: published", parts)
		}
	}
}

// A marketplace taken out of the group, and back here by an old copy that a
// session followed, is no news either; and a plugin of it waits with it.
func TestAMarketplaceThatCameBack(t *testing.T) {
	b := ready(t)
	b.declare(Shared, "{}")
	delete(b.disk.Known, "m")
	b.look()
	b.now = b.now.Add(2 * time.Hour)
	b.live = []byte(onlyM)
	b.start()
	b.disk.Known["m"] = true
	p := b.look()
	b.holds1(p, map[string]Why{ptrM: TakenOut})
	b.install("a@m")
	p = b.look()
	b.holds1(p, map[string]Why{ptrM: TakenOut, ptrA: NoMarket})
	b.take(p, TakeLive, ptrM)
	b.look()
	b.wants(`{"a@m":true}`, withA, "{}")
}

// One turned off whose marketplace waits is turned off, with no marketplace
// needed for that; and with its marketplace answered, it goes along.
func TestAPluginBesideAMarketplaceThatWaits(t *testing.T) {
	const on = `{"enabledPlugins":{"a@q":true}}`
	q := map[string]any{"source": map[string]any{"source": "git", "url": "https://u:p@h.example/q.git"}}
	b := newDesk(t, on, "{}", "", on)
	b.record("a@q")
	b.look()
	b.edit("extraKnownMarketplaces", "q", q)
	b.disk.Known["q"] = true
	b.look()
	b.edit("enabledPlugins", "a@q", false)
	b.holds1(b.look(), map[string]Why{"/extraKnownMarketplaces/q": LooksSecret})
	b.wants(`{"a@q":false}`, on, `{"enabledPlugins":{"a@q":false}}`)

	b = ready(t)
	b.policy.HoldWidening = true
	b.edit("extraKnownMarketplaces", "n", from("n"))
	b.disk.Known["n"] = true
	b.install("a@n")
	p := b.look()
	b.holds1(p, map[string]Why{"/extraKnownMarketplaces/n": Widening, "/enabledPlugins/a@n": Widening})
	b.policy.HoldWidening = false
	b.edit("extraKnownMarketplaces", "n", nil)
	b.edit("extraKnownMarketplaces", "n", q)
	b.holds1(b.look(), map[string]Why{"/extraKnownMarketplaces/n": LooksSecret, "/enabledPlugins/a@n": NoMarket})
	waiting := b.look().Held
	b.policy.Take = map[string]Take{}
	for _, h := range waiting {
		if h.Pointer == "/extraKnownMarketplaces/n" {
			b.policy.Take[h.ID()] = TakeLive
		}
	}
	p = b.step()
	b.policy.Take = nil
	b.holds1(p, map[string]Why{})
	if len(p.Captures) != 2 {
		t.Errorf("the plugin does not go with its marketplace: %v", p.Captures)
	}
}

// What the owner answered is done, however many runs stop, and cannot read the
// records, before it is.
func TestAnAnswerOutlastsTheStops(t *testing.T) {
	for parts := range all {
		b := with(t)
		b.uninstall("a@m")
		b.look()
		b.edit("enabledPlugins", "a@m", true)
		b.look()
		b.start()
		b.take(b.look(), TakeLive)
		p, err := Look(b.input())
		if err != nil || len(p.Captures) != 1 {
			t.Fatalf("captures %v, %v", p.Captures, err)
		}
		b.do(p, 1)
		b.plugins = nil
		b.edit("env", "X", "1")
		if p, err = Look(b.input()); err != nil {
			t.Fatal(err)
		}
		b.do(p, parts)
		b.look()
		b.plugins = &b.disk
		b.holds1(b.look(), map[string]Why{})
		b.wants(`{"a@m":true}`, withA, `{"env":{"X":"1"}}`)
	}
}

// An uninstall that waits, as the group changed the same meanwhile, is one
// still when the group's change is taken back.
func TestAnUninstallThatWaits(t *testing.T) {
	b := with(t)
	b.uninstall("a@m")
	b.declare(Profile, `{"enabledPlugins":{"a@m":false}}`)
	for range 2 {
		b.holds1(b.look(), map[string]Why{ptrA: BothChanged})
	}
	b.declare(Profile, "{}")
	b.look()
	b.wants(`{}`, withA, `{"$ruki":{"removed":["/enabledPlugins/a@m"]}}`)

	b = ready(t)
	b.edit("env", "X", "1")
	b.look()
	b.drop("m")
	moved := `{"extraKnownMarketplaces":{"m":{"source":{"repo":"o/other","source":"github"}}}}`
	b.declare(Shared, moved)
	for range 2 {
		b.holds1(b.look(), map[string]Why{ptrM: BothChanged})
	}
	b.declare(Shared, onlyM)
	b.holds1(b.look(), map[string]Why{})
	b.wants("", onlyM, `{"$ruki":{"removed":["/extraKnownMarketplaces/m"]},"env":{"X":"1"}}`)
}

func TestWhatArrivesCanBeAskedFirst(t *testing.T) {
	b := ready(t)
	b.policy.HoldReceived = true
	b.declare(Shared, `{"enabledPlugins":{"a@m":true},"extraKnownMarketplaces":{`+mkt+`,"n":{"source":{"repo":"o/n","source":"github"}}}}`)
	p := b.look()
	b.holds1(p, map[string]Why{ptrA: Arrived, "/extraKnownMarketplaces/n": Arrived})
	b.take(p, TakeDeclared, ptrA)
	b.look()
	b.wants(`{"a@m":true}`, `{"enabledPlugins":{"a@m":true},"extraKnownMarketplaces":{`+mkt+`,"n":{"source":{"repo":"o/n","source":"github"}}}}`, "{}")
}

// An undo of what went to every profile takes it from every profile.
func TestUndoOfASharedCapture(t *testing.T) {
	b := ready(t)
	b.install("a@m")
	p := b.look()
	if len(p.Captures) != 1 || p.Captures[0].Level != Shared || p.Captures[0].Old != "" {
		t.Fatalf("captures %+v", p.Captures)
	}
	src, err := PutBack(b.layers, Back{Pointer: ptrA, Level: Shared}, b.home, b.policy)
	if err != nil {
		t.Fatal(err)
	}
	b.layers = src
	b.state = b.state.Undone(ptrA, p.Captures[0].New, "", b.now)
	b.look()
	b.wants("", onlyM, "{}")
}

func TestARepairPutsPluginsBack(t *testing.T) {
	b := with(t)
	good := b.live
	b.live = []byte(`{"a":`)
	r, err := Restore(b.input(), [][]byte{good}, false, false)
	if err != nil || len(r.Missing) > 0 {
		t.Fatalf("%v, missing %v", err, r.Missing)
	}
	b.live, b.state = r.Live, r.State
	b.look()
	b.wants(`{"a@m":true}`, withA, "{}")
}

func TestWhatWidensOfPlugins(t *testing.T) {
	gh := `{"source":{"repo":"o/m","source":"github"}}`
	for _, c := range []struct {
		ptr, was, is string
		want         bool
	}{
		{ptrA, "", "true", true},
		{ptrA, "false", "true", true},
		{ptrA, "true", "false", false},
		{ptrA, "true", "", false},
		{ptrA, "", "false", false},
		{ptrA, "", `["1.0.0"]`, true},
		{ptrA, "true", `["1.0.0"]`, false},
		{ptrM, "", gh, true},
		{ptrM, gh, "", false},
		{ptrM, gh, `{"source":{"repo":"o/n","source":"github"}}`, true},
		{ptrM, gh, `{"autoUpdate":true,"source":{"repo":"o/m","source":"github"}}`, true},
		{ptrM, gh, `{"autoUpdate":false,"source":{"repo":"o/m","source":"github"}}`, false},
	} {
		if got := Widens(c.ptr, c.was, c.is); got != c.want {
			t.Errorf("%s from %q to %q widens: %v", c.ptr, c.was, c.is, got)
		}
	}
}

func TestPluginIds(t *testing.T) {
	for ptr, want := range map[string][2]string{
		"/enabledPlugins/a@m":          {"a@m", "m"},
		"/enabledPlugins/a@b@m":        {"a@b@m", "m"},
		"/enabledPlugins/a@builtin":    {"a@builtin", ""},
		"/enabledPlugins/a@synced":     {"a@synced", ""},
		"/enabledPlugins/a@inline":     {"a@inline", ""},
		"/enabledPlugins/a@skills-dir": {"a@skills-dir", ""},
		"/enabledPlugins/a":            {"a", ""},
		"/enabledPlugins/@m":           {"@m", ""},
		"/enabledPlugins":              {"", ""},
		"/env/a@m":                     {"", ""},
	} {
		if id, from := pluginOf(ptr); [2]string{id, from} != want {
			t.Errorf("%s is %q of %q", ptr, id, from)
		}
	}
	if !slices.Equal([]bool{outside("/enabledPlugins"), outside("/enabledPluginsX/a"), outside("/extraKnownMarketplaces/m"), outside("/env/x")}, []bool{true, false, true, false}) {
		t.Error("outside")
	}
}
