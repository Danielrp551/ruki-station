package apply

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/Danielrp551/ruki-station/internal/render"
)

// Standing is how a profile stands, as a status says it: nothing is waited
// for, asked of Claude Code, or changed.
type Standing struct {
	// Applied is when a run last ended whole, zero for never.
	Applied time.Time
	// Plan is what a run would find now, and NoRecords why it would look at
	// none of the profile's plugins: their records do not read.
	Plan      render.Plan
	NoRecords error
}

// Stand says how the profile stands now.
func (r Run) Stand() (Standing, error) {
	// It is asked as a session starts: what an adoption published is in the
	// remote, and is looked for when a person asks of a profile never met.
	r.Adopted = nil
	s := r.store()
	f, err := s.load()
	if err != nil {
		return Standing{}, err
	}
	recs := r.records()
	out := Standing{Applied: f.Applied, NoRecords: recs.err}
	file, err := r.read()
	if err != nil {
		return out, err
	}
	// Each layer is replaced whole: one read between two says what a run a
	// moment ago, or later, would find.
	layers, err := r.layers()
	if err != nil {
		return out, err
	}
	in, _, err := r.input(context.Background(), s, f, file, layers, recs, false)
	if err != nil {
		return out, err
	}
	out.Plan, err = render.Look(in)
	return out, err
}

// LastApplied is when a run last ended whole, zero for never.
func (r Run) LastApplied() (time.Time, error) {
	f, err := r.store().load()
	return f.Applied, err
}

// Known tells whether a run was ever over the profile's settings file.
func (r Run) Known() bool { return r.store().known() }

// FirstOver tells whether the profile has a settings file and was never
// looked at: what it holds would be met, and not compared.
func (r Run) FirstOver() (bool, error) {
	if r.Known() {
		return false, nil
	}
	if _, err := os.Lstat(r.File); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("apply: %w", err)
	}
	return true, nil
}

// Shown is one thing that waits, or is the file's own, with what each side
// has of it. Gone are what the file lost, when it is that.
type Shown struct {
	render.Held
	render.Sides
	Gone []string
}

// ErrNoName reports a name nothing that waits has.
var ErrNoName = errors.New("apply: nothing that waits, or is this file's own, has that name now")

// Show returns what id names, with what the file and the group have of it.
// Claude Code is asked when it is nothing known to wait, as it may be what it
// refuses now.
func (r Run) Show(ctx context.Context, id string) (Shown, error) {
	s := r.store()
	f, err := s.load()
	if err != nil {
		return Shown{}, err
	}
	recs := r.records()
	file, err := r.read()
	if err != nil {
		return Shown{}, err
	}
	layers, err := r.lockedLayers(ctx)
	if err != nil {
		return Shown{}, err
	}
	in, _, err := r.input(ctx, s, f, file, layers, recs, true)
	if err != nil {
		return Shown{}, err
	}
	if _, err := r.refusedNow(ctx, &in, []string{id}); err != nil {
		return Shown{}, err
	}
	p, err := render.Look(in)
	if err != nil {
		return Shown{}, err
	}
	for _, list := range [][]render.Held{p.Held, p.Kept} {
		for _, h := range list {
			if h.ID() != id {
				continue
			}
			out := Shown{Held: h, Gone: p.Gone}
			if !p.Lost() {
				out.Sides, err = render.SidesOf(in, h)
			}
			return out, err
		}
	}
	return Shown{}, fmt.Errorf("%w: %s", ErrNoName, id)
}

// Widens are what the group's layers give the profile now that widens what it
// may do.
func (r Run) Widens() ([]render.Wide, error) {
	layers, err := r.layers()
	if err != nil {
		return nil, err
	}
	return render.WideOf(layers, r.Home)
}

// Members are the plugins and marketplaces the profile's settings file names,
// those its layers give, and which of them the layers hold in conflict, by
// pointer (render.Plugin, render.Market).
func (r Run) Members() (file, says render.Values, conflict map[string]bool, err error) {
	live, err := r.read()
	if err != nil {
		return nil, nil, nil, err
	}
	if file, err = render.PluginMembers(live.data, r.Home); err != nil {
		return nil, nil, nil, err
	}
	layers, err := r.layers()
	if err != nil {
		return nil, nil, nil, err
	}
	all, undecided, err := render.Says(layers, r.Home)
	if err != nil {
		return nil, nil, nil, err
	}
	is := func(ptr string) bool { id, _ := render.Plugin(ptr); return id != "" || render.Market(ptr) != "" }
	says, conflict = render.Values{}, map[string]bool{}
	for ptr, v := range all {
		if is(ptr) {
			says[ptr] = v
		}
	}
	for ptr := range undecided {
		if is(ptr) {
			conflict[ptr] = true
		}
	}
	return file, says, conflict, nil
}

// Recorded are the plugins that had a record for every project when the
// profile was last looked at.
func (r Run) Recorded() (map[string]bool, error) {
	f, err := r.store().load()
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	if f.State.Plugins != nil {
		for id := range f.State.Plugins.Installed {
			out[id] = true
		}
	}
	return out, nil
}
