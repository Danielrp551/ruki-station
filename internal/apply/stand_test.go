package apply

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/render"
)

// How a profile stands is said with nothing waited for, asked or changed.
func TestStand(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es","x":1}`, "")
	s, err := p.run.Stand()
	if err != nil || !s.Applied.IsZero() || len(s.Plan.Wrote) != 2 {
		t.Errorf("never applied: %+v, %v", s, err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(p.run.Dir)); len(entries) > 0 {
		t.Errorf("it left %v", entries)
	}
	p.apply()
	p.appAt(`{"language":"fr","x":2}`, p.clock) // being written
	p.declare(render.Profile, `{"language":"de","x":1}`)
	asked := len(p.doctor.files)
	s, err = p.run.Stand()
	if err != nil || s.Applied.IsZero() || len(s.Plan.Held) != 1 || len(s.Plan.Captures) != 1 || p.slept > 0 || len(p.doctor.files) != asked {
		t.Errorf("held %d, to publish %d, waited %s, %v", len(s.Plan.Held), len(s.Plan.Captures), p.slept, err)
	}
	p.app(`{`)
	if s, err = p.run.Stand(); !errors.Is(err, render.ErrDamaged) || s.Applied.IsZero() {
		t.Errorf("damaged: %v, %v", s.Applied, err)
	}
}

// What waits is shown by its name as it is now.
func TestShow(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.apply()
	p.app(`{"language":"fr","env":{"MY_TOKEN":"t"}}`)
	p.declare(render.Profile, `{"language":"de"}`)
	r := p.apply()
	for _, h := range r.Plan.Held {
		s, err := p.run.Show(t.Context(), h.ID())
		switch h.Pointer {
		case "/language":
			if err != nil || s.Live != `"fr"` || s.Declared != `"de"` || s.Why != render.BothChanged {
				t.Errorf("shown %+v, %v", s, err)
			}
		default:
			if !errors.Is(err, render.ErrSecret) || s.Live != "" || s.Name() != "/env/MY_TOKEN" {
				t.Errorf("a secret: %+v, %v", s, err)
			}
		}
	}
	// What stays here has its name too.
	p.run.Policy.Take = takeOf(r, render.TakeKeep, "/language")
	for _, h := range p.apply().Plan.Kept {
		if s, err := p.run.Show(t.Context(), h.ID()); err != nil || s.Live != `"fr"` || s.Why != render.HereOnly {
			t.Errorf("one kept: %+v, %v", s, err)
		}
	}
	p.app(`{"language":"it","env":{"MY_TOKEN":"t"}}`)
	if _, err := p.run.Show(t.Context(), takenID(r, "/language")); !errors.Is(err, ErrNoName) {
		t.Errorf("one that changed since: %v", err)
	}
}

func takenID(r Result, ptr string) string {
	for id := range takeOf(r, render.TakeLive, ptr) {
		return id
	}
	return ""
}

// A profile that had a file of its own before any look is told.
func TestFirstOver(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	is := func(want bool, what string) {
		t.Helper()
		if got, err := p.run.FirstOver(); err != nil || got != want {
			t.Errorf("%s: %v, %v", what, got, err)
		}
	}
	is(false, "with no file")
	p.app(`{"x":1}`)
	is(true, "with one of its own")
	p.apply()
	is(false, "once looked at")
	if err := os.Remove(filepath.Join(p.run.Dir, "state.json")); err != nil {
		t.Fatal(err)
	}
	is(false, "with what was remembered gone")
}

// A layer a person left out of form is read as the next cycle writes it, and
// a capture keeps what they wrote.
func TestALayerEditedByHand(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.apply()
	const byHand = "\xef\xbb\xbf{ \"x\": 1,\r\n\t\"language\": \"es\" }"
	if err := os.WriteFile(p.layer(render.Profile), []byte(byHand), 0o600); err != nil {
		t.Fatal(err)
	}
	p.app(`{"language":"fr"}`)
	p.apply()
	p.holds(p.run.File, `{"language":"fr","x":1}`)
	p.holds(p.layer(render.Profile), `{"language":"fr","x":1}`)
	data, err := os.ReadFile(p.layer(render.Profile))
	if err != nil || !decl.IsNormal(p.run.layerPaths()[render.Profile], data) {
		t.Errorf("the layer is left as %q, %v", data, err)
	}
}

// Only a program the system runs itself is named by its file.
func TestNative(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := (Claude{Exe: exe}).Native(); err != nil {
		t.Errorf("this program: %v", err)
	}
	dir := t.TempDir()
	for name, text := range map[string]string{"script": "#!/bin/sh\nexec node cli.js\n", "empty": "", "claude.cmd": "@node cli.js %*"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := (Claude{Exe: path}).Native(); !errors.Is(err, ErrNoDoctor) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := (Claude{Exe: filepath.Join(dir, "none")}).Native(); !errors.Is(err, ErrNoDoctor) {
		t.Errorf("none there: %v", err)
	}
}
