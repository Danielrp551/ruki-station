package render

import (
	"encoding/json"
	"fmt"
	"iter"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/decl"
)

// A model of plugins over time (design 38): two machines, each with two
// profiles over one shared layer; the owner, who installs, uninstalls and
// turns plugins on and off in any of them; Claude Code, which installs what a
// file has on, and loses a record now and then; sessions that save an old copy
// of a file; and Ruki, which looks now and then, may stop half way, and may
// find records it cannot read. What must hold is that nothing is published
// that nobody did, and that what was done ends where it is to.

const (
	modelMachines = 2
	modelProfiles = 2
)

// station is one machine: the layers all its profiles share, and its own.
type pluginStation struct {
	layers map[string][]byte // by path
	boxes  [modelProfiles]*pluginBox
}

// pluginBox is a profile on a machine.
type pluginBox struct {
	name    string
	profile string
	live    []byte
	old     [][]byte // copies sessions may still have
	disk    Plugins
	state   State
	// news are the plugins and marketplaces the owner installed here and no
	// look published yet, gone those taken away.
	news, gone map[string]bool
	// lost are the plugins whose record went with nobody uninstalling them.
	lost map[string]bool
}

type pluginModel struct {
	t    *testing.T
	seed uint64
	r    *rand.Rand
	now  time.Time
	at   [modelMachines]*pluginStation
	base map[string][]byte // the layers as both had them last
	n    int
	log  []string
	// counts are what happened, so that the test shows it tried.
	counts map[string]int
}

func (m *pluginModel) say(format string, args ...any) {
	m.log = append(m.log, m.now.Format("02 15:04:05 ")+fmt.Sprintf(format, args...))
}

func (m *pluginModel) fail(format string, args ...any) {
	m.t.Helper()
	m.t.Fatalf("world %d: %s\n%s", m.seed, fmt.Sprintf(format, args...), strings.Join(m.log, "\n"))
}

func (m *pluginModel) paths() []string {
	return []string{"shared/settings.json", "profiles/p0/settings.json", "profiles/p1/settings.json"}
}

func (s *pluginStation) sources(m *pluginModel, b *pluginBox) Sources {
	return Sources{{Path: m.paths()[0], Data: s.layers[m.paths()[0]]},
		{Path: "profiles/" + b.profile + "/settings.json", Data: s.layers["profiles/"+b.profile+"/settings.json"]},
		{Path: "machines/0a1b/" + b.profile + "/settings.json", Data: s.layers["machines/0a1b/"+b.profile+"/settings.json"]}}
}

// change edits the file as a program that reads it and writes it whole, the
// copy before being one a session may keep.
func (m *pluginModel) change(b *pluginBox, member, name string, value any) {
	if b.live != nil {
		b.old = append(b.old, b.live)
	}
	var x map[string]any
	_ = json.Unmarshal(b.live, &x)
	if x == nil {
		x = map[string]any{}
	}
	in, _ := x[member].(map[string]any)
	if in == nil {
		in = map[string]any{}
	}
	if value == nil {
		delete(in, name)
	} else {
		in[name] = value
	}
	x[member] = in
	b.live, _ = json.Marshal(x)
}

func (b *pluginBox) plugins() map[string]any {
	var x struct {
		EnabledPlugins map[string]any `json:"enabledPlugins"`
	}
	_ = json.Unmarshal(b.live, &x)
	return x.EnabledPlugins
}

func (b *pluginBox) markets() map[string]any {
	var x struct {
		Markets map[string]any `json:"extraKnownMarketplaces"`
	}
	_ = json.Unmarshal(b.live, &x)
	return x.Markets
}

func (m *pluginModel) record(b *pluginBox, id string) {
	m.n++
	b.disk.Installed[id] = fmt.Sprint("at ", m.n)
	delete(b.disk.Left, id)
}

func (m *pluginModel) install(b *pluginBox, id string) {
	name := id[strings.Index(id, "@")+1:]
	if !b.disk.Known[name] || b.markets()[name] == nil {
		m.change(b, marketsMember, name, from(name))
		b.disk.Known[name] = true
		b.news[marketPointer(name)] = true
		delete(b.gone, marketPointer(name))
	}
	if b.disk.Installed[id] != "" && b.plugins()[id] == true {
		return // already installed, Claude Code says
	}
	m.change(b, pluginsMember, id, true)
	b.news[decl.Pointer(pluginsMember, id)] = true
	delete(b.gone, decl.Pointer(pluginsMember, id))
	if m.r.IntN(4) == 0 { // it takes long: a look may come before its record
		m.counts["slow installs"]++
		m.look(m.station(b), b)
		if b.plugins()[id] != true {
			return
		}
	}
	m.record(b, id)
}

func (m *pluginModel) uninstall(b *pluginBox, id string) {
	if b.disk.Installed[id] == "" {
		return
	}
	if b.plugins()[id] != nil {
		m.change(b, pluginsMember, id, nil)
	}
	delete(b.disk.Installed, id)
	b.disk.Left[id] = m.now
	b.gone[decl.Pointer(pluginsMember, id)] = true
	pending := false
	if b.state.Plugins != nil {
		_, pending = b.state.Plugins.Pending[decl.Pointer(pluginsMember, id)]
	}
	if b.state.Seen[decl.Pointer(pluginsMember, id)] != nil && !pending {
		// One that no look saw whole, taken away again, is nobody's secret: an
		// old copy of those minutes that comes back, with no look meanwhile, is
		// as the install it was.
		delete(b.news, decl.Pointer(pluginsMember, id))
	}
}

func (m *pluginModel) station(b *pluginBox) *pluginStation {
	for _, s := range m.at {
		if slices.Contains(s.boxes[:], b) {
			return s
		}
	}
	return nil
}

// look is one look of a profile, done whole or to a part of it.
func (m *pluginModel) look(s *pluginStation, b *pluginBox) Plan {
	in := Input{Layers: s.sources(m, b), Live: b.live, Home: home, State: b.state, Now: m.now, Policy: Policy{EmptyParts: true}, Plugins: &b.disk}
	if m.r.IntN(15) == 0 {
		in.Plugins = nil
		m.counts["records not read"]++
	}
	p, err := Look(in)
	if err != nil {
		m.fail("look at %s: %v", b.name, err)
	}
	if p.Lost() {
		return p // a person's
	}
	before, _ := Combine(in.Layers)
	for _, c := range p.Captures {
		what := fmt.Sprintf("%s captures %s: %q to %q in the %s layer", b.name, c.Pointer, c.Old, c.New, c.Level)
		m.say("%s", what)
		if !outside(c.Pointer) {
			continue
		}
		switch {
		case c.New == "" && !b.gone[c.Pointer]:
			m.fail("%s, and nobody took it away", what)
		case c.Level == Shared && c.Old == "" && !b.news[c.Pointer]:
			m.fail("%s, and nobody installed it", what)
		case c.Level == Shared && before.layers[Profile].says(c.Pointer):
			m.fail("%s, over what the profile says", what)
		case c.Level == Shared:
			m.counts["shared"]++
		case c.New == "":
			m.counts["taken away in one"]++
		}
	}
	parts := all
	if m.r.IntN(6) == 0 {
		parts = 1 + m.r.IntN(all)
		m.counts["stops"]++
	}
	if p.Begin != nil {
		b.state = onDisk(*p.Begin)
	}
	if parts > 1 {
		for l, data := range p.Layers {
			if data != nil {
				s.layers[in.Layers[l].Path] = data
			}
		}
	}
	if parts > 2 {
		// One that stopped right after its layers does not know that they have
		// it: taken back by then, it is put there again, as any capture.
		for _, c := range p.Captures {
			delete(b.news, c.Pointer)
			delete(b.gone, c.Pointer)
		}
	}
	if parts > 2 && p.Middle != nil {
		b.state = onDisk(*p.Middle)
	}
	if parts > 3 && p.Live != nil {
		b.old = append(b.old, b.live)
		b.live = p.Live
		m.say("%s is given %v", b.name, p.Wrote)
	}
	if parts > 4 {
		b.state = onDisk(p.State)
		for _, h := range p.Held {
			m.counts[string(h.Why)]++
		}
		if len(p.Held) > 0 {
			m.say("%s holds %v", b.name, held(p))
		}
	}
	// No plugin is on in a file Ruki wrote with nowhere to come from.
	if p.Live != nil && in.Plugins != nil {
		for _, ptr := range p.Wrote {
			if id, name := pluginOf(ptr); name != "" && isOn(fmt.Sprint(b.plugins()[id])) && b.plugins()[id] == true && parts > 3 && b.markets()[name] == nil {
				m.fail("%s is on in %s with no marketplace", id, b.name)
			}
		}
	}
	return p
}

// onDisk is s as it comes back from the disk.
func onDisk(s State) State {
	data, _ := json.Marshal(s)
	var out State
	_ = json.Unmarshal(data, &out)
	return out
}

// sync brings the two machines' layers together.
func (m *pluginModel) sync() {
	for _, p := range m.paths() {
		merged, err := decl.Merge(p, m.base[p], m.at[0].layers[p], m.at[1].layers[p])
		if err != nil {
			m.fail("merge %s: %v", p, err)
		}
		// A person settles what is in conflict, by one of its values.
		cs, err := decl.Conflicts(p, merged)
		if err != nil {
			m.fail("conflicts of %s: %v", p, err)
		}
		for _, c := range cs {
			m.counts["conflicts"]++
			m.say("%s %s was in conflict", p, c.Pointer)
			if merged, err = decl.Set(p, merged, c.Pointer, nil); err != nil {
				m.fail("settle %s: %v", p, err)
			}
		}
		m.base[p], m.at[0].layers[p], m.at[1].layers[p] = merged, merged, merged
	}
}

// removeForAll is `config plugins --remove`.
func (m *pluginModel) removeForAll(s *pluginStation, id string) {
	for _, p := range m.paths() {
		e, err := decl.Open(p, s.layers[p])
		if err != nil {
			m.fail("%v", err)
		}
		ptr := decl.Pointer(pluginsMember, id)
		_ = e.Set(ptr, nil)
		e.DropRemoval(ptr)
		if s.layers[p], err = e.Bytes(); err != nil {
			m.fail("%v", err)
		}
	}
}

func (m *pluginModel) step() {
	s := m.at[m.r.IntN(modelMachines)]
	b := s.boxes[m.r.IntN(modelProfiles)]
	ids := []string{"a@m", "b@m", "c@n"}
	id := ids[m.r.IntN(len(ids))]
	m.now = m.now.Add([]time.Duration{time.Minute, 7 * time.Minute, 40 * time.Minute, 5 * time.Hour, 30 * time.Hour}[m.r.IntN(5)])
	switch m.r.IntN(16) {
	case 0, 1:
		m.say("the owner installs %s in %s", id, b.name)
		m.install(b, id)
	case 2:
		m.say("the owner uninstalls %s in %s", id, b.name)
		m.uninstall(b, id)
	case 3:
		if on, ok := b.plugins()[id].(bool); ok {
			m.say("the owner turns %s in %s to %v", id, b.name, !on)
			m.change(b, pluginsMember, id, !on)
		}
	case 4, 5:
		if len(b.old) > 0 {
			i := m.r.IntN(len(b.old))
			m.say("a session saves copy %d of %s", i, b.name)
			m.counts["old copies"]++
			b.live = b.old[i]
			m.change(b, "env", "X", fmt.Sprint(m.n))
		}
	case 6:
		m.say("a session of %s starts", b.name)
		for id, on := range b.plugins() {
			if on == true && b.disk.Installed[id] == "" && b.disk.Known[id[strings.Index(id, "@")+1:]] {
				m.record(b, id)
			}
		}
		for name := range b.markets() {
			b.disk.Known[name] = true
		}
		for id := range b.lost { // it marks the files that nothing names
			if b.disk.Installed[id] == "" {
				b.disk.Left[id] = m.now
				b.gone[decl.Pointer(pluginsMember, id)] = true // as one uninstalled: accepted
			}
		}
		clear(b.lost)
	case 7:
		m.say("%s is taken out for all", id)
		m.removeForAll(s, id)
	case 8:
		if len(b.disk.Installed) > 1 {
			m.say("the records of %s are lost", b.name)
			m.counts["records lost"]++
			if b.state.Plugins != nil && len(b.state.Plugins.Installed) < 2 {
				// The only one there was, lost, is as one uninstalled: that is
				// accepted (design 38), and the notice says it.
				for id := range b.disk.Installed {
					b.gone[decl.Pointer(pluginsMember, id)] = true
				}
			}
			for id := range b.disk.Installed {
				b.lost[id] = true
			}
			b.disk.Installed = map[string]string{}
			m.whole(s, b) // a look comes before the next session, which makes some again
		}
	case 9, 10:
		m.sync()
	default:
		m.look(s, b)
	}
}

// rest lets everything that is under way end, with nobody changing anything.
func (m *pluginModel) rest() {
	for range 4 {
		m.now = m.now.Add(26 * time.Hour)
		for _, s := range m.at {
			for _, b := range s.boxes {
				m.whole(s, b)
			}
		}
		m.sync()
	}
}

// whole looks until a look is done whole, with its records read.
func (m *pluginModel) whole(s *pluginStation, b *pluginBox) Plan {
	r := m.r
	defer func() { m.r = r }()
	m.r = rand.New(steady{}) // no stop, and nothing unread
	return m.look(s, b)
}

// steady gives numbers that are none of the odd cases.
type steady struct{}

func (steady) Uint64() uint64 { return 0x9E3779B97F4A7C15 }

func newPluginModel(t *testing.T, seed uint64, counts map[string]int) *pluginModel {
	m := &pluginModel{t: t, seed: seed, r: rand.New(rand.NewPCG(seed, 38)), now: time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC), base: map[string][]byte{}, counts: counts}
	for _, p := range m.paths() {
		m.base[p], _ = decl.Normal(p, []byte("{}"))
	}
	for i := range m.at {
		m.at[i] = &pluginStation{layers: maps.Clone(m.base)}
		for j := range m.at[i].boxes {
			m.at[i].boxes[j] = &pluginBox{name: fmt.Sprintf("p%d on %d", j, i), profile: fmt.Sprintf("p%d", j), live: []byte(`{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7,"h":8}`),
				disk: Plugins{Installed: map[string]string{}, Known: map[string]bool{}, Left: map[string]time.Time{}}, news: map[string]bool{}, gone: map[string]bool{}, lost: map[string]bool{}}
		}
	}
	m.rest()
	return m
}

// worlds are the seeds of the worlds a model is tried in: the first few, and
// those that found a fault once; and thousands by hand, with RUKI_MODEL_TRIALS
// set, from RUKI_MODEL_FROM on.
func worlds(few uint64, found ...uint64) iter.Seq[uint64] {
	from, _ := strconv.ParseUint(os.Getenv("RUKI_MODEL_FROM"), 10, 32)
	if n, err := strconv.ParseUint(os.Getenv("RUKI_MODEL_TRIALS"), 10, 32); err == nil {
		few, found = n, nil
	}
	return func(yield func(uint64) bool) {
		for _, seed := range found {
			if !yield(seed) {
				return
			}
		}
		for seed := from; seed < from+few && yield(seed); seed++ {
		}
	}
}

func TestThePluginsModel(t *testing.T) {
	counts := map[string]int{}
	for seed := range worlds(20, 5895, 13637, 34897, 51772, 72001, 120830) {
		m := newPluginModel(t, seed, counts)
		for range 60 {
			m.step()
		}
		m.say("rest")
		m.rest()
		m.settledDown()
		m.oneThing()
	}
	for _, want := range []string{"shared", "taken away in one", "stops", "records not read", "records lost", "old copies", "slow installs", "conflicts",
		string(OnAgain), string(GoneAgain), string(NoMarket)} {
		if counts[want] == 0 && os.Getenv("RUKI_MODEL_TRIALS") == "" {
			t.Errorf("it never came to: %s", want)
		}
	}
	t.Log(counts)
}

// settledDown: at rest, each file has the plugins its layers say, but for what
// waits for a word, and what is off with nobody else's saying; and a look has
// nothing to do.
func (m *pluginModel) settledDown() {
	for _, s := range m.at {
		for _, b := range s.boxes {
			p := m.whole(s, b)
			if p.Live != nil || len(p.Captures) > 0 {
				m.fail("%s is not at rest: writes %v, captures %v", b.name, p.Wrote, p.Captures)
			}
			waits := held(p)
			says, _, err := Says(s.sources(m, b), home)
			if err != nil {
				m.fail("%v", err)
			}
			for _, id := range []string{"a@m", "b@m", "c@n"} {
				ptr := decl.Pointer(pluginsMember, id)
				got := ""
				if v, ok := b.plugins()[id]; ok {
					got = fmt.Sprint(v)
				}
				_, own := b.state.Kept[ptr]
				_, pending := b.state.Plugins.Pending[ptr]
				if got != says[ptr] && waits[ptr] == "" && !own && (got != turnedOff || says[ptr] != "") && !pending {
					m.fail("%s has %s as %q, its layers %q, and nothing waits", b.name, id, got, says[ptr])
				}
			}
		}
	}
}

// oneThing: from rest, one thing the owner does ends where it is to, however
// the looks fall: a plugin nobody ever had, installed in one profile, is on in
// every one; and uninstalled in one, it goes from that profile alone, on both
// machines.
func (m *pluginModel) oneThing() {
	b := m.at[m.r.IntN(modelMachines)].boxes[m.r.IntN(modelProfiles)]
	const id = "new@q"
	m.say("the owner installs %s in %s, from rest", id, b.name)
	m.install(b, id)
	for range m.r.IntN(5) {
		m.now = m.now.Add(5 * time.Minute)
		m.look(m.station(b), b)
	}
	m.rest()
	for _, s := range m.at {
		for _, o := range s.boxes {
			if o.plugins()[id] != true {
				m.fail("%s has not %s: %v", o.name, id, o.plugins())
			}
			if o.disk.Installed[id] == "" {
				m.record(o, id) // a session started there since
				o.disk.Known["q"] = true
			}
		}
	}
	m.rest()
	m.say("the owner uninstalls %s in %s, from rest", id, b.name)
	m.uninstall(b, id)
	for range m.r.IntN(5) {
		m.now = m.now.Add(5 * time.Minute)
		m.look(m.station(b), b)
	}
	m.rest()
	for _, s := range m.at {
		for _, o := range s.boxes {
			if has := o.plugins()[id] == true; has != (o.profile != b.profile) {
				m.fail("%s has %s: %v", o.name, id, has)
			}
		}
	}
}
