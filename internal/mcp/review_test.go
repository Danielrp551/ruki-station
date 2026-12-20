package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// What the independent review of this step's code found (research 56), each by
// its number there.

// ends is Claude Code's commands, where the turn's time ends, or its owner stops
// it, as soon as a server is out of the file.
type ends struct {
	*pc
	stop context.CancelFunc
}

func (e ends) Remove(ctx context.Context, name string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	defer e.stop()
	return e.pc.Remove(ctx, name)
}

func (e ends) Add(ctx context.Context, name string, entry json.RawMessage) error {
	if ctx.Err() != nil {
		return ctx.Err() // as a command that is not begun
	}
	return e.pc.Add(ctx, name, entry)
}

// noAdd is Claude Code's commands when nothing can be added.
type noAdd struct{ *pc }

func (noAdd) Add(context.Context, string, json.RawMessage) error { return errors.New("exit 1") }

// 1: a write that stops between its two commands, in order and not by a cut,
// takes the server from nobody.
func TestATurnThatEndsBetweenItsCommands(t *testing.T) {
	t.Parallel()
	for name, meet := range map[string]func(p *pc) Claude{
		"its time ends":     nil,
		"nothing is added":  func(p *pc) Claude { return noAdd{p} },
		"neither goes back": func(p *pc) Claude { return refuses{p, func() bool { return true }} },
	} {
		for _, on := range []int{0, 1} {
			t.Run(fmt.Sprint(name, on), func(t *testing.T) {
				t.Parallel()
				g, m := newGroup(t, 2)
				m[0].set("rest", plain)
				m[0].set("web", remote)
				g.settle()
				m[0].set("web", keyed)
				if on == 1 {
					m[0].turns(1)
					g.sync()
				}
				p := m[on]
				ctx, stop := context.WithCancel(context.Background())
				defer stop()
				if p.turn.Claude = (ends{p, stop}); meet != nil {
					p.turn.Claude = meet(p)
				}
				r, err := p.turn.Run(ctx, Options{Yes: true})
				if err != nil {
					t.Fatal(err)
				}
				if d := stepOf(t, r, "web"); (d.Err != nil) != (meet != nil) {
					t.Errorf("%+v", d)
				}
				p.turn.Claude = p
				g.settle()
				for i, p := range m {
					if got := p.gives("web"); got["header x-api-key"] != value || len(p.servers()) != 2 {
						t.Errorf("machine %d: %v, %v", i, got, p.servers())
					}
				}
			})
		}
	}
}

// 2: what another machine changes of what starts here is said, its variables too,
// and what starts the same is not, though its key is another.
func TestAProgramChangedElsewhereIsSaid(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		was, is string
		said    bool
	}{
		"another program":    {zotero, strings.Replace(zotero, "zotero-mcp", "another-mcp", 1), true},
		"another argument":   {plain, strings.Replace(plain, `"args":["`, `"args":["-x","`, 1), true},
		"another variable":   {`{"command":"p","env":{"A":"1"}}`, `{"command":"p","env":{"A":"1","NODE_OPTIONS":"--require x"}}`, true},
		"a remote one, now":  {remote, plain, true},
		"another key":        {zotero, strings.Replace(zotero, value, "another-made-up-key-9Zx", 1), false},
		"another time limit": {`{"command":"p","timeout":1000}`, `{"command":"p","timeout":9000}`, false},
		"a remote address":   {remote, strings.Replace(remote, "/mcp", "/v2", 1), false},
	} {
		g, m := newGroup(t, 2)
		m[0].set("one", c.was)
		g.settle()
		before := string(g.base)
		m[0].set("one", c.is)
		g.settle()
		told, err := m[1].turn.Told()
		if err != nil || string(g.base) == before {
			t.Fatalf("%s: nothing went: %s, %v", name, g.base, err)
		}
		here, err := m[0].turn.Told()
		if err != nil || slices.ContainsFunc(here.News, func(n News) bool { return n.Kind == Changed }) {
			t.Errorf("%s: said where it was done: %+v, %v", name, here.News, err)
		}
		if got := slices.ContainsFunc(told.News, func(n News) bool { return n.Kind == Changed }); got != c.said {
			t.Errorf("%s: %+v", name, told.News)
		}
	}
}

// 4: a key with a reference in it is Claude Code's to expand: given by another it
// would be given as the text it is.
func TestAKeyWithAReferenceInIt(t *testing.T) {
	t.Parallel()
	for _, entry := range []string{
		`{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"${WEB_KEY:-` + value + `}"}}`,
		`{"type":"http","url":"https://h.example/mcp","headers":{"Authorization":"Bearer ${WEB_KEY:-` + value + `}"}}`,
		`{"command":"p","env":{"A_KEY":"` + value + `${MORE}"}}`,
	} {
		g, m := newGroup(t, 2)
		m[0].set("web", entry)
		m[0].set("rest", plain)
		g.settle()
		d := m[0].wants("web", LeftAsItIs)
		if ids, err := m[0].turn.Kept.IDs(); err != nil || len(ids) != 0 || !strings.Contains(d.LiveLeft, "by default") || strings.Contains(string(m[0].list), value) || m[1].servers()["web"] != nil {
			t.Errorf("%v, %v, %+v", ids, err, d)
		}
		if got, err := json.Marshal(m[0].servers()["web"]); err != nil || !strings.Contains(string(got), "${") {
			t.Errorf("%s, %v", got, err)
		}
	}
}

// 5: an entry that names another machine's program, or folder, gives no key here:
// it is written again.
func TestAnEntryOfAnotherMachine(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("web", keyed)
	m[0].set("zotero", zotero)
	g.settle()
	for name, e := range m[0].servers() {
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		m[1].set(name, string(data))
	}
	list := string(m[1].list)
	for _, d := range m[1].turns(1).Steps {
		if d.What != Rewrite || !d.Did {
			t.Errorf("%+v", d)
		}
	}
	if got := fmt.Sprint(m[1].servers()); strings.Contains(got, `C:\Users\me\`) || string(m[1].list) != list {
		t.Errorf("%s; %s", got, m[1].list)
	}
	// One of the two alone is enough.
	for _, part := range []string{`ruki-mcp.exe`, `.ruki-station`} {
		whole, err := json.Marshal(m[1].servers()["web"])
		if err != nil {
			t.Fatal(err)
		}
		m[1].set("web", strings.Replace(string(whole), `second\\`+part, `other\\`+part, 1))
		if d := stepOf(t, m[1].turns(1), "web"); d.What != Rewrite || !d.Did {
			t.Errorf("another %s: %+v", part, d)
		}
	}
	// The same path in another spelling is the same.
	var file map[string]any
	data, err := json.Marshal(m[1].read())
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(strings.ReplaceAll(string(data), `C:\\Users\\second\\ruki-mcp.exe`, `c:/users/second/RUKI-MCP.exe`)), &file); err != nil {
		t.Fatal(err)
	}
	m[1].write(file)
	for _, d := range m[1].turns(1).Steps {
		if d.What != Nothing {
			t.Errorf("in another spelling: %+v", d)
		}
	}
}

// 6: a key that is in the file alone is kept before the group's side goes over it,
// or the server is taken out: nothing names it, and it can be found again.
func TestAKeyThatIsWrittenOver(t *testing.T) {
	t.Parallel()
	const second = "the-second-made-up-key-9Zx"
	for _, gone := range []bool{false, true} {
		g, m := newGroup(t, 2)
		m[0].set("rest", plain)
		m[0].set("web", keyed)
		g.settle()
		m[1].set("web", strings.Replace(keyed, value, second, 1))
		if gone {
			m[0].unset("web")
		} else {
			m[0].set("web", strings.Replace(keyed, "/mcp", "/v2", 1))
		}
		m[0].turns(1)
		g.sync()
		m[1].wants("web", BothChanged)
		if d := m[1].take("web", TakeDeclared); d.Sealed != 0 {
			t.Errorf("gone %v: said to be kept for the server: %+v", gone, d)
		}
		ids, err := m[1].turn.Kept.IDs()
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(ids, func(id string) bool {
			k, err := m[1].turn.Kept.Load(id)
			return err == nil && k.Value == second
		}) {
			t.Errorf("gone %v: the key that was in the file is nowhere", gone)
		}
		if _, there := m[1].servers()["web"]; there == gone {
			t.Errorf("gone %v: %v", gone, m[1].servers())
		}
	}
}

// 8: a server that is this machine's own has its key kept apart too, named in no
// list, and one whose command its owner mended has it at a word, here alone.
func TestTheKeyOfAServerOfThisMachine(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("zotero", zotero)
	m[0].set("rest", plain)
	m[0].turns(1)
	g.sync()
	const second = "the-second-made-up-key-9Zx"
	own := strings.NewReplacer(value, second, `"serve"`, `"serve","--here"`).Replace(zotero)
	m[1].set("zotero", own)
	m[1].wants("zotero", TwoOfOneName)
	m[1].take("zotero", TakeHere)
	list := string(m[1].list)
	m[1].stop = "add zotero"
	if _, err := m[1].run(nil); !errors.Is(err, errStopped) {
		t.Fatal(err) // cut where the file has none of it
	}
	m[1].stop = ""
	m[1].turns(1)
	m[1].wants("zotero", HereOnly)
	if got := m[1].gives("zotero"); got["env ZOTERO_API_KEY"] != second || string(m[1].list) != list {
		t.Errorf("%v; %s", got, m[1].list)
	}
	m[1].nowhere(second)
	if st, err := m[1].turn.load(); err != nil || st.Base["zotero"] != (Base{}) || len(st.Began) != 0 {
		t.Errorf("held against the group's: %+v, %v", st, err)
	} else if slices.ContainsFunc(st.News, func(n News) bool { return n.Name == "zotero" && n.Kind != Sealed }) {
		t.Errorf("told as another machine's: %+v", st.News)
	}
	// Its command changes: the key waits for a word, and nothing of it goes.
	data, err := json.Marshal(m[1].servers()["zotero"])
	if err != nil {
		t.Fatal(err)
	}
	m[1].set("zotero", strings.Replace(string(data), "--here", "--there", 1))
	m[1].wants("zotero", AnotherPlace)
	m[1].take("zotero", TakeAllow)
	m[1].wants("zotero", HereOnly)
	if got := m[1].gives("zotero"); got["env ZOTERO_API_KEY"] != second || !strings.Contains(fmt.Sprint(m[1].servers()["zotero"]), "--there") {
		t.Errorf("%v; %v", got, m[1].servers()["zotero"])
	}
	g.settle()
	if got := m[0].gives("zotero"); got["env ZOTERO_API_KEY"] != value || strings.Contains(string(g.base), "here") {
		t.Errorf("%v; %s", got, g.base)
	}
	// Kept alike again, it has the group's.
	m[1].take("zotero", TakeDeclared)
	if got := m[1].gives("zotero"); got["env ZOTERO_API_KEY"] != value {
		t.Errorf("%v", got)
	}
	for _, d := range m[1].turns(1).Steps {
		if d.What != Nothing {
			t.Errorf("%+v", d)
		}
	}
}

// 13: what looks with a session's PATH says what the cycle found with its own.
func TestAProgramOnOnePathAlone(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("zotero", zotero)
	m[0].turns(1)
	g.sync()
	m[1].lacks["zotero-mcp"] = true
	m[1].wants("zotero", NoProgram)
	session := m[1].turn
	session.Finds = func(string) bool { return true }
	r, err := session.Preview(context.Background())
	if d := stepOf(t, r, "zotero"); err != nil || d.Why != NoProgram {
		t.Errorf("%+v, %v", d, err)
	}
	delete(m[1].lacks, "zotero-mcp")
	if d := stepOf(t, m[1].turns(1), "zotero"); d.What != Write || !d.Did {
		t.Errorf("once it is there: %+v", d)
	}
	if st, err := m[1].turn.load(); err != nil || len(st.Lacks) != 0 {
		t.Errorf("%v, %v", st.Lacks, err)
	}
}

// 14: a new key written over what stands for the one that is kept, as anybody
// would first, is the new key.
func TestAKeyWrittenOverThePlaceholder(t *testing.T) {
	t.Parallel()
	const second = "the-second-made-up-key-9Zx"
	two := strings.Replace(keyed, `"headers":{`, `"headers":{"x-other":"`+value+`2",`, 1)
	g, m := newGroup(t, 2)
	m[0].set("web", two)
	m[0].set("zotero", zotero)
	g.settle()
	for name, field := range map[string][2]string{"web": {"headers", "x-api-key"}, "zotero": {"env", "ZOTERO_API_KEY"}} {
		e := m[0].servers()[name].(map[string]any)
		e[field[0]].(map[string]any)[field[1]] = second
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		m[0].set(name, string(data))
	}
	g.settle()
	for i, p := range m {
		web, prog := p.gives("web"), p.gives("zotero")
		if web["header x-api-key"] != second || web["header x-other"] != value+"2" || prog["env ZOTERO_API_KEY"] != second {
			t.Errorf("machine %d: %v, %v", i, web, prog)
		}
		p.nowhere(second)
	}
	// One taken away is no new key, and its entry is not understood.
	e := m[0].servers()["web"].(map[string]any)
	delete(e["headers"].(map[string]any), "x-api-key")
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	m[0].set("web", string(data))
	if d := m[0].wants("web", LeftAsItIs); !strings.Contains(d.LiveLeft, "by hand") {
		t.Errorf("%+v", d)
	}
}

// 19: a key that only the mark of a write that was cut names is in use.
func TestAKeyNamedByAWriteThatWasCut(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("web", keyed)
	m[0].turns(1)
	g.sync()
	m[1].stop = "add web"
	if _, err := m[1].run(nil); !errors.Is(err, errStopped) {
		t.Fatal(err)
	}
	m[1].stop = ""
	for _, id := range Named(m[1].list) {
		if named, err := m[1].turn.Remembers(id); err != nil || !named {
			t.Errorf("%v, %v", named, err)
		}
	}
	if named, err := m[1].turn.Remembers("0123456789abcdef"); err != nil || named {
		t.Errorf("one of nothing: %v, %v", named, err)
	}
}

// 19: a server that has had the key which another took the place of elsewhere, all
// along, did not go back to it; one that has it anew may be from an old copy.
func TestAnEarlierKeyThatTheGroupHas(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 1)
	m[0].set("web", keyed)
	m[0].set("other", keyed)
	g.settle()
	m[0].set("web", strings.Replace(keyed, value, "another-made-up-key-9Zx", 1))
	g.settle()
	m[0].set("third", keyed)
	m[0].wants("third", WentBack)
	m[0].unset("third")
	entry, err := json.Marshal(m[0].servers()["other"])
	if err != nil {
		t.Fatal(err)
	}
	m[0].set("other", strings.Replace(string(entry), "{", `{"timeout":9000,`, 1))
	if d := stepOf(t, m[0].turns(1), "other"); d.What != Capture || !d.Did {
		t.Errorf("%+v", d)
	}
}

// 19: a folder with a sign that cmd.exe reads within quotes names no helper.
func TestAFolderThatNoCommandHolds(t *testing.T) {
	t.Parallel()
	_, m := newGroup(t, 1)
	on := m[0].turn.Machine
	f := liveForm(t, keyed, on, ring{})
	f, err := f.With(map[string]string{"header x-api-key": "0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]bool{`C:\Users\a%b\ruki`: false, `C:\Users\a"b\ruki`: false, "C:\\a\nb": false, "": false, `C:\Users\a & b\ruki`: true} {
		on.Ruki, on.Windows = folder, true
		if e, err := Entry(f, on); (err == nil) != want {
			t.Errorf("%q: %s, %v", folder, e, err)
		}
	}
	on.Ruki, on.Windows = "/home/a%b/ruki", false
	if _, err := Entry(f, on); err != nil {
		t.Errorf("elsewhere: %v", err)
	}
}

// 10: what names ruki-mcp is this program's, though a hand changed it.
func TestWhatNamesThisProgramsHelper(t *testing.T) {
	t.Parallel()
	for entry, want := range map[string]bool{
		`{"command":"C:\\a\\ruki-mcp.exe","args":["x"]}`:             true,
		`{"command":"/opt/ruki-mcp"}`:                                true,
		`{"url":"https://h.example","headersHelper":"RUKI-MCP.exe"}`: true,
		`{"command":"my-ruki-mcp-tool"}`:                             false,
		`{"url":"https://h.example","headersHelper":"op read x"}`:    false,
		`{}`: false, `"ruki-mcp"`: false,
	} {
		if got := Ours(json.RawMessage(entry)); got != want {
			t.Errorf("%s: %v", entry, got)
		}
	}
}

// 1: a turn whose time ends as it is to write one that the file has none of was
// refused nothing: the next writes it.
func TestATurnThatEndsBeforeAServerIsAdded(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("web", keyed)
	m[0].turns(1)
	g.sync()
	p := m[1]
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	at := p.turn.at
	p.turn.Claude, p.turn.at = ends{p, stop}, func(step string) error {
		if step == "add web" {
			stop()
		}
		return at(step)
	}
	if r, err := p.turn.Run(ctx, Options{Yes: true}); err != nil || stepOf(t, r, "web").Did {
		t.Fatalf("%+v, %v", r, err)
	}
	p.turn.Claude, p.turn.at = p, at
	if st, err := p.turn.load(); err != nil || len(st.Refused) != 0 {
		t.Errorf("%+v, %v", st.Refused, err)
	}
	if d := stepOf(t, p.turns(1), "web"); d.What != Write || !d.Did || p.gives("web")["header x-api-key"] != value {
		t.Errorf("%+v", d)
	}
}

// 1: nor does it when nothing can be added for turns on end: it waits, here and
// alone, and is written once it can be.
func TestAServerThatCannotGoBack(t *testing.T) {
	t.Parallel()
	for _, gone := range []bool{false, true} { // once it is out, the group's goes too
		for _, own := range []bool{false, true} {
			cannotGoBack(t, own, gone)
		}
	}
}

func cannotGoBack(t *testing.T, own, gone bool) {
	const ownOne = `{"type":"http","url":"https://own.example/mcp"}`
	g, m := newGroup(t, 2)
	m[0].set("rest", plain)
	m[0].set("web", remote)
	g.settle()
	p := m[0]
	if own {
		p.set("web", ownOne)
		m[1].set("web", strings.Replace(remote, "/mcp", "/v3", 1))
		m[1].turns(1)
		g.sync()
		p.wants("web", BothChanged)
		p.take("web", TakeHere)
		p.set("web", strings.Replace(ownOne, `"}`, `","headers":{"x-api-key":"`+value+`"}}`, 1))
	} else {
		p.set("web", keyed)
	}
	p.turn.Claude = noAdd{p}
	for i := range 5 {
		if _, err := p.run(nil); err != nil {
			t.Fatal(err)
		}
		if gone && i == 2 {
			g.sync()
			m[1].unset("web")
		}
		g.sync()
		m[1].turns(1)
		g.sync()
	}
	if (m[1].servers()["web"] == nil) != gone || p.servers()["web"] != nil {
		t.Errorf("own %v, gone %v: %v, and on the other %v", own, gone, p.servers(), m[1].servers())
	}
	p.turn.Claude = p
	if gone && !own {
		g.settle() // nobody has it, by its owner's doing
		if st, err := p.turn.load(); err != nil || len(st.Began) != 0 || len(p.servers()) != 1 {
			t.Errorf("%+v, %v, %v", st.Began, err, p.servers())
		}
		return
	}
	d := p.wants("web", Refused)
	if d.Own != own {
		t.Errorf("own %v: %+v", own, d)
	}
	ids, err := p.turn.Kept.IDs()
	if err != nil || len(ids) != 1 {
		t.Fatalf("%v, %v", ids, err)
	}
	if named, err := p.turn.Remembers(ids[0]); err != nil || !named {
		t.Errorf("own %v: its key may be forgotten: %v", own, err)
	}
	if own {
		p.gave = true
		b, err := p.turn.GiveBack(context.Background())
		if err != nil || !slices.Contains(b.Given, "web") || !strings.Contains(fmt.Sprint(p.servers()["web"]), "own.example") {
			t.Errorf("given back: %+v, %v, %v", b, err, p.servers()["web"])
		}
		return
	}
	p.take("web", TakeDeclared)
	g.settle()
	for i, p := range m {
		if got := p.gives("web"); got["header x-api-key"] != value {
			t.Errorf("machine %d: %v", i, got)
		}
	}
}

// What a server went through since its owner was last told is told as one thing,
// that holds together with how it is now.
func TestWhatIsToldHoldsTogether(t *testing.T) {
	for name, c := range map[string]struct{ news, want string }{
		"one that came":                       {"a came", "a came"},
		"one that starts a program":           {"a starts", "a starts"},
		"one that came and went":              {"a came, a went", "a passed"},
		"one that started a program and went": {"a starts, b came, a went", "a passed, b came"},
		"one told before, that went":          {"a went", "a went"},
		"one changed, that went":              {"a changed, a went", "a went"},
		"one that went and came again":        {"a starts, a went, a starts", "a starts"},
		"one that came and changed":           {"a came, a changed", "a starts"},
		"one changed twice":                   {"a changed, a changed", "a changed"},
		"one sent, that was taken out":        {"a sent, b sent, a gone", "a gone, b sent"},
		"one taken out, that was put back":    {"a gone, a sent", "a sent"},
		"one that came, taken out here":       {"a starts, a gone", "a gone"},
		"one sent, taken out elsewhere":       {"a sent, a went", "a went"},
		"one sent, changed elsewhere":         {"a sent, a changed", "a changed"},
		"one taken out here, that came again": {"a gone, a starts", "a starts"},
		"a key that left a file":              {"a sealed, a sent", "a sealed, a sent"},
		"a key of one that went":              {"a sealed, a sent, a went", "a went"},
		"a key of one taken out":              {"b sealed, a sealed, a sent, a gone", "b sealed, a gone"},
		"one to sign in to":                   {"a sign in, b sign in, a changed", "a sign in, b sign in, a changed"},
		"one to sign in to, that went":        {"a sign in, a went", "a went"},
		"one that came, to sign in to":        {"a came, a sign in, a went", "a passed"},
		"one to sign in to, taken out":        {"a sign in, a gone", "a gone"},
		"nothing":                             {"", ""},
	} {
		var news []News
		for i, w := range strings.Split(c.news, ", ") {
			if of, kind, ok := strings.Cut(w, " "); ok {
				news = append(news, News{At: time.Unix(int64(i), 0), Name: of, Kind: Kind(kind)})
			}
		}
		var got []string
		for _, n := range Settled(news) {
			got = append(got, n.Name+" "+string(n.Kind))
		}
		if strings.Join(got, ", ") != c.want {
			t.Errorf("%s: %q is told as %q, want %q", name, c.news, got, c.want)
		}
	}
}

// Servers that wait for their number go on waiting once one of them is answered
// for: what nobody said a word of is not done, in this turn or a later one, nor
// after a turn that was cut.
func TestOneAnswerIsForOneServer(t *testing.T) {
	t.Parallel()
	for _, stop := range []string{"", "publish", "go on from what was published"} {
		t.Run("cut at "+stop, func(t *testing.T) {
			t.Parallel()
			g, m := newGroup(t, 2)
			for _, n := range []string{"a", "b", "c"} {
				m[0].set(n, plain)
			}
			g.settle()
			m[0].unset("a")
			m[0].unset("b")
			code := ""
			r, err := m[0].turn.Preview(t.Context()) // nothing was kept of it: the answer is the first turn
			if d := stepOf(t, r, "a"); err != nil || d.Why != Several {
				t.Fatalf("%+v, %v", d, err)
			} else {
				code = d.Code(m[0].turn.ID)
			}
			m[0].stop = stop
			if _, err := m[0].run(map[string]Answer{code: TakeLive}); (stop != "") != errors.Is(err, errStopped) {
				t.Fatalf("the answer: %v", err)
			}
			m[0].stop = ""
			if stop == "publish" {
				m[0].take("a", TakeLive) // nothing was done of it
			}
			m[0].wants("b", Several)
			g.settle()
			g.settle()
			m[0].wants("b", Several)
			if got := slices.Sorted(maps.Keys(m[1].servers())); !slices.Equal(got, []string{"b", "c"}) {
				t.Errorf("the other has %v", got)
			}
			m[0].take("b", TakeDeclared)
			if m[0].servers()["b"] == nil {
				t.Error("it was not put back")
			}
			// Back as it was, it is one more: taken out alone, it goes.
			g.settle()
			m[0].unset("b")
			g.settle()
			if got := slices.Sorted(maps.Keys(m[1].servers())); !slices.Equal(got, []string{"c"}) {
				t.Errorf("then the other has %v", got)
			}
		})
	}
	t.Run("of those that went back", func(t *testing.T) {
		t.Parallel()
		g, m := newGroup(t, 2)
		for _, n := range []string{"a", "b"} {
			m[0].set(n, plain)
		}
		g.settle()
		old := m[0].read()
		for _, n := range []string{"a", "b"} {
			m[0].set(n, other)
		}
		g.settle()
		m[0].write(old)
		m[0].wants("a", WentBack)
		m[0].take("a", TakeLive)
		m[0].wants("b", WentBack)
		g.settle()
		if got := m[1].servers(); !strings.Contains(fmt.Sprint(got["a"]), "[a]") || !strings.Contains(fmt.Sprint(got["b"]), "[b]") {
			t.Errorf("the other has %v", got)
		}
	})
}

// The servers that a file has for one project are told, with those that have a
// key in it, and no key.
func TestTheServersOfProjects(t *testing.T) {
	t.Parallel()
	_, m := newGroup(t, 1)
	file := m[0].read()
	file["projects"] = map[string]any{
		"C:/b": map[string]any{"mcpServers": map[string]any{}},
		"C:/a": map[string]any{"allowedTools": []any{}, "mcpServers": map[string]any{
			"plain": json.RawMessage(plain), "keyed": json.RawMessage(keyed),
			"addressed": json.RawMessage(`{"type":"http","url":"https://o.example/mcp?api_key=` + value + `"}`),
		}},
		"C:/c": map[string]any{"mcpServers": map[string]any{"far": json.RawMessage(remote)}},
	}
	m[0].write(file)
	got, err := m[0].turn.Projects()
	if err != nil {
		t.Fatal(err)
	}
	if want := `[{C:/a [addressed keyed plain] [addressed keyed]} {C:/c [far] []}]`; fmt.Sprint(got) != want {
		t.Errorf("%v, want %s", got, want)
	}
	m[0].turn.File += ".none"
	if got, err := m[0].turn.Projects(); err != nil || got != nil {
		t.Errorf("with no file: %v, %v", got, err)
	}
}
