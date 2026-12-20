package apply

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/render"
)

// asked is a Doctor of the tests' own: it says what says says, and remembers
// what it was asked about.
type asked struct {
	says  func(settings string) []string
	err   error
	files []string
	then  func() // runs while it is being asked
	build string
	swept int
}

func (a *asked) Sweep() { a.swept++ }

func (a *asked) Build() string { return "build " + a.build }

func (a *asked) Check(_ context.Context, settings []byte) ([]string, error) {
	a.files = append(a.files, string(settings))
	if a.then != nil {
		a.then()
	}
	if a.err != nil {
		return nil, a.err
	}
	if a.says == nil {
		return nil, nil
	}
	return a.says(string(settings)), nil
}

// place is one machine's profile in a temporary folder.
type place struct {
	t      *testing.T
	run    Run
	doctor *asked
	clock  time.Time
	slept  time.Duration
	// waiting runs at each wait, and steps before each step, which it may
	// refuse: the run stops there.
	waiting func()
	steps   func(step string) error
	// locked is set while the group's root is this run's alone.
	locked bool
}

const id, machine = "test", "0a1b"

func newPlace(t *testing.T, shared, profile, own string) *place {
	t.Helper()
	dir := t.TempDir()
	p := &place{t: t, doctor: &asked{}, clock: time.Now().Add(time.Hour)}
	for _, d := range []string{"root", "profile", "state"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p.run = Run{ID: id, File: filepath.Join(dir, "profile", "settings.json"), Dir: filepath.Join(dir, "state", id),
		Root: filepath.Join(dir, "root"), Machine: machine, Home: aiconfig.HomeOf(`C:\Users\Person`), Doctor: p.doctor,
		Policy: render.Policy{EmptyParts: true}, Quiet: 10 * time.Second, Patience: time.Minute,
		Locked: func(_ context.Context, do func() error) error {
			p.locked = true
			defer func() { p.locked = false }()
			return do()
		},
		at: func(step string) error {
			if inLock := step == "begin" || step == "log" || step == "layers"; inLock && !p.locked {
				t.Errorf("%s, with the group's root not held", step)
			}
			if p.steps != nil {
				return p.steps(step)
			}
			return nil
		},
		Now: func() time.Time { return p.clock },
		Sleep: func(_ context.Context, d time.Duration) error {
			p.clock, p.slept = p.clock.Add(d), p.slept+d
			if p.waiting != nil {
				p.waiting()
			}
			return nil
		}}
	for l, text := range []string{shared, profile, own} {
		if text != "" {
			p.declare(render.Level(l), text)
		}
	}
	return p
}

func (p *place) layer(l render.Level) string {
	return filepath.Join(p.run.Root, filepath.FromSlash(p.run.layerPaths()[l]))
}

func (p *place) declare(l render.Level, text string) {
	p.t.Helper()
	data, err := decl.Normal(p.run.layerPaths()[l], []byte(text))
	if err != nil {
		p.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p.layer(l)), 0o700); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(p.layer(l), data, 0o600); err != nil {
		p.t.Fatal(err)
	}
}

// app writes the file as the app does, an hour before the clock's now.
func (p *place) app(text string) { p.appAt(text, p.clock.Add(-time.Hour)) }

func (p *place) appAt(text string, at time.Time) {
	p.t.Helper()
	if err := os.WriteFile(p.run.File, []byte(text), 0o600); err != nil {
		p.t.Fatal(err)
	}
	if err := os.Chtimes(p.run.File, at, at); err != nil {
		p.t.Fatal(err)
	}
}

func (p *place) apply() Result {
	p.t.Helper()
	r, err := p.run.Apply(p.t.Context())
	if err != nil {
		p.t.Fatalf("apply: %v", err)
	}
	p.clock = p.clock.Add(time.Hour)
	p.run.Policy.Take = nil
	return r
}

// holds compares a file with JSON, "" for none.
func (p *place) holds(path, want string) {
	p.t.Helper()
	data, err := os.ReadFile(path)
	if want == "" {
		if !errors.Is(err, os.ErrNotExist) {
			p.t.Errorf("%s is there: %s, %v", path, data, err)
		}
		return
	}
	if err != nil {
		p.t.Fatal(err)
	}
	var a, b any
	if err := errors.Join(json.Unmarshal(data, &a), json.Unmarshal([]byte(want), &b)); err != nil {
		p.t.Fatal(err)
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	if !bytes.Equal(x, y) {
		p.t.Errorf("%s holds\n%s\nwant\n%s", filepath.Base(path), x, y)
	}
}

func whys(r Result) map[string]render.Why {
	out := map[string]render.Why{}
	for _, h := range r.Plan.Held {
		out[h.Pointer] = h.Why
	}
	return out
}

// A new profile's file is made; what changes on each side goes to the other,
// with a copy of what the file held.
func TestApplyBothWays(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es","verbose":true}`, "")
	r := p.apply()
	p.holds(p.run.File, `{"language":"es","verbose":true}`)
	if r.Copy != "" || !slices.Equal(r.Wrote, []string{"/language", "/verbose"}) || !r.Plan.Met {
		t.Errorf("made: %+v", r)
	}
	p.app(`{"language":"es","verbose":false,"model":"opus"}`)
	p.declare(render.Profile, `{"language":"en","verbose":true}`)
	r = p.apply()
	p.holds(p.run.File, `{"language":"en","verbose":false,"model":"opus"}`)
	p.holds(p.layer(render.Profile), `{"language":"en","verbose":false}`)
	p.holds(p.layer(render.Machine), `{"model":"opus"}`)
	if len(r.Captured) != 2 || r.Captured[0].Layer != "machines/0a1b/test/settings.json" || !slices.Equal(r.Wrote, []string{"/language"}) {
		t.Errorf("both ways: %+v", r)
	}
	p.holds(r.Copy, `{"language":"es","verbose":false,"model":"opus"}`)
	// Nothing more to do, nothing is written: the file keeps its time.
	before, _ := os.Stat(p.run.File)
	if r = p.apply(); len(r.Captured)+len(r.Wrote) > 0 || r.Copy != "" {
		t.Errorf("again: %+v", r)
	}
	if after, _ := os.Stat(p.run.File); !after.ModTime().Equal(before.ModTime()) {
		t.Error("the file was written with nothing to write")
	}
}

// A preview says all of it, and leaves everything as it was.
func TestPreviewDoesNothing(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.app(`{"language":"en","model":"opus"}`)
	tree := func() map[string]string {
		out := map[string]string{}
		_ = filepath.Walk(filepath.Dir(p.run.Root), func(path string, info os.FileInfo, _ error) error {
			if info != nil && !info.IsDir() {
				data, _ := os.ReadFile(path)
				out[path] = string(data)
			} else {
				out[path] = ""
			}
			return nil
		})
		return out
	}
	before := tree()
	r, err := p.run.Preview(t.Context())
	if err != nil || len(r.Plan.Held) != 1 || len(r.Plan.Captures) != 1 || len(r.Captured) > 0 {
		t.Errorf("preview: %+v, %v", r, err)
	}
	if !maps.Equal(before, tree()) {
		t.Errorf("a preview changed something: %v", tree())
	}
}

// The file is read once it has been still: a session that writes it is let
// finish, for so long.
func TestTheFileMustBeStill(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.apply()
	p.appAt(`{"language":"fr"}`, p.clock.Add(-3*time.Second))
	if r := p.apply(); p.slept != 7*time.Second || len(r.Captured) != 1 {
		t.Errorf("waited %s: %+v", p.slept, r)
	}
	// Written again meanwhile, it waits again, and reads what it has then.
	p.slept = 0
	p.appAt(`{"language":"de"}`, p.clock)
	p.waiting = func() {
		p.waiting = nil
		p.appAt(`{"language":"it"}`, p.clock)
	}
	if p.apply(); p.slept != 20*time.Second {
		t.Errorf("waited %s", p.slept)
	}
	p.holds(p.layer(render.Profile), `{"language":"it"}`)
	// A time ahead of the clock says nothing: it is watched for as long.
	p.slept = 0
	p.appAt(`{"language":"pt"}`, p.clock.Add(48*time.Hour))
	if p.apply(); p.slept != 10*time.Second {
		t.Errorf("a file from ahead: waited %s", p.slept)
	}
	// One that never is, is left.
	p.waiting = func() { p.appAt(`{"language":"`+p.clock.Format(time.RFC3339)+`"}`, p.clock) }
	p.waiting()
	p.slept = 0
	if _, err := p.run.Apply(t.Context()); !errors.Is(err, ErrBusy) || p.slept > p.run.Patience || p.slept < p.run.Patience/2 {
		t.Errorf("a file never still: waited %s, %v", p.slept, err)
	}
	p.holds(p.layer(render.Profile), `{"language":"pt"}`)
	// Another run is waited for as long, and no more.
	p.waiting = nil
	l, err := lockfile.Acquire(filepath.Join(p.run.Dir, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	p.app(`{"language":"pt"}`)
	p.slept = 0
	if _, err := p.run.Apply(t.Context()); !errors.Is(err, ErrBusy) || p.slept != p.run.Patience {
		t.Errorf("another run: waited %s, %v", p.slept, err)
	}
	p.slept = 0
	p.waiting = func() {
		if p.slept == 5*time.Second {
			_ = l.Release()
		}
	}
	if _, err := p.run.Apply(t.Context()); err != nil || p.slept != 5*time.Second {
		t.Errorf("another run that ends: waited %s, %v", p.slept, err)
	}
	p.waiting = nil
	if l, err = lockfile.Acquire(filepath.Join(p.run.Dir, "lock")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.run.Undo(t.Context(), "x", false); !errors.Is(err, ErrBusy) {
		t.Errorf("another run, undone: %v", err)
	}
	_ = l.Release()
}

// What changes while Claude Code is asked is not written over, nor captured
// as it was: the run starts over, and does it with what is there.
func TestWhatMovesUnderARun(t *testing.T) {
	t.Parallel()
	for name, move := range map[string]func(p *place){
		"the file":                func(p *place) { p.app(`{"language":"fr","verbose":true,"x":1}`) },
		"the file, the same size": func(p *place) { p.app(`{"language":"fr","verbose":null}`) },
		"a layer":                 func(p *place) { p.declare(render.Profile, `{"language":"en","verbose":true,"y":1}`) },
	} {
		for _, captures := range []bool{false, true} {
			p := newPlace(t, "", `{"language":"es","verbose":true}`, "")
			p.apply()
			if captures {
				p.app(`{"language":"es","verbose":true,"model":"opus"}`)
			}
			p.declare(render.Profile, `{"language":"en","verbose":true}`)
			p.doctor.then = func() {
				p.doctor.then = nil
				move(p)
			}
			p.apply()
			// What a layer says since is written by the next run: the file was
			// made from what they said.
			if last := p.apply(); name != "a layer" && len(last.Wrote)+len(last.Captured) > 0 {
				t.Errorf("%s, captures %v: not done at once: wrote %v, captured %v", name, captures, last.Wrote, last.Captured)
			}
			data, err := os.ReadFile(p.run.File)
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "the file":
				if !strings.Contains(string(data), `"x":1`) {
					t.Errorf("%s: what the app wrote is gone: %s", name, data)
				}
			case "a layer":
				if !strings.Contains(string(data), `"y": 1`) || !strings.Contains(string(data), `"en"`) {
					t.Errorf("%s: what the group says is not there: %s", name, data)
				}
			}
		}
	}
	// One that moves each time is left, and said.
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.apply()
	p.declare(render.Profile, `{"language":"en"}`)
	n := 0
	p.doctor.then = func() { n++; p.app(`{"language":"es","x":` + strings.Repeat("1", n) + `}`) }
	if _, err := p.run.Apply(t.Context()); !errors.Is(err, ErrBusy) {
		t.Errorf("one that moves each time: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(p.run.File), atomicfile.TempPrefix+"*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	p.doctor.then = nil
	p.apply()
	p.holds(p.run.File, `{"language":"en","x":111}`)
}

// What Claude Code would refuse waits alone; what it says of the file as it
// is, is no fault of what is written; and what cannot be asked is not
// written, though captures go on.
func TestWhatClaudeCodeRefuses(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es","permissions":{"allow":["a","b"]},"z":1}`, "")
	p.doctor.says = func(s string) []string {
		var out []string
		if strings.Contains(s, `"z"`) {
			out = append(out, "<file>: z: not a setting")
		}
		if strings.Contains(s, `"b"`) {
			out = append(out, `<file>: permissions.allow: "b" is no rule`)
		}
		return out
	}
	r := p.apply()
	if want := map[string]render.Why{"/permissions/allow/b": render.NotHere, "/z": render.NotHere}; !maps.Equal(whys(r), want) || len(r.Problems) != 2 {
		t.Errorf("held %v, said %v", whys(r), r.Problems)
	}
	p.holds(p.run.File, `{"language":"es","permissions":{"allow":["a"]}}`)
	// The app's own: refused already, and no reason to write nothing.
	p.app(`{"language":"es","permissions":{"allow":["a"]},"q":1}`)
	p.doctor.says = func(s string) []string {
		if strings.Contains(s, `"q"`) {
			return []string{"<file>: q: not a setting"}
		}
		return nil
	}
	p.declare(render.Profile, `{"language":"en","permissions":{"allow":["a"]}}`)
	if r = p.apply(); len(r.Plan.Held) > 0 || len(r.Problems) > 0 {
		t.Errorf("the app's own: held %v, said %v", whys(r), r.Problems)
	}
	p.holds(p.run.File, `{"language":"en","permissions":{"allow":["a"]},"q":1}`)
	// A line that names none of it is asked about by halves: what it is of
	// waits, and no more.
	wrong := `"fr"`
	p.doctor.says = func(s string) []string {
		if strings.Contains(s, wrong) {
			return []string{"<file>: the file is wrong"}
		}
		return nil
	}
	p.declare(render.Profile, `{"language":"fr","permissions":{"allow":["a","c"]},"q":1}`)
	p.app(`{"language":"en","permissions":{"allow":["a"]},"q":1,"model":"opus"}`)
	r = p.apply()
	if want := map[string]render.Why{"/language": render.NotHere}; !maps.Equal(whys(r), want) || !slices.Equal(r.Wrote, []string{"/permissions/allow/c"}) || len(r.Captured) != 1 {
		t.Errorf("a line that names none: held %v, wrote %v, captured %v", whys(r), r.Wrote, r.Captured)
	}
	// Two that are wrong together alone: neither goes in.
	p.doctor.says = func(s string) []string {
		if strings.Contains(s, `"g1"`) && strings.Contains(s, `"g2"`) {
			return []string{"<file>: the file is wrong"}
		}
		return nil
	}
	p.declare(render.Profile, `{"language":"fr","permissions":{"allow":["a","c"]},"q":1,"g1":1,"g2":1}`)
	if r = p.apply(); !maps.Equal(whys(r), map[string]render.Why{"/language": render.NotHere, "/g1": render.NotHere, "/g2": render.NotHere}) {
		t.Errorf("two wrong together: held %v", whys(r))
	}
	// What was refused is asked about again once there is something else to
	// write, or no more.
	p.declare(render.Profile, `{"language":"fr","permissions":{"allow":["a","c"]},"q":1}`)
	if r = p.apply(); len(r.Plan.Held) > 0 || !slices.Equal(r.Wrote, []string{"/language"}) {
		t.Errorf("with the two gone: held %v, wrote %v", whys(r), r.Wrote)
	}
	p.declare(render.Profile, `{"language":"it","permissions":{"allow":["a","c"]},"q":1}`)
	// It cannot be asked, or there is none.
	p.doctor.build, p.doctor.err = "2", ErrNoDoctor
	r = p.apply()
	if want := map[string]render.Why{"/language": render.Unchecked}; !maps.Equal(whys(r), want) || !errors.Is(r.Unchecked, ErrNoDoctor) {
		t.Errorf("not asked: held %v, %v", whys(r), r.Unchecked)
	}
	p.run.Doctor = nil
	if r = p.apply(); len(r.Wrote) > 0 || r.Unchecked == nil {
		t.Errorf("with none: %+v", r)
	}
	p.run.Doctor, p.doctor.err, p.doctor.says = p.doctor, nil, nil
	if r = p.apply(); len(r.Plan.Held) > 0 {
		t.Errorf("asked again: held %v", whys(r))
	}
	p.holds(p.run.File, `{"language":"it","permissions":{"allow":["a","c"]},"q":1,"model":"opus"}`)
}

// The owner's answers are given once, and a run that starts over does what is
// left of them.
func TestAnswers(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es","x":1,"y":1}`, "")
	p.apply()
	p.app(`{"language":"fr","x":2,"y":2}`)
	p.declare(render.Profile, `{"language":"en","x":3,"y":3}`)
	r := p.apply()
	take := map[string]render.Take{}
	for _, h := range r.Plan.Held {
		take[h.ID()] = map[string]render.Take{"/language": render.TakeLive, "/x": render.TakeDeclared, "/y": render.TakeKeep}[h.Pointer]
	}
	p.run.Policy.Take = take
	again := false
	p.doctor.then = func() {
		if !again {
			again = true
			at := p.clock.Add(-30 * time.Minute)
			_ = os.Chtimes(p.run.File, at, at)
		}
	}
	r = p.apply()
	if len(r.Plan.Held) > 0 || len(r.Plan.Kept) != 1 || len(r.Captured) != 1 {
		t.Errorf("held %v, kept %v, captured %v", whys(r), r.Plan.Kept, r.Captured)
	}
	p.holds(p.run.File, `{"language":"fr","x":3,"y":2}`)
	p.holds(p.layer(render.Profile), `{"language":"fr","x":3,"y":3}`)
	// One for what changes while Claude Code is asked is late, and said.
	p.app(`{"language":"fr","x":4,"y":2,"q":1}`)
	p.declare(render.Profile, `{"language":"fr","x":5,"y":3,"w":1}`)
	r = p.apply()
	if !maps.Equal(whys(r), map[string]render.Why{"/x": render.BothChanged}) {
		t.Fatalf("held %v", whys(r))
	}
	p.declare(render.Profile, `{"language":"fr","x":5,"y":3,"w":2,"q":1}`)
	p.run.Policy.Take = map[string]render.Take{r.Plan.Held[0].ID(): render.TakeDeclared}
	p.doctor.then = func() {
		p.doctor.then = nil
		p.app(`{"language":"fr","x":6,"y":2,"q":1,"w":1}`)
	}
	if r = p.apply(); !slices.Equal(r.Late, []string{"/x"}) || !maps.Equal(whys(r), map[string]render.Why{"/x": render.BothChanged}) {
		t.Errorf("late %v, held %v", r.Late, whys(r))
	}
	p.holds(p.run.File, `{"language":"fr","x":6,"y":2,"q":1,"w":2}`)
	// One for nothing that waits does nothing.
	p.run.Policy.Take = take
	if _, err := p.run.Apply(t.Context()); !errors.Is(err, render.ErrTake) {
		t.Errorf("an answer given twice: %v", err)
	}
}

// A capture is taken back, for every machine, and can be again.
func TestUndo(t *testing.T) {
	t.Parallel()
	p := newPlace(t, `{"permissions":{"deny":["s"]}}`, `{"language":"es","permissions":{"allow":["a"]}}`, "")
	p.apply()
	p.app(`{"language":"fr","permissions":{"allow":["a","b"],"deny":["s"]}}`)
	p.apply()
	p.app(`{"language":"fr","permissions":{"allow":["a","b"]},"model":"opus"}`)
	p.apply()
	log, err := p.run.Captures()
	if err != nil || len(log) != 4 {
		t.Fatalf("logged %+v, %v", log, err)
	}
	ids := map[string]string{}
	for _, c := range log {
		if len(c.ID) != 8 || ids[c.Pointer] != "" || strings.Contains(c.Name(), "Bash") {
			t.Errorf("logged as %+v, %s", c, c.Name())
		}
		ids[c.Pointer] = c.ID
	}
	for _, ptr := range []string{"/language", "/permissions/allow/b", "/permissions/deny/s", "/model"} {
		c, err := p.run.Undo(t.Context(), ids[ptr], false)
		if err != nil || c.Pointer != ptr {
			t.Errorf("undoing %s: %+v, %v", ptr, c, err)
		}
		ids[ptr] = c.ID
	}
	p.holds(p.layer(render.Profile), `{"language":"es","permissions":{"allow":["a"]}}`)
	p.apply()
	p.holds(p.run.File, `{"language":"es","permissions":{"allow":["a"],"deny":["s"]}}`)
	if _, err := p.run.Undo(t.Context(), ids["/language"], false); err != nil {
		t.Errorf("undone, and back: %v", err)
	}
	p.holds(p.layer(render.Profile), `{"language":"fr","permissions":{"allow":["a"]}}`)
	// Not over what the group says by now, unless it is meant; nor what is
	// not logged, or is back already.
	p.declare(render.Profile, `{"language":"de","permissions":{"allow":["a"]}}`)
	last, _ := p.run.Captures()
	id := last[len(last)-1].ID
	if _, err := p.run.Undo(t.Context(), id, false); !errors.Is(err, ErrSince) {
		t.Errorf("over the group's: %v", err)
	}
	if _, err := p.run.Undo(t.Context(), "00000000", true); !errors.Is(err, ErrNoCapture) {
		t.Errorf("not logged: %v", err)
	}
	if _, err := p.run.Undo(t.Context(), id, true); err != nil {
		t.Errorf("meant: %v", err)
	}
	p.holds(p.layer(render.Profile), `{"language":"es","permissions":{"allow":["a"]}}`)
	if _, err := p.run.Undo(t.Context(), id, true); !errors.Is(err, ErrUndone) {
		t.Errorf("back already: %v", err)
	}
}

// What Claude Code refused, or could not be asked about, is answered as any
// other, and asked about again by the next build alone.
func TestRefusedIsAnswered(t *testing.T) {
	t.Parallel()
	for _, take := range []render.Take{render.TakeKeep, render.TakeLive, render.TakeDeclared} {
		for _, unasked := range []bool{false, true} {
			p := newPlace(t, "", `{"language":"es","z":1}`, "")
			refuse := func() {
				p.doctor.says = func(s string) []string {
					if strings.Contains(s, `"z"`) {
						return []string{"<file>: z"}
					}
					return nil
				}
			}
			if refuse(); unasked {
				p.doctor.err = ErrNoDoctor
			}
			p.apply()
			asked := len(p.doctor.files)
			r := p.apply()
			if len(p.doctor.files) != asked && !unasked {
				t.Errorf("asked again of what it refused")
			}
			for _, h := range r.Plan.Held {
				if h.Pointer == "/z" {
					p.run.Policy.Take = map[string]render.Take{h.ID(): take}
				}
			}
			r = p.apply()
			p.doctor.err = nil
			why, kept := whys(r)["/z"], len(r.Plan.Kept)
			switch take {
			case render.TakeKeep:
				if why != "" || kept != 1 || len(r.Plan.Untaken) > 0 {
					t.Errorf("kept out, unasked %v: held %v, kept %v", unasked, whys(r), r.Plan.Kept)
				}
			case render.TakeLive:
				if why != "" || len(r.Captured) != 1 {
					t.Errorf("taken away, unasked %v: held %v, captured %v", unasked, whys(r), r.Captured)
				}
			case render.TakeDeclared:
				if why == "" || len(r.Plan.Untaken) != 1 {
					t.Errorf("the group's, unasked %v: held %v, not done %v", unasked, whys(r), r.Plan.Untaken)
				}
				p.doctor.says = nil
				if p.doctor.build = "2"; len(p.apply().Plan.Held) > 0 {
					t.Errorf("not asked of another build")
				}
				p.holds(p.run.File, `{"language":"es","z":1}`)
			}
		}
	}
}

// A run stopped before any of its steps is taken up by the next: nothing is
// lost, done twice, or taken for somebody else's.
func TestARunThatStopped(t *testing.T) {
	t.Parallel()
	stopped := errors.New("stopped")
	order := []string{"begin", "log", "layers", "middle", "copy", "file", "state"}
	var seen []string
	for _, stop := range order {
		p := newPlace(t, "", `{"language":"es","x":1}`, "")
		p.apply()
		p.app(`{"language":"fr","x":1}`)
		p.declare(render.Profile, `{"language":"es","x":2}`)
		seen = nil
		p.steps = func(step string) error {
			if seen = append(seen, step); step == stop {
				return stopped
			}
			return nil
		}
		if _, err := p.run.Apply(t.Context()); !errors.Is(err, stopped) {
			t.Fatalf("stopped before %s: %v", stop, err)
		}
		if want := order[:slices.Index(order, stop)+1]; !slices.Equal(seen, want) {
			t.Errorf("the steps were %v, want %v", seen, want)
		}
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(p.run.File), atomicfile.TempPrefix+"*")); len(left) > 0 {
			t.Errorf("stopped before %s: left %v", stop, left)
		}
		p.steps = nil
		// The owner goes on, and the other machine too.
		p.app(strings.Replace(read(t, p.run.File), `"fr"`, `"de"`, 1))
		r := p.apply()
		if len(r.Plan.Held) > 0 {
			t.Errorf("stopped before %s: held %v", stop, whys(r))
		}
		p.holds(p.run.File, `{"language":"de","x":2}`)
		p.holds(p.layer(render.Profile), `{"language":"de","x":2}`)
		if r = p.apply(); len(r.Captured)+len(r.Wrote) > 0 {
			t.Errorf("stopped before %s: not done at once: %+v", stop, r)
		}
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The machine that adopted the profile judges its first look by what it
// published then; once looked at, with what was remembered gone, it meets the
// profile as one that joins does.
func TestAdopted(t *testing.T) {
	t.Parallel()
	const layer = `{"language":"es","x":1}`
	p := newPlace(t, "", layer, "")
	layers, err := p.run.layers()
	if err != nil {
		t.Fatal(err)
	}
	p.run.Adopted = func(context.Context) (*render.Sources, error) { return &layers, nil }
	p.run.Policy.HoldWidening = true
	const before = `{"language":"es","x":1,"new":2,"permissions":{"allow":["Bash(rm:*)"]}}`
	p.app(before)
	r := p.apply()
	if len(r.Captured) != 1 || !maps.Equal(whys(r), map[string]render.Why{"/permissions/allow/Bash(rm:*)": render.Widening}) {
		t.Errorf("captured %v, held %v", r.Captured, whys(r))
	}
	if kept, err := os.ReadFile(p.run.Before()); err != nil || string(kept) != before {
		t.Errorf("the file from before is %q, %v", kept, err)
	}
	p.run.Policy.Take = map[string]render.Take{r.Plan.Held[0].ID(): render.TakeKeep}
	p.apply()
	p.run.Policy.HoldWidening = false
	if err := os.Remove(filepath.Join(p.run.Dir, "state.json")); err != nil {
		t.Fatal(err)
	}
	if r = p.apply(); len(r.Captured) > 0 || len(r.Plan.Kept) != 1 {
		t.Errorf("with the state gone: captured %v, kept %v", r.Captured, r.Plan.Kept)
	}
	// One that cannot be told stops, said.
	q := newPlace(t, "", layer, "")
	q.run.Adopted = func(context.Context) (*render.Sources, error) { return nil, ErrState }
	if _, err := q.run.Apply(t.Context()); !errors.Is(err, ErrState) {
		t.Errorf("adopted, and not told: %v", err)
	}
	// An answer on that first look is not lost to a pass that starts over.
	q = newPlace(t, "", `{"language":"es","x":2}`, "")
	q.run.Adopted = func(context.Context) (*render.Sources, error) { return &layers, nil }
	q.app(`{"language":"es","x":3,"y":1}`)
	v, err := q.run.Preview(t.Context())
	if err != nil || len(v.Plan.Held) != 1 {
		t.Fatalf("%v, held %v", err, whys(v))
	}
	q.run.Policy.Take = map[string]render.Take{v.Plan.Held[0].ID(): render.TakeDeclared}
	q.doctor.then = func() { q.doctor.then = nil; at := q.clock.Add(-2 * time.Hour); _ = os.Chtimes(q.run.File, at, at) }
	if r = q.apply(); len(r.Late)+len(r.Plan.Held) > 0 {
		t.Errorf("late %v, held %v", r.Late, whys(r))
	}
	q.holds(q.run.File, `{"language":"es","x":2,"y":1}`)
}

// What is undone goes back where it was: to this machine's layer, to the one
// below that gives it, or to an empty list; never over a conflict unmeant,
// and once, whatever stopped.
func TestUndoPutsItBack(t *testing.T) {
	t.Parallel()
	undo := func(p *place, force bool) (Captured, error) {
		p.t.Helper()
		log, err := p.run.Captures()
		if err != nil || len(log) == 0 {
			p.t.Fatalf("%v, %v", log, err)
		}
		return p.run.Undo(p.t.Context(), log[len(log)-1].ID, force)
	}
	// This machine's.
	p := newPlace(t, "", `{"language":"es"}`, `{"env":{"EDITOR":"vi"}}`)
	p.apply()
	p.app(`{"language":"es"}`)
	p.apply()
	p.holds(p.layer(render.Machine), `{}`)
	if _, err := undo(p, false); err != nil {
		t.Error(err)
	}
	p.holds(p.layer(render.Machine), `{"env":{"EDITOR":"vi"}}`)
	p.holds(p.layer(render.Profile), `{"language":"es"}`)
	// The shared layer's, and a list that was there with none.
	p = newPlace(t, `{"language":"es"}`, `{"autoMode":{"allow":[]}}`, "")
	p.apply()
	p.app(`{"language":"fr","autoMode":{"allow":[]}}`)
	p.apply()
	if _, err := undo(p, false); err != nil {
		t.Error(err)
	}
	p.holds(p.layer(render.Profile), `{"autoMode":{"allow":[]}}`)
	p.apply()
	p.app(`{"language":"es","autoMode":{"allow":["r"]}}`)
	p.apply()
	p.holds(p.layer(render.Profile), `{"autoMode":{"allow":["r"]}}`)
	if _, err := undo(p, false); err != nil {
		t.Error(err)
	}
	p.holds(p.layer(render.Profile), `{"autoMode":{"allow":[]}}`)
	// Over a conflict.
	p = newPlace(t, "", `{"language":"es","x":1}`, "")
	p.apply()
	p.app(`{"x":1}`)
	p.apply()
	p.declare(render.Profile, `{"$ruki":{"conflicts":{"/language":{"generation":0,"values":[{"value":"en"},{"value":"de"}]}}},"x":1}`)
	if _, err := undo(p, false); !errors.Is(err, ErrSince) {
		t.Errorf("over a conflict: %v", err)
	}
	if _, err := undo(p, true); err != nil {
		t.Errorf("over a conflict, meant: %v", err)
	}
	p.holds(p.layer(render.Profile), `{"$ruki":{"generations":{"/language":1}},"language":"es","x":1}`)
	// One a stop left half said.
	p = newPlace(t, "", `{"language":"es"}`, "")
	p.apply()
	p.app(`{"language":"fr"}`)
	p.steps = func(step string) error {
		if step == "middle" {
			return ErrBusy
		}
		return nil
	}
	if _, err := p.run.Apply(t.Context()); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	p.steps = nil
	if _, err := undo(p, false); err != nil {
		t.Error(err)
	}
	if r := p.apply(); len(r.Captured) > 0 || len(r.Plan.Held) > 0 {
		t.Errorf("published again: %v, held %v", r.Captured, whys(r))
	}
	p.holds(p.run.File, `{"language":"es"}`)
	// A credential let go by mistake stays in the file, whatever stops.
	for _, stop := range []bool{false, true} {
		p = newPlace(t, "", `{"language":"es"}`, "")
		p.apply()
		p.app(`{"language":"es","env":{"MY_TOKEN":"t"}}`)
		r := p.apply()
		p.run.Policy.Take = map[string]render.Take{r.Plan.Held[0].ID(): render.TakeLive}
		id := p.apply().Captured[0].ID
		p.steps = func(string) error {
			if stop {
				return ErrBusy
			}
			return nil
		}
		if _, err := p.run.Undo(t.Context(), id, false); errors.Is(err, ErrBusy) != stop {
			t.Error(err)
		}
		if p.steps = nil; stop {
			if _, err := p.run.Undo(t.Context(), id, false); err != nil {
				t.Error(err)
			}
		}
		p.apply()
		p.holds(p.layer(render.Profile), `{"language":"es"}`)
		p.holds(p.run.File, `{"language":"es","env":{"MY_TOKEN":"t"}}`)
	}
}

// A file that is lost, gone or damaged is made again as it was, from the
// copies kept of it; one that needs nothing is left.
func TestRepair(t *testing.T) {
	t.Parallel()
	const want = `{"language":"en","env":{"MY_TOKEN":"t"},"permissions":{"allow":["mine","a"]},"a":1,"b":2,"c":3,"d":4}`
	start := func(t *testing.T) *place {
		t.Helper()
		p := newPlace(t, "", `{"language":"es","permissions":{"allow":["a"]},"a":1,"b":2,"c":3}`, "")
		p.app(`{"language":"en","env":{"MY_TOKEN":"t"},"permissions":{"allow":["mine","a"]},"a":1,"b":2,"c":3}`)
		r := p.apply()
		p.run.Policy.Take = map[string]render.Take{}
		for _, h := range r.Plan.Held {
			p.run.Policy.Take[h.ID()] = render.TakeKeep
		}
		p.apply()
		p.declare(render.Profile, `{"language":"es","permissions":{"allow":["a"]},"a":1,"b":2,"c":3,"d":4}`)
		p.apply() // over a copy
		return p
	}
	for name, now := range map[string]string{"lost": `{}`, "damaged": `{"a":`, "zeros": "\x00\x00\x00", "gone": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := start(t)
			if _, err := p.run.Repair(t.Context(), false, false, false); !errors.Is(err, ErrWhole) {
				t.Errorf("one that is whole: %v", err)
			}
			if p.app(now); name == "gone" {
				if err := os.Remove(p.run.File); err != nil {
					t.Fatal(err)
				}
			}
			// An apply leaves it, and keeps no copy of it.
			had, _ := p.run.Copies()
			p.declare(render.Profile, `{"language":"es","permissions":{"allow":["a"]},"a":1,"b":2,"c":3,"d":4,"e":5}`)
			_, err := p.run.Apply(t.Context())
			if damaged := errors.Is(err, render.ErrDamaged); damaged != (name != "lost") {
				t.Errorf("an apply over it: %v", err)
			}
			if have, _ := p.run.Copies(); len(have) != len(had) || len(have) == 0 {
				t.Errorf("%d copies, %d before", len(have), len(had))
			}
			p.clock = p.clock.Add(time.Hour)
			before, _ := os.ReadFile(p.run.File)
			r, err := p.run.Repair(t.Context(), false, false, true)
			if after, _ := os.ReadFile(p.run.File); err != nil || !bytes.Equal(before, after) || r.Copy == "" {
				t.Errorf("a preview: %+v, %v", r, err)
			}
			if r, err = p.run.Repair(t.Context(), false, false, false); err != nil || len(r.Missing) > 0 {
				t.Fatalf("missing %v, %v", r.Missing, err)
			}
			p.holds(p.run.File, want)
			kept, _ := p.run.store().kept("replaced")
			if len(kept) != map[bool]int{true: 0, false: 1}[name == "gone"] || len(kept) == 1 && read(t, kept[0].Path) != string(before) {
				t.Errorf("what was there is not kept: %v", kept)
			}
			p.clock = p.clock.Add(time.Hour)
			r = p.apply()
			if len(r.Captured)+len(r.Plan.Held) > 0 || len(r.Plan.Kept) != 3 {
				t.Errorf("after it: captured %v, held %v, kept %v", r.Captured, whys(r), r.Plan.Kept)
			}
			p.holds(p.run.File, want[:len(want)-1]+`,"e":5}`)
			// Once more, meant, loses nothing of what was there.
			if _, err := p.run.Repair(t.Context(), false, true, false); err != nil {
				t.Error(err)
			}
			if again, _ := p.run.store().kept("replaced"); len(again) != len(kept)+1 {
				t.Errorf("%d kept, %d before", len(again), len(kept))
			}
		})
	}
	// A copy that does not read is passed over; with none, what was applied
	// makes it, when that is meant, and what is missing is said.
	p := start(t)
	copies, err := p.run.Copies()
	if err != nil || len(copies) != 1 {
		t.Fatalf("copies %v, %v", copies, err)
	}
	if err := os.WriteFile(copies[0].Path, []byte("\x00\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.app(`{`)
	if _, err := p.run.Repair(t.Context(), false, false, false); !errors.Is(err, render.ErrNoCopy) {
		t.Errorf("with no copy: %v", err)
	}
	if read(t, p.run.File) != `{` {
		t.Error("the file was written")
	}
	// Only once it is still, while nobody else is at it, and with what was
	// there still there.
	p.appAt(`{"`, p.clock)
	p.slept = 0
	p.steps = func(step string) error {
		if step == "file" {
			p.app(`{"language":"en","new":1}`)
		}
		return nil
	}
	if _, err := p.run.Repair(t.Context(), true, false, false); !errors.Is(err, ErrBusy) || p.slept != 10*time.Second {
		t.Errorf("one that moved: waited %s, %v", p.slept, err)
	}
	if read(t, p.run.File) != `{"language":"en","new":1}` {
		t.Error("what the app wrote is gone")
	}
	p.steps = nil
	p.app(`{`)
	l, err := lockfile.Acquire(filepath.Join(p.run.Dir, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.run.Repair(t.Context(), true, false, false); !errors.Is(err, ErrBusy) {
		t.Errorf("another run: %v", err)
	}
	_ = l.Release()
	r, err := p.run.Repair(t.Context(), true, false, false)
	if err != nil || !slices.Equal(r.Missing, []string{"/env/MY_TOKEN", "/language", "/permissions/allow, a rule"}) {
		t.Errorf("alone: missing %v, %v", r.Missing, err)
	}
	p.clock = p.clock.Add(time.Hour)
	if r = p.apply(); len(r.Plan.Held)+len(r.Captured) > 0 {
		t.Errorf("after it: held %v, captured %v", whys(r), r.Captured)
	}
	p.holds(p.run.File, `{"language":"es","permissions":{"allow":["a"]},"a":1,"b":2,"c":3,"d":4}`)
}

// Copies are kept by count and by day, and what is there twice, once.
func TestCopies(t *testing.T) {
	t.Parallel()
	s := store{dir: t.TempDir()}
	if err := s.make(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"notes.txt", "a-b-c.json"} {
		if err := os.WriteFile(filepath.Join(s.path("copies"), name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	n := 0
	keep := func(at time.Time) {
		t.Helper()
		n++
		if _, err := s.keep("copies", []byte(strings.Repeat("x", n)), at); err != nil {
			t.Fatal(err)
		}
	}
	for day := range 12 {
		for hour := range 3 {
			keep(start.Add(time.Duration(day*24+hour) * time.Hour))
		}
	}
	for minute := range 7 {
		keep(start.Add(12*24*time.Hour + time.Duration(minute)*time.Minute))
	}
	have, err := s.kept("copies")
	if err != nil {
		t.Fatal(err)
	}
	var days []string
	for _, c := range have {
		days = append(days, c.At.Format("02 15:04"))
	}
	want := []string{"13 08:06", "13 08:05", "13 08:04", "13 08:03", "13 08:02", "12 10:00", "11 10:00", "10 10:00", "09 10:00", "08 10:00", "07 10:00"}
	if !slices.Equal(days, want) {
		t.Errorf("kept %v, want %v", days, want)
	}
	// The same again is no copy; with the clock back, the newest is still it.
	last := have[0].Path
	if path, err := s.keep("copies", []byte(strings.Repeat("x", n)), start.Add(400*time.Hour)); err != nil || path != last {
		t.Errorf("the same again: %s, %v", path, err)
	}
	path, err := s.keep("copies", []byte("y"), start)
	if have, _ = s.kept("copies"); err != nil || have[0].Path != path {
		t.Errorf("with the clock back: %s, %v, newest %s", path, err, have[0].Path)
	}
	// One made with the clock a year ahead takes the place of no day.
	if _, err := s.keep("copies", []byte("z"), start.AddDate(1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	for day := range 9 {
		keep(start.AddDate(0, 0, 13+day))
	}
	if have, _ = s.kept("copies"); len(have) != 7 || !have[0].At.Equal(start.AddDate(0, 0, 21)) {
		t.Errorf("after a clock ahead: %v", have)
	}
}

// What is remembered and does not read stops everything, said; a line of the
// log a stop cut is only itself.
func TestWhatIsKept(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.apply()
	p.app(`{"language":"fr"}`)
	p.apply()
	log := filepath.Join(p.run.Dir, "captures.jsonl")
	data, _ := os.ReadFile(log)
	if err := os.WriteFile(log, append(data, []byte(`{"id":"cut`)...), 0o600); err != nil {
		t.Fatal(err)
	}
	p.app(`{"language":"de"}`)
	p.apply()
	if all, err := p.run.Captures(); err != nil || len(all) != 2 || all[1].New != `"de"` {
		t.Errorf("the log: %+v, %v", all, err)
	}
	// Past its size it loses its older half, whole lines of it.
	all, _ := p.run.Captures()
	last := all[1].ID
	line := data[:bytes.IndexByte(data, '\n')+1]
	if err := os.WriteFile(log, bytes.Repeat(line, maxLog/len(line)+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.run.store().log([]Captured{all[1]}); err != nil {
		t.Fatal(err)
	}
	if now, err := p.run.Captures(); err != nil || len(now) < maxLog/len(line)/2-2 || len(now) > maxLog/len(line)/2+3 || now[len(now)-1].ID != last {
		t.Errorf("%d lines left, %v", len(now), err)
	}
	for _, text := range []string{"{", `{"version":9}`} {
		if err := os.WriteFile(filepath.Join(p.run.Dir, "state.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		for name, call := range map[string]func() error{
			"apply":   func() error { _, err := p.run.Apply(t.Context()); return err },
			"preview": func() error { _, err := p.run.Preview(t.Context()); return err },
			"repair":  func() error { _, err := p.run.Repair(t.Context(), true, false, false); return err },
			"undo":    func() error { _, err := p.run.Undo(t.Context(), last, false); return err },
		} {
			if err := call(); !errors.Is(err, ErrState) {
				t.Errorf("%s over a state of %s: %v", name, text, err)
			}
		}
	}
	p.holds(p.run.File, `{"language":"de"}`)
}

// A file with another name is left: writing it would leave the other behind.
func TestALinkedFile(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.app(`{"language":"fr"}`)
	other := filepath.Join(filepath.Dir(p.run.File), "other.json")
	if err := os.Link(p.run.File, other); err != nil {
		t.Skip("no hard links here")
	}
	if _, err := p.run.Apply(t.Context()); !errors.Is(err, ErrLinked) {
		t.Errorf("a hard link: %v", err)
	}
	_ = os.Remove(p.run.File)
	if err := os.Symlink(other, p.run.File); err == nil {
		if _, err := p.run.Apply(t.Context()); !errors.Is(err, ErrLinked) {
			t.Errorf("a link: %v", err)
		}
	}
}

// What the app writes while the rename waits for a program that holds the
// file is not written over.
func TestARenameThatWaits(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.apply()
	p.declare(render.Profile, `{"language":"en"}`)
	tries := 0
	p.steps = func(step string) error {
		if tries++; step == "file" && tries < 4 {
			p.app(`{"language":"es","x":1}`) // after it was read to be written
		}
		return nil
	}
	p.apply()
	p.holds(p.run.File, `{"language":"en","x":1}`)
	// One nobody may write says so at once.
	if err := os.Chmod(p.run.File, 0o400); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(p.run.File, 0o600) }()
	if _, err := p.run.Apply(t.Context()); !errors.Is(err, ErrReadOnly) {
		t.Errorf("a read-only file: %v", err)
	}
}

// What a run had done when it stopped is known by the next: what the group
// says since of the same setting is written, and not taken for a conflict.
func TestWhatAStopLeavesKnown(t *testing.T) {
	t.Parallel()
	stopped := errors.New("stopped")
	for name, change := range map[string]func(p *place){
		"captured": func(p *place) { p.app(`{"language":"fr"}`) },
		"written":  func(p *place) { p.declare(render.Profile, `{"language":"en"}`) },
	} {
		p := newPlace(t, "", `{"language":"es"}`, "")
		p.apply()
		change(p)
		p.steps = func(step string) error {
			if step == "state" {
				return stopped
			}
			return nil
		}
		if _, err := p.run.Apply(t.Context()); !errors.Is(err, stopped) {
			t.Fatalf("%s: %v", name, err)
		}
		p.steps = nil
		p.clock = p.clock.Add(time.Hour)
		p.declare(render.Profile, `{"language":"it"}`)
		if r := p.apply(); len(r.Plan.Held)+len(r.Captured) > 0 {
			t.Errorf("%s: held %v, captured %v", name, whys(r), r.Captured)
		}
		p.holds(p.run.File, `{"language":"it"}`)
	}
}

// An answer done as a capture is done, though the run starts over after it.
func TestAnAnswerDoneIsNotLate(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es","x":1}`, "")
	p.apply()
	p.app(`{"language":"fr","x":1}`)
	p.declare(render.Profile, `{"language":"en","x":1}`)
	r := p.apply()
	p.run.Policy.Take = map[string]render.Take{r.Plan.Held[0].ID(): render.TakeLive}
	p.declare(render.Profile, `{"language":"en","x":2}`)
	n := 0
	p.steps = func(step string) error {
		if step == "file" {
			if n++; n == 1 {
				at := p.clock.Add(-30 * time.Minute)
				return os.Chtimes(p.run.File, at, at)
			}
		}
		return nil
	}
	if r = p.apply(); n != 2 || len(r.Late)+len(r.Plan.Held) > 0 || len(r.Captured) != 1 {
		t.Errorf("late %v, held %v, captured %v, written %d times", r.Late, whys(r), r.Captured, n)
	}
	p.holds(p.run.File, `{"language":"fr","x":2}`)
	p.holds(p.layer(render.Profile), `{"language":"fr","x":2}`)
}

// What Claude Code refused of one value says nothing of another; and what it
// was not shown is said.
func TestAnotherValueIsAsked(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.apply()
	p.doctor.says = func(s string) []string {
		if strings.Contains(s, `"xx"`) {
			return []string{"<file>: language"}
		}
		return nil
	}
	p.declare(render.Profile, `{"language":"xx"}`)
	if r := p.apply(); !maps.Equal(whys(r), map[string]render.Why{"/language": render.NotHere}) {
		t.Fatalf("held %v", whys(r))
	}
	p.run.Doctor = shy{p.doctor}
	p.declare(render.Profile, `{"language":"en","env":{"EDITOR":"vi"}}`)
	if r := p.apply(); len(r.Plan.Held) > 0 || !slices.Equal(r.Unseen, []string{"/env/EDITOR"}) {
		t.Errorf("held %v, unseen %v", whys(r), r.Unseen)
	}
	p.holds(p.run.File, `{"language":"en","env":{"EDITOR":"vi"}}`)
}

// shy is a Doctor that is not shown the variables.
type shy struct{ *asked }

func (shy) Hidden() []string { return []string{"env"} }

// A repair keeps what came into the file after it lost the rest, and leaves
// nothing to be taken for another loss.
func TestWhatARepairLeaves(t *testing.T) {
	t.Parallel()
	const tokens = `"A_TOKEN":"t1","B_TOKEN":"t2","C_TOKEN":"t3","D_TOKEN":"t4","E_TOKEN":"t5","F_TOKEN":"t6"`
	start := func() *place {
		p := newPlace(t, "", `{"language":"es"}`, "")
		p.app(`{"language":"es","env":{` + tokens + `}}`)
		r := p.apply()
		p.run.Policy.Take = map[string]render.Take{}
		for _, h := range r.Plan.Held {
			p.run.Policy.Take[h.ID()] = render.TakeKeep
		}
		p.apply()
		p.declare(render.Profile, `{"language":"en"}`)
		p.apply() // over a copy
		return p
	}
	p := start()
	p.app(`{"env":{"G_TOKEN":"t7"}}`)
	p.apply()
	p.holds(p.layer(render.Profile), `{"language":"en"}`)
	r, err := p.run.Repair(t.Context(), false, false, false)
	if err != nil || len(r.Missing) > 0 {
		t.Fatalf("missing %v, %v", r.Missing, err)
	}
	p.holds(p.run.File, `{"language":"en","env":{`+tokens+`,"G_TOKEN":"t7"}}`)
	// With no copy what was kept here is gone: said once, by the repair.
	p = start()
	copies, _ := p.run.Copies()
	for _, c := range copies {
		if err := os.WriteFile(c.Path, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p.app(`{`)
	if r, err = p.run.Repair(t.Context(), true, false, false); err != nil || len(r.Missing) != 6 {
		t.Fatalf("alone: missing %v, %v", r.Missing, err)
	}
	p.clock = p.clock.Add(time.Hour)
	if r = p.apply(); len(r.Plan.Held)+len(r.Plan.Kept)+len(r.Captured) > 0 || r.Plan.Lost() {
		t.Errorf("after it: held %v, kept %v, captured %v", whys(r), r.Plan.Kept, r.Captured)
	}
	p.holds(p.run.File, `{"language":"en"}`)
}

// A file that is gone, or lost most of what it held, before any run was over it is
// no evidence of what its owner took out: what the group has is written, as on a
// machine that joins, and nothing is published of it nor asked.
func TestAdoptedAndLost(t *testing.T) {
	t.Parallel()
	const layer = `{"a":1,"b":2,"c":3,"d":4,"e":5,"language":"es"}`
	for name, live := range map[string]string{"gone": "", "empty": "{}", "most of it": `{"language":"es"}`} {
		p := newPlace(t, "", layer, "")
		layers, err := p.run.layers()
		if err != nil {
			t.Fatal(err)
		}
		p.run.Adopted = func(context.Context) (*render.Sources, error) { return &layers, nil }
		if live != "" {
			p.app(live)
		}
		r := p.apply()
		if len(r.Captured)+len(r.Plan.Held)+len(r.Plan.Gone) > 0 || len(r.Plan.Wrote) < 5 {
			t.Errorf("%s: captured %v, held %v, wrote %v", name, r.Captured, whys(r), r.Plan.Wrote)
		}
		if got := p.layer(render.Profile); readText(t, got) != readText(t, filepath.Join(p.run.Root, filepath.FromSlash(layers[render.Profile].Path))) {
			t.Errorf("%s: the layer is at %s", name, got)
		}
	}
}

// The file from before is the one that was there when something was first done: a
// damaged one that a run met, and did nothing over, gives its place to the one
// that its owner mended; and no later one takes it.
func TestTheFileFromBefore(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	write := func(text string) {
		t.Helper()
		p.app(text)
	}
	if err := os.WriteFile(p.run.File, []byte(`{"cut":`), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(p.run.File, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := p.run.Apply(t.Context()); err == nil {
		t.Fatal("a damaged file was applied")
	}
	if got := p.run.Before(); got != "" {
		t.Errorf("a damaged one is kept as the one from before: %s", readText(t, got))
	}
	const mended = `{"own":1}`
	write(mended)
	p.apply()
	if got := readText(t, p.run.Before()); got != mended {
		t.Errorf("the file from before is %s", got)
	}
	write(`{"own":2,"language":"es"}`)
	p.apply()
	if got := readText(t, p.run.Before()); got != mended {
		t.Errorf("a later one took its place: %s", got)
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
