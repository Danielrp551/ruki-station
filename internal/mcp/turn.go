package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/mcpkey"
)

// Turn brings the servers of one profile and those that the group declares for
// it together.
type Turn struct {
	// ID is the profile's, File its .claude.json, and Dir where what is
	// remembered of it is kept.
	ID, File, Dir string
	Machine       Machine
	Kept          mcpkey.Kept
	// Declared reads the profile's list, nil when there is none.
	Declared func(ctx context.Context) ([]byte, error)
	// Edit changes it, with nothing else at it meanwhile.
	Edit   func(ctx context.Context, edit func(data []byte) ([]byte, error)) error
	Claude Claude
	// Comes opens a key that the group has and this machine does not keep: no key
	// is kept here before somebody says yes to a profile that names it, and a look
	// before that tells what the yes would do. Nothing of it is kept.
	Comes func(id string) (mcpkey.Key, bool)
	// Finds tells whether a server's program is on this machine; nil asks none.
	Finds func(program string) bool
	// Now is the clock, nil for the system's.
	Now func() time.Time
	// asks tells that this only looks: what the last turn found of a program
	// counts then.
	asks bool
	// at is told each step as it is about to be done: a test stops there.
	at func(step string) error
}

// Answer is the owner's word for what waits.
type Answer int

// The answers: the file's side goes to the group, the group's to the file, or
// the server is this machine's own from now on.
const (
	TakeLive Answer = iota + 1
	TakeDeclared
	TakeHere
	// TakeAllow lets a key go to the new address, or command, of its server,
	// whichever side has it.
	TakeAllow
)

// Options are what a turn is asked beside its own.
type Options struct {
	// Yes is a person's word that this profile's servers are to be kept alike.
	Yes bool
	// Take are the answers, by the code of what each is for.
	Take map[string]Answer
}

// Done is a step with what became of it.
type Done struct {
	Step
	// Did tells that it was done, and Err why not.
	Did bool
	Err error
	// Sealed are how many keys left the file for this program's keeping.
	Sealed int
	// SignIn tells that its owner may have to sign in to it again.
	SignIn bool
}

// Result is what a turn found and did.
type Result struct {
	Steps []Done
	// NoList tells that the group has no list for the profile: nothing is done.
	NoList bool
	// Shut are the ids of the keys kept here that do not open.
	Shut []string
	// More tells that the time ended before the steps did.
	More bool
}

var (
	// ErrNever reports a profile whose servers no person said yes to: the first
	// time is theirs, as it takes keys out of a file and programs may come.
	ErrNever = errors.New("mcp: the servers of this profile were never said to be kept alike here")
	// ErrBusy reports a profile another turn is at.
	ErrBusy = errors.New("mcp: another turn is at this profile")
	// ErrFile reports a .claude.json that does not read.
	ErrFile = errors.New("mcp: the profile's .claude.json does not read")
	// ErrTake reports an answer for what does not wait, or not as it was shown.
	ErrTake = errors.New("mcp: what waits is not what that answer was for: look at it again")

	// errMoved reports a server that is not as the turn saw it: the next does it.
	errMoved = errors.New("mcp: it changed meanwhile")
	// errStopped is what a test stops a turn with.
	errStopped = errors.New("mcp: stopped")
)

func (t Turn) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

func (t Turn) step(name string) error {
	if t.at == nil {
		return nil
	}
	return t.at(name)
}

// Preview tells what a turn would do, and does nothing.
func (t Turn) Preview(ctx context.Context) (Result, error) {
	st, err := t.load()
	if err != nil {
		return Result{}, err
	}
	t.asks = true
	v, err := t.look(ctx, st)
	if err != nil || v == nil {
		return Result{NoList: err == nil}, err
	}
	return v.result(), nil
}

func (v *view) result() Result {
	var out Result
	named := map[string]bool{}
	for _, s := range v.steps {
		out.Steps = append(out.Steps, Done{Step: s})
		for _, f := range []*Form{s.Live, s.Declared} {
			if f != nil {
				for _, id := range f.IDs() {
					named[id] = true
				}
			}
		}
	}
	// One that nothing names any more keeps no server from its key.
	for _, id := range v.keys.shut {
		if named[id] {
			out.Shut = append(out.Shut, id)
		}
	}
	return out
}

// Run is a turn. What it did before an error, or before its time ended, stays
// done, and the next goes on from there: each key is kept first, then the group
// told, and the file written last, with what was agreed remembered about it.
func (t Turn) Run(ctx context.Context, o Options) (Result, error) {
	if err := os.MkdirAll(t.Dir, 0o700); err != nil {
		return Result{}, fmt.Errorf("mcp: %w", err)
	}
	lock, err := lockfile.Acquire(filepath.Join(t.Dir, "servers.lock"))
	if errors.Is(err, lockfile.ErrHeld) {
		return Result{}, ErrBusy
	}
	if err != nil {
		return Result{}, fmt.Errorf("mcp: %w", err)
	}
	defer func() { _ = lock.Release() }()
	st, err := t.load()
	if err != nil {
		return Result{}, err
	}
	if st.Yes.IsZero() && !o.Yes {
		return Result{}, ErrNever
	}
	v, err := t.look(ctx, st)
	if err != nil || v == nil {
		return Result{NoList: err == nil}, err
	}
	out := v.result()
	if st.Yes.IsZero() {
		st.Yes = t.now()
	}
	if err := t.answer(o.Take, &st, v, out.Steps); err != nil {
		return out, err
	}
	// Remembered before anything is done, whatever cuts the turn after it.
	if st.asks(out.Steps) {
		if err := t.save(st); err != nil {
			return out, err
		}
	}
	if err := t.publish(ctx, &st, v, out.Steps); err != nil {
		return out, err
	}
	for i := range out.Steps {
		d := &out.Steps[i]
		if d.Err != nil || d.What == Nothing || d.What == Wait || (d.What == Capture || d.What == CaptureGone) && !d.Did {
			continue
		}
		if enough(ctx) {
			out.More = true
			break
		}
		d.Err = t.file(ctx, &st, v, d)
		d.Did = d.Err == nil
		if errors.Is(d.Err, errStopped) {
			return out, d.Err
		}
	}
	for _, d := range out.Steps {
		st.tells(d, t.now())
		if delete(st.Lacks, d.Name); d.What == Wait && d.Why == NoProgram {
			st.Lacks[d.Name] = digest(d.Declared.Shape)
		}
	}
	// The file is taken as it is once nothing of it waits for that.
	if v.file.there && !slices.ContainsFunc(out.Steps, func(d Done) bool { return d.What == Wait && d.Why == MadeAgain }) {
		st.File = v.file.id.with(st.File)
	}
	// One that could not be done is no turn that ended whole: its owner is told
	// when it goes on so.
	if !out.More && !slices.ContainsFunc(out.Steps, func(d Done) bool { return d.Err != nil }) {
		st.Ended = t.now()
	}
	return out, t.save(st)
}

// enough tells that there is no time for one more write.
func enough(ctx context.Context) bool {
	if ctx.Err() != nil {
		return true
	}
	end, ok := ctx.Deadline()
	return ok && time.Until(end) < 3*time.Second
}

// answer makes what waits into what the owner said.
func (t Turn) answer(take map[string]Answer, st *state, v *view, steps []Done) error {
	left := maps.Clone(take)
	for i := range steps {
		d := &steps[i]
		code := d.Code(t.ID)
		a, ok := take[code]
		if !ok || d.What != Wait {
			continue
		}
		delete(left, code)
		if a == TakeAllow {
			if d.Why != AnotherPlace {
				return fmt.Errorf("%w: %s", ErrTake, d.Why)
			}
			if a = TakeDeclared; d.LiveElsewhere {
				a = TakeLive
			}
		}
		var err error
		switch {
		case d.Own && d.Why == AnotherPlace && d.Live != nil && !d.LiveAway && take[code] == TakeAllow:
			d.What, d.Why = Rewrite, ""
			if *d.Live, err = t.moved(*d.Live, v); err != nil {
				return err
			}
			continue
		case a == TakeHere && (d.Live != nil || d.LiveLeft != ""):
			st.Here[d.Name] = true
			st.forget(d.Name)
			d.What, d.Did = Nothing, true
			continue
		case a == TakeLive && d.Live != nil && !d.LiveAway:
			d.What = Capture
			if d.LiveElsewhere {
				*d.Live, err = t.moved(*d.Live, v)
			}
		case a == TakeLive && d.Live == nil && d.LiveLeft == "":
			d.What = CaptureGone
		case a == TakeDeclared && d.Conflict:
			return fmt.Errorf("%w: two machines declared it apart, and neither is the group's: config resolve chooses", ErrTake)
		case a == TakeDeclared && d.Declared == nil && d.DeclaredLeft == "" && (d.Live != nil || d.LiveLeft != ""):
			d.What = Remove
		case a == TakeDeclared && d.Declared != nil && !d.KeyAway && !d.Declared.Has(Old):
			d.What = Write
			if d.DeclaredElsewhere {
				*d.Declared, err = t.moved(*d.Declared, v)
			}
		default:
			return fmt.Errorf("%w: %s", ErrTake, d.Why)
		}
		if err != nil {
			return err
		}
		delete(st.Here, d.Name)
		d.Own = false
		delete(st.Refused, d.Name)
		delete(st.Rewritten, d.Name)
	}
	if len(left) > 0 {
		return ErrTake
	}
	return nil
}

// moved is f with each of its keys that is kept for another place kept for f's
// too: a key never changes, so it is another, with the same value.
func (t Turn) moved(f Form, v *view) (Form, error) {
	ids := map[string]string{}
	for field, id := range f.Keys {
		k, ok := v.keys.byID[id]
		if !ok || k.Place == f.Place {
			continue
		}
		k.Place = f.Place
		to, err := t.keep(k, v)
		if err != nil {
			return f, err
		}
		ids[field] = to
	}
	return f.With(ids)
}

// keep keeps k, under the id that it has if it is kept already.
func (t Turn) keep(k mcpkey.Key, v *view) (string, error) {
	if id, ok := v.keys.ring(nil).ID(k); ok {
		return id, nil
	}
	id := mcpkey.NewID()
	if err := t.Kept.Save(id, k); err != nil {
		return "", err
	}
	v.keys.add(id, k)
	return id, nil
}

// change is an edit of one server in the group's list, from what was seen there
// to value, nil for none.
type change struct {
	step  *Done
	value json.RawMessage
}

// publish keeps the keys that are in the open, and tells the group what goes to
// it.
func (t Turn) publish(ctx context.Context, st *state, v *view, steps []Done) error {
	var changes []change
	for i := range steps {
		d := &steps[i]
		f := d.Live
		if (d.What == Write || d.What == Remove) && d.Live != nil && d.Live.Open {
			// The file's goes, at its owner's word, and its key with it: it is
			// kept first, as any. Nothing names it, which is said.
			sealed := d.Sealed
			if d.Err = t.seal(st, d.Live, v, d); d.Err != nil {
				continue
			}
			d.Sealed = sealed
		}
		switch d.What {
		case CaptureGone:
			changes = append(changes, change{d, nil})
			continue
		case Capture, Rewrite, Remember:
		case Write:
			f = d.Declared
		default:
			continue
		}
		if err := t.step("keep " + d.Name); err != nil {
			return err
		}
		if d.Err = t.seal(st, f, v, d); d.Err != nil {
			continue
		}
		if d.Own {
			continue // it is in no list
		}
		unit := v.units[d.Name]
		// Those that are alike stay as the group has them, but for an earlier
		// release's way to say that there is a key.
		if (d.What == Remember || d.What == Rewrite) && !earlierIn(unit) {
			continue
		}
		if f.Shape != unit {
			changes = append(changes, change{d, json.RawMessage(f.Shape)})
		}
	}
	if len(changes) == 0 {
		return nil
	}
	if err := t.step("publish"); err != nil {
		return err
	}
	if err := t.Edit(ctx, func(data []byte) ([]byte, error) { return t.edited(data, v, changes) }); err != nil {
		// It is said of each: what does not need the group goes on.
		for _, c := range changes {
			c.step.Did, c.step.Err = false, err
		}
		return nil
	}
	for _, c := range changes {
		switch {
		case c.step.Err != nil:
		case c.value == nil:
			st.forget(c.step.Name)
		default:
			v.units[c.step.Name] = string(c.value)
			if c.step.What == Capture {
				// The file's is this already, but for a key still in the open.
				st.agree(c.step.Name, string(c.value), c.step.Live.Shape)
			}
		}
	}
	// Cut here, the next turn finds both sides alike and remembers it.
	return t.step("go on from what was published")
}

// seal keeps the keys of f that are in the open, and names them in it.
func (t Turn) seal(st *state, f *Form, v *view, d *Done) error {
	open, err := f.NewKeys()
	if err != nil {
		return err
	}
	ids := map[string]string{}
	for field, k := range open {
		if ids[field], err = t.keep(k, v); err != nil {
			return err
		}
	}
	inFile := slices.Collect(maps.Keys(f.values))
	if *f, err = f.With(ids); err != nil {
		return err
	}
	// Those that leave this file for the first time, also one that was kept
	// already, as another profile has it too, or a turn before could not take it
	// out; and not one that something puts back in it.
	d.Sealed = 0
	for _, field := range inFile {
		if !slices.Contains(st.Out[d.Name], f.Keys[field]) {
			d.Sealed++
		}
	}
	return nil
}

// edited is the group's list with the changes made: each where what is there is
// what the turn saw.
func (t Turn) edited(data []byte, v *view, changes []change) ([]byte, error) {
	if data == nil {
		return nil, errMoved
	}
	layer, err := decl.Read(t.list(), data)
	if err != nil {
		return nil, fmt.Errorf("mcp: %w", err)
	}
	for _, c := range changes {
		name := c.step.Name
		ptr := decl.Pointer(name)
		if layer.Units[ptr] != v.units[name] || layer.Undecided[ptr] != v.undecided[name] {
			c.step.Did, c.step.Err = false, errMoved // another machine's came meanwhile
			continue
		}
		if data, err = decl.Set(t.list(), data, ptr, c.value); err != nil {
			return nil, fmt.Errorf("mcp: %w", err)
		}
		c.step.Did = true
	}
	return data, nil
}

// earlierIn tells whether a unit names a key as an earlier release did.
func earlierIn(unit string) bool {
	s, err := object(json.RawMessage(unit))
	if err != nil {
		return false
	}
	for kind := range fields {
		in, _ := s[kind].(map[string]any)
		for _, v := range in {
			if id, ok := idOf(v); ok && id == Old {
				return true
			}
		}
	}
	return false
}

// file does what is left of a step: the profile's file, and what is remembered.
func (t Turn) file(ctx context.Context, st *state, v *view, d *Done) error {
	switch d.What {
	case Remember:
		st.agree(d.Name, d.Live.Shape, d.Live.Shape)
	case Forget:
		st.forget(d.Name)
	case Capture:
		if d.Live.Open || d.Live.Foreign || d.LiveElsewhere {
			return t.write(ctx, st, v, d, *d.Live)
		}
	case Rewrite:
		st.Rewritten[d.Name] = append(st.lately(d.Name, t.now()), t.now().Unix())
		if !d.Own && !d.Declared.Has(Unkept) {
			return t.write(ctx, st, v, d, *d.Declared)
		}
		return t.write(ctx, st, v, d, *d.Live) // the group had the key with no id: it is the one that was here
	case Write:
		return t.write(ctx, st, v, d, *d.Declared)
	case Remove:
		if err := t.unmoved(v, d.Name); err != nil {
			return err
		}
		if err := t.step("remove " + d.Name); err != nil {
			return err
		}
		if err := t.Claude.Remove(ctx, d.Name); err != nil {
			return err
		}
		st.forget(d.Name)
		return t.save(*st)
	}
	return nil
}

// unmoved tells, by an error, that the server name is not as it was looked at.
func (t Turn) unmoved(v *view, name string) error {
	now, err := t.read()
	if err != nil {
		return err
	}
	was, had := v.file.entries[name]
	is, has := now.entries[name]
	if had != has || !sameEntry(was, is) {
		return errMoved
	}
	return nil
}

// sameEntry tells whether two entries say the same, however they are written:
// each command writes the whole file in a form of its own.
func sameEntry(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	x, err1 := object(a)
	y, err2 := object(b)
	return err1 == nil && err2 == nil && reflect.DeepEqual(x, y)
}

// write puts the server want in the profile's file.
func (t Turn) write(ctx context.Context, st *state, v *view, d *Done, want Form) error {
	name := d.Name
	entry, err := Entry(want, t.Machine)
	if err != nil {
		return err
	}
	if err := t.unmoved(v, name); err != nil {
		return err
	}
	was, had := v.file.entries[name]
	st.Began[name] = mark{Shape: want.Shape}
	if err := t.save(*st); err != nil {
		return err
	}
	if had {
		if err := t.step("remove " + name); err != nil {
			return err
		}
		if err := t.Claude.Remove(ctx, name); err != nil {
			return err
		}
		// What is out of the file goes back in, though the turn's time ends, or
		// its owner stops it: each command has a limit of its own.
		ctx = context.WithoutCancel(ctx)
	}
	if err := t.step("add " + name); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err // nothing was taken out, and the mark has the next turn write it
	}
	failed := t.Claude.Add(ctx, name, entry)
	if errors.Is(failed, ErrUnderWay) {
		return failed
	}
	if failed == nil {
		st.Began[name] = mark{Shape: want.Shape, Added: true}
		if err := t.save(*st); err != nil {
			return err
		}
	}
	if err := t.step("read again " + name); err != nil {
		return err
	}
	now, err := t.read()
	if err != nil {
		return err
	}
	back, there := now.entries[name]
	if !there {
		return t.refused(ctx, st, d, want, was, failed)
	}
	f, err := Live(name, back, t.Machine, v.keys.ring(idsIn(want.Shape)))
	if err != nil {
		return err
	}
	if d.Own {
		st.forget(name) // nothing of it is held against the group's
		return t.save(*st)
	}
	d.SignIn = had && len(want.Keys) == 0 && signedElsewhere(was, back)
	st.agree(name, want.Shape, f.Shape)
	return t.save(*st)
}

// refused takes the server want, which Claude Code did not take, as one to leave
// until it changes, and puts back was, which was taken out for it, if anything.
// While the file has none of it the mark stays: that is this program's doing, or
// nobody's, and no turn is to take it for its owner's removal.
func (t Turn) refused(ctx context.Context, st *state, d *Done, want Form, was json.RawMessage, why error) error {
	if was != nil {
		if err := t.Claude.Add(ctx, d.Name, was); err != nil {
			return errors.Join(fmt.Errorf("mcp: %s", Refused), why, err) // the next turn tries again
		}
		delete(st.Began, d.Name)
	}
	st.Refused[d.Name] = digest(want.Shape)
	d.What, d.Why = Wait, Refused
	return errors.Join(fmt.Errorf("mcp: %s", Refused), why, t.save(*st))
}

// signedElsewhere tells whether a sign-in to the server as it was is not used
// for what it is: Claude Code keeps it by its address and its headers.
func signedElsewhere(was, is json.RawMessage) bool {
	type remote struct {
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
	}
	var a, b remote
	_ = json.Unmarshal(was, &a)
	_ = json.Unmarshal(is, &b)
	return b.URL != "" && (a.URL != b.URL || !maps.Equal(a.Headers, b.Headers))
}
