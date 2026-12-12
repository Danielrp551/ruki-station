package apply

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/render"
)

const entryText = `{"type":"command","command":"ruki.exe","args":["notices"]}`

// entered is a place whose runs put the entry.
func entered(t *testing.T, profile string) *place {
	t.Helper()
	p := newPlace(t, "", profile, "")
	entry := entryText
	p.run.Entry, p.run.Policy.Ours = &entry, func(h string) bool { return strings.Contains(h, "ruki.exe") }
	return p
}

func (p *place) hasEntry(want bool) {
	p.t.Helper()
	has, err := p.run.HasEntry()
	if err != nil || has != want {
		p.t.Errorf("the entry is there: %v, %v", has, err)
	}
}

// A run puts the entry beside what it writes, or alone; puts it back three
// times a day, and goes on the next; and leaves it when there is nobody to
// check the file, or that one says no, the rest written all the same.
func TestARunPutsTheEntry(t *testing.T) {
	t.Parallel()
	p := entered(t, `{"language":"es"}`)
	if r := p.apply(); r.Entry != EntryPut || len(r.Wrote) != 1 {
		t.Errorf("a new file: %v, wrote %v", r.Entry, r.Wrote)
	}
	p.hasEntry(true)
	if r := p.apply(); r.Entry != EntryLeft || r.Copy != "" {
		t.Errorf("again: %v", r.Entry)
	}
	// An hour goes by at each apply. The first time it was not put back.
	for i := range 5 {
		p.app(`{"language":"es"}`)
		if r := p.apply(); (r.Entry == EntryPut) != (i < 3) || i >= 3 && r.Entry != EntryGoes || len(r.Captured) > 0 {
			t.Errorf("gone %d times: %v, captured %v", i+1, r.Entry, r.Captured)
		}
	}
	p.clock = p.clock.Add(20 * time.Hour)
	if r := p.apply(); r.Entry != EntryPut {
		t.Errorf("the next day: %v", r.Entry)
	}
	none := ""
	p.run.Entry = &none
	if r := p.apply(); r.Entry != EntryTaken {
		t.Errorf("off: %v", r.Entry)
	}
	p.hasEntry(false)

	for name, set := range map[string]func(p *place){
		"nobody to ask":  func(p *place) { p.run.Doctor = nil },
		"one that fails": func(p *place) { p.doctor.err = ErrNoDoctor },
		"one that refuses": func(p *place) {
			p.doctor.says = func(s string) []string {
				if strings.Contains(s, "ruki.exe") {
					return []string{"<file>: hooks"}
				}
				return nil
			}
		},
	} {
		p := entered(t, `{"language":"es"}`)
		p.app(`{"language":"es"}`)
		set(p)
		if r := p.apply(); r.Entry != EntryRefused {
			t.Errorf("%s: %v", name, r.Entry)
		}
		p.hasEntry(false)
		if _, err := p.run.PutEntry(t.Context(), false, nil); !errors.Is(err, ErrEntry) {
			t.Errorf("%s, put alone: %v", name, err)
		}
		p.hasEntry(false)
	}

	// Hooks written in another way are left, and the rest of the run stands.
	for _, odd := range []string{"null", "{}", `"x"`} {
		for _, entry := range []string{entryText, ""} {
			p := entered(t, `{"language":"es"}`)
			p.run.Entry = &entry
			p.app(`{"language":"es","hooks":{"SessionStart":` + odd + `}}`)
			p.apply()
			p.declare(render.Profile, `{"language":"en"}`)
			if r := p.apply(); r.Entry != EntryOdd || !strings.Contains(read(t, p.run.File), `"en"`) {
				t.Errorf("%s, with %q: %v, %s", odd, entry, r.Entry, read(t, p.run.File))
			}
			if _, err := p.run.PutEntry(t.Context(), false, nil); err == nil {
				t.Errorf("%s, with %q put alone: it ended well", odd, entry)
			}
		}
	}

	// A pass that found the file lost says nothing of the one before it.
	p = entered(t, `{"a":1,"b":2}`)
	p.apply()
	p.declare(render.Profile, `{"a":1,"b":3}`)
	p.app(`{"a":1,"b":2}`)
	p.steps = func(step string) error {
		if step == "file" {
			p.steps = nil
			p.app(`{}`)
		}
		return nil
	}
	if r := p.apply(); !r.Plan.Lost() || r.Entry != EntryLeft {
		t.Errorf("lost on the way: %v, %v", r.Plan.Gone, r.Entry)
	}
}

// Taken out of the very file it was put in, what is left is that file as it
// was, whatever its shape; out of one written since, all but the entry stays.
func TestTakenOutItIsTheSameFile(t *testing.T) {
	t.Parallel()
	for _, text := range []string{`{"a":1,"hooks":{}}`, `{"a":1,"hooks":{"SessionStart":[ ]}}`, "{\n}", "{ }\n", `{"hooks":{"Stop":[],"SessionStart":[]},"a":1}`, `{"a":1}`} {
		for _, since := range []bool{false, true} {
			p := entered(t, `{}`)
			p.app(text)
			r, err := p.run.PutEntry(t.Context(), false, nil)
			if err != nil || r.Entry != EntryPut {
				t.Fatalf("%q: %v, %v", text, r.Entry, err)
			}
			made, entry, none := &Made{Before: r.Copy, Entry: *p.run.Entry}, *p.run.Entry, ""
			if since {
				p.app(strings.Replace(read(t, p.run.File), "{", `{"new":1,`, 1))
			}
			p.clock = p.clock.Add(time.Hour)
			p.run.Entry = &none
			if r, err = p.run.PutEntry(t.Context(), false, made); err != nil || r.Entry != EntryTaken {
				t.Errorf("%q, taken out: %v, %v", text, r.Entry, err)
			}
			got := read(t, p.run.File)
			if !since && got != text || since && !strings.Contains(got, `"new":1`) || strings.Contains(got, "ruki.exe") {
				t.Errorf("%q, written since %v: %q", text, since, got)
			}
			p.run.Entry = &entry
		}
	}
	// Out of a file that is not there there is nothing to take.
	p, none := entered(t, `{}`), ""
	p.run.Entry = &none
	if r, err := p.run.PutEntry(t.Context(), false, nil); err != nil || r.Entry != EntryLeft {
		t.Errorf("with no file: %v, %v", r.Entry, err)
	}
}

// Put alone, it is written as a run writes: not where there is no file, not
// over what moves, and started over when it does.
func TestPutEntryAlone(t *testing.T) {
	t.Parallel()
	p := entered(t, `{"a":1}`)
	if _, err := p.run.PutEntry(t.Context(), false, nil); !errors.Is(err, ErrNoFile) {
		t.Errorf("with no file: %v", err)
	}
	p.app(`{"a":1,"mine":1}`)
	n := 0
	p.steps = func(step string) error {
		if step == "file" {
			if n++; n == 1 {
				p.app(`{"a":1,"mine":2}`)
			}
		}
		return nil
	}
	if r, err := p.run.PutEntry(t.Context(), false, nil); err != nil || r.Entry != EntryPut || n != 2 || read(t, r.Copy) != `{"a":1,"mine":2}` {
		t.Errorf("over one that moved: %+v, %v, %d times", r.Entry, err, n)
	}
	if got := read(t, p.run.File); !strings.Contains(got, `"mine":2`) || !strings.Contains(got, "ruki.exe") {
		t.Errorf("the file holds %s", got)
	}
	if p.run.Known() {
		t.Error("the profile is known by it")
	}
	// One that never is still is left.
	p.steps = func(step string) error {
		if step == "file" {
			n++
			p.app(`{"a":1,"mine":` + strings.Repeat("3", n) + `}`)
		}
		return nil
	}
	p.app(`{"a":1,"mine":3}`)
	if _, err := p.run.PutEntry(t.Context(), false, nil); !errors.Is(err, ErrBusy) {
		t.Errorf("over one that moves each time: %v", err)
	}
	p.steps = nil
	p.appAt(`{"a":1,"mine":4}`, p.clock)
	p.slept = 0
	if _, err := p.run.PutEntry(t.Context(), true, nil); err != nil || p.slept != 10*time.Second {
		t.Errorf("one just written: waited %s, %v", p.slept, err)
	}
	if err := os.WriteFile(p.run.File, []byte(`{"a":1,"mine":1,`), 0o600); err != nil {
		t.Fatal(err)
	}
	p.clock = p.clock.Add(time.Hour)
	if _, err := p.run.PutEntry(t.Context(), false, nil); !errors.Is(err, render.ErrDamaged) {
		t.Errorf("a damaged one: %v", err)
	}
	p.run.Entry = nil
	if _, err := p.run.PutEntry(t.Context(), false, nil); err == nil {
		t.Error("with no entry to put, it ended well")
	}
}
