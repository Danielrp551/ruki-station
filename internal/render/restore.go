package render

import (
	"errors"
	"maps"
	"slices"
)

// Restored is a settings file made again.
type Restored struct {
	// Live is the file. Missing are what it held and no copy has, and Dropped
	// what is there now and is not in it any more, as they may be said.
	Live             []byte
	Missing, Dropped []string
	// State is what to remember of it.
	State State
}

// ErrNoCopy reports copies of a settings file none of which reads.
var ErrNoCopy = errors.New("render: no copy of the settings file reads")

// Restore makes a settings file again as the last look left it, for one that
// does not read, is gone, or lost most of what it held (design 35, "Damage
// and repair"), from the one there is and copies of it, the newest first.
// Each setting, rule and handler the state remembers is looked for in all of
// them, in what was last applied and in what was being captured, by its
// digest; what it does not remember had gone by then, and stays so. With
// since, what the file got after that look stays in it: for one that lost
// the rest. Nothing is decided here: what the group changed since, and what
// waits, is the next look's, which finds the file it expects. With no copy
// that reads, alone makes what was applied, and nothing else.
func Restore(in Input, copies [][]byte, alone, since bool) (Restored, error) {
	k := &look{in: in, now: in.Now.Unix(), next: in.State.clone()}
	if in.State.Base == nil && in.Adopted != nil {
		if err := k.start(); err != nil {
			return Restored{}, err
		}
	}
	m := &mend{in: in, s: k.next, values: Values{}, events: Values{}, apart: Values{}, missing: map[string]bool{}}
	now, reads := m.read(in.Live)
	for _, data := range copies {
		m.read(data)
	}
	switch {
	case len(m.files) == 0 && (!alone || m.s.Base == nil): // nor is there what was applied
		return Restored{}, ErrNoCopy
	case len(m.files) > 0 && m.s.Base == nil:
		return Restored{Live: m.raws[0], State: in.State}, nil // never looked at: the copy is all there is
	}
	m.remembered()
	if reads && since {
		m.keep(now)
	}
	made, err := m.write()
	if err != nil {
		return Restored{}, err
	}
	out := Restored{Live: made, Missing: slices.Sorted(maps.Keys(m.missing)), State: m.s}
	if reads {
		out.Dropped = m.dropped(now)
	}
	if in.State.Base == nil {
		out.State = in.State // the first look is still to come
	}
	return out, nil
}

// Lost tells whether a plan was made over a file that lost most of what it
// held.
func (p Plan) Lost() bool { return len(p.Gone) > 0 }

// lose forgets what was remembered of a setting no copy has.
func (s *State) lose(name string) {
	delete(s.Last, name)
	delete(s.Kept, name)
	delete(s.Held, name)
}

// mend is a settings file being made again.
type mend struct {
	in Input
	s  State
	// files are those that read, and raws what each is.
	files []live
	raws  [][]byte
	// values are the settings and rules it is to hold, events each event's
	// hooks, whole, and apart what is not compared, as written.
	values, events, apart Values
	missing               map[string]bool
}

// read takes in a settings file, or a copy of one, if it reads.
func (m *mend) read(data []byte) (live, bool) {
	if data == nil {
		return live{}, false
	}
	l, err := readFile(data, m.in.Home, m.in.Policy.Ours, m.s.Plugins != nil, m.s.Base)
	if err != nil {
		return live{}, false
	}
	m.files, m.raws = append(m.files, l), append(m.raws, data)
	return l, true
}

// asWritten is what a file holds that is not compared, as written.
func (l live) asWritten() Values {
	out := Values{}
	maps.Copy(out, l.outside)
	for ptr, v := range l.apart {
		if l.hooks[ptr] == "" {
			out[ptr] = v
		}
	}
	return out
}

// captured is what a plan that stopped was putting in the layers, as a file:
// no copy may have it yet.
func (m *mend) captured() live {
	l := live{values: Values{}, hooks: Values{}, left: map[string][]leftOut{}}
	for ptr, v := range m.s.Doing {
		l.values[ptr] = v
		if isHooks(ptr) {
			l.hooks[ptr] = v
			if kept, left, odd, err := split(v, m.in.Policy.Ours, m.s.Base[ptr]); err == nil && !odd {
				l.values[ptr], l.left[ptr] = kept, left
			}
		}
	}
	return l
}

// remembered finds what the state says the file held.
func (m *mend) remembered() {
	empty := Values{}
	for list := range emptyLists {
		empty[list] = emptyList
	}
	sources := append(slices.Clone(m.files), m.captured(), live{values: m.s.Base}, live{values: empty})
	type is struct{ name, digest string }
	found, events, apart := map[is][2]string{}, map[is][2]string{}, map[is][2]string{}
	for _, f := range sources {
		for into, values := range map[*map[is][2]string]Values{&found: f.values, &events: f.hooks, &apart: f.asWritten()} {
			for ptr, v := range values {
				(*into)[is{nameOf(ptr), digest(v)}] = [2]string{ptr, v}
			}
		}
	}
	// value is what the file had of a setting, or what was applied last, as
	// before the change made here, when no copy has that.
	value := func(name string) (ptr, v string) {
		if f, ok := found[is{name, m.s.Last[name]}]; ok {
			return f[0], f[1]
		}
		m.missing[sayName(name)] = true
		m.s.lose(name)
		for ptr, v := range m.s.Base {
			if nameOf(ptr) == name && v != untold {
				m.s.Last[name] = digest(v)
				return ptr, v
			}
		}
		return "", ""
	}
	inParts := map[string]bool{} // the events no copy has whole
	for _, name := range slices.Sorted(maps.Keys(m.s.Last)) {
		if isHooks(name) {
			inParts[name] = true
		} else if ptr, v := value(name); v != "" {
			m.values[ptr] = v
		}
	}
	for ptr := range m.s.Left {
		inParts[ptr] = true
	}
	for _, name := range slices.Sorted(maps.Keys(m.s.Apart)) {
		if f, ok := events[is{name, m.s.Apart[name]}]; ok {
			m.events[name] = f[1]
			delete(inParts, name)
		} else if f, ok = apart[is{name, m.s.Apart[name]}]; ok {
			m.apart[f[0]] = f[1]
		} else if !inParts[name] {
			m.missing[sayName(name)] = true
		}
	}
	for _, ptr := range slices.Sorted(maps.Keys(inParts)) {
		kept := ""
		if m.s.Last[ptr] != "" {
			_, kept = value(ptr)
		}
		var parts []leftOut
		for _, id := range m.s.Left[ptr] {
			if l, ok := partOf(sources, ptr, id); ok {
				parts = append(parts, l)
				continue
			}
			m.missing[Name(ptr)+", a handler"] = true
			m.s.KeptHooks[ptr] = slices.DeleteFunc(slices.Clone(m.s.KeptHooks[ptr]), func(k string) bool { return k == id })
		}
		if v := putBack(kept, parts); v != "" {
			m.events[ptr] = v
		}
	}
}

// partOf is the part of an event's hooks that id names, left out of any of
// files.
func partOf(files []live, ptr, id string) (leftOut, bool) {
	for _, f := range files {
		if i := slices.IndexFunc(f.left[ptr], func(l leftOut) bool { return l.id() == id }); i >= 0 {
			return f.left[ptr][i], true
		}
	}
	return leftOut{}, false
}

// partsOf are the handlers of an event, each by itself, but those in but.
func partsOf(event, but string) []leftOut {
	has := map[string]bool{}
	if but != "" {
		for _, l := range partsOf(but, "") {
			has[l.id()] = true
		}
	}
	var out []leftOut
	groups, _ := groupsOf(event)
	for _, g := range groups {
		parts := []leftOut{{whole: g.whole}}
		if g.whole == "" {
			parts = nil
			for _, h := range g.handlers {
				parts = append(parts, leftOut{rest: g.rest, handler: h})
			}
		}
		for _, l := range parts {
			if !has[l.id()] {
				out = append(out, l)
			}
		}
	}
	return out
}

// keep keeps what the file there is now has.
func (m *mend) keep(now live) {
	for ptr, v := range now.values {
		if !isHooks(ptr) {
			m.values[ptr] = v
			delete(m.apart, ptr)
		}
	}
	for ptr, v := range now.hooks {
		if m.events[ptr] == "" || now.apart[ptr] != "" {
			m.events[ptr] = v
		} else {
			m.events[ptr] = putBack(m.events[ptr], partsOf(v, m.events[ptr])) // beside what it lost
		}
		delete(m.apart, ptr)
	}
	for ptr, v := range now.asWritten() {
		m.apart[ptr] = v
		delete(m.values, ptr)
		delete(m.events, ptr)
	}
}

// write makes the file, over the one that has most of it, the newest of
// those, so that the order of it all stays as there.
func (m *mend) write() ([]byte, error) {
	for list := range emptyLists {
		if m.values.rule(list) || m.apart.rule(list) {
			delete(m.values, list) // a list with a rule in it is not one left with none
		}
	}
	var raw []byte
	base, best := live{}, -1
	for i, f := range m.files {
		if n := -len(m.differ(f)); raw == nil || n > best {
			base, raw, best = f, m.raws[i], n
		}
	}
	// What is not compared is written as it was, whatever names a home.
	compared, asIs := newEdit(), newEdit()
	for ptr := range m.differ(base) {
		switch {
		case m.apart[ptr] != "", base.outside[ptr] != "":
			asIs.set(ptr, m.apart[ptr])
		case isHooks(ptr):
			compared.Units[ptr] = m.events[ptr]
		case m.values[ptr] == "" && base.apart[ptr] != "":
			asIs.set(ptr, "")
		default:
			compared.set(ptr, m.values[ptr])
		}
	}
	for _, e := range []struct {
		Edit
		home Home
	}{{compared, m.in.Home}, {asIs, verbatim{}}} {
		if len(e.Units)+len(e.Lists) == 0 && raw != nil {
			continue
		}
		for list, l := range e.Lists {
			l.Keep = m.values[list] == emptyList
			e.Lists[list] = l
		}
		var err error
		if raw, err = Patch(raw, e.Edit, e.home); err != nil {
			return nil, err
		}
	}
	made, err := readFile(raw, m.in.Home, m.in.Policy.Ours, m.s.Plugins != nil, m.s.Base)
	if err != nil || len(m.differ(made)) > 0 {
		return nil, errors.New("render: the settings file made again does not hold what was meant, so it is not written")
	}
	return raw, nil
}

// differ are the pointers of what l has otherwise than the file that is
// being made is to have.
func (m *mend) differ(l live) map[string]bool {
	out := map[string]bool{}
	for i, c := range [][2]Values{{l.values, m.values}, {l.hooks, m.events}, {l.asWritten(), m.apart}} {
		for _, ptr := range keys(c[0], c[1]) {
			if i == 0 && isHooks(ptr) {
				continue // what is compared of an event is of its whole
			}
			if !same(c[0][ptr], c[1][ptr]) {
				out[ptr] = true
			}
		}
	}
	return out
}

// dropped names what the file there was has, and the one made does not.
func (m *mend) dropped(now live) []string {
	names := map[string]bool{}
	for _, c := range [][2]Values{{now.values, m.values}, {now.asWritten(), m.apart}} {
		for ptr, v := range c[0] {
			if (!isHooks(ptr) || now.hooks[ptr] == "") && !emptyLists[ptr] && !same(v, c[1][ptr]) {
				names[Name(ptr)] = true
			}
		}
	}
	for ptr, v := range now.hooks {
		if v != m.events[ptr] && (m.events[ptr] == "" || len(partsOf(v, m.events[ptr])) > 0) {
			names[Name(ptr)+", a handler"] = true
		}
	}
	return slices.Sorted(maps.Keys(names))
}

// verbatim is a home nothing is written by.
type verbatim struct{}

func (verbatim) Tokenize(text string) string { return text }
func (verbatim) Render(text string) string   { return text }

func newEdit() Edit { return Edit{Units: map[string]string{}, Lists: map[string]ListEdit{}} }

// set makes the setting, the rule or the empty list at ptr v, "" for none.
func (e Edit) set(ptr, v string) {
	set, element, rule := listOf(ptr)
	switch {
	case emptyLists[ptr]:
		l := e.Lists[ptr] // kept empty, or gone
		e.Lists[ptr] = l
	case !rule:
		e.Units[ptr] = v
	case v == "":
		l := e.Lists[set]
		l.Remove = append(l.Remove, element)
		e.Lists[set] = l
	default:
		l := e.Lists[set]
		l.Add = append(l.Add, element)
		e.Lists[set] = l
	}
}
