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
	// Plan is what a run would find now.
	Plan render.Plan
}

// Stand says how the profile stands now.
func (r Run) Stand() (Standing, error) {
	s := r.store()
	f, err := s.load()
	if err != nil {
		return Standing{}, err
	}
	out := Standing{Applied: f.Applied}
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
	in, _, err := r.input(s, f, file, layers, false)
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
	file, err := r.read()
	if err != nil {
		return Shown{}, err
	}
	layers, err := r.lockedLayers(ctx)
	if err != nil {
		return Shown{}, err
	}
	in, _, err := r.input(s, f, file, layers, true)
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
