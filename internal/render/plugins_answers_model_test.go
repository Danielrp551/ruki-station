package render

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/decl"
)

// answering is the model with what it leaves out: answers, machines that ask
// first, a marketplace taken out, its source and its trust changed, folders,
// and records made again.
type answering struct {
	*pluginModel
	policy map[*pluginBox]Policy
	places [modelMachines]map[string]Folder
	free   bool // the test looks for other things than what is published
}

func newAnswering(m *pluginModel) *answering {
	a := &answering{pluginModel: m, policy: map[*pluginBox]Policy{}}
	a.places = [modelMachines]map[string]Folder{{`C:\src\f`: Everywhere, `D:\f`: Here, `E:\f`: Missing, `N:\f`: Never}, {`C:\src\f`: Everywhere, `D:\f`: Missing, `E:\f`: Here, `N:\f`: Never}}
	return a
}

func (a *answering) input(s *pluginStation, b *pluginBox) Input {
	p := a.policy[b]
	p.EmptyParts = true
	disk := b.disk
	i := slices.Index(a.at[:], s)
	disk.Folder = func(path string) Folder { return a.places[i][path] }
	return Input{Layers: s.sources(a.pluginModel, b), Live: b.live, Home: home, State: b.state, Now: a.now, Policy: p, Plugins: &disk}
}

func (a *answering) do(s *pluginStation, b *pluginBox, in Input, p Plan, parts int) {
	m := a.pluginModel
	for _, c := range p.Captures {
		what := fmt.Sprintf("%s captures %s: %q to %q in the %s layer", b.name, c.Pointer, c.Old, c.New, c.Level)
		m.say("%s (parts %d)", what, parts)
		if a.free || len(in.Policy.Take) > 0 || !outside(c.Pointer) {
			continue
		}
		if c.New == "" && !b.gone[c.Pointer] {
			m.fail("%s, and nobody took it away", what)
		}
		if c.Level == Shared && c.Old == "" && !b.news[c.Pointer] {
			m.fail("%s, and nobody installed it", what)
		}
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
		for _, c := range p.Captures {
			delete(b.news, c.Pointer)
			delete(b.gone, c.Pointer)
		}
		if p.Middle != nil {
			b.state = onDisk(*p.Middle)
		}
	}
	if parts > 3 && p.Live != nil {
		b.old = append(b.old, b.live)
		b.live = p.Live
		m.say("%s is given %v", b.name, p.Wrote)
	}
	if parts > 4 {
		b.state = onDisk(p.State)
		if len(p.Held) > 0 {
			m.say("%s holds %v", b.name, held(p))
		}
	}
}

func (a *answering) glance(s *pluginStation, b *pluginBox, odd bool) Plan {
	in := a.input(s, b)
	parts := all
	if odd && a.r.IntN(12) == 0 {
		in.Plugins = nil
	}
	if odd && a.r.IntN(6) == 0 {
		parts = 1 + a.r.IntN(all)
	}
	p, err := Look(in)
	if err != nil {
		a.fail("look at %s: %v", b.name, err)
	}
	if p.Lost() {
		a.counts["lost"]++
		return p
	}
	a.do(s, b, in, p, parts)
	return p
}

// answer answers one thing that waits, or is kept, and says what became of it.
func (a *answering) answer(s *pluginStation, b *pluginBox, rest bool) bool {
	in := a.input(s, b)
	p, err := Look(in)
	if err != nil {
		a.fail("%v", err)
	}
	ask := p.Held
	if !rest {
		ask = slices.Concat(p.Held, p.Kept)
	}
	if len(ask) == 0 {
		return false
	}
	h := ask[a.r.IntN(len(ask))]
	t := Take(1 + a.r.IntN(3))
	in.Policy.Take = map[string]Take{h.ID(): t}
	q, err := Look(in)
	if errors.Is(err, ErrTake) {
		a.fail("%s: no answer for %s (%s)", b.name, h.Pointer, h.Why)
	} else if err != nil {
		a.fail("%v", err)
	}
	a.say("the owner answers %d for %s in %s (%s), untaken %v", t, h.Pointer, b.name, h.Why, q.Untaken)
	a.counts["answers"]++
	if q.Lost() {
		return false
	}
	a.do(s, b, in, q, all)
	again, err := Look(a.input(s, b))
	if err != nil {
		a.fail("%v", err)
	}
	if len(q.Untaken) == 0 {
		for _, o := range again.Held {
			if o.Pointer == h.Pointer {
				a.counts["asked again: "+string(h.Why)+" -> "+string(o.Why)+fmt.Sprint(" ", t)]++
				if o.ID() == h.ID() {
					a.fail("%s: %s is asked again as it was (%s), take %d", b.name, h.Pointer, o.Why, t)
				}
			}
		}
	} else {
		a.counts["untaken "+string(h.Why)+": "+string(q.Untaken[0].Why)+fmt.Sprint(" ", t)]++
	}
	return true
}

func (a *answering) dropMarket(b *pluginBox, name string) {
	if !b.disk.Known[name] {
		return
	}
	for _, id := range []string{"a@m", "b@m", "c@n", "d@f"} {
		if id[2:] == name {
			a.uninstall(b, id)
		}
	}
	if b.markets()[name] != nil {
		a.change(b, marketsMember, name, nil)
	}
	delete(b.disk.Known, name)
	b.gone[marketPointer(name)] = true
	pending := false
	if b.state.Plugins != nil {
		_, pending = b.state.Plugins.Pending[marketPointer(name)]
	}
	if b.state.Seen[marketPointer(name)] != nil && !pending {
		delete(b.news, marketPointer(name)) // as the model has it of a plugin
	}
}

func (a *answering) more() {
	s := a.at[a.r.IntN(modelMachines)]
	b := s.boxes[a.r.IntN(modelProfiles)]
	name := []string{"m", "n", "f"}[a.r.IntN(3)]
	a.now = a.now.Add([]time.Duration{time.Minute, 7 * time.Minute, 40 * time.Minute, 5 * time.Hour, 30 * time.Hour}[a.r.IntN(5)])
	switch a.r.IntN(12) {
	case 0, 1, 2:
		a.answer(s, b, false)
	case 3:
		a.say("the owner takes the marketplace %s out in %s", name, b.name)
		a.dropMarket(b, name)
	case 4: // --trust
		for _, p := range a.paths() {
			l, err := decl.Read(p, s.layers[p])
			if err != nil {
				a.fail("%v", err)
			}
			if l.Units[marketPointer(name)] == "" {
				continue
			}
			on := a.r.IntN(2) == 0
			a.say("trust of %s: %v", name, on)
			v := fmt.Sprintf(`{"autoUpdate":%v,"source":%s}`, on, readMarket(l.Units[marketPointer(name)]).source)
			if s.layers[p], err = decl.Set(p, s.layers[p], marketPointer(name), []byte(v)); err != nil {
				a.fail("%v", err)
			}
		}
	case 5:
		p := a.paths()[0]
		l, _ := decl.Read(p, s.layers[p])
		if l.Units[marketPointer(name)] != "" && name != "f" {
			a.say("the group moves %s", name)
			s.layers[p], _ = decl.Set(p, s.layers[p], marketPointer(name), fmt.Appendf(nil, `{"source":{"repo":"o/%s%d","source":"github"}}`, name, a.r.IntN(3)))
		}
	case 6:
		q := a.policy[b]
		q.HoldWidening, q.HoldReceived = a.r.IntN(4) == 0, a.r.IntN(4) == 0
		a.policy[b] = q
	case 7: // a marketplace that is a folder, and its plugin
		a.say("the owner adds the folder in %s", b.name)
		if !b.disk.Known["f"] || b.markets()["f"] == nil {
			a.change(b, marketsMember, "f", map[string]any{"source": map[string]any{"source": "directory", "path": []string{`C:\src\f`, []string{`D:\f`, `E:\f`}[slices.Index(a.at[:], s)], `N:\f`}[a.r.IntN(3)]}})
			b.disk.Known["f"] = true
			b.news[marketPointer("f")] = true
			delete(b.gone, marketPointer("f"))
		}
		if b.disk.Installed["d@f"] == "" || b.plugins()["d@f"] != true {
			a.change(b, pluginsMember, "d@f", true)
			b.news[decl.Pointer(pluginsMember, "d@f")] = true
			delete(b.gone, decl.Pointer(pluginsMember, "d@f"))
			a.record(b, "d@f")
		}
	case 8:
		a.change(b, "env", "X", fmt.Sprint(a.n, a.r.IntN(100)))
	case 9:
		a.say("the records of %s are made again", b.name)
		a.counts["made again"]++
		for id := range b.disk.Installed {
			if a.r.IntN(2) == 0 {
				delete(b.disk.Installed, id)
			}
		}
		b.disk.Aside = append(slices.Clone(b.disk.Aside), fmt.Sprint("installed_plugins.unreadable.", a.n, len(b.disk.Aside)))
	default:
		a.glance(s, b, true)
	}
}

func TestThePluginsModelWithAnswers(t *testing.T) {
	counts := map[string]int{}
	for seed := range worlds(10, 6821) {
		a := newAnswering(newPluginModel(t, seed, counts))
		m := a.pluginModel
		for range 60 {
			if m.r.IntN(2) == 0 {
				a.more()
			} else {
				a.plain()
			}
		}
		a.say("rest")
		// Everything is answered, and then nothing waits.
		for round := range 12 {
			waits := 0
			for _, s := range m.at {
				for _, b := range s.boxes {
					m.now = m.now.Add(26 * time.Hour)
					a.glance(s, b, false)
					for range 12 {
						if !a.answer(s, b, true) {
							break
						}
					}
					p, err := Look(a.input(s, b))
					if err != nil {
						m.fail("%v", err)
					}
					waits += len(p.Held)
				}
			}
			m.sync()
			if waits == 0 && round > 3 {
				break
			}
			if round == 11 {
				m.fail("something is asked for ever")
			}
		}
	}
	for _, k := range slices.Sorted(maps.Keys(counts)) {
		t.Logf("%6d %s", counts[k], k)
	}
}

// plain is one step of the model as it is, with this one's looks.
func (a *answering) plain() {
	m := a.pluginModel
	s := m.at[m.r.IntN(modelMachines)]
	b := s.boxes[m.r.IntN(modelProfiles)]
	ids := []string{"a@m", "b@m", "c@n"}
	id := ids[m.r.IntN(len(ids))]
	m.now = m.now.Add([]time.Duration{time.Minute, 7 * time.Minute, 40 * time.Minute, 5 * time.Hour, 30 * time.Hour}[m.r.IntN(5)])
	switch m.r.IntN(14) {
	case 0, 1:
		name := id[2:]
		if !b.disk.Known[name] || b.markets()[name] == nil {
			m.change(b, marketsMember, name, from(name))
			b.disk.Known[name] = true
			b.news[marketPointer(name)] = true
			delete(b.gone, marketPointer(name))
		}
		if b.disk.Installed[id] == "" || b.plugins()[id] != true {
			m.say("the owner installs %s in %s", id, b.name)
			m.change(b, pluginsMember, id, true)
			b.news[decl.Pointer(pluginsMember, id)] = true
			delete(b.gone, decl.Pointer(pluginsMember, id))
			m.record(b, id)
		}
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
			b.live = b.old[i]
			m.change(b, "env", "X", fmt.Sprint(m.n))
		}
	case 6:
		m.say("a session of %s starts", b.name)
		for id, on := range b.plugins() {
			if on == true && b.disk.Installed[id] == "" && b.disk.Known[id[2:]] {
				m.record(b, id)
			}
		}
		for name := range b.markets() {
			b.disk.Known[name] = true
		}
	case 7:
		m.say("%s is taken out for all", id)
		m.removeForAll(s, id)
	case 8, 9:
		m.sync()
	default:
		a.glance(s, b, true)
	}
}

// From rest, with nothing held, the owner does one to three things in one profile, with no old copy about. At the end each
// is in the file as they left it, or waits for a word.
func TestWhatTheOwnerDidStays(t *testing.T) {
	lost := map[string]int{}
	first := map[string]string{}
	for seed := range worlds(30, 5193, 22093, 25738, 41454, 47769) {
		a := newAnswering(newPluginModel(t, seed, map[string]int{}))
		m := a.pluginModel
		for range 12 {
			if m.r.IntN(4) == 0 {
				a.more()
			} else {
				a.plain()
			}
		}
		clear(a.policy)
		a.free = true
		for range 5 {
			for _, s := range m.at {
				for _, b := range s.boxes {
					m.now = m.now.Add(26 * time.Hour)
					a.glance(s, b, false)
					for range 12 {
						if !a.answer(s, b, true) {
							break
						}
					}
				}
			}
			m.sync()
		}
		s := m.at[m.r.IntN(modelMachines)]
		b := s.boxes[m.r.IntN(modelProfiles)]
		m.say("AT REST: %s has %s\n  records %v known %v\n  layers %s | %s", b.name, b.live, b.disk.Installed, b.disk.Known, s.layers["shared/settings.json"], s.layers["profiles/"+b.profile+"/settings.json"])
		did := []string{}
		// One kept here while the group says otherwise goes back to what the
		// group says when it changes, as any setting kept.
		own := maps.Clone(b.state.Kept)
		for range 1 + m.r.IntN(3) {
			id := []string{"a@m", "b@m", "c@n"}[m.r.IntN(3)]
			switch m.r.IntN(6) {
			case 0, 1:
				if b.disk.Installed[id] == "" || b.plugins()[id] != true {
					if name := id[2:]; b.markets()[name] == nil {
						m.change(b, marketsMember, name, from(name))
						b.disk.Known[name] = true
					}
					m.change(b, pluginsMember, id, true)
					m.record(b, id)
					did = append(did, "install "+id)
				}
			case 2, 3:
				if b.disk.Installed[id] != "" && b.plugins()[id] != nil {
					m.uninstall(b, id)
					did = append(did, "uninstall "+id)
				}
			case 4:
				if on, ok := b.plugins()[id].(bool); ok {
					m.change(b, pluginsMember, id, !on)
					did = append(did, fmt.Sprintf("turn %s %v", id, !on))
				}
			case 5:
				if b.disk.Known[id[2:]] {
					a.dropMarket(b, id[2:])
					did = append(did, "drop "+id[2:])
				}
			}
			if m.r.IntN(3) == 0 {
				m.now = m.now.Add(5 * time.Minute)
				a.glance(s, b, true)
				did = append(did, "look")
			}
		}
		m.say("DID %v", did)
		wants, markets := maps.Clone(b.plugins()), maps.Clone(b.markets())
		waited := map[string]Why{}
		note := func(p Plan) {
			for ptr, why := range held(p) {
				waited[ptr] = why
			}
		}
		for range m.r.IntN(4) {
			m.now = m.now.Add(5 * time.Minute)
			note(a.glance(s, b, true))
		}
		for range 3 {
			m.now = m.now.Add(26 * time.Hour)
			note(a.glance(s, b, false))
		}
		check := func(ptr string, had, has any) {
			if _, kept := own[nameOf(ptr)]; kept || fmt.Sprint(had) == fmt.Sprint(has) || waited[ptr] != "" {
				return
			}
			kind := fmt.Sprintf("%s: the owner left %v, it is %v", strings.SplitN(ptr, "/", 3)[1], had != nil && had != false, has != nil && has != false)
			if lost[kind]++; first[kind] == "" {
				first[kind] = fmt.Sprintf("world %d, %s\n%s", seed, ptr, strings.Join(m.log[max(0, len(m.log)-14):], "\n"))
			}
		}
		for _, id := range []string{"a@m", "b@m", "c@n", "d@f"} {
			check("/enabledPlugins/"+id, wants[id], b.plugins()[id])
		}
		for _, name := range []string{"m", "n", "f"} {
			check(marketPointer(name), markets[name], b.markets()[name])
		}
	}
	for _, k := range slices.Sorted(maps.Keys(lost)) {
		t.Errorf("%d times: %s\nfirst: %s", lost[k], k, first[k])
	}
}
