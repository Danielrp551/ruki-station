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
	Now     time.Time
	Policy  Policy
}

// Capture is a change of the app's that goes into a layer.
type Capture struct {
	// Pointer is the setting's or the rule's: to be said by Name alone.
	Pointer  string
	Level    Level
	Old, New string // canonical, "" for none; inList for an element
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
	k := &look{in: in, now: in.Now.Unix(), next: in.State.clone(), write: map[string]string{}, arrived: map[string]bool{}, src: in.Layers, d: d}
	k.setLayers(d)
	k.declared, _ = compared(d.values(), in.Home)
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
	k.begin = k.next.clone()
	k.lose()
	k.stale()
	for _, ptr := range keys(k.next.Base, k.live.values, k.declared) {
		if listKey(ptr) == "" {
			k.judge(ptr)
		}
	}
	for _, list := range slices.Sorted(maps.Keys(emptyLists)) {
		k.judgeList(list)
	}
	k.endLoss()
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
	// lost is set when the file lost most of what it held: what changed in it
	// waits. losing, while any of that does: what is the file's own and not in
	// it now is not forgotten.
	lost, losing bool
	// next is what to remember, and begin what was, but for what a plan that
	// stopped had done, and what both sides have come to have.
	next, begin State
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
	// captures are those to place; placed, the ones in src, the layers with
	// them, which combined give cur. spelled are the pointers this machine
	// compares, by how cur has them, where that is not the same.
	captures, placed []Capture
	src              Sources
	cur              Desired
	spelled          map[string][]string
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
	k.next.Base, k.next.Meeting = Values{}, true
	if k.in.Adopted == nil {
		return nil
	}
	a, err := Combine(*k.in.Adopted)
	if err != nil {
		return fmt.Errorf("render: the layers as this machine adopted them: %w", err)
	}
	base, _ := compared(a.values(), k.in.Home)
	for ptr, v := range base {
		k.next.done(ptr, v, k.now)
	}
	return nil
}

// read takes the live file apart, and an event's hooks from what is kept out
// of them.
func (k *look) read() error {
	k.known = []Values{maps.Clone(k.next.Base), k.declared}
	l, err := readFile(k.in.Live, k.in.Home, k.in.Policy.Ours, k.known...)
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
// the file. A capture the layers have was done. One they do not was not, and
// is judged as any change, when they say what they did; otherwise another
// machine changed the same, before it or after. What the file was to be given
// and has, was; with what it had before, it was not; with anything else, the
// owner changed it, before it or after. What is not known is asked.
func (k *look) resume() {
	for ptr, v := range k.next.Doing {
		switch {
		case !k.d.Undecided[ptr] && same(k.declared[ptr], v):
			k.next.done(ptr, v, k.now)
		case !same(k.declared[ptr], k.next.Base[ptr]):
			k.next.Base[ptr] = untold
		case same(k.live.values[ptr], v):
			// Judged already, with what changed beside it then: it is no part
			// of what changed since.
			k.next.Last[nameOf(ptr)] = digest(v)
		}
	}
	for ptr, v := range k.next.Giving {
		has := k.live.values[ptr]
		if event := k.live.hooks[ptr]; event != "" {
			has, _, _, _ = split(event, k.in.Policy.Ours, v)
		}
		switch {
		case same(has, v):
			k.next.agree(ptr, v, k.now)
		case !same(has, k.next.Base[ptr]) && !same(v, k.next.Base[ptr]): // one written again had it as its base
			k.next.Base[ptr] = untold
		}
	}
	k.next.Doing, k.next.Giving = nil, nil
}

// readFile reads a settings file, nil for none. What declared have of an
// event's hooks is compared whatever it looks like.
func readFile(raw []byte, home Home, ours func(string) bool, declared ...Values) (live, error) {
	l := live{values: Values{}, hooks: Values{}, left: map[string][]leftOut{}, apart: Values{}}
	if raw == nil {
		return l, nil
	}
	var err error
	if l.values, l.apart, err = readLive(raw, home); err != nil {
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
			l.apart[ptr] = v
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
// the layers still say: five settings and rules or more, and over half; or
// all of it, however little.
func (k *look) lose() {
	had, gone := 0, 0
	for ptr := range k.declared {
		if k.next.Last[nameOf(ptr)] == "" || k.live.apart[ptr] != "" {
			continue
		}
		had++
		if k.live.values[ptr] == "" {
			gone++
		}
	}
	empty := len(k.live.values)+len(k.live.hooks)+len(k.live.apart) == 0
	k.lost = gone >= 5 && gone*2 > had || gone > 0 && empty
	k.losing = k.lost
	for _, h := range k.next.Held {
		k.losing = k.losing || h.since() == Lost
	}
}

// stale looks for a stale save (design 35, E1, E3): two settings or more
// that went back, since the last look, to values the file was seen to hold
// before, or two or more gone at once. Machine keys are not counted: they go
// to this machine's own layer, which says what the file does, whoever wrote
// it.
func (k *look) stale() {
	k.back = map[string]bool{}
	if k.lost {
		return
	}
	var back, gone []string
	for _, ptr := range keys(k.next.Base, k.live.values, k.declared) {
		name, l := nameOf(ptr), k.live.values[ptr]
		_, kept := k.next.Kept[name]
		if k.next.Last[name] == digest(l) || machineKey(ptr) || emptyLists[ptr] || kept || k.live.apart[ptr] != "" || same(l, k.declared[ptr]) {
			continue
		}
		if l == "" {
			gone = append(gone, ptr)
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
		if d := k.declared[ptr]; !same(d, k.next.Base[ptr]) {
			k.begin.agree(ptr, d, k.now) // whatever becomes of the plan
		}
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
//  4. the file and the layers agree: settled;
//  5. part of a pattern, of this save or of one before that still waits:
//     held, for it or for what the group did to it since;
//  6. a machine key: it follows the file, but for a credential;
//  7. undone by a stale save: written again;
//  8. the app did not change it, so the group did: written, or asked;
//  9. the group changed it too: held;
//  10. the app alone did: captured, but for what changed says.
func (k *look) decide(ptr string) (verdict, Why) {
	b, l, d := k.next.Base[ptr], k.live.values[ptr], k.declared[ptr]
	name := nameOf(ptr)
	if k.live.apart[ptr] != "" {
		return leave, ""
	}
	if keep, kept := k.next.Kept[name]; kept {
		gone := keep.Out == (l != "")
		switch {
		case gone && l == "" && k.losing: // the file may have it again
			return leave, ""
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
	switch {
	case k.d.Undecided[ptr]:
		if same(l, b) {
			return leave, ""
		}
		return waits, InConflict
	case same(l, d):
		return settled, ""
	case pattern != "" && same(d, b):
		return waits, pattern
	case pattern != "":
		return waits, BothChanged
	case machineKey(ptr):
		switch {
		case same(l, b):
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
		was := k.in.State.Held[name]
		tried := was.Why == NotHere && was.Declared == digest(d) // it was given, and did not fit
		if !k.met && !tried && k.in.Policy.HoldReceived && Widens(ptr, l, d) {
			return waits, Arrived
		}
		return give, ""
	case !same(d, b):
		return waits, BothChanged
	}
	return k.changed(ptr, l, d)
}

// waitsFor is the pattern the setting is part of, in this save, or in one
// before that still waits, while the file has the same; "" for none.
func (k *look) waitsFor(ptr string) Why {
	l := k.live.values[ptr]
	if k.lost && !same(l, k.next.Base[ptr]) {
		return Lost
	}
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
	if a, ok := k.next.Came[name]; ok && !a.Again && k.now-a.At <= backWithin && slices.Contains(a.Before, digest(l)) {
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
	case k.pattern == WentBack:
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
// it is a change as any other. Not while a file that lost most of what it had
// waits, as it may come back whole.
func (k *look) forgetOwn() {
	if k.losing {
		return
	}
	names := map[string]bool{}
	for _, ptr := range k.said() {
		names[nameOf(ptr)] = true
	}
	maps.DeleteFunc(k.next.Kept, func(name string, _ Keep) bool { return !names[name] })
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
	k.endLoss()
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
	k.place()
	return nil
}

// endLoss ends the wait of a file that lost most of what it had, once nothing
// of it waits: what was the file's own and is gone is as any other.
func (k *look) endLoss() {
	if !k.losing || slices.ContainsFunc(k.held, func(h Held) bool { return h.since() == Lost }) {
		return
	}
	k.losing, k.lost = false, false
	for _, ptr := range keys(k.declared) {
		if keep, ok := k.next.Kept[nameOf(ptr)]; ok && !keep.Out && k.live.values[ptr] == "" {
			k.judge(ptr)
		}
	}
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
	default:
		delete(k.next.Kept, name)
		k.captures = append(k.captures, Capture{Pointer: ptr, Old: d, New: l})
	}
	return ""
}

// finish makes the plan of what the look decided.
func (k *look) finish() Plan {
	k.fit()
	p := Plan{Met: k.met, Captures: k.placed}
	p.Wrote = slices.Sorted(maps.Keys(k.write))
	p.Live, _ = k.made(p.Wrote)
	slices.SortFunc(k.held, func(a, b Held) int { return strings.Compare(a.Pointer+"\x00"+a.Part, b.Pointer+"\x00"+b.Part) })
	p.Held, p.Untaken = k.held, k.untaken
	k.next.Held = map[string]Hold{}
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
	if len(k.placed) > 0 || p.Live != nil {
		middle := k.begin.clone()
		for _, c := range k.placed {
			middle.done(c.Pointer, c.New, k.now)
		}
		for name := range k.arrived {
			middle.Came[name] = k.next.Came[name]
		}
		middle.Giving = Values{}
		for _, ptr := range p.Wrote {
			middle.Giving[ptr] = k.declared[ptr]
		}
		p.Middle = &middle
	}
	if len(k.placed) > 0 {
		begin := k.begin.clone()
		begin.Doing = Values{}
		for _, c := range k.placed {
			begin.Doing[c.Pointer] = c.New
		}
		p.Begin = &begin
	}
	k.next.Meeting = false
	k.next.remember(k.live.values, k.after(p.Wrote), k.met && k.in.Adopted == nil, k.in.Live != nil, k.now)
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
