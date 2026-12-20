package render

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
)

// State is what this machine remembers of a profile's settings between
// looks. Nothing of it is published. It names a rule by a digest (nameOf),
// but in Base, Doing and Giving, which hold what is declared.
type State struct {
	// Base is what was last applied, or captured, by pointer: nil when the
	// profile was never looked at. It is untold where a plan stopped and both
	// sides moved before a look could say which had what.
	Base Values `json:"base"`
	// Kept are the settings and rules that are this file's own: never
	// written, taken away or captured. KeptHooks are an event's handlers kept
	// so, by digest.
	Kept      map[string]Keep     `json:"kept,omitempty"`
	KeptHooks map[string][]string `json:"keptHooks,omitempty"`
	// Left are an event's handlers that the last look left out, by digest, and
	// Apart the settings and rules it did not compare, and each event's hooks
	// whole, with the digest of what each was: what a repair needs beside Last
	// to make the file again as it was.
	Left  map[string][]string `json:"left,omitempty"`
	Apart map[string]string   `json:"apart,omitempty"`
	// Last is what the file held when the last look ended, by digest, and
	// Seen every value it was seen to hold, with when it was last seen (Unix
	// seconds, to the day): "" is a value too, none.
	Last map[string]string           `json:"last,omitempty"`
	Seen map[string]map[string]int64 `json:"seen,omitempty"`
	// Held are what waits, as it was when it was held.
	Held map[string]Hold `json:"held,omitempty"`
	// Came are the changes of the group's a look wrote into the file.
	Came map[string]Arrival `json:"came,omitempty"`
	// Healed are the settings written again after a stale save, each with the
	// digest of what it had gone back to, and when. Returns are the times a
	// setting went back to a value it had, captured or written again.
	Healed  map[string]int64   `json:"healed,omitempty"`
	Returns map[string][]int64 `json:"returns,omitempty"`
	// Doing are the captures of a plan under way, by pointer, with the value
	// each puts in a layer, and Giving the changes of the group's, with the
	// one each puts in the file: a stop right after either is written leaves
	// them for the next look to find done, or not (Plan.Begin, Plan.Middle).
	// Meeting is set until a profile's first look is done whole.
	Doing   Values `json:"doing,omitempty"`
	Giving  Values `json:"giving,omitempty"`
	Meeting bool   `json:"meeting,omitempty"`
	// Adopted is set with it on the machine that adopted the profile, whose base
	// was what it adopted.
	Adopted bool `json:"adopted,omitempty"`
	// Plugins are the profile's records of its plugins as they were settled,
	// nil until a look had them: until then the state remembers the plugins
	// and marketplaces as what is not compared (Apart).
	Plugins *Settled `json:"plugins,omitempty"`
}

// Keep is a setting or a rule of this file's own: what it holds, or, Out,
// that it holds none though the layers give one. Declared is the digest of
// what they said when that was settled, "" for nothing, or asking: it is
// asked about when they say something else.
type Keep struct {
	Declared string `json:"declared"`
	Out      bool   `json:"out,omitempty"`
}

// asking is a Keep's digest for a setting the owner was not asked about yet.
const asking = "?"

// untold is a base no value is the same as: each side changed the setting, and
// the owner is asked, until both have the same.
const untold = "?"

// Arrival is a change of the group's written into the file: when, the digests
// of what the file held before it, and whether it was written again since.
type Arrival struct {
	At     int64    `json:"at"`
	Before []string `json:"before"`
	Again  bool     `json:"again,omitempty"`
}

const (
	aDay       = int64(24 * time.Hour / time.Second)
	seenFor    = 30 * aDay // a value is remembered so long after it was last seen
	seenMost   = 50        // and so many of a setting's
	backWithin = int64(30 * time.Minute / time.Second)
	returnsMax = 5 // in a day
)

// Why says what keeps a change waiting.
type Why string

// The reasons a change waits for the owner.
const (
	// LooksSecret: what the app wrote looks like a credential.
	LooksSecret Why = "looks like a secret"
	// WentBack: two settings or more went back to what they were before, as a
	// session that keeps an old copy writes them; Beside: a new value in the
	// same save, which may be that session's or the owner's.
	WentBack Why = "went back with others to an older value"
	Beside   Why = "changed in the same save as settings that went back"
	// ManyGone: two or more went away at once. Lost: most of the file did.
	ManyGone Why = "went away with others at once"
	Lost     Why = "lost most of what it held"
	// Flips: it goes back and forth.
	Flips Why = "goes back and forth"
	// BothChanged: the app and the group changed it apart.
	BothChanged Why = "changed here and by the group"
	// ManyOff: two plugins or more were turned off at once, as a fault of
	// Claude Code's did once.
	ManyOff Why = "turned off with others at once"
	// OnAgain: a plugin or a marketplace is in the file again, and its records
	// do not say that anybody put it there. GoneAgain: one went that nobody
	// took away, and did again after it was put back.
	OnAgain   Why = "is on here, with nobody installing it now"
	GoneAgain Why = "went away with nobody uninstalling it, again after it was put back"
	// TakenOut: a plugin that the group had, and has no more, is installed
	// here: by a person, or by Claude Code over an old copy of the file.
	TakenOut Why = "was taken out of the group before, and is installed here again"
	// NewSource: a marketplace's plugins are off from when its file names
	// another source until Claude Code fetches it.
	NewSource Why = "comes from another place now: its plugins are off until Claude Code fetches it"
	// NoMarket: no layer gives the marketplace a plugin comes from, or the
	// file has it from another place. NoFolder: it is a folder this machine
	// has not, or one that is never used.
	NoMarket Why = "waits for its marketplace"
	NoFolder Why = "comes from a folder that is not on this machine"
	// InConflict: the group holds it in conflict.
	InConflict Why = "in conflict in the group"
	// WasHere: the file has its own value, and the group says another.
	// WasOut: it was kept out of the file, and the group changed it since.
	// SinceAdopted: at a first look, the file has it otherwise than this machine
	// adopted it, or has it no more.
	SinceAdopted Why = "is not as this machine adopted it"
	WasHere      Why = "had a value here before the group's"
	WasOut       Why = "was kept out of this machine, and the group changed it since"
	// Widening: the machine holds what widens a profile made here.
	Widening Why = "widens what the profile may do, and this machine asks first"
	// Arrived: the machine holds what widens a profile from the group.
	Arrived Why = "arrived from the group, widens what the profile may do, and this machine asks first"
	// NotYet: a machine of the group runs a release that cannot hold it.
	NotYet Why = "cannot be declared until every machine runs this release"
	// NoWay: the layers cannot say it. NotHere: the file cannot hold it.
	NoWay   Why = "the profile's layers cannot say it: change the declaration"
	NotHere Why = "cannot be written in this machine's file as it is declared"
	// Unchecked: Claude Code's own check of the file could not be run.
	Unchecked Why = "waits until Claude Code can check the file it goes into"
	// HereOnly and OutHere are not of what waits, but of what is this file's
	// own: something in it, or that it is not in it.
	HereOnly Why = "stays on this machine"
	OutHere  Why = "is kept out of this machine"
)

// pattern tells whether a reason is one of a whole save's, or of a first look,
// which a later one cannot see again: what waits for it does until it is answered, whatever the
// group does meanwhile, while the file has the same.
func (w Why) pattern() bool {
	return w == WentBack || w == Beside || w == ManyGone || w == ManyOff || w == SinceAdopted
}

// The reasons an answer could not be done, beside NotYet, NoWay, NotHere and
// InConflict.
const (
	// Refused: the group would publish nothing of a layer with it.
	Refused Why = "would keep the whole layer from being published, as its scan takes it for a secret"
	// ItsEvent: a handler goes to the layers with its event, or after it.
	ItsEvent Why = "goes with the rest of its event, which waits, stays here or was just written"
	// WentToo: a handler to keep is the same as one that went.
	WentToo Why = "is the same as one that went to the group, and went with it"
	// Repairs: what a file lost is not taken from the layers one by one.
	Repairs Why = "comes back by a repair of the file"
)

// Hold is a change that waits: why, and the digests of what the file and the
// layers held.
type Hold struct {
	Why      Why    `json:"why"`
	Live     string `json:"live"`
	Declared string `json:"declared"`
	// Since is the pattern it waited for before, and does still, when Why is
	// what the group did after.
	Since Why `json:"since,omitempty"`
}

// since is the pattern what is held waits for, "" for none.
func (h Hold) since() Why {
	if h.Why.pattern() {
		return h.Why
	}
	return h.Since
}

// Held is a Hold as it is said, and answered.
type Held struct {
	Hold
	// Pointer is the setting's or the rule's, which Name says; Part, the
	// digest of a handler of the event there, when only it waits.
	Pointer, Part string
	// Found are the ways what the file has looks like a credential, by rule
	// and name, whatever the reason it waits for: taking it publishes it.
	Found []string
}

// Name is the held thing as it may be said.
func (h Held) Name() string {
	if h.Pointer == "" {
		return "the settings file"
	}
	if h.Part != "" {
		return Name(h.Pointer) + ", a handler"
	}
	return Name(h.Pointer)
}

// own tells whether it is one of what is the file's own, and does not wait.
func (h Held) own() bool { return h.Why == HereOnly || h.Why == OutHere }

// ID names the held thing as it is now: the owner's answer gives it, and is
// for that alone. It changes when either side does.
func (h Held) ID() string {
	sum := sha256.Sum256([]byte(strings.Join([]string{h.Pointer, h.Part, string(h.Why), h.Live, h.Declared}, "\x00")))
	return hex.EncodeToString(sum[:4])
}

// Take is the owner's answer for a held thing.
type Take int

// The answers: the file's side goes into the layers, for every machine, as a
// removal when it has none; the layers' side goes into the file; or each
// stays as it is, and it is not asked again while the layers say the same.
const (
	TakeLive Take = iota + 1
	TakeDeclared
	TakeKeep
)

// ErrTake reports an answer for something that is not held, or not as it was
// when it was asked.
var ErrTake = errors.New("render: what waits is not what that answer was for: look at it again")

// returned counts a setting gone back to a value it had.
func (s *State) returned(name string, now int64) {
	s.Returns[name] = append(s.lately(name, now), now)
}

// lately are a setting's returns of the last day.
func (s *State) lately(name string, now int64) []int64 {
	return slices.DeleteFunc(slices.Clone(s.Returns[name]), func(at int64) bool { return now-at > aDay })
}

// came remembers a change of the group's as it is written over the value
// whose digest is before: that one, and those before another such change
// half an hour or less ago, as a session may hold a copy from before both.
func (s *State) came(name, before string, now int64) {
	a := Arrival{At: now, Before: []string{before}}
	if was, ok := s.Came[name]; ok && now-was.At <= backWithin {
		a.Before = append(slices.DeleteFunc(slices.Clone(was.Before), func(d string) bool { return d == before }), before)
	}
	s.Came[name] = a
}

// done takes v, which went into a layer, as what both have at ptr.
func (s *State) done(ptr, v string, now int64) {
	s.agree(ptr, v, now)
	delete(s.Came, nameOf(ptr))
}

// agree takes v as what the file and the layers both have at ptr.
func (s *State) agree(ptr, v string, now int64) {
	name := nameOf(ptr)
	if v == "" {
		delete(s.Base, ptr)
		delete(s.Last, name)
	} else {
		s.Base[ptr] = v
		s.Last[name] = digest(v)
	}
	if !machineKey(ptr) {
		s.see(name, digest(v), now)
	}
}

// Waits is why what a plan writes at pointer did not go into the file before,
// NotHere or Unchecked; "" when it was another value, or was not tried.
func (s State) Waits(pointer string, p Plan) Why {
	h := s.Held[nameOf(pointer)]
	if h.Why != NotHere && h.Why != Unchecked || p.State.Base == nil || h.Declared != digest(p.State.Base[pointer]) {
		return ""
	}
	return h.Why
}

// Undone returns the state of a profile whose capture of value at pointer is
// taken back, to what it was: back. One that looks like a credential, with
// nothing to go in its place, is this file's own from now on: the layers let
// it go, and the file does not.
func (s State) Undone(pointer, value, back string, now time.Time) State {
	s = s.clone()
	if v, ok := s.Doing[pointer]; ok && same(v, value) {
		s.done(pointer, value, now.Unix())
		delete(s.Doing, pointer)
	}
	if s.Base == nil || !same(s.Base[pointer], value) {
		return s
	}
	if !isHooks(pointer) {
		if back == "" && len(secretsOf(pointer, value)) > 0 {
			s.Kept[nameOf(pointer)] = Keep{}
			delete(s.Base, pointer)
		}
		return s
	}
	if kept, left, _, err := split(value, nil, back); err == nil && len(left) > 0 {
		for _, l := range left {
			s.KeptHooks[pointer] = append(s.KeptHooks[pointer], l.id())
		}
		s.agree(pointer, kept, now.Unix())
	}
	return s
}

// baseOf makes the base at ptr what it was.
func (s *State) baseOf(ptr string, was State) {
	if v, ok := was.Base[ptr]; ok {
		s.Base[ptr] = v
	} else {
		delete(s.Base, ptr)
	}
}

// arrivedAs makes what is remembered of the group's last change of a setting
// what it was.
func (s *State) arrivedAs(name string, was State) {
	if a, ok := was.Came[name]; ok {
		s.Came[name] = a
	} else {
		delete(s.Came, name)
	}
}

// holds remembers what the file holds that is not compared.
func (s *State) holds(l live) {
	s.Left, s.Apart = map[string][]string{}, map[string]string{}
	for ptr, left := range l.left {
		if len(left) > 0 {
			s.Left[ptr] = ids(left)
		}
	}
	without := l.outside
	if s.Plugins != nil {
		without = nil // remembered as they were, for when they are compared again
	}
	for _, values := range []Values{l.apart, without, l.hooks} {
		for ptr, v := range values {
			if v != "" { // an event whose hooks this look took away
				s.Apart[nameOf(ptr)] = digest(v)
			}
		}
	}
}

// see remembers a value the file held, to the day.
func (s *State) see(name, d string, now int64) {
	if s.Seen[name] == nil {
		s.Seen[name] = map[string]int64{}
	}
	if at, ok := s.Seen[name][d]; !ok || now-at >= aDay {
		s.Seen[name][d] = now
	}
}

// remember makes what the file held at this look, before and after the plan,
// the last look's, and every value of it seen. One that no earlier look saw
// was none before: first is set on the first look of a machine that joins,
// which knows of no earlier one, and read when there was a file. Without
// plugins, what is remembered of them stays.
func (s *State) remember(before, after Values, first, read, plugins bool, now int64) {
	last := map[string]string{}
	for name, d := range s.Last {
		if !plugins && outside(name) {
			last[name] = d
		}
	}
	for ptr, v := range after {
		last[nameOf(ptr)] = digest(v)
	}
	was := map[string]string{}
	for ptr, v := range before {
		was[nameOf(ptr)] = digest(v)
	}
	names := map[string]bool{}
	for _, values := range []Values{before, after} {
		for ptr := range values {
			if !machineKey(ptr) {
				names[nameOf(ptr)] = true
			}
		}
	}
	for name := range s.Last {
		if s.Seen[name] != nil && (plugins || !outside(name)) {
			names[name] = true // gone now, perhaps
		}
	}
	for name := range names {
		if s.Seen[name] == nil && !first {
			s.see(name, "", now)
		}
		if read {
			s.see(name, was[name], now)
		}
		s.see(name, last[name], now)
	}
	s.Last = last
	s.forget(now)
}

// forget drops what is too old to count.
func (s *State) forget(now int64) {
	for name, values := range s.Seen {
		for len(values) > 0 {
			oldest, at := "", int64(0)
			for d, t := range values {
				if at == 0 || t < at || t == at && d < oldest {
					oldest, at = d, t
				}
			}
			if now-at <= seenFor && len(values) <= seenMost {
				break
			}
			delete(values, oldest)
		}
		if len(values) == 0 {
			delete(s.Seen, name)
		}
	}
	maps.DeleteFunc(s.Came, func(_ string, a Arrival) bool { return now-a.At > seenFor })
	maps.DeleteFunc(s.Healed, func(_ string, at int64) bool { return now-at > aDay })
	for name := range s.Returns {
		if at := s.lately(name, now); len(at) > 0 {
			s.Returns[name] = at
		} else {
			delete(s.Returns, name)
		}
	}
}

// forgetTheFuture drops what was remembered at a time ahead of the clock,
// which was set back since: it would count for as long as it was ahead.
func (s *State) forgetTheFuture(now int64) {
	for _, values := range s.Seen {
		for d, at := range values {
			values[d] = min(at, now)
		}
	}
	maps.DeleteFunc(s.Came, func(_ string, a Arrival) bool { return a.At > now })
	maps.DeleteFunc(s.Healed, func(_ string, at int64) bool { return at > now })
	for name, at := range s.Returns {
		s.Returns[name] = slices.DeleteFunc(at, func(at int64) bool { return at > now })
	}
}

// clone copies the state, with every map there to write in but those of a
// plan under way.
func (s State) clone() State {
	c := State{Base: maps.Clone(s.Base), Meeting: s.Meeting, Adopted: s.Adopted, Plugins: s.Plugins.clone(), Kept: filled(s.Kept), KeptHooks: map[string][]string{}, Last: filled(s.Last),
		Seen: map[string]map[string]int64{}, Held: filled(s.Held), Came: filled(s.Came), Healed: filled(s.Healed),
		Returns: map[string][]int64{}, Doing: maps.Clone(s.Doing), Giving: maps.Clone(s.Giving)}
	for ptr, v := range s.KeptHooks {
		c.KeptHooks[ptr] = slices.Clone(v)
	}
	c.Left, c.Apart = maps.Clone(s.Left), maps.Clone(s.Apart)
	for name, v := range s.Seen {
		c.Seen[name] = maps.Clone(v)
	}
	for name, v := range s.Returns {
		c.Returns[name] = slices.Clone(v)
	}
	return c
}

func filled[V any](m map[string]V) map[string]V {
	if m == nil {
		return map[string]V{}
	}
	return maps.Clone(m)
}
