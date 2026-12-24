package apply

import (
	"strings"
	"testing"
	"time"
)

const talkText = `{"type":"command","command":"ruki.exe","args":["notices","--talk"]}`

// The conversations' handlers go into the hooks of a prompt, of a /compact
// asked for, and of a session's end, beside the notices' (research 79):
// checked with Claude Code as the notices' is, found as this program's own,
// and taken out alone, or with the notices', the file as it was.
func TestTheConversationsHandlers(t *testing.T) {
	t.Parallel()
	p := entered(t, `{"language":"es"}`)
	talk := talkText
	p.run.Talk = &talk
	p.app(`{"language":"es","hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"mine.exe"}]}]}}`)
	before := read(t, p.run.File)
	r, err := p.run.PutEntry(t.Context(), false, nil)
	if err != nil || r.Entry != EntryPut {
		t.Fatalf("%v, %v", r.Entry, err)
	}
	got := read(t, p.run.File)
	for _, want := range []string{`"SessionStart"`, `"UserPromptSubmit"`, `"PreCompact"`, `"matcher": "manual"`, `"SessionEnd"`, "mine.exe"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
	}
	if strings.Count(got, `"--talk"`) != 3 || strings.Count(got, "ruki.exe") != 4 {
		t.Errorf("the file holds %s", got)
	}
	// Claude Code was asked of the file with them.
	if n := len(p.doctor.files); n == 0 || !strings.Contains(p.doctor.files[n-1], "--talk") && !strings.Contains(p.doctor.files[0], "--talk") {
		t.Errorf("Claude Code was asked of %v", p.doctor.files)
	}
	p.hasEntry(true)
	if r, err := p.run.PutEntry(t.Context(), false, nil); err != nil || r.Entry != EntryLeft {
		t.Errorf("again: %v, %v", r.Entry, err)
	}
	// The conversations' alone taken out: the notices' stays.
	none := ""
	p.run.Talk = &none
	p.clock = p.clock.Add(time.Hour)
	if r, err := p.run.PutEntry(t.Context(), false, nil); err != nil || r.Entry != EntryTaken {
		t.Errorf("taken out: %v, %v", r.Entry, err)
	}
	if got := read(t, p.run.File); strings.Contains(got, "--talk") || !strings.Contains(got, "ruki.exe") || !strings.Contains(got, "mine.exe") || strings.Contains(got, "PreCompact") {
		t.Errorf("the file holds %s", got)
	}
	// Put again, then all taken out of the very file it made: as it was.
	p.run.Talk = &talk
	p.clock = p.clock.Add(time.Hour)
	if _, err := p.run.PutEntry(t.Context(), false, nil); err != nil {
		t.Fatal(err)
	}
	p.run.Entry, p.run.Talk = &none, &none
	p.clock = p.clock.Add(time.Hour)
	if r, err := p.run.PutEntry(t.Context(), false, nil); err != nil || r.Entry != EntryTaken {
		t.Errorf("all taken out: %v, %v", r.Entry, err)
	}
	p.hasEntry(false)
	if got := read(t, p.run.File); got != before {
		t.Errorf("the file holds %s, was %s", got, before)
	}
}

// A file that had the notices' entry first, then the conversations': taken
// out of it, nothing of either stays, though the copy the second kept has the
// first's (the before of Made is not as the run wants it).
func TestTakenOutOfTwoInstallsNothingStays(t *testing.T) {
	t.Parallel()
	p := entered(t, `{}`)
	p.app(`{"a":1}`)
	if r, err := p.run.PutEntry(t.Context(), false, nil); err != nil || r.Entry != EntryPut {
		t.Fatalf("%v, %v", r.Entry, err)
	}
	talk := talkText
	p.run.Entry, p.run.Talk = nil, &talk
	p.clock = p.clock.Add(time.Hour)
	r, err := p.run.PutEntry(t.Context(), false, nil)
	if err != nil || r.Entry != EntryPut {
		t.Fatalf("%v, %v", r.Entry, err)
	}
	made := &Made{Before: r.Copy, Talk: talk}
	none := ""
	p.run.Entry, p.run.Talk = &none, &none
	p.clock = p.clock.Add(time.Hour)
	if r, err := p.run.PutEntry(t.Context(), false, made); err != nil || r.Entry != EntryTaken {
		t.Errorf("taken out: %v, %v", r.Entry, err)
	}
	if got := read(t, p.run.File); strings.Contains(got, "ruki.exe") {
		t.Errorf("the file holds %s", got)
	}
}

// A run whose talk is off takes the handlers out, and one that leaves them
// (nil) does nothing to them.
func TestARunLeavesOrTakesTheConversationsHandlers(t *testing.T) {
	t.Parallel()
	p := entered(t, `{"language":"es"}`)
	talk := talkText
	p.run.Talk = &talk
	if r := p.apply(); r.Entry != EntryPut || !strings.Contains(read(t, p.run.File), "--talk") {
		t.Fatalf("%v: %s", r.Entry, read(t, p.run.File))
	}
	p.run.Talk = nil
	if r := p.apply(); r.Entry != EntryLeft || !strings.Contains(read(t, p.run.File), "--talk") {
		t.Errorf("left: %v: %s", r.Entry, read(t, p.run.File))
	}
	none := ""
	p.run.Talk = &none
	if r := p.apply(); r.Entry != EntryTaken || strings.Contains(read(t, p.run.File), "--talk") || !strings.Contains(read(t, p.run.File), "ruki.exe") {
		t.Errorf("off: %v: %s", r.Entry, read(t, p.run.File))
	}
}

// With the notices off and the conversations' hooks on, a file a session
// keeps writing back without them gets them back three times a day, and is
// left after (S13; the review of 15c, F6).
func TestTheConversationsHandlersArePutBackThreeTimesADay(t *testing.T) {
	t.Parallel()
	p := entered(t, `{"language":"es"}`)
	none, talk := "", talkText
	p.run.Entry, p.run.Talk = &none, &talk
	if r := p.apply(); r.Entry != EntryPut {
		t.Fatalf("a new file: %v", r.Entry)
	}
	if r := p.apply(); r.Entry != EntryLeft {
		t.Fatalf("again: %v", r.Entry)
	}
	for i := range 5 {
		p.app(`{"language":"es"}`)
		if r := p.apply(); (r.Entry == EntryPut) != (i < 3) || i >= 3 && r.Entry != EntryGoes {
			t.Errorf("gone %d times: %v", i+1, r.Entry)
		}
	}
}

// The conversations' handlers to take out go even when the notices' entry,
// to be put back, cannot be: nobody to ask, Claude Code refuses it, or put
// back three times today already (the review of 15c, G3).
func TestWhatIsTakenOutGoesWhenThePuttingDoesNot(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(p *place){
		"nobody to ask": func(p *place) { p.run.Doctor = nil },
		"refused": func(p *place) {
			p.doctor.says = func(s string) []string {
				if strings.Contains(s, "ruki.exe") {
					return []string{"<file>: hooks"}
				}
				return nil
			}
		},
		"put back three times today": func(p *place) {
			for range 3 {
				p.app(`{"language":"es"}`)
				if r := p.apply(); r.Entry != EntryPut {
					t.Fatalf("put back: %v", r.Entry)
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := entered(t, `{"language":"es"}`)
			talk, none := talkText, ""
			p.run.Talk = &talk
			if r := p.apply(); r.Entry != EntryPut {
				t.Fatalf("%v", r.Entry)
			}
			set(p)
			// A session writes back a copy with the talk hooks and not the
			// notices' entry; the talk hooks are off now.
			p.app(`{"language":"es","hooks":{"UserPromptSubmit":[{"hooks":[` + talkText + `]}]}}`)
			p.run.Talk = &none
			r := p.apply()
			if r.Entry != EntryRefused && r.Entry != EntryGoes {
				t.Fatalf("%v", r.Entry)
			}
			if got := read(t, p.run.File); strings.Contains(got, "--talk") {
				t.Fatalf("the file holds %s", got)
			}
		})
	}
}
