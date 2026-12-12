package apply

import (
	"errors"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/render"
)

// What a run that is made again and again, with nobody there, is not to do:
// ask the same of Claude Code each time, or count as whole when it could not
// be asked.
func TestARunMadeAgainAndAgain(t *testing.T) {
	t.Parallel()
	p := entered(t, `{"language":"es"}`)
	refuses := true
	p.doctor.says = func(s string) []string {
		if refuses && strings.Contains(s, "ruki.exe") {
			return []string{"<file>: hooks"}
		}
		return nil
	}
	for i := range 3 {
		if r := p.apply(); r.Entry != EntryRefused {
			t.Errorf("%d: the entry: %v", i, r.Entry)
		}
		if i == 0 {
			p.doctor.files = nil
		}
	}
	if n := len(p.doctor.files); n > 0 {
		t.Errorf("with nothing changed, Claude Code was asked %d times more", n)
	}
	// Another build is asked about again; and one that could not be asked is
	// asked the next time.
	refuses = false
	p.doctor.build, p.doctor.err = "another", ErrNoDoctor
	if r := p.apply(); r.Entry != EntryRefused {
		t.Errorf("with nobody to ask: %v", r.Entry)
	}
	p.doctor.err = nil
	if r := p.apply(); r.Entry != EntryPut {
		t.Errorf("another build: %v", r.Entry)
	}

	p = newPlace(t, "", `{"language":"es"}`, "")
	p.apply()
	at, err := p.run.LastApplied()
	if err != nil || at.IsZero() {
		t.Fatalf("%v, %v", at, err)
	}
	p.declare(render.Profile, `{"language":"en"}`)
	p.doctor.err = ErrNoDoctor
	p.apply()
	if now, err := p.run.LastApplied(); err != nil || !now.Equal(at) {
		t.Errorf("one that could not ask ended whole: %v, %v, and was %v", now, err, at)
	}
	p.doctor.err = nil
	p.apply()
	if now, err := p.run.LastApplied(); err != nil || !now.After(at) {
		t.Errorf("one that could: %v, %v", now, err)
	}
}

// What an editor saves in a layer as a capture is about to go in is not
// written over: the run starts over with it.
func TestALayerSavedAsACaptureGoesIn(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.apply()
	p.app(`{"language":"fr"}`)
	n := 0
	p.steps = func(s string) error {
		if s == "layers" {
			if n++; n == 1 {
				p.declare(render.Profile, `{"language":"es","verbose":true}`)
			}
		}
		return nil
	}
	if _, err := p.run.Apply(t.Context()); err != nil {
		t.Errorf("the run: %v", err)
	}
	p.holds(p.layer(render.Profile), `{"language":"fr","verbose":true}`)
	p.holds(p.run.File, `{"language":"fr","verbose":true}`)
	// One that never rests is left.
	p.steps = func(s string) error {
		if s == "layers" {
			n++
			p.declare(render.Profile, `{"language":"fr","verbose":true,"x":"`+strings.Repeat("e", n)+`"}`)
		}
		return nil
	}
	p.app(`{"language":"pt","verbose":true}`)
	if _, err := p.run.Apply(t.Context()); !errors.Is(err, ErrBusy) {
		t.Errorf("a layer that never rests: %v", err)
	}
}
