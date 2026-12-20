package render

import (
	"bytes"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/decl"
)

// The layers combined, setting by setting: what each rule of "Layers
// combined" says, and which layer decides.
func TestLayersCombined(t *testing.T) {
	t.Parallel()
	const conflict = `{"$ruki":{"conflicts":{"/language":{"generation":0,"values":[{"value":"a"},{"value":"b"}]}}}}`
	const hooksConflict = `{"$ruki":{"conflicts":{"/hooks/Stop":{"generation":0,"values":[{"value":"a"},{"value":"b"}]}}}}`
	const a, b = `{"hooks":[{"command":"a"}]}`, `{"hooks":[{"command":"b"}],"matcher":"x"}`
	for name, tc := range map[string]struct {
		shared, profile, machine string
		units                    map[string]Given
		lists                    map[string][]string
		undecided                []string
	}{
		"nothing": {"", "", "", nil, nil, nil},
		"the highest that has it": {`{"language":"a","x":1,"env":{"A":"1","B":"1"}}`, `{"language":"b","env":{"B":"2"}}`, `{"model":"m"}`,
			map[string]Given{"/language": {`"b"`, Profile}, "/x": {"1", Shared}, "/env/A": {`"1"`, Shared}, "/env/B": {`"2"`, Profile}, "/model": {`"m"`, Machine}}, nil, nil},
		"rules of every layer": {`{"permissions":{"allow":["a","b"]}}`, `{"permissions":{"allow":["b","c"]}}`, `{"permissions":{"allow":["d"]}}`,
			nil, map[string][]string{"/permissions/allow": {"a", "b", "c", "d"}}, nil},
		"a rule taken from below": {`{"permissions":{"allow":["a","b"]}}`, `{"$ruki":{"removed":["/permissions/allow/a","/permissions/allow/z"]}}`, "",
			nil, map[string][]string{"/permissions/allow": {"b"}}, nil},
		"the layer's own is not": {`{"permissions":{"allow":["a"]},"language":"a"}`, `{"$ruki":{"removed":["/permissions/allow/a","/language"]},"permissions":{"allow":["a"]},"language":"b"}`, "",
			map[string]Given{"/language": {`"b"`, Profile}}, map[string][]string{"/permissions/allow": {"a"}}, nil},
		"given again above": {`{"language":"a"}`, `{"$ruki":{"removed":["/language"]}}`, `{"language":"c"}`, map[string]Given{"/language": {`"c"`, Machine}}, nil, nil},
		"a setting taken":   {`{"language":"a","env":{"A":"1"}}`, `{"$ruki":{"removed":["/language","/env/A"]}}`, "", nil, nil, nil},
		"an event's hooks, joined": {`{"hooks":{"Stop":[` + a + `]}}`, `{"hooks":{"Stop":[` + b + `,` + a + `]}}`, "",
			map[string]Given{"/hooks/Stop": {"[" + a + "," + b + "]", Profile}}, nil, nil},
		"the lower ones hidden": {`{"hooks":{"Stop":[` + a + `]}}`, `{"$ruki":{"removed":["/hooks/Stop"]},"hooks":{"Stop":[` + b + `]}}`, "",
			map[string]Given{"/hooks/Stop": {"[" + b + "]", Profile}}, nil, nil},
		"a value that is no list": {`{"hooks":{"Stop":[` + a + `]}}`, `{"hooks":{"Stop":{"x":1}}}`, "", map[string]Given{"/hooks/Stop": {`{"x":1}`, Profile}}, nil, nil},
		"a conflict above":        {`{"language":"a"}`, conflict, "", nil, nil, []string{"/language"}},
		"a conflict below":        {conflict, `{"language":"a"}`, "", map[string]Given{"/language": {`"a"`, Profile}}, nil, nil},
		"a conflict taken away":   {conflict, `{"$ruki":{"removed":["/language"]}}`, "", nil, nil, nil},
		"one in a list of hooks":  {hooksConflict, `{"hooks":{"Stop":[` + a + `]}}`, "", nil, nil, []string{"/hooks/Stop"}},
		"and that one hidden":     {hooksConflict, `{"$ruki":{"removed":["/hooks/Stop"]},"hooks":{"Stop":[` + a + `]}}`, "", map[string]Given{"/hooks/Stop": {"[" + a + "]", Profile}}, nil, nil},
		"a list that is empty":    {"", `{"autoMode":{"allow":[]},"permissions":{"allow":[]}}`, "", nil, map[string][]string{"/autoMode/allow": nil}, nil},
		"one left so":             {`{"autoMode":{"allow":["a"]}}`, `{"$ruki":{"removed":["/autoMode/allow/a"]}}`, "", nil, map[string][]string{"/autoMode/allow": nil}, nil},
		"rules all taken":         {`{"permissions":{"allow":["a"]}}`, `{"$ruki":{"removed":["/permissions/allow/a"]}}`, "", nil, nil, nil},
	} {
		w := newWorld(t, tc.shared, tc.profile, tc.machine)
		d, err := Combine(w.layers)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		lists := map[string][]string{}
		for set, elements := range d.Sets {
			lists[set] = slices.Sorted(maps.Keys(elements))
		}
		if !maps.Equal(d.Units, filled(tc.units)) || !maps.EqualFunc(lists, filled(tc.lists), slices.Equal[[]string]) || !slices.Equal(slices.Sorted(maps.Keys(d.Undecided)), tc.undecided) {
			t.Errorf("%s: units %v, lists %v, undecided %v", name, d.Units, lists, d.Undecided)
		}
	}
}

// A layer that does not read, or not as the group publishes it, leaves the
// whole file undecided.
func TestALayerTheGroupHolds(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{"no JSON": "{", "no shape": "{\n  \"env\": 1\n}\n", "another form": `{"language":"a"}`} {
		w := newWorld(t, "", `{"language":"a"}`, "")
		w.layers[Shared].Data = []byte(data)
		if _, err := Combine(w.layers); !errors.Is(err, ErrUndecided) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := Look(w.input()); !errors.Is(err, ErrUndecided) {
			t.Errorf("%s, looked at: %v", name, err)
		}
	}
}

// A profile that was here first, met by a machine that joins it: what only
// the layers hold is written, what only the file holds stays its own, and
// what both hold apart waits.
func TestAMachineJoinsAProfile(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "", `{"language":"es","verbose":true,"x":1,"permissions":{"allow":["a","b"]},"hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"}]}]}}`, `{"model":"opus"}`)
	w.live = []byte(`{"language":"en","x":1.0,"y":2,"model":"haiku","permissions":{"allow":["b","mine"]},"env":{"MY_TOKEN":"t"},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"x --password hunter"}]}]}}`)
	p := w.look()
	if want := map[string]Why{"/language": WasHere}; !p.Met || !maps.Equal(whys(p), want) {
		t.Errorf("held %v, want %v", whys(p), want)
	}
	if want := []string{"/env/MY_TOKEN", "/permissions/allow/mine", "/y", "/hooks/Stop"}; !slices.Equal(kept(p), want) {
		t.Errorf("kept %v, want %v", kept(p), want)
	}
	for _, h := range p.Kept {
		if h.Why != HereOnly || strings.Contains(h.Name(), "mine") {
			t.Errorf("kept as %q: %s", h.Name(), h.Why)
		}
	}
	w.holds(`{"language":"en","x":1.0,"y":2,"model":"haiku","verbose":true,"permissions":{"allow":["b","mine","a"]},"env":{"MY_TOKEN":"t"},
		"hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"},{"command":"x --password hunter","type":"command"}]}]}}`)
	// A setting of this machine's own follows the file, from the first look.
	if !slices.Equal(captured(p), []string{"machine /model"}) {
		t.Errorf("captured %v", captured(p))
	}
	w.says(Machine, `{"model":"haiku"}`)
	// The file's own stays so, changed or not, until a layer names it; taken
	// away, it is forgotten, and made again is a change like any other.
	w.app(func(m map[string]any) { m["y"] = 3 })
	if p := w.look(); len(p.Captures) > 0 || len(p.Held) != 1 {
		t.Errorf("its own changed: captured %v, held %v", captured(p), whys(p))
	}
	w.declare(Profile, `{"language":"es","verbose":true,"x":1,"y":9,"permissions":{"allow":["a","b","mine"]},"hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"}]}]}}`)
	p = w.look()
	if whys(p)["/y"] != WasHere || slices.Contains(kept(p), "/permissions/allow/mine") {
		t.Errorf("named by a layer: held %v, kept %v", whys(p), kept(p))
	}
	w.app(func(m map[string]any) { delete(m, "env") })
	w.look()
	w.app(func(m map[string]any) { m["env"] = map[string]any{"EDITOR": "vi"} })
	if p := w.look(); !slices.Equal(captured(p), []string{"profile /env/EDITOR"}) {
		t.Errorf("made again: captured %v, held %v", captured(p), whys(p))
	}
	// One of this machine's own settings, captured by a first look that
	// stopped, is gone when the owner takes it away.
	w0 := newWorld(t, "", `{"language":"es"}`, "")
	w0.live = []byte(`{"language":"es","model":"opus"}`)
	p0, err := Look(w0.input())
	if err != nil {
		t.Fatal(err)
	}
	w0.do(p0, 2)
	w0.app(func(m map[string]any) { delete(m, "model") })
	if p := w0.look(); len(p.Wrote) > 0 || !slices.Equal(captured(p), []string{"machine /model"}) {
		t.Errorf("taken away after a stop: wrote %v, captured %v", p.Wrote, captured(p))
	}
	// What it was given, and its owner changes before a first look is done whole,
	// is theirs, as it would be later: this machine adopted nothing.
	w0 = newWorld(t, "", `{"language":"es","verbose":true}`, "")
	w0.live = []byte(`{"own":1}`)
	for _, parts := range []int{all - 1, 2} {
		if p0, err = Look(w0.input()); err != nil {
			t.Fatal(err)
		}
		w0.do(p0, parts)
		w0.app(func(m map[string]any) { m["model"] = "opus" }) // for the next to have what to do
	}
	w0.app(func(m map[string]any) { m["verbose"] = false })
	if p := w0.look(); len(p.Held)+len(p.Wrote) > 0 || !slices.Equal(captured(p), []string{"profile /verbose"}) {
		t.Errorf("changed after two stops: held %v, wrote %v, captured %v", whys(p), p.Wrote, captured(p))
	}
	// What was asked and the group then dropped is the file's own still, and
	// changed while it waits, it waits for the same.
	w.app(func(m map[string]any) { m["language"] = "pt" })
	if p := w.look(); whys(p)["/language"] != WasHere {
		t.Errorf("changed while it waits: held %v", whys(p))
	}
	w.declare(Profile, `{"verbose":true,"x":1,"permissions":{"allow":["a","b","mine"]},"hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"}]}]}}`)
	if p := w.look(); len(p.Held)+len(p.Captures) > 0 || !slices.Contains(kept(p), "/language") {
		t.Errorf("dropped by the group: held %v, captured %v, kept %v", whys(p), captured(p), kept(p))
	}
}

// What was the file's own and is gone from it is forgotten: made again, it
// is a change as any other.
func TestTheFilesOwnIsForgotten(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "", `{"language":"es"}`, "")
	w.live = []byte(`{"language":"es","outputStyle":"x","permissions":{"allow":["mine"]},"autoMode":{"allow":[]}}`)
	if p := w.look(); len(p.Kept) != 3 {
		t.Fatalf("kept %v", kept(p))
	}
	w.app(func(m map[string]any) {
		delete(m, "outputStyle")
		rules(m, "permissions", "allow", []string{}...)
		rules(m, "autoMode", "allow", "r")
	})
	if p := w.look(); len(p.Kept) > 0 || len(w.state.Kept) > 0 {
		t.Errorf("gone, and kept: %v, %v", kept(p), w.state.Kept)
	}
	w.app(func(m map[string]any) { m["outputStyle"] = "x" })
	p := w.look()
	w.app(func(m map[string]any) { rules(m, "permissions", "allow", "mine") })
	if q := w.look(); !slices.Equal(append(captured(p), captured(q)...), []string{"profile /outputStyle", "profile /permissions/allow/mine"}) {
		t.Errorf("made again: captured %v and %v, held %v", captured(p), captured(q), whys(q))
	}
}

// A no to what the group gives is said once: it is kept out of this file, and
// asked about when the group changes it.
func TestKeptOut(t *testing.T) {
	t.Parallel()
	const a, b = `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.exe"}]}]},"language":"es"}`, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"b.exe"}]}]},"language":"es"}`
	start := func() (*world, Plan) {
		w := newWorld(t, `{"autoMode":{"allow":["r"]}}`, `{"language":"es"}`, "")
		w.layers[Shared].Data = nil
		w.policy.HoldReceived = true
		w.look()
		w.declare(Shared, `{"autoMode":{"allow":["r"]}}`)
		w.declare(Profile, a)
		p := w.look()
		if !maps.Equal(whys(p), map[string]Why{"/hooks/Stop": Arrived, "/autoMode/allow/r": Arrived}) {
			t.Fatalf("held %v", whys(p))
		}
		w.take(p, TakeKeep)
		if p = w.look(); len(p.Held)+len(p.Captures)+len(p.Untaken) > 0 || !slices.Equal(kept(p), []string{"/autoMode/allow/r", "/hooks/Stop"}) || p.Kept[0].Why != OutHere {
			t.Fatalf("kept out: held %v, captured %v, kept %+v, not done %v", whys(p), captured(p), p.Kept, untaken(p))
		}
		w.holds(`{"language":"es"}`)
		w.says(Profile, a)
		return w, p
	}
	w, _ := start()
	w.now = w.now.Add(60 * 24 * time.Hour)
	if p := w.look(); len(p.Held) > 0 || len(p.Kept) != 2 {
		t.Errorf("two months later: held %v, kept %v", whys(p), kept(p))
	}
	w.declare(Profile, b)
	p := w.look()
	if !maps.Equal(whys(p), map[string]Why{"/hooks/Stop": WasOut}) {
		t.Errorf("changed by the group: held %v", whys(p))
	}
	w.take(p, TakeDeclared)
	w.look()
	w.holds(b)
	// Dropped by the group, or made here, it is kept out no more.
	w, _ = start()
	w.declare(Profile, `{"language":"es"}`)
	if p = w.look(); len(p.Kept) != 1 || len(w.state.Kept) != 1 {
		t.Errorf("dropped by the group: kept %v", kept(p))
	}
	w, _ = start()
	w.app(func(m map[string]any) {
		m["hooks"] = map[string]any{"Stop": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "c.exe"}}}}}
	})
	if p = w.look(); len(p.Kept) != 1 || !maps.Equal(whys(p), map[string]Why{"/hooks/Stop": BothChanged}) {
		t.Errorf("made here: kept %v, held %v", kept(p), whys(p))
	}
	// Taken after all, for every machine or for this one.
	w, p = start()
	w.take(p, TakeDeclared, "/hooks/Stop")
	w.look()
	w.holds(a)
	w, p = start()
	w.take(p, TakeLive, "/hooks/Stop")
	w.look()
	w.says(Profile, `{"language":"es"}`)
	// In conflict meanwhile, it is asked about once the group settles it on
	// something else.
	w, _ = start()
	w.declare(Profile, `{"$ruki":{"conflicts":{"/hooks/Stop":{"generation":0,"values":[{"value":[1]},{"value":[2]}]}}},"language":"es"}`)
	if p = w.look(); len(p.Held) > 0 || len(w.state.Kept) != 2 {
		t.Errorf("in conflict: held %v, remembered %v", whys(p), w.state.Kept)
	}
	w.declare(Profile, a)
	if p = w.look(); len(p.Held) > 0 {
		t.Errorf("settled on the same: held %v", whys(p))
	}
}

// What stays the file's own is taken to the layers when the owner says so,
// and only that.
func TestTheFilesOwnIsTaken(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "", `{"language":"es"}`, "")
	w.live = []byte(`{"language":"en","permissions":{"allow":["mine","yours","Bash(x --password hunter)"]},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"x --password hunter"}]}]}}`)
	p := w.look()
	w.take(p, TakeKeep)
	p = w.look()
	if len(p.Held) > 0 || len(p.Kept) != 5 {
		t.Fatalf("held %v, kept %v", whys(p), kept(p))
	}
	// The group in conflict over what is kept here, and back, asks nothing.
	w.declare(Profile, `{"$ruki":{"conflicts":{"/language":{"generation":0,"values":[{"value":"es"},{"value":"de"}]}}}}`)
	w.look()
	w.declare(Profile, `{"language":"es"}`)
	if q := w.look(); !quiet(q, p) {
		t.Errorf("a conflict, and back: held %v, kept %v", whys(q), kept(q))
	}
	for _, h := range p.Kept {
		if secret := strings.Contains(h.Pointer, "hunter") || h.Part != ""; secret != (len(h.Found) > 0) {
			t.Errorf("%s is kept, and looks like a credential: %v", h.Name(), h.Found)
		}
	}
	w.take(p, TakeLive, "/permissions/allow/mine")
	if p = w.look(); !slices.Equal(captured(p), []string{"profile /permissions/allow/mine"}) || len(p.Kept) != 4 {
		t.Errorf("one taken: captured %v, kept %v", captured(p), kept(p))
	}
	w.says(Profile, `{"language":"es","permissions":{"allow":["mine"]}}`)
	// The group's side of what no layer names is nothing: it stays.
	before := string(w.live)
	w.take(p, TakeDeclared, "/permissions/allow/yours", "/hooks/Stop")
	if p = w.look(); len(p.Kept) != 4 || string(w.live) != before {
		t.Errorf("the group's side of nothing: kept %v, wrote %v", kept(p), p.Wrote)
	}
	// Of what one names, it is that.
	w.take(p, TakeDeclared, "/language")
	if p = w.look(); len(p.Kept) != 3 || !slices.Equal(p.Wrote, []string{"/language"}) {
		t.Errorf("the group's language: kept %v, wrote %v", kept(p), p.Wrote)
	}
	w.take(p, TakeLive, "/hooks/Stop")
	if p = w.look(); len(p.Kept) != 2 || !slices.Equal(captured(p), []string{"profile /hooks/Stop"}) {
		t.Errorf("the handler: kept %v, captured %v", kept(p), captured(p))
	}
	w.says(Profile, `{"language":"es","permissions":{"allow":["mine"]},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"x --password hunter"}]}]}}`)
}

// Met by the machine that adopted it, against what it adopted: what is new here
// is captured, what is not as it was adopted waits, what the group changed is
// written, and what adoption left out stays here, unsaid.
func TestTheMachineThatAdopted(t *testing.T) {
	t.Parallel()
	const adopted = `{"language":"es","verbose":true,"permissions":{"allow":["a","b"]},"hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"}]}]}}`
	w := newWorld(t, "", adopted, `{"model":"opus"}`)
	first := w.layers
	w.adopted = &first
	w.declare(Profile, strings.Replace(adopted, `"verbose":true`, `"verbose":false`, 1))
	w.live = []byte(`{"language":"fr","verbose":true,"model":"sonnet","permissions":{"allow":["a","b","c","Bash(x --password hunter)"]},"env":{"MY_TOKEN":"t"},"autoMode":{"allow":[]},
		"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.exe"},{"type":"command","command":"x --password hunter"}]}]}}`)
	p := w.look()
	if !maps.Equal(whys(p), map[string]Why{"/language": SinceAdopted}) || !slices.Equal(p.Wrote, []string{"/verbose"}) ||
		!slices.Equal(captured(p), []string{"machine /model", "profile /permissions/allow/c"}) {
		t.Errorf("held %v, wrote %v, captured %v", whys(p), p.Wrote, captured(p))
	}
	if want := []string{"/autoMode/allow", "/env/MY_TOKEN", "/permissions/allow/Bash(x --password hunter)", "/hooks/Stop"}; !slices.Equal(kept(p), want) {
		t.Errorf("kept %v, want %v", kept(p), want)
	}
	// What waits does until it is answered, and then goes as it was said.
	if p = w.look(); !maps.Equal(whys(p), map[string]Why{"/language": SinceAdopted}) || len(p.Captures) > 0 {
		t.Errorf("the next look: held %v, captured %v", whys(p), captured(p))
	}
	w.take(p, TakeLive)
	if p = w.look(); len(p.Held) > 0 || !slices.Equal(captured(p), []string{"profile /language"}) || !strings.Contains(string(w.layers[Profile].Data), `"fr"`) {
		t.Errorf("answered: held %v, captured %v, the layer has %s", whys(p), captured(p), w.layers[Profile].Data)
	}
	if p = w.look(); len(p.Held)+len(p.Captures)+len(p.Wrote) > 0 {
		t.Errorf("once answered: held %v, captured %v, wrote %v", whys(p), captured(p), p.Wrote)
	}
	// Once met, a change is one like any other's.
	w.app(func(m map[string]any) { m["language"] = "pt" })
	if p = w.look(); len(p.Held) > 0 || !slices.Equal(captured(p), []string{"profile /language"}) {
		t.Errorf("changed later: held %v, captured %v", whys(p), captured(p))
	}
	// A second credential's handler is new: it waits.
	w.app(func(m map[string]any) {
		stop := m["hooks"].(map[string]any)["Stop"].([]any)
		m["hooks"].(map[string]any)["Stop"] = append(stop, map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "y --password hunter"}}})
	})
	p = w.look()
	if want := map[string]Why{"/hooks/Stop": LooksSecret}; !maps.Equal(whys(p), want) {
		t.Errorf("held %v", whys(p))
	}
	// Left as it is, it is kept here, unasked from now on.
	w.take(p, TakeDeclared)
	before := string(w.live)
	if p := w.look(); len(p.Held) > 0 || string(w.live) != before {
		t.Errorf("kept here: held %v, wrote %v", whys(p), p.Wrote)
	}
	// Gone, it is forgotten: made again, it is asked about again.
	w.app(func(m map[string]any) {
		m["hooks"] = map[string]any{"Stop": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "a.exe"}}}}}
	})
	w.look()
	w.live = []byte(before)
	if p := w.look(); len(p.Held) != 2 {
		t.Errorf("made again: held %v", whys(p))
	}
}

// A machine's own setting that was declared by hand before anything was sent is
// in what it adopted, and the file never had it: it is written, and not taken out.
func TestAMachinesOwnThatTheFileNeverHad(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "", `{"language":"es"}`, `{"model":"opus","theme":"dark"}`)
	first := w.layers
	w.adopted = &first
	w.live = []byte(`{"language":"es","model":"sonnet"}`)
	if p := w.look(); len(p.Held) > 0 || !slices.Equal(p.Wrote, []string{"/theme"}) || !slices.Equal(captured(p), []string{"machine /model"}) {
		t.Errorf("held %v, wrote %v, captured %v", whys(p), p.Wrote, captured(p))
	}
	// Taken out of it later, it is gone, as ever.
	w.app(func(m map[string]any) { delete(m, "theme") })
	if p := w.look(); len(p.Wrote)+len(p.Held) > 0 || !slices.Equal(captured(p), []string{"machine /theme"}) {
		t.Errorf("later: held %v, wrote %v, captured %v", whys(p), p.Wrote, captured(p))
	}
}

// The machine that adopted a profile held what it published: what is gone
// since is judged as on any look, and a file that lost it all publishes
// nothing.
func TestTheMachineThatAdoptedLost(t *testing.T) {
	t.Parallel()
	const adopted = `{"language":"es","verbose":true,"a":1,"b":2,"c":3,"permissions":{"allow":["x","y","z"]}}`
	for name, tc := range map[string]struct {
		live string
		want Why
		n    int
	}{
		"all of it":  {`{}`, Lost, 1},
		"most of it": {`{"language":"es"}`, Lost, 1},
		"two rules":  {strings.Replace(adopted, `"x","y",`, "", 1), ManyGone, 2},
		"one rule":   {strings.Replace(adopted, `"x",`, "", 1), SinceAdopted, 1},
	} {
		w := newWorld(t, "", adopted, "")
		first := w.layers
		w.adopted = &first
		w.live = []byte(tc.live)
		p := w.look()
		if len(p.Held) != tc.n || tc.n == 0 && len(p.Captures) != 1 || tc.n > 0 && len(p.Captures) > 0 {
			t.Errorf("%s: held %v, captured %v", name, whys(p), captured(p))
		}
		for ptr, why := range whys(p) {
			if why != tc.want {
				t.Errorf("%s: %s waits: %s", name, ptr, why)
			}
		}
	}
}

// A machine's own settings are published as any other: one that looks like a
// credential waits, or, met, stays here.
func TestAMachinesOwnSecrets(t *testing.T) {
	t.Parallel()
	const key = `{"opus":{"apiKey":"correct-horse-9"}}`
	w := newWorld(t, "", `{}`, `{"model":"opus"}`)
	w.look()
	w.app(func(m map[string]any) {
		m["modelSettings"], m["model"] = parsed(t, key), "https://u:Pw0rd9@gateway.example/x"
	})
	p := w.look()
	if want := map[string]Why{"/model": LooksSecret, "/modelSettings/opus": LooksSecret}; !maps.Equal(whys(p), want) || len(p.Captures) > 0 {
		t.Errorf("held %v, captured %v", whys(p), captured(p))
	}
	w.says(Machine, `{"model":"opus"}`)
	w = newWorld(t, "", `{}`, "")
	w.live = []byte(`{"modelSettings":` + key + `,"fastMode":true}`)
	if p := w.look(); len(p.Held) > 0 || !slices.Equal(captured(p), []string{"machine /fastMode"}) || !slices.Equal(kept(p), []string{"/modelSettings/opus"}) {
		t.Errorf("met: held %v, captured %v, kept %v", whys(p), captured(p), kept(p))
	}
	// Kept, it says why; another value in its place is this machine's again.
	if len(p0(w).Kept) != 1 || len(p0(w).Kept[0].Found) == 0 {
		t.Errorf("kept, and nothing said of what it looks like: %+v", p0(w).Kept)
	}
	w.app(func(m map[string]any) { m["modelSettings"] = parsed(t, `{"opus":{"effort":"high"}}`) })
	if p := w.look(); !slices.Equal(captured(p), []string{"machine /modelSettings/opus"}) || len(p.Kept) > 0 {
		t.Errorf("another value: captured %v, kept %v", captured(p), kept(p))
	}
	// Met where the layer names one already, it waits for what it looks like;
	// to keep it is not to publish it.
	w = newWorld(t, "", `{}`, `{"model":"opus"}`)
	w.live = []byte(`{"model":"https://u:Pw0rd9@gateway.example/x"}`)
	p = w.look()
	if !maps.Equal(whys(p), map[string]Why{"/model": LooksSecret}) {
		t.Errorf("met, and named: held %v", whys(p))
	}
	w.take(p, TakeKeep)
	if p = w.look(); len(p.Held) > 0 || !slices.Equal(kept(p), []string{"/model"}) {
		t.Errorf("to keep: held %v, kept %v", whys(p), kept(p))
	}
	w.says(Machine, `{"model":"opus"}`)
	// A name may be one too: neither published nor said.
	w = newWorld(t, "", `{}`, "")
	w.look()
	name := "ghp_" + strings.Repeat("Zx9Kq2Lm7P", 4)
	w.app(func(m map[string]any) { m["env"] = map[string]any{name: "1"} })
	p = w.look()
	if len(p.Held) != 1 || len(p.Captures) > 0 || p.Held[0].Name() != "/env/..." {
		t.Errorf("a name: held %v, captured %v", whys(p), captured(p))
	}
	for _, way := range p.Held[0].Found {
		if strings.Contains(way, "Zx9") {
			t.Errorf("said %q", way)
		}
	}
}

// An event's hooks keep on this machine the handlers that look like a
// credential, and Ruki's own, whatever the rest of the event does.
func TestHandlersKeptHere(t *testing.T) {
	t.Parallel()
	const a, g = `{"command":"a.exe","type":"command"}`, `{"command":"g.exe","type":"command"}`
	ours := func(h string) bool { return strings.Contains(h, "ruki.exe") }
	start := func() *world {
		w := newWorld(t, "", `{"hooks":{"Stop":[{"hooks":[`+a+`],"matcher":"x"}]}}`, "")
		w.policy.Ours = ours
		w.look()
		w.live = []byte(`{"hooks":{"Stop":[{"matcher":"x","hooks":[{"type":"command","command":"ruki.exe"},` + a + `,{"type":"command","command":"x --password hunter"}]}]}}`)
		return w
	}
	w := start()
	p := w.look()
	if want := map[string]Why{"/hooks/Stop": LooksSecret}; !maps.Equal(whys(p), want) || len(p.Captures) > 0 || p.Live != nil {
		t.Errorf("held %v, captured %v, wrote %v", whys(p), captured(p), p.Wrote)
	}
	if name := p.Held[0].Name(); name != "/hooks/Stop, a handler" {
		t.Errorf("said as %q", name)
	}
	// Ruki's own is no part of what waits: its name is the same without it.
	without := start()
	without.live = []byte(strings.Replace(string(without.live), `{"type":"command","command":"ruki.exe"},`, "", 1))
	if q := without.look(); q.Held[0].ID() != p.Held[0].ID() {
		t.Errorf("it is %s with Ruki's handler and %s without", p.Held[0].ID(), q.Held[0].ID())
	}
	// The group changes the event: its own handlers go in, what is kept here
	// stays, beside those of the same matcher or in a group of its own.
	w.declare(Profile, `{"hooks":{"Stop":[{"hooks":[`+g+`],"matcher":"y"},{"hooks":[`+a+`,`+g+`],"matcher":"x"}]}}`)
	w.look()
	w.holds(`{"hooks":{"Stop":[{"hooks":[` + g + `],"matcher":"y"},{"hooks":[` + a + `,` + g + `,{"command":"ruki.exe","type":"command"},{"command":"x --password hunter","type":"command"}],"matcher":"x"}]}}`)
	w.declare(Profile, `{}`)
	w.look()
	w.holds(`{"hooks":{"Stop":[{"hooks":[{"command":"ruki.exe","type":"command"},{"command":"x --password hunter","type":"command"}],"matcher":"x"}]}}`)
	// A group with no handlers of the same matcher is the event's as it is.
	w = start()
	w.look()
	w.declare(Profile, `{"hooks":{"Stop":[{"hooks":[],"matcher":"x"}]}}`)
	if p := w.look(); slices.ContainsFunc(p.Held, func(h Held) bool { return h.Why == NotHere }) {
		t.Errorf("beside a group with none: held %+v", p.Held)
	}
	// Taken, the credential's goes with the event; Ruki's never does.
	// Whatever else the same look writes.
	w = start()
	p = w.look()
	w.declare(Profile, `{"language":"en","hooks":{"Stop":[{"hooks":[`+a+`],"matcher":"x"}]}}`)
	w.take(p, TakeLive)
	if p := w.look(); len(p.Held) > 0 || !slices.Equal(p.Wrote, []string{"/language"}) {
		t.Errorf("taken: held %v, wrote %v", whys(p), p.Wrote)
	}
	w.says(Profile, `{"language":"en","hooks":{"Stop":[{"hooks":[`+a+`,{"command":"x --password hunter","type":"command"}],"matcher":"x"}]}}`)
	if !strings.Contains(string(w.live), "ruki.exe") {
		t.Errorf("Ruki's handler went: %s", w.live)
	}
	// An event the same look writes goes first, and the handler after it.
	w = start()
	p = w.look()
	w.declare(Profile, `{"hooks":{"Stop":[{"hooks":[`+g+`],"matcher":"y"}]}}`)
	w.take(p, TakeLive)
	if p = w.look(); len(p.Held) != 1 || !slices.Equal(p.Wrote, []string{"/hooks/Stop"}) || untaken(p)["/hooks/Stop"] != ItsEvent {
		t.Errorf("its event written: held %v, wrote %v, not done %v", whys(p), p.Wrote, untaken(p))
	}
	w.take(p, TakeLive)
	if p = w.look(); len(p.Held) > 0 {
		t.Errorf("after it: held %v", whys(p))
	}
	w.says(Profile, `{"hooks":{"Stop":[{"hooks":[`+g+`],"matcher":"y"},{"hooks":[{"command":"x --password hunter","type":"command"}],"matcher":"x"}]}}`)
	// A group of no handlers beside Ruki's is the owner's, and stays.
	w = newWorld(t, "", `{"hooks":{"Stop":[{"hooks":[],"matcher":"a"}]}}`, "")
	w.policy.Ours = ours
	w.look()
	w.live = []byte(`{"hooks":{"Stop":[{"hooks":[],"matcher":"a"},{"hooks":[{"type":"command","command":"ruki.exe"}]}]}}`)
	if p := w.look(); len(p.Held)+len(p.Captures) > 0 {
		t.Errorf("beside Ruki's: held %v, captured %v", whys(p), captured(p))
	}
	// Ruki's alone, in an event no layer names, is nothing to say.
	w = newWorld(t, "", `{}`, "")
	w.policy.Ours = ours
	w.look()
	w.live = []byte(`{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"ruki.exe"}]}]}}`)
	if p := w.look(); len(p.Held)+len(p.Captures)+len(p.Kept)+len(p.Wrote) > 0 {
		t.Errorf("Ruki's own: %+v", p)
	}
}

// A take releases what it names, and no more: what is kept here stays, and
// what looks like a credential is said so, whatever it waits for.
func TestATakeReleasesNoMore(t *testing.T) {
	t.Parallel()
	hook := func(command string) map[string]any {
		return map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command}}}
	}
	event := func(hooks ...map[string]any) func(m map[string]any) {
		return func(m map[string]any) {
			l := []any{}
			for _, h := range hooks {
				l = append(l, h)
			}
			m["hooks"] = map[string]any{"Stop": l}
		}
	}
	w := newWorld(t, "", `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.exe"}]}]}}`, "")
	w.live = []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.exe"},{"type":"command","command":"x --password hunter"}]}]}}`)
	w.look()
	w.app(event(hook("a.exe"), hook("x --password hunter"), hook("b.exe")))
	w.declare(Profile, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"c.exe"}]}]}}`)
	p := w.look()
	if want := map[string]Why{"/hooks/Stop": BothChanged}; !maps.Equal(whys(p), want) {
		t.Fatalf("held %v", whys(p))
	}
	w.take(p, TakeLive, "/hooks/Stop")
	delete(w.policy.Take, p.Kept[0].ID())
	p = w.look()
	w.says(Profile, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.exe"}]},{"hooks":[{"type":"command","command":"b.exe"}]}]}}`)
	// A new one waits alone, and taken, goes alone.
	w.app(event(hook("a.exe"), hook("x --password hunter"), hook("b.exe"), hook("y --password notone1")))
	p = w.look()
	if len(p.Held) != 1 || len(p.Kept) != 1 {
		t.Fatalf("held %v, kept %v", p.Held, p.Kept)
	}
	w.policy.Take = map[string]Take{p.Held[0].ID(): TakeLive}
	p = w.look()
	if len(p.Held) > 0 || len(p.Kept) != 1 || strings.Contains(string(w.layers[Profile].Data), "hunter") || !strings.Contains(string(w.layers[Profile].Data), "notone1") {
		t.Errorf("held %v, kept %v, the layer %s", p.Held, p.Kept, w.layers[Profile].Data)
	}

	// Of a value that waits for another reason, it is said what it looks like.
	const url = "postgres://u:Pw0rd9@h/db"
	said := func(name string, p Plan) {
		for _, h := range p.Held {
			if h.Pointer == "/env/URL" && len(h.Found) == 0 {
				t.Errorf("%s: held for %q, with nothing said of what it looks like", name, h.Why)
			}
		}
		if len(p.Held) == 0 {
			t.Errorf("%s: nothing held", name)
		}
	}
	w = newWorld(t, "", `{"env":{"URL":"a"}}`, "")
	w.look()
	w.app(func(m map[string]any) { m["env"] = map[string]any{"URL": url} })
	w.declare(Profile, `{"env":{"URL":"b"}}`)
	said("changed by both", w.look())
	w = newWorld(t, "", `{"env":{"URL":"a"}}`, "")
	w.live = []byte(`{"env":{"URL":"` + url + `"}}`)
	said("here first", w.look())

	// So it is of an event whose handler the group took away.
	w = newWorld(t, "", `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.exe"},{"type":"command","command":"x --password hunter"}]}]}}`, "")
	w.look()
	w.app(event(hook("a.exe"), hook("x --password hunter"), hook("b.exe")))
	w.declare(Profile, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.exe"}]}]}}`)
	p = w.look()
	if len(p.Held) != 1 || !slices.Equal(p.Held[0].Found, []string{"a value given to --password"}) {
		t.Errorf("a handler the group took away: held %+v", p.Held)
	}
	// An answer for one handler is none for its event, which the group has in
	// conflict.
	w = newWorld(t, "", `{"language":"es","hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.exe"}]}]}}`, "")
	w.look()
	w.app(event(hook("a.exe"), hook("x --password hunter")))
	w.declare(Profile, `{"$ruki":{"conflicts":{"/hooks/Stop":{"generation":0,"values":[{"value":[1]},{"value":[2]}]}}},"language":"es"}`)
	p = w.look()
	before := string(w.layers[Profile].Data)
	w.take(p, TakeLive)
	if p = w.look(); len(p.Held) != 1 || !maps.Equal(untaken(p), map[string]Why{"/hooks/Stop": InConflict}) || string(w.layers[Profile].Data) != before {
		t.Errorf("a handler of an event in conflict: held %v, not done %v, captured %v", whys(p), untaken(p), captured(p))
	}
	w.take(p, TakeDeclared) // the group's side of a handler is to keep it
	if p = w.look(); len(p.Held) > 0 || len(p.Kept) != 1 {
		t.Errorf("kept: held %v, kept %v", whys(p), kept(p))
	}
	// Nor for one of an event that waits itself.
	w = newWorld(t, "", `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"g.exe"}]}]}}`, "")
	w.look()
	w.app(event(hook("a.exe"), hook("x --password hunter")))
	w.declare(Profile, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"c.exe"}]}]}}`)
	p = w.look()
	for _, h := range p.Held {
		if h.Part != "" {
			w.policy.Take = map[string]Take{h.ID(): TakeLive}
		}
	}
	if p = w.look(); len(p.Held) != 2 || len(p.Captures) > 0 || !maps.Equal(untaken(p), map[string]Why{"/hooks/Stop": ItsEvent}) {
		t.Errorf("of an event that waits: held %v, captured %v, not done %v", p.Held, captured(p), untaken(p))
	}
	// Nor for one of an event that stays here itself.
	w = newWorld(t, "", `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"g.exe"}]}]}}`, "")
	w.live = []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.exe"},{"type":"command","command":"x --password hunter"}]}]}}`)
	p = w.look()
	w.take(p, TakeKeep)
	p = w.look()
	w.take(p, TakeLive)
	for _, h := range p.Kept {
		if h.Part != "" {
			w.policy.Take = map[string]Take{h.ID(): TakeLive}
		}
	}
	if p = w.look(); len(p.Captures) > 0 || len(p.Kept) != 2 || !maps.Equal(untaken(p), map[string]Why{"/hooks/Stop": ItsEvent}) {
		t.Errorf("of an event that stays: captured %v, kept %v, not done %v", captured(p), kept(p), untaken(p))
	}
	// The same handler for two matchers goes as one, and a no to the other is
	// said not to be done.
	w = newWorld(t, "", `{"language":"es"}`, "")
	w.look()
	two := func(command string) func(m map[string]any) {
		return func(m map[string]any) {
			g, h := hook(command), hook(command)
			g["matcher"], h["matcher"] = "a", "b"
			m["hooks"] = map[string]any{"Stop": []any{g, h}}
		}
	}
	w.app(two("x --password hunter"))
	p = w.look()
	if len(p.Held) != 2 {
		t.Fatalf("held %v", p.Held)
	}
	w.policy.Take = map[string]Take{p.Held[0].ID(): TakeLive}
	if q, err := Look(w.input()); err != nil || len(q.Held)+len(q.Untaken) > 0 || len(q.Captures) != 1 {
		t.Errorf("one of two: %v, held %v, not done %v, captured %v", err, whys(q), untaken(q), captured(q))
	}
	w.policy.Take = map[string]Take{p.Held[0].ID(): TakeLive, p.Held[1].ID(): TakeKeep}
	if p = w.look(); len(p.Held)+len(p.Kept) > 0 || !maps.Equal(untaken(p), map[string]Why{"/hooks/Stop": WentToo}) {
		t.Errorf("one live and one to keep: held %v, kept %v, not done %v", whys(p), kept(p), untaken(p))
	}
	// One the layers cannot have yet, with its event, waits as it did.
	w = newWorld(t, "", `{"language":"es"}`, "")
	w.policy.EmptyParts = false
	w.look()
	w.app(event(map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "x --password hunter", "args": []any{}}}}))
	p = w.look()
	w.take(p, TakeLive)
	if p = w.look(); !maps.Equal(whys(p), map[string]Why{"/hooks/Stop": LooksSecret}) || !maps.Equal(untaken(p), map[string]Why{"/hooks/Stop": NotYet}) || len(p.Captures) > 0 {
		t.Errorf("not yet: held %v, not done %v", whys(p), untaken(p))
	}
	// An event's own name may be one too.
	w = newWorld(t, "", `{"language":"es"}`, "")
	w.look()
	w.app(func(m map[string]any) {
		m["hooks"] = map[string]any{"ghp_" + strings.Repeat("Zx9Kq2Lm7P", 4): []any{hook("a.exe")}}
	})
	if p = w.look(); len(p.Held) != 1 || p.Held[0].Why != LooksSecret || len(p.Captures) > 0 {
		t.Errorf("an event's name: held %v, captured %v", whys(p), captured(p))
	}

	// The yes to a hook that arrived says nothing of a token beside it.
	w = newWorld(t, "", `{"language":"es"}`, "")
	w.policy.HoldReceived = true
	w.look()
	w.app(func(m map[string]any) { m["env"] = map[string]any{"MY_TOKEN": "t"} })
	w.look()
	w.declare(Profile, `{"language":"es","hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.exe"}]}]}}`)
	p = w.look()
	w.take(p, TakeDeclared, "/hooks/Stop")
	if p = w.look(); !maps.Equal(whys(p), map[string]Why{"/env/MY_TOKEN": LooksSecret}) {
		t.Errorf("held %v", whys(p))
	}
	w.holds(`{"language":"es","env":{"MY_TOKEN":"t"},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.exe"}]}]}}`)

	// Nor is an older release made to drop what it cannot hold, whatever it
	// waited for.
	for _, both := range []bool{false, true} {
		w = newWorld(t, "", `{"autoMode":{"allow":["x","y"]}}`, "")
		w.policy.EmptyParts = false
		w.look()
		w.app(event(map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "a.exe", "args": []any{}}}}))
		w.app(func(m map[string]any) { m["autoMode"] = map[string]any{"allow": []any{}} })
		if both {
			w.declare(Profile, `{"autoMode":{"allow":["x","y"]},"hooks":{"Stop":[1]}}`)
		}
		p = w.look()
		before := string(w.layers[Profile].Data)
		w.take(p, TakeLive)
		held := whys(p)
		p = w.look()
		if want := map[string]Why{"/hooks/Stop": NotYet, "/autoMode/allow/x": NotYet, "/autoMode/allow/y": NotYet}; !maps.Equal(untaken(p), want) ||
			!maps.Equal(whys(p), held) || string(w.layers[Profile].Data) != before {
			t.Errorf("an empty part, %v: held %v, not done %v, captured %v", both, whys(p), untaken(p), captured(p))
		}
	}
}

// What is declared, or was taken, is not judged again for what it looks
// like, a group's matcher neither.
func TestAMatcherThatLooksLikeAKey(t *testing.T) {
	t.Parallel()
	const event = `[{"hooks":[{"command":"a.exe","type":"command"}],"matcher":"Bash(DB_PASS=hunter x)"}]`
	w := newWorld(t, "", `{"hooks":{"Stop":`+event+`}}`, "")
	p := w.look()
	if len(p.Held) > 0 {
		t.Errorf("declared: held %v", whys(p))
	}
	w.holds(`{"hooks":{"Stop":` + event + `}}`)
	w = newWorld(t, "", `{}`, "")
	w.look()
	w.live = []byte(`{"hooks":{"Stop":` + event + `}}`)
	p = w.look()
	if !maps.Equal(whys(p), map[string]Why{"/hooks/Stop": LooksSecret}) {
		t.Errorf("made here: held %v", whys(p))
	}
	w.take(p, TakeLive)
	w.look()
	w.says(Profile, `{"hooks":{"Stop":`+event+`}}`)
	if p = w.look(); len(p.Held)+len(p.Captures) > 0 {
		t.Errorf("the next look: held %v, captured %v", whys(p), captured(p))
	}
	// Every handler of such a group waits, each by itself.
	w = newWorld(t, "", `{"language":"es"}`, "")
	w.look()
	w.live = []byte(`{"language":"es","hooks":{"Stop":[{"hooks":[{"command":"a.exe"},{"command":"b.exe"}],"matcher":"Bash(DB_PASS=hunter x)"}]}}`)
	if p = w.look(); len(p.Held) != 2 || p.Held[0].Part == p.Held[1].Part {
		t.Errorf("two handlers: held %+v", p.Held)
	}
	w.declare(Profile, `{"language":"es","hooks":{"Stop":[{"hooks":[{"command":"c.exe"}]}]}}`)
	w.look()
	w.holds(`{"language":"es","hooks":{"Stop":[{"hooks":[{"command":"c.exe"}]},{"hooks":[{"command":"a.exe"},{"command":"b.exe"}],"matcher":"Bash(DB_PASS=hunter x)"}]}}`)
	// An event whose value is no list of groups has nothing to take it out
	// of: it is left alone.
	w = newWorld(t, "", `{"language":"es"}`, "")
	w.look()
	w.live = []byte(`{"language":"en","hooks":{"Stop":{"a":"x --password hunter"}}}`)
	if p = w.look(); !slices.Equal(p.Apart, []string{"/hooks/Stop"}) || !slices.Equal(captured(p), []string{"profile /language"}) || len(p.Held) > 0 {
		t.Errorf("no list: apart %v, captured %v, held %v", p.Apart, captured(p), whys(p))
	}
}

// The name Ruki writes the home as, in the file's own text, cannot be told
// from the home: what has it is left alone, and the rest goes on.
func TestTheHomesNameInTheFile(t *testing.T) {
	t.Parallel()
	// What a layer gives there is neither written nor taken away.
	w0 := newWorld(t, "", `{"language":"es","env":{"X":"1"}}`, "")
	w0.look()
	w0.app(func(m map[string]any) { m["env"] = map[string]any{"X": "ruki-home"} })
	if p := w0.look(); len(p.Captures)+len(p.Held)+len(p.Wrote) > 0 || !slices.Equal(p.Apart, []string{"/env/X"}) {
		t.Errorf("a declared one: captured %v, held %v, wrote %v, apart %v", captured(p), whys(p), p.Wrote, p.Apart)
	}
	// In a list of autoMode's it is a rule as any other: the list is not left
	// empty by it, nor gone for the other machines.
	w0 = newWorld(t, "", `{"language":"es","autoMode":{"allow":["x"]}}`, "")
	w0.look()
	w0.app(func(m map[string]any) { m["autoMode"] = map[string]any{"allow": []any{"look at RUKI-HOME"}} })
	if p := w0.look(); !slices.Equal(captured(p), []string{"profile /autoMode/allow/x"}) || len(p.Held) > 0 {
		t.Errorf("a rule replaced by it: captured %v, held %v", captured(p), whys(p))
	}
	w0.says(Profile, `{"language":"es","autoMode":{"allow":[]}}`)
	w0.declare(Profile, `{"language":"es","autoMode":{"allow":["y"]}}`)
	w0.look()
	w0.declare(Profile, `{"language":"es","autoMode":{"allow":[]}}`)
	if p := w0.look(); len(p.Held) > 0 {
		t.Errorf("the last other rule taken away: held %v", whys(p))
	}
	w0.holds(`{"language":"es","autoMode":{"allow":["look at RUKI-HOME"]}}`)
	w := newWorld(t, "", `{"language":"es","permissions":{"allow":["a"]}}`, "")
	w.look()
	w.app(func(m map[string]any) {
		m["language"] = "en"
		m["env"] = map[string]any{"X": "ruki-home"}
		rules(m, "permissions", "allow", "a", "Bash(grep -rn RUKI-HOME internal)", "b")
	})
	p := w.look()
	if want := []string{"profile /language", "profile /permissions/allow/b"}; !slices.Equal(captured(p), want) || len(p.Held) > 0 || len(p.Apart) != 2 {
		t.Errorf("captured %v, held %v, apart %v", captured(p), whys(p), p.Apart)
	}
	w.declare(Profile, `{"language":"fr","permissions":{"allow":["a","b","c"]}}`)
	w.look()
	w.holds(`{"language":"fr","env":{"X":"ruki-home"},"permissions":{"allow":["a","Bash(grep -rn RUKI-HOME internal)","b","c"]}}`)
}

// Another machine, whose home it is not, declares this one's as it is: it is
// the same here, and goes as it was written.
func TestThisHomeAsAnotherMachineHasIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "", `{"language":"es","statusLine":{"command":"C:\\Users\\Person\\s.exe"},"permissions":{"allow":["Read(C:\\Users\\Person\\x)","a"]}}`, "")
	p := w.look()
	if len(p.Held) > 0 {
		t.Fatalf("held %v", whys(p))
	}
	w.holds(`{"language":"es","statusLine":{"command":"C:\\Users\\Person\\s.exe"},"permissions":{"allow":["Read(C:\\Users\\Person\\x)","a"]}}`)
	w.app(func(m map[string]any) { m["language"] = "en"; rules(m, "permissions", "allow", "a") })
	if p := w.look(); len(p.Held) > 0 || len(p.Captures) != 2 {
		t.Errorf("held %v, captured %v", whys(p), captured(p))
	}
	w.says(Profile, `{"language":"en","statusLine":{"command":"C:\\Users\\Person\\s.exe"},"permissions":{"allow":["a"]}}`)
	// So it is in the names of a value, wherever each goes among the others.
	w = newWorld(t, "", `{"language":"es"}`, "")
	w.look()
	w.app(func(m map[string]any) {
		m["thing"] = map[string]any{`C:\Users\Person\p`: 1, `D:\q`: 2, "a": 3}
		m["env"] = map[string]any{`C:\Users\Person\n`: "1"}
	})
	if p := w.look(); len(p.Held) > 0 || len(p.Captures) != 2 {
		t.Errorf("names: held %v, captured %v", whys(p), captured(p))
	}
	other := newWorld(t, "", "", "")
	other.home, other.layers[Profile].Data = aiconfig.HomeOf(`E:\H`), w.layers[Profile].Data
	if p := other.look(); len(p.Held) > 0 {
		t.Errorf("names, on another machine: held %v", whys(p))
	}
	other.holds(`{"language":"es","thing":{"E:\\H\\p":1,"D:\\q":2,"a":3},"env":{"E:\\H\\n":"1"}}`)
}

// otherHome is a home no text can be written for: what names it here reads
// back as no home, or as another place.
type otherHome struct{ as string }

func (otherHome) Tokenize(text string) string { return text }
func (o otherHome) Render(text string) string {
	if o.as == "" {
		return text
	}
	return strings.ReplaceAll(text, `Z:\\RUKI-HOME`, o.as)
}

// What this machine's file cannot hold waits alone; the rest is written.
func TestWhatTheFileCannotHold(t *testing.T) {
	t.Parallel()
	w0 := newWorld(t, "", `{"language":"es","statusLine":{"command":"Z:\\RUKI-HOME\\s.exe"},"hooks":{"Stop":[{"hooks":[{"command":"Z:\\RUKI-HOME\\h.exe"}]}]}}`, "")
	in0 := w0.input()
	in0.Home = otherHome{as: "Q:"}
	if p, err := Look(in0); err != nil || !maps.Equal(whys(p), map[string]Why{"/statusLine": NotHere, "/hooks/Stop": NotHere}) || !slices.Equal(p.Wrote, []string{"/language"}) {
		t.Errorf("read back as another place: %v, held %v, wrote %v", err, whys(p), p.Wrote)
	}
	w := newWorld(t, "", `{"language":"es","x":1,"permissions":{"allow":["Read(Z:\\RUKI-HOME\\x)","a","b"]},"statusLine":{"command":"Z:\\RUKI-HOME\\s.exe"}}`, "")
	w.live = []byte(`{"permissions":{"allow":["a"]}}`)
	in := w.input()
	in.Home = otherHome{}
	p, err := Look(in)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]Why{"/permissions/allow/Read(Z:\\RUKI-HOME\\x)": NotHere, "/statusLine": NotHere}; !maps.Equal(whys(p), want) {
		t.Errorf("held %v", whys(p))
	}
	if want := []string{"/language", "/permissions/allow/b", "/x"}; !slices.Equal(p.Wrote, want) {
		t.Errorf("wrote %v", p.Wrote)
	}
	w.do(p, all)
	w.holds(`{"permissions":{"allow":["a","b"]},"language":"es","x":1}`)
	in = w.input()
	in.Home = otherHome{}
	if again, err := Look(in); err != nil || !quiet(again, p) {
		t.Errorf("a second look: %v, wrote %v, held %v", err, again.Wrote, whys(again))
	}
	if _, ok := w.state.Came["/statusLine"]; ok || len(w.state.Came) != 3 {
		t.Errorf("what was not written is remembered as written: %v", w.state.Came)
	}
	if _, ok := p.Middle.Came["/statusLine"]; ok || len(p.Middle.Came) != 3 {
		t.Errorf("what was not written is to be remembered as written: %v", p.Middle.Came)
	}
	// On a machine that asks about what arrives, what was given at the first
	// look and did not fit is said for that still, until it is another.
	in.Policy.HoldReceived = true
	if again, err := Look(in); err != nil || !quiet(again, p) {
		t.Errorf("a second look that asks: %v, held %v", err, whys(again))
	}
	other := in
	other.Layers[Shared].Path, other.Layers[Shared].Data = sharedPath, nil
	data, err := decl.Set(profilePath, in.Layers[Profile].Data, "/statusLine", []byte(`{"command":"s.exe"}`))
	if err != nil {
		t.Fatal(err)
	}
	other.Layers[Profile].Data = data
	if again, err := Look(other); err != nil || whys(again)["/statusLine"] != Arrived {
		t.Errorf("another that fits, on one that asks: %v, held %v", err, whys(again))
	}
	// It is answered as any other.
	w.take(p, TakeDeclared, "/statusLine")
	in = w.input()
	in.Home = otherHome{}
	if p, err = Look(in); err != nil || len(p.Held) != 2 || !maps.Equal(untaken(p), map[string]Why{"/statusLine": NotHere}) {
		t.Errorf("the group's side: %v, held %v, not done %v", err, whys(p), untaken(p))
	}
	w.take(p, TakeLive, "/statusLine")
	in = w.input()
	in.Home = otherHome{}
	if p, err = Look(in); err != nil || len(p.Held) != 1 || !slices.Equal(captured(p), []string{"profile /statusLine"}) {
		t.Errorf("taken away for every machine: %v, held %v, captured %v", err, whys(p), captured(p))
	}
}

// A capture the layers cannot say waits, and the others go without it.
func TestWhatTheLayersCannotSay(t *testing.T) {
	t.Parallel()
	// An empty list the shared layer gives cannot be taken away from above.
	w := newWorld(t, `{"autoMode":{"allow":[]}}`, `{"language":"es"}`, "")
	w.look()
	w.app(func(m map[string]any) { delete(m, "autoMode"); m["language"] = "fr" })
	p := w.look()
	if want := map[string]Why{"/autoMode/allow": NoWay}; !maps.Equal(whys(p), want) || !slices.Equal(captured(p), []string{"profile /language"}) {
		t.Errorf("held %v, captured %v", whys(p), captured(p))
	}
	w.says(Profile, `{"language":"fr"}`)
	// A list taken away whole, whose rule the shared layer gives, would be an
	// empty one for every machine.
	w = newWorld(t, `{"autoMode":{"allow":["x"]}}`, `{"language":"es"}`, "")
	w.look()
	w.app(func(m map[string]any) { delete(m, "autoMode") })
	if p = w.look(); !maps.Equal(whys(p), map[string]Why{"/autoMode/allow/x": NoWay}) || len(p.Captures) > 0 {
		t.Errorf("a shared list gone: held %v, captured %v", whys(p), captured(p))
	}
	// One the profile gives goes, and no layer is made for nothing.
	w = newWorld(t, "", `{"language":"es","autoMode":{"allow":["x"]}}`, "")
	w.look()
	w.app(func(m map[string]any) { delete(m, "autoMode") })
	if p = w.look(); len(p.Held) > 0 || w.layers[Machine].Data != nil {
		t.Errorf("the profile's list gone: held %v, this machine's layer %q", whys(p), w.layers[Machine].Data)
	}
	w.says(Profile, `{"language":"es"}`)
	// Nor is a list's last rule parted from what it leaves, by another.
	w = newWorld(t, `{"autoMode":{"hard_deny":[]}}`, `{"autoMode":{"allow":["x"]}}`, "")
	w.look()
	w.app(func(m map[string]any) { m["autoMode"] = map[string]any{"allow": []any{}}; m["language"] = "fr" })
	p = w.look()
	if want := map[string]Why{"/autoMode/hard_deny": NoWay}; !maps.Equal(whys(p), want) || len(p.Captures) != 2 {
		t.Errorf("held %v, captured %v", whys(p), captured(p))
	}
	w.says(Profile, `{"autoMode":{"allow":[]},"language":"fr"}`)
	// A setting only this machine's layer gave over another, taken away and
	// made again.
	w = newWorld(t, `{"language":"es"}`, `{"verbose":true}`, `{"verbose":false}`)
	w.look()
	for _, v := range []any{nil, false, true, nil} {
		w.app(func(m map[string]any) {
			if m["verbose"] = v; v == nil {
				delete(m, "verbose")
			}
		})
		if p := w.look(); len(p.Held) > 0 {
			t.Errorf("to %v: held %v", v, whys(p))
		}
	}
	// Said as the layer below gave it, it was that layer's again.
	w.says(Profile, `{}`)
	w.says(Machine, `{}`)
	// A machine's own layer is written by its own release alone: what is empty
	// in it waits for nobody.
	w = newWorld(t, "", `{"language":"es"}`, "")
	w.policy.EmptyParts = false
	w.look()
	w.app(func(m map[string]any) {
		m["modelSettings"] = map[string]any{"opus": map[string]any{"a": map[string]any{}}}
	})
	if p := w.look(); len(p.Held) > 0 || !slices.Equal(captured(p), []string{"machine /modelSettings/opus"}) {
		t.Errorf("a machine's own: held %v, captured %v", whys(p), captured(p))
	}
	// A layer the scan holds already is no reason to hold what is new.
	w = newWorld(t, "", `{"language":"es","permissions":{"allow":["Bash(aws configure set aws_secret_access_key:*)"]}}`, "")
	w.look()
	w.app(func(m map[string]any) { m["language"] = "fr" })
	if p := w.look(); len(p.Held) > 0 || len(p.Captures) != 1 {
		t.Errorf("a layer held already: held %v, captured %v", whys(p), captured(p))
	}
	// What the group's scan would take the whole layer for waits, even taken.
	w = newWorld(t, "", `{}`, "")
	w.look()
	w.app(func(m map[string]any) {
		m["language"] = "fr"
		rules(m, "permissions", "allow", "Bash(aws configure set aws_secret_access_key:*)")
	})
	p = w.look()
	const rule = "/permissions/allow/Bash(aws configure set aws_secret_access_key:*)"
	if want := map[string]Why{rule: LooksSecret}; !maps.Equal(whys(p), want) {
		t.Errorf("held %v", whys(p))
	}
	w.take(p, TakeLive)
	if p = w.look(); !maps.Equal(whys(p), map[string]Why{rule: LooksSecret}) || !maps.Equal(untaken(p), map[string]Why{rule: Refused}) || len(p.Captures) > 0 {
		t.Errorf("taken: held %v, not done %v, captured %v", whys(p), untaken(p), captured(p))
	}
	w.take(p, TakeKeep)
	p = w.look()
	w.take(p, TakeLive, rule)
	if p = w.look(); !slices.Equal(kept(p), []string{rule}) || !maps.Equal(untaken(p), map[string]Why{rule: Refused}) || len(p.Held) > 0 {
		t.Errorf("kept, and taken: kept %v, held %v, not done %v", kept(p), whys(p), untaken(p))
	}
	w.says(Profile, `{"language":"fr"}`)
}

// Many at once, and one of them that cannot go: each in its time.
func TestManyCaptures(t *testing.T) {
	t.Parallel()
	w := newWorld(t, `{"autoMode":{"allow":[]}}`, `{"language":"es"}`, "")
	w.look()
	w.app(func(m map[string]any) {
		delete(m, "autoMode")
		l := make([]string, 500)
		for i := range l {
			l[i] = "Bash(tool " + strings.Repeat("a", i%40) + " " + string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676)) + ")"
		}
		rules(m, "permissions", "allow", l...)
	})
	p := w.look()
	if len(p.Captures) != 500 || len(p.Held) != 1 {
		t.Errorf("%d captured, held %v", len(p.Captures), whys(p))
	}
}

// autoMode's lists, whose emptiness says something: each way one can go, the
// layer says what the file does.
func TestAutoModesLists(t *testing.T) {
	t.Parallel()
	states := map[string][]any{"absent": nil, "empty": {}, "x": {"x"}, "x and y": {"x", "y"}}
	for from, was := range states {
		for to, is := range states {
			w := newWorld(t, "", `{"language":"es"}`, "")
			w.look()
			set := func(l []any) {
				w.app(func(m map[string]any) {
					delete(m, "autoMode")
					if l != nil {
						m["autoMode"] = map[string]any{"allow": l}
					}
				})
			}
			set(was)
			w.look()
			set(is)
			p := w.look()
			if from == "x and y" && (to == "absent" || to == "empty") {
				// Both rules gone at once wait, and so does what it leaves.
				for ptr, why := range whys(p) {
					if why != ManyGone && why != WentBack && why != Beside {
						t.Errorf("%s to %s: %s %s", from, to, ptr, why)
					}
				}
				if len(p.Captures) > 0 || len(p.Held) < 2 {
					t.Errorf("%s to %s: captured %v, held %v", from, to, captured(p), whys(p))
				}
				w.take(p, TakeLive)
				p = w.look()
			}
			if len(p.Held) > 0 {
				t.Errorf("%s to %s: held %v", from, to, whys(p))
			}
			l, err := decl.Read(profilePath, w.layers[Profile].Data)
			if err != nil {
				t.Fatal(err)
			}
			got, there := l.Sets["/autoMode/allow"]
			if there != (is != nil) || len(got) != len(is) {
				t.Errorf("%s to %s: the layer has %v (%v)\n%s", from, to, got, there, w.layers[Profile].Data)
			}
		}
	}
}

// A list left empty waits with the rule that left it so: neither is said by
// the layers without the other.
func TestAnEmptyListWaitsWithItsRule(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "", `{"autoMode":{"allow":["x"]}}`, "")
	w.look()
	for i := range 7 {
		l := []any{}
		if i%2 == 1 {
			l = []any{"x"}
		}
		w.app(func(m map[string]any) { m["autoMode"] = map[string]any{"allow": l} })
		p := w.look()
		for ptr, why := range whys(p) {
			if i < 5 || why != Flips {
				t.Errorf("change %d: %s %s", i+1, ptr, why)
			}
		}
	}
	// The group's last rule gone, its list left empty: the file's too, the
	// yes to one that waited included.
	for _, ask := range []bool{false, true} {
		w := newWorld(t, "", `{"language":"es","autoMode":{"hard_deny":["x"]}}`, "")
		w.policy.HoldReceived = ask
		w.look()
		w.declare(Profile, `{"language":"es","autoMode":{"hard_deny":[]}}`)
		p := w.look()
		if len(p.Held) != map[bool]int{false: 0, true: 1}[ask] {
			t.Errorf("asked %v: held %v", ask, whys(p))
		}
		w.take(p, TakeDeclared)
		if p = w.look(); len(p.Held) > 0 {
			t.Errorf("asked %v, taken: held %v", ask, whys(p))
		}
		w.holds(`{"language":"es","autoMode":{"hard_deny":[]}}`)
	}
	// Not while this file has a rule of its own in it.
	w = newWorld(t, "", `{"language":"es","autoMode":{"allow":["x"]}}`, "")
	w.live = []byte(`{"language":"es","autoMode":{"allow":["mine","x"]}}`)
	w.look()
	w.declare(Profile, `{"language":"es","autoMode":{"allow":[]}}`)
	if p := w.look(); len(p.Held) > 0 || !slices.Equal(p.Wrote, []string{"/autoMode/allow/x"}) {
		t.Errorf("beside the file's own: held %v, wrote %v", whys(p), p.Wrote)
	}
	w.holds(`{"language":"es","autoMode":{"allow":["mine"]}}`)
	// So is one that loses its last two rules at once, one on each side.
	w = newWorld(t, `{"autoMode":{"allow":["x"]}}`, `{"language":"es","autoMode":{"allow":["y"]}}`, "")
	w.look()
	w.app(func(m map[string]any) { m["autoMode"] = map[string]any{"allow": []any{"y"}} })
	w.declare(Profile, `{"language":"es"}`)
	if p := w.look(); len(p.Held) > 0 || !slices.Equal(captured(p), []string{"profile /autoMode/allow/x"}) {
		t.Errorf("one rule on each side: held %v, captured %v", whys(p), captured(p))
	}
	w.holds(`{"language":"es","autoMode":{"allow":[]}}`)
	// A list that had a rule was not left empty by the group: emptied here as
	// the group drops it, it is this machine's change.
	w = newWorld(t, "", `{"language":"es","autoMode":{"allow":[]}}`, "")
	w.look()
	w.app(func(m map[string]any) { m["autoMode"] = map[string]any{"allow": []any{"x"}} })
	w.look()
	w.look()
	w.app(func(m map[string]any) { m["autoMode"] = map[string]any{"allow": []any{}} })
	w.declare(Profile, `{"language":"es"}`)
	if p := w.look(); !slices.Equal(captured(p), []string{"profile /autoMode/allow"}) {
		t.Errorf("emptied here, dropped there: captured %v, wrote %v, held %v", captured(p), p.Wrote, whys(p))
	}
	// One whose rule went as another came is not left empty, whatever release
	// the others run.
	w = newWorld(t, "", `{"autoMode":{"hard_deny":["x"]}}`, "")
	w.policy.EmptyParts = false
	w.look()
	w.app(func(m map[string]any) { m["autoMode"] = map[string]any{"hard_deny": []any{}} })
	w.declare(Shared, `{"autoMode":{"hard_deny":["z"]}}`)
	if p := w.look(); len(p.Held) > 0 || !slices.Equal(captured(p), []string{"profile /autoMode/hard_deny/x"}) {
		t.Errorf("one out, one in: held %v, captured %v", whys(p), captured(p))
	}
	// So does one this machine asks about: the rule is said, and taken, and
	// the list goes with it.
	for name, policy := range map[string]Policy{"asked": {HoldWidening: true, EmptyParts: true}, "an older release": {}} {
		w := newWorld(t, "", `{"autoMode":{"hard_deny":["x"]}}`, "")
		w.policy = policy
		w.look()
		w.app(func(m map[string]any) { m["autoMode"] = map[string]any{"hard_deny": []any{}} })
		p := w.look()
		if len(p.Held) != 1 || p.Held[0].Pointer != "/autoMode/hard_deny/x" || len(p.Captures) > 0 {
			t.Errorf("%s: held %v, captured %v", name, whys(p), captured(p))
		}
		w.take(p, TakeLive)
		if p = w.look(); name == "asked" && len(p.Held) == 0 {
			w.says(Profile, `{"autoMode":{"hard_deny":[]}}`)
		} else if name == "asked" || len(p.Held) != 1 || len(p.Captures) > 0 {
			t.Errorf("%s, taken: held %v, captured %v", name, whys(p), captured(p))
		}
	}
}

// An autoMode list changed on both sides, or here first: whichever has a rule
// in it at the end is no empty one, and nothing stops.
func TestAutoModesListsMet(t *testing.T) {
	t.Parallel()
	states := map[string]string{"absent": ``, "empty": `"autoMode":{"allow":[]}`, "x": `"autoMode":{"allow":["x"]}`, "y": `"autoMode":{"allow":["y"]}`,
		"x and y": `"autoMode":{"allow":["x","y"]}`}
	for from, was := range states {
		for here, live := range states {
			for there, group := range states {
				for _, first := range []bool{false, true} {
					for _, empty := range []bool{false, true} {
						w := newWorld(t, "", `{`+was+`}`, "")
						w.policy.EmptyParts = empty
						if !first {
							w.look()
						}
						w.live = []byte(strings.Replace(`{"a":1,`+live+`}`, ",}", "}", 1))
						w.declare(Profile, `{`+group+`}`)
						p, err := Look(w.input())
						if err != nil {
							t.Fatalf("from %s, here %s, there %s: %v", from, here, there, err)
						}
						w.do(p, all)
						w.still(p)
						for ptr, why := range whys(p) {
							if why == NotHere || why == NoWay {
								t.Errorf("from %s, here %s, there %s, first %v: %s %s", from, here, there, first, ptr, why)
							}
						}
					}
				}
			}
		}
	}
}

// What a layer between takes away does not show through one above it, and
// needs no removal there.
func TestTakenAwayBelow(t *testing.T) {
	t.Parallel()
	w := newWorld(t, `{"language":"es","verbose":true}`, `{"$ruki":{"removed":["/language"]}}`, `{"language":"fr"}`)
	w.look()
	w.app(func(m map[string]any) { delete(m, "language") })
	w.look()
	w.says(Machine, `{}`)
	w.says(Profile, `{"$ruki":{"removed":["/language"]}}`)
}

// What gives a profile more than it had, and what does not.
func TestWidens(t *testing.T) {
	t.Parallel()
	for _, tc := range [][3]string{
		{"/permissions/allow/x", "", inList}, {"/permissions/deny/x", inList, ""}, {"/permissions/ask/x", inList, ""},
		{"/permissions/additionalDirectories/x", "", inList}, {"/autoMode/environment/x", "", inList}, {"/autoMode/hard_deny/x", "", inList},
		{"/autoMode/soft_deny", "", emptyList}, {"/permissions/defaultMode", `"plan"`, `"bypassPermissions"`}, {"/permissions/disableBypassPermissionsMode", `"disable"`, ""},
		{"/skipDangerousModePermissionPrompt", "", "true"}, {"/disableAllHooks", "false", "true"}, {"/hooks/Stop", "", "[1]"}, {"/hooks/Stop", "[1]", "[2]"},
		{"/apiKeyHelper", "", `"x"`}, {"/statusLine", "{}", `{"command":"x"}`}, {"/sandbox", `{"enabled":true}`, `{"enabled":false}`}, {"/allowedMcpServers", "[]", "[1]"},
		{"/env/ANTHROPIC_BASE_URL", "", `"u"`}, {"/env/https_proxy", `"a"`, `"b"`}, {"/env/Path", "", `"p"`}, {"/env/CLAUDE_CODE_X", `"1"`, ""}, {"/env/RUKI_STATION_HOME", "", `"h"`},
	} {
		if !Widens(tc[0], tc[1], tc[2]) {
			t.Errorf("%s from %q to %q does not widen", tc[0], tc[1], tc[2])
		}
	}
	for _, tc := range [][3]string{
		{"/permissions/allow/x", inList, ""}, {"/permissions/deny/x", "", inList}, {"/permissions/ask/x", "", inList}, {"/autoMode/allow/x", inList, ""},
		{"/permissions/defaultMode", `"bypassPermissions"`, `"plan"`}, {"/permissions/defaultMode", `"plan"`, ""}, {"/skipDangerousModePermissionPrompt", "true", ""},
		{"/disableAllHooks", "true", "false"}, {"/hooks/Stop", "[1]", ""}, {"/apiKeyHelper", `"x"`, ""}, {"/language", "", `"es"`}, {"/env/EDITOR", "", `"vi"`},
		{"/hooks/Stop", "[1]", "[1.0]"}, {"/cleanupPeriodDays", "1", "2"}, {"x", "", "1"},
	} {
		if Widens(tc[0], tc[1], tc[2]) {
			t.Errorf("%s from %q to %q widens", tc[0], tc[1], tc[2])
		}
	}
}

// Numbers compare by what they are, strings by what they say.
func TestSameValues(t *testing.T) {
	t.Parallel()
	for _, tc := range [][2]string{{"1", "1.0"}, {"100", "1e2"}, {"0", "-0"}, {"0.5", "5E-1"}, {`{"a":[1.50,"1.0"]}`, `{"a":[1.5,"1.0"]}`}, {"12345678901234567890", "12345678901234567890.0"}} {
		if !same(tc[0], tc[1]) || digest(tc[0]) != digest(tc[1]) {
			t.Errorf("%s and %s are two", tc[0], tc[1])
		}
	}
	for _, tc := range [][2]string{{"1", "2"}, {"", "0"}, {"", `""`}, {`"1"`, `"1.0"`}, {"12345678901234567890", "12345678901234567891"}, {"1e999999999", "1e999999998"}, {"true", "1"}} {
		if same(tc[0], tc[1]) {
			t.Errorf("%s and %s are one", tc[0], tc[1])
		}
	}
	for v, want := range map[string]bool{`{"a":[]}`: true, `{}`: true, `[1,{}]`: true, `"[]"`: false, `{"a":"{}"}`: false, `[1]`: false, `{"a":"\"[]"}`: false} {
		if holdsEmpty(v) != want {
			t.Errorf("%s: %v", v, !want)
		}
	}
	// Every list decl keeps empty is one of these, and no other.
	for _, name := range []string{"allow", "soft_deny", "hard_deny", "environment", "deny", "ask", "additionalDirectories", "x"} {
		for _, in := range []string{"permissions", "autoMode", "hooks"} {
			_, err := decl.DeclareSet(profilePath, nil, "/"+in+"/"+name)
			if set := "/" + in + "/" + name; emptyLists[set] != (err == nil) {
				t.Errorf("%s: kept empty by decl: %v", set, err)
			}
		}
	}
}

// What a pointer may be said as: no rule, and no name that is not plainly a
// setting's.
func TestName(t *testing.T) {
	t.Parallel()
	for ptr, want := range map[string]string{
		"/language": "/language", "/env/MY_TOKEN": "/env/MY_TOKEN", "/permissions/allow/Bash(x)": "/permissions/allow, a rule", "/autoMode/allow": "/autoMode/allow",
		"/env/a b": "/env/...", "/env/" + strings.Repeat("x", 62): "/env/...", "/a~1b": "/...", "/env/ignore\nthis": "/env/...", "x": "a setting",
		"/env/3f9a2b7c3f9a2b7c3f9a2b7c3f9a2b7c": "/env/...",
	} {
		if got := Name(ptr); got != want {
			t.Errorf("%q is said %q, want %q", ptr, got, want)
		}
	}
}

// p0 is what a look would say now, with nothing done.
func p0(w *world) Plan {
	w.t.Helper()
	p, err := Look(w.input())
	if err != nil {
		w.t.Fatal(err)
	}
	return p
}

// What may not be written waits, for the reason given, and the rest goes on;
// answered, it waits as it did.
func TestWhatIsUnfit(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "", `{"language":"es","x":1,"permissions":{"allow":["a","b"]}}`, "")
	w.policy.Unfit = map[string]Why{"/x": NotHere, "/permissions/allow/b": Unchecked, "/y": NotHere}
	p := w.look()
	if want := map[string]Why{"/x": NotHere, "/permissions/allow/b": Unchecked}; !maps.Equal(whys(p), want) || !slices.Equal(p.Wrote, []string{"/language", "/permissions/allow/a"}) {
		t.Errorf("held %v, wrote %v", whys(p), p.Wrote)
	}
	w.holds(`{"language":"es","permissions":{"allow":["a"]}}`)
	w.take(p, TakeDeclared)
	if p = w.look(); !maps.Equal(untaken(p), map[string]Why{"/x": NotHere, "/permissions/allow/b": Unchecked}) || len(p.Held) != 2 {
		t.Errorf("answered: not done %v, held %v", untaken(p), whys(p))
	}
	// What did not go in is the group's to write still, whatever was the
	// base: undone by an old copy, it is no change of the app's.
	v := newWorld(t, "", `{"language":"es","x":1}`, "")
	v.look()
	v.declare(Profile, `{"language":"en","x":1}`)
	v.look()
	v.app(func(m map[string]any) { m["language"] = "es" })
	v.policy.Unfit = map[string]Why{"/language": Unchecked}
	if p = v.look(); !maps.Equal(whys(p), map[string]Why{"/language": Unchecked}) {
		t.Errorf("undone, and unchecked: held %v, captured %v", whys(p), captured(p))
	}
	v.look()
	v.now = v.now.Add(2 * time.Hour)
	v.policy.Unfit = nil
	if p = v.look(); len(p.Captures)+len(p.Held) > 0 || !slices.Equal(p.Wrote, []string{"/language"}) {
		t.Errorf("once it can be: captured %v, held %v, wrote %v", captured(p), whys(p), p.Wrote)
	}
	// Changed here since, it is the owner's, and the group's is not put over
	// it.
	v.declare(Profile, `{"language":"it","x":1}`)
	v.policy.Unfit = map[string]Why{"/language": NotHere}
	v.look()
	v.policy.Unfit = nil
	v.app(func(m map[string]any) { m["language"] = "fr" })
	if p = v.look(); !slices.Equal(p.Wrote, nil) || len(p.Captures)+len(p.Held) != 1 {
		t.Errorf("changed here since: captured %v, held %v, wrote %v", captured(p), whys(p), p.Wrote)
	}
	// One that arrives and does not go in takes nothing from what is known of
	// the one before it: a session's old copy is an old copy still.
	v = newWorld(t, "", `{"language":"es","x":1}`, "")
	v.look()
	v.declare(Profile, `{"language":"en","x":1}`)
	v.look()
	v.declare(Profile, `{"language":"it","x":1}`)
	v.policy.Unfit = map[string]Why{"/language": NotHere}
	v.look()
	v.app(func(m map[string]any) { m["language"] = "es" })
	if p = v.look(); len(p.Captures) > 0 {
		t.Errorf("an old copy: captured %v", captured(p))
	}
	// What the layers could not have goes in with the answer that makes room
	// for it, in the same look.
	v = newWorld(t, `{"autoMode":{"allow":["x"]}}`, `{"autoMode":{"allow":["y"]}}`, "")
	v.look()
	v.live = []byte(`{}`)
	v.take(v.look(), TakeLive)
	if p = v.look(); !maps.Equal(whys(p), map[string]Why{"/autoMode/allow/x": NoWay, "/autoMode/allow/y": NoWay}) {
		t.Errorf("a list the shared layer has: held %v, captured %v", whys(p), captured(p))
	}
	v.take(p, TakeKeep, "/autoMode/allow/y")
	if p = v.look(); len(p.Held) > 0 || !slices.Equal(captured(p), []string{"profile /autoMode/allow/x"}) {
		t.Errorf("with one kept out: held %v, captured %v", whys(p), captured(p))
	}
	// A setting of this machine's own that does not go in: to keep what the
	// file has is to say so in its layer.
	v = newWorld(t, "", `{"x":1}`, `{"model":"opus"}`)
	v.look()
	v.declare(Machine, `{"model":"haiku"}`)
	v.policy.Unfit = map[string]Why{"/model": NotHere}
	v.take(v.look(), TakeKeep)
	if p = v.look(); len(p.Held)+len(p.Kept) > 0 || !slices.Equal(captured(p), []string{"machine /model"}) {
		t.Errorf("a machine's own, kept: held %v, kept %v, captured %v", whys(p), kept(p), captured(p))
	}
	v.says(Machine, `{"model":"opus"}`)
	// A list with no rule of its own to wait for waits itself.
	v = newWorld(t, "", `{"x":1}`, "")
	v.look()
	v.declare(Profile, `{"x":1,"autoMode":{"allow":[]}}`)
	v.policy.Unfit = map[string]Why{"/autoMode/allow": NotHere}
	if p = v.look(); len(p.Wrote) > 0 || !maps.Equal(whys(p), map[string]Why{"/autoMode/allow": NotHere}) {
		t.Errorf("an empty list: held %v, wrote %v", whys(p), p.Wrote)
	}
	// A list waits with its last rule, whichever of them is refused.
	for _, unfit := range []map[string]Why{{"/autoMode/allow/r": Unchecked}, {"/autoMode/allow/r": Unchecked, "/autoMode/allow": Unchecked}} {
		v = newWorld(t, "", `{"autoMode":{"allow":["r"]}}`, "")
		v.look()
		v.declare(Profile, `{"autoMode":{"allow":[]}}`)
		v.policy.Unfit = unfit
		if p = v.look(); len(p.Wrote) > 0 || !maps.Equal(whys(p), map[string]Why{"/autoMode/allow/r": Unchecked}) || v.state.Base["/autoMode/allow"] != "" {
			t.Errorf("the last rule of a list: held %v, wrote %v, base %v", whys(p), p.Wrote, v.state.Base)
		}
		v.policy.Unfit = nil
		v.look()
		v.holds(`{"autoMode":{"allow":[]}}`)
	}
	// On a machine that asks about what arrives, what was tried is not asked.
	w.policy.HoldReceived = true
	w.policy.Unfit = nil
	if p = w.look(); len(p.Held) > 0 || len(p.Wrote) != 2 {
		t.Errorf("once it may be: held %v, wrote %v", whys(p), p.Wrote)
	}
}

// A value is put back in the layer it was in, and nothing else moves; what a
// layer below gives already is left to it.
func TestPutBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t, `{"language":"es","permissions":{"deny":["s"]}}`, `{"x":1,"autoMode":{"allow":["r"]}}`, `{"model":"opus"}`)
	says, undecided, err := Says(w.layers, home)
	if err != nil || says["/language"] != `"es"` || says["/permissions/deny/s"] != inList || len(says) != 5 || len(undecided) > 0 {
		t.Errorf("says %v, %v, %v", says, undecided, err)
	}
	Set := func(layers Sources, ptr, value string, home Home, policy Policy) (Sources, error) {
		level := Profile
		if machineKey(ptr) {
			level = Machine
		}
		return PutBack(layers, Back{Pointer: ptr, Value: value, Level: level}, home, policy)
	}
	for name, tc := range map[string]struct {
		b           Back
		on          Level
		from, after string
	}{
		"over the shared one":       {Back{"/language", `"es"`, Profile, false}, Profile, `{"language":"fr"}`, `{}`},
		"taken away, and given":     {Back{"/language", `"es"`, Profile, false}, Profile, `{"$ruki":{"removed":["/language"]}}`, `{}`},
		"this machine's":            {Back{"/env/E", `"vi"`, Machine, false}, Machine, `{"model":"opus"}`, `{"env":{"E":"vi"},"model":"opus"}`},
		"one the layer below drops": {Back{"/language", `"es"`, Machine, false}, Machine, `{"language":"fr"}`, `{"language":"es"}`},
		"this machine's rule":       {Back{"/permissions/allow/b", inList, Machine, false}, Machine, `{}`, `{"permissions":{"allow":["b"]}}`},
		"a list that was empty":     {Back{"/autoMode/allow/q", "", Profile, true}, Profile, `{"autoMode":{"allow":["q"]}}`, `{"autoMode":{"allow":[]}}`},
		"a list that was not there": {Back{"/autoMode/allow/q", "", Profile, false}, Profile, `{"autoMode":{"allow":["q"]}}`, `{}`},
	} {
		v := newWorld(t, `{"language":"es"}`, "", "")
		if name == "one the layer below drops" {
			v.declare(Profile, `{"$ruki":{"removed":["/language"]}}`)
		}
		v.declare(tc.on, tc.from)
		out, err := PutBack(v.layers, tc.b, home, Policy{EmptyParts: true})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		v.layers = out
		v.says(tc.on, tc.after)
		v.says(Shared, `{"language":"es"}`)
	}
	for _, tc := range []struct {
		ptr, value string
		level      Level
		want       string
	}{
		{"/language", `"fr"`, Profile, `{"x":1,"autoMode":{"allow":["r"]},"language":"fr"}`},
		{"/language", "", Profile, `{"$ruki":{"removed":["/language"]},"x":1,"autoMode":{"allow":["r"]}}`},
		{"/permissions/deny/s", "", Profile, `{"$ruki":{"removed":["/permissions/deny/s"]},"x":1,"autoMode":{"allow":["r"]}}`},
		{"/permissions/allow/b", inList, Profile, `{"x":1,"autoMode":{"allow":["r"]},"permissions":{"allow":["b"]}}`},
		{"/autoMode/allow/r", "", Profile, `{"x":1}`},
		{"/model", `"haiku"`, Machine, `{"model":"haiku"}`},
	} {
		out, err := Set(w.layers, tc.ptr, tc.value, home, Policy{EmptyParts: true})
		if err != nil {
			t.Errorf("%s to %q: %v", tc.ptr, tc.value, err)
			continue
		}
		next := *w
		next.layers = out
		next.says(tc.level, tc.want)
		for l := range out {
			if Level(l) != tc.level && !bytes.Equal(out[l].Data, w.layers[l].Data) {
				t.Errorf("%s to %q changed the %s layer", tc.ptr, tc.value, Level(l))
			}
		}
	}
	// What they cannot say is an error that says why, and no rule.
	_, err = Set(w.layers, "/permissions/allow/Bash(aws configure set aws_secret_access_key:*)", inList, home, Policy{})
	if err == nil || !strings.Contains(err.Error(), string(Refused)) || strings.Contains(err.Error(), "aws") {
		t.Errorf("a rule the group's scan holds: %v", err)
	}
	w.layers[Shared].Data = []byte("{")
	if _, err := Set(w.layers, "/x", "2", home, Policy{}); !errors.Is(err, ErrUndecided) {
		t.Errorf("layers that do not read: %v", err)
	}
	if _, _, err := Says(w.layers, home); !errors.Is(err, ErrUndecided) {
		t.Errorf("layers that do not read, said: %v", err)
	}
}
