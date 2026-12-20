package render

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/decl"
)

// Policy is what a machine or a person chose.
type Policy struct {
	// HoldWidening and HoldReceived make what widens a profile wait for the
	// owner (D14e-23, D14e-24): changed here, and arrived from the group.
	HoldWidening, HoldReceived bool
	// EmptyParts says that every machine of the group runs a release that
	// keeps what is empty in a setting (design 35, S8).
	EmptyParts bool
	// Take are the owner's answers, by what is held (Held.ID). One for
	// nothing held now is ErrTake, and nothing is done.
	Take map[string]Take
	// Ours tells a handler of hooks that is Ruki's own, by its canonical
	// JSON: it is neither compared nor captured.
	Ours func(handler string) bool
	// Unfit are what may not be written into the file, by pointer, and why:
	// what Claude Code says it would refuse (NotHere), or what it could not
	// be asked about (Unchecked). Each waits for that.
	Unfit map[string]Why
}

// Input is what a look is made of.
type Input struct {
	Layers Sources
	// Live is the settings file's bytes, nil when there is none.
	Live  []byte
	Home  Home
	State State
	// Adopted are the layers as this machine first published them, when it is
	// the machine that adopted the profile: a first look's base. Nil for a
	// machine that joins the profile.
	Adopted *Sources
	// Plugins are the profile's records of its plugins. Nil when they do not
	// read: its plugins and marketplaces are left as they are, unsaid.
	Plugins *Plugins
	Now     time.Time
	Policy  Policy
}

// Capture is a change of the app's that goes into a layer.
type Capture struct {
	// Pointer is the setting's or the rule's: to be said by Name alone.
	Pointer  string
	Level    Level
	Old, New string // canonical, "" for none; inList for an element
	// Both is set for a rule taken out of the profile's layer and of this
	// machine's: Level is the first.
	Both bool
}

// levels are the layers it went into.
func (c Capture) levels() []Level {
	if c.Both {
		return []Level{Profile, Machine}
	}
	return []Level{c.Level}
}

// Plan is what a look found to do. Nothing of it is done. Done, it goes in
// this order, so that a stop anywhere, and a file that is not quiet when it
// is to be written, is taken up by the next look: Begin is saved, the layers
// are written, Middle is saved, the file is written, State is saved.
type Plan struct {
	// Begin is what to remember before the layers are written: what goes into
	// them. Nil when nothing does.
	Begin *State
	// Layers are the layers' files to write, by level, nil for one that
	// stays, and Captures what goes into them.
	Layers   [levels][]byte
	Captures []Capture
	// Middle is what to remember before the file is written: that the layers
	// have what went into them, and what of the group's the file is about to
	// be given. Nil when neither is to be written.
	Middle *State
	// Live is the settings file to write, nil when it stays as it is, and
	// Wrote the pointers it changes (said by Name alone).
	Live  []byte
	Wrote []string
	// Held are the changes that wait. Kept are the settings, rules and
	// handlers that stay this file's own, which an answer may take too.
	// Untaken are the answers that could not be done, each with why: what
	// they were for stays as it was.
	Held, Kept, Untaken []Held
	// Apart are the settings and rules that cannot be compared, and are left
	// as they are (said by Name alone).
	Apart []string
	// Resumed are the pointers of what a plan that stopped had put in the
	// layers already, with nobody told (said by Name alone).
	Resumed []string
	// Gone are what a file that lost most of what it held has not any more, as
	// they may be said. Nothing else of such a plan is to be done: Held is the
	// loss alone (Lost), and State what was remembered before it.
	Gone []string
	// Met is set on a profile's first look.
	Met bool
	// State is what to remember once the plan is done.
	State State
}

// Look compares what the layers declare, what the file holds and what was
// last applied, and says what to do (design 35, "The three ways").
func Look(in Input) (Plan, error) {
	d, err := Combine(in.Layers)
	if err != nil {
		return Plan{}, err
	}
	k := &look{in: in, now: in.Now.Unix(), next: in.State.clone(), write: map[string]string{}, arrived: map[string]bool{}, mended: map[string]string{}, src: in.Layers, d: d}
	k.setLayers(d)
	k.declared, _ = compared(k.without(d.values()), in.Home)
	if k.plugins() && k.next.Plugins == nil {
		k.next.Plugins = (&Settled{}).clone()
	}
	k.next.forgetTheFuture(k.now)
	k.met = in.State.Base == nil || in.State.Meeting
	if in.State.Base == nil {
		if err := k.start(); err != nil {
			return Plan{}, err
		}
	}
	if err := k.read(); err != nil {
		return Plan{}, err
	}
	if len(k.next.Doing)+len(k.next.Giving) > 0 {
		k.resume()
		if err := k.read(); err != nil { // an event's hooks, by what it turned out to have
			return Plan{}, err
		}
	}
	if in.State.Base == nil {
		k.meet()
	}
	k.begin, k.found = k.next.clone(), k.live
	k.found.values, k.found.left = maps.Clone(k.live.values), maps.Clone(k.live.left)
	if h, gone := k.lose(); len(gone) > 0 {
		t, ok := in.Policy.Take[h.ID()]
		switch {
		case ok && t == TakeLive:
			k.meant, k.in.Policy.Take = true, maps.Clone(in.Policy.Take)
			delete(k.in.Policy.Take, h.ID())
		case !ok && len(in.Policy.Take) > 0:
			return Plan{}, ErrTake
		default:
			p := Plan{Held: []Held{h}, Gone: gone, Resumed: slices.Sorted(slices.Values(k.resumed)), Met: k.met, State: in.State}
			if ok {
				h.Why = Repairs
				p.Untaken = []Held{h}
			}
			return p, nil
		}
	}
	k.stale()
	for _, ptr := range k.pointers() {
		if listKey(ptr) == "" {
			k.judge(ptr)
		}
	}
	for _, list := range slices.Sorted(maps.Keys(emptyLists)) {
		k.judgeList(list)
	}
	k.handlers()
	k.place()
	if err := k.answer(); err != nil {
		return Plan{}, err
	}
	k.emptied()
	return k.finish(), nil
}

// look is one look.
type look struct {
	in   Input
	now  int64
	d    Desired
	live live
	// declared are what the layers say, as it is compared. known are what an
	// event's hooks are read with: what they hold is compared whatever it
	// looks like.
	declared Values
	known    []Values
	met      bool
	// found is the file as it was read, whatever an answer takes of it. meant
	// is set when the owner said that what a file lost, it lost for good.
	found live
	meant bool
	// next is what to remember, and begin what was, but for what a plan that
	// stopped had done. due is what that plan had decided and not done yet, of
	// what neither side changed since.
	next, begin State
	due         map[string]verdict
	resumed     []string
	// write are the pointers whose declared value goes into the file, each
	// with the base it had, and arrived the names of those the group changed.
	write   map[string]string
	arrived map[string]bool
	held    []Held
	// answered are the settings an answer is being done for, and untaken the
	// answers that could not be.
	answered map[string]answered
	untaken  []Held
	// back are the settings of a stale save's pattern, or of many gone at
	// once (pattern), each with whether this look writes it again.
	back    map[string]bool
	pattern Why
	// mended are the plugins this look writes again, by pointer, each with
	// what is remembered of it.
	mended map[string]string
	// captures are those to place; placed, the ones in src, the layers with
	// them, which combined give cur. spelled are the pointers this machine
	// compares, by how cur has them, where that is not the same.
	captures, placed []Capture
	// unplaced are those the layers could not have, which wait for that.
	unplaced []Capture
	src      Sources
	cur      Desired
	spelled  map[string][]string
	// level is the layer a change goes into, when it is not the one that
	// would decide it (PutBack).
	level *Level
}

// answered is a setting as it was before its answer.
type answered struct {
	held Held
	kept Keep
	own  bool // it was the file's own, kept
}

// untake leaves the setting at ptr as it was before its answer, which could
// not be done.
func (k *look) untake(ptr string, why Why) {
	a := k.answered[ptr]
	delete(k.answered, ptr)
	if a.own {
		k.next.Kept[nameOf(ptr)] = a.kept
	}
	k.refuse(a.held, why)
}

// refuse leaves h waiting, or kept, and says why its answer was not done.
func (k *look) refuse(h Held, why Why) {
	if !h.own() {
		k.held = append(k.held, h)
	}
	h.Why = why
	k.untaken = append(k.untaken, h)
}

// setLayers makes d what the layers say now.
func (k *look) setLayers(d Desired) {
	k.cur = d
	_, k.spelled = compared(d.values(), k.in.Home)
}

// start makes the base of a profile's first look (design 35, "First
// meeting"): what the machine that adopted it published then, which its file
// held. A machine that joins the profile has none.
func (k *look) start() error {
	k.next.Base, k.next.Meeting, k.next.Adopted = Values{}, true, k.in.Adopted != nil
	if k.in.Adopted == nil {
		return nil
	}
	a, err := Combine(*k.in.Adopted)
	if err != nil {
		return fmt.Errorf("render: the layers as this machine adopted them: %w", err)
	}
	base, _ := compared(k.without(a.values()), k.in.Home)
	for ptr, v := range base {
		k.next.done(ptr, v, k.now)
	}
	return nil
}

// read takes the live file apart, and an event's hooks from what is kept out
// of them.
func (k *look) read() error {
	k.known = []Values{maps.Clone(k.next.Base), k.declared}
	l, err := readFile(k.in.Live, k.in.Home, k.in.Policy.Ours, k.plugins(), k.known...)
	if err != nil {
		return err
	}
	k.live = l
	if k.in.Live == nil && len(k.next.Last) > 0 && len(k.declared) > 0 {
		return fmt.Errorf("%w: it is gone", ErrDamaged)
	}
	return nil
}

// resume takes up a plan that stopped right after its layers, or right after
// the file. A capture the layers have was done, and so was what the file was
// to be given and has. What was not done, and neither side changed since, is
// to be done: it was judged, and answered, with what changed beside it then.
// Otherwise what the plan had to do is not known from what was done after it,
// and is asked.
func (k *look) resume() {
	k.due = map[string]verdict{}
	doing, later := k.split(k.next.Doing)
	giving, given := k.split(k.next.Giving)
	defer func() { k.next.Doing, k.next.Giving = later, given }()
	for ptr, v := range doing {
		switch {
		case !k.d.Undecided[ptr] && same(k.declared[ptr], v):
			k.next.done(ptr, v, k.now)
			k.resumed = append(k.resumed, ptr)
		case !same(k.declared[ptr], k.next.Base[ptr]):
			k.next.Base[ptr] = untold
		case same(k.live.values[ptr], v) && k.stands(ptr, v):
			k.due[ptr] = capture
		}
	}
	for ptr, v := range giving {
		has := k.live.values[ptr]
		if event := k.live.hooks[ptr]; event != "" {
			has, _, _, _ = split(event, k.in.Policy.Ours, v)
		}
		switch base := k.next.Base[ptr]; {
		case same(has, v):
			k.next.agree(ptr, v, k.now)
		case !k.d.Undecided[ptr] && same(k.declared[ptr], v) && k.next.Last[nameOf(ptr)] == digest(k.live.values[ptr]):
			k.due[ptr] = give
			if same(v, base) {
				k.due[ptr] = heal
			}
		case !same(has, base) && !same(v, base): // one written again had it as its base
			k.next.Base[ptr] = untold
		}
	}
}

// readFile reads a settings file, nil for none: its plugins too when they are
// to be compared. What declared have of an event's hooks is compared whatever
// it looks like.
func readFile(raw []byte, home Home, ours func(string) bool, plugins bool, declared ...Values) (live, error) {
	l := live{values: Values{}, hooks: Values{}, left: map[string][]leftOut{}, apart: Values{}}
	if raw == nil {
		return l, nil
	}
	var err error
	if l.values, l.apart, l.outside, err = readLive(raw, home, plugins); err != nil {
		return live{}, err
	}
	for _, ptr := range keys(l.values) {
		if !isHooks(ptr) {
			continue
		}
		v := l.values[ptr]
		kept, left, odd, err := split(v, ours, known(ptr, declared)...)
		switch {
		case err != nil:
			return live{}, fmt.Errorf("%w: %s: %w", ErrDamaged, Name(ptr), err)
		case odd:
			l.apart[ptr], l.hooks[ptr] = v, v
			delete(l.values, ptr)
			continue
		case kept == "":
			delete(l.values, ptr)
		default:
			l.values[ptr] = kept
		}
		l.hooks[ptr], l.left[ptr] = v, left
	}
	return l, nil
}

// known are an event's hooks in each of declared.
func known(ptr string, declared []Values) []string {
	var out []string
	for _, v := range declared {
		out = append(out, v[ptr])
	}
	return out
}

// meet says what is the file's own at a profile's first look. On a machine
// that joins the profile, all it holds is: what the layers do not say stays
// so, and what they say otherwise is asked. On the one that adopted it, only
// what adoption left out is: for what it looks like, or an empty list, which
// it dropped; anything else changed since. Machine keys follow the file on
// both.
func (k *look) meet() {
	joins := k.in.Adopted == nil
	for ptr, l := range k.live.values {
		d := k.declared[ptr]
		switch {
		case d != "" && joins && !same(l, d) && !machineKey(ptr):
			k.next.Kept[nameOf(ptr)] = Keep{Declared: asking}
		case d != "" || k.next.Base[ptr] != "":
		case joins && !machineKey(ptr), emptyLists[ptr], len(secretsOf(ptr, l)) > 0:
			k.next.Kept[nameOf(ptr)] = Keep{}
		}
	}
	for ptr, left := range k.live.left {
		for _, l := range left {
			if !l.ours {
				k.next.KeptHooks[ptr] = append(k.next.KeptHooks[ptr], l.id())
			}
		}
	}
}

// lose tells a file that lost most of what it held since the last look, and
// the layers still say or was its own: five settings and rules or more, and
// over half; or all of it, however little. Nothing is decided over such a
// file, nor remembered of it: a repair finds what there was as it was, and
// the next look what the group changed meanwhile.
func (k *look) lose() (Held, []string) {
	has := map[string]bool{}
	for ptr := range k.live.values {
		has[nameOf(ptr)] = true
	}
	for ptr := range k.live.apart {
		has[nameOf(ptr)] = true
	}
	count := map[string]bool{}
	for ptr := range k.declared {
		count[nameOf(ptr)] = true
	}
	for name := range k.next.Kept {
		count[name] = k.plugins() || !outside(name)
	}
	had, n, gone := 0, 0, map[string]bool{}
	for name, counts := range count {
		if !counts || k.next.Last[name] == "" {
			continue
		}
		had++
		if !has[name] && (!outside(name) || !k.uninstalled(name)) {
			n++
			gone[sayName(name)] = true
		}
	}
	empty := len(k.live.values)+len(k.live.hooks)+len(k.live.apart) == 0
	if (n < 5 || n*2 <= had) && !empty {
		return Held{}, nil
	}
	return Held{Hold: Hold{Why: Lost, Live: digest(string(k.in.Live))}}, slices.Sorted(maps.Keys(gone))
}

// stale looks for a stale save (design 35, E1, E3): two settings or more
// that went back, since the last look, to values the file was seen to hold
// before, or two or more gone at once. Machine keys are not counted: they go
// to this machine's own layer, which says what the file does, whoever wrote
// it.
func (k *look) stale() {
	k.back = map[string]bool{}
	var back, gone, off []string
	for _, ptr := range k.pointers() {
		name, l := nameOf(ptr), k.live.values[ptr]
		_, kept := k.next.Kept[name]
		if k.plugins() && outside(ptr) && (k.installed(ptr) || k.uninstalled(ptr)) {
			continue // done, the records say: no old copy does that
		}
		if k.next.Last[name] == digest(l) || machineKey(ptr) || emptyLists[ptr] || kept || k.live.apart[ptr] != "" || same(l, k.declared[ptr]) || k.meant && l == "" {
			continue
		}
		if l == "" {
			gone = append(gone, ptr)
		}
		if _, from := pluginOf(ptr); from != "" && l == turnedOff {
			off = append(off, ptr)
		}
		if _, ok := k.next.Seen[name][digest(l)]; ok {
			back = append(back, ptr)
		}
	}
	switch {
	case len(back) >= 2:
		k.pattern = WentBack
		for _, ptr := range back {
			// What the group gave and a session that never read it wrote away
			// is written again, once a day for each value it goes back to. Any
			// other may be what the owner just took back: it waits.
			name := nameOf(ptr)
			_, given := k.next.Came[name]
			to := name + " " + digest(k.live.values[ptr])
			_, again := k.next.Healed[to]
			k.back[ptr] = given && !again && same(k.next.Base[ptr], k.declared[ptr])
			if k.back[ptr] {
				k.next.Healed[to] = k.now
			}
		}
	case len(gone) >= 2:
		k.pattern = ManyGone
		for _, ptr := range gone {
			k.back[ptr] = false
		}
	case len(off) >= 2:
		k.pattern = ManyOff
		for _, ptr := range off {
			k.back[ptr] = false
		}
	}
}

// verdict is what becomes of a setting.
type verdict int

const (
	settled verdict = iota // the file and the layers agree
	leave                  // it stays as it is, unsaid
	give                   // the layers' value goes into the file
	heal                   // and it was there before
	capture                // the file's goes into a layer
	waits                  // held, for a reason
)

// judge decides one setting, or one rule.
func (k *look) judge(ptr string) {
	v, why := k.decide(ptr)
	k.become(ptr, v, why)
}

// become does what was decided.
func (k *look) become(ptr string, v verdict, why Why) {
	switch v {
	case settled:
		k.settle(ptr, k.declared[ptr])
	case give:
		k.give(ptr)
	case heal:
		k.put(ptr)
	case capture:
		k.captures = append(k.captures, Capture{Pointer: ptr, Old: k.declared[ptr], New: k.live.values[ptr]})
	case waits:
		k.hold(ptr, why)
	case leave:
	}
}

// judgeList judges one of autoMode's lists and its rules. The list itself
// says something only when it has no rule: when its last one goes, or waits,
// it goes with it, unsaid.
func (k *look) judgeList(list string) {
	var rules []string
	for _, ptr := range keys(k.next.Base, k.live.values, k.declared) {
		if listKey(ptr) == list && ptr != list {
			rules = append(rules, ptr)
		}
	}
	verdicts, whys := make([]verdict, len(rules)), make([]Why, len(rules))
	alone := true // no rule of it moves or waits
	// in the file, and in the layers, once this is done
	rule, said := k.live.apart.rule(list), false
	for i, ptr := range rules {
		verdicts[i], whys[i] = k.decide(ptr)
		file, layers := k.live.values[ptr], k.declared[ptr]
		switch verdicts[i] {
		case give, heal:
			file = layers
		case capture:
			layers = file
		case waits, settled, leave:
		}
		rule, said = rule || file != "", said || layers != ""
		alone = alone && verdicts[i] == settled
	}
	for i, ptr := range rules {
		k.become(ptr, verdicts[i], whys[i])
	}
	if said {
		k.settle(list, "")
	}
	switch {
	case rule:
		delete(k.next.Kept, nameOf(list))
	case alone:
		k.judge(list)
	}
}

// emptied writes each of autoMode's lists as the layers have it once this is
// done, with no rule, when this look takes its last one from the file.
func (k *look) emptied() {
	written := slices.Sorted(maps.Keys(k.write))
	says, after := k.cur.values(), k.after(written)
	for list := range emptyLists {
		taken := slices.ContainsFunc(written, func(ptr string) bool { return ptr != list && listKey(ptr) == list })
		if taken && says[list] == emptyList && after[list] != emptyList && !k.ruled(after, list) {
			k.declared[list] = emptyList
			k.put(list)
		}
	}
}

// decide says what becomes of one setting, or one rule, by the first of
// these that holds, and why when it waits:
//
//  1. the file holds it apart: left;
//  2. it is the file's own (Kept): left, or asked when the layers say
//     something new of it;
//  3. in conflict in the group: left, or held when the app changed it;
//  4. the file and the layers agree: settled; what a plan that stopped was
//     to do is done; and the group's change that did not go into the file is
//     written, as it was to be;
//  5. part of a pattern, of this save or of one before that still waits:
//     held, for it or for what the group did to it since;
//  6. a machine key: it follows the file, but for a credential;
//  7. undone by a stale save: written again;
//  8. the app did not change it, so the group did: written, or asked;
//  9. the group changed it too: held;
//  10. it is not as this machine adopted it, at a first look: held;
//  11. the app alone did: captured, but for what changed says.
func (k *look) decide(ptr string) (verdict, Why) {
	b, l, d := k.next.Base[ptr], k.live.values[ptr], k.declared[ptr]
	name := nameOf(ptr)
	if k.live.apart[ptr] != "" {
		return leave, ""
	}
	if keep, kept := k.next.Kept[name]; kept {
		gone := keep.Out == (l != "")
		switch {
		case gone, !k.d.Undecided[ptr] && same(l, d), machineKey(ptr) && l != "" && len(secretsOf(ptr, l)) == 0:
			// Not its own any more: as any other from now on, and what the group
			// says now is new to it.
			delete(k.next.Kept, name)
			delete(k.next.Base, ptr)
			b = ""
		case k.d.Undecided[ptr], keep.Declared == digest(d):
			return leave, ""
		case d == "":
			k.next.Kept[name] = Keep{}
			return leave, ""
		case keep.Out:
			return waits, WasOut
		default:
			return waits, WasHere
		}
	}
	pattern := k.waitsFor(ptr)
	// What did not go into the file is the group's to write still, whatever
	// the base is: the app did not change it.
	was := k.in.State.Held[name]
	refused := (was.Why == NotHere || was.Why == Unchecked) && was.Live == digest(l)
	switch {
	case k.d.Undecided[ptr]:
		if same(l, b) {
			return leave, ""
		}
		return waits, InConflict
	case same(l, d):
		return settled, ""
	case k.due[ptr] != settled:
		return k.due[ptr], ""
	case refused && was.Declared == digest(d):
		return give, ""
	case refused:
		return k.given(ptr, l, d)
	case outside(ptr):
		return k.witnessed(ptr, b, l, d, pattern)
	case pattern != "" && same(d, b):
		return waits, pattern
	case pattern != "":
		return waits, BothChanged
	case machineKey(ptr):
		switch {
		case same(l, b), k.in.State.Base == nil && l == "":
			// At a first look one that the file has not may have been declared by
			// hand, and the file never had it.
			return give, ""
		case len(secretsOf(ptr, l)) > 0:
			return waits, LooksSecret
		}
		return capture, ""
	}
	switch {
	case k.back[ptr]:
		return heal, ""
	case same(l, b):
		return k.given(ptr, l, d)
	case !same(d, b):
		return waits, BothChanged
	case k.next.Adopted && b != "":
		// Against what was adopted, and not what a run left: it may have been
		// declared by hand before anything was sent, and the file never had it.
		return waits, SinceAdopted
	}
	return k.changed(ptr, l, d)
}

// given is what becomes of a change of the group's: it is written, or asked
// about first.
func (k *look) given(ptr, l, d string) (verdict, Why) {
	if marketOf(ptr) != "" && l != "" && d != "" && !sameSource(l, d) {
		return waits, NewSource // its plugins are off until it is fetched, if it can be
	}
	if !k.met && k.in.Policy.HoldReceived && Widens(ptr, l, d) {
		return waits, Arrived
	}
	return give, ""
}

// waitsFor is the pattern the setting is part of, in this save, or in one
// before that still waits, while the file has the same; "" for none.
func (k *look) waitsFor(ptr string) Why {
	l := k.live.values[ptr]
	if again, ok := k.back[ptr]; ok && !again {
		return k.pattern
	}
	if h, ok := k.in.State.Held[nameOf(ptr)]; ok && h.Live == digest(l) {
		return h.since()
	}
	return ""
}

// changed judges a setting the app changed and the group did not.
func (k *look) changed(ptr, l, d string) (verdict, Why) {
	name := nameOf(ptr)
	if a, ok := k.next.Came[name]; ok && !a.Again && (!k.meant || l != "") && k.now-a.At <= backWithin && slices.Contains(a.Before, digest(l)) {
		// The group's change undone right after it was written: a session that
		// had not read it yet saved its copy. Once more; a second time, it is
		// the owner's (D14e-26).
		a.Again = true
		k.next.Came[name] = a
		return heal, ""
	}
	_, seen := k.next.Seen[name][digest(l)]
	switch {
	case seen && len(k.next.lately(name, k.now)) >= returnsMax:
		return waits, Flips
	case len(secretsOf(ptr, l)) > 0:
		return waits, LooksSecret
	case k.pattern == WentBack && (!k.meant || l != ""):
		return waits, Beside
	case k.in.Policy.HoldWidening && Widens(ptr, d, l):
		return waits, Widening
	}
	return capture, ""
}

// settle takes v as applied.
func (k *look) settle(ptr, v string) {
	if v == "" {
		delete(k.next.Base, ptr)
		return
	}
	k.next.Base[ptr] = v
}

// put writes the layers' value into the file.
func (k *look) put(ptr string) {
	if _, ok := k.write[ptr]; !ok {
		k.write[ptr] = k.next.Base[ptr]
	}
	k.settle(ptr, k.declared[ptr])
}

// give puts a change of the group's, and remembers it.
func (k *look) give(ptr string) {
	if k.in.Live != nil { // no session can hold a copy from before the first file
		k.next.came(nameOf(ptr), digest(k.live.values[ptr]), k.now)
		k.arrived[nameOf(ptr)] = true
	}
	k.put(ptr)
}

// hold keeps the change waiting, the base as it was.
func (k *look) hold(ptr string, why Why) {
	h := Hold{Why: why, Live: digest(k.live.values[ptr]), Declared: digest(k.declared[ptr])}
	if why == BothChanged || why == InConflict {
		h.Since = k.waitsFor(ptr)
		if h.Since == "" && k.pattern == WentBack && k.next.Last[nameOf(ptr)] != h.Live {
			h.Since = Beside
		}
	}
	k.held = append(k.held, Held{Pointer: ptr, Hold: h, Found: k.ways(ptr)})
}

// ways names how what the file has at ptr looks like a credential: of
// an event, its handlers that the layers do not say now.
func (k *look) ways(ptr string) []string {
	out := secretsOf(ptr, k.live.values[ptr])
	if !isHooks(ptr) {
		return out
	}
	_, left, _, err := split(k.live.values[ptr], nil, k.declared[ptr])
	if err != nil {
		return append(out, "it does not read")
	}
	for _, l := range left {
		out = append(out, l.found...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// handlers holds an event's handlers that look like they hold a credential
// and are not kept here already, each by itself.
func (k *look) handlers() {
	for _, ptr := range slices.Sorted(maps.Keys(k.live.left)) {
		there := map[string]bool{}
		for _, l := range k.live.left[ptr] {
			id := l.id()
			if l.ours || there[id] {
				continue
			}
			there[id] = true
			if !slices.Contains(k.next.KeptHooks[ptr], id) {
				k.held = append(k.held, Held{Pointer: ptr, Part: id, Hold: Hold{Why: LooksSecret, Live: id}, Found: l.found})
			}
		}
	}
	k.forgetOwn()
}

// forgetOwn forgets what was the file's own and is not there now: made again,
// it is a change as any other.
func (k *look) forgetOwn() {
	names := map[string]bool{}
	for _, ptr := range k.said() {
		names[nameOf(ptr)] = true
	}
	maps.DeleteFunc(k.next.Kept, func(name string, _ Keep) bool { return !names[name] && (k.plugins() || !outside(name)) })
	for ptr, parts := range k.next.KeptHooks {
		there := ids(k.live.left[ptr])
		if parts = slices.DeleteFunc(parts, func(id string) bool { return !slices.Contains(there, id) }); len(parts) == 0 {
			delete(k.next.KeptHooks, ptr)
		} else {
			k.next.KeptHooks[ptr] = parts
		}
	}
}

// said are the pointers the file or the layers say something of, one in
// conflict too.
func (k *look) said() []string {
	undecided := Values{}
	for ptr := range k.d.Undecided {
		undecided[ptr] = ""
	}
	return keys(k.live.values, k.declared, undecided)
}

// own are the settings, rules and handlers that stay this file's own, and
// those kept out of it.
func (k *look) own() []Held {
	var out []Held
	for _, ptr := range k.said() {
		keep, kept := k.next.Kept[nameOf(ptr)]
		if !kept || keep.Out == (k.live.values[ptr] != "") || slices.ContainsFunc(k.held, func(h Held) bool { return h.Pointer == ptr && h.Part == "" }) {
			continue
		}
		why := HereOnly
		if keep.Out {
			why = OutHere
		}
		out = append(out, Held{Pointer: ptr, Hold: Hold{Why: why, Live: digest(k.live.values[ptr]), Declared: digest(k.declared[ptr])}, Found: k.ways(ptr)})
	}
	for _, ptr := range slices.Sorted(maps.Keys(k.next.KeptHooks)) {
		found := map[string][]string{}
		for _, l := range k.live.left[ptr] {
			if id := l.id(); slices.Contains(k.next.KeptHooks[ptr], id) {
				found[id] = l.found
			}
		}
		for _, id := range slices.Sorted(maps.Keys(found)) {
			out = append(out, Held{Pointer: ptr, Part: id, Hold: Hold{Why: HereOnly, Live: id}, Found: found[id]})
		}
	}
	return out
}

// answer does what the owner chose for what is held.
func (k *look) answer() error {
	if len(k.in.Policy.Take) == 0 {
		return nil
	}
	k.fit()
	asked := slices.Concat(k.held, k.own())
	chosen := map[string]Take{}
	for _, h := range asked {
		if t, ok := k.in.Policy.Take[h.ID()]; ok && t >= TakeLive && t <= TakeKeep {
			chosen[h.ID()] = t
		}
	}
	if len(chosen) < len(k.in.Policy.Take) {
		return ErrTake
	}
	k.held, k.answered = nil, map[string]answered{}
	// The settings first: a handler goes with its event.
	for _, parts := range []bool{false, true} {
		for _, h := range asked {
			if (h.Part != "") != parts {
				continue
			}
			if t, ok := chosen[h.ID()]; !ok {
				if !h.own() {
					k.held = append(k.held, h)
				}
			} else if why := k.take(h, t); why != "" {
				k.refuse(h, why)
			}
		}
	}
	// The same handler in another group went with the one taken.
	went := func(h Held) bool { return h.Part != "" && !slices.Contains(ids(k.live.left[h.Pointer]), h.Part) }
	k.held = slices.DeleteFunc(k.held, went)
	for _, h := range asked {
		if went(h) && chosen[h.ID()] > TakeLive {
			h.Why = WentToo
			k.untaken = append(k.untaken, h)
		}
	}
	k.forgetOwn()
	// What the layers could not have, they may with the answers in them.
	for _, c := range k.unplaced {
		if i := slices.IndexFunc(k.held, func(h Held) bool { return h.Pointer == c.Pointer && h.Part == "" }); i >= 0 && k.answered[c.Pointer].held.Pointer == "" {
			k.held = slices.Delete(k.held, i, i+1)
			k.captures = append(k.captures, c)
		}
	}
	k.unplaced = nil
	k.place()
	// What waited for its marketplace may have it now.
	k.held = slices.DeleteFunc(k.held, func(h Held) bool {
		switch {
		case h.Why != NoMarket:
			return false
		case k.declared[h.Pointer] != "":
			k.give(h.Pointer)
		default:
			k.captures = append(k.captures, Capture{Pointer: h.Pointer, New: k.live.values[h.Pointer]})
		}
		return true
	})
	k.place()
	return nil
}

// take does one answer, or says why it cannot: what the layers or the file
// cannot hold is found when they are written (untake).
func (k *look) take(h Held, t Take) Why {
	ptr, name := h.Pointer, nameOf(h.Pointer)
	l, d := k.live.values[ptr], k.declared[ptr]
	// No layer has anything to put in place of what looks like a secret, or
	// is this file's own: the group's side is to keep it here. It is never
	// taken from the file.
	if t == TakeDeclared && (h.Part != "" || !k.d.Undecided[ptr] && d == "" && (len(h.Found) > 0 || h.own())) {
		t = TakeKeep
	}
	// A machine key is this machine's own wherever it is: its layer is.
	if t == TakeKeep && machineKey(ptr) && len(h.Found) == 0 {
		t = TakeLive
	}
	_, written := k.write[ptr]
	keep, own := k.next.Kept[name]
	if h.Part == "" && t != TakeKeep {
		k.answered[ptr] = answered{held: h, kept: keep, own: own}
	}
	switch {
	case h.Part != "" && t == TakeKeep:
		if !slices.Contains(k.next.KeptHooks[ptr], h.Part) {
			k.next.KeptHooks[ptr] = append(k.next.KeptHooks[ptr], h.Part)
		}
	case k.d.Undecided[ptr] && (t == TakeDeclared || h.Part != ""):
		return InConflict // it has no value to take, and a handler is no answer for its event
	case h.Part != "":
		if written || own || slices.ContainsFunc(k.held, func(o Held) bool { return o.Pointer == ptr && o.Part == "" }) {
			return ItsEvent
		}
		// Read with it as known: it goes where the file has it.
		taken := slices.DeleteFunc(slices.Clone(k.live.left[ptr]), func(o leftOut) bool { return o.id() != h.Part })
		with := append(slices.Clone(k.known), Values{ptr: putBack("", taken)})
		event, left, _, err := split(k.live.hooks[ptr], k.in.Policy.Ours, known(ptr, with)...)
		if err != nil {
			return NoWay
		}
		c := []Capture{{Pointer: ptr, Old: d, New: event}}
		if _, _, err := k.edited(c); err != nil {
			return whyNot(err)
		}
		k.known, k.live.values[ptr], k.live.left[ptr] = with, event, left
		k.captures = append(slices.DeleteFunc(k.captures, func(c Capture) bool { return c.Pointer == ptr }), c...)
	case t == TakeKeep:
		k.next.Kept[name] = Keep{Declared: digest(d), Out: l == ""}
	case t == TakeDeclared:
		delete(k.next.Kept, name)
		k.give(ptr)
	case marketOf(ptr) != "" && l != "" && k.folder(l) == Never:
		delete(k.answered, ptr)
		return NoFolder
	default:
		delete(k.next.Kept, name)
		k.captures = append(k.captures, Capture{Pointer: ptr, Old: d, New: l})
	}
	return ""
}

// finish makes the plan of what the look decided.
func (k *look) finish() Plan {
	k.fit()
	p := Plan{Met: k.met, Captures: k.placed, Resumed: slices.Sorted(slices.Values(k.resumed))}
	p.Wrote = slices.Sorted(maps.Keys(k.write))
	p.Live, _ = k.made(p.Wrote)
	slices.SortFunc(k.held, func(a, b Held) int { return strings.Compare(a.Pointer+"\x00"+a.Part, b.Pointer+"\x00"+b.Part) })
	p.Held, p.Untaken = k.held, k.untaken
	k.next.Held = map[string]Hold{}
	if !k.plugins() {
		for name, h := range k.in.State.Held {
			if outside(name) {
				k.next.Held[name] = h
			}
		}
	}
	for _, h := range k.held {
		if h.Part == "" {
			k.next.Held[nameOf(h.Pointer)] = h.Hold
		}
	}
	for l, s := range k.src {
		if !bytes.Equal(s.Data, k.in.Layers[l].Data) {
			p.Layers[l] = s.Data
		}
	}
	p.Kept = k.own()
	p.Apart = slices.Sorted(maps.Keys(k.live.apart))
	first := k.met && k.in.Adopted == nil
	k.seePlugins()
	if len(k.placed) > 0 || p.Live != nil {
		// What this look came to, with what is still to do as it was before:
		// a stop leaves the next one nothing to judge again.
		middle := k.next.clone()
		_, later := k.split(k.begin.Giving)
		middle.Meeting, middle.Giving = k.begin.Meeting, Values{}
		maps.Copy(middle.Giving, later)
		for _, ptr := range p.Wrote {
			middle.Giving[ptr] = k.declared[ptr]
			middle.baseOf(ptr, k.begin)
		}
		begin := middle.clone()
		for _, c := range k.placed {
			k.went(middle.Plugins, c.Pointer)
		}
		middle.holds(k.live)
		middle.remember(k.live.values, k.live.values, first, k.in.Live != nil, k.plugins(), k.now)
		p.Middle = &middle
		if len(k.placed) > 0 {
			_, later := k.split(k.begin.Doing)
			begin.Doing = Values{}
			maps.Copy(begin.Doing, later)
			for _, c := range k.placed {
				begin.Doing[c.Pointer] = c.New
				begin.baseOf(c.Pointer, k.begin)
				begin.arrivedAs(nameOf(c.Pointer), k.begin)
			}
			for name := range k.arrived {
				begin.arrivedAs(name, k.begin)
			}
			begin.holds(k.found)
			begin.remember(k.found.values, k.found.values, first, k.in.Live != nil, k.plugins(), k.now)
			p.Begin = &begin
		}
	}
	then := k.live // as it is once the plan is done
	then.hooks = maps.Clone(k.live.hooks)
	for _, ptr := range p.Wrote {
		if isHooks(ptr) {
			then.hooks[ptr] = putBack(k.declared[ptr], k.live.left[ptr])
		}
	}
	k.next.holds(then)
	k.next.Meeting, k.next.Adopted = false, false
	k.settlePlugins(p.Wrote)
	k.next.remember(k.live.values, k.after(p.Wrote), first, k.in.Live != nil, k.plugins(), k.now)
	p.State = k.next
	return p
}

// after are what the file holds with what is declared at ptrs in it.
func (k *look) after(ptrs []string) Values {
	v := maps.Clone(k.live.values)
	for _, ptr := range ptrs {
		if d := k.declared[ptr]; d == "" {
			delete(v, ptr)
		} else {
			v[ptr] = d
		}
	}
	// A list with a rule in it is not one left with none.
	for list := range emptyLists {
		if k.ruled(v, list) {
			delete(v, list)
		}
	}
	return v
}

// secretsOf names the ways a value the app wrote looks like a credential. An
// event's hooks have no part that does but those declared (split).
func secretsOf(ptr, v string) []string {
	if v == "" || emptyLists[ptr] {
		return nil
	}
	if _, e, ok := listOf(ptr); ok {
		return aiconfig.ElementSecrets(e)
	}
	parts, err := decl.Tokens(ptr)
	if err != nil {
		return nil
	}
	if isHooks(ptr) {
		return aiconfig.ElementSecrets(parts[1])
	}
	return aiconfig.UnitSecrets(parts, v)
}
