package station

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

const (
	// loopPatience is how long the scheduled cycle waits for a settings file
	// to be still, a moment past applyQuiet: one something is writing is the
	// next cycle's.
	loopPatience = applyQuiet + 2*time.Second
	// loopTime bounds what the scheduled cycle does of every profile: the
	// system stops its task at ten minutes, and the cycle before has eight.
	loopTime = 90 * time.Second
)

// ErrNeverApplied reports a profile the scheduled cycle is to bring together
// and that no run ended whole over here, or none is remembered: what its file
// holds is met by a person, who sees a preview of it.
var ErrNeverApplied = errors.New("station: the config group's settings were never applied whole to this profile here, and its first time is a person's")

// Looping are the profiles whose settings this machine's scheduled config
// cycle brings together with the group's (D14e-7). A name there that is no
// profile's is none, and is not said: any writer of a declaration chooses it.
func (s Station) Looping() ([]string, error) {
	root, machine, err := s.ConfigDeclarations()
	if err != nil {
		return nil, err
	}
	says, err := applyDeclared(root, machine)
	if err != nil {
		return nil, err
	}
	ids := slices.Sorted(slices.Values(says.Sets["/loop"]))
	return slices.DeleteFunc(ids, func(id string) bool { return id != "default" && aiconfig.ProfileID(".claude-"+id) != id }), nil
}

// SetLoop says whether this machine's scheduled config cycle brings together
// the settings of the profile id: changed tells whether it said otherwise.
func (s Station) SetLoop(ctx context.Context, id string, on bool) (changed bool, err error) {
	ids, err := s.Looping()
	if err != nil {
		return false, err
	}
	if on {
		r, err := s.ProfileRun(id, s.ClaudeCode())
		if err != nil {
			return false, err
		}
		if at, err := r.LastApplied(); err != nil {
			return false, err
		} else if at.IsZero() {
			return false, ErrNeverApplied
		}
	}
	if slices.Contains(ids, id) == on {
		return false, nil
	}
	_, machine, err := s.ConfigDeclarations()
	if err != nil {
		return false, err
	}
	err = s.asPersonLocked(ctx, func(root string) error {
		rel := applyPath(machine)
		return editLocked(root, rel, func(data []byte) ([]byte, error) {
			if data == nil {
				data = []byte("{}")
			}
			if on {
				return decl.AddElement(rel, data, "/loop", id)
			}
			return decl.RemoveElement(rel, data, "/loop", id)
		})
	})
	return err == nil, err
}

// Looped is what the scheduled cycle did of one profile's settings: what it
// did before an error stays done.
type Looped struct {
	ID     string
	Result apply.Result
	Err    error
}

// left tells whether the profile was in use, and nothing was done of it.
func (l Looped) left() bool {
	return errors.Is(l.Err, apply.ErrBusy) && len(l.Result.Captured)+len(l.Result.Wrote)+len(l.Result.Resumed) == 0
}

// ApplyLoop brings together the settings of each profile this machine's
// scheduled cycle is over, after a cycle that ended well. It answers nothing
// that waits, repairs nothing, and asks no other command to make room: a
// profile, or a group, in use is left for the next cycle, and so is the rest
// once a person's command asks for the group. each is told of one as it ends,
// but of one left.
func (s Station) ApplyLoop(ctx context.Context, each func(Looped)) error {
	ids, err := s.Looping()
	if err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(ctx, loopTime)
	defer stop()
	for _, id := range ids {
		if asked, _ := reconcile.StopAsked(s.Config().stopPath(), time.Now()); asked || ctx.Err() != nil {
			return nil //nolint:nilerr // the next cycle does it
		}
		l := Looped{ID: id}
		if l.Result, l.Err = s.applyOnce(ctx, id); !l.left() {
			each(l)
		}
	}
	return nil
}

// applyOnce is one profile's turn in the loop.
func (s Station) applyOnce(ctx context.Context, id string) (apply.Result, error) {
	r, err := s.ProfileRun(id, s.ClaudeCode())
	if err != nil {
		return apply.Result{}, err
	}
	// Not only known: with what was remembered of it gone, a run would meet
	// the profile again, with nobody there.
	if at, err := r.LastApplied(); err != nil {
		return apply.Result{}, err
	} else if at.IsZero() {
		return apply.Result{}, ErrNeverApplied
	}
	r.Patience, r.Locked = loopPatience, s.ifFree
	if c, ok := r.Doctor.(apply.Claude); ok && c.Native() != nil {
		r.Doctor = nil // nothing is written unchecked, which the result says
	}
	out, err := r.Apply(ctx)
	if err != nil {
		return out, err
	}
	return out, s.KeepEntry(r, out.Entry)
}

// ifFree runs do with the config group's lock, and not when another command
// holds it.
func (s Station) ifFree(_ context.Context, do func() error) error {
	l, err := lockfile.Acquire(filepath.Join(s.Config().stateDir(), "lock"))
	if errors.Is(err, lockfile.ErrHeld) {
		return fmt.Errorf("%w: another config command is running", apply.ErrBusy)
	}
	if err != nil {
		return fmt.Errorf("station: %w", err)
	}
	defer func() { _ = l.Release() }()
	return do()
}
