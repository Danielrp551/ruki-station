package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/mcpkey"
)

const value = "Zk4Tq9Lw2Xc7Vb1N-made-up"

func laptop() Machine {
	return Machine{Home: aiconfig.HomeOf(`C:\Users\me`), Folder: `C:\Users\me`, Exe: `C:\Users\me\Programs\ruki station\ruki-mcp.exe`, Ruki: `C:\Users\me\.ruki-station`, Windows: true}
}

func mac() Machine {
	return Machine{Home: aiconfig.HomeOf("/Users/me"), Folder: "/Users/me", Exe: "/Users/me/bin/ruki-mcp", Ruki: "/Users/me/.ruki-station"}
}

// ring keeps keys in memory, for tests of forms alone.
type ring map[string]mcpkey.Key

func (r ring) id(k mcpkey.Key) (string, bool) {
	for _, id := range slices.Sorted(maps.Keys(r)) {
		if r[id] == k {
			return id, true
		}
	}
	return "", false
}

func (r ring) of() Ring {
	return Ring{ID: r.id, Field: func(id string) (string, bool) { k, ok := r[id]; return k.Field, ok }}
}

// keep keeps the new keys of f, as a capture does, and returns it with their ids.
func (r ring) keep(t *testing.T, f Form) Form {
	t.Helper()
	keys, err := f.NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, field := range slices.Sorted(maps.Keys(keys)) {
		ids[field] = fmt.Sprintf("%016x", len(r)+1)
		r[ids[field]] = keys[field]
	}
	out, err := f.With(ids)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func liveForm(t *testing.T, entry string, m Machine, r ring) Form {
	t.Helper()
	f, err := Live("s", json.RawMessage(entry), m, r.of())
	if err != nil {
		t.Fatalf("%s: %v", entry, err)
	}
	return f
}

// declared is the unit that the group has of shape, once it was published.
func declaredUnit(t *testing.T, shape string) string {
	t.Helper()
	data, err := decl.Normal(path, []byte(`{"s":`+shape+`}`))
	if err != nil {
		t.Fatal(err)
	}
	l, err := decl.Read(path, data)
	if err != nil {
		t.Fatal(err)
	}
	return l.Units["/s"]
}

// samples are entries as Claude Code has them, with how many keys each has.
var samples = map[string]struct {
	entry string
	keys  int
}{
	"a program":            {`{"type":"stdio","command":"uvx","args":["arxiv-mcp-server"],"env":{}}`, 0},
	"with no type":         {`{"command":"npx","args":["-y","a@^1"]}`, 0},
	"of the home":          {`{"command":"C:\\Users\\me\\.local\\bin\\serena.exe","args":["--root","C:/Users/me/dev"],"env":{"K_DIR":"C:\\Users\\me"}}`, 0},
	"with a key":           {`{"type":"stdio","command":"zotero-mcp","args":["serve"],"env":{"ZOTERO_API_KEY":"` + value + `","ZOTERO_LOCAL":"true"}}`, 1},
	"with two":             {`{"command":"p","env":{"B_TOKEN":"` + value + `2","A_KEY":"` + value + `"}}`, 2},
	"with no argument":     {`{"command":"p","args":[],"env":{"A_KEY":"` + value + `"}}`, 1},
	"with -- in it":        {`{"command":"p","args":["--","run","--home"],"env":{"A_KEY":"` + value + `"}}`, 1},
	"an address":           {`{"type":"http","url":"https://mcp.example.com/mcp?tools=a,b"}`, 0},
	"an address and a key": {`{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"` + value + `"}}`, 1},
	"and two":              {`{"type":"http","url":"https://h.example/mcp","headers":{"x-z":"1","Authorization":"Bearer ` + value + `"},"timeout":5000}`, 2},
	"a reference":          {`{"type":"http","url":"https://h.example/mcp","headers":{"Authorization":"Bearer ${TOKEN}"}}`, 0},
	"a helper of its own":  {`{"type":"http","url":"https://h.example/mcp","headersHelper":"op read x"}`, 0},
	"signs & <others>":     {`{"type":"http","url":"https://h.example/m?a=1&b=<2>","alwaysLoad":true}`, 0},
}

// What is written of a server, read again, is the server: on the machine that
// wrote it, on another, and from any folder.
func TestWhatIsWrittenIsReadAsItWas(t *testing.T) {
	t.Parallel()
	for name, c := range samples {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, a, b := ring{}, laptop(), mac()
			f := liveForm(t, c.entry, a, r)
			if len(f.Keys) != c.keys || f.Open != (c.keys > 0) || f.Wrapped || strings.Contains(f.Shape, value) {
				t.Fatalf("%+v", f)
			}
			f = r.keep(t, f)
			d, err := Declared("s", declaredUnit(t, f.Shape), a)
			if err != nil || d.Shape != f.Shape || !maps.Equal(d.Keys, f.Keys) || d.Place != f.Place {
				t.Fatalf("declared as %+v, %v; here %+v", d, err, f)
			}
			for _, m := range []Machine{a, b} {
				d, err := Declared("s", declaredUnit(t, f.Shape), m)
				if !m.Windows && strings.Contains(c.entry, "Users") {
					// Its program is a file of the other system.
					if _, ok := errors.AsType[Left](err); !ok {
						t.Errorf("a Windows path on a Mac: %+v, %v", d, err)
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				entry, err := Entry(d, m)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(entry), value) || strings.Contains(string(entry), "RUKI-HOME") {
					t.Errorf("written as %s", entry)
				}
				back, err := Live("s", entry, m, r.of())
				if err != nil || back.Shape != f.Shape || !maps.Equal(back.Keys, f.Keys) || back.Open || back.Wrapped != (c.keys > 0) || back.Place != d.Place {
					t.Errorf("read again as %+v, %v; it was %+v; written %s", back, err, f, entry)
				}
				// The place is the same one for every machine: a key comes sealed
				// with it.
				if d.Place != f.Place {
					t.Errorf("its place is %q, and was %q", d.Place, f.Place)
				}
			}
			// The same entry with the key as it is, once kept, is the same server.
			if again := liveForm(t, c.entry, a, r); again.Shape != f.Shape {
				t.Errorf("with the key in the open it is %s, not %s", again.Shape, f.Shape)
			}
		})
	}
}

func TestTheEntryOfAServerWithAKey(t *testing.T) {
	t.Parallel()
	r := ring{}
	for _, c := range []struct {
		m           Machine
		entry, want string
	}{
		{laptop(), samples["and two"].entry, `{"headers":{"Authorization":"Bearer ruki-gave-no-key","x-z":"ruki-gave-no-key"},"headersHelper":"\"C:\\Users\\me\\Programs\\ruki station\\ruki-mcp.exe\" headers --home \"C:\\Users\\me\\.ruki-station\" 0000000000000001 0000000000000002","timeout":5000,"type":"http","url":"https://h.example/mcp"}`},
		{laptop(), samples["with a key"].entry, `{"args":["run","--home","C:\\Users\\me\\.ruki-station","0000000000000003","--","zotero-mcp","serve"],"command":"C:\\Users\\me\\Programs\\ruki station\\ruki-mcp.exe","env":{"ZOTERO_API_KEY":"ruki-gave-no-key","ZOTERO_LOCAL":"true"},"type":"stdio"}`},
		{mac(), samples["an address and a key"].entry, `{"headers":{"x-api-key":"ruki-gave-no-key"},"headersHelper":"'/Users/me/bin/ruki-mcp' headers --home '/Users/me/.ruki-station' 0000000000000004","type":"http","url":"https://h.example/mcp"}`},
	} {
		f := r.keep(t, liveForm(t, c.entry, c.m, r))
		if got, err := Entry(f, c.m); err != nil || string(got) != c.want {
			t.Errorf("%s, %v\nwant %s", got, err, c.want)
		}
	}
	// The ids are named in the order of the fields, whichever they are.
	f := liveForm(t, samples["and two"].entry, laptop(), ring{})
	f, err := f.With(map[string]string{"header Authorization": "0000000000000009", "header x-z": "0000000000000008"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Entry(f, laptop()); err != nil || !strings.Contains(string(got), ` 0000000000000009 0000000000000008"`) {
		t.Errorf("%s, %v", got, err)
	}
}

// What says the same is the same server: its type when it starts a program, and
// what is empty, need not be written.
func TestOneServerWrittenInTwoWays(t *testing.T) {
	t.Parallel()
	for a, b := range map[string]string{
		`{"command":"p","args":["x"]}`: `{"args":["x"],"env":{},"type":"stdio","command":"p"}`,
		`{"command":"p","args":[]}`:    `{"type":"stdio","command":"p"}`,
	} {
		if x, y := liveForm(t, a, laptop(), ring{}), liveForm(t, b, laptop(), ring{}); x.Shape != y.Shape {
			t.Errorf("%s\n%s", x.Shape, y.Shape)
		}
	}
}

func TestWhatIsLeftAsItIs(t *testing.T) {
	t.Parallel()
	wrapped := `{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"ruki-gave-no-key"},"headersHelper":"\"C:\\x\\ruki-mcp.exe\" headers --home \"C:\\r\" 0000000000000001"}`
	for name, c := range map[string]struct{ server, entry, why string }{
		"a key in its address":        {"s", `{"type":"http","url":"https://h.example/mcp?api_key=` + value + `"}`, "in its address"},
		"a password in its address":   {"s", `{"type":"http","url":"https://u:` + value + `@h.example/mcp"}`, "in its address"},
		"a key in an argument":        {"s", `{"command":"p","args":["--api-key","` + value + `"]}`, "in its command"},
		"a reference and a key":       {"s", `{"command":"p","args":["${DIR}"],"env":{"A_KEY":"` + value + `"}}`, "${...} in its command"},
		"an address's and a key":      {"s", `{"type":"http","url":"https://${HOST}/mcp","headers":{"x-api-key":"` + value + `"}}`, "${...} in its address"},
		"a helper and a key":          {"s", `{"type":"http","url":"https://h.example/mcp","headersHelper":"op read","headers":{"x-api-key":"` + value + `"}}`, "command of its own"},
		"a client of its own":         {"s", `{"type":"http","url":"https://h.example/mcp","oauth":{"clientId":"c"}}`, "client given beforehand"},
		"no type for an address":      {"s", `{"url":"https://h.example/mcp"}`, "what kind"},
		"both":                        {"s", `{"type":"http","url":"https://h.example/mcp","command":"p"}`, "neither"},
		"neither":                     {"s", `{"type":"stdio"}`, "neither"},
		"no object":                   {"s", `["p"]`, "no object"},
		"null":                        {"s", `null`, "no object"},
		"a name that is none":         {"a b", `{"command":"p"}`, "no server of that name"},
		"a name that is kept":         {"workspace", `{"command":"p"}`, "no server of that name"},
		"the home's own token":        {"s", `{"command":"Z:\\RUKI-HOME\\p"}`, "stands for the home"},
		"a key of two lines":          {"s", `{"command":"p","env":{"A_KEY":"` + value + `\nx"}}`, "none that can be kept"},
		"one id more":                 {"s", strings.Replace(wrapped, "0000000000000001", "0000000000000001 0000000000000002", 1), "changed by hand"},
		"one key more":                {"s", strings.Replace(wrapped, `"headers":{`, `"headers":{"b":"ruki-gave-no-key",`, 1), "changed by hand"},
		"no helper":                   {"s", `{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"ruki-gave-no-key"}}`, "changed by hand"},
		"another helper's words":      {"s", strings.Replace(wrapped, "headers --home", "headers --verbose --home", 1), "changed by hand"},
		"a program with no end":       {"s", `{"command":"/b/ruki-mcp","args":["run","--home","/r","0000000000000001","p"],"env":{"A_KEY":"ruki-gave-no-key"}}`, "changed by hand"},
		"a program with nothing":      {"s", `{"command":"/b/ruki-mcp","args":["run","--home","/r","0000000000000001","--"],"env":{"A_KEY":"ruki-gave-no-key"}}`, "changed by hand"},
		"a program's id that is none": {"s", `{"command":"/b/ruki-mcp","args":["run","--home","/r","x","--","p"],"env":{"A_KEY":"ruki-gave-no-key"}}`, "changed by hand"},
		"arguments that are no list":  {"s", `{"command":"p","args":"a","env":{"A_KEY":"` + value + `"}}`, "no list"},
		"an argument that is no text": {"s", `{"command":"p","args":[1],"env":{"A_KEY":"` + value + `"}}`, "no text"},
		"told another thing":          {"s", `{"command":"/b/ruki-mcp","args":["go","--home","/r","0000000000000001","--","p"],"env":{"A_KEY":"ruki-gave-no-key"}}`, "changed by hand"},
		"told no folder":              {"s", `{"command":"/b/ruki-mcp","args":["run","--house","/r","0000000000000001","--","p"],"env":{"A_KEY":"ruki-gave-no-key"}}`, "changed by hand"},
		"a key where none is given":   {"s", `{"command":"p","note":{"a":"Authorization: Bearer ` + value + value + `"}}`, "none can be taken out"},
	} {
		f, err := Live(c.server, json.RawMessage(c.entry), laptop(), ring{}.of())
		var l Left
		if !errors.As(err, &l) || !strings.Contains(l.Why, c.why) || strings.Contains(l.Why, value) {
			t.Errorf("%s: %+v, %v", name, f, err)
		}
	}
}

// What a declaration may have that is not for this machine to write.
func TestWhatIsDeclaredAndNotWritten(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ unit, why string }{
		"a key in the open":        {`{"headers":{"x-api-key":"` + value + `"},"type":"http","url":"https://h.example/mcp"}`, "in the open"},
		"a key in its address":     {`{"type":"http","url":"https://h.example/mcp?api_key=` + value + `"}`, "in the open"},
		"another machine's form":   {`{"args":["run","--home","/r","0000000000000001","--","p"],"command":"/b/ruki-mcp","env":{"A_KEY":"ruki-gave-no-key"}}`, "own form"},
		"a later release's key":    {`{"command":"p","env":{"A_KEY":{"$ruki":{"secret":"0000000000000001","more":1}}}}`, "does not know"},
		"a key with no id":         {`{"command":"p","env":{"A_KEY":{"$ruki":{"secret":"?"}}}}`, "does not know"},
		"a name in another's form": {`{"command":"p","env":{"A_KEY":{"$ruki":{"vault":"x"}}}}`, "does not know"},
	} {
		f, err := Declared("s", c.unit, laptop())
		var l Left
		if !errors.As(err, &l) || !strings.Contains(l.Why, c.why) || strings.Contains(l.Why, value) {
			t.Errorf("%s: %+v, %v", name, f, err)
		}
	}
}

// What an earlier release declared says that there is a key and not which: it
// is the one that is here.
func TestWhatAnEarlierReleaseDeclared(t *testing.T) {
	t.Parallel()
	for entry, unit := range map[string]string{
		samples["an address and a key"].entry: `{"headers":{"x-api-key":"${RUKI_MCP_S_X_API_KEY}"},"type":"http","url":"https://h.example/mcp"}`,
		samples["with a key"].entry:           `{"args":["serve"],"command":"zotero-mcp","env":{"ZOTERO_API_KEY":"${RUKI_MCP_S_ZOTERO_API_KEY}","ZOTERO_LOCAL":"true"},"type":"stdio"}`,
	} {
		r := ring{}
		here := liveForm(t, entry, laptop(), r)
		d, err := Declared("s", unit, laptop())
		if err != nil || !d.Has(Old) || len(d.IDs()) != 0 {
			t.Fatalf("%+v, %v", d, err)
		}
		if _, err := Entry(d, laptop()); err == nil {
			t.Error("written with a key that nobody named")
		}
		for _, f := range []Form{here, r.keep(t, here)} {
			m, err := d.Meeting(f)
			if err != nil || m.Shape != f.Shape || !maps.Equal(m.Keys, f.Keys) {
				t.Errorf("held against %s it is %s, %v", f.Shape, m.Shape, err)
			}
		}
		if m, err := d.Meeting(Form{}); err != nil || m.Shape != d.Shape {
			t.Errorf("with nothing here it is %s, %v", m.Shape, err)
		}
	}
}

// Nothing of a form says a key's value.
func TestAFormSaysNoValue(t *testing.T) {
	t.Parallel()
	f := liveForm(t, samples["with two"].entry, laptop(), ring{})
	s := Step{Look: Look{Name: "s", Live: &f}, What: Wait, Why: BothChanged}
	for _, x := range []any{f, &f, s, []Step{s}} {
		for _, v := range []string{"%v", "%+v", "%#v", "%s"} {
			if text := fmt.Sprintf(v, x); strings.Contains(text, value) {
				t.Errorf("%s of %T says it", v, x)
			}
		}
		if data, err := json.Marshal(x); err != nil || strings.Contains(string(data), value) {
			t.Errorf("as JSON %T says it, or %v", x, err)
		}
	}
}

// Ids are given to the fields that have a key, and to no other.
func TestIDsForFieldsThatHaveNone(t *testing.T) {
	t.Parallel()
	f := liveForm(t, samples["with a key"].entry, laptop(), ring{})
	got, err := f.With(map[string]string{"env ZOTERO_LOCAL": "0000000000000001", "env ELSE": "0000000000000002"})
	if err != nil || got.Shape != f.Shape || !maps.Equal(got.Keys, f.Keys) {
		t.Errorf("%+v, %v", got, err)
	}
}
