package apply

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/render"
)

// entryEvent is the event this program's own handler is of (design 35,
// "Notices").
const entryEvent = "SessionStart"

// talkEvents are the events of this program's handler of the conversations,
// each with the matcher of its group (research 79): a prompt, a /compact a
// person asked for, a session's end.
var talkEvents = []struct{ event, matcher string }{{"UserPromptSubmit", ""}, {"PreCompact", "manual"}, {"SessionEnd", ""}}

// handlers are the run's own handlers, each with its event and matcher: nil
// leaves the event as it is, "" takes ours out of it.
func (r Run) handlers() []handler {
	out := []handler{{entryEvent, "", r.Entry}}
	for _, e := range talkEvents {
		out = append(out, handler{e.event, e.matcher, r.Talk})
	}
	return out
}

type handler struct {
	event, matcher string
	entry          *string
}

// puts tells whether the run puts a handler in, rather than only taking out.
func (r Run) puts() bool {
	return slices.ContainsFunc(r.handlers(), func(h handler) bool { return h.entry != nil && *h.entry != "" })
}

// entries returns file with the run's own handlers as it wants them: what it
// takes out alone, without puts, or all, with them; as given, those of
// as.
func (r Run) entries(file []byte, puts bool, as ...handler) ([]byte, error) {
	if as == nil {
		as = r.handlers()
	}
	var err error
	for _, h := range as {
		if h.entry == nil || *h.entry != "" && !puts {
			continue
		}
		if file, err = render.PutEntryFor(file, h.event, h.matcher, *h.entry, r.Policy.Ours); err != nil {
			return nil, err
		}
	}
	return file, nil
}

// bare are the run's handlers, each of them taken out.
func (r Run) bare() []handler {
	none := ""
	var out []handler
	for _, h := range r.handlers() {
		if h.entry != nil {
			out = append(out, handler{h.event, h.matcher, &none})
		}
	}
	return out
}

// entryTimes is how often in a day the entry is put back in a file that had
// it: past that, a session keeps writing an old copy of the file, and is left
// to (S13).
const entryTimes = 3

// EntryDone is what became of this program's own entry in a run.
type EntryDone int

// What becomes of it: nothing, as it was as it should be; it was put in, or
// right; it was taken out; it is not put back any more today; Claude Code
// would refuse the file with it, or could not be asked; or the event is
// written in a way this program does not touch.
const (
	EntryLeft EntryDone = iota
	EntryPut
	EntryTaken
	EntryGoes
	EntryRefused
	EntryOdd
)

// entryDone remembers whether the file has the entry, and when it was put
// back in one that had lost it.
func (f *stateFile) entryDone(d EntryDone, want bool, now time.Time) {
	f.Entry = f.entryToday(now)
	if d == EntryPut && f.HasEntry {
		f.Entry = append(f.Entry, now.UTC())
	}
	switch d {
	case EntryPut:
		f.HasEntry = true
	case EntryLeft:
		f.HasEntry = want
	case EntryTaken:
		f.HasEntry = false
	case EntryGoes, EntryRefused, EntryOdd: // as it was
	}
}

func (f stateFile) entryToday(now time.Time) []time.Time {
	return slices.DeleteFunc(slices.Clone(f.Entry), func(at time.Time) bool { return now.Sub(at).Abs() > 24*time.Hour })
}

// entry puts this program's own entry in what the plan p makes of live, or
// takes it out. The rest of the plan stands whatever becomes of it.
func (r Run) entry(ctx context.Context, live []byte, f stateFile, p *render.Plan, out *Result) error {
	out.Entry, out.entryAsked, out.unasked, out.Already, out.EntryUnseen = EntryLeft, "", nil, 0, false
	if r.Entry == nil && r.Talk == nil || p.Lost() {
		return nil
	}
	file := p.Live
	if file == nil {
		file = live
	}
	if file == nil && !r.puts() {
		return nil
	}
	less, err := r.entries(file, false)
	if err != nil {
		out.Entry = EntryOdd
		return nil //nolint:nilerr // the file goes without it, which is said
	}
	with, err := r.entries(less, true)
	if err != nil {
		out.Entry = EntryOdd
		return nil //nolint:nilerr // the file goes without it, which is said
	}
	if slices.Equal(with, file) {
		return nil
	}
	if slices.Equal(with, less) {
		// Nothing to ask of Claude Code: there are hooks less.
		p.Live, out.Entry = with, EntryTaken
		return nil
	}
	// What is to be taken out goes whatever becomes of what is put in: it
	// needs no question (the review of 15c, G3).
	takeOut := func() {
		if !slices.Equal(less, file) {
			p.Live = less
		}
	}
	if len(f.entryToday(r.now())) >= entryTimes {
		out.Entry = EntryGoes
		takeOut()
		return nil
	}
	if r.Doctor == nil {
		out.Entry, out.unasked = EntryRefused, ErrNoDoctor
		takeOut()
		return nil
	}
	key := keyOf(r.Doctor.Build(), with)
	if key == f.EntryAsked { // it said no, and would again
		out.Entry, out.entryAsked = EntryRefused, key
		takeOut()
		return nil
	}
	problems, err := r.entryProblems(ctx, file, with, out)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || len(problems) > 0 {
		out.Entry, out.unasked, out.Already = EntryRefused, err, 0
		if err == nil {
			out.entryAsked = key
		}
		takeOut()
		return nil //nolint:nilerr // the file goes without it, which is said
	}
	p.Live, out.Entry = with, EntryPut
	return nil
}

// entryProblems are what Claude Code says is wrong with the entry: of file
// with it, and not of file with none, one of this program's before it left
// out too. Where something is said of file already, what the entry adds may be
// said in the same words, or not at all: it is asked about by itself too. A
// build that runs the hooks it is shown is shown none, so it is not asked.
func (r Run) entryProblems(ctx context.Context, file, with []byte, out *Result) ([]string, error) {
	if out.EntryUnseen = r.hidesHooks(); out.EntryUnseen {
		return nil, nil
	}
	bare, err := r.entries(file, false, r.bare()...)
	if err != nil {
		return nil, fmt.Errorf("apply: %w", err)
	}
	a := asker{doctor: r.Doctor, now: bare}
	problems, err := a.problems(ctx, with)
	if err != nil || len(problems) > 0 {
		return problems, err
	}
	// The first question of a build may be what says that it runs them.
	if out.EntryUnseen = r.hidesHooks(); out.EntryUnseen || len(a.said) == 0 {
		return nil, nil
	}
	for _, n := range a.said {
		out.Already += n
	}
	var alone []byte
	for _, h := range r.handlers() {
		if h.entry == nil || *h.entry == "" {
			continue
		}
		if alone, err = render.PutEntryFor(alone, h.event, h.matcher, *h.entry, r.Policy.Ours); err != nil {
			return nil, fmt.Errorf("apply: %w", err)
		}
	}
	return r.Doctor.Check(ctx, alone)
}

// hidesHooks tells whether Claude Code is not shown hooks.
func (r Run) hidesHooks() bool {
	h, ok := r.Doctor.(hidden)
	return ok && slices.Contains(h.Hidden(), "hooks")
}

var (
	// ErrBare reports a settings file that holds next to nothing of what its
	// profile declares: that is a loss, and nothing is added to it.
	ErrBare = errors.New("apply: the settings file holds next to nothing of what the profile declares: it may have lost it, so it is left as it is")
	// ErrWatched reports a profile with a hook of its own on a change of its
	// settings: writing them would run it.
	ErrWatched = errors.New("apply: the profile has a hook that runs when its settings change (ConfigChange): it is left as it is")
	// ErrNoFile reports a profile with no settings file.
	ErrNoFile = errors.New("apply: the profile has no settings file")
	// ErrEntry reports an entry Claude Code would refuse.
	ErrEntry = errors.New("apply: Claude Code does not take the settings file with the notices' entry in it: it is left as it is")
	// ErrUnasked reports an entry Claude Code could not be asked about.
	ErrUnasked = errors.New("apply: Claude Code could not be asked whether it takes the settings file with the notices' entry in it: it is left as it is")
	// ErrOdd reports hooks written in a way this program does not touch.
	ErrOdd = errors.New("apply: the settings file does not read, or its hooks of a session's start are no list: it is left as it is")
)

// PutEntry puts this program's own entry in the settings file, or takes it
// out, and does nothing else: nothing is compared, declared, published nor
// remembered, so it is for a profile no run is over too. It keeps what the
// file held, writes as a run does, and puts nothing in a file that is not
// whole; out of one it is taken all the same, as a hook whose program is gone
// fails at every session. Taken out of the very file an earlier one made, given as made, what
// is left is the file as it was before that one, to the byte.
func (r Run) PutEntry(ctx context.Context, preview bool, made *Made) (Result, error) {
	var out Result
	if r.Entry == nil && r.Talk == nil {
		return out, errors.New("apply: no entry to put")
	}
	s := r.store()
	if !preview {
		var release func()
		var err error
		if s, release, err = r.hold(ctx); err != nil {
			return out, err
		}
		defer release()
	}
	for n := 1; ; n++ {
		err := r.putEntry(ctx, s, preview, made, &out)
		if !errors.Is(err, errMoved) {
			return out, err
		}
		if n == passes {
			return out, fmt.Errorf("%w: %w, %d times", ErrBusy, err, n)
		}
	}
}

// Made is a file PutEntry put the entry in: where what it held before is
// kept, and the entry; Talk the conversations' entry, when it was the one put.
type Made struct {
	Before string `json:"before"`
	Entry  string `json:"entry"`
	Talk   string `json:"talk,omitempty"`
}

func (r Run) putEntry(ctx context.Context, s store, preview bool, made *Made, out *Result) error {
	file, err := r.still(ctx)
	if err != nil {
		return err
	}
	switch {
	case file.data != nil:
	case !r.puts():
		return nil // there is none to take out
	default:
		return ErrNoFile
	}
	if r.puts() {
		layers, err := r.lockedLayers(ctx)
		if err != nil {
			return err
		}
		if err := r.whole(file.data, layers); err != nil {
			return err
		}
	}
	p := render.Plan{}
	if err := r.entry(ctx, file.data, stateFile{}, &p, out); err != nil {
		return err
	}
	switch out.Entry {
	case EntryRefused:
		if out.unasked != nil {
			return fmt.Errorf("%w: %w", ErrUnasked, out.unasked)
		}
		return ErrEntry
	case EntryOdd:
		return ErrOdd
	case EntryTaken:
		if was := r.before(file.data, made); was != nil {
			p.Live = was
		}
	case EntryLeft, EntryPut, EntryGoes:
	}
	if preview || p.Live == nil {
		return nil
	}
	// Beside what a repair takes the place of, and not a run's copies: this
	// is no run, and a profile is not known by it.
	if out.Copy, err = s.keep("replaced", file.data, r.now()); err != nil {
		return err
	}
	return r.replace(file, p.Live)
}

// before is the file as it was before made, when now is what that made of it:
// nobody wrote it since; and when it is as this run wants it, none of the
// handlers it takes out in it (one put before the other may be in what the
// second kept). Nil when it is not, or is not known.
func (r Run) before(now []byte, made *Made) []byte {
	if made == nil {
		return nil
	}
	was, err := atomicfile.ReadFileLimit(made.Before, maxSettings)
	if err != nil {
		return nil
	}
	as := []handler{{entryEvent, "", &made.Entry}}
	if made.Entry == "" {
		as = nil
	}
	if made.Talk != "" {
		for _, e := range talkEvents {
			as = append(as, handler{e.event, e.matcher, &made.Talk})
		}
	}
	if len(as) == 0 {
		return nil
	}
	with, err := r.entries(was, true, as...)
	if err != nil || !slices.Equal(with, now) {
		return nil
	}
	if wants, err := r.entries(was, true); err != nil || !slices.Equal(wants, was) {
		return nil
	}
	return was
}

// whole tells whether a settings file is one to add to: it reads, holds most
// of what its profile declares, and none of its hooks would run for the
// change.
func (r Run) whole(data []byte, layers render.Sources) error {
	says, _, err := render.Says(layers, r.Home)
	if err != nil {
		return err
	}
	// A profile may have none of its plugins yet: they say nothing of what the
	// file lost.
	maps.DeleteFunc(says, func(ptr, _ string) bool { id, _ := render.Plugin(ptr); return id != "" || render.Market(ptr) != "" })
	has, err := render.Holds(data, r.Home, says)
	if err != nil {
		return err
	}
	if has == 0 && len(says) > 0 || len(says) >= 5 && has*2 < len(says) {
		return ErrBare
	}
	var f struct {
		Hooks map[string]json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal(trimMark(data), &f); err == nil {
		if v, ok := f.Hooks["ConfigChange"]; ok && string(v) != "[]" {
			return ErrWatched
		}
	}
	return nil
}

// NoHooks tells whether the settings file turns every hook off.
func (r Run) NoHooks() bool {
	file, err := r.read()
	if err != nil {
		return false
	}
	var f struct {
		Off bool `json:"disableAllHooks"`
	}
	return json.Unmarshal(trimMark(file.data), &f) == nil && f.Off
}

// HasEntry tells whether the settings file has this program's own entry. One
// that does not read, or whose hooks are of another shape, has none when it
// does not even name what the entry runs.
func (r Run) HasEntry() (bool, error) {
	file, err := r.read()
	if err != nil || file.data == nil {
		return false, err
	}
	none := ""
	all := []handler{{entryEvent, "", &none}}
	for _, e := range talkEvents {
		all = append(all, handler{e.event, e.matcher, &none})
	}
	without, err := r.entries(file.data, false, all...)
	if err != nil && !bytes.Contains(file.data, []byte("ruki-station")) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("apply: %w", err)
	}
	return !slices.Equal(without, file.data), nil
}

// LostEntry tells whether the settings file reads, and has no entry.
func (r Run) LostEntry() (bool, error) {
	file, err := r.read()
	if err != nil || file.data == nil {
		return file.data == nil, err
	}
	without, err := render.PutEntry(file.data, entryEvent, "", r.Policy.Ours)
	if err != nil {
		return false, fmt.Errorf("apply: %w", err)
	}
	return slices.Equal(without, file.data), nil
}
