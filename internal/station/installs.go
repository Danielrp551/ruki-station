package station

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/plugins"
	"github.com/Danielrp551/ruki-station/internal/render"
)

// A session of Claude Code installs what its settings have on and it has not
// met the marketplace of. What it leaves, the scheduled cycle installs (design
// 43).
const (
	// installTime is how long the scheduled cycle goes on installing, and
	// taskTime how long after it began: the system stops its task at ten
	// minutes.
	installTime = 3 * time.Minute
	taskTime    = 9*time.Minute + 30*time.Second
	// cloneTime is how long one may take to be fetched there, and callTime what
	// is left, at the least, when a call begins.
	cloneTime = time.Minute
	callTime  = cloneTime + 15*time.Second
	// takeOutTime is how long the scheduled cycle goes on taking out what was
	// left.
	takeOutTime = 30 * time.Second
	// wordTime is how long one that the owner asked for may take.
	wordTime = 10 * time.Minute
)

// Hurdle is what is in the way of installing a plugin that is missing.
type Hurdle string

const (
	// NoHurdle is none.
	NoHurdle Hurdle = ""
	// OfItsMarket is a marketplace that the settings file does not declare, or
	// not as the group does: that waits for a word.
	OfItsMarket Hurdle = "marketplace"
	// Undeclared is a marketplace that neither declares: nothing of it is
	// loaded, and nothing waits.
	Undeclared Hurdle = "undeclared"
	// OfASession is a marketplace that no session of the profile has met, or
	// not from where it is now: one fetches it as it starts.
	OfASession Hurdle = "session"
	// OfItsCopy is that the profile's copy of the marketplace does not have
	// it, and is fetched again only at the owner's word.
	OfItsCopy Hurdle = "copy"
	// OfItsName is an id that is given to no command, nor said: sessions alone
	// may install it.
	OfItsName Hurdle = "name"
)

// ByWord tells whether the owner's word is all that it takes: a refresh of the
// marketplace's copy, at the most.
func (h Hurdle) ByWord() bool { return h == NoHurdle || h == OfItsCopy }

// Missing is a plugin that is on in a profile, by its settings file and by the
// group, and not installed there.
type Missing struct {
	ID     string
	Hurdle Hurdle
	// Stale is set when the profile's copy of its marketplace does not have
	// it, and that marketplace updates itself: it is fetched again first.
	Stale  bool
	wanted plugins.Wanted
}

// missing are the plugins that are missing in the profile of r now. Those of a
// marketplace that is a folder are loaded where they are, and have a record
// that says otherwise.
func missing(r apply.Run) ([]Missing, error) {
	file, says, conflict, err := r.Members() // says has nothing of what is in conflict
	if err != nil {
		return nil, err
	}
	records, err := plugins.Read(filepath.Dir(r.File))
	if err != nil {
		return nil, err
	}
	var out []Missing
	for _, ptr := range slices.Sorted(maps.Keys(file)) {
		id, name := render.Plugin(ptr)
		if name == "" || !render.TurnsOn(file[ptr]) || !render.TurnsOn(says[ptr]) {
			continue
		}
		market := render.MarketAt(name)
		member, met := r.Home.Render(file[market]), ""
		if source, ok := records.Known[name]; ok {
			// As the settings' are kept, to be compared: Claude Code writes it
			// with its members in another order.
			if met, err = decl.Canonical(market, []byte(`{"source":`+string(source)+`}`)); err != nil {
				met = ""
			}
		}
		if render.MarketFolder(member) != "" || render.MarketFolder(met) != "" {
			continue
		}
		if i, ok := records.User(id); ok && i.Here() {
			continue
		}
		m := Missing{ID: id, wanted: plugins.Wanted{ID: id, Market: member}}
		ours := says[market] == "" && name == render.Official // known with no declaration
		offers, known := records.Offers(id)
		if name == render.Official {
			offers, known = false, false // an install fetches its copy again by itself
		}
		switch {
		case !plugins.ID.MatchString(id):
			m.Hurdle = OfItsName
		case member == "" && says[market] == "" && !conflict[market] && !ours:
			m.Hurdle = Undeclared
		case conflict[market], member == "" && !ours, member != "" && !ours && !render.SameSource(file[market], says[market]):
			m.Hurdle = OfItsMarket
		case met == "", member != "" && !render.SameSource(member, met):
			m.Hurdle = OfASession
		case !known || offers:
		case render.UpdatesItself(name, member):
			m.Stale = true
		default:
			m.Hurdle = OfItsCopy
		}
		out = append(out, m)
	}
	return out, nil
}

// Try is what is remembered of a plugin that is missing in a profile: since
// when, how many times it was tried and when the last was, and the code that
// one ended with, "" for one that did not end while this program was there.
type Try struct {
	Since time.Time `json:"since"`
	Tries int       `json:"tries,omitempty"`
	At    time.Time `json:"at,omitzero"`
	Code  string    `json:"code,omitempty"`
}

// Codes of this program's own: it was said to be installed and is not, and
// its author's marketplace does not have it.
const (
	NotThere   = "not_there"
	NotOffered = "not_offered"
)

// waits are how long after each try the next one is.
var waits = []time.Duration{0, 15 * time.Minute, time.Hour, 4 * time.Hour, 24 * time.Hour}

// due tells whether it may be tried now, after tries. A last one that is yet to
// come is a clock's that moved.
func (t Try) due(now time.Time, tries int) bool {
	return t.At.After(now) || now.Sub(t.At) >= waits[min(tries, len(waits)-1)]
}

// dueFor is due for a plugin that is missing as m is: one that its marketplace
// did not have, and has now, does not wait.
func (t Try) dueFor(m Missing, now time.Time) bool {
	return t.due(now, t.Tries) || t.Code == NotOffered && !m.Stale
}

// noted is what is remembered of the installs of a profile.
type noted struct {
	Tries map[string]Try `json:"tries"`
	// Needs are, by plugin, what came with it as it needs them, and was not on
	// in the profile: it is not loaded there for as long as one is not.
	Needs map[string]need `json:"needs,omitempty"`
	// Out are the plugins whose record is to be taken out still (settle).
	Out map[string]Leftover `json:"out,omitempty"`
}

// Leftover is a record that a call left and is to be taken out: that one, by
// when it says that it was made, and what came of trying.
type Leftover struct {
	Record string `json:"record"`
	Try
}

// need is what one install of a plugin needs: another of it, by its record,
// may need other things.
type need struct {
	Version string   `json:"version"`
	At      string   `json:"at"`
	IDs     []string `json:"ids"`
}

func notedPath(r apply.Run) string { return filepath.Join(r.Dir, "installs.json") }

// notedOf reads it. What is not of this shape is begun again; a file that
// cannot be read now is an error, as what it holds is not known.
func notedOf(r apply.Run) (noted, error) {
	var n noted
	data, err := atomicfile.ReadFileLimit(notedPath(r), maxDeclaration)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return noted{}, fmt.Errorf("station: the notes of the installs cannot be read: %w", atomicfile.Reason(err))
	case json.Unmarshal(data, &n) != nil:
		n = noted{}
	}
	if n.Tries == nil {
		n.Tries = map[string]Try{}
	}
	if n.Needs == nil {
		n.Needs = map[string]need{}
	}
	if n.Out == nil {
		n.Out = map[string]Leftover{}
	}
	return n, nil
}

// of has n say of the plugins ids what o does.
func (n noted) of(o noted, ids ...string) {
	for _, id := range ids {
		put(n.Tries, o.Tries, id)
		put(n.Needs, o.Needs, id)
		put(n.Out, o.Out, id)
	}
}

func put[V any](into, from map[string]V, id string) {
	if v, ok := from[id]; ok {
		into[id] = v
	} else {
		delete(into, id)
	}
}

// keep writes what n has of the plugins ids, beside what the file has of any
// other by now: another command may be at it.
func (n noted) keep(r apply.Run, ids ...string) error {
	now, err := notedOf(r)
	if err != nil {
		return err
	}
	now.of(n, ids...)
	data, err := json.Marshal(now)
	if err != nil {
		return fmt.Errorf("station: %w", err)
	}
	if err := atomicfile.Replace(notedPath(r), append(data, '\n')); err != nil {
		return fmt.Errorf("station: the notes of the installs cannot be written: %w", atomicfile.Reason(err))
	}
	return nil
}

// Unloaded is a plugin that is installed in a profile and not loaded there,
// and what it needs that is not on.
type Unloaded struct {
	ID    string
	Needs []string
}

// unloaded are those of n, by the profile's settings file and its records now.
func (n noted) unloaded(file render.Values, recorded map[string]plugins.Install) []Unloaded {
	var out []Unloaded
	for _, id := range slices.Sorted(maps.Keys(n.Needs)) {
		is := n.Needs[id]
		off := slices.DeleteFunc(slices.Clone(is.IDs), func(other string) bool { return render.TurnsOn(file[render.PluginAt(other)]) })
		if i, ok := recorded[id]; ok && i.Version == is.Version && i.At == is.At && render.TurnsOn(file[render.PluginAt(id)]) && len(off) > 0 {
			out = append(out, Unloaded{id, off})
		}
	}
	return out
}

// Brought is a plugin that was installed, and at which version.
type Brought struct{ ID, Version string }

// Left is a plugin that is missing still.
type Left struct {
	Missing
	Try
}

// Installs is what the scheduled cycle did of the plugins of one profile.
type Installs struct {
	Profile string
	Done    []Brought
	// Undone are those that the owner uninstalled while they came.
	Undone   []string
	Left     []Left
	Unloaded []Unloaded
	// Leftovers are the records that could not be taken out, by plugin.
	Leftovers map[string]Leftover
	Err       error
}

// InstallLoop installs what is missing in each profile that this machine's
// scheduled cycle is over, a cycle that began at began. ready tells whether
// claude can be asked, in the time there is, and is called once, when there is
// something to ask.
// each is told of one profile as it ends, but of one whose settings or records
// do not read, which is said of them already.
func (s Station) InstallLoop(ctx context.Context, began time.Time, claude plugins.Claude, ready func(context.Context) error, each func(Installs)) error {
	runs, err := s.loopRuns()
	if err != nil {
		return err
	}
	now := time.Now()
	until := now.Add(installTime)
	if last := began.Add(taskTime); last.Before(until) {
		until = last
	}
	ctx, stop := context.WithDeadline(ctx, until)
	defer stop()
	claude.Clone = cloneTime
	once := asked(ctx, ready)
	for _, r := range runs {
		if out, ok := installMissing(ctx, r, claude, once); ok {
			each(out)
		}
	}
	return nil
}

// loopRuns are the runs over the profiles of the scheduled cycle that were
// applied whole once.
func (s Station) loopRuns() ([]apply.Run, error) {
	ids, err := s.Looping()
	if err != nil {
		return nil, err
	}
	var out []apply.Run
	for _, id := range ids {
		r, err := s.ProfileRun(id, s.ClaudeCode())
		if err != nil {
			continue
		}
		if at, err := r.LastApplied(); err == nil && !at.IsZero() {
			out = append(out, r)
		}
	}
	return out, nil
}

// asked is ready, called once.
func asked(ctx context.Context, ready func(context.Context) error) func() error {
	var err error
	done := false
	return func() error {
		if !done {
			done, err = true, ready(ctx)
		}
		return err
	}
}

// TakeOutLoop takes out, in each profile that this machine's scheduled cycle
// is over, the records that a call of a cycle before left and could not be taken
// out then. It goes before the settings are brought together: that would take
// such a record for somebody's doing. What keeps it from that is said by
// InstallLoop.
func (s Station) TakeOutLoop(ctx context.Context, claude plugins.Claude, ready func(context.Context) error) error {
	runs, err := s.loopRuns()
	if err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(ctx, takeOutTime)
	defer stop()
	once := asked(ctx, ready)
	for _, r := range runs {
		n, err := notedOf(r)
		if err != nil || len(n.left(false)) == 0 || once() != nil {
			continue
		}
		_ = takeOut(ctx, r, claude, n, n.left(false)) // the next cycle goes on
	}
	return nil
}

// enough tells whether a call may begin in the time there is.
func enough(ctx context.Context) bool {
	last, ok := ctx.Deadline()
	return ctx.Err() == nil && (!ok || time.Until(last) >= callTime)
}

// installMissing is one profile's turn. ok is false when nothing is known of
// it.
func installMissing(ctx context.Context, r apply.Run, claude plugins.Claude, ready func() error) (out Installs, ok bool) {
	out.Profile = r.ID
	list, err := missing(r)
	if err != nil {
		return out, false
	}
	n, err := notedOf(r)
	if err != nil {
		out.Err = err
		return out, true
	}
	was := n.Tries
	n.Tries = map[string]Try{}
	for _, m := range list {
		t, now := was[m.ID], time.Now().UTC()
		if t.Since.IsZero() || t.Since.After(now) {
			t.Since = now
		}
		n.Tries[m.ID] = t
	}
	if !maps.Equal(was, n.Tries) {
		both := maps.Clone(was)
		maps.Copy(both, n.Tries)
		if err := n.keep(r, slices.Collect(maps.Keys(both))...); err != nil {
			out.Err = err
			return out, true
		}
	}
	can := func() bool {
		if !enough(ctx) {
			return false // the next cycle goes on
		}
		out.Err = ready()
		return out.Err == nil && enough(ctx)
	}
	slices.SortStableFunc(list, func(a, b Missing) int { return cmp.Compare(n.Tries[a.ID].Tries, n.Tries[b.ID].Tries) })
	for _, m := range list {
		if out.Err != nil {
			break
		}
		if m.Hurdle != NoHurdle || !n.Tries[m.ID].dueFor(m, time.Now()) {
			continue
		}
		if !can() {
			break
		}
		did, err := installOne(ctx, r, claude, m.ID, false, n)
		if did.ID != "" {
			out.Done = append(out.Done, did)
		}
		if errors.Is(err, errUndone) {
			out.Undone = append(out.Undone, m.ID)
		} else {
			out.Err = err
		}
	}
	// What is there now, and not what each call said: one may bring another.
	if list, err = missing(r); err != nil {
		return out, true
	}
	for _, m := range list {
		out.Left = append(out.Left, Left{m, n.Tries[m.ID]})
	}
	if file, _, _, err := r.Members(); err == nil {
		if recorded, err := plugins.Recorded(filepath.Dir(r.File)); err == nil {
			out.Unloaded = n.unloaded(file, recorded)
		}
	}
	out.Leftovers = n.Out
	return out, true
}

// errUndone reports a plugin that the owner uninstalled while it came.
var errUndone = errors.New("station: it was uninstalled meanwhile")

// recordsEvery is how often the records are read while a call runs.
const recordsEvery = 200 * time.Millisecond

// wentMeanwhile runs do, a call over the plugins of the profile whose folder is
// dir, and returns the records as it began, with the plugins that had none at
// some moment since the profile was looked at (had) or since then. A call takes
// no record out on its way to a new one: that is an uninstall, of a person, or
// of a session at their word.
func wentMeanwhile(dir string, had map[string]bool, do func() error) (began map[string]plugins.Install, went map[string]bool, err error) {
	began, err = plugins.Recorded(dir)
	for range 5 { // no file, where there was one: it is being written
		if err != nil || began != nil || len(had) == 0 {
			break
		}
		time.Sleep(recordsEvery)
		began, err = plugins.Recorded(dir)
	}
	if err != nil {
		return nil, nil, err
	}
	watched := map[string]bool{}
	if began == nil {
		began = map[string]plugins.Install{} // and nothing is told by what it had
	} else {
		maps.Copy(watched, had)
	}
	for id := range began {
		watched[id] = true
	}
	went = map[string]bool{}
	look := func() {
		now, err := plugins.Recorded(dir)
		if err != nil || now == nil && len(began) > 0 {
			return // being written
		}
		for id := range watched {
			if _, ok := now[id]; !ok {
				went[id] = true
			}
		}
	}
	look()
	ended, over := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		t := time.NewTicker(recordsEvery)
		defer t.Stop()
		for {
			select {
			case <-ended:
				return
			case <-t.C:
				look()
			}
		}
	}()
	err = do()
	close(ended)
	<-over
	return began, went, err
}

// installOne installs the plugin id in the profile of r, if it is missing and
// nothing is in the way still, and keeps what became of it in n. word is the
// owner's: its marketplace is fetched again first in any case. The error is of
// what keeps the rest from being installed too, or errUndone: a call that
// failed is a try with a code.
func installOne(ctx context.Context, r apply.Run, claude plugins.Claude, id string, word bool, n noted) (done Brought, err error) {
	// look reads it again: may tells whether it may be installed now.
	look := func() (m Missing, is, may bool, err error) {
		list, err := missing(r)
		i := slices.IndexFunc(list, func(m Missing) bool { return m.ID == id })
		if err != nil || i < 0 {
			return Missing{}, false, false, err
		}
		h := list[i].Hurdle
		return list[i], true, h == NoHurdle || word && h.ByWord(), nil
	}
	m, is, may, err := look()
	if err != nil {
		return done, err
	}
	// Another command may have been at it since n was read.
	now, err := notedOf(r)
	if err != nil {
		return done, err
	}
	since := n.Tries[id].Since
	n.of(now, id)
	if !is {
		delete(n.Tries, id)
		return done, n.keep(r, id)
	}
	if !may || !word && !n.Tries[id].dueFor(m, time.Now()) {
		return done, nil
	}
	had, err := r.Recorded()
	if err != nil {
		return done, err
	}
	// Noted before it begins: one cut in the middle was tried.
	before := n.Tries[id]
	t := before
	t.Tries, t.At, t.Code = t.Tries+1, time.Now().UTC(), ""
	if t.Since.IsZero() {
		t.Since = since
	}
	if t.Since.IsZero() {
		t.Since = t.At
	}
	n.Tries[id] = t
	if err := n.keep(r, id); err != nil {
		return done, err
	}
	noTry := func(err error) (Brought, error) {
		n.Tries[id] = before
		return done, errors.Join(err, n.keep(r, id))
	}
	dir := filepath.Dir(r.File)
	_, market, _ := strings.Cut(id, "@")
	if word && market != render.Official || m.Stale {
		if err = claude.Refresh(ctx, dir, m.wanted); err == nil {
			if m, is, may, err = look(); err != nil {
				return done, err
			}
			switch {
			case is && (m.Stale || m.Hurdle == OfItsCopy):
				err = plugins.Failed{Command: "install", Code: NotOffered}
			case is && !may, is && !enough(ctx):
				return noTry(nil) // another cycle's
			}
		}
	}
	undone := false
	var after error // of what the call left of others
	if err == nil && is {
		var began map[string]plugins.Install
		var went map[string]bool
		began, went, err = wentMeanwhile(dir, had, func() error { return claude.Install(ctx, dir, m.wanted) })
		if began == nil {
			return done, err
		}
		if !errors.Is(err, plugins.ErrNotBegun) {
			undone, after = settle(ctx, r, claude, id, began, went, n)
		}
	}
	if errors.Is(err, plugins.ErrNotBegun) {
		return noTry(err)
	}
	if undone {
		delete(n.Tries, id)
		return done, errors.Join(errUndone, n.keep(r, id))
	}

	// What became of it is in the profile, whatever the call said.
	if _, is, _, bad := look(); bad != nil {
		return done, errors.Join(after, bad)
	} else if !is {
		delete(n.Tries, id)
		recorded, bad := plugins.Recorded(dir)
		if bad != nil {
			return done, errors.Join(after, bad)
		}
		if i, ok := recorded[id]; ok && i.Here() {
			done = Brought{ID: id, Version: i.Version}
		}
		return done, errors.Join(after, n.keep(r, id))
	}
	var failed plugins.Failed
	switch {
	case errors.As(err, &failed):
		t.Code = failed.Code
	case err == nil:
		t.Code = NotThere
	case !errors.Is(err, plugins.ErrUnderWay):
		return done, errors.Join(after, err)
	}
	n.Tries[id] = t
	return done, errors.Join(after, n.keep(r, id))
}

// settle puts right the records that a call for the plugin id left of what is
// not on in the profile, which would be taken for somebody's doing: began are
// those of when it began, and went the plugins that had none at some moment
// (wentMeanwhile). One that went, and is there again with nothing of it in the
// settings file, was uninstalled, and is so again: undone tells it of id. One
// that the call brought of what the group does not have on either, as id needs
// it, is taken out too; id is not loaded then, as it would not be without this,
// and that is kept in n. What cannot be taken out now is kept for later.
func settle(ctx context.Context, r apply.Run, claude plugins.Claude, id string, began map[string]plugins.Install, went map[string]bool, n noted) (undone bool, err error) {
	now, err := plugins.Recorded(filepath.Dir(r.File))
	if err != nil {
		return false, err
	}
	file, says, _, err := r.Members()
	if err != nil {
		return false, err
	}
	var needs, out []string
	for _, other := range slices.Sorted(maps.Keys(now)) {
		ptr := render.PluginAt(other)
		if render.TurnsOn(file[ptr]) {
			continue
		}
		was, had := began[other]
		brought := now[other].Auto && !had     // what a person installs meanwhile does not say so
		plain := plugins.ID.MatchString(other) // any other is given to no command, and stays
		if other != id && (brought || had && was.At != now[other].At) {
			needs = append(needs, other)
		}
		if plain && (went[other] && file[ptr] == "" || brought && !render.TurnsOn(says[ptr])) {
			out = append(out, other)
			n.Out[other] = Leftover{Record: now[other].At}
		}
	}
	if delete(n.Needs, id); len(needs) > 0 {
		n.Needs[id] = need{Version: now[id].Version, At: now[id].At, IDs: needs}
	}
	if err := n.keep(r, append(out, id)...); err != nil {
		return false, err
	}
	return slices.Contains(out, id), takeOut(ctx, r, claude, n, out)
}

// left are the plugins whose record is to be taken out, those due alone unless
// all is set: one is tried again as an install is, but for the first time, at
// once.
func (n noted) left(all bool) []string {
	var out []string
	for _, id := range slices.Sorted(maps.Keys(n.Out)) {
		if l := n.Out[id]; all || l.due(time.Now(), l.Tries-1) {
			out = append(out, id)
		}
	}
	return out
}

// takeOut takes out the records of the plugins ids, each if it is the one that
// was left and what it is of is not on in the profile still. The error is of
// what keeps the rest from it too.
func takeOut(ctx context.Context, r apply.Run, claude plugins.Claude, n noted, ids []string) error {
	dir := filepath.Dir(r.File)
	for _, id := range ids {
		l := n.Out[id]
		recorded, err := plugins.Recorded(dir)
		if err != nil {
			return err
		}
		file, _, _, err := r.Members()
		if err != nil {
			return err
		}
		if i, ok := recorded[id]; ok && i.At == l.Record && !render.TurnsOn(file[render.PluginAt(id)]) {
			before := l
			l.Tries, l.At, l.Code = l.Tries+1, time.Now().UTC(), ""
			if l.Since.IsZero() {
				l.Since = l.At
			}
			n.Out[id] = l
			if err := n.keep(r, id); err != nil {
				return err
			}
			err := claude.TakeOut(ctx, dir, id)
			var failed plugins.Failed
			switch {
			case errors.Is(err, plugins.ErrNotBegun):
				n.Out[id] = before
				return errors.Join(err, n.keep(r, id))
			case errors.As(err, &failed):
				l.Code = failed.Code
			}
			if err != nil {
				n.Out[id] = l
				if err := n.keep(r, id); err != nil {
					return err
				}
				continue
			}
		}
		delete(n.Out, id)
		if err := n.keep(r, id); err != nil {
			return err
		}
	}
	return nil
}

// ErrNotMissing reports a plugin that is missing in no profile applied here.
var ErrNotMissing = errors.New("station: it is missing in no profile applied here: it is installed where the group has it on, or the group has it on in none (config plugins says)")

// Placed is what became, in one profile, of a plugin that the owner asked for:
// installed (Did), or what is in the way (Left); Already is set when something
// else installed it meanwhile, and Gone when it is not on there any more.
type Placed struct {
	Profile string
	Did     Brought
	Left
	Already, Gone bool
	Err           error
}

// MissingIn are the profiles applied here in which the plugin id is missing,
// each with what is in the way.
func (s Station) MissingIn(id string) ([]Left, []apply.Run, error) {
	runs, err := s.claudeRuns()
	if err != nil {
		return nil, nil, err
	}
	var lefts []Left
	var in []apply.Run
	for _, r := range runs {
		if !r.Known() {
			continue
		}
		list, err := missing(r)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", r.ID, err)
		}
		if i := slices.IndexFunc(list, func(m Missing) bool { return m.ID == id }); i >= 0 {
			n, err := notedOf(r)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: %w", r.ID, err)
			}
			lefts, in = append(lefts, Left{list[i], n.Tries[id]}), append(in, r)
		}
	}
	if len(in) == 0 {
		return nil, nil, ErrNotMissing
	}
	return lefts, in, nil
}

// InstallPlugin installs the plugin id in each profile applied here where it
// is missing, whatever its tries, its marketplace fetched again first, and
// tells each as it ends. It is the owner's word that runs it.
func (s Station) InstallPlugin(ctx context.Context, claude plugins.Claude, id string, each func(Placed)) error {
	all, err := s.claudeRuns()
	if err != nil {
		return err
	}
	for _, r := range all { // of a profile that no cycle is over this is the only turn
		if n, err := notedOf(r); r.Known() && err == nil && len(n.Out) > 0 {
			if err := takeOut(ctx, r, claude, n, n.left(true)); err != nil {
				return fmt.Errorf("%s: %w", r.ID, err)
			}
		}
	}
	lefts, runs, err := s.MissingIn(id)
	if err != nil {
		return err
	}
	claude.Clone, claude.Most = wordTime, wordTime+time.Minute
	for i, r := range runs {
		if err := ctx.Err(); err != nil {
			return err
		}
		p := Placed{Profile: r.ID, Left: lefts[i]}
		n, err := notedOf(r)
		if err != nil {
			p.Err = err
			each(p)
			continue
		}
		p.Did, p.Err = installOne(ctx, r, claude, id, true, n)
		p.Try = n.Tries[id]
		// What is in the way now, and not as it began.
		list, err := missing(r)
		if err != nil {
			p.Err = errors.Join(p.Err, err)
		} else if i := slices.IndexFunc(list, func(m Missing) bool { return m.ID == id }); i >= 0 {
			p.Missing = list[i]
		} else if p.Did.ID == "" && p.Err == nil {
			file, _, _, err := r.Members()
			p.Gone = err == nil && !render.TurnsOn(file[render.PluginAt(id)])
			p.Already = !p.Gone
		}
		each(p)
	}
	return nil
}
