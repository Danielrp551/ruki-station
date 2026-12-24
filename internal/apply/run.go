package apply

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/render"
)

// Doctor asks Claude Code what is wrong with a settings file, changing
// nothing of any profile's.
type Doctor interface {
	// Check returns what Claude Code says is wrong with a file that holds
	// settings, a line each; none when it takes the file whole. An error is
	// that it could not be asked, or cannot be believed on this build.
	Check(ctx context.Context, settings []byte) ([]string, error)
	// Build names the Claude Code that answers: what one refused is asked of
	// the next again.
	Build() string
}

// Run is one profile to bring together with the group.
type Run struct {
	// ID is the profile's, File its settings file, and Dir where what is
	// remembered of it is kept.
	ID, File, Dir string
	// Root is the config group's root, Machine this machine's id in it, and
	// Locked runs what reads or writes the root with no cycle of the group's,
	// nor another command, at it meanwhile.
	Root, Machine string
	Locked        func(ctx context.Context, do func() error) error
	// Adopted returns the layers as this machine's adoption of the profile
	// published them, nil when it joined it, or made it: asked at the first
	// look alone, and the remote may have to be read for it.
	Adopted func(ctx context.Context) (*render.Sources, error)
	Home    render.Home
	Policy  render.Policy
	Doctor  Doctor
	// Plugins reads what Claude Code's records of the profile say of its
	// plugins: with an error, or nil, its plugins and marketplaces are left as
	// they are.
	Plugins func() (*render.Plugins, error)
	// Entry is this program's own handler of a session's start, to be in the
	// file beside what is declared: nil leaves what there is of it, and one
	// that says nothing takes it out (Policy.Ours tells it).
	Entry *string
	// Talk is its handler of the conversations (research 79), in the hooks
	// of a prompt, of a /compact asked for, and of a session's end, the same
	// way.
	Talk *string
	// Quiet is how long the file must have been still before it is read, and
	// Patience how long a run waits for that.
	Quiet, Patience time.Duration
	// Waiting is called once when another run is at the profile, and this
	// waits for it; nil says nothing.
	Waiting func()
	// Now and Sleep are the clock's, for tests; nil for the system's.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
	// at is told each step as it is about to be done: a test stops there.
	at func(step string) error
}

// step says that the run is about to do what name says.
func (r Run) step(name string) error {
	if r.at == nil {
		return nil
	}
	return r.at(name)
}

// Result is what a run found and did.
type Result struct {
	// Plan is the last look's. What it captures and writes was done, unless
	// the run was a preview.
	Plan render.Plan
	// Captured are the captures made, and Wrote what went into the file, with
	// the copy of what it held before.
	Captured []Captured
	Wrote    []string
	Copy     string
	// Problems are what Claude Code says is wrong with what would have been
	// written: its own lines, which may have a rule or a value in them, to be
	// counted and not said. Unchecked is why it could not be asked, and
	// Unseen what it was not shown of what was written, by name.
	Problems  []string
	Unchecked error
	Unseen    []string
	// NoRecords is why the records of the profile's plugins did not read:
	// nothing of its plugins was looked at.
	NoRecords error
	// Entry is what became of this program's own entry.
	Entry EntryDone
	// Late are the answers for what changed while the run was at it, by the
	// name each was for: nothing was done of them.
	Late []string
	// Resumed are the pointers of what a run that did not end had published
	// (said by Name alone).
	Resumed []string
	// Already is how many things Claude Code says of the file it goes in,
	// without the entry: no fault of its. EntryUnseen is that this build was
	// not asked about the entry: it runs the hooks it is shown.
	Already     int
	EntryUnseen bool
	// entryAsked is what Claude Code would not take with the entry in it, and
	// unasked why it could not be asked.
	entryAsked string
	unasked    error
	// Missing is what a repair found in no copy, and Dropped what was in the
	// file and is not in the one made, as they may be said. Replaced is where
	// the one that was there is kept.
	Missing, Dropped []string
	Replaced         string
}

var (
	// ErrBusy reports a settings file something keeps writing, or a profile
	// another run is at: the next run does what this one did not.
	ErrBusy = errors.New("apply: the profile is in use")
	// ErrLinked reports a settings file that is a link, or has more than one
	// name: writing it would undo what a person joined by hand.
	ErrLinked = errors.New("apply: the settings file is a link, or has another name: it is left as it is")

	// ErrReadOnly reports a settings file nobody may write: Claude Code keeps
	// nothing in it either.
	ErrReadOnly = errors.New("apply: the settings file is read-only: let it be written, or it is left as it is")
	// ErrNever reports a repair of a settings file no run was ever over: there
	// is nothing to go back to.
	ErrNever = errors.New("apply: the config group's settings were never applied to this file: there is nothing to make it again from")
	// ErrWhole reports a repair of a settings file that needs none.
	ErrWhole = errors.New("apply: the settings file reads, and lost nothing: there is nothing to repair")

	// errMoved reports that the file, or a layer, is not what the look saw.
	errMoved = errors.New("apply: it changed meanwhile")
)

// passes are the times a run starts over when what it looked at moves under
// it.
const passes = 3

func (r Run) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r Run) sleep(ctx context.Context, d time.Duration) error {
	if r.Sleep != nil {
		return r.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// seen is the settings file as a pass read it.
type seen struct {
	data []byte // nil when there is none
	at   time.Time
}

func (s seen) same(o seen) bool {
	return (s.data == nil) == (o.data == nil) && bytes.Equal(s.data, o.data) && s.at.Equal(o.at)
}

// read reads the settings file whole, with the time it says it was written.
func (r Run) read() (seen, error) {
	info, err := os.Lstat(r.File)
	if errors.Is(err, fs.ErrNotExist) {
		return seen{}, nil
	}
	if err != nil {
		return seen{}, fmt.Errorf("apply: %w", err)
	}
	if !info.Mode().IsRegular() {
		return seen{}, fmt.Errorf("%w: %s", ErrLinked, r.File)
	}
	if info.Mode().Perm()&0o200 == 0 {
		return seen{}, fmt.Errorf("%w: %s", ErrReadOnly, r.File)
	}
	f, err := atomicfile.Open(r.File)
	if errors.Is(err, fs.ErrNotExist) {
		return seen{}, nil
	}
	if err != nil {
		return seen{}, fmt.Errorf("apply: %w", err)
	}
	defer func() { _ = f.Close() }()
	if n, err := names(f); err != nil {
		return seen{}, fmt.Errorf("apply: %w", err)
	} else if n > 1 {
		return seen{}, fmt.Errorf("%w: %s", ErrLinked, r.File)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSettings+1))
	if err != nil {
		return seen{}, fmt.Errorf("apply: %w", err)
	}
	if len(data) > maxSettings {
		return seen{}, fmt.Errorf("apply: %s holds more than %d bytes", r.File, maxSettings)
	}
	// Of the file read, after it was: one written meanwhile says so.
	if info, err = f.Stat(); err != nil {
		return seen{}, fmt.Errorf("apply: %w", err)
	}
	if data == nil {
		data = []byte{}
	}
	return seen{data: data, at: info.ModTime()}, nil
}

// still reads the file once it has been still for r.Quiet: a session that is
// writing it, or just read it to write it, is let finish. It goes by the
// file's time, or, when that says nothing sure (a clock set back), by looking
// at it for as long.
func (r Run) still(ctx context.Context) (seen, error) {
	start := r.now()
	first, err := r.read()
	if err != nil {
		return seen{}, err
	}
	since := start
	for {
		now := r.now()
		age, watched := now.Sub(first.at), now.Sub(since)
		if first.data == nil || age >= r.Quiet || watched >= r.Quiet {
			return first, nil
		}
		wait := r.Quiet - max(age, watched)
		if now.Sub(start)+wait > r.Patience {
			return seen{}, fmt.Errorf("%w: something wrote %s %s ago", ErrBusy, r.File, max(age, 0).Round(time.Second))
		}
		if err := r.sleep(ctx, wait); err != nil {
			return seen{}, err
		}
		again, err := r.read()
		if err != nil {
			return seen{}, err
		}
		if !again.same(first) {
			first, since = again, r.now()
		}
	}
}

// records are the profile's of its plugins, as they were read: none, with why,
// when they do not read.
type records struct {
	plugins *render.Plugins
	err     error
}

func (r Run) records() records {
	if r.Plugins == nil {
		return records{}
	}
	p, err := r.Plugins()
	if err != nil {
		return records{err: err}
	}
	return records{plugins: p}
}

func (a records) same(b records) bool {
	if a.plugins == nil || b.plugins == nil {
		return a.plugins == nil && b.plugins == nil
	}
	return maps.Equal(a.plugins.Installed, b.plugins.Installed) && maps.Equal(a.plugins.Known, b.plugins.Known)
}

// layerPaths are the profile's three layers in the group's root.
func (r Run) layerPaths() [3]string {
	return [3]string{"shared/settings.json", "profiles/" + r.ID + "/settings.json", "machines/" + r.Machine + "/" + r.ID + "/settings.json"}
}

// layers reads the profile's layers. One a person edited by hand is read as
// the next cycle writes it: in normal form, with no byte order mark.
func (r Run) layers() (render.Sources, error) {
	var s render.Sources
	for l, rel := range r.layerPaths() {
		data, err := r.layer(rel)
		if err != nil {
			return s, err
		}
		s[l] = render.Source{Path: rel, Data: data}
	}
	return s, nil
}

// layer reads one of them, nil when it is not there.
func (r Run) layer(rel string) ([]byte, error) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(r.Root, filepath.FromSlash(rel)), maxSettings)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("apply: %w", err)
	}
	if normal, err := decl.Normal(rel, data); err == nil && len(data) > 0 {
		return normal, nil
	}
	return append([]byte{}, data...), nil
}

func sameLayers(a, b render.Sources) bool {
	for l := range a {
		if (a[l].Data == nil) != (b[l].Data == nil) || !bytes.Equal(a[l].Data, b[l].Data) {
			return false
		}
	}
	return true
}

func (r Run) store() store { return store{dir: r.Dir} }

// hold takes the profile for one run. Another at it, as the scheduled cycle's,
// is waited for, as long as the file is.
func (r Run) hold(ctx context.Context) (store, func(), error) {
	s := r.store()
	if err := s.make(); err != nil {
		return s, nil, err
	}
	lock, err := lockfile.Acquire(s.path("lock"))
	for waited := time.Duration(0); errors.Is(err, lockfile.ErrHeld) && waited < r.Patience; waited += time.Second {
		if waited == 0 && r.Waiting != nil {
			r.Waiting()
		}
		if err := r.sleep(ctx, time.Second); err != nil {
			return s, nil, err
		}
		lock, err = lockfile.Acquire(s.path("lock"))
	}
	if errors.Is(err, lockfile.ErrHeld) {
		return s, nil, fmt.Errorf("%w: another run is at %s", ErrBusy, r.ID)
	}
	if err != nil {
		return s, nil, fmt.Errorf("apply: %w", err)
	}
	if d, ok := r.Doctor.(sweeper); ok {
		d.Sweep()
	}
	return s, func() { _ = lock.Release() }, nil
}

// lockedLayers reads the layers with nothing of the group at them.
func (r Run) lockedLayers(ctx context.Context) (layers render.Sources, err error) {
	err = r.Locked(ctx, func() error {
		layers, err = r.layers()
		return err
	})
	return layers, err
}

// Preview says what Apply would do now, and does nothing: what is asked of
// Claude Code is over a copy.
func (r Run) Preview(ctx context.Context) (Result, error) {
	s := r.store()
	f, err := s.load()
	if err != nil {
		return Result{}, err
	}
	recs := r.records()
	file, err := r.read()
	if err != nil {
		return Result{}, err
	}
	layers, err := r.lockedLayers(ctx)
	if err != nil {
		return Result{}, err
	}
	out := Result{NoRecords: recs.err}
	in, _, err := r.input(ctx, s, f, file, layers, recs, len(r.Policy.Take) > 0)
	if err != nil {
		return Result{}, err
	}
	refused, err := r.refusedNow(ctx, &in, slices.Collect(maps.Keys(r.Policy.Take)))
	if err != nil {
		return Result{}, err
	}
	if out.Plan, err = r.look(ctx, in, r.Policy.Take, &out); err != nil {
		return out, err
	}
	out.with(out.Plan, refused)
	err = r.entry(ctx, in.Live, f, &out.Plan, &out)
	return out, err
}

// Apply brings the profile's file and the group's layers together.
func (r Run) Apply(ctx context.Context) (Result, error) {
	s, release, err := r.hold(ctx)
	if err != nil {
		return Result{}, err
	}
	defer release()
	var out Result
	p := &progress{take: r.Policy.Take}
	for n := 1; ; n++ {
		err := r.pass(ctx, s, p, &out)
		if !errors.Is(err, errMoved) {
			return out, err
		}
		if n == passes {
			return out, fmt.Errorf("%w: %w, %d times", ErrBusy, err, n)
		}
	}
}

// progress is what the passes of a run hand to the next: the answers still to
// do, what each is for, those done but for the writing of the file, by what
// they are for, and those that could not be done.
type progress struct {
	take    map[string]render.Take
	names   map[string]render.Held
	writing []render.Held
	untaken []render.Held
}

// pass is one time over it all, in the order a plan says. errMoved starts it
// over, as a stop there would: what it did is taken up.
func (r Run) pass(ctx context.Context, s store, g *progress, out *Result) error {
	f, err := s.load()
	if err != nil {
		return err
	}
	file, err := r.still(ctx)
	if err != nil {
		return err
	}
	// The records as they are beside this file: an install writes the file
	// first and its record last, and one read without the other is no news.
	recs := r.records()
	out.NoRecords = recs.err
	if again, err := r.read(); err != nil {
		return err
	} else if !again.same(file) {
		return errMoved
	}
	layers, err := r.lockedLayers(ctx)
	if err != nil {
		return err
	}
	in, key, err := r.input(ctx, s, f, file, layers, recs, len(r.Policy.Take) > 0)
	if err != nil {
		return err
	}
	refused, err := r.refusedNow(ctx, &in, slices.Collect(maps.Keys(g.take)))
	if err != nil {
		return err
	}
	take, err := g.answers(in, out)
	if err != nil {
		return err
	}
	p, err := r.look(ctx, in, take, out)
	if err != nil {
		return err
	}
	// What could not be done is said of all the passes; the answers of one that
	// did nothing are given again.
	if len(g.take) > 0 {
		g.untaken = nil
	}
	g.late(p, out)
	g.untaken = append(g.untaken, p.Untaken...)
	p.Untaken = g.untaken
	out.Plan, out.Entry = p, EntryLeft
	out.with(p, refused)
	if p.Lost() {
		return nil // nothing is done over it, nor remembered
	}
	if err := r.entry(ctx, in.Live, f, &p, out); err != nil {
		return err
	}
	// The file as it was before any run was over it, kept for good: the copies
	// made later are counted, and it would be forgotten. Until something is
	// remembered of the profile, nothing was done over the one kept before, which
	// may be a damaged one that its owner mended since.
	if !s.known() && file.data != nil {
		if err := s.before(file.data); err != nil {
			return err
		}
	}
	if p.Begin != nil {
		// Claude Code was asked in between, which takes seconds: nothing is
		// put in the layers that is not there any more.
		if err := r.Locked(ctx, func() error {
			now, err := r.layers()
			if err != nil {
				return err
			}
			again, err := r.read()
			if err != nil {
				return err
			}
			if !sameLayers(now, layers) || !again.same(file) || !recs.same(r.records()) {
				return errMoved
			}
			return r.capture(s, f, p, layers, out)
		}); err != nil {
			return err
		}
		g.remembered(p)
	} else if p.Middle != nil {
		if err := r.step("middle"); err != nil {
			return err
		}
		f.State = *p.Middle
		if err := s.save(f); err != nil {
			return err
		}
		g.remembered(p)
	}
	if p.Live != nil {
		if err := r.write(s, file, p, out); err != nil {
			return err
		}
	}
	if err := r.step("state"); err != nil {
		return err
	}
	f.State = p.State
	if out.Unchecked == nil {
		// One that could not ask Claude Code wrote nothing of the group's: it
		// did not end whole.
		f.Applied = r.now().UTC()
	}
	if r.Entry != nil || r.Talk != nil {
		// The conversations' handlers count as the notices' entry does, in a
		// profile with the notices off too (the review of 15c, F6).
		f.entryDone(out.Entry, r.puts(), r.now())
		f.EntryAsked = out.entryAsked
	}
	if key != "" {
		f.Asked = key
	}
	return s.save(f)
}

// answers are the answers to give in this pass. One given before and done, as
// a capture in the layers, is done; one for what is not there any more, as it
// changed since the first pass, is late. The first pass gives them all, so
// that one wrong from the start is refused with nothing done.
func (g *progress) answers(in render.Input, out *Result) (map[string]render.Take, error) {
	if len(g.take) == 0 {
		return nil, nil
	}
	p, err := render.Look(in)
	if err != nil {
		return nil, err
	}
	there := map[string]render.Held{}
	for _, h := range slices.Concat(p.Held, p.Kept) {
		there[h.ID()] = h
	}
	if g.names == nil {
		g.names = there
		return g.take, nil
	}
	for id := range maps.Clone(g.take) {
		if _, ok := there[id]; !ok {
			out.Late = append(out.Late, g.names[id].Name())
			delete(g.take, id)
		}
	}
	slices.Sort(out.Late)
	return g.take, nil
}

// remembered takes the answers as done, once what is remembered says what
// each came to: all but to write the group's, which the file is still to get.
func (g *progress) remembered(p render.Plan) {
	for id, t := range g.take {
		if h := g.names[id]; t == render.TakeDeclared && h.Part == "" && slices.Contains(p.Wrote, h.Pointer) {
			g.writing = append(g.writing, h)
		}
	}
	g.take = nil
}

// late says which of the answers a pass before this one was to write are for
// what changed meanwhile: it waits again.
func (g *progress) late(p render.Plan, out *Result) {
	for _, h := range g.writing {
		if slices.ContainsFunc(p.Held, func(o render.Held) bool { return o.Pointer == h.Pointer && o.Part == "" }) {
			out.Late = append(out.Late, h.Name())
		}
	}
	g.writing = nil
	slices.Sort(out.Late)
}

// capture puts the plan's captures in the layers, and remembers it on both
// sides of that.
func (r Run) capture(s store, f stateFile, p render.Plan, layers render.Sources, out *Result) error {
	if err := r.step("begin"); err != nil {
		return err
	}
	f.State = *p.Begin
	if err := s.save(f); err != nil {
		return err
	}
	// Logged first: one that a stop kept out of the layers is found not to be
	// there when it is undone; one in the layers and not in the log could not
	// be.
	says, _, err := render.Says(layers, r.Home)
	if err != nil {
		return err
	}
	done := logged(p.Captures, layers, says, r.now())
	if err := r.step("log"); err != nil {
		return err
	}
	if err := s.log(done); err != nil {
		return err
	}
	if err := r.step("layers"); err != nil {
		return err
	}
	// Each is said once its layer has it, whatever becomes of the next.
	before := len(out.Captured)
	for l, data := range p.Layers {
		var only [3][]byte
		only[l] = data
		if err := r.put(only, layers); err != nil {
			return err
		}
		for _, c := range done {
			if c.Layer == layers[l].Path {
				out.Captured = append(out.Captured, c)
			}
		}
	}
	out.Captured = append(out.Captured[:before], done...)
	if err := r.step("middle"); err != nil {
		return err
	}
	f.State = *p.Middle
	return s.save(f)
}

// put writes the layers that changed, each while it is what the plan was made
// from: an editor takes no lock, and what it saved meanwhile is looked at
// first (errMoved).
func (r Run) put(next [3][]byte, layers render.Sources) error {
	for l, data := range next {
		if data == nil {
			continue
		}
		path := filepath.Join(r.Root, filepath.FromSlash(layers[l].Path))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return fmt.Errorf("apply: %w", err)
		}
		pending, err := atomicfile.Prepare(path, data)
		if err != nil {
			return fmt.Errorf("apply: %w", err)
		}
		if err := pending.CommitIf(func() error {
			now, err := r.layer(layers[l].Path)
			if err == nil && ((now == nil) != (layers[l].Data == nil) || !bytes.Equal(now, layers[l].Data)) {
				return errMoved
			}
			return err
		}); err != nil {
			pending.Abort()
			if errors.Is(err, errMoved) {
				return err
			}
			return fmt.Errorf("apply: %w", err)
		}
	}
	return nil
}

// write puts the plan's file in the place of the one it was made from, while
// that is there still, with a copy of it kept first.
func (r Run) write(s store, file seen, p render.Plan, out *Result) error {
	if err := r.step("copy"); err != nil {
		return err
	}
	if file.data != nil {
		path, err := s.keep("copies", file.data, r.now())
		if err != nil {
			return err
		}
		out.Copy = path
	}
	if err := r.replace(file, p.Live); err != nil {
		return err
	}
	out.Wrote = append(out.Wrote, p.Wrote...)
	return nil
}

// replace puts data in the settings file's place, while it is as file says:
// asked right before each try of the rename, which something that has the
// file open may put off.
func (r Run) replace(file seen, data []byte) error {
	next, err := atomicfile.Prepare(r.File, data)
	if err != nil {
		return fmt.Errorf("apply: %w", err)
	}
	err = r.step("file")
	if err == nil {
		err = next.CommitIf(func() error {
			now, err := r.read()
			if err != nil {
				return err
			}
			if !now.same(file) {
				return errMoved
			}
			return nil
		})
	}
	if err != nil {
		next.Abort()
		switch {
		case errors.Is(err, errMoved):
			return err
		case atomicfile.InUse(err):
			return fmt.Errorf("%w: something has %s open", ErrBusy, r.File)
		}
		return fmt.Errorf("apply: %w", err)
	}
	return nil
}

// with takes in what a pass found: what a run that did not end had published,
// and of what was asked of Claude Code first, refused, what is of something
// that waits still.
func (out *Result) with(p render.Plan, refused Result) {
	for _, ptr := range p.Resumed {
		if !slices.Contains(out.Resumed, ptr) {
			out.Resumed = append(out.Resumed, ptr)
		}
	}
	for _, h := range p.Held {
		switch {
		case h.Why == render.Unchecked && out.Unchecked == nil:
			out.Unchecked = refused.Unchecked
		case h.Why == render.NotHere && len(out.Problems) == 0:
			out.Problems = refused.Problems
		}
	}
}

// refusedNow holds in in what Claude Code refuses of what there is to write,
// or cannot be asked about, when one of the names ids is of nothing that waits
// yet: a preview says it, and remembers nothing. It returns what was said.
func (r Run) refusedNow(ctx context.Context, in *render.Input, ids []string) (out Result, err error) {
	p, err := render.Look(*in)
	if err != nil {
		return out, nil //nolint:nilerr // the look itself says it
	}
	there := map[string]bool{}
	for _, h := range slices.Concat(p.Held, p.Kept) {
		there[h.ID()] = true
	}
	if !slices.ContainsFunc(ids, func(id string) bool { return !there[id] }) {
		return out, nil
	}
	if p, err = r.look(ctx, *in, nil, &out); err != nil {
		return out, err
	}
	for _, h := range p.Held {
		if h.Part == "" && (h.Why == render.NotHere || h.Why == render.Unchecked) {
			in.Policy.Unfit[h.Pointer] = h.Why
		}
	}
	return out, nil
}

// input is what a look over the profile is made of, without the answers.
// answering is set when a name of what waits is to be found in it. key names
// all that there is to write and who checks it, when what is to be written is
// asked about whole; "" when part of it waits unasked.
func (r Run) input(ctx context.Context, s store, f stateFile, file seen, layers render.Sources, recs records, answering bool) (in render.Input, key string, err error) {
	in = render.Input{Layers: layers, Live: file.data, Home: r.Home, State: f.State, Plugins: recs.plugins, Now: r.now(), Policy: r.Policy}
	in.Policy.Take = nil
	in.Policy.Unfit = maps.Clone(r.Policy.Unfit)
	if in.Policy.Unfit == nil {
		in.Policy.Unfit = map[string]render.Why{}
	}
	// A profile that was looked at before, whose state is gone, is met as one
	// this machine joins: what the owner chose to keep here is not known any
	// more, and what this machine adopted is no reason to publish it.
	if f.State.Base == nil && r.Adopted != nil && !s.known() {
		adopted, err := r.Adopted(ctx)
		if err != nil {
			return render.Input{}, "", err
		}
		in.Adopted = adopted
	}
	p, err := render.Look(in)
	if in.Adopted != nil && (file.data == nil || err == nil && p.Lost()) {
		// A file that is gone, or that lost most of what it held, is no evidence
		// of what its owner took out of it: it is met as one that this machine
		// joins, and what the group has is written.
		in.Adopted = nil
		p, err = render.Look(in)
	}
	if err != nil || p.Live == nil {
		return in, "", nil //nolint:nilerr // the look itself says it
	}
	if r.Doctor != nil {
		key = keyOf(r.Doctor.Build(), p.Live)
	}
	// What was refused the last time, or could not be asked about, waits from
	// the start: the first while it is the same file that the same build
	// would be asked about; both, when there is an answer to give, so that
	// what it is for is there.
	again := key != "" && key == f.Asked
	for _, ptr := range p.Wrote {
		if why := f.State.Waits(ptr, p); answering && why != "" || again && why == render.NotHere {
			in.Policy.Unfit[ptr] = why
			if !again {
				key = ""
			}
		}
	}
	return in, key, nil
}

// keyOf names a build of Claude Code and a settings file it is asked about,
// whatever the order of what is in it.
func keyOf(build string, settings []byte) string {
	var v any
	if err := json.Unmarshal(bytes.TrimPrefix(settings, []byte("\xef\xbb\xbf")), &v); err == nil {
		if sorted, err := json.Marshal(v); err == nil {
			settings = sorted
		}
	}
	sum := sha256.Sum256(append([]byte(build+"\x00"), settings...))
	return hex.EncodeToString(sum[:])
}

// look looks, and asks Claude Code about the file it would write: a setting
// it refuses waits, and the others go on without it.
func (r Run) look(ctx context.Context, in render.Input, take map[string]render.Take, out *Result) (render.Plan, error) {
	in.Policy.Take, in.Policy.Unfit = maps.Clone(take), maps.Clone(in.Policy.Unfit)
	out.Problems, out.Unchecked, out.Unseen = nil, nil, nil
	tried, err := tryAgain(&in)
	if err != nil {
		return render.Plan{}, err
	}
	a := asker{doctor: r.Doctor, now: in.Live}
	for {
		p, err := render.Look(in)
		if err != nil {
			return p, err
		}
		if p.Live == nil {
			return untaken(p, tried), nil
		}
		refused, why := r.ask(ctx, &a, in, p, out)
		if err := ctx.Err(); err != nil {
			return render.Plan{}, err
		}
		if len(refused) == 0 {
			return untaken(p, tried), nil
		}
		// Each time fewer: what is refused is of what the plan writes.
		for _, ptr := range refused {
			in.Policy.Unfit[ptr] = why
		}
	}
}

// tryAgain takes out of in the answers that only say to write what Claude
// Code refused, or could not be asked about: it is asked once more. They are
// returned, by pointer.
func tryAgain(in *render.Input) (map[string]render.Held, error) {
	tried := map[string]render.Held{}
	if !slices.Contains(slices.Collect(maps.Values(in.Policy.Take)), render.TakeDeclared) {
		return tried, nil
	}
	without := *in
	without.Policy.Take = nil
	p, err := render.Look(without)
	if err != nil {
		return nil, err
	}
	for _, h := range p.Held {
		if in.Policy.Take[h.ID()] == render.TakeDeclared && in.Policy.Unfit[h.Pointer] != "" && (h.Why == render.NotHere || h.Why == render.Unchecked) {
			tried[h.Pointer] = h
			delete(in.Policy.Take, h.ID())
			delete(in.Policy.Unfit, h.Pointer)
		}
	}
	return tried, nil
}

// untaken says of p which of those tried again wait still.
func untaken(p render.Plan, tried map[string]render.Held) render.Plan {
	for _, h := range p.Held {
		if _, ok := tried[h.Pointer]; ok && h.Part == "" {
			p.Untaken = append(p.Untaken, h)
		}
	}
	return p
}

// sweeper is a Doctor that leaves something behind when it is stopped.
type sweeper interface {
	// Sweep takes away what a run that was stopped left.
	Sweep()
}

// hidden is a Doctor that is not shown all of a file.
type hidden interface {
	// Hidden are the top settings it takes out before it asks.
	Hidden() []string
}

// ask returns which of what the plan writes Claude Code would refuse, and
// why they wait: those it names, and, of those it only says something of, or
// names none of, the ones found by asking about fewer at a time.
func (r Run) ask(ctx context.Context, a *asker, in render.Input, p render.Plan, out *Result) ([]string, render.Why) {
	if r.Doctor == nil {
		out.Unchecked = errors.New("apply: there is no Claude Code here to check the file")
		return p.Wrote, render.Unchecked
	}
	problems, err := a.problems(ctx, p.Live)
	var bad []string
	if err == nil && len(problems) > 0 {
		var unsure []string
		if bad, unsure = blamed(problems, p.Wrote); len(unsure) > 0 {
			unsure, err = a.culprits(ctx, in, p.Wrote, unsure)
			bad = append(bad, unsure...)
		}
	}
	if err != nil {
		out.Unchecked = err
		return p.Wrote, render.Unchecked
	}
	if len(problems) > 0 {
		out.Problems = append(out.Problems, problems...)
		return bad, render.NotHere
	}
	if h, ok := r.Doctor.(hidden); ok {
		tops := h.Hidden()
		for _, ptr := range p.Wrote {
			if top, _, _ := strings.Cut(strings.TrimPrefix(ptr, "/"), "/"); slices.Contains(tops, top) {
				out.Unseen = append(out.Unseen, render.Name(ptr))
			}
		}
	}
	return nil, ""
}

// asker asks of one file, as it is now, what is wrong with others made from
// it.
type asker struct {
	doctor Doctor
	now    []byte
	// said is what is wrong with it already, asked once.
	said map[string]int
}

// problems are what Claude Code says is wrong with next. What it says of the
// file as it is now, as many times, is no fault of the plan's.
func (a *asker) problems(ctx context.Context, next []byte) ([]string, error) {
	lines, err := a.doctor.Check(ctx, next)
	if err != nil || len(lines) == 0 || a.now == nil {
		return lines, err
	}
	if a.said == nil {
		old, err := a.doctor.Check(ctx, a.now)
		if err != nil {
			return nil, err
		}
		a.said = map[string]int{}
		for _, line := range old {
			a.said[placeless(line)]++
		}
	}
	left := maps.Clone(a.said)
	return slices.DeleteFunc(lines, func(line string) bool {
		left[placeless(line)]--
		return left[placeless(line)] >= 0
	}), nil
}

// culprits are those of ptrs, all of them of what the plan writes, that
// Claude Code would refuse, found by writing half of them and then half of
// those, and nothing else; all, when each would go in alone and not together.
func (a *asker) culprits(ctx context.Context, in render.Input, wrote, ptrs []string) ([]string, error) {
	if len(ptrs) == 1 {
		return ptrs, nil
	}
	var bad []string
	for _, half := range [][]string{ptrs[:len(ptrs)/2], ptrs[len(ptrs)/2:]} {
		only := in
		only.Policy.Unfit = maps.Clone(in.Policy.Unfit)
		for _, ptr := range wrote {
			if !slices.Contains(half, ptr) {
				only.Policy.Unfit[ptr] = render.NotHere
			}
		}
		p, err := render.Look(only)
		if err != nil {
			return nil, err
		}
		if p.Live == nil {
			continue
		}
		problems, err := a.problems(ctx, p.Live)
		if err != nil {
			return nil, err
		}
		if len(problems) == 0 {
			continue
		}
		found, err := a.culprits(ctx, in, wrote, half)
		if err != nil {
			return nil, err
		}
		bad = append(bad, found...)
	}
	if len(bad) == 0 {
		return ptrs, nil
	}
	return bad, nil
}

// Copies are the last-good copies kept of the profile's file, the newest
// first.
func (r Run) Copies() ([]Copy, error) { return r.store().kept("copies") }

// Before is where the settings file is kept as it was before any run was over
// it, "" when there was none, or when an earlier release met it.
func (r Run) Before() string {
	path := r.store().path(beforeFile)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return path
}

// Repair makes the settings file again as the last run left it, from the
// copies kept of it, when it does not read, is gone, or lost most of what it
// held: what it got after that stays in it. One that is none of these is left
// alone, unless force, which takes it back whole. With no copy that reads,
// alone makes what was applied. One no run was ever over is never made again:
// it would lose what it has. A preview says what it would do. What is there
// now is kept beside the copies first, whatever it is. What the group changed
// since, and what waits, is the next run's.
func (r Run) Repair(ctx context.Context, alone, force, preview bool) (Result, error) {
	var out Result
	s := r.store()
	if !s.known() {
		return out, ErrNever
	}
	if !preview {
		var release func()
		var err error
		if s, release, err = r.hold(ctx); err != nil {
			return out, err
		}
		defer release()
	}
	f, err := s.load()
	if err != nil {
		return out, err
	}
	recs := r.records()
	file, err := r.still(ctx)
	if err != nil {
		return out, err
	}
	layers, err := r.lockedLayers(ctx)
	if err != nil {
		return out, err
	}
	in, _, err := r.input(ctx, s, f, file, layers, recs, false)
	if err != nil {
		return out, err
	}
	p, err := render.Look(in)
	lost := err == nil && p.Lost()
	switch {
	case force, lost, errors.Is(err, render.ErrDamaged):
	case err != nil:
		return out, err // it may be whole: what cannot be told is something else
	default:
		return out, ErrWhole
	}
	copies, err := s.kept("copies")
	if err != nil {
		return out, err
	}
	var all [][]byte
	for _, c := range copies {
		if data, err := atomicfile.ReadFileLimit(c.Path, maxSettings); err == nil {
			all = append(all, data)
			if out.Copy == "" {
				out.Copy = c.Path
			}
		}
	}
	made, err := render.Restore(in, all, alone, lost)
	if err != nil {
		return out, err
	}
	out.Missing, out.Dropped = made.Missing, made.Dropped
	if preview {
		return out, nil
	}
	if file.data != nil {
		if out.Replaced, err = s.keep("replaced", file.data, r.now()); err != nil {
			return out, err
		}
	}
	if err := r.replace(file, made.Live); err != nil {
		if errors.Is(err, errMoved) {
			err = fmt.Errorf("%w: %w", ErrBusy, err)
		}
		return out, err
	}
	f.State = made.State
	return out, s.save(f)
}

var (
	// ErrNoCapture reports an undo of a capture the log has not.
	ErrNoCapture = errors.New("apply: nothing was published from here by that name")
	// ErrSince reports one whose setting the group has otherwise by now.
	ErrSince = errors.New("apply: the group has something else of it by now")
	// ErrUndone reports one that is as it was before it already.
	ErrUndone = errors.New("apply: it is as it was before that already")
)

// Captures are those logged of the profile on this machine, the oldest first.
func (r Run) Captures() ([]Captured, error) { return r.store().captures() }

// Undo takes back the capture id names: the layers say again what they did
// before it, for every machine, and the next run writes that into this one's
// file; but a credential the file has stays in it. It is refused when they
// say something else by now, or hold it in conflict, unless force. It is
// logged as a capture, so it can be taken back itself.
func (r Run) Undo(ctx context.Context, id string, force bool) (Captured, error) {
	s, release, err := r.hold(ctx)
	if err != nil {
		return Captured{}, err
	}
	defer release()
	log, err := s.captures()
	if err != nil {
		return Captured{}, err
	}
	i := slices.IndexFunc(log, func(c Captured) bool { return c.ID == id })
	if i < 0 {
		return Captured{}, fmt.Errorf("%w: %s", ErrNoCapture, id)
	}
	was := log[i]
	var out Captured
	err = r.Locked(ctx, func() error {
		layers, err := r.layers()
		if err != nil {
			return err
		}
		says, undecided, err := render.Says(layers, r.Home)
		if err != nil {
			return err
		}
		if was.Layer == layers[render.Shared].Path {
			// It is every profile's: what this one says over it is another thing.
			var alone render.Sources
			for l := range layers {
				alone[l].Path = layers[l].Path
			}
			alone[render.Shared] = layers[render.Shared]
			if says, undecided, err = render.Says(alone, r.Home); err != nil {
				return err
			}
		}
		switch now := says[was.Pointer]; {
		case undecided[was.Pointer] && !force:
			return fmt.Errorf("%w: %s, in conflict", ErrSince, was.Name())
		case !undecided[was.Pointer] && now == was.Old:
			return fmt.Errorf("%w: %s", ErrUndone, was.Name())
		case !undecided[was.Pointer] && now != was.New && !force:
			return fmt.Errorf("%w: %s", ErrSince, was.Name())
		}
		levels := []render.Level{render.Profile}
		for l, rel := range r.layerPaths() {
			if rel == was.Layer {
				levels[0] = render.Level(l)
			}
		}
		if was.Both {
			levels = append(levels, render.Machine)
		}
		next := layers
		for _, l := range levels {
			if next, err = render.PutBack(next, render.Back{Pointer: was.Pointer, Value: was.Old, List: was.List, Level: l}, r.Home, r.Policy); err != nil {
				return err
			}
		}
		var write [3][]byte
		for l := range next {
			if !bytes.Equal(next[l].Data, layers[l].Data) {
				write[l] = next[l].Data
			}
		}
		// Logged first, as a capture is. The state goes next: with the layers first, a stop would leave a
		// run to take out of the file what is to stay in it.
		f, err := s.load()
		if err != nil {
			return err
		}
		done := logged([]render.Capture{{Pointer: was.Pointer, Level: levels[0], Old: says[was.Pointer], New: was.Old}}, layers, says, r.now())
		if err := s.log(done); err != nil {
			return err
		}
		f.State = f.State.Undone(was.Pointer, was.New, was.Old, r.now())
		if err := s.save(f); err != nil {
			return err
		}
		if err := r.step("layers"); err != nil {
			return err
		}
		out = done[0]
		return r.put(write, layers)
	})
	return out, err
}
