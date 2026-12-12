package decl

import (
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// compact is data on one line, as a test writes it.
func compact(t *testing.T, data []byte) string {
	t.Helper()
	x, err := decode(data)
	if err != nil {
		t.Fatalf("%s does not read: %v", data, err)
	}
	out, err := json.Marshal(x)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// A layer read says its units, the ones in conflict apart, its sets, and
// what it takes away from the layers below, a removal that names nothing
// apart too.
func TestALayerIsReadTakenApart(t *testing.T) {
	t.Parallel()
	l, err := Read(layer, []byte(`{
		"model": "opus", "permissions": {"allow": ["b", "a", "a"], "deny": [], "defaultMode": "plan"},
		"autoMode": {"allow": [], "hard_deny": ["x/~y"], "classifyAllShell": true},
		"env": {"A/B": "1"}, "hooks": {"Stop": [{"hooks": [{"type": "command", "command": "a.exe", "args": []}]}]},
		"$ruki": {
			"conflicts": {"/env/C": {"generation": 2, "values": [{"value": "1"}, {"absent": true}]}},
			"generations": {"/language": 3, "/model": 1},
			"removed": ["/env/D", "/permissions/deny/Bash(rm ~1tmp~1x)", "/permissions/deny/", "/hooks/Stop",
				"/permissions/deny", "/permissions", "/a/b/c/d", "/autoMode/allow/y"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := Layer{
		Units: map[string]string{"/model": `"opus"`, "/permissions/defaultMode": `"plan"`, "/autoMode/classifyAllShell": "true",
			"/env/A~1B": `"1"`, "/hooks/Stop": `[{"hooks":[{"args":[],"command":"a.exe","type":"command"}]}]`},
		Undecided:       map[string]bool{"/env/C": true},
		Sets:            map[string][]string{"/permissions/allow": {"a", "b"}, "/autoMode/allow": nil, "/autoMode/hard_deny": {"x/~y"}},
		RemovedUnits:    map[string]bool{"/env/D": true, "/hooks/Stop": true},
		RemovedElements: map[string][]string{"/permissions/deny": {"", "Bash(rm /tmp/x)"}, "/autoMode/allow": {"y"}},
		RemovedUnknown:  []string{"/a/b/c/d", "/permissions", "/permissions/deny"},
	}
	if !reflect.DeepEqual(l, want) {
		t.Errorf("read\n%+v\nwant\n%+v", l, want)
	}
	if l, err := Read(layer, nil); err != nil || len(l.Units)+len(l.Sets)+len(l.RemovedUnits) != 0 || l.Units == nil {
		t.Errorf("an absent file read: %+v, %v", l, err)
	}
	if l, err := Read("machines/0a1b/work/local.json", []byte(`{"$ruki": {"removed": ["/model"]}}`)); err != nil || !l.RemovedUnits["/model"] {
		t.Errorf("a machine's local layer, over the profile's: %+v, %v", l, err)
	}
	if _, err := Read(layer, []byte(`{"env": 1}`)); !errors.Is(err, ErrShape) {
		t.Errorf("what is no layer read: %v", err)
	}
	// The lowest layers, and a file that is no layer, take nothing away.
	for _, p := range []string{"shared/settings.json", "profiles/work/local.json", "profiles/work/mcp.json", "profiles/work/profile.json"} {
		l, err := Read(p, []byte(`{"$ruki": {"removed": ["/model"]}}`))
		if err != nil || len(l.RemovedUnits) != 0 || !slices.Equal(l.RemovedUnknown, []string{"/model"}) {
			t.Errorf("%s: %+v, %v", p, l, err)
		}
	}
}

// A pointer written from tokens reads back as them, whatever they hold.
func TestPointersOfTokens(t *testing.T) {
	t.Parallel()
	for _, parts := range [][]string{{"model"}, {"env", "a/b~c"}, {"permissions", "deny", "Bash(rm ~1/x)"}, {"permissions", "deny", ""}} {
		ptr := Pointer(parts...)
		if got, err := Tokens(ptr); err != nil || !slices.Equal(got, parts) {
			t.Errorf("%q: %v, %v", ptr, got, err)
		}
	}
	if _, err := Tokens("/a~2"); err == nil {
		t.Error("a pointer this program would not write was read")
	}
}

// A value given from elsewhere compares as the file's own does.
func TestAValueIsCanonicalAsItsUnit(t *testing.T) {
	t.Parallel()
	for _, tc := range [][3]string{
		{"/hooks/Stop", `[ {"matcher": "a<b", "hooks": [ {"command":"x", "args": []} ]} ]`, `[{"hooks":[{"args":[],"command":"x"}],"matcher":"a<b"}]`},
		{"/hooks/Stop", `[ ]`, ""},
		{"/other", `[ ]`, "[]"},
	} {
		if got, err := Canonical(tc[0], []byte(tc[1])); err != nil || got != tc[2] {
			t.Errorf("%s %s: %s, %v", tc[0], tc[1], got, err)
		}
	}
	if _, err := Canonical("/x", []byte(`{`)); err == nil {
		t.Error("what does not read was given a form")
	}
}

// The edits of a set and of a removal, each from one normal form to another.
func TestLayerEdits(t *testing.T) {
	t.Parallel()
	const allow, auto = "/permissions/allow", "/autoMode/allow"
	type op func([]byte) ([]byte, error)
	add := func(set, e string) op {
		return func(d []byte) ([]byte, error) { return AddElement(layer, d, set, e) }
	}
	remove := func(set, e string) op {
		return func(d []byte) ([]byte, error) { return RemoveElement(layer, d, set, e) }
	}
	for name, tc := range map[string]struct {
		in   string
		op   op
		want string
	}{
		"an element added to no file":      {"", add(allow, "b"), `{"permissions":{"allow":["b"]}}`},
		"one added in order":               {`{"permissions":{"allow":["c"]}}`, add(allow, "b"), `{"permissions":{"allow":["b","c"]}}`},
		"one there already":                {`{"permissions":{"allow":["b"]}}`, add(allow, "b"), `{"permissions":{"allow":["b"]}}`},
		"one taken out":                    {`{"permissions":{"allow":["b","c"]}}`, remove(allow, "b"), `{"permissions":{"allow":["c"]}}`},
		"one not there":                    {`{"permissions":{"allow":["b"]}}`, remove(allow, "x"), `{"permissions":{"allow":["b"]}}`},
		"the last one of a list of rules":  {`{"permissions":{"allow":["b"]}}`, remove(allow, "b"), `{}`},
		"the last one of autoMode's":       {`{"autoMode":{"allow":["b"]}}`, remove(auto, "b"), `{"autoMode":{"allow":[]}}`},
		"one of a list autoMode lacks":     {`{}`, remove(auto, "b"), `{}`},
		"a list of autoMode's taken whole": {`{"autoMode":{"allow":["b"],"soft_deny":["c"]}}`, func(d []byte) ([]byte, error) { return DropSet(layer, d, auto) }, `{"autoMode":{"soft_deny":["c"]}}`},
		"a list of autoMode's made empty":  {`{}`, func(d []byte) ([]byte, error) { return DeclareSet(layer, d, auto) }, `{"autoMode":{"allow":[]}}`},
		"one declared that has elements":   {`{"autoMode":{"allow":["b"]}}`, func(d []byte) ([]byte, error) { return DeclareSet(layer, d, auto) }, `{"autoMode":{"allow":["b"]}}`},
		"a setting taken from below":       {`{}`, func(d []byte) ([]byte, error) { return AddRemoval(layer, d, "/model") }, `{"$ruki":{"removed":["/model"]}}`},
		"a map's entry taken from below":   {`{"env":{"A":"1"}}`, func(d []byte) ([]byte, error) { return AddRemoval(layer, d, "/env/A") }, `{"$ruki":{"removed":["/env/A"]},"env":{"A":"1"}}`},
		"a rule taken from below": {`{}`, func(d []byte) ([]byte, error) {
			return AddRemoval(layer, d, Pointer("permissions", "deny", "Read(/x)"))
		}, `{"$ruki":{"removed":["/permissions/deny/Read(~1x)"]}}`},
		"a removal taken away":              {`{"$ruki":{"removed":["/env/A","/model"]}}`, func(d []byte) ([]byte, error) { return DropRemoval(layer, d, "/model") }, `{"$ruki":{"removed":["/env/A"]}}`},
		"a removal that names nothing gone": {`{"$ruki":{"removed":["/permissions"]}}`, func(d []byte) ([]byte, error) { return DropRemoval(layer, d, "/permissions") }, `{}`},
		"one not there taken away":          {`{"model":"x"}`, func(d []byte) ([]byte, error) { return DropRemoval(layer, d, "/model") }, `{"model":"x"}`},
	} {
		in := []byte(tc.in)
		if tc.in == "" {
			in = nil
		}
		got, err := tc.op(in)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if compact(t, got) != tc.want || !IsNormal(layer, got) {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
}

// What names no set, or nothing a layer below gives, is refused, and the
// file is not read for another.
func TestLayerEditsRefuse(t *testing.T) {
	t.Parallel()
	for name, f := range map[string]func() ([]byte, error){
		"an element of a setting":       func() ([]byte, error) { return AddElement(layer, nil, "/model", "x") },
		"an element of a map":           func() ([]byte, error) { return AddElement(layer, nil, "/env", "x") },
		"an element of a rule":          func() ([]byte, error) { return RemoveElement(layer, nil, "/permissions/allow/x", "x") },
		"an element, the pointer wrong": func() ([]byte, error) { return AddElement(layer, nil, "permissions/allow", "x") },
		"a list of rules declared":      func() ([]byte, error) { return DeclareSet(layer, nil, "/permissions/allow") },
		"a profile's shared declared":   func() ([]byte, error) { return DeclareSet("profiles/work/profile.json", nil, "/shared") },
		"a setting dropped as a set":    func() ([]byte, error) { return DropSet(layer, nil, "/model") },
		"a whole list removed":          func() ([]byte, error) { return AddRemoval(layer, nil, "/permissions/allow") },
		"a whole map removed":           func() ([]byte, error) { return AddRemoval(layer, nil, "/env") },
		"the reserved member removed":   func() ([]byte, error) { return AddRemoval(layer, nil, "/$ruki") },
		"a pointer escaped wrong":       func() ([]byte, error) { return AddRemoval(layer, nil, "/env/a~2") },
		"a removal in the lowest layer": func() ([]byte, error) { return AddRemoval("shared/settings.json", nil, "/model") },
		"a removal in a local layer":    func() ([]byte, error) { return AddRemoval("profiles/work/local.json", nil, "/model") },
		"a rule that is no text":        func() ([]byte, error) { return AddElement(layer, nil, "/permissions/allow", "a\xff") },
		"a removal that is no text":     func() ([]byte, error) { return AddRemoval(layer, nil, "/permissions/allow/a\xff") },
		"a removal in no layer":         func() ([]byte, error) { return AddRemoval("profiles/work/profile.json", nil, "/folder") },
		"an edit of no declaration":     func() ([]byte, error) { return AddElement(layer, []byte(`{"env":1}`), "/permissions/allow", "x") },
		"a removal in no declaration":   func() ([]byte, error) { return AddRemoval(layer, []byte(`{"env":1}`), "/model") },
		"a removal dropped from none":   func() ([]byte, error) { return DropRemoval(layer, []byte(`{"env":1}`), "/model") },
	} {
		if out, err := f(); err == nil || out != nil {
			t.Errorf("%s: %s", name, out)
		}
	}
}

// A removal a person writes names what it removes; one the group holds
// already is left, whatever it names, as every release takes it.
func TestAPersonsRemovalNamesSomething(t *testing.T) {
	t.Parallel()
	const bad = `{"$ruki":{"removed":["/permissions/deny/0/x"]}}`
	if _, err := Edited(layer, []byte(`{}`), []byte(bad)); !errors.Is(err, ErrShape) || !strings.Contains(err.Error(), "/permissions/deny/0/x") {
		t.Errorf("a removal of nothing: %v", err)
	}
	if _, err := Edited("shared/settings.json", nil, []byte(`{"$ruki":{"removed":["/model"]}}`)); !errors.Is(err, ErrShape) {
		t.Errorf("a removal in the lowest layer: %v", err)
	}
	for name, tc := range map[string][2]string{
		"one the group holds":        {bad, `{"$ruki":{"removed":["/permissions/deny/0/x"]},"model":"x"}`},
		"a good one beside it":       {bad, `{"$ruki":{"removed":["/env/A","/permissions/deny/0/x"]}}`},
		"a rule's":                   {`{}`, `{"$ruki":{"removed":["/permissions/deny/Read(~1x)"]}}`},
		"one taken away by a person": {bad, `{}`},
	} {
		got, err := Edited(layer, []byte(tc[0]), []byte(tc[1]))
		if err != nil || compact(t, got) != tc[1] {
			t.Errorf("%s: %s, %v", name, got, err)
		}
	}
}

// A settings layer keeps a setting's value as it was written, its empty
// parts too, agreed or in conflict: one can say what its absence does not. A
// set, a map and an event with nothing in them are nothing, but autoMode's
// lists; and no other file keeps anything empty.
func TestEmptyPartsThatSaySomething(t *testing.T) {
	t.Parallel()
	const exec = `[{"hooks":[{"args":[],"command":"a.exe","type":"command"}],"matcher":"Bash"}]`
	const shell = `[{"hooks":[{"command":"a.exe","type":"command"}],"matcher":"Bash"}]`
	for name, tc := range map[string]struct{ path, in, want string }{
		"a handler's args":         {layer, `{"hooks":{"Stop":` + exec + `}}`, `{"hooks":{"Stop":` + exec + `}}`},
		"a setting that is a list": {layer, `{"allowedMcpServers":[],"attribution":{}}`, `{"allowedMcpServers":[],"attribution":{}}`},
		"one inside a setting":     {layer, `{"sandbox":{"network":{"tlsTerminate":{},"allowedDomains":[]}}}`, `{"sandbox":{"network":{"allowedDomains":[],"tlsTerminate":{}}}}`},
		"a map's entry":            {layer, `{"modelSettings":{"opus":{}}}`, `{"modelSettings":{"opus":{}}}`},
		"autoMode's lists":         {layer, `{"autoMode":{"allow":[],"environment":["x"]}}`, `{"autoMode":{"allow":[],"environment":["x"]}}`},
		"an event with no group":   {layer, `{"hooks":{"Stop":[]}}`, `{}`},
		"a map with no entry":      {layer, `{"env":{},"enabledPlugins":{}}`, `{}`},
		"a list of rules":          {layer, `{"permissions":{"allow":[]}}`, `{}`},
		"no file but a layer":      {"profiles/work/mcp.json", `{"hooks":{"Stop":` + exec + `},"autoMode":{"allow":[]}}`, `{"hooks":{"Stop":` + shell + `}}`},
		"a machine's loop":         {"machines/0a1b/apply.json", `{"loop":[],"holdReceived":false}`, `{"holdReceived":false}`},
		"a conflict's values": {layer,
			`{"$ruki":{"conflicts":{"/hooks/Stop":{"generation":1,"values":[{"value":` + exec + `},{"value":` + shell + `}]},"/x":{"generation":0,"values":[{"absent":true},{"value":[]}]}}}}`,
			`{"$ruki":{"conflicts":{"/hooks/Stop":{"generation":1,"values":[{"value":` + exec + `},{"value":` + shell + `}]},"/x":{"generation":0,"values":[{"absent":true},{"value":[]}]}}}}`},
	} {
		got, err := Normal(tc.path, []byte(tc.in))
		if err != nil || compact(t, got) != tc.want || !IsNormal(tc.path, got) {
			t.Errorf("%s: %s, %v; want %s", name, got, err, tc.want)
		}
	}
	// Taken from a conflict, or set, the value keeps it.
	conflict := []byte(`{"$ruki":{"conflicts":{"/hooks/Stop":{"generation":1,"values":[{"value":` + exec + `},{"value":` + shell + `}]}}}}`)
	want := `{"$ruki":{"generations":{"/hooks/Stop":2}},"hooks":{"Stop":` + exec + `}}`
	if got, err := Resolve(layer, conflict, "/hooks/Stop", digestOf(t, conflict, exec)); err != nil || compact(t, got) != want {
		t.Errorf("resolved: %s, %v", got, err)
	}
	if got, err := Set(layer, conflict, "/hooks/Stop", json.RawMessage(exec)); err != nil || compact(t, got) != want {
		t.Errorf("set: %s, %v", got, err)
	}
	if got, err := Set(layer, conflict, "/hooks/Stop", json.RawMessage(`[]`)); err != nil || compact(t, got) != `{"$ruki":{"generations":{"/hooks/Stop":2}}}` {
		t.Errorf("set to no hooks: %s, %v", got, err)
	}
}

// One list, every state it can have: folded in any order and grouping it is
// one, an empty one is kept only where a side wrote it, and files that hold
// no empty one never make one, or two releases would make two merges of them.
func TestAnEmptyListMergesInEveryOrder(t *testing.T) {
	t.Parallel()
	states := []string{`{}`, `{"autoMode":{"allow":[]}}`, `{"autoMode":{"allow":["a"]}}`, `{"autoMode":{"allow":["b"]}}`,
		`{"autoMode":{"allow":["a","b"]}}`}
	const empty = 1
	wrote := 0
	for base := range states {
		for a := range states {
			for b := range states {
				for c := range states {
					got := folds(t, []byte(states[base]), [][]byte{[]byte(states[a]), []byte(states[b]), []byte(states[c])})
					if len(got) != 1 {
						t.Fatalf("base %s, sides %s %s %s: %d results", states[base], states[a], states[b], states[c], len(got))
					}
					kept := strings.Contains(slices.Collect(maps.Keys(got))[0], "[]")
					if kept {
						wrote++
					}
					if kept && a != empty && b != empty && c != empty {
						t.Errorf("base %s, sides %s %s %s: an empty list nobody wrote", states[base], states[a], states[b], states[c])
					}
				}
			}
		}
	}
	if wrote == 0 {
		t.Error("no empty list was ever kept")
	}
	// One machine empties the list, the other leaves it: it is empty. One
	// takes it away while the other leaves it empty: it goes.
	for name, tc := range map[string][4]string{
		"emptied on one machine": {states[2], states[1], states[2], states[1]},
		"taken away on one":      {states[1], states[0], states[1], states[0]},
		"emptied, and added to":  {states[2], states[1], states[4], states[3]},
	} {
		got, err := Merge(layer, []byte(tc[0]), []byte(tc[1]), []byte(tc[2]))
		if err != nil || compact(t, got) != tc[3] {
			t.Errorf("%s: %s, %v; want %s", name, got, err, tc[3])
		}
	}
}

// A machine's apply settings: loop is a set, merged by element, every other
// member a setting.
func TestAMachinesApplySettings(t *testing.T) {
	t.Parallel()
	const p = "machines/0a1b/apply.json"
	n, err := Normal(p, []byte(`{"loop":["work","test","test"],"holdReceived":true}`))
	if err != nil || compact(t, n) != `{"holdReceived":true,"loop":["test","work"]}` {
		t.Errorf("normal: %s, %v", n, err)
	}
	got, err := Merge(p, []byte(`{"loop":["a","b"]}`), []byte(`{"loop":["a","b","c"]}`), []byte(`{"loop":["b"],"holdWidening":true}`))
	if err != nil || compact(t, got) != `{"holdWidening":true,"loop":["b","c"]}` {
		t.Errorf("merged: %s, %v", got, err)
	}
	if got, err = AddElement(p, n, "/loop", "mini"); err != nil || compact(t, got) != `{"holdReceived":true,"loop":["mini","test","work"]}` {
		t.Errorf("a profile added: %s, %v", got, err)
	}
	if got, err = AddElement(p, n, "/keeps", "empty-parts"); err != nil || compact(t, got) != `{"holdReceived":true,"keeps":["empty-parts"],"loop":["test","work"]}` {
		t.Errorf("what it keeps: %s, %v", got, err)
	}
	if _, err := Set(p, n, "/loop", json.RawMessage(`["x"]`)); err == nil {
		t.Error("the loop was set as a setting")
	}
	if _, err := Normal(p, []byte(`{"loop":"work"}`)); !errors.Is(err, ErrShape) {
		t.Errorf("a loop that is no list: %v", err)
	}
}

// Several edits made at once are the same as one after another.
func TestAnEditorMakesEveryEdit(t *testing.T) {
	t.Parallel()
	const in = `{"$ruki":{"conflicts":{"/env/A":{"generation":4,"values":[{"value":"1"},{"value":"2"}]}},"removed":["/x"]},"autoMode":{"deny":1},"model":"a","permissions":{"allow":["a","b"]}}`
	e, err := Open(layer, []byte(in))
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{e.Set("/model", nil), e.Set("/env/A", json.RawMessage(`"3"`)), e.AddElement("/permissions/allow", "c"), e.RemoveElement("/permissions/allow", "a"),
		e.AddElement("/permissions/deny", "d"), e.DropSet("/permissions/deny"), e.DeclareSet("/autoMode/allow"), e.AddRemoval("/language")} {
		if err != nil {
			t.Error(err)
		}
	}
	e.DropRemoval("/x")
	for name, err := range map[string]error{"a set of nothing": e.AddElement("/model", "x"), "a removal of nothing": e.AddRemoval("/permissions"), "a unit of nothing": e.Set("/permissions", nil)} {
		if err == nil {
			t.Error(name)
		}
	}
	got, err := e.Bytes()
	const want = `{"$ruki":{"generations":{"/env/A":5},"removed":["/language"]},"autoMode":{"allow":[],"deny":1},"env":{"A":"3"},"permissions":{"allow":["b","c"]}}`
	if err != nil || compact(t, got) != want || !IsNormal(layer, got) {
		t.Errorf("%s, %v\nwant %s", got, err, want)
	}
	if _, err := Open(layer, []byte(`{`)); !errors.Is(err, ErrShape) {
		t.Errorf("what is no declaration was opened: %v", err)
	}
}
