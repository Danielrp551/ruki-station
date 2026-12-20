package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/mcpkey"
)

// group is the config group's list of one profile, as each machine has it, and
// the keys that travel with it.
type group struct {
	t    testing.TB
	base []byte // what both had last
	pcs  []*pc
}

// pc is a machine with one profile.
type pc struct {
	t      testing.TB
	g      *group
	dir    string
	list   []byte
	turn   Turn
	clock  time.Time
	lacks  map[string]bool // programs that are not there
	old    bool            // its Claude Code does not know "alwaysLoad"
	refuse map[string]bool // servers its Claude Code does not take
	calls  []string
	stop   string // the step a turn stops at, "" for none
	gave   bool   // the servers are being given back, with their keys
}

const rel = "profiles/work/mcp.json"

func newGroup(t testing.TB, n int) (*group, []*pc) {
	g := &group{t: t, base: []byte("{}\n")}
	for i := range n {
		p := &pc{t: t, g: g, dir: t.TempDir(), list: g.base, clock: time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC), lacks: map[string]bool{}, refuse: map[string]bool{}}
		home := []string{`C:\Users\me`, `C:\Users\second`, `D:\homes\third`}[i]
		p.turn = Turn{ID: "work", File: filepath.Join(p.dir, ".claude.json"), Dir: filepath.Join(p.dir, "applied", "work"), Kept: mcpkey.KeptIn(p.dir),
			Machine: Machine{Home: aiconfig.HomeOf(home), Folder: home, Exe: home + `\ruki-mcp.exe`, Ruki: home + `\.ruki-station`, Windows: true},
			Claude:  p, Now: func() time.Time { return p.clock }, Finds: func(program string) bool { return !p.lacks[program] },
			Declared: func(context.Context) ([]byte, error) { return p.list, nil },
			Edit: func(_ context.Context, edit func([]byte) ([]byte, error)) error {
				out, err := edit(p.list)
				if err == nil {
					p.list = out
				}
				return err
			},
			at: func(step string) error {
				if p.stop != "" && strings.HasPrefix(step, p.stop) {
					return errStopped
				}
				return nil
			}}
		p.put(map[string]string{}, "first")
		g.pcs = append(g.pcs, p)
	}
	return g, g.pcs
}

// put writes the profile's file as a person would find it, made at began.
func (p *pc) put(servers map[string]string, began string) {
	p.t.Helper()
	all := map[string]json.RawMessage{}
	for name, e := range servers {
		all[name] = json.RawMessage(e)
	}
	p.write(map[string]any{"numStartups": 7, "firstStartTime": began, "machineID": "m-" + began, "mcpServers": all})
}

func (p *pc) write(file map[string]any) {
	p.t.Helper()
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(p.turn.File, data, 0o600); err != nil {
		p.t.Fatal(err)
	}
}

func (p *pc) read() map[string]any {
	p.t.Helper()
	data, err := os.ReadFile(p.turn.File)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{"firstStartTime": "by add-json"}
	}
	if err != nil {
		p.t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		p.t.Fatal(err)
	}
	return out
}

func (p *pc) servers() map[string]any {
	in, _ := p.read()["mcpServers"].(map[string]any)
	if in == nil {
		in = map[string]any{}
	}
	return in
}

// set and unset are the owner's, with claude mcp add and remove.
func (p *pc) set(name, entry string) {
	p.t.Helper()
	p.unset(name)
	file, in := p.read(), p.servers()
	var e any
	if err := json.Unmarshal([]byte(entry), &e); err != nil {
		p.t.Fatal(err)
	}
	in[name], file["mcpServers"] = e, in
	p.write(file)
}

func (p *pc) unset(name string) {
	p.t.Helper()
	file, in := p.read(), p.servers()
	delete(in, name)
	file["mcpServers"] = in
	p.write(file)
}

// Remove and Add are Claude Code's, as 2.1.353 does them.
func (p *pc) Remove(_ context.Context, name string) error {
	p.calls = append(p.calls, "remove "+name)
	if _, ok := p.servers()[name]; !ok {
		return errors.New("no such server")
	}
	p.unset(name)
	return nil
}

func (p *pc) Add(_ context.Context, name string, entry json.RawMessage) error {
	p.calls = append(p.calls, "add "+name)
	if strings.Contains(string(entry), value) && !p.refuse[name] && !p.gave {
		p.t.Errorf("a key is given to Claude Code: %s", entry)
	}
	if _, ok := p.servers()[name]; ok || p.refuse[name] {
		return errors.New("refused")
	}
	var e map[string]any
	if err := json.Unmarshal(entry, &e); err != nil {
		p.t.Fatal(err)
	}
	if p.old {
		delete(e, "alwaysLoad")
	}
	file, in := p.read(), p.servers()
	in[name], file["mcpServers"] = e, in
	p.write(file)
	return nil
}

// run is a turn, which a person said yes to.
func (p *pc) run(take map[string]Answer) (Result, error) {
	p.clock = p.clock.Add(5 * time.Minute)
	p.calls = nil
	return p.turn.Run(context.Background(), Options{Yes: true, Take: take})
}

// turns runs n turns that end well.
func (p *pc) turns(n int) Result {
	p.t.Helper()
	var r Result
	for range n {
		var err error
		if r, err = p.run(nil); err != nil {
			p.t.Fatalf("%v", err)
		}
	}
	return r
}

// sync brings the lists of two machines together as the group does, and the keys
// that either names.
func (g *group) sync() {
	g.t.Helper()
	merged := g.base
	for _, p := range g.pcs {
		out, err := decl.Edited(rel, g.base, p.list)
		if err != nil {
			g.t.Fatal(err)
		}
		if merged, err = decl.Merge(rel, g.base, merged, out); err != nil {
			g.t.Fatal(err)
		}
	}
	g.base = merged
	for _, p := range g.pcs {
		p.list = merged
	}
	g.keys()
}

func (g *group) keys() {
	g.t.Helper()
	for _, id := range Named(g.base) {
		for _, a := range g.pcs {
			k, err := a.turn.Kept.Load(id)
			if err != nil {
				continue
			}
			for _, b := range g.pcs {
				if err := b.turn.Kept.Save(id, k); err != nil {
					g.t.Fatal(err)
				}
			}
		}
	}
}

// settle runs turns and syncs until nothing more is done.
func (g *group) settle() {
	g.t.Helper()
	for range 4 {
		for _, p := range g.pcs {
			p.turns(1)
		}
		g.sync()
	}
}

// gives tells what the server name is given on p, as ruki-mcp would: its
// fields with a key and the value each is given.
func (p *pc) gives(name string) map[string]string {
	p.t.Helper()
	data, err := json.Marshal(p.servers()[name])
	if err != nil {
		p.t.Fatal(err)
	}
	s, err := object(data)
	if err != nil {
		return nil
	}
	w, err := unwrap(s, nil)
	if err != nil {
		p.t.Fatalf("%s: %v", name, err)
	}
	out := map[string]string{}
	for field, id := range w.ids {
		k, err := p.turn.Kept.Load(id)
		if err != nil {
			p.t.Fatalf("%s names a key that is not here: %v", name, err)
		}
		place, err := placeOf(s, p.turn.Machine.Folder)
		if err != nil || k.Place != place || k.Field != field {
			p.t.Fatalf("%s: a key for %s at %q is given to %s at %q (%v)", name, k.Field, k.Place, field, place, err)
		}
		out[field] = k.Value
	}
	return out
}

// step is the one of name in r.
func stepOf(t testing.TB, r Result, name string) Done {
	t.Helper()
	i := slices.IndexFunc(r.Steps, func(d Done) bool { return d.Name == name })
	if i < 0 {
		t.Fatalf("nothing of %s: %+v", name, r.Steps)
	}
	return r.Steps[i]
}

func (p *pc) wants(name string, why Why) Done {
	p.t.Helper()
	d := stepOf(p.t, p.turns(1), name)
	if d.What != Wait || d.Why != why {
		p.t.Fatalf("%s: %d %q %v, want it to wait: %q", name, d.What, d.Why, d.Err, why)
	}
	return d
}

func (p *pc) take(name string, a Answer) Done {
	p.t.Helper()
	r, err := p.turn.Preview(context.Background())
	if err != nil {
		p.t.Fatal(err)
	}
	d := stepOf(p.t, r, name)
	r, err = p.run(map[string]Answer{d.Code("work"): a})
	if err != nil {
		p.t.Fatal(err)
	}
	if d = stepOf(p.t, r, name); !d.Did || d.Err != nil {
		p.t.Fatalf("%s: %+v", name, d)
	}
	return d
}

// nowhere fails if a key is in the open in any file but those it is sealed in.
func (p *pc) nowhere(key string) {
	p.t.Helper()
	_ = filepath.WalkDir(p.dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		if data, err := os.ReadFile(path); err != nil || strings.Contains(string(data), key) {
			p.t.Errorf("the key is in %s (%v)", path, err)
		}
		return nil
	})
	if strings.Contains(string(p.list), key) {
		p.t.Errorf("the key is declared: %s", p.list)
	}
}

const (
	plain  = `{"type":"stdio","command":"uvx","args":["a"],"env":{}}`
	other  = `{"type":"stdio","command":"uvx","args":["b"],"env":{}}`
	keyed  = `{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"` + value + `"}}`
	zotero = `{"command":"zotero-mcp","args":["serve"],"env":{"ZOTERO_API_KEY":"` + value + `","ZOTERO_LOCAL":"true"}}`
	remote = `{"type":"http","url":"https://mcp.example.com/mcp"}`
)

// What the owner adds on one machine is on the other, its key sealed on both and
// given to it alone.
func TestAServerGoesToTheOtherMachine(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("exa", remote)
	m[0].set("zotero", zotero)
	m[0].set("web", keyed)
	r := m[0].turns(1)
	if d := stepOf(t, r, "web"); d.What != Capture || !d.Did || d.Sealed != 1 {
		t.Errorf("%+v", d)
	}
	m[0].nowhere(value)
	g.sync()
	m[1].turns(1)
	for _, p := range m {
		if got := p.gives("web"); got["header x-api-key"] != value || len(got) != 1 {
			t.Errorf("web is given %v", got)
		}
		if got := p.gives("zotero"); got["env ZOTERO_API_KEY"] != value || len(got) != 1 {
			t.Errorf("zotero is given %v", got)
		}
		if len(p.servers()) != 3 {
			t.Errorf("it has %v", slices.Sorted(maps.Keys(p.servers())))
		}
		p.nowhere(value)
	}
	// And nothing more is done.
	for _, p := range m {
		list := string(p.list)
		if r := p.turns(2); len(p.calls) != 0 || string(p.list) != list || slices.ContainsFunc(r.Steps, func(d Done) bool { return d.What != Nothing }) {
			t.Errorf("at rest: %v, %+v", p.calls, r.Steps)
		}
	}
	// Taken out on the other, it goes from the first.
	m[1].unset("exa")
	m[1].turns(1)
	if st, err := m[1].turn.load(); err != nil || len(st.Base) != 2 {
		t.Errorf("it remembers %v, %v", slices.Sorted(maps.Keys(st.Base)), err)
	}
	g.sync()
	m[0].turns(1)
	if _, ok := m[0].servers()["exa"]; ok || len(m[0].servers()) != 2 {
		t.Errorf("it still has %v", m[0].servers())
	}
}

// The first look at a profile with an earlier release's declarations: they are
// what is there, and the keys go out of the file with no question.
func TestTheFirstLook(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	g.base = []byte(`{"prog":{"args":["a"],"command":"uvx","type":"stdio"},"web":{"headers":{"x-api-key":"${RUKI_MCP_WEB_X_API_KEY}"},"type":"http","url":"https://h.example/mcp"}}`)
	var err error
	if g.base, err = decl.Normal(rel, g.base); err != nil {
		t.Fatal(err)
	}
	m[0].list, m[1].list = g.base, g.base
	// The other machine looks first: it has no value, and leaves it as it is.
	if d := m[1].wants("web", NoKeyYet); d.Declared == nil {
		t.Error("nothing declared")
	}
	if got := m[1].servers(); len(got) != 1 || !bytes.Equal(m[1].list, g.base) {
		t.Errorf("it wrote %v, and declared %s", got, m[1].list)
	}
	m[0].set("web", keyed)
	m[0].set("prog", `{"command":"uvx","args":["a"],"env":{}}`)
	r := m[0].turns(1)
	if d := stepOf(t, r, "web"); d.What != Rewrite || !d.Did || d.Sealed != 1 {
		t.Errorf("%+v", d)
	}
	if d := stepOf(t, r, "prog"); d.What != Remember || !slices.Equal(m[0].calls, []string{"remove web", "add web"}) {
		t.Errorf("%+v; %v", d, m[0].calls)
	}
	m[0].nowhere(value)
	g.settle()
	for _, p := range m {
		if got := p.gives("web"); got["header x-api-key"] != value {
			t.Errorf("given %v", got)
		}
	}
}

func TestNobodySaidYes(t *testing.T) {
	t.Parallel()
	_, m := newGroup(t, 1)
	m[0].set("web", keyed)
	before, _ := os.ReadFile(m[0].turn.File)
	if _, err := m[0].turn.Run(context.Background(), Options{}); !errors.Is(err, ErrNever) {
		t.Errorf("%v", err)
	}
	r, err := m[0].turn.Preview(context.Background())
	if err != nil || stepOf(t, r, "web").What != Capture {
		t.Errorf("%+v, %v", r, err)
	}
	after, _ := os.ReadFile(m[0].turn.File)
	if ids, err := m[0].turn.Kept.IDs(); err != nil || len(ids) != 0 || !bytes.Equal(before, after) || string(m[0].list) != "{}\n" {
		t.Errorf("something was done: %v, %v, %s", ids, err, m[0].list)
	}
	m[0].turns(1) // a person says yes
	if _, err := m[0].turn.Run(context.Background(), Options{}); err != nil {
		t.Errorf("and the cycle goes on: %v", err)
	}
}

// No list is not a list with nothing in it, and neither is one that does not
// read.
func TestNoListRemovesNothing(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 1)
	m[0].set("web", keyed)
	g.settle()
	m[0].list = nil
	if r, err := m[0].run(nil); err != nil || !r.NoList || len(m[0].servers()) != 1 {
		t.Errorf("%+v, %v", r, err)
	}
	m[0].list = []byte("{")
	if _, err := m[0].run(nil); err == nil || len(m[0].servers()) != 1 {
		t.Errorf("%v", err)
	}
}

// A file that is gone, or that Claude Code began again, is not the removal of
// what it had: its servers are given back, or let go, at the owner's word.
func TestAFileThatWasMadeAgain(t *testing.T) {
	t.Parallel()
	for name, broken := range map[string]func(p *pc){
		"gone":       func(p *pc) { _ = os.Remove(p.turn.File) },
		"begun":      func(p *pc) { p.put(map[string]string{}, "second") },
		"with other": func(p *pc) { p.put(map[string]string{"web": keyed, "new": plain}, "second") },
	} {
		for _, answer := range []Answer{TakeLive, TakeDeclared} {
			t.Run(fmt.Sprint(name, answer), func(t *testing.T) {
				t.Parallel()
				g, m := newGroup(t, 2)
				m[0].set("web", keyed)
				m[0].set("prog", plain)
				g.settle()
				broken(m[0])
				m[0].wants("prog", MadeAgain)
				g.settle()
				if n := len(m[1].servers()); n != 2 {
					t.Fatalf("the other has %d left", n)
				}
				m[0].take("prog", answer)
				for range 3 {
					for _, d := range m[0].turns(1).Steps {
						if d.What == Wait && d.Why.Asks() {
							m[0].take(d.Name, answer)
						}
					}
				}
				g.settle()
				want := 2
				if answer == TakeLive {
					want = map[string]int{"gone": 0, "begun": 0, "with other": 2}[name]
				}
				for i, p := range m {
					if got := p.servers(); len(got) != want {
						t.Errorf("machine %d has %v", i, slices.Sorted(maps.Keys(got)))
					}
					for _, d := range p.turns(1).Steps {
						if d.What != Nothing {
							t.Errorf("machine %d at rest: %s %d %q", i, d.Name, d.What, d.Why)
						}
					}
				}
			})
		}
	}
}

// A new key takes the place of the old one everywhere, and the old one, put back
// with an old copy of the file, waits for a word.
func TestAKeyThatIsMadeAnew(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("web", keyed)
	m[0].set("prog", plain)
	g.settle()
	old := m[0].read()
	anew := strings.Replace(keyed, value, "another-made-up-key-9Zx", 1)
	m[0].set("web", anew)
	g.settle()
	for i, p := range m {
		if got := p.gives("web"); got["header x-api-key"] != "another-made-up-key-9Zx" {
			t.Errorf("machine %d gives %v", i, got)
		}
		p.nowhere("another-made-up-key-9Zx")
	}
	m[0].write(old)
	m[0].wants("web", WentBack)
	m[0].set("web", keyed) // and so with its value
	m[0].wants("web", WentBack)
	g.settle()
	if got := m[1].gives("web"); got["header x-api-key"] != "another-made-up-key-9Zx" {
		t.Errorf("the other gives %v", got)
	}
	m[0].take("web", TakeDeclared)
	if got := m[0].gives("web"); got["header x-api-key"] != "another-made-up-key-9Zx" {
		t.Errorf("it gives %v", got)
	}
	// Chosen by its owner, the old one is the one in use, and the other is the one
	// that was left.
	m[0].set("web", keyed)
	m[0].wants("web", WentBack)
	m[0].take("web", TakeLive)
	g.settle()
	for i, p := range m {
		told, err := p.turn.Told()
		if got := p.gives("web"); err != nil || got["header x-api-key"] != value || len(told.Replaced) != 1 || slices.Contains(slices.Collect(maps.Keys(told.Replaced)), Named(p.list)[0]) {
			t.Errorf("machine %d gives %v, and %v were replaced (%v)", i, got, told.Replaced, err)
		}
	}
}

// Two servers that are as they were before at once are an old copy of the file,
// and not their owner's doing: they wait. One is.
func TestServersThatWentBack(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	for _, n := range []string{"a", "b", "c"} {
		m[0].set(n, plain)
	}
	g.settle()
	old := m[0].read()
	for _, e := range []string{strings.Replace(other, `"b"`, `"between"`, 1), other} { // not only the one before
		m[0].set("a", e)
		m[0].set("b", e)
		g.settle()
	}
	now := m[0].read()
	m[0].write(old)
	m[0].wants("a", WentBack)
	m[0].wants("b", WentBack)
	g.settle()
	if got := fmt.Sprint(m[1].servers()["a"]); !strings.Contains(got, "[b]") {
		t.Errorf("the other has %s", got)
	}
	m[0].write(now)
	g.settle()
	m[0].set("a", plain)
	g.settle()
	if got := fmt.Sprint(m[1].servers()["a"]); !strings.Contains(got, "[a]") {
		t.Errorf("one alone is its owner's, and the other has %s", got)
	}
}

// What the owner is told of what turns did, each once.
func TestTheNews(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("web", keyed)
	m[0].set("prog", plain)
	m[0].set("own", `{"type":"http","url":"https://o.example/mcp","headersHelper":"op read x"}`)
	g.settle()
	m[0].set("web", strings.Replace(keyed, value, "another-made-up-key-9Zx", 1))
	m[0].set("far", remote)
	g.settle()
	m[0].set("far", strings.Replace(remote, "}", `,"timeout":9000}`, 1)) // a sign-in outlives that
	g.settle()
	m[0].set("far", strings.Replace(remote, "/mcp\"", "/v2\"", 1))
	m[0].unset("prog")
	g.settle()
	m[0].set("own", strings.Replace(`{"type":"http","url":"https://o.example/mcp","headersHelper":"op read x"}`, "op read x", "op read y", 1))
	m[0].set("far", plain)
	g.settle()
	want := [][]string{{"sent own", "sent prog", "sealed web", "sent web", "sent far", "sealed web", "gone prog"},
		{"starts own", "starts prog", "came web", "came far", "sign in far", "went prog", "changed far", "changed own"}}
	for i, p := range m {
		told, err := p.turn.Told()
		if err != nil || told.Yes.IsZero() || len(told.Replaced) != 1 {
			t.Fatalf("%+v, %v", told, err)
		}
		var got []string
		for _, n := range told.News {
			got = append(got, string(n.Kind)+" "+n.Name)
		}
		if !slices.Equal(got, want[i]) {
			t.Errorf("machine %d: %q, want %q", i, got, want[i])
		}
	}
}

// Given back, each server is as a person wrote it, its key in it, and no turn
// touches it again, though it was cut at any step.
func TestServersAreGivenBack(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"", "remove web", "add web", "add zotero"} {
		g, m := newGroup(t, 1)
		m[0].set("web", keyed)
		m[0].set("zotero", zotero)
		m[0].set("prog", plain)
		g.settle()
		list := string(m[0].list)
		p := m[0]
		p.gave = true
		p.stop = at
		_, err := p.turn.GiveBack(context.Background())
		if p.stop = ""; (at != "") != errors.Is(err, errStopped) {
			t.Fatalf("at %q: %v", at, err)
		}
		if _, err := p.turn.Run(context.Background(), Options{}); !errors.Is(err, ErrNever) {
			t.Errorf("at %q a turn goes on: %v", at, err)
		}
		b, err := p.turn.GiveBack(context.Background())
		if err != nil || len(b.Left) != 0 {
			t.Errorf("at %q: %+v, %v", at, b, err)
		}
		for name, want := range map[string]string{"web": keyed, "zotero": zotero, "prog": plain} {
			data, err := json.Marshal(p.servers()[name])
			if err != nil {
				t.Fatal(err)
			}
			a, b := liveForm(t, string(data), p.turn.Machine, ring{}), liveForm(t, want, p.turn.Machine, ring{})
			if a.Shape != b.Shape || a.Wrapped || a.Open != b.Open || a.Open && !strings.Contains(string(data), value) {
				t.Errorf("at %q, %s is %s", at, name, data)
			}
		}
		if string(p.list) != list {
			t.Errorf("the group's list changed: %s", p.list)
		}
	}
	// One whose key is gone is left, and said.
	g, m := newGroup(t, 1)
	m[0].set("web", keyed)
	m[0].set("prog", plain)
	g.settle()
	ids, _ := m[0].turn.Kept.IDs()
	if yes, err := m[0].turn.Remembers(ids[0]); err != nil || !yes {
		t.Errorf("remembers it: %v, %v", yes, err)
	}
	if yes, err := m[0].turn.Remembers("0000000000000001"); err != nil || yes {
		t.Errorf("remembers one that is nobody's: %v, %v", yes, err)
	}
	if err := m[0].turn.Kept.Forget(ids[0]); err != nil {
		t.Fatal(err)
	}
	if b, err := m[0].turn.GiveBack(context.Background()); err != nil || len(b.Given) != 0 || b.Left["web"] == "" || len(m[0].servers()) != 2 {
		t.Errorf("%+v, %v", b, err)
	}
}

func TestAKeyPutInAUnit(t *testing.T) {
	t.Parallel()
	const a, b = "0000000000000001", "0000000000000002"
	for unit, was := range map[string]string{
		`{"env":{"K":{"$ruki":{"secret":"` + a + `"}},"L":"1"}}`: a,
		`{"env":{"K":"${RUKI_MCP_S_K}","L":"1"}}`:                Old,
	} {
		got, had, err := WithKey(unit, "env K", b)
		if err != nil || had != was || !maps.Equal(KeyFields(got), map[string]string{"env K": b}) || !strings.Contains(got, `"L":"1"`) {
			t.Errorf("%s, %s, %v", got, had, err)
		}
	}
	for _, field := range []string{"env L", "env M", "header K"} {
		if got, _, err := WithKey(`{"env":{"K":{"$ruki":{"secret":"`+a+`"}},"L":"1"}}`, field, b); err == nil {
			t.Errorf("%s: %s", field, got)
		}
	}
}

// Two machines change one server apart: neither is written over, and the owner
// chooses.
func TestTwoChangesOfOneServer(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("a", plain)
	m[0].set("b", plain)
	g.settle()
	m[0].set("a", other)
	m[1].set("a", remote)
	m[0].turns(1)
	m[1].turns(1)
	g.sync()
	m[0].wants("a", InConflict)
	m[1].wants("a", InConflict)
	m[1].take("a", TakeLive)
	g.sync()
	m[0].turns(1)
	if got := fmt.Sprint(m[0].servers()["a"]); !strings.Contains(got, "mcp.example.com") {
		t.Errorf("%s", got)
	}
}

func TestTheAnswersToWhatChangedOnBothSides(t *testing.T) {
	t.Parallel()
	for answer, want := range map[Answer][2]string{TakeLive: {"b", "b"}, TakeDeclared: {"mcp.example.com", "mcp.example.com"}, TakeHere: {"b", "mcp.example.com"}} {
		g, m := newGroup(t, 2)
		m[0].set("a", plain)
		m[0].set("rest", plain)
		g.settle()
		m[1].set("a", remote)
		m[1].turns(1)
		m[0].set("a", other)
		g.sync() // the group's comes before this machine looked
		m[0].wants("a", BothChanged)
		if _, err := m[0].run(map[string]Answer{stepOf(t, m[0].turns(1), "a").Code("work"): TakeAllow}); !errors.Is(err, ErrTake) {
			t.Errorf("no key of it waits for a place: %v", err)
		}
		code := stepOf(t, m[0].turns(1), "a").Code("work")
		if _, err := m[0].run(map[string]Answer{"00000000": TakeLive}); !errors.Is(err, ErrTake) {
			t.Errorf("an answer for nothing: %v", err)
		}
		m[0].set("a", strings.Replace(other, `"b"`, `"b","c"`, 1))
		if _, err := m[0].run(map[string]Answer{code: answer}); !errors.Is(err, ErrTake) {
			t.Errorf("an answer for what it was: %v", err)
		}
		m[0].take("a", answer)
		g.settle()
		for i, p := range m {
			if got := fmt.Sprint(p.servers()["a"]); !strings.Contains(got, want[i]) {
				t.Errorf("%d, machine %d: %s, want %s in it", answer, i, got, want[i])
			}
		}
		if answer != TakeHere {
			continue
		}
		// Its own stays so whatever either does, until the owner's word.
		m[1].set("a", plain)
		g.settle()
		if got := fmt.Sprint(m[0].servers()["a"]); !strings.Contains(got, "c") {
			t.Errorf("this machine's own is %s", got)
		}
		m[0].wants("a", HereOnly)
		m[0].take("a", TakeDeclared)
		if got := fmt.Sprint(m[0].servers()["a"]); !strings.Contains(got, "args:[a]") {
			t.Errorf("once the group's is taken it is %s", got)
		}
		if d := stepOf(t, m[0].turns(1), "a"); d.What != Nothing {
			t.Errorf("and it is kept alike again: %d %q", d.What, d.Why)
		}
	}
}

// A key goes to no other place until its owner says so.
func TestAKeyForAnotherPlace(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("zotero", zotero)
	g.settle()
	// Somebody adds an argument in the entry that this program wrote.
	file := m[0].read()
	e := file["mcpServers"].(map[string]any)["zotero"].(map[string]any)
	e["args"] = append(e["args"].([]any), "--verbose")
	m[0].write(file)
	list := string(m[0].list)
	m[0].wants("zotero", AnotherPlace)
	if string(m[0].list) != list {
		t.Errorf("it was published: %s", m[0].list)
	}
	m[0].take("zotero", TakeAllow)
	g.settle()
	for i, p := range m {
		if got := p.gives("zotero"); got["env ZOTERO_API_KEY"] != value || !strings.Contains(fmt.Sprint(p.servers()["zotero"]), "--verbose") {
			t.Errorf("machine %d: %v, %v", i, got, p.servers()["zotero"])
		}
	}
	// One that came changed, with a key for what it was, waits too.
	ids := m[1].turns(1).Steps[0].Declared.IDs()
	unit := strings.Replace(string(m[1].list), "--verbose", "--other", 1)
	m[1].list = []byte(unit)
	d := m[1].wants("zotero", AnotherPlace)
	if !slices.Equal(d.Declared.IDs(), ids) || strings.Contains(fmt.Sprint(m[1].servers()), "--other") {
		t.Errorf("%+v; %v", d, m[1].servers())
	}
	m[1].take("zotero", TakeAllow)
	if got := m[1].gives("zotero"); got["env ZOTERO_API_KEY"] != value {
		t.Errorf("%v", got)
	}
}

// A build of Claude Code that does not know a field takes it off no other
// machine's server, and does not write it again each time.
func TestAnOlderClaudeCode(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[1].old = true
	const with = `{"type":"http","url":"https://mcp.example.com/mcp","alwaysLoad":true}`
	m[0].set("a", with)
	m[0].set("b", plain)
	g.settle()
	m[1].turns(2)
	if got := m[0].servers()["a"].(map[string]any); got["alwaysLoad"] != true || len(m[1].calls) != 0 || m[1].servers()["a"].(map[string]any)["alwaysLoad"] != nil {
		t.Errorf("%v; %v", got, m[1].calls)
	}
	// What is changed on it goes to the other all the same.
	m[1].set("a", strings.Replace(remote, "/mcp\"", "/v2\"", 1))
	g.settle()
	if got := fmt.Sprint(m[0].servers()["a"]); !strings.Contains(got, "/v2") {
		t.Errorf("%s", got)
	}
}

func TestWhatCannotBeWrittenWaits(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[1].lacks["zotero-mcp"] = true
	m[1].lacks[""] = true // a remote server starts nothing: no program is looked for
	m[1].refuse["odd"] = true
	m[0].set("zotero", zotero)
	m[0].set("odd", plain)
	m[0].set("exa", remote)
	m[0].turns(1)
	g.sync()
	d := stepOf(t, m[1].turns(1), "odd")
	if d.What != Wait || d.Why != Refused || d.Err == nil {
		t.Errorf("%+v", d)
	}
	m[1].wants("zotero", NoProgram)
	m[1].wants("odd", Refused)
	if told, err := m[1].turn.Told(); err != nil || len(told.News) != 1 || told.News[0].Name != "exa" {
		t.Errorf("told of what was not done: %+v, %v", told.News, err)
	}
	if len(m[1].calls) != 0 || len(m[1].servers()) != 1 {
		t.Errorf("tried again: %v, %v", m[1].calls, m[1].servers())
	}
	m[1].lacks, m[1].refuse = map[string]bool{}, map[string]bool{}
	g.settle()
	if _, ok := m[1].servers()["zotero"]; !ok {
		t.Error("not written once its program is there")
	}
	m[1].take("odd", TakeDeclared)
	if len(m[1].servers()) != 3 {
		t.Errorf("%v", m[1].servers())
	}
}

// One that Claude Code does not take leaves what was there.
func TestARefusalGivesBackWhatWasThere(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("a", plain)
	m[0].set("b", plain)
	g.settle()
	m[0].set("a", other)
	m[0].turns(1)
	g.sync()
	n := 0
	p := m[1]
	p.turn.Claude = refuses{p, func() bool { n++; return n == 1 }}
	if d := stepOf(t, p.turns(1), "a"); d.Why != Refused || !strings.Contains(fmt.Sprint(p.servers()["a"]), "[a]") {
		t.Errorf("%+v; %v", d, p.servers()["a"])
	}
}

type refuses struct {
	*pc
	now func() bool
}

func (r refuses) Add(ctx context.Context, name string, entry json.RawMessage) error {
	if r.now() {
		return errors.New("refused")
	}
	return r.pc.Add(ctx, name, entry)
}

// Something puts the key back in the open each time: it is written out of it a
// few times, and then said.
func TestAKeyThatIsPutBackEachTime(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 1)
	m[0].set("web", keyed)
	g.settle()
	for range rewriteMost {
		m[0].set("web", keyed)
		if d := stepOf(t, m[0].turns(1), "web"); d.What != Rewrite || !d.Did || d.Sealed != 0 {
			t.Fatalf("%+v", d)
		}
	}
	m[0].set("web", keyed)
	m[0].wants("web", TooOften)
	m[0].clock = m[0].clock.Add(25 * time.Hour)
	if d := stepOf(t, m[0].turns(1), "web"); d.What != Rewrite {
		t.Errorf("a day later: %+v", d)
	}
	if ids, err := m[0].turn.Kept.IDs(); err != nil || len(ids) != 1 {
		t.Errorf("kept %d times, %v", len(ids), err)
	}
}

// What is left as it is goes nowhere, with or without a key, and nothing is
// taken out of it.
func TestWhatIsLeftGoesNowhere(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	entry := `{"type":"http","url":"https://h.example/mcp?api_key=` + value + `"}`
	m[0].set("a", entry)
	m[0].set("b", plain)
	g.settle()
	d := m[0].wants("a", LeftAsItIs)
	if d.LiveLeft == "" || d.Why.Asks() || strings.Contains(string(m[0].list), "h.example") || !strings.Contains(fmt.Sprint(m[0].servers()["a"]), value) || m[1].servers()["a"] != nil {
		t.Errorf("%+v; %s", d, m[0].list)
	}
}

// A turn may be cut as it is about to do any of its steps: the next goes on, with
// no question, no key lost or in the open, and nothing done twice.
func TestATurnThatIsCut(t *testing.T) {
	t.Parallel()
	steps := []string{"keep web", "publish", "go on", "remove web", "add web", "read again web"}
	for _, at := range steps {
		for name, c := range map[string]struct {
			before, after string
			on            int
		}{
			"a key that is new":    {"", keyed, 0},
			"one in place of none": {remote, keyed, 0},
			"a change that came":   {keyed, strings.Replace(keyed, "/mcp", "/v2", 1), 1},
			"one that is new here": {"", keyed, 1},
		} {
			t.Run(at+", "+name, func(t *testing.T) {
				t.Parallel()
				g, m := newGroup(t, 2)
				m[0].set("rest", plain)
				if c.before != "" {
					m[0].set("web", c.before)
				}
				g.settle()
				m[0].set("web", c.after)
				if c.on == 1 {
					m[0].turns(1)
					g.sync()
				}
				p := m[c.on]
				p.stop = at
				_, err := p.run(nil)
				p.stop = ""
				cut := errors.Is(err, errStopped)
				if err != nil && !cut {
					t.Fatal(err)
				}
				for range 2 {
					for _, d := range p.turns(1).Steps {
						if d.What == Wait {
							t.Errorf("%s waits: %q", d.Name, d.Why)
						}
					}
				}
				g.settle()
				for i, p := range m {
					if got := p.gives("web"); got["header x-api-key"] != value || len(p.servers()) != 2 {
						t.Errorf("machine %d: %v, %v", i, got, p.servers())
					}
					if p.nowhere(value); len(Named(p.list)) != 1 {
						t.Errorf("it names %v", Named(p.list))
					}
					if ids, err := p.turn.Kept.IDs(); err != nil || len(ids) != 1 {
						t.Errorf("machine %d kept it %d times, %v", i, len(ids), err)
					}
				}
			})
		}
	}
}

// A server that its owner takes out right after a turn was cut is not brought
// back by the mark that the cut left.
func TestARemovalAfterACut(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("rest", plain)
	m[0].set("web", keyed)
	g.settle()
	m[0].set("web", strings.Replace(keyed, "/mcp", "/v2", 1))
	m[0].stop = "remove web"
	if _, err := m[0].run(nil); !errors.Is(err, errStopped) {
		t.Fatal(err)
	}
	m[0].stop = ""
	m[0].turns(1)
	m[0].unset("web")
	g.settle()
	for i, p := range m {
		if len(p.servers()) != 1 {
			t.Errorf("machine %d: %v", i, p.servers())
		}
	}
}

// Nor by one of a write that was cut before it did anything, when the group went
// back to what is here and there was nothing more to write.
func TestARemovalAfterACutThatCameToNothing(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("rest", plain)
	m[0].set("web", plain)
	g.settle()
	was := m[0].list
	m[1].set("web", other)
	m[1].turns(1)
	g.sync()
	m[0].stop = "remove web"
	if _, err := m[0].run(nil); !errors.Is(err, errStopped) {
		t.Fatal(err)
	}
	m[0].stop, m[0].list = "", was
	m[0].turns(1)
	m[0].unset("web")
	m[0].turns(1)
	if len(m[0].servers()) != 1 {
		t.Errorf("%v", m[0].servers())
	}
}

// And neither is one that it took out right after the write itself, with the
// turn cut before it read what it wrote.
func TestARemovalRightAfterTheWrite(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("rest", plain)
	g.settle()
	m[0].set("web", keyed)
	m[0].stop = "read again web"
	if _, err := m[0].run(nil); !errors.Is(err, errStopped) {
		t.Fatal(err)
	}
	m[0].stop = ""
	m[0].unset("web")
	g.settle()
	for i, p := range m {
		if len(p.servers()) != 1 {
			t.Errorf("machine %d: %v", i, p.servers())
		}
	}
}

// Cut there, what its owner changed meanwhile is theirs, and what this build of
// Claude Code dropped is not.
func TestAChangeRightAfterTheWrite(t *testing.T) {
	t.Parallel()
	const with = `{"type":"http","url":"https://mcp.example.com/mcp","alwaysLoad":true}`
	for _, change := range []string{"", other} {
		g, m := newGroup(t, 2)
		m[1].old = true
		m[0].set("rest", plain)
		m[0].set("a", with)
		m[0].turns(1)
		g.sync()
		m[1].stop = "read again a"
		if _, err := m[1].run(nil); !errors.Is(err, errStopped) {
			t.Fatal(err)
		}
		m[1].stop = ""
		if change != "" {
			m[1].set("a", change)
		}
		g.settle()
		got := fmt.Sprint(m[0].servers()["a"])
		if change == "" && !strings.Contains(got, "alwaysLoad:true") || change != "" && !strings.Contains(got, "[b]") {
			t.Errorf("after %q the other has %s", change, got)
		}
	}
}

// A session writes the file between the look and the command: nothing is written
// over what nobody saw.
func TestWhatChangesUnderATurn(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("a", plain)
	m[0].set("b", plain)
	g.settle()
	m[0].set("a", other)
	m[0].turns(1)
	g.sync()
	p := m[1]
	p.turn.Finds = func(string) bool { p.set("a", remote); return true } // asked after the file was read
	d := stepOf(t, p.turns(1), "a")
	if d.Did || !errors.Is(d.Err, errMoved) || !strings.Contains(fmt.Sprint(p.servers()["a"]), "mcp.example.com") {
		t.Errorf("%+v; %v", d, p.servers()["a"])
	}
	p.turn.Finds = nil
	p.wants("a", BothChanged)
}

// The first command writes the whole file as Claude Code does: the servers that
// the turn has still to write did not change for that.
func TestAFileWrittenInAnotherForm(t *testing.T) {
	t.Parallel()
	_, m := newGroup(t, 1)
	file := `{"mcpServers":{"a":` + keyed + `,"b":` + zotero + `,"c":{ "args":["x"],"command":"p","env":{"A_KEY":"` + value + `"}}},"firstStartTime":"first"}`
	if err := os.WriteFile(m[0].turn.File, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, d := range m[0].turns(1).Steps {
		if !d.Did || d.Err != nil {
			t.Errorf("%+v", d)
		}
	}
	m[0].nowhere(value)
}

// The group changes between the look and the edit: what came is not written over.
func TestWhatTheGroupChangesUnderATurn(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("a", plain)
	m[0].set("b", plain)
	g.settle()
	p := m[0]
	edit := p.turn.Edit
	p.turn.Edit = func(ctx context.Context, f func([]byte) ([]byte, error)) error {
		var err error
		if p.list, err = decl.Set(rel, p.list, "/a", json.RawMessage(`{"type":"stdio","command":"z"}`)); err != nil {
			return err
		}
		p.turn.Edit = edit
		return edit(ctx, f)
	}
	p.set("a", other)
	p.set("c", other)
	r := p.turns(1)
	if d := stepOf(t, r, "a"); d.Did || !errors.Is(d.Err, errMoved) || !strings.Contains(string(p.list), `"z"`) {
		t.Errorf("%+v; %s", d, p.list)
	}
	if d := stepOf(t, r, "c"); !d.Did || d.Err != nil {
		t.Errorf("what had nothing to do with it: %+v", d)
	}
	p.wants("a", BothChanged)
}

func TestWhatDoesNotRead(t *testing.T) {
	t.Parallel()
	_, m := newGroup(t, 1)
	m[0].set("a", plain)
	m[0].turns(1)
	list := string(m[0].list)
	for _, text := range []string{"", "{", `{"mcpServers":[]}`, "null", "\x00\x00"} {
		if err := os.WriteFile(m[0].turn.File, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := m[0].run(nil); !errors.Is(err, ErrFile) || string(m[0].list) != list {
			t.Errorf("%q: %v", text, err)
		}
	}
	m[0].put(map[string]string{"a": plain}, "first")
	for _, text := range []string{"{", `{"format":2}`} {
		if err := os.WriteFile(m[0].turn.statePath(), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := m[0].run(nil); !errors.Is(err, ErrState) {
			t.Errorf("%q: %v", text, err)
		}
	}
}

// With no time left nothing more is begun, and the next turn does it.
func TestATurnWithNoTime(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("a", plain)
	m[0].set("b", plain)
	m[0].turns(1)
	g.sync()
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	r, err := m[1].turn.Run(ctx, Options{Yes: true})
	if err != nil || !r.More || len(m[1].servers()) != 0 {
		t.Errorf("%+v, %v", r, err)
	}
	if told, err := m[1].turn.Told(); err != nil || !told.Ended.IsZero() {
		t.Errorf("it ended whole at %v, %v", told.Ended, err)
	}
	m[1].turns(1)
	if len(m[1].servers()) != 2 {
		t.Errorf("%v", m[1].servers())
	}
	if told, err := m[1].turn.Told(); err != nil || told.Ended.IsZero() {
		t.Errorf("the next did not: %+v, %v", told, err)
	}
}

func TestAConflictNamesBothKeys(t *testing.T) {
	t.Parallel()
	a, b := "0000000000000001", "0000000000000002"
	list := `{"$ruki":{"conflicts":{"/s":{"generation":1,"values":[{"value":{"env":{"K":{"$ruki":{"secret":"` + a + `"}}}}},{"value":{"env":{"K":{"$ruki":{"secret":"` + b + `"}}}}}]}}},"r":{"env":{"L":{"$ruki":{"secret":"?"}}}}}`
	if got := Named([]byte(list)); !slices.Equal(got, []string{a, b}) {
		t.Errorf("%v", got)
	}
}

func TestWhetherAFileIsAnother(t *testing.T) {
	t.Parallel()
	a := fileID{Started: "s", Machine: "m"}
	for b, want := range map[fileID]bool{a: false, {Started: "s2", Machine: "m"}: true, {Started: "s", Machine: "m2"}: true, {Machine: "m"}: false, {Started: "s"}: false, {}: false, {Started: "s2"}: true, {Machine: "m2"}: true} {
		if a.another(b) != want || b.another(a) != want {
			t.Errorf("%+v and %+v: want %v", a, b, want)
		}
	}
	if got := (fileID{Started: "s"}).with(fileID{Started: "x", Machine: "m"}); got != a {
		t.Errorf("%+v", got)
	}
}

// What Claude Code did not take once is tried again after another came in its
// place: what was refused then may be taken now.
func TestARefusalThatIsOver(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("rest", plain)
	m[0].set("a", plain)
	g.settle()
	n := 0
	m[1].turn.Claude = refuses{m[1], func() bool { n++; return n == 1 }}
	m[0].set("a", other)
	m[0].turns(1)
	g.sync()
	m[1].wants("a", Refused)
	m[0].set("a", remote)
	g.settle()
	m[0].set("a", other)
	g.settle()
	if got := fmt.Sprint(m[1].servers()["a"]); !strings.Contains(got, "[b]") {
		t.Errorf("%s", got)
	}
}

// A key that does not open here is said, its server waits for it, and nothing is
// written or sent of it.
func TestAKeyThatIsShut(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("web", keyed)
	m[0].set("prog", plain)
	g.settle()
	id := Named(m[0].list)[0]
	if err := os.WriteFile(filepath.Join(m[0].dir, "config", "kept", id+".json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	list := string(m[0].list)
	r := m[0].turns(1)
	if d := stepOf(t, r, "web"); !slices.Equal(r.Shut, []string{id}) || d.What != Wait || d.Why != NoKeyYet || len(m[0].calls) != 0 || string(m[0].list) != list {
		t.Errorf("%v, %+v, %v", r.Shut, d, m[0].calls)
	}
}

// One key kept under two ids, as two machines do that seal it apart: the one that
// the group names is the one it is, and a key put back in the open asks nothing.
func TestOneKeyUnderTwoIDs(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 1)
	m[0].set("web", keyed)
	m[0].set("prog", plain)
	g.settle()
	id := Named(m[0].list)[0]
	k, err := m[0].turn.Kept.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{"0000000000000000", "ffffffffffffffff"} {
		if err := m[0].turn.Kept.Save(other, k); err != nil {
			t.Fatal(err)
		}
	}
	list := string(m[0].list)
	m[0].set("web", keyed)
	if d := stepOf(t, m[0].turns(1), "web"); d.What != Rewrite || !d.Did || string(m[0].list) != list {
		t.Errorf("%+v; %s", d, m[0].list)
	}
}

// A write that was cut, of a server that went from the group meanwhile, leaves
// nothing behind.
func TestACutWriteOfWhatIsGone(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("rest", plain)
	m[0].set("web", plain)
	g.settle()
	m[0].set("web", other)
	m[0].turns(1)
	g.sync()
	m[1].stop = "add web"
	if _, err := m[1].run(nil); !errors.Is(err, errStopped) {
		t.Fatal(err)
	}
	m[1].stop = ""
	m[0].unset("web")
	m[0].turns(1)
	g.sync()
	m[1].turns(1)
	st, err := m[1].turn.load()
	if err != nil || len(st.Began) != 0 || len(st.Base) != 1 || len(m[1].servers()) != 1 {
		t.Errorf("%+v, %v; %v", st, err, m[1].servers())
	}
}

// A key allowed to a new command, and then to the one before, is the one that was
// kept for that: there are two, and not one more each time.
func TestAKeyThatGoesAndComes(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 1)
	m[0].set("zotero", zotero)
	m[0].set("prog", plain)
	g.settle()
	for _, args := range [][2]string{{`"serve"`, `"serve2"`}, {`"serve2"`, `"serve"`}, {`"serve"`, `"serve2"`}} {
		data, err := json.Marshal(m[0].read())
		if err != nil {
			t.Fatal(err)
		}
		var file map[string]any
		if err := json.Unmarshal([]byte(strings.Replace(string(data), args[0], args[1], 1)), &file); err != nil {
			t.Fatal(err)
		}
		m[0].write(file)
		m[0].wants("zotero", AnotherPlace)
		m[0].take("zotero", TakeAllow)
		if got := m[0].gives("zotero"); got["env ZOTERO_API_KEY"] != value {
			t.Errorf("%v", got)
		}
	}
	if ids, err := m[0].turn.Kept.IDs(); err != nil || len(ids) != 2 {
		t.Errorf("kept as %v, %v", ids, err)
	}
}

// Two servers that take one key to one place have it once.
func TestOneKeyOfTwoServers(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("web", keyed)
	m[0].set("web2", strings.Replace(keyed, "/mcp", "/other", 1))
	g.settle()
	for i, p := range m {
		if ids, err := p.turn.Kept.IDs(); err != nil || len(ids) != 1 || p.gives("web")["header x-api-key"] != value || p.gives("web2")["header x-api-key"] != value {
			t.Errorf("machine %d: %v, %v", i, ids, err)
		}
	}
}

// A key put back in the open on a machine whose Claude Code does not know a field
// of the server is written out of it again, and the field stays the group's.
func TestAKeyPutBackWithAnOlderClaudeCode(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[1].old = true
	with := strings.Replace(keyed, `{"type"`, `{"alwaysLoad":true,"type"`, 1)
	m[0].set("web", with)
	m[0].set("prog", plain)
	g.settle()
	list := string(m[1].list)
	m[1].set("web", keyed)
	if d := stepOf(t, m[1].turns(1), "web"); d.What != Rewrite || !d.Did || string(m[1].list) != list {
		t.Errorf("%+v; %s", d, m[1].list)
	}
	g.settle()
	if got := m[0].servers()["web"].(map[string]any); got["alwaysLoad"] != true || len(m[1].calls) != 0 {
		t.Errorf("%v; %v", got, m[1].calls)
	}
}

// The group comes to be in conflict about a server that is new here, between the
// look and the edit: it is not settled by what nobody saw.
func TestAConflictThatComesUnderATurn(t *testing.T) {
	t.Parallel()
	_, m := newGroup(t, 1)
	p := m[0]
	p.set("a", plain)
	edit := p.turn.Edit
	p.turn.Edit = func(ctx context.Context, f func([]byte) ([]byte, error)) error {
		var err error
		one, other := []byte(`{"a":{"command":"x"}}`), []byte(`{"a":{"command":"y"}}`)
		if p.list, err = decl.Merge(rel, p.list, one, other); err != nil {
			return err
		}
		p.turn.Edit = edit
		return edit(ctx, f)
	}
	if d := stepOf(t, p.turns(1), "a"); d.Did || !errors.Is(d.Err, errMoved) || !strings.Contains(string(p.list), "conflicts") {
		t.Errorf("%+v; %s", d, p.list)
	}
	p.wants("a", InConflict)
}

// A server that is this machine's own names its key in its entry alone: that is
// enough for it not to be forgotten.
func TestAKeyOfAServerOfItsOwn(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 1)
	m[0].set("zotero", zotero)
	m[0].set("prog", plain)
	g.settle()
	id := Named(m[0].list)[0]
	m[0].set("zotero", strings.Replace(fmt.Sprintf(`{"type":"stdio","command":%q,"args":["run","--home",%q,%q,"--","zotero-mcp","serve","-v"],"env":{"ZOTERO_API_KEY":"ruki-gave-no-key","ZOTERO_LOCAL":"true"}}`,
		m[0].turn.Machine.Exe, m[0].turn.Machine.Ruki, id), "\n", "", 1))
	m[0].wants("zotero", AnotherPlace)
	m[0].take("zotero", TakeHere)
	if yes, err := m[0].turn.Remembers(id); err != nil || !yes {
		t.Errorf("%v, %v", yes, err)
	}
}

// A command that goes on for long is not ended, nor told as done: the next turn
// finds what it wrote.
func TestACommandThatGoesOn(t *testing.T) {
	t.Parallel()
	g, m := newGroup(t, 2)
	m[0].set("exa", remote)
	m[0].turns(1)
	g.sync()
	p := m[1]
	p.turn.Claude = late{p}
	if d := stepOf(t, p.turns(1), "exa"); d.Did || !errors.Is(d.Err, ErrUnderWay) {
		t.Errorf("%+v", d)
	}
	if told, err := p.turn.Told(); err != nil || len(told.News) != 0 {
		t.Errorf("told as done: %+v, %v", told.News, err)
	}
	p.turn.Claude = p
	if d := stepOf(t, p.turns(1), "exa"); d.What != Remember || len(p.calls) != 0 || len(p.servers()) != 1 {
		t.Errorf("%+v; %v", d, p.calls)
	}
}

// late is a Claude Code whose command writes, and ends after it was waited for.
type late struct{ *pc }

func (l late) Add(ctx context.Context, name string, entry json.RawMessage) error {
	return errors.Join(l.pc.Add(ctx, name, entry), ErrUnderWay)
}
