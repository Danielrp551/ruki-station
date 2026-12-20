package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/decl"
)

const (
	sharedPath  = "shared/settings.json"
	profilePath = "profiles/test/settings.json"
	machinePath = "machines/0a1b/test/settings.json"
)

// world is one machine's profile: its layers, its file, and what is
// remembered of it.
type world struct {
	t       *testing.T
	layers  Sources
	adopted *Sources
	home    Home
	live    []byte
	state   State
	plugins *Plugins // nil: no records are given
	policy  Policy
	now     time.Time
}

func newWorld(t *testing.T, shared, profile, machine string) *world {
	t.Helper()
	w := &world{t: t, home: home, now: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC), policy: Policy{EmptyParts: true}}
	for l, text := range []string{shared, profile, machine} {
		w.layers[l].Path = []string{sharedPath, profilePath, machinePath}[l]
		if text != "" {
			w.declare(Level(l), text)
		}
	}
	return w
}

// declare makes a layer text.
func (w *world) declare(l Level, text string) {
	w.t.Helper()
	data, err := decl.Normal(w.layers[l].Path, []byte(text))
	if err != nil {
		w.t.Fatal(err)
	}
	w.layers[l].Data = data
}

func (w *world) input() Input {
	return Input{Layers: w.layers, Live: w.live, Home: w.home, State: w.state, Adopted: w.adopted, Plugins: w.plugins, Now: w.now, Policy: w.policy}
}

// look looks, does what the plan says, and looks again: a plan done leaves
// nothing to do, and what it holds, held.
func (w *world) look() Plan {
	w.t.Helper()
	p, err := Look(w.input())
	if err != nil {
		w.t.Fatalf("look: %v", err)
	}
	w.do(p, all)
	w.still(p)
	w.now = w.now.Add(5 * time.Minute)
	return p
}

// all are the parts of a plan.
const all = 5

// do does the first parts of a plan, in their order.
func (w *world) do(p Plan, parts int) {
	w.t.Helper()
	w.policy.Take = nil // an answer is given once
	if p.Begin != nil {
		w.keep(*p.Begin)
	}
	if parts > 1 {
		for l, data := range p.Layers {
			if data != nil {
				w.layers[l].Data = data
			}
		}
	}
	if parts > 2 && p.Middle != nil {
		w.keep(*p.Middle)
	}
	if parts > 3 && p.Live != nil {
		w.live = p.Live
	}
	if parts > 4 {
		w.keep(p.State)
	}
}

// keep makes s what is remembered, as it is kept on disk between looks.
func (w *world) keep(s State) {
	w.t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		w.t.Fatal(err)
	}
	w.state = State{}
	if err := json.Unmarshal(data, &w.state); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) still(p Plan) {
	w.t.Helper()
	again, err := Look(w.input())
	if err != nil {
		w.t.Fatalf("a second look: %v", err)
	}
	if !quiet(again, p) {
		w.t.Fatalf("a second look is not still: writes %v, captures %v, holds %v\nafter one that wrote %v, captured %v, held %v\nfile %s",
			again.Wrote, again.Captures, again.Held, p.Wrote, p.Captures, p.Held, w.live)
	}
}

// quiet tells whether again, a look right after p was done, has nothing to
// do, and holds and keeps the same.
func quiet(again, p Plan) bool {
	same := func(a, b []Held) bool {
		return slices.EqualFunc(a, b, func(a, b Held) bool { return a.ID() == b.ID() })
	}
	return again.Live == nil && len(again.Captures) == 0 && same(again.Held, p.Held) && same(again.Kept, p.Kept)
}

// take answers t for each held, or kept, thing of p at pointers; all that is
// held when none is given.
func (w *world) take(p Plan, t Take, pointers ...string) {
	w.t.Helper()
	w.policy.Take = map[string]Take{}
	for _, ptr := range pointers {
		i := slices.IndexFunc(slices.Concat(p.Held, p.Kept), func(h Held) bool { return h.Pointer == ptr })
		if i < 0 {
			w.t.Fatalf("%s is neither held nor kept", ptr)
		}
	}
	for _, h := range p.Held {
		if len(pointers) == 0 || slices.Contains(pointers, h.Pointer) {
			w.policy.Take[h.ID()] = t
		}
	}
	for _, h := range p.Kept {
		if slices.Contains(pointers, h.Pointer) {
			w.policy.Take[h.ID()] = t
		}
	}
}

// app changes the file as the app does: read whole, changed, written whole.
func (w *world) app(change func(m map[string]any)) {
	w.t.Helper()
	m := map[string]any{}
	if w.live != nil {
		m = parsed(w.t, string(w.live))
	}
	change(m)
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		w.t.Fatal(err)
	}
	w.live = data
}

// rules reads or sets a list of rules of the file.
func rules(m map[string]any, key, list string, to ...string) []any {
	o, _ := m[key].(map[string]any)
	if o == nil {
		o = map[string]any{}
		m[key] = o
	}
	if to != nil {
		l := []any{}
		for _, r := range to {
			l = append(l, r)
		}
		o[list] = l
	}
	l, _ := o[list].([]any)
	return l
}

// holds tells whether the file holds exactly want, as JSON.
func (w *world) holds(want string) {
	w.t.Helper()
	a, err := json.Marshal(parsed(w.t, string(w.live)))
	if err != nil {
		w.t.Fatal(err)
	}
	b, err := json.Marshal(parsed(w.t, want))
	if err != nil {
		w.t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		w.t.Errorf("the file holds\n%s\nwant\n%s", a, b)
	}
}

// says tells whether a layer is exactly want, "" for no file.
func (w *world) says(l Level, want string) {
	w.t.Helper()
	got := ""
	if w.layers[l].Data != nil {
		b, err := json.Marshal(parsed(w.t, string(w.layers[l].Data)))
		if err != nil {
			w.t.Fatal(err)
		}
		got = string(b)
	}
	if want != "" {
		b, err := json.Marshal(parsed(w.t, want))
		if err != nil {
			w.t.Fatal(err)
		}
		want = string(b)
	}
	if got != want {
		w.t.Errorf("the %s layer is\n%s\nwant\n%s", l, got, want)
	}
}

func whys(p Plan) map[string]Why {
	out := map[string]Why{}
	for _, h := range p.Held {
		out[h.Pointer] = h.Why
	}
	return out
}

// untaken are the answers that could not be done.
func untaken(p Plan) map[string]Why {
	out := map[string]Why{}
	for _, h := range p.Untaken {
		out[h.Pointer] = h.Why
	}
	return out
}

// kept are the pointers of what stays the file's own.
func kept(p Plan) []string {
	var out []string
	for _, h := range p.Kept {
		out = append(out, h.Pointer)
	}
	return out
}

func captured(p Plan) []string {
	var out []string
	for _, c := range p.Captures {
		out = append(out, c.Level.String()+" "+c.Pointer)
	}
	return out
}

// A profile never looked at, with no file, is written as the layers say:
// each layer over the one below, the home in place of its name.
func TestANewProfileIsWritten(t *testing.T) {
	t.Parallel()
	w := newWorld(t,
		`{"language":"es","permissions":{"allow":["Bash(ls)","Bash(pwd)"]},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.exe"}]}]}}`,
		`{"$ruki":{"removed":["/permissions/allow/Bash(pwd)"]},"language":"en","permissions":{"allow":["Read(Z:\\RUKI-HOME\\x)"],"defaultMode":"plan"},"enabledPlugins":{"p@m":true},
		  "hooks":{"Stop":[{"hooks":[{"type":"command","command":"Z:\\RUKI-HOME\\b.exe","args":[]}]}]},"autoMode":{"allow":[]}}`,
		`{"model":"opus"}`)
	p := w.look()
	w.holds(`{"autoMode":{"allow":[]},"hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"}]},{"hooks":[{"args":[],"command":"C:\\Users\\Person\\b.exe","type":"command"}]}]},
		"language":"en","model":"opus","permissions":{"allow":["Bash(ls)","Read(C:\\Users\\Person\\x)"],"defaultMode":"plan"}}`)
	if !p.Met || len(p.Held) > 0 || len(p.Captures) > 0 || len(p.Kept) > 0 {
		t.Errorf("the plan: %+v", p)
	}
}

// What the group changes is written, and no more; what it takes away goes.
func TestTheGroupsChangesAreWritten(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "", `{"language":"es","cleanupPeriodDays":30,"permissions":{"allow":["a","b"]},"env":{"A":"1"}}`, `{"model":"opus"}`)
	w.look()
	w.declare(Profile, `{"language":"fr","permissions":{"allow":["b","c"],"deny":["d"]},"env":{"A":"1","B":"2"}}`)
	p := w.look()
	w.holds(`{"language":"fr","env":{"A":"1","B":"2"},"model":"opus","permissions":{"allow":["b","c"],"deny":["d"]}}`)
	if want := []string{"/cleanupPeriodDays", "/env/B", "/language", "/permissions/allow/a", "/permissions/allow/c", "/permissions/deny/d"}; !slices.Equal(p.Wrote, want) {
		t.Errorf("wrote %v, want %v", p.Wrote, want)
	}
	w.declare(Profile, `{}`)
	w.declare(Machine, `{}`)
	w.look()
	w.holds(`{}`)
}

// What the app changes goes where it is decided: a machine key to this
// machine's layer, any other to the profile's, over the shared layer, which
// is never written.
func TestTheAppsChangesAreCaptured(t *testing.T) {
	t.Parallel()
	const shared = `{"language":"es","cleanupPeriodDays":30,"permissions":{"deny":["s1","s2"]},"hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"}]}]}}`
	for name, tc := range map[string]struct {
		change           func(m map[string]any)
		profile, machine string
	}{
		"a machine key":           {func(m map[string]any) { m["model"] = "sonnet"; m["fastMode"] = true }, `{"verbose":true,"permissions":{"allow":["a"]}}`, `{"model":"sonnet","fastMode":true}`},
		"a setting of its own":    {func(m map[string]any) { m["verbose"] = false }, `{"verbose":false,"permissions":{"allow":["a"]}}`, `{"model":"opus"}`},
		"one taken away":          {func(m map[string]any) { delete(m, "verbose") }, `{"permissions":{"allow":["a"]}}`, `{"model":"opus"}`},
		"a new one":               {func(m map[string]any) { m["env"] = map[string]any{"EDITOR": "code"} }, `{"env":{"EDITOR":"code"},"verbose":true,"permissions":{"allow":["a"]}}`, `{"model":"opus"}`},
		"a shared one changed":    {func(m map[string]any) { m["language"] = "fr" }, `{"language":"fr","verbose":true,"permissions":{"allow":["a"]}}`, `{"model":"opus"}`},
		"a shared one taken away": {func(m map[string]any) { delete(m, "language") }, `{"$ruki":{"removed":["/language"]},"verbose":true,"permissions":{"allow":["a"]}}`, `{"model":"opus"}`},
		"a rule added":            {func(m map[string]any) { rules(m, "permissions", "allow", "a", "b") }, `{"verbose":true,"permissions":{"allow":["a","b"]}}`, `{"model":"opus"}`},
		"a rule taken away":       {func(m map[string]any) { rules(m, "permissions", "allow", []string{}...) }, `{"verbose":true}`, `{"model":"opus"}`},
		"a shared rule taken away": {func(m map[string]any) { rules(m, "permissions", "deny", "s2") },
			`{"$ruki":{"removed":["/permissions/deny/s1"]},"verbose":true,"permissions":{"allow":["a"]}}`, `{"model":"opus"}`},
		"an event's hooks": {func(m map[string]any) {
			m["hooks"].(map[string]any)["Stop"] = []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": `C:\Users\Person\b.exe`, "args": []any{}}}}}
		}, `{"$ruki":{"removed":["/hooks/Stop"]},"hooks":{"Stop":[{"hooks":[{"args":[],"command":"Z:\\RUKI-HOME\\b.exe","type":"command"}]}]},"verbose":true,"permissions":{"allow":["a"]}}`, `{"model":"opus"}`},
		"an event's hooks taken away": {func(m map[string]any) { delete(m, "hooks") }, `{"$ruki":{"removed":["/hooks/Stop"]},"verbose":true,"permissions":{"allow":["a"]}}`, `{"model":"opus"}`},
		"a list of autoMode's":        {func(m map[string]any) { rules(m, "autoMode", "allow", "x") }, `{"autoMode":{"allow":["x"]},"verbose":true,"permissions":{"allow":["a"]}}`, `{"model":"opus"}`},
		"one left empty":              {func(m map[string]any) { rules(m, "autoMode", "allow", []string{}...) }, `{"verbose":true,"permissions":{"allow":["a"]}}`, `{"model":"opus"}`},
		"plugins, not yet":            {func(m map[string]any) { m["enabledPlugins"] = map[string]any{"p@m": true} }, `{"verbose":true,"permissions":{"allow":["a"]}}`, `{"model":"opus"}`},
		"the same in other words":     {func(m map[string]any) { m["cleanupPeriodDays"] = json.Number("3.0e1") }, `{"verbose":true,"permissions":{"allow":["a"]}}`, `{"model":"opus"}`},
	} {
		w := newWorld(t, shared, `{"verbose":true,"permissions":{"allow":["a"]}}`, `{"model":"opus"}`)
		w.look()
		w.app(tc.change)
		if name == "one left empty" {
			// The list has to be there with no element, not absent.
			w.app(func(m map[string]any) { m["autoMode"] = map[string]any{"allow": []any{}} })
			tc.profile = `{"autoMode":{"allow":[]},"verbose":true,"permissions":{"allow":["a"]}}`
		}
		before := string(w.live)
		p := w.look()
		t.Run(name, func(t *testing.T) {
			w.t = t
			if len(p.Held) > 0 || p.Live != nil || string(w.live) != before {
				t.Errorf("held %v, wrote %v", p.Held, p.Wrote)
			}
			w.says(Shared, shared)
			w.says(Profile, tc.profile)
			w.says(Machine, tc.machine)
		})
	}
}

// A shared rule taken away in the profile comes back when the app adds it.
func TestARemovalIsTakenBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t, `{"language":"es","permissions":{"deny":["s1","s2"]}}`, `{"$ruki":{"removed":["/permissions/deny/s1","/language"]}}`, "")
	w.look()
	w.holds(`{"permissions":{"deny":["s2"]}}`)
	w.app(func(m map[string]any) { rules(m, "permissions", "deny", "s2", "s1") })
	w.look()
	w.says(Profile, `{"$ruki":{"removed":["/language"]}}`)
	w.app(func(m map[string]any) { m["language"] = "fr" })
	w.look()
	w.says(Profile, `{"language":"fr"}`)
}

// The reasons to wait, each alone: nothing of it is published nor written,
// and the next look, with nothing changed, holds it still.
func TestWhatWaits(t *testing.T) {
	t.Parallel()
	const profile = `{"language":"es","verbose":true,"permissions":{"allow":["a","b","c"],"deny":["d"]},"hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"}]}]}}`
	hook := func(command string) map[string]any {
		return map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command}}}
	}
	for name, tc := range map[string]struct {
		policy Policy
		change func(w *world)
		want   map[string]Why
	}{
		"a rule that looks like a secret": {Policy{}, func(w *world) {
			w.app(func(m map[string]any) { rules(m, "permissions", "allow", "a", "b", "c", "Bash(x --password hunter)") })
		}, map[string]Why{"/permissions/allow/Bash(x --password hunter)": LooksSecret}},
		"a variable named one": {Policy{}, func(w *world) { w.app(func(m map[string]any) { m["env"] = map[string]any{"MY_TOKEN": "x"} }) }, map[string]Why{"/env/MY_TOKEN": LooksSecret}},
		"a handler that does": {Policy{}, func(w *world) {
			w.app(func(m map[string]any) {
				m["hooks"].(map[string]any)["Stop"] = []any{hook("a.exe"), hook("x --password hunter")}
			})
		}, map[string]Why{"/hooks/Stop": LooksSecret}},
		"two rules gone": {Policy{}, func(w *world) { w.app(func(m map[string]any) { rules(m, "permissions", "allow", "c") }) },
			map[string]Why{"/permissions/allow/a": ManyGone, "/permissions/allow/b": ManyGone}},
		"both sides changed": {Policy{}, func(w *world) {
			w.app(func(m map[string]any) { m["language"] = "fr" })
			w.declare(Profile, strings.Replace(profile, `"es"`, `"en"`, 1))
		}, map[string]Why{"/language": BothChanged}},
		"the group holds it in conflict": {Policy{}, func(w *world) {
			w.app(func(m map[string]any) { m["language"] = "fr" })
			w.declare(Profile, `{"$ruki":{"conflicts":{"/language":{"generation":0,"values":[{"value":"en"},{"value":"de"}]}}},`+strings.TrimPrefix(strings.Replace(profile, `"language":"es",`, "", 1), "{"))
		}, map[string]Why{"/language": InConflict}},
		"a widening made here": {Policy{HoldWidening: true}, func(w *world) {
			w.app(func(m map[string]any) { rules(m, "permissions", "allow", "a", "b", "c", "e"); m["language"] = "fr" })
		}, map[string]Why{"/permissions/allow/e": Widening}},
		"a widening received": {Policy{HoldReceived: true}, func(w *world) {
			w.declare(Profile, strings.Replace(strings.Replace(profile, `"c"`, `"c","e"`, 1), `"es"`, `"en"`, 1))
		}, map[string]Why{"/permissions/allow/e": Arrived}},
		"an empty args an older release drops": {Policy{}, func(w *world) {
			w.app(func(m map[string]any) {
				m["hooks"].(map[string]any)["Stop"] = []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "a.exe", "args": []any{}}}}}
			})
		}, map[string]Why{"/hooks/Stop": NotYet}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "", profile, "")
			w.look()
			w.policy = tc.policy
			tc.change(w)
			held := w.layers
			p := w.look()
			if got := whys(p); !maps.Equal(got, tc.want) {
				t.Errorf("held %v, want %v; captured %v, wrote %v", got, tc.want, captured(p), p.Wrote)
			}
			for ptr := range tc.want {
				for _, c := range p.Captures {
					if c.Pointer == ptr {
						t.Errorf("%s was captured", ptr)
					}
				}
				if slices.Contains(p.Wrote, ptr) {
					t.Errorf("%s was written", ptr)
				}
			}
			if len(p.Captures) == 0 && !bytes.Equal(held[Profile].Data, w.layers[Profile].Data) {
				t.Error("a layer changed with nothing captured")
			}
			// The reason is said, and nothing of the rule or the value.
			for _, h := range p.Held {
				for _, s := range append(h.Found, h.Name(), string(h.Why)) {
					if strings.Contains(s, "hunter") || strings.Contains(h.Name(), "Bash") || s == "" {
						t.Errorf("said %q", s)
					}
				}
			}
		})
	}
}

// What waits is taken one by one, by what it is now: the file's side into
// the layers, the group's into the file, or neither. An answer for anything
// else takes nothing at all.
func TestWhatWaitsIsTaken(t *testing.T) {
	t.Parallel()
	const secret = "/permissions/allow/Bash(x --password hunter)"
	start := func() (*world, Plan) {
		w := newWorld(t, "", `{"language":"es","permissions":{"allow":["a","b","c"]}}`, "")
		w.look()
		w.app(func(m map[string]any) {
			m["language"] = "fr"
			rules(m, "permissions", "allow", "c", "Bash(x --password hunter)")
		})
		w.declare(Profile, `{"language":"en","permissions":{"allow":["a","b","c"]}}`)
		p := w.look()
		if want := map[string]Why{"/language": BothChanged, "/permissions/allow/a": ManyGone, "/permissions/allow/b": ManyGone, secret: LooksSecret}; !maps.Equal(whys(p), want) {
			t.Fatalf("held %v", whys(p))
		}
		return w, p
	}
	w, p := start()
	w.take(p, TakeLive)
	if p := w.look(); len(p.Held) > 0 || len(p.Captures) != 4 || p.Live != nil {
		t.Errorf("the file's side: held %v, captured %v, wrote %v", whys(p), captured(p), p.Wrote)
	}
	w.says(Profile, `{"language":"fr","permissions":{"allow":["Bash(x --password hunter)","c"]}}`)

	// The group's side of what looks like a credential and no layer names is
	// to keep it here, unasked from now on: it is never taken from the file.
	w, p = start()
	w.take(p, TakeDeclared)
	if p := w.look(); len(p.Held) > 0 || len(p.Captures) > 0 || !slices.Equal(kept(p), []string{secret}) {
		t.Errorf("the group's side: held %v, captured %v, kept %v", whys(p), captured(p), kept(p))
	}
	w.holds(`{"language":"en","permissions":{"allow":["c","Bash(x --password hunter)","a","b"]}}`)

	// One at a time, the others wait still.
	w, p = start()
	w.take(p, TakeLive, "/language")
	if p = w.look(); len(p.Held) != 3 || !slices.Equal(captured(p), []string{"profile /language"}) {
		t.Errorf("one taken: held %v, captured %v", whys(p), captured(p))
	}
	w.take(p, TakeDeclared, "/permissions/allow/a")
	if p = w.look(); len(p.Held) != 2 || !slices.Equal(p.Wrote, []string{"/permissions/allow/a"}) {
		t.Errorf("another: held %v, wrote %v", whys(p), p.Wrote)
	}
	w.says(Profile, `{"language":"fr","permissions":{"allow":["a","b","c"]}}`)

	// What is gone here is kept out of here: every other machine has it.
	w.take(p, TakeKeep)
	if p = w.look(); len(p.Held)+len(p.Untaken)+len(p.Captures) > 0 || p.Live != nil || !slices.Equal(kept(p), []string{secret, "/permissions/allow/b"}) {
		t.Errorf("kept here: held %v, kept %v, not done %v", whys(p), kept(p), untaken(p))
	}
	w.says(Profile, `{"language":"fr","permissions":{"allow":["a","b","c"]}}`)

	// An answer for what is not held now, or not so, is no answer, and
	// nothing else is done with it.
	w, p = start()
	w.app(func(m map[string]any) { m["language"] = "de" })
	w.take(p, TakeLive)
	if _, err := Look(w.input()); !errors.Is(err, ErrTake) {
		t.Errorf("changed since: %v", err)
	}
	w, p = start()
	w.declare(Profile, `{"language":"de","permissions":{"allow":["a","b","c"]}}`)
	w.take(p, TakeDeclared)
	if _, err := Look(w.input()); !errors.Is(err, ErrTake) {
		t.Errorf("changed by the group since: %v", err)
	}
	for _, take := range []map[string]Take{{"00000000": TakeLive}, {"": TakeKeep}, {p.Held[0].ID(): 0}, {p.Held[0].ID(): TakeKeep + 1}} {
		w, _ = start()
		w.policy.Take = take
		if _, err := Look(w.input()); !errors.Is(err, ErrTake) {
			t.Errorf("%v: %v", take, err)
		}
	}
}

// A conflict of the group's is settled by the file's side, never by the
// group's, which has none; kept here, it waits for the group's.
func TestAConflictIsTaken(t *testing.T) {
	t.Parallel()
	const conflict = `{"$ruki":{"conflicts":{"/language":{"generation":0,"values":[{"value":"en"},{"value":"de"}]}}}}`
	w := newWorld(t, "", `{"language":"es"}`, "")
	w.look()
	w.app(func(m map[string]any) { m["language"] = "fr" })
	w.declare(Profile, conflict)
	p := w.look()
	w.take(p, TakeDeclared)
	if p := w.look(); len(p.Held) != 1 || len(p.Wrote) > 0 || !maps.Equal(untaken(p), map[string]Why{"/language": InConflict}) {
		t.Errorf("the group's side of a conflict: %v, wrote %v, not done %v", whys(p), p.Wrote, untaken(p))
	}
	w.take(p, TakeLive)
	if p := w.look(); len(p.Held) > 0 {
		t.Errorf("held %v", whys(p))
	}
	w.says(Profile, `{"$ruki":{"generations":{"/language":1}},"language":"fr"}`)

	w.declare(Profile, conflict)
	w.app(func(m map[string]any) { m["language"] = "it" })
	p = w.look()
	w.take(p, TakeKeep)
	if p := w.look(); len(p.Held) > 0 || !slices.Equal(kept(p), []string{"/language"}) {
		t.Errorf("kept here: held %v, kept %v", whys(p), kept(p))
	}
	w.declare(Profile, `{"language":"de"}`)
	if p := w.look(); !maps.Equal(whys(p), map[string]Why{"/language": WasHere}) {
		t.Errorf("settled by the group: held %v", whys(p))
	}
	// The group's side of one is no way to keep a credential here unasked.
	w = newWorld(t, "", `{"env":{"URL":"a"}}`, "")
	w.look()
	w.app(func(m map[string]any) { m["env"] = map[string]any{"URL": "postgres://u:Pw0rd9@h/db"} })
	w.declare(Profile, `{"$ruki":{"conflicts":{"/env/URL":{"generation":0,"values":[{"value":"b"},{"value":"c"}]}}}}`)
	w.take(w.look(), TakeDeclared)
	if p := w.look(); !maps.Equal(whys(p), map[string]Why{"/env/URL": InConflict}) || !maps.Equal(untaken(p), map[string]Why{"/env/URL": InConflict}) {
		t.Errorf("a credential in conflict: held %v, not done %v", whys(p), untaken(p))
	}
	// What was kept here, taken away, is the group's again.
	w = newWorld(t, "", `{"language":"es","x":1}`, "")
	w.look()
	w.app(func(m map[string]any) { m["language"] = "en" })
	w.declare(Profile, `{"language":"fr","x":1}`)
	w.take(w.look(), TakeKeep)
	w.look()
	w.app(func(m map[string]any) { delete(m, "language") })
	if p := w.look(); len(p.Held) > 0 || !slices.Equal(p.Wrote, []string{"/language"}) {
		t.Errorf("no more its own: held %v, wrote %v", whys(p), p.Wrote)
	}
}

// What Ruki wrote and a session that had not read it wrote away comes back,
// once; undone again, or later than half an hour after, it is the owner's
// (D14e-26). A setting that keeps moving is held.
func TestRukisOwnWriteUndone(t *testing.T) {
	t.Parallel()
	start := func() *world {
		w := newWorld(t, "", `{"language":"es","verbose":true}`, "")
		w.look()
		w.declare(Profile, `{"language":"en","verbose":true}`)
		w.look()
		w.app(func(m map[string]any) { m["language"] = "es" })
		return w
	}
	w := start()
	if p := w.look(); len(p.Captures) > 0 || !slices.Equal(p.Wrote, []string{"/language"}) {
		t.Errorf("undone once: captured %v, wrote %v", captured(p), p.Wrote)
	}
	w.holds(`{"language":"en","verbose":true}`)
	w.app(func(m map[string]any) { m["language"] = "es" })
	if p := w.look(); len(p.Captures) != 1 || len(p.Wrote) > 0 {
		t.Errorf("undone again: captured %v, wrote %v", captured(p), p.Wrote)
	}
	w.says(Profile, `{"language":"es","verbose":true}`)

	w = start()
	w.now = w.now.Add(time.Hour)
	if p := w.look(); len(p.Captures) != 1 || len(p.Wrote) > 0 {
		t.Errorf("undone an hour after: captured %v, wrote %v", captured(p), p.Wrote)
	}
	// Another value than the one before is the owner's at once.
	w = start()
	w.app(func(m map[string]any) { m["language"] = "fr" })
	if p := w.look(); len(p.Captures) != 1 {
		t.Errorf("another value: captured %v, wrote %v", captured(p), p.Wrote)
	}
	// Once the owner chose another, the one from before is theirs too.
	w = newWorld(t, "", `{"language":"es"}`, "")
	w.look()
	w.declare(Profile, `{"language":"en"}`)
	w.look()
	for _, v := range []string{"fr", "es"} {
		w.app(func(m map[string]any) { m["language"] = v })
		if p := w.look(); len(p.Captures) != 1 || len(p.Wrote) > 0 {
			t.Errorf("the owner's %s: captured %v, wrote %v", v, captured(p), p.Wrote)
		}
	}
	// The group changed it twice: a session from before both writes the first.
	w = newWorld(t, "", `{"language":"es"}`, "")
	w.look()
	for _, v := range []string{"en", "fr"} {
		w.declare(Profile, `{"language":"`+v+`"}`)
		w.look()
	}
	w.app(func(m map[string]any) { m["language"] = "es" })
	if p := w.look(); len(p.Captures) > 0 || !slices.Equal(p.Wrote, []string{"/language"}) {
		t.Errorf("undone to before both: captured %v, wrote %v", captured(p), p.Wrote)
	}
	// Not from before one it made long before.
	w = newWorld(t, "", `{"language":"es"}`, "")
	w.look()
	w.declare(Profile, `{"language":"en"}`)
	w.look()
	w.now = w.now.Add(40 * time.Minute)
	w.declare(Profile, `{"language":"fr"}`)
	w.look()
	w.app(func(m map[string]any) { m["language"] = "es" })
	if p := w.look(); len(p.Captures) != 1 || len(p.Wrote) > 0 {
		t.Errorf("back to before the first: captured %v, wrote %v", captured(p), p.Wrote)
	}
	// What the group took away comes back no more than what it gave.
	w = newWorld(t, "", `{"language":"es","permissions":{"allow":["a"]}}`, "")
	w.look()
	w.declare(Profile, `{"language":"es"}`)
	w.look()
	w.app(func(m map[string]any) { rules(m, "permissions", "allow", "a") })
	if p := w.look(); len(p.Captures) > 0 || !slices.Equal(p.Wrote, []string{"/permissions/allow/a"}) {
		t.Errorf("a removal undone: captured %v, wrote %v", captured(p), p.Wrote)
	}
}

// A setting that goes back and forth is held, for as long as it did so
// today; one that is only changed often is not.
func TestBackAndForth(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "", `{"language":"0"}`, `{"model":"0"}`)
	w.look()
	set := func(v string) Plan {
		w.app(func(m map[string]any) { m["language"], m["model"] = v, v })
		return w.look()
	}
	for i := range 12 {
		if p := set("v" + string(rune('a'+i))); len(p.Held) > 0 || len(p.Captures) != 2 {
			t.Errorf("change %d, to a new value: held %v", i+1, whys(p))
		}
	}
	for i := range 6 {
		p := set([]string{"va", "vb"}[i%2])
		want := map[string]Why{}
		if i == 5 {
			want["/language"] = Flips
		}
		if !maps.Equal(whys(p), want) {
			t.Errorf("return %d: %v", i+1, whys(p))
		}
	}
	w.says(Machine, `{"model":"vb"}`) // a machine key follows the file, always
	// A value it never had is a choice, not a return.
	if p := set("new"); len(p.Held) > 0 {
		t.Errorf("a new value: %v", whys(p))
	}
	p := set("vb")
	if !maps.Equal(whys(p), map[string]Why{"/language": Flips}) {
		t.Errorf("and back: %v", whys(p))
	}
	w.now = w.now.Add(25 * time.Hour)
	if p := w.look(); !slices.Equal(captured(p), []string{"profile /language"}) {
		t.Errorf("a day later: held %v, captured %v", whys(p), captured(p))
	}

	// Times ahead of the clock, which was set back since, count for nothing.
	w = newWorld(t, "", `{"language":"a"}`, "")
	w.now = w.now.Add(365 * 24 * time.Hour)
	w.look()
	for i := range 6 {
		w.app(func(m map[string]any) { m["language"] = []string{"b", "a"}[i%2] })
		w.look()
	}
	w.now = w.now.Add(-365 * 24 * time.Hour)
	w.app(func(m map[string]any) { m["language"] = "b" })
	if p := w.look(); len(p.Held) > 0 {
		t.Errorf("after the clock was set back: %v", whys(p))
	}
	if at := w.state.Seen["/language"][digest(`"b"`)]; at > w.now.Unix() {
		t.Errorf("a value is remembered as seen ahead of now: %d", at)
	}
}

// A session that kept an old copy of the file writes it whole: two settings
// or more go back at once. What the group gave is written again, once, the
// rest waits, and nothing is published.
func TestAStaleSave(t *testing.T) {
	t.Parallel()
	start := func() *world {
		w := newWorld(t, "", `{"language":"es","verbose":true,"permissions":{"allow":["a"]}}`, `{"model":"opus"}`)
		w.look()
		old := string(w.live)
		w.declare(Profile, `{"language":"en","verbose":true,"permissions":{"allow":["a","b"],"deny":["d"]}}`)
		w.look()
		w.app(func(m map[string]any) { m["verbose"] = false })
		w.look()
		w.now = w.now.Add(3 * time.Hour)
		// The old copy, with a choice of its own.
		w.live = []byte(strings.Replace(old, `"opus"`, `"sonnet"`, 1))
		return w
	}
	w := start()
	p := w.look()
	if want := map[string]Why{"/verbose": WentBack}; !maps.Equal(whys(p), want) {
		t.Errorf("held %v, want %v", whys(p), want)
	}
	if want := []string{"machine /model"}; !slices.Equal(captured(p), want) {
		t.Errorf("captured %v, want %v", captured(p), want)
	}
	w.holds(`{"language":"en","model":"sonnet","permissions":{"allow":["a","b"],"deny":["d"]},"verbose":true}`)
	w.says(Profile, `{"language":"en","verbose":false,"permissions":{"allow":["a","b"],"deny":["d"]}}`)
	// The same again: the session is still there. It waits, said.
	w.app(func(m map[string]any) {
		m["language"] = "es"
		m["permissions"] = map[string]any{"allow": []any{"a"}}
	})
	p = w.look()
	if len(p.Captures) > 0 || len(p.Wrote) > 0 || len(p.Held) != 4 {
		t.Errorf("again: captured %v, wrote %v, held %v", captured(p), p.Wrote, whys(p))
	}
	// Two of the owner's own new choices at once are no pattern.
	w = newWorld(t, "", `{"language":"es","verbose":true}`, "")
	w.look()
	w.app(func(m map[string]any) { m["language"], m["verbose"] = "fr", false })
	if p := w.look(); len(p.Captures) != 2 {
		t.Errorf("two new choices: %v", whys(p))
	}
	// Two are enough, and one is none: it may be the owner's, taking back
	// one choice. A machine's own settings are not counted with it.
	back := func(change func(m map[string]any)) Plan {
		w := newWorld(t, "", `{"language":"es","verbose":true}`, `{"model":"opus"}`)
		w.look()
		w.app(func(m map[string]any) { m["language"], m["verbose"], m["model"] = "fr", false, "sonnet" })
		w.look()
		w.app(change)
		return w.look()
	}
	p = back(func(m map[string]any) { m["language"], m["verbose"] = "es", true })
	if want := map[string]Why{"/language": WentBack, "/verbose": WentBack}; !maps.Equal(whys(p), want) || len(p.Captures) > 0 {
		t.Errorf("two back: held %v, captured %v", whys(p), captured(p))
	}
	p = back(func(m map[string]any) { m["language"], m["model"] = "es", "opus" })
	if len(p.Held) > 0 || !slices.Equal(captured(p), []string{"profile /language", "machine /model"}) {
		t.Errorf("one back, and the model: held %v, captured %v", whys(p), captured(p))
	}
	// A new one in a stale copy is not told from the session's: it waits.
	w = start()
	w.app(func(m map[string]any) { m["outputStyle"] = "x" })
	if p := w.look(); whys(p)["/outputStyle"] != Beside {
		t.Errorf("a new choice in an old copy: %v", whys(p))
	}
	// One the group made another of meanwhile waits for that, and then for
	// what it was.
	w = start()
	w.app(func(m map[string]any) { m["outputStyle"] = "x" })
	profile := string(w.layers[Profile].Data)
	w.declare(Profile, strings.Replace(profile, "{", `{"outputStyle":"y",`, 1))
	if p := w.look(); whys(p)["/outputStyle"] != BothChanged {
		t.Errorf("a new choice on each side: %v", whys(p))
	}
	w.declare(Profile, profile)
	if p := w.look(); whys(p)["/outputStyle"] != Beside {
		t.Errorf("and the group's gone: %v", whys(p))
	}
	// A rule made since the old copy, and a setting changed since: both went
	// back, the rule to none.
	w = newWorld(t, "", `{"language":"es","verbose":true}`, "")
	w.look()
	copied := w.live
	w.app(func(m map[string]any) { rules(m, "permissions", "allow", "a") })
	w.look()
	w.app(func(m map[string]any) { m["language"] = "fr" })
	w.look()
	w.live = copied
	if p := w.look(); !maps.Equal(whys(p), map[string]Why{"/language": WentBack, "/permissions/allow/a": WentBack}) {
		t.Errorf("a rule and a setting: held %v, captured %v", whys(p), captured(p))
	}
	// One rule gone is no pattern with a setting of this machine's own gone,
	// nor with one that cannot be compared.
	for name, change := range map[string]func(m map[string]any){
		"the model":            func(m map[string]any) { delete(m, "model") },
		"one with the name":    func(m map[string]any) { m["verbose"] = "ruki-home" },
		"another that changed": func(m map[string]any) { m["verbose"] = false },
	} {
		w = newWorld(t, "", `{"language":"es","verbose":true,"permissions":{"allow":["a","b"]}}`, `{"model":"opus"}`)
		w.look()
		w.app(func(m map[string]any) { rules(m, "permissions", "allow", "b"); change(m) })
		if p := w.look(); len(p.Held) > 0 || !slices.Contains(captured(p), "profile /permissions/allow/a") {
			t.Errorf("a rule gone, and %s: held %v, captured %v", name, whys(p), captured(p))
		}
	}
	// What waits for a pattern does so whatever the group does meanwhile, and
	// the owner is asked of what is there now.
	for name, group := range map[string]string{
		"in conflict": `{"$ruki":{"conflicts":{"/language":{"generation":0,"values":[{"value":"en"},{"value":"de"}]}}},"a":1,"b":2,"c":3,"verbose":true}`,
		"changed":     `{"language":"en","a":1,"b":2,"c":3,"verbose":true}`,
	} {
		for pattern, left := range map[Why]string{ManyGone: `{"a":1,"b":2,"c":3}`} {
			w = newWorld(t, "", `{"language":"es","a":1,"b":2,"c":3,"verbose":true}`, "")
			w.look()
			w.live = []byte(left)
			if p := w.look(); whys(p)["/language"] != pattern || p.Held[0].Since != "" {
				t.Errorf("%s: held %v", pattern, whys(p))
			}
			w.declare(Profile, group)
			want := map[string]Why{"in conflict": InConflict, "changed": BothChanged}[name]
			p := w.look()
			i := slices.IndexFunc(p.Held, func(h Held) bool { return h.Pointer == "/language" })
			if i < 0 || p.Held[i].Why != want || p.Held[i].Since != pattern {
				t.Errorf("%s, then %s: held %+v", pattern, name, p.Held)
			}
			w.declare(Profile, `{"language":"es","a":1,"b":2,"c":3,"verbose":true}`)
			if p = w.look(); whys(p)["/language"] != pattern || slices.Contains(captured(p), "profile /language") {
				t.Errorf("%s, %s and back: held %v, captured %v", pattern, name, whys(p), captured(p))
			}
			// Changed again by the app, it is a change as any other.
			w.app(func(m map[string]any) { m["language"] = "it" })
			if p = w.look(); !slices.Contains(captured(p), "profile /language") {
				t.Errorf("%s, then another value: held %v, captured %v", pattern, whys(p), captured(p))
			}
		}
	}
	// What the group took away, and an old copy put back, goes again.
	w = newWorld(t, "", `{"language":"es","permissions":{"allow":["a","b","c"]}}`, "")
	w.look()
	old := w.live
	w.declare(Profile, `{"language":"es","permissions":{"allow":["c"]}}`)
	w.look()
	w.now = w.now.Add(3 * time.Hour)
	w.live = old
	if p := w.look(); len(p.Held) > 0 || len(p.Captures) > 0 {
		t.Errorf("removals undone: held %v, captured %v", whys(p), captured(p))
	}
	w.holds(`{"language":"es","permissions":{"allow":["c"]}}`)
	// What was here from the first, and never came from the group after, is
	// the owner's to take away and put back: it waits, and is not written.
	w = newWorld(t, "", `{"language":"es","permissions":{"allow":["a","b","c"]}}`, "")
	w.look()
	for i := range 2 {
		w.app(func(m map[string]any) { rules(m, "permissions", "allow", "c") })
		if p := w.look(); len(p.Wrote) > 0 || len(p.Captures) > 0 || len(p.Held) != 2 {
			t.Errorf("taken away %d: wrote %v, held %v", i+1, p.Wrote, whys(p))
		}
		w.app(func(m map[string]any) { rules(m, "permissions", "allow", "a", "b", "c") })
		w.look()
		w.now = w.now.Add(7 * 24 * time.Hour)
	}
}

// A file that does not read, or is left with nothing, is neither captured nor
// written.
func TestADamagedFile(t *testing.T) {
	t.Parallel()
	const profile = `{"a":1,"b":2,"c":3,"d":4,"e":5,"permissions":{"allow":["r","s"]}}`
	for name, tc := range map[string]struct {
		live string
		want error
	}{
		"empty":             {"", ErrDamaged},
		"zeros":             {"\x00\x00\x00\x00", ErrDamaged},
		"half of it":        {`{"a":1,"b":`, ErrDamaged},
		"a member twice":    {`{"a":1,"a":2}`, ErrDamaged},
		"rules of no list":  {`{"permissions":{"allow":{"x":1}}}`, ErrDamaged},
		"a list":            {`[]`, ErrDamaged},
		"another encoding":  {"{\"a\":\"espa\xf1ol\",\"b\":2,\"c\":3,\"d\":4,\"e\":5}", ErrUnreadable},
		"a declaration's":   {`{"$ruki":{"removed":[]},"a":1,"b":2,"c":3,"d":4,"e":5}`, ErrUnreadable},
		"half a character":  {`{"a":"\ud83d","b":2,"c":3,"d":4,"e":5}`, ErrUnreadable},
		"a half, low first": {`{"a":"\ude00\ud83d","b":2,"c":3,"d":4,"e":5}`, ErrUnreadable},
	} {
		w := newWorld(t, "", profile, "")
		w.look()
		w.live = []byte(tc.live)
		_, err := Look(w.input())
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
		if said := err != nil && strings.Contains(err.Error(), "all zero bytes"); said != (name == "empty" || name == "zeros") {
			t.Errorf("%s is said as %v", name, err)
		}
	}
	// Nor is one that is gone, unless nothing is said of it either.
	w := newWorld(t, "", `{"a":1}`, "")
	w.look()
	w.live = nil
	if _, err := Look(w.input()); !errors.Is(err, ErrDamaged) {
		t.Errorf("gone: %v", err)
	}
	w.declare(Profile, `{}`)
	w.look()
	first := w.layers
	first[Profile].Data = []byte("{\n  \"a\": 1\n}\n")
	w = newWorld(t, "", `{"a":1}`, "")
	w.adopted = &first
	if _, err := Look(w.input()); !errors.Is(err, ErrDamaged) {
		t.Errorf("gone since it was adopted: %v", err)
	}
	// A whole character written by its halves, and an escaped backslash
	// before what reads as one, are none of it.
	w = newWorld(t, "", profile, "")
	w.look()
	w.live = []byte(`{"a":"\ud83d\ude00 \\ud83d","b":2,"c":3,"d":4,"e":5,"permissions":{"allow":["r","s"]}}`)
	w.look()
}

// Over a file that lost most of what it held nothing is done, nor remembered,
// until it is made again, comes back by itself, or the owner says that it is
// as they meant it.
func TestAFileThatLostMost(t *testing.T) {
	t.Parallel()
	const profile = `{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"permissions":{"allow":["r","s"]}}`
	lost := func(w *world) Plan {
		t.Helper()
		before := w.state
		p := w.look()
		if !p.Lost() || !maps.Equal(whys(p), map[string]Why{"": Lost}) || len(p.Captures)+len(p.Wrote)+len(p.Kept) > 0 || p.Begin != nil || p.Middle != nil {
			t.Fatalf("wrote %v, captured %v, held %v", p.Wrote, captured(p), whys(p))
		}
		if !reflect.DeepEqual(*filledState(&w.state), *filledState(&before)) {
			t.Errorf("remembered %+v, before %+v", w.state, before)
		}
		return p
	}
	start := func() *world {
		w := newWorld(t, "", profile, `{"model":"opus"}`)
		w.look()
		w.live = []byte(`{"a":7,"f":6,"permissions":{"allow":["r"]},"model":"haiku","new":1}`)
		return w
	}
	w := start()
	if p := lost(w); !slices.Equal(p.Gone, []string{"/b", "/c", "/d", "/e", "/permissions/allow, a rule"}) || p.Held[0].Name() != "the settings file" {
		t.Errorf("gone %v, said of %s", p.Gone, p.Held[0].Name())
	}
	w.declare(Profile, strings.Replace(profile, `"f":6`, `"f":8`, 1))
	p := lost(w)
	// One made again has what the group changed since, and what was changed
	// in it is a change as any other.
	whole := []byte(strings.TrimSuffix(profile, "}") + `,"model":"haiku","new":1}`)
	w.live = whole
	if p := w.look(); !slices.Equal(p.Wrote, []string{"/f"}) || !slices.Equal(captured(p), []string{"machine /model", "profile /new"}) || len(p.Held) > 0 {
		t.Errorf("back whole: wrote %v, captured %v, held %v", p.Wrote, captured(p), whys(p))
	}
	// An answer for what it was is not for what it is now; nor is the group's
	// side, or to keep it so, anything but a repair.
	w.live = []byte(`{}`)
	w.take(p, TakeLive)
	if _, err := Look(w.input()); !errors.Is(err, ErrTake) {
		t.Errorf("an answer for another loss: %v", err)
	}
	w.policy.Take = nil
	for _, take := range []Take{TakeDeclared, TakeKeep} {
		w.take(lost(w), take)
		p, err := Look(w.input())
		if err != nil || !p.Lost() || len(p.Untaken) != 1 || p.Untaken[0].Why != Repairs {
			t.Errorf("answered %d: not done %+v, %v", take, p.Untaken, err)
		}
		w.policy.Take = nil
	}
	// Meant, all of it goes everywhere at once, and the rest is judged as on
	// any look.
	w = start()
	w.declare(Profile, strings.Replace(profile, `"f":6`, `"f":8`, 1))
	w.take(lost(w), TakeLive)
	if p := w.look(); len(p.Held) > 0 || p.Lost() || !slices.Equal(p.Wrote, []string{"/f"}) {
		t.Errorf("meant: held %v, wrote %v", whys(p), p.Wrote)
	}
	w.says(Profile, `{"a":7,"f":8,"permissions":{"allow":["r"]},"new":1}`)
	w.says(Machine, `{"model":"haiku"}`)
	// Beside it, what went back to older values is a stale save's still.
	w = newWorld(t, "", `{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"p":1,"q":1}`, "")
	w.look()
	w.app(func(m map[string]any) { m["p"], m["q"] = 2, 2 })
	w.look()
	w.live = []byte(`{"p":1,"q":1}`)
	w.take(lost(w), TakeLive)
	if p := w.look(); !maps.Equal(whys(p), map[string]Why{"/p": WentBack, "/q": WentBack}) || len(p.Captures) != 6 {
		t.Errorf("meant, with others gone back: held %v, captured %v", whys(p), captured(p))
	}
	// All of it is most of it, however little, also right after the group
	// gave it. With nothing said, nothing is lost.
	for _, live := range []string{`{}`, `{"env":{}}`} {
		w = newWorld(t, "", `{"a":1}`, `{"model":"opus"}`)
		w.live = []byte(`{"x":1}`)
		w.look()
		w.live = []byte(live)
		w.take(lost(w), TakeLive)
		if p := w.look(); len(p.Held)+len(p.Wrote)+len(p.Kept) > 0 {
			t.Errorf("left with %s, and meant: held %v, wrote %v, kept %v", live, whys(p), p.Wrote, kept(p))
		}
		w.says(Profile, `{}`)
		w.says(Machine, `{}`)
	}
	w = newWorld(t, "", `{}`, "")
	w.live = []byte(`{}`)
	w.look()
	w.app(func(m map[string]any) { m["fastMode"] = true })
	w.look()
	w.declare(Machine, `{}`)
	w.live = []byte(`{}`)
	if p = w.look(); len(p.Held) > 0 {
		t.Errorf("nothing said, nothing there: held %v", whys(p))
	}
	// Four are few, and five of eleven no most.
	for name, tc := range map[string]struct {
		before, after string
		lost          bool
	}{
		"changed, few there": {`{"a":1,"b":2}`, `{"a":7,"b":2}`, false},
		"not compared":       {`{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6}`, `{"a":"ruki-home","b":"ruki-home","c":"ruki-home","d":"ruki-home","e":"ruki-home","f":7}`, false},
		"four of five":       {`{"a":1,"b":2,"c":3,"d":4,"e":5}`, `{"a":1}`, false},
		"five of six":        {`{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6}`, `{"a":1}`, true},
		"five of ten":        {`{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7,"h":8,"i":9,"j":10}`, `{"a":1,"b":2,"c":3,"d":4,"e":5}`, false},
		"never there":        {`{"a":1,"b":2}`, `{"a":1,"b":2}`, false},
		"six of seven's":     {`{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7}`, `{"g":7}`, true},
	} {
		w = newWorld(t, "", tc.before, "")
		w.look()
		w.live = []byte(tc.after)
		if name == "never there" || name == "changed, few there" {
			// Six the group gives now were never in the file.
			w.declare(Profile, `{"a":1,"b":2,"m":1,"n":1,"o":1,"p":1,"q":1,"r":1}`)
		}
		if p = w.look(); p.Lost() != tc.lost {
			t.Errorf("%s: held %v", name, whys(p))
		}
	}
	// What is the file's own counts as what the layers say, and is not
	// forgotten while it may come back whole.
	w = newWorld(t, "", `{"a":1}`, "")
	w.live = []byte(`{"a":1,"permissions":{"allow":["m","n","o"]},"env":{"MY_TOKEN":"t"},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"x --password hunter"}]}]}}`)
	w.take(w.look(), TakeKeep)
	w.look()
	whole = w.live
	w.live = []byte(`{"language":"es"}`)
	lost(w)
	w.now = w.now.Add(48 * time.Hour)
	lost(w) // and a look later
	w.live = whole
	if p = w.look(); len(p.Held)+len(p.Captures)+len(p.Wrote) > 0 || len(p.Kept) != 5 {
		t.Errorf("back whole: held %v, captured %v, wrote %v, kept %v", whys(p), captured(p), p.Wrote, kept(p))
	}
	// What the group took away itself is not lost, whatever became of the
	// state; nor what waits already, however long.
	w = newWorld(t, "", profile, "")
	w.look()
	w.declare(Profile, `{"a":1}`)
	var err error
	if p, err = Look(w.input()); err != nil {
		t.Fatal(err)
	}
	w.do(p, all-1)
	if p := w.look(); len(p.Held)+len(p.Captures) > 0 {
		t.Errorf("a state not saved: held %v, captured %v", whys(p), captured(p))
	}
	w = newWorld(t, "", `{"language":"es","permissions":{"allow":["a","b","c","d","e","f","g"]}}`, "")
	w.look()
	for _, left := range [][]string{{"c", "d", "e", "f", "g"}, {"e", "f", "g"}, {"g"}} {
		w.app(func(m map[string]any) { rules(m, "permissions", "allow", left...) })
		p = w.look()
		w.now = w.now.Add(48 * time.Hour)
	}
	w.declare(Profile, `{"language":"en","permissions":{"allow":["a","b","c","d","e","f","g"]}}`)
	if p := w.look(); len(p.Held) != 6 || !slices.Equal(p.Wrote, []string{"/language"}) {
		t.Errorf("six wait, and the language: held %v, wrote %v", whys(p), p.Wrote)
	}
}

// A plan stopped after any of its parts is taken up by the next look, and
// what the owner changes meanwhile is theirs: on any look, the first of the
// machine that adopted the profile too.
func TestAPlanThatStopped(t *testing.T) {
	t.Parallel()
	const before = `{"language":"es","verbose":true,"permissions":{"allow":["a"]}}`
	for parts := 1; parts <= all; parts++ {
		for _, first := range []bool{false, true} {
			for name, after := range map[string]struct {
				change          func(m map[string]any)
				language, allow string
			}{
				"nothing more":             {func(map[string]any) {}, "fr", `"a","b"`},
				"taken back":               {func(m map[string]any) { m["language"] = "es"; rules(m, "permissions", "allow", "a") }, "es", `"a"`},
				"another choice on top":    {func(m map[string]any) { m["language"] = "de" }, "de", `"a","b"`},
				"the rule alone taken out": {func(m map[string]any) { rules(m, "permissions", "allow", "a") }, "fr", `"a"`},
			} {
				w := newWorld(t, "", before, "")
				if first {
					adopted := w.layers
					w.adopted = &adopted
					w.live = []byte(before)
				} else {
					w.look()
				}
				w.app(func(m map[string]any) { m["language"] = "fr"; rules(m, "permissions", "allow", "a", "b") })
				w.declare(Profile, `{"language":"es","verbose":false,"permissions":{"allow":["a"]}}`)
				p, err := Look(w.input())
				if err != nil {
					t.Fatal(err)
				}
				w.do(p, parts)
				w.app(after.change)
				p = w.look()
				if (first || name == "taken back") && len(p.Held) > 0 {
					// Both went back to what they were: it may be an old copy. At a
					// first look, what is not as it was adopted waits.
					w.take(p, TakeLive)
					p = w.look()
				}
				if len(p.Held) > 0 {
					t.Errorf("%d parts, first %v, %s: held %v", parts, first, name, whys(p))
				}
				w.says(Profile, `{"language":"`+after.language+`","verbose":false,"permissions":{"allow":[`+after.allow+`]}}`)
				if got := parsed(t, string(w.live)); got["language"] != after.language || got["verbose"] != false {
					t.Errorf("%d parts, first %v, %s: the file holds %v", parts, first, name, got)
				}
			}
		}
	}
	// What the group changes after the layers are written is the group's.
	for parts := 3; parts <= all; parts++ {
		for _, group := range []string{"es", "de"} {
			w := newWorld(t, "", `{"language":"es","x":1}`, "")
			w.look()
			w.app(func(m map[string]any) { m["language"] = "fr" })
			p, err := Look(w.input())
			if err != nil {
				t.Fatal(err)
			}
			w.do(p, parts)
			w.declare(Profile, `{"language":"`+group+`","x":1}`)
			if p = w.look(); len(p.Held)+len(p.Captures) > 0 {
				t.Errorf("%d parts, the group says %s: held %v, captured %v", parts, group, whys(p), captured(p))
			}
			w.holds(`{"language":"` + group + `","x":1}`)
		}
	}
	// The one time a change undone is written again is not used up by a plan
	// that did not get to the file; done, it is.
	for parts := 1; parts <= all; parts++ {
		w := newWorld(t, "", `{"language":"es","x":1}`, "")
		w.look()
		w.declare(Profile, `{"language":"en","x":1}`)
		w.look()
		w.app(func(m map[string]any) { m["language"] = "es"; m["x"] = 2 })
		p, err := Look(w.input())
		if err != nil {
			t.Fatal(err)
		}
		w.do(p, parts)
		if p = w.look(); len(p.Held) > 0 {
			t.Errorf("undone, %d parts: held %v", parts, whys(p))
		}
		w.says(Profile, `{"language":"en","x":2}`)
		w.holds(`{"language":"en","x":2}`)
	}
	// A change of the group's written by a plan that stopped right after is
	// known to be the group's.
	w := newWorld(t, "", `{"language":"es","x":1}`, "")
	w.look()
	w.declare(Profile, `{"language":"en","x":1}`)
	p, err := Look(w.input())
	if err != nil {
		t.Fatal(err)
	}
	w.do(p, all-1)
	w.app(func(m map[string]any) { m["language"] = "es" })
	if p = w.look(); len(p.Captures) > 0 || !slices.Equal(p.Wrote, []string{"/language"}) {
		t.Errorf("written, not remembered, and undone: captured %v, wrote %v", captured(p), p.Wrote)
	}
	// And changed back by another machine before the next look, it is still.
	for _, rule := range []bool{false, true} {
		w = newWorld(t, "", `{"language":"es","x":1,"permissions":{"allow":["a"]}}`, "")
		w.look()
		w.declare(Profile, map[bool]string{false: `{"language":"en","x":1,"permissions":{"allow":["a"]}}`, true: `{"language":"es","x":1}`}[rule])
		if p, err = Look(w.input()); err != nil {
			t.Fatal(err)
		}
		w.do(p, all-1)
		w.declare(Profile, `{"language":"es","x":1,"permissions":{"allow":["a"]}}`)
		if p = w.look(); len(p.Captures)+len(p.Held) > 0 || len(p.Wrote) != 1 {
			t.Errorf("written, not remembered, and changed back: captured %v, held %v, wrote %v", captured(p), whys(p), p.Wrote)
		}
	}
	// Nor is the owner's last word lost when it stopped before it could say
	// what the layers have, and the group went on from there.
	for parts := 1; parts <= 2; parts++ {
		for _, last := range []string{"es", "it"} {
			w = newWorld(t, "", `{"language":"es","x":1}`, "")
			w.look()
			w.app(func(m map[string]any) { m["language"] = "fr" })
			if p, err = Look(w.input()); err != nil {
				t.Fatal(err)
			}
			w.do(p, parts)
			w.declare(Profile, `{"language":"en","x":1}`)
			w.app(func(m map[string]any) { m["language"] = last })
			if p = w.look(); !maps.Equal(whys(p), map[string]Why{"/language": BothChanged}) {
				t.Errorf("%d parts, the group says en and the owner %s: held %v, wrote %v, captured %v", parts, last, whys(p), p.Wrote, captured(p))
			}
		}
	}
	// Where a stop left it unknown which side had what, each side's later word
	// waits, whichever value it comes back to, until both have the same.
	for parts := 1; parts <= 2; parts++ {
		w = newWorld(t, "", `{"language":"es","x":1}`, "")
		w.look()
		w.app(func(m map[string]any) { m["language"] = "fr" })
		if p, err = Look(w.input()); err != nil {
			t.Fatal(err)
		}
		w.do(p, parts)
		w.declare(Profile, `{"language":"en","x":1}`)
		w.look()
		for _, step := range [][2]string{{"es", "en"}, {"es", "fr"}, {"it", "es"}} {
			w.app(func(m map[string]any) { m["language"] = step[0] })
			w.declare(Profile, `{"language":"`+step[1]+`","x":1}`)
			if p = w.look(); !maps.Equal(whys(p), map[string]Why{"/language": BothChanged}) {
				t.Errorf("%d parts, here %s and the group %s: held %v, wrote %v, captured %v", parts, step[0], step[1], whys(p), p.Wrote, captured(p))
			}
		}
		w.app(func(m map[string]any) { m["language"] = "es" })
		w.look()
		w.app(func(m map[string]any) { m["language"] = "it" })
		if p = w.look(); len(p.Held) > 0 || len(p.Captures) != 1 {
			t.Errorf("%d parts, once both had the same: held %v, captured %v", parts, whys(p), captured(p))
		}
	}
	// So does what the file was to be given, and has neither that nor what it
	// had: written before or not, the owner changed it.
	for parts := 3; parts <= 4; parts++ {
		w = newWorld(t, "", `{"language":"es","x":1}`, "")
		w.look()
		w.declare(Profile, `{"language":"en","x":1}`)
		if p, err = Look(w.input()); err != nil {
			t.Fatal(err)
		}
		w.do(p, parts)
		w.app(func(m map[string]any) { m["language"] = "it" })
		w.look()
		w.declare(Profile, `{"language":"es","x":1}`)
		if p = w.look(); !maps.Equal(whys(p), map[string]Why{"/language": BothChanged}) {
			t.Errorf("%d parts, changed here, and the group went back: held %v, captured %v", parts, whys(p), captured(p))
		}
	}
	// It is known to be the group's after a look, too, and undone, it is
	// written again.
	w = newWorld(t, "", `{"language":"es","x":1}`, "")
	w.look()
	w.declare(Profile, `{"language":"en","x":1}`)
	if p, err = Look(w.input()); err != nil {
		t.Fatal(err)
	}
	w.do(p, all-1)
	w.look()
	w.app(func(m map[string]any) { m["language"] = "es" })
	if p = w.look(); len(p.Captures) > 0 || !slices.Equal(p.Wrote, []string{"/language"}) {
		t.Errorf("written, a look, and undone: captured %v, wrote %v", captured(p), p.Wrote)
	}
	// And the owner's once they chose another, whatever stopped.
	for parts := 2; parts <= all; parts++ {
		w = newWorld(t, "", `{"language":"es","x":1}`, "")
		w.look()
		w.declare(Profile, `{"language":"en","x":1}`)
		w.look()
		w.app(func(m map[string]any) { m["language"] = "fr" })
		if p, err = Look(w.input()); err != nil {
			t.Fatal(err)
		}
		w.do(p, parts)
		w.app(func(m map[string]any) { m["language"] = "es" })
		if p = w.look(); len(p.Wrote)+len(p.Held) > 0 || len(p.Captures) != 1 {
			t.Errorf("%d parts, chosen back: wrote %v, held %v, captured %v", parts, p.Wrote, whys(p), captured(p))
		}
	}
	// What both sides came to say by themselves is agreed on, whatever the
	// plan beside it did.
	w = newWorld(t, "", `{"language":"es","x":1}`, "")
	w.look()
	w.app(func(m map[string]any) { m["language"], m["x"] = "fr", 2 })
	w.declare(Profile, `{"language":"fr","x":1}`)
	if p, err = Look(w.input()); err != nil {
		t.Fatal(err)
	}
	w.do(p, 3)
	w.app(func(m map[string]any) { m["language"] = "es" })
	if p = w.look(); len(p.Wrote)+len(p.Held) > 0 || !slices.Equal(captured(p), []string{"profile /language"}) {
		t.Errorf("agreed on, and changed: wrote %v, held %v, captured %v", p.Wrote, whys(p), captured(p))
	}
	// An event given with a handler that looks like a credential, which the
	// group declares, was given whole.
	const event = `"hooks":{"Stop":[{"hooks":[{"type":"command","command":"x --password hunter"}]}]}`
	w = newWorld(t, "", `{"x":1}`, "")
	w.look()
	w.declare(Profile, `{"x":1,`+event+`}`)
	if p, err = Look(w.input()); err != nil {
		t.Fatal(err)
	}
	w.do(p, all-1)
	w.declare(Profile, `{"x":1,"hooks":{"Stop":[{"hooks":[{"type":"command","command":"c.exe"}]}]}}`)
	if p = w.look(); len(p.Held)+len(p.Captures) > 0 || !slices.Equal(p.Wrote, []string{"/hooks/Stop"}) {
		t.Errorf("an event given, and changed by the group: held %v, captured %v, wrote %v", whys(p), captured(p), p.Wrote)
	}
	// What a plan was to capture was judged by what changed with it then, and
	// makes no pattern with what changes after the stop.
	w = newWorld(t, "", `{"language":"es","verbose":true,"x":1}`, "")
	w.look()
	w.declare(Profile, `{"language":"en","verbose":true,"x":1}`)
	w.look()
	w.app(func(m map[string]any) { m["verbose"] = false })
	w.look()
	w.now = w.now.Add(3 * time.Hour)
	w.app(func(m map[string]any) { m["language"] = "es" })
	if p, err = Look(w.input()); err != nil {
		t.Fatal(err)
	}
	w.do(p, 1)
	w.app(func(m map[string]any) { m["verbose"] = true })
	if p = w.look(); len(p.Held)+len(p.Wrote) > 0 || len(p.Captures) != 2 {
		t.Errorf("a change after the stop: held %v, wrote %v, captured %v", whys(p), p.Wrote, captured(p))
	}
	// An answer for what the group has in conflict, in a plan that stopped
	// before the layers, was not given.
	w = newWorld(t, "", `{"language":"es","x":1}`, "")
	w.look()
	w.app(func(m map[string]any) { delete(m, "language") })
	w.declare(Profile, `{"$ruki":{"conflicts":{"/language":{"generation":0,"values":[{"value":"en"},{"value":"de"}]}}},"x":1}`)
	p = w.look()
	w.take(p, TakeLive)
	if p, err = Look(w.input()); err != nil {
		t.Fatal(err)
	}
	w.do(p, 1)
	if p = w.look(); !maps.Equal(whys(p), map[string]Why{"/language": InConflict}) {
		t.Errorf("an answer that stopped: held %v", whys(p))
	}
	w.declare(Profile, `{"language":"de","x":1}`)
	if p = w.look(); !maps.Equal(whys(p), map[string]Why{"/language": BothChanged}) {
		t.Errorf("and the group settled it: held %v, wrote %v", whys(p), p.Wrote)
	}
	// Two stops in a row: what the first had done is not forgotten.
	w = newWorld(t, "", `{"language":"es","x":1}`, "")
	w.look()
	w.app(func(m map[string]any) { m["language"] = "fr" })
	if p, err = Look(w.input()); err != nil {
		t.Fatal(err)
	}
	w.do(p, 2)
	w.app(func(m map[string]any) { m["x"] = 2 })
	if p, err = Look(w.input()); err != nil {
		t.Fatal(err)
	}
	w.do(p, 2)
	w.app(func(m map[string]any) { m["language"] = "es" })
	if p = w.look(); len(p.Wrote) > 0 {
		t.Errorf("after two stops, the owner's choice is written over: %v", p.Wrote)
	}
	w.holds(`{"language":"es","x":2}`)
	// A first look that stopped is one still: nothing of it is asked.
	w = newWorld(t, "", `{"language":"es","hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.exe"}]}]}}`, "")
	w.policy.HoldReceived = true
	w.live = []byte(`{"model":"opus"}`)
	if p, err = Look(w.input()); err != nil || !p.Met {
		t.Fatal(err)
	}
	w.do(p, 3)
	if p = w.look(); !p.Met || len(p.Held) > 0 {
		t.Errorf("a first look again: met %v, held %v", p.Met, whys(p))
	}
	w.declare(Profile, `{"language":"es"}`)
	if p = w.look(); p.Met {
		t.Error("the look after a first one is one too")
	}
}

// What is remembered names no rule but those declared: one with a credential
// in it, gone from the file, is nowhere.
func TestWhatIsRemembered(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "", `{"language":"es","permissions":{"allow":["a"]}}`, "")
	w.look()
	w.app(func(m map[string]any) { rules(m, "permissions", "allow", "a", "Bash(x --password hunter)") })
	w.look()
	for i := range 45 {
		if i == 1 {
			w.app(func(m map[string]any) { rules(m, "permissions", "allow", "a") })
		}
		p := w.look()
		for _, s := range []State{*filledState(p.Begin), *filledState(p.Middle), p.State} {
			if s.Base == nil {
				continue
			}
			if data, err := json.Marshal(s); err != nil || strings.Contains(string(data), "hunter") || !strings.Contains(string(data), `"/permissions/allow/a":"in"`) {
				t.Fatalf("remembered: %s, %v", data, err)
			}
		}
		// Seen for a month, then forgotten.
		if _, ok := w.state.Seen[nameOf("/permissions/allow/Bash(x --password hunter)")]; ok != (i <= 31) {
			t.Errorf("day %d: remembered %v", i, ok)
		}
		w.now = w.now.Add(24*time.Hour - 5*time.Minute)
	}
	// And no more than fifty values of one setting, the oldest first.
	for i := range 60 {
		w.app(func(m map[string]any) { m["language"] = "v" + strings.Repeat("x", i) })
		w.look()
		w.now = w.now.Add(time.Minute)
	}
	seen := w.state.Seen["/language"]
	if _, first := seen[digest(`"v"`)]; len(seen) != 50 || first || seen[digest(`"v`+strings.Repeat("x", 59)+`"`)] == 0 {
		t.Errorf("%d values of one setting are remembered, the first %v", len(seen), first)
	}
	// Nor is it written again for the time alone.
	before, _ := json.Marshal(w.state)
	w.look()
	if after, _ := json.Marshal(w.state); !bytes.Equal(before, after) {
		t.Errorf("a look with nothing new changed what is remembered\n%s\n%s", before, after)
	}
}

// A file made again is the file the last look left, from whatever copy has
// each thing of it; what had gone by then stays gone, what waits still does,
// and what no copy has is said.
func TestRestore(t *testing.T) {
	t.Parallel()
	secret := func(n string) map[string]any {
		return map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "x --password hunter" + n}}}
	}
	w := newWorld(t, "", `{"language":"es","x":1,"z":1,"permissions":{"allow":["a","b","out"]},"autoMode":{"allow":["r"]}}`, `{"model":"opus","fastMode":true}`)
	w.live = []byte(`{"language":"en","x":1,"z":1,"env":{"MY_TOKEN":"t","E":"ruki-home"},"permissions":{"allow":["mine","a","b","out"]},"autoMode":{"allow":["r"]},"model":"opus","fastMode":true}`)
	w.app(func(m map[string]any) { m["hooks"] = map[string]any{"Stop": []any{secret("1"), secret("2")}} })
	w.take(w.look(), TakeKeep)
	w.look()
	copies := [][]byte{w.live}
	// Since then: x changed, b gone, the list emptied, a rule kept out, the
	// fast mode off, one handler of two deleted; and a token that waits.
	w.app(func(m map[string]any) {
		m["x"] = 2
		rules(m, "permissions", "allow", "mine", "a", "out")
		rules(m, "autoMode", "allow", []string{}...)
		delete(m, "fastMode")
		m["hooks"] = map[string]any{"Stop": []any{secret("2")}}
	})
	for range 2 {
		w.take(w.look(), TakeLive)
	}
	w.look()
	w.app(func(m map[string]any) {
		rules(m, "permissions", "allow", "mine", "a")
		m["env"].(map[string]any)["X_API_KEY"] = "k"
		m["language2"] = "q"
	})
	w.look()
	w.app(func(m map[string]any) { delete(m, "language2") })
	p := w.look()
	if !maps.Equal(whys(p), map[string]Why{"/env/X_API_KEY": LooksSecret}) {
		t.Fatalf("held %v", whys(p))
	}
	whole := w.live
	// The group's d is the next look's.
	w.declare(Profile, strings.Replace(string(w.layers[Profile].Data), "{", `{"d":4,`, 1))
	damaged := func() Input {
		in := w.input()
		in.Live = []byte("{")
		return in
	}
	made := func(copies ...[]byte) Restored {
		t.Helper()
		r, err := Restore(damaged(), copies, false, false)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	same := func(name string, r Restored, missing ...string) {
		t.Helper()
		v := *w
		v.live = r.Live
		v.holds(string(whole))
		if !slices.Equal(r.Missing, missing) {
			t.Errorf("%s: missing %v, want %v", name, r.Missing, missing)
		}
		v.keep(r.State)
		if p := v.look(); !maps.Equal(whys(p), map[string]Why{"/env/X_API_KEY": LooksSecret}) || len(p.Captures) > 0 || !slices.Equal(p.Wrote, []string{"/d"}) || len(p.Kept) != 4 {
			t.Errorf("%s, a look after: held %v, captured %v, wrote %v, kept %v", name, whys(p), captured(p), p.Wrote, kept(p))
		}
	}
	same("from the file itself", made(whole))
	same("from a poorer one, and an older", made([]byte(`{}`), []byte(`{"env":{"X_API_KEY":"k"}}`), copies[0]))
	// The older alone has no token that waits: it is said, and forgotten.
	r := made(copies[0])
	if !slices.Equal(r.Missing, []string{"/env/X_API_KEY"}) {
		t.Errorf("from the older: missing %v", r.Missing)
	}
	v := *w
	v.live = r.Live
	v.keep(r.State)
	v.holds(string(without(t, whole, "env", "X_API_KEY")))
	if p := v.look(); len(p.Held)+len(p.Captures) > 0 || len(p.Kept) != 4 {
		t.Errorf("a look after it: held %v, captured %v, kept %v", whys(p), captured(p), kept(p))
	}
	// With none, only what was applied, when that is meant; the file's own
	// is said to be missing, each.
	if _, err := Restore(damaged(), [][]byte{[]byte("{"), nil}, false, false); !errors.Is(err, ErrNoCopy) {
		t.Errorf("no copy that reads: %v", err)
	}
	r, err := Restore(damaged(), [][]byte{[]byte("{")}, true, false)
	if want := []string{"/env/E", "/env/MY_TOKEN", "/env/X_API_KEY", "/hooks/Stop, a handler", "/language", "/permissions/allow, a rule"}; err != nil || !slices.Equal(r.Missing, want) {
		t.Errorf("alone: missing %v, %v", r.Missing, err)
	}
	v = *w
	v.live = r.Live
	v.holds(`{"x":2,"z":1,"permissions":{"allow":["a"]},"autoMode":{"allow":[]},"model":"opus"}`)
	v.keep(r.State)
	if p := v.look(); len(p.Held)+len(p.Captures) > 0 || !slices.Equal(p.Wrote, []string{"/d", "/language"}) {
		t.Errorf("a look after that: held %v, captured %v, wrote %v", whys(p), captured(p), p.Wrote)
	}
	// What was changed here and waits, in no copy, is what was applied again.
	w = newWorld(t, "", `{"language":"es","x":1}`, "")
	w.look()
	first := w.live
	w.app(func(m map[string]any) { m["language"] = "fr" })
	w.declare(Profile, `{"language":"en","x":1}`)
	w.look()
	if r = made(first); !slices.Equal(r.Missing, []string{"/language"}) || !bytes.Equal(r.Live, first) {
		t.Errorf("a change that waited: missing %v, %s", r.Missing, r.Live)
	}
	w.live = r.Live
	w.keep(r.State)
	if p := w.look(); len(p.Held) > 0 || !slices.Equal(p.Wrote, []string{"/language"}) {
		t.Errorf("a look after: held %v, wrote %v", whys(p), p.Wrote)
	}
	// Nor is it known whether what a stop left untold was there.
	w.keep(w.state)
	w.state.Base["/x"], w.state.Last[nameOf("/x")] = untold, digest("5")
	if r = made([]byte(`{"language":"en"}`)); !slices.Equal(r.Missing, []string{"/x"}) || string(r.Live) != `{"language":"en"}` {
		t.Errorf("one a stop left untold: missing %v, %s", r.Missing, r.Live)
	}
	// What was its own and is in no copy is not its own any more.
	w = newWorld(t, "", `{"x":1}`, "")
	w.live = []byte(`{"x":1,"env":{"MY_TOKEN":"t"}}`)
	w.take(w.look(), TakeKeep)
	w.look()
	if r = made([]byte(`{"x":1}`)); len(w.state.Kept) != 1 || len(r.State.Kept) > 0 || r.State.Last["/env/MY_TOKEN"] != "" {
		t.Errorf("kept %v, then %v, last %v", w.state.Kept, r.State.Kept, r.State.Last)
	}
	// Nor is a handler; and an empty list that waits is in every file.
	w = newWorld(t, "", `{"x":1,"autoMode":{"allow":["r"]}}`, "")
	w.look()
	older := w.live
	w.policy.EmptyParts = false
	w.app(func(m map[string]any) {
		rules(m, "autoMode", "allow", []string{}...)
		m["hooks"] = map[string]any{"Stop": []any{secret("1")}}
	})
	w.take(w.look(), TakeKeep, "/hooks/Stop")
	if p := w.look(); !maps.Equal(whys(p), map[string]Why{"/autoMode/allow/r": NotYet}) {
		t.Fatalf("held %v", whys(p))
	}
	r = made(older)
	if !slices.Equal(r.Missing, []string{"/hooks/Stop, a handler"}) || len(w.state.KeptHooks["/hooks/Stop"]) != 1 || len(r.State.KeptHooks["/hooks/Stop"]) > 0 {
		t.Errorf("missing %v, kept %v", r.Missing, r.State.KeptHooks)
	}
	w.live = r.Live
	w.holds(`{"x":1,"autoMode":{"allow":[]}}`)
	// What went after one loss was mended is not back with the next.
	w = newWorld(t, "", `{"a":1,"b":1,"c":1,"d":1,"e":1,"f":1}`, "")
	w.look()
	whole = w.live
	for range 2 {
		w.live = []byte(`{}`)
		if p := w.look(); !p.Lost() {
			t.Fatalf("held %v", whys(p))
		}
		if r = made(whole); len(r.Missing) > 0 {
			t.Errorf("missing %v", r.Missing)
		}
		w.live = r.Live
		w.keep(r.State)
		w.look()
		w.app(func(m map[string]any) { delete(m, "f") })
		w.look()
	}
	w.holds(`{"a":1,"b":1,"c":1,"d":1,"e":1}`)
	// Never looked at, the copy is all there is.
	w = newWorld(t, "", `{"language":"es"}`, "")
	if r = made([]byte(`{"q":1}`)); string(r.Live) != `{"q":1}` {
		t.Errorf("never looked at: %s", r.Live)
	}
	// With nothing left out of the file then, a handler of the copy's is gone.
	w.live = []byte(`{"language":"es"}`)
	w.look()
	if r = made([]byte(`{"language":"es","hooks":{"Stop":[{"hooks":[{"type":"command","command":"x --password hunter"}]}]}}`)); strings.Contains(string(r.Live), "hunter") {
		t.Errorf("a handler taken away: %s", r.Live)
	}
}

// without returns file with no member name of the object in.
func without(t *testing.T, file []byte, in, name string) []byte {
	t.Helper()
	m := parsed(t, string(file))
	delete(m[in].(map[string]any), name)
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// A capture taken back leaves a credential where it is, as the file's own.
func TestUndone(t *testing.T) {
	t.Parallel()
	const hook = `{"hooks":[{"command":"x --password hunter","type":"command"}]}`
	w := newWorld(t, "", `{"language":"es","hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"}]}]}}`, "")
	w.look()
	w.app(func(m map[string]any) {
		m["env"] = map[string]any{"MY_TOKEN": "t", "EDITOR": "vi"}
		m["hooks"].(map[string]any)["Stop"] = append(m["hooks"].(map[string]any)["Stop"].([]any), parsed(t, hook))
	})
	w.take(w.look(), TakeLive)
	p := w.look()
	if len(p.Captures) != 2 || len(p.Held) > 0 {
		t.Fatalf("captured %v, held %v", captured(p), whys(p))
	}
	before := w.live
	for _, c := range []struct{ ptr, back string }{
		{"/env/MY_TOKEN", ""}, {"/env/EDITOR", ""}, {"/hooks/Stop", `[{"hooks":[{"command":"a.exe","type":"command"}]}]`},
	} {
		says, _, err := Says(w.layers, home)
		if err != nil {
			t.Fatal(err)
		}
		w.keep(w.state.Undone(c.ptr, says[c.ptr], c.back, w.now))
		if w.layers, err = PutBack(w.layers, Back{Pointer: c.ptr, Value: c.back, Level: Profile}, home, w.policy); err != nil {
			t.Fatal(err)
		}
	}
	w.says(Profile, `{"language":"es","hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"}]}]}}`)
	p = w.look()
	if len(p.Held)+len(p.Captures) > 0 || !slices.Equal(p.Wrote, []string{"/env/EDITOR"}) || !slices.Equal(kept(p), []string{"/env/MY_TOKEN", "/hooks/Stop"}) {
		t.Errorf("held %v, captured %v, wrote %v, kept %v", whys(p), captured(p), p.Wrote, kept(p))
	}
	w.holds(string(without(t, before, "env", "EDITOR")))
}

func filledState(s *State) *State {
	if s == nil {
		return &State{}
	}
	return s
}

// A repair makes the file of each stop of a plan, and what it was putting in
// the layers is in none of the copies; a file that lost most of it keeps what
// it got since, and one made again by force says what it had.
func TestRestoreAfterAStop(t *testing.T) {
	t.Parallel()
	const hooks = `{"Stop":[{"hooks":[{"command":"a.exe","type":"command"},{"command":"x --password hunter","type":"command"}]},{"matcher":"Bash","hooks":[{"command":"b.exe","type":"command"}]}]}`
	for parts := 1; parts <= all; parts++ {
		w := newWorld(t, "", `{"language":"es","x":1}`, "")
		w.look()
		first := w.live
		w.app(func(m map[string]any) {
			m["language"], m["hooks"], m["env"] = "fr", parsed(t, hooks), map[string]any{"MY_TOKEN": "t"}
		})
		w.declare(Profile, `{"language":"es","x":2}`)
		p, err := Look(w.input())
		if err != nil || p.Begin == nil || p.Live == nil {
			t.Fatalf("%v: %+v", err, p)
		}
		w.do(p, parts)
		whole := w.live
		in := w.input()
		in.Live = nil
		r, err := Restore(in, [][]byte{first}, false, false)
		if err != nil {
			t.Fatalf("after %d parts: %v", parts, err)
		}
		// What waited is in no copy: it is said; what was captured is there.
		if want := []string{"/env/MY_TOKEN", "/hooks/Stop, a handler"}; !slices.Equal(r.Missing, want) {
			t.Errorf("after %d parts: missing %v", parts, r.Missing)
		}
		v := *w
		v.live = r.Live
		x := "1"
		if parts == all {
			x = "2"
		}
		v.holds(`{"language":"fr","x":` + x + `,"hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"}]},{"matcher":"Bash","hooks":[{"command":"b.exe","type":"command"}]}]}}`)
		v.keep(r.State)
		v.look()
		v.says(Profile, `{"language":"fr","x":2,"hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"}]},{"matcher":"Bash","hooks":[{"command":"b.exe","type":"command"}]}]}}`)
		// With the file itself as a copy, it is the same to the byte, but for
		// what a stop left to write.
		if r, err = Restore(in, [][]byte{first, whole}, false, false); err != nil || len(r.Missing) > 0 || parts != 4 && !bytes.Equal(r.Live, whole) {
			t.Errorf("after %d parts, from itself: missing %v, %v, %s", parts, r.Missing, err, r.Live)
		}
	}
	// An event the group took away is not missing.
	e := newWorld(t, "", `{"language":"es","hooks":`+hooks[:len(hooks)-1]+`}}`, "")
	e.declare(Profile, `{"language":"es","hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"}]}]}}`)
	e.look()
	e.declare(Profile, `{"language":"es"}`)
	e.look()
	gone := e.input()
	gone.Live = nil
	if r, err := Restore(gone, [][]byte{e.live}, false, false); err != nil || len(r.Missing) > 0 || !bytes.Equal(r.Live, e.live) {
		t.Errorf("without an event: missing %v, %v, %s", r.Missing, err, r.Live)
	}
	// A handler that was going into the layers is in no copy yet.
	e = newWorld(t, "", `{"language":"es"}`, "")
	e.look()
	before := e.live
	e.app(func(m map[string]any) { m["hooks"] = parsed(t, hooks) })
	e.take(e.look(), TakeLive)
	p, err := Look(e.input())
	if err != nil || len(p.Captures) != 1 {
		t.Fatalf("captured %v, %v", captured(p), err)
	}
	e.do(p, 1)
	gone = e.input()
	gone.Live = nil
	e.live = nil
	if r, err := Restore(gone, [][]byte{before}, false, false); err != nil || len(r.Missing) > 0 || !strings.Contains(string(r.Live), "hunter") || !strings.Contains(string(r.Live), "b.exe") {
		t.Errorf("a handler on its way: missing %v, %v, %s", r.Missing, err, r.Live)
	}
	// Nor is it beside one that stays here, which a copy has.
	own := func(more ...string) map[string]any {
		var handlers []any
		for _, command := range append([]string{"x --password hunter1"}, more...) {
			handlers = append(handlers, map[string]any{"type": "command", "command": command})
		}
		return map[string]any{"Stop": []any{map[string]any{"hooks": handlers}}}
	}
	e = newWorld(t, "", `{"language":"es"}`, "")
	e.live = []byte(`{"language":"es"}`)
	e.look()
	e.app(func(m map[string]any) { m["hooks"] = own() })
	e.take(e.look(), TakeKeep)
	e.look()
	before = e.live
	e.app(func(m map[string]any) { m["hooks"] = own("x --password hunter2") })
	e.take(e.look(), TakeLive)
	if p, err = Look(e.input()); err != nil || len(p.Captures) != 1 {
		t.Fatalf("captured %v, %v", captured(p), err)
	}
	e.do(p, 1)
	gone = e.input()
	gone.Live = nil
	if r, err := Restore(gone, [][]byte{before}, false, false); err != nil || len(r.Missing) > 0 || !strings.Contains(string(r.Live), "hunter1") || !strings.Contains(string(r.Live), "hunter2") {
		t.Errorf("a handler on its way beside another: missing %v, %v, %s", r.Missing, err, r.Live)
	}
	// Plugins, and what names a home, are as they were, each from a copy that
	// has it so; Ruki's own handler too.
	w := newWorld(t, "", `{"language":"es","x":1}`, "")
	w.policy.Ours = func(h string) bool { return strings.Contains(h, "ruki.exe") }
	with := func(x, on, ours string) []byte {
		return []byte(`{"language":"es","x":` + x + `,"enabledPlugins":{"p@m":` + on + `},"env":{"A":"Z:\\RUKI-HOME\\` + on + `"},"permissions":{"allow":["Bash(RUKI-HOME ` + on + `)"]}` + ours + `}`)
	}
	const ours = `,"hooks":{"SessionStart":[{"hooks":[{"command":"ruki.exe","type":"command"}]}]}`
	w.live = with("1", "true", ours)
	w.look()
	old := w.live
	w.live = with("1", "false", "")
	w.look()
	whole := w.live
	in := w.input()
	in.Live = []byte("{")
	r, err := Restore(in, [][]byte{old}, false, false)
	if want := []string{"/enabledPlugins/p@m", "/env/A", "/permissions/allow, a rule"}; err != nil || !slices.Equal(r.Missing, want) {
		t.Errorf("from an older copy: missing %v, %v", r.Missing, err)
	}
	v := *w
	v.live = r.Live
	v.holds(`{"language":"es","x":1}`)
	if r, err = Restore(in, [][]byte{old, whole}, false, false); err != nil || len(r.Missing) > 0 || !bytes.Equal(r.Live, whole) {
		t.Errorf("from both: missing %v, %v, %s", r.Missing, err, r.Live)
	}
	w.live = old
	w.look()
	in = w.input()
	in.Live = nil
	if r, err = Restore(in, [][]byte{whole, old}, false, false); err != nil || !bytes.Equal(r.Live, old) {
		t.Errorf("back to the first: missing %v, %v, %s", r.Missing, err, r.Live)
	}
	// One that lost the rest keeps what it got: a value over the one it had,
	// and what is beside.
	w = newWorld(t, "", `{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"permissions":{"allow":["r"]}}`, "")
	w.live = []byte(`{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"permissions":{"allow":["r"]},"autoMode":{"allow":["r"]},"enabledPlugins":{"p@m":true},"hooks":` + hooks + `}`)
	w.take(w.look(), TakeKeep)
	w.look()
	whole = w.live
	w.live = []byte(`{"a":9,"permissions":{"allow":["s"]},"autoMode":{"allow":[]},"env":{"MY_TOKEN":"t","B":"Z:\\RUKI-HOME\\b"},"enabledPlugins":{"p@m":false},"hooks":{"Stop":[{"hooks":[{"command":"c.exe","type":"command"},{"command":"a.exe","type":"command"}]}],"PreCompact":[{"hooks":[{"command":"d.exe","type":"command"}]}]}}`)
	if r, err = Restore(w.input(), [][]byte{whole}, false, true); err != nil || len(r.Missing)+len(r.Dropped) > 0 {
		t.Errorf("with what it got since: missing %v, dropped %v, %v", r.Missing, r.Dropped, err)
	}
	v = *w
	v.live = r.Live
	v.holds(`{"a":9,"b":2,"c":3,"d":4,"e":5,"f":6,"permissions":{"allow":["r","s"]},"autoMode":{"allow":["r"]},"enabledPlugins":{"p@m":false},"env":{"MY_TOKEN":"t","B":"Z:\\RUKI-HOME\\b"},
		"hooks":{"PreCompact":[{"hooks":[{"command":"d.exe","type":"command"}]}],"Stop":[{"hooks":[{"command":"a.exe","type":"command"},{"command":"x --password hunter","type":"command"},{"command":"c.exe","type":"command"}]},{"matcher":"Bash","hooks":[{"command":"b.exe","type":"command"}]}]}}`)
	r, err = Restore(w.input(), [][]byte{whole}, false, false)
	if want := []string{"/a", "/enabledPlugins/p@m", "/env/B", "/env/MY_TOKEN", "/hooks/PreCompact, a handler", "/hooks/Stop, a handler", "/permissions/allow, a rule"}; err != nil || !slices.Equal(r.Dropped, want) || !bytes.Equal(r.Live, whole) {
		t.Errorf("as it was: dropped %v, %v, %s", r.Dropped, err, r.Live)
	}
	// The machine that adopted the profile knows what its file held before
	// any look.
	w = newWorld(t, "", `{"a":1,"b":2,"c":3,"d":4,"e":5}`, "")
	adopted := w.layers
	w.adopted = &adopted
	w.live = []byte(`{}`)
	if p := w.look(); !p.Lost() {
		t.Fatalf("held %v", whys(p))
	}
	if r, err = Restore(w.input(), nil, false, true); err != nil || len(r.Missing) > 0 || r.State.Base != nil {
		t.Errorf("adopted: missing %v, %v", r.Missing, err)
	}
	w.live = r.Live
	w.holds(`{"a":1,"b":2,"c":3,"d":4,"e":5}`)
	if p := w.look(); !p.Met || len(p.Held)+len(p.Captures)+len(p.Wrote) > 0 {
		t.Errorf("adopted, and made again: held %v, captured %v, wrote %v", whys(p), captured(p), p.Wrote)
	}
}

// A plan that stopped leaves what it had decided, and was answered, to be done
// as it was: the next look judges again only what changed since.
func TestWhatAPlanHadDecided(t *testing.T) {
	t.Parallel()
	// An answer that was to go into the layers, or into the file.
	const wide = `{"permissions":{"allow":["Bash(rm:*)"]}}`
	for parts := 1; parts < all; parts++ {
		w := newWorld(t, "", `{"x":1}`, "")
		w.policy.HoldWidening, w.policy.HoldReceived = true, true
		w.look()
		w.app(func(m map[string]any) { m["permissions"] = parsed(t, wide)["permissions"] })
		w.declare(Profile, `{"x":1,"permissions":{"defaultMode":"bypassPermissions"}}`)
		p := w.look()
		if want := map[string]Why{"/permissions/allow/Bash(rm:*)": Widening, "/permissions/defaultMode": Arrived}; !maps.Equal(whys(p), want) {
			t.Fatalf("held %v", whys(p))
		}
		w.take(p, TakeLive, "/permissions/allow/Bash(rm:*)")
		for id, take := range func() map[string]Take {
			v := *w
			v.take(p, TakeDeclared, "/permissions/defaultMode")
			return v.policy.Take
		}() {
			w.policy.Take[id] = take
		}
		p, err := Look(w.input())
		if err != nil || len(p.Captures) != 1 || len(p.Wrote) != 1 {
			t.Fatalf("captured %v, wrote %v, %v", captured(p), p.Wrote, err)
		}
		w.do(p, parts)
		if p = w.look(); len(p.Held) > 0 {
			t.Errorf("after %d parts: held %v", parts, whys(p))
		}
		w.says(Profile, `{"x":1,"permissions":{"allow":["Bash(rm:*)"],"defaultMode":"bypassPermissions"}}`)
		w.holds(`{"x":1,"permissions":{"allow":["Bash(rm:*)"],"defaultMode":"bypassPermissions"}}`)
	}
	// What the group says since is another change of its own: it is asked.
	w := newWorld(t, "", `{"x":1}`, "")
	w.policy.HoldReceived = true
	w.look()
	w.declare(Profile, `{"x":1,"permissions":{"defaultMode":"plan"}}`)
	p, err := Look(w.input())
	if err != nil {
		t.Fatal(err)
	}
	w.do(p, 3)
	w.declare(Profile, `{"x":1,"permissions":{"defaultMode":"bypassPermissions"}}`)
	if p = w.look(); len(p.Wrote) > 0 || !maps.Equal(whys(p), map[string]Why{"/permissions/defaultMode": Arrived}) {
		t.Errorf("the group went on: wrote %v, held %v", p.Wrote, whys(p))
	}
	// One to write again after an old copy undid it: done, the owner's next
	// change to the same is theirs; changed before it is done, so is that.
	for _, now := range []string{"es", "fr", "es, from the first"} {
		w = newWorld(t, "", `{"language":"es"}`, "")
		w.look()
		w.declare(Profile, `{"language":"en"}`)
		w.look()
		w.app(func(m map[string]any) { m["language"], m["x"] = "es", 1 })
		if p, err = Look(w.input()); err != nil || !slices.Equal(p.Wrote, []string{"/language"}) || len(p.Captures) != 1 {
			t.Fatalf("wrote %v, captured %v, %v", p.Wrote, captured(p), err)
		}
		parts := 3
		if now == "es, from the first" {
			now, parts = "es", 1
		}
		w.do(p, parts)
		if now == "es" {
			if p = w.look(); !slices.Equal(p.Wrote, []string{"/language"}) {
				t.Errorf("not written again: held %v, captured %v", whys(p), captured(p))
			}
		}
		w.app(func(m map[string]any) { m["language"] = now })
		if p = w.look(); len(p.Held)+len(p.Wrote) > 0 || !slices.Equal(captured(p), []string{"profile /language"}) {
			t.Errorf("then %s: held %v, wrote %v, captured %v", now, whys(p), p.Wrote, captured(p))
		}
	}
	// Before the layers are written nothing of it has arrived, and the file
	// is as it was read: with a handler that is to go to them still its own.
	w = newWorld(t, "", `{"x":1,"y":1}`, "")
	w.look()
	w.declare(Profile, `{"x":2,"y":1}`)
	w.look()
	came := maps.Clone(w.state.Came)
	w.app(func(m map[string]any) {
		m["x"] = 3
		m["hooks"] = parsed(t, `{"h":{"Stop":[{"hooks":[{"type":"command","command":"x --password hunter"}]}]}}`)["h"]
	})
	w.take(w.look(), TakeLive, "/hooks/Stop")
	w.declare(Profile, `{"x":3,"y":2}`)
	w.app(func(m map[string]any) { m["x"] = 4 })
	if p, err = Look(w.input()); err != nil || len(p.Captures) != 2 || !slices.Equal(p.Wrote, []string{"/y"}) {
		t.Fatalf("captured %v, wrote %v, %v", captured(p), p.Wrote, err)
	}
	if _, ok := p.Begin.Came["/y"]; ok || len(p.Middle.Came) != 1 || len(came) != 1 {
		t.Errorf("arrived %v, then %v, then %v", came, p.Begin.Came, p.Middle.Came)
	}
	if len(p.Begin.Left["/hooks/Stop"]) != 1 || p.Begin.Last["/hooks/Stop"] != "" || len(p.Middle.Left) > 0 || p.Middle.Last["/hooks/Stop"] == "" {
		t.Errorf("the handler: left out %v and %v, last %v and %v", p.Begin.Left, p.Middle.Left, p.Begin.Last, p.Middle.Last)
	}
	// A capture of what the group had just changed: it arrived, until done.
	w = newWorld(t, "", `{"x":1}`, "")
	w.look()
	w.declare(Profile, `{"x":2}`)
	w.look()
	w.app(func(m map[string]any) { m["x"] = 3 })
	if p, err = Look(w.input()); err != nil || len(p.Begin.Came) != 1 || len(p.Middle.Came) > 0 {
		t.Errorf("captured: arrived %v, then %v, %v", p.Begin.Came, p.Middle.Came, err)
	}
}

// An event is made again with its handlers where they were, and as a look
// last wrote it.
func TestRestoreAnEvent(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "", `{"x":1,"hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"}]}]}}`, "")
	w.live = []byte(`{"x":1,"hooks":{"Stop":[{"hooks":[{"command":"x --password hunter","type":"command"},{"command":"a.exe","type":"command"}]}]}}`)
	w.take(w.look(), TakeKeep)
	w.look()
	in := w.input()
	in.Live = nil
	first := w.live
	if r, err := Restore(in, [][]byte{[]byte(`{"x":1}`), first}, false, false); err != nil || !strings.Contains(string(r.Live), `hunter","type":"command"},{"command":"a.exe"`) && !strings.Contains(strings.Join(strings.Fields(string(r.Live)), ""), `hunter","type":"command"},{"command":"a.exe"`) {
		t.Errorf("in another order: %v, %s", err, r.Live)
	}
	w.declare(Profile, `{"x":1,"hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"},{"command":"b.exe","type":"command"}]}]}}`)
	if p := w.look(); !slices.Equal(p.Wrote, []string{"/hooks/Stop"}) {
		t.Fatalf("wrote %v, held %v", p.Wrote, whys(p))
	}
	in = w.input()
	in.Live = nil
	r, err := Restore(in, [][]byte{first}, false, false)
	if err != nil || len(r.Missing) > 0 || !strings.Contains(string(r.Live), "b.exe") || !strings.Contains(string(r.Live), "hunter") {
		t.Errorf("as it was before the last look wrote it: missing %v, %v, %s", r.Missing, err, r.Live)
	}
}
