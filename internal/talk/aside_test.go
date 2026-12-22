package talk

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Step 15b2a (research 76; review 77): a silent end set aside.

// labLine is a line of a conversation as the lab found Claude Code 2.1.354
// writes it (research 76, T27 to T38): fields over a type.
func labLine(kind string, fields map[string]any) []byte {
	o := map[string]any{"type": kind, "sessionId": conv}
	for k, v := range fields {
		o[k] = v
	}
	b, _ := json.Marshal(o)
	return append(b, '\n')
}

// node is a line of the chain of messages of kind (a system line's subtype,
// or "meta" for a meta user line), naming parent.
func node(kind, uuid, parent string, at time.Time) []byte {
	return nodeOf(kind, uuid, parent, "x", at)
}

// nodeOf is node, with what the line holds.
func nodeOf(kind, uuid, parent, content string, at time.Time) []byte {
	f := map[string]any{"uuid": uuid, "parentUuid": parent, "timestamp": at.UTC().Format(time.RFC3339Nano), "isSidechain": false}
	switch kind {
	case "meta":
		f["isMeta"] = true
		f["message"] = map[string]any{"role": "user", "content": content}
		return labLine("user", f)
	case "attachment":
		f["attachment"] = map[string]any{"type": "hook_success"}
		return labLine("attachment", f)
	}
	f["subtype"] = kind
	f["level"] = "info"
	f["content"] = content
	return labLine("system", f)
}

// leaving is what leaving an old window with /exit writes (T27).
func leaving() []byte {
	return slices.Concat(labLine("cost-state", nil), labLine("mode", map[string]any{"mode": "normal"}),
		labLine("permission-mode", map[string]any{"permissionMode": "default"}), labLine("api-request-route", nil), labLine("cost-state", nil))
}

// names are the lines /rename writes.
func names(name string) []byte {
	return slices.Concat(labLine("custom-title", map[string]any{"customTitle": name}), labLine("agent-name", map[string]any{"agentName": name}))
}

// renamed is what a /rename in an old window that read up to parent writes,
// and leaving it after (T29, as x13 found it).
func renamed(name, parent string) []byte {
	return slices.Concat(names(name), labLine("api-request-route", nil),
		nodeOf("local_command", "lc1"+name, parent, "<command-name>/rename</command-name>\n            <command-message>rename</command-message>\n            <command-args>"+name+"</command-args>", at(20)),
		nodeOf("local_command", "lc2"+name, "lc1"+name, "<local-command-stdout>Session renamed to: "+name+"</local-command-stdout>", at(20)),
		nodeOf("meta", "lm"+name, "lc2"+name, "<system-reminder>\nThe user named this session \""+name+"\".\n</system-reminder>", at(20)),
		labLine("cost-state", nil), talkLine("leaf", "", "lm"+name, ""), leaving()[len(labLine("cost-state", nil)):])
}

// stopped is what a prompt stopped by a hook in an old window that read up to
// parent writes, its line id, and leaving it after (T37).
func stopped(id, parent string) []byte {
	return slices.Concat(node("informational", id, parent, at(21)), labLine("cost-state", nil), talkLine("leaf", "", id, ""), leaving()[len(labLine("cost-state", nil)):])
}

// oldWindow sets up a conversation that a began (base), that b took and went
// on with (p, said), while a window of a's, opened on base, was left with
// tail: a's file is base + tail, b's base + p, both closed a while, both cut.
func oldWindow(t *testing.T, tail []byte) (a, b *machine, rel string, base, p []byte) {
	t.Helper()
	return oldWindowWith(t, slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1))), tail)
}

// oldWindowWith is oldWindow with base given.
func oldWindowWith(t *testing.T, base, tail []byte) (a, b *machine, rel string, _, p []byte) {
	t.Helper()
	root := t.TempDir()
	a, b = newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel = project + "/" + conv + ".jsonl"
	write(t, a.path(rel), base)
	a.cut(t)
	write(t, b.path(rel), base)
	age(t, b.path(rel))
	b.cut(t)
	p = slices.Concat(stamped("user", "u2", "a1", at(2)), stamped("assistant", "a2", "u2", at(3)))
	appendTo(t, b.path(rel), p)
	age(t, b.path(rel))
	b.cut(t)
	appendTo(t, a.path(rel), tail)
	age(t, a.path(rel))
	a.cut(t)
	return a, b, rel, base, p
}

// leftBeside tells what a turn left beside the conversation's file.
func leftBeside(t *testing.T, m *machine, rel string) []string {
	t.Helper()
	var out []string
	for _, suffix := range []string{asideSuffix, newSuffix} {
		if _, err := os.Lstat(m.path(rel) + suffix); err == nil {
			out = append(out, suffix)
		}
	}
	came, err := moved(m.path(rel))
	if err != nil {
		t.Fatal(err)
	}
	return append(out, came...)
}

// copied is what m keeps of the tails it set aside.
func copied(t *testing.T, m *machine) [][]byte {
	t.Helper()
	var out [][]byte
	_ = filepath.WalkDir(filepath.Join(m.home, "aside"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, read(t, p))
		}
		return nil
	})
	return out
}

// A window left on one machine after the other went on (T27), a local
// command there (T29), a prompt stopped by a hook (T37), a /clear: the silent
// end is set aside, its tail kept, and the file made the other's; nothing of
// it is sent again, and the conversation goes on following both ways.
func TestASilentEndIsSetAside(t *testing.T) {
	for name, tail := range map[string][]byte{
		"left":                               leaving(),
		"cleared":                            labLine("cost-state", nil),
		"renamed":                            renamed("Old window", "a1"),
		"stopped prompt":                     stopped("si1", "a1"),
		"a local command, as written before": slices.Concat(talkLine("command", "oc1", "a1", at(20).Format(time.RFC3339)), leaving()),
		"attachments":                        slices.Concat(node("attachment", "h1", "a1", at(22)), node("stop_hook_summary", "h2", "h1", at(22)), node("turn_duration", "h3", "h2", at(22)), leaving()),
		// What a real conversation by Remote Control writes as it ends: control
		// lines that hold no words.
		"control lines of real use": slices.Concat(labLine("atis-latch", map[string]any{"atis": "x"}),
			labLine("bridge-session", map[string]any{"bridgeSessionId": "b", "lastSequenceNum": 3}),
			labLine("data-flow-records", map[string]any{"records": []any{map[string]any{"response_id": "r"}}, "v": 1}),
			labLine("session-owner", map[string]any{"via": "x"}), leaving()),
	} {
		t.Run(name, func(t *testing.T) {
			a, b, rel, base, _ := oldWindow(t, tail)
			r := a.runPlace(t)
			if r.SetAside != 1 || r.SetAsideBytes != int64(len(tail)) || len(r.SetAsideFiles) != 1 || r.Alike != 1 || len(r.Forks) != 1 || r.Forks[0].Would != "silent end set aside" {
				t.Fatalf("%+v", r)
			}
			if !bytes.Equal(read(t, a.path(rel)), read(t, b.path(rel))) {
				t.Fatalf("not the other machine's: %q", read(t, a.path(rel)))
			}
			if got := copied(t, a); len(got) != 1 || !bytes.Equal(got[0], tail) {
				t.Fatalf("the tail kept: %q", got)
			}
			if left := leftBeside(t, a, rel); len(left) != 0 {
				t.Fatalf("left beside: %v", left)
			}
			if _, err := os.Stat(filepath.Join(a.home, "writing.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("the note stays")
			}
			if cr := a.cut(t); cr.Pieces != 0 || len(cr.Anew) != 0 {
				t.Fatalf("sent again: %+v", cr)
			}
			sight := inSight(read(t, a.path(rel)))
			for _, id := range []string{"u1", "a1", "u2", "a2"} {
				if !sight[id] {
					t.Fatalf("%s is out of sight", id)
				}
			}
			// Both alike, and the end stays: nothing more is done.
			if r := a.runPlace(t); r.Alike != 1 || r.SetAside != 0 || r.Added != 0 {
				t.Fatalf("again: %+v", r)
			}
			r = b.runPlace(t)
			if want := map[bool]int{true: 1}[name == "renamed"]; r.Alike != 1 || r.Added != 0 || len(r.NotAdded) != 0 || len(r.NamesCarried) != want {
				t.Fatalf("the other machine: %+v", r)
			}
			if name == "renamed" {
				// The name given in the old window comes back with the other
				// machine's next piece (D15b2-2).
				age(t, b.path(rel))
				b.cut(t)
				if r := a.runPlace(t); r.Added != 1 || len(r.ChainFails) != 0 || readLinks(read(t, a.path(rel)), false).Title != "Old window" {
					t.Fatalf("the name: %+v", r)
				}
			}
			// What a says next goes to b, and back.
			appendTo(t, a.path(rel), stamped("user", "u3", "a2", at(30)))
			age(t, a.path(rel))
			a.cut(t)
			if r := b.runPlace(t); r.Added != 1 || len(r.ChainFails) != 0 || r.ChainChecks == 0 {
				t.Fatalf("what a said next: %+v", r)
			}
			appendTo(t, b.path(rel), stamped("assistant", "a3", "u3", at(31)))
			age(t, b.path(rel))
			b.cut(t)
			if r := a.runPlace(t); r.Added != 1 || len(r.ChainFails) != 0 {
				t.Fatalf("what b said next: %+v", r)
			}
			if !bytes.Equal(read(t, a.path(rel)), read(t, b.path(rel))) || !bytes.HasPrefix(read(t, a.path(rel)), base) {
				t.Fatal("the two machines' files are not alike")
			}
		})
	}
}

// Placing off, nothing is set aside: it is said what would be.
func TestNothingIsSetAsideWithPlacingOff(t *testing.T) {
	a, _, rel, base, _ := oldWindow(t, leaving())
	r := a.runShadow(t)
	if r.SetAside != 0 || len(r.Forks) != 1 || r.Forks[0].Would != "silent end set aside" || r.Forks[0].Keeper != machineB {
		t.Fatalf("%+v", r)
	}
	if !bytes.Equal(read(t, a.path(rel)), slices.Concat(base, leaving())) {
		t.Fatal("written into")
	}
}

// big asks for a conversation longer than the bytes the cutter reads again.
var big = []byte("big")

// Each condition alone keeps the silent end where it is, and says why
// (research 76, when): every condition of 15b1, the tail of a kind not known
// to be silent, the bytes before where it parts changed.
func TestEachConditionAloneKeepsTheSilentEnd(t *testing.T) {
	cases := []struct {
		name string
		tail []byte
		// set breaks one condition; it returns the shadow to run.
		set func(t *testing.T, a, b *machine, rel string) Shadow
		why string
	}{
		{"open here", nil, func(t *testing.T, a, b *machine, rel string) Shadow { return a.placer(conv) }, whyOpen},
		{"open in the last two minutes", nil, func(t *testing.T, a, b *machine, rel string) Shadow {
			if _, err := a.placer(conv).Run(); err != nil {
				t.Fatal(err)
			}
			return a.placer()
		}, whyLately},
		{"opened right before it is renamed", nil, func(t *testing.T, a, b *machine, rel string) Shadow {
			s := a.placer()
			looks := 0
			s.Open = func() (map[string]bool, error) {
				looks++
				if looks > 1 {
					return map[string]bool{conv: true}, nil
				}
				return map[string]bool{}, nil
			}
			return s
		}, whyOpen},
		{"in doubt", nil, func(t *testing.T, a, b *machine, rel string) Shadow {
			s := a.placer()
			s.Open = func() (map[string]bool, error) { return nil, errors.New("a registration does not read") }
			return s
		}, whyDoubt},
		{"in doubt at the turn before", nil, func(t *testing.T, a, b *machine, rel string) Shadow {
			s := a.placer()
			s.Open = func() (map[string]bool, error) { return nil, errors.New("a registration does not read") }
			if _, err := s.Run(); err != nil {
				t.Fatal(err)
			}
			return a.placer()
		}, whyDoubt},
		{"written in the last minute", nil, func(t *testing.T, a, b *machine, rel string) Shadow {
			now := time.Now()
			if err := os.Chtimes(a.path(rel), now, now); err != nil {
				t.Fatal(err)
			}
			a.cut(t)
			return a.placer()
		}, whyTouched},
		{"a writing waits in it", nil, func(t *testing.T, a, b *machine, rel string) Shadow {
			if err := (notes{Files: []note{{File: rel}}}).save(filepath.Join(a.home, "writing.json")); err != nil {
				t.Fatal(err)
			}
			return a.placer()
		}, whyNoted},
		{"the disk at its floor", nil, func(t *testing.T, a, b *machine, rel string) Shadow {
			s := a.placer()
			s.Free = func(string) (uint64, error) { return 1 << 30, nil }
			s.Floor = 1 << 30
			return s
		}, whyNoRoom},
		{"the disk's free space cannot be read", nil, func(t *testing.T, a, b *machine, rel string) Shadow {
			s := a.placer()
			s.Free = func(string) (uint64, error) { return 1 << 50, errors.New("refused") }
			return s
		}, whyNoFree},
		{"past the turn's eighth minute", nil, func(t *testing.T, a, b *machine, rel string) Shadow {
			s := a.placer()
			s.WriteUntil = time.Now().Add(-time.Second)
			return s
		}, whyLate},
		{"no folder to set it aside in", nil, func(t *testing.T, a, b *machine, rel string) Shadow {
			s := a.placer()
			s.AsideDir = ""
			return s
		}, whyNoAside},
		{"a line of a kind not known to be silent", slices.Concat(leaving(), labLine("queue-operation", map[string]any{"operation": "enqueue", "content": "words"})), nil, whyLoud},
		// A prompt queued while Claude was busy, never answered: words, though
		// in an attachment and so never said.
		{"a prompt queued as an attachment", slices.Concat(labLine("attachment", map[string]any{"uuid": "q1", "parentUuid": "a1",
			"attachment": map[string]any{"type": "queued_command", "prompt": "words"}}), leaving()), nil, whyLoud},
		{"an attachment of a kind not known", slices.Concat(labLine("attachment", map[string]any{"uuid": "q1", "parentUuid": "a1",
			"attachment": map[string]any{"type": "a_kind_to_come"}}), leaving()), nil, whyLoud},
		{"a line that does not read", slices.Concat(leaving(), []byte("{not json\n")), nil, whyLoud},
		{"a compaction", slices.Concat(node("compact_boundary", "cb", "a1", at(20)), leaving()), nil, whyLoud},
		{"a line of a control kind that is a message", slices.Concat(leaving(), labLine("cost-state", map[string]any{"uuid": "x1", "parentUuid": "a1"})), nil, whyLoud},
		{"the bytes before where it parts changed", big, func(t *testing.T, a, b *machine, rel string) Shadow {
			p := a.path(rel)
			info, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			f, err := os.OpenFile(p, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteAt([]byte("HELLO"), int64(bytes.Index(read(t, p), []byte("hello u1")))); err != nil {
				t.Fatal(err)
			}
			_ = f.Close()
			if err := os.Chtimes(p, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			return a.placer()
		}, whyBefore},
		{"something set aside under its other name already", nil, func(t *testing.T, a, b *machine, rel string) Shadow {
			write(t, a.path(rel)+asideSuffix, []byte("kept\n"))
			return a.placer()
		}, whyAsideThere},
		{"something moved beside it already", nil, func(t *testing.T, a, b *machine, rel string) Shadow {
			write(t, a.path(rel)+cameSuffix+"1", []byte("kept\n"))
			return a.placer()
		}, whyAsideThere},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tail, base := c.tail, []byte(nil)
			if bytes.Equal(tail, big) {
				// What is changed is before the last 64 KB the cutter reads
				// again: only the bytes before where it parts tell it.
				tail, base = nil, slices.Concat(stamped("user", "u1", "", at(0)), labLine("cost-state", map[string]any{"pad": strings.Repeat("x", 70<<10)}),
					stamped("assistant", "a1", "u1", at(1)))
			}
			if tail == nil {
				tail = leaving()
			}
			if base == nil {
				base = slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
			}
			a, b, rel, _, _ := oldWindowWith(t, base, tail)
			s := a.placer()
			if c.set != nil {
				s = c.set(t, a, b, rel)
			}
			before := read(t, a.path(rel))
			r, err := s.Run()
			if err != nil {
				t.Fatal(err)
			}
			if r.SetAside != 0 || r.NotAdded[c.why] != 1 {
				t.Fatalf("want %q: %+v", c.why, r)
			}
			if got := read(t, a.path(rel)); !bytes.Equal(got, before) {
				t.Fatalf("written into: %q", got)
			}
			if c.why != whyAsideThere && len(leftBeside(t, a, rel)) != 0 {
				t.Fatalf("left beside: %v", leftBeside(t, a, rel))
			}
			if c.name == "something set aside under its other name already" && (len(r.Problems) != 1 || !strings.Contains(r.Problems[0], a.path(rel)+asideSuffix)) {
				t.Fatalf("the file kept is not named: %q", r.Problems)
			}
			if c.name == "something moved beside it already" && (len(r.Problems) != 1 || !strings.Contains(r.Problems[0], a.path(rel)+cameSuffix+"1") || strings.Contains(r.Problems[0], asideSuffix)) {
				t.Fatalf("what is there is not named: %q", r.Problems)
			}
			if c.why == whyLoud || c.why == whyBefore {
				// Said, once.
				if len(r.Problems) != 1 {
					t.Fatalf("not said: %+v", r.Problems)
				}
			}
		})
	}
}

// A Claude Code that had read the file before it was renamed aside writes by
// its name, in a new file that holds only what it wrote (T32): nothing is
// placed, both are kept, it is said, and once it is closed the two are put
// together as Claude Code would have had them; then it is looked at again.
func TestTheNameThatCameBackIsPutTogether(t *testing.T) {
	a, b, rel, base, _ := oldWindow(t, leaving())
	late := labLine("cost-state", map[string]any{"late": true})
	s := a.placer()
	s.testHook = func(step, path string) {
		if step == "aside-renamed" {
			write(t, path, late)
		}
	}
	r, err := s.Run()
	if err != nil || r.SetAside != 0 || r.NotAdded[whyCameBack] != 1 || len(r.Problems) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if !bytes.Equal(read(t, a.path(rel)), late) || !bytes.Equal(read(t, a.path(rel)+asideSuffix), slices.Concat(base, leaving())) {
		t.Fatal("both are not kept")
	}
	// The cutter leaves it alone while the note waits.
	if cr := a.cut(t); cr.Pieces != 0 || len(cr.Noted) != 1 {
		t.Fatalf("%+v", cr)
	}
	// Written a moment ago: it waits.
	if fr := a.forward(t); len(fr.Waiting) != 1 || !strings.Contains(fr.Waiting[0], whyTouched) {
		t.Fatalf("%+v", fr)
	}
	age(t, a.path(rel))
	if fr := a.forward(t); len(fr.Dropped) != 1 || !strings.Contains(fr.Dropped[0], "put together") {
		t.Fatalf("%+v", fr)
	}
	if !bytes.Equal(read(t, a.path(rel)), slices.Concat(base, leaving(), late)) || len(leftBeside(t, a, rel)) != 0 {
		t.Fatalf("not put together: %q", read(t, a.path(rel)))
	}
	// What it wrote is cut as this machine's, its file read whole once.
	if cr := a.cut(t); cr.Pieces != 1 || cr.Bytes != int64(len(late)) || len(cr.Anew) != 0 {
		t.Fatalf("%+v", cr)
	}
	// Silent still: set aside at the next turn.
	age(t, a.path(rel))
	a.cut(t)
	if r := a.runPlace(t); r.SetAside != 1 || !bytes.Equal(read(t, a.path(rel)), read(t, b.path(rel))) {
		t.Fatalf("%+v", r)
	}
}

// A turn stopped at each step of setting a silent end aside, then the next
// turn: it goes forward from what is on disk, never back; nothing of it is
// sent as this machine's; and it ends with the other machine's file, the tail
// kept, nothing left beside.
func TestATurnStoppedAtEachStepOfSettingAsideGoesForward(t *testing.T) {
	for _, step := range []string{"aside-noted", "aside-copied", "aside-renamed", "aside-made", "aside-made, zeros", "aside-placed", "aside-removed", "aside-save"} {
		t.Run(step, func(t *testing.T) {
			a, b, rel, _, _ := oldWindow(t, renamed("Old", "a1"))
			at, zeros := strings.CutSuffix(step, ", zeros")
			cutAt(t, a.placer(), at)
			if zeros {
				made := a.path(rel) + newSuffix
				write(t, made, make([]byte, len(read(t, made))))
			}
			a.forward(t)
			if cr := a.cut(t); cr.Pieces != 0 || len(cr.Anew) != 0 {
				t.Fatalf("sent as this machine's: %+v", cr)
			}
			age(t, a.path(rel))
			a.cut(t)
			r := a.runPlace(t)
			if r.Alike != 1 {
				t.Fatalf("%+v", r)
			}
			if !bytes.Equal(read(t, a.path(rel)), read(t, b.path(rel))) {
				t.Fatalf("not the other machine's: %q", read(t, a.path(rel)))
			}
			if left := leftBeside(t, a, rel); len(left) != 0 {
				t.Fatalf("left beside: %v", left)
			}
			if got := copied(t, a); len(got) != 1 || !bytes.Equal(got[0], renamed("Old", "a1")) {
				t.Fatalf("the tail kept: %q", got)
			}
			if _, err := os.Stat(filepath.Join(a.home, "writing.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("the note stays")
			}
			if cr := a.cut(t); cr.Pieces != 0 {
				t.Fatalf("%+v", cr)
			}
		})
	}
}

// Renamed aside, and open before the end is made: it is put back under its
// name as it was, never left out of Claude Code's folder while it waits
// (review of 15b2a, 5); a later turn, closed, sets it aside.
func TestOneOpenedAsItIsSetAsideIsPutBack(t *testing.T) {
	a, b, rel, base, _ := oldWindow(t, leaving())
	s := a.placer()
	opened := false
	s.Open = func() (map[string]bool, error) {
		if opened {
			return map[string]bool{conv: true}, nil
		}
		return map[string]bool{}, nil
	}
	s.testHook = func(step, _ string) {
		if step == "aside-renamed" {
			opened = true
		}
	}
	r, err := s.Run()
	if err != nil || r.SetAside != 0 || r.NotAdded[whyOpen] != 1 || len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "put back") {
		t.Fatalf("%+v %v", r, err)
	}
	if !bytes.Equal(read(t, a.path(rel)), slices.Concat(base, leaving())) || len(leftBeside(t, a, rel)) != 0 {
		t.Fatal("not put back as it was")
	}
	if _, err := os.Stat(filepath.Join(a.home, "writing.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the note stays")
	}
	if cr := a.cut(t); cr.Pieces != 0 || len(cr.Anew) != 0 {
		t.Fatalf("%+v", cr)
	}
	// Seen open: for two minutes after it is first seen closed, it waits.
	if r, err := a.later(3 * time.Minute).Run(); err != nil || r.SetAside != 0 || r.NotAdded[whyLately] != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err := a.later(6 * time.Minute).Run(); err != nil || r.SetAside != 1 || !bytes.Equal(read(t, a.path(rel)), read(t, b.path(rel))) {
		t.Fatalf("%+v %v", r, err)
	}
}

// later is m's placer, its clock d ahead.
func (m *machine) later(d time.Duration) Shadow {
	s := m.placer()
	s.Now = func() time.Time { return time.Now().Add(d) }
	return s
}

// Renamed aside, then what is open cannot be told: the file is put back under
// its name, and stays in Claude Code's folder for as long as the doubt lasts
// (the review's probe 3).
func TestADoubtAfterTheRenameLeavesItInSight(t *testing.T) {
	a, _, rel, base, _ := oldWindow(t, leaving())
	cutAt(t, a.placer(), "aside-renamed")
	doubt := func() Shadow {
		s := a.placer()
		s.Open = func() (map[string]bool, error) { return nil, errors.New("a registration does not read") }
		return s
	}
	fr, err := doubt().Forward()
	if err != nil || len(fr.Dropped) != 1 || !strings.Contains(fr.Dropped[0], whyDoubt+putBack) {
		t.Fatalf("%+v %v", fr, err)
	}
	if !bytes.Equal(read(t, a.path(rel)), slices.Concat(base, leaving())) || len(leftBeside(t, a, rel)) != 0 {
		t.Fatal("not put back as it was")
	}
	r, err := doubt().Run()
	if err != nil || r.NotAdded[whyDoubt] != 1 || len(r.NotPlaced) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := os.Stat(a.path(rel)); err != nil {
		t.Fatal("not in Claude Code's folder while in doubt")
	}
}

// A line Claude Code wrote just before the file was renamed aside is in it:
// nothing is placed, the file is put back under its name, and the line stays
// in sight there and is cut (review of 15b2a, 3; the probe 2).
func TestALineWrittenAsItIsRenamedAsideStaysInSight(t *testing.T) {
	a, _, rel, base, _ := oldWindow(t, leaving())
	words := stamped("user", "late1", "a1", at(50))
	s := a.placer()
	s.testHook = func(step, path string) {
		if step == "aside-renamed" {
			appendTo(t, path+asideSuffix, words)
		}
	}
	r, err := s.Run()
	if err != nil || r.SetAside != 0 || r.NotAdded[whyWrittenAside] != 1 || len(r.Problems) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	got := read(t, a.path(rel))
	if !bytes.Equal(got, slices.Concat(base, leaving(), words)) || !inSight(got)["late1"] || len(leftBeside(t, a, rel)) != 0 {
		t.Fatalf("%q", got)
	}
	if cr := a.cut(t); cr.Pieces != 1 || cr.Bytes != int64(len(words)) || len(cr.Anew) != 0 {
		t.Fatalf("not cut as it should: %+v", cr)
	}
}

// Putting back never takes the place of a file under the name: a Claude Code
// that wrote by its name as the end was made keeps what it wrote, and the two
// are put together once it is closed (review of 15b2a, 4).
func TestPuttingBackNeverReplaces(t *testing.T) {
	a, _, rel, base, _ := oldWindow(t, leaving())
	late := labLine("cost-state", map[string]any{"late": true})
	s := a.placer()
	opened := false
	s.Open = func() (map[string]bool, error) {
		if opened {
			return map[string]bool{conv: true}, nil
		}
		return map[string]bool{}, nil
	}
	s.testHook = func(step, path string) {
		if step == "aside-made" {
			write(t, path, late)
			opened = true
		}
	}
	r, err := s.Run()
	if err != nil || r.SetAside != 0 || r.NotAdded[whyCameBack] != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if !bytes.Equal(read(t, a.path(rel)), late) || !bytes.Equal(read(t, a.path(rel)+asideSuffix), slices.Concat(base, leaving())) {
		t.Fatal("what was written under its name was replaced")
	}
	age(t, a.path(rel))
	if fr, err := a.later(3 * time.Minute).Forward(); err != nil || len(fr.Waiting) != 1 {
		t.Fatalf("%+v %v", fr, err)
	}
	if fr, err := a.later(6 * time.Minute).Forward(); err != nil || len(fr.Dropped) != 1 || !bytes.Equal(read(t, a.path(rel)), slices.Concat(base, leaving(), late)) {
		t.Fatalf("not put together: %+v %v", fr, err)
	}
}

// cutForwardAt takes the notes forward with s and stops it hard at step, as a
// turn killed there.
func cutForwardAt(t *testing.T, s Shadow, step string) {
	t.Helper()
	s.testHook = func(at, _ string) {
		if at == step {
			panic(stopTurn{})
		}
	}
	defer func() {
		if v := recover(); v != nil {
			if _, ok := v.(stopTurn); !ok {
				panic(v)
			}
		}
	}()
	_, _ = s.Forward()
	t.Fatalf("the turn was not stopped at %s", step)
}

// A turn stopped as it put the two files together, after the file put
// together was given its name and before what was renamed aside was taken
// away: the next turn only takes that away, and the conversation is in its
// file once (review of 15b2a, 1; the probe 5).
func TestATurnStoppedAsItPutsTogetherPutsItTogetherOnce(t *testing.T) {
	a, _, rel, base, _ := oldWindow(t, leaving())
	late := labLine("cost-state", map[string]any{"late": true})
	s := a.placer()
	s.testHook = func(step, path string) {
		if step == "aside-renamed" {
			write(t, path, late)
		}
	}
	if _, err := s.Run(); err != nil {
		t.Fatal(err)
	}
	age(t, a.path(rel))
	cutForwardAt(t, a.placer(), "aside-joined")
	fr := a.forward(t)
	if len(fr.Dropped) != 1 || !strings.Contains(fr.Dropped[0], "put together") {
		t.Fatalf("%+v", fr)
	}
	got := read(t, a.path(rel))
	if bytes.Count(got, base) != 1 || !bytes.Equal(got, slices.Concat(base, leaving(), late)) || len(leftBeside(t, a, rel)) != 0 {
		t.Fatalf("%q", got)
	}
}

// A note dropped as nothing of it is left keeps nothing of this program's
// beside the file either.
func TestADroppedNoteLeavesNoFileBeside(t *testing.T) {
	a, _, rel, _, _ := oldWindow(t, leaving())
	cutAt(t, a.placer(), "aside-made")
	// Moved away, not deleted: on Linux a file made after another was deleted
	// may take its inode, and so its identity, and be taken for it.
	if err := os.Rename(a.path(rel)+asideSuffix, filepath.Join(filepath.Dir(a.path(rel)), "elsewhere")); err != nil {
		t.Fatal(err)
	}
	write(t, a.path(rel), labLine("cost-state", map[string]any{"another": true}))
	fr, err := a.placer().Forward()
	if err != nil || len(fr.Dropped) != 1 || !strings.Contains(fr.Dropped[0], "another file is there") {
		t.Fatalf("%+v %v", fr, err)
	}
	if left := leftBeside(t, a, rel); len(left) != 0 {
		t.Fatalf("left beside: %v", left)
	}
}

// A turn stopped after the file was renamed aside, then placing turned off:
// the file is put back under its name, as it was, and nothing is set aside.
func TestRenamedAsideWithPlacingOffIsPutBack(t *testing.T) {
	a, _, rel, base, _ := oldWindow(t, leaving())
	cutAt(t, a.placer(), "aside-renamed")
	fr, err := a.shadow().Forward()
	if err != nil || len(fr.Dropped) != 1 || !strings.Contains(fr.Dropped[0], "put back") {
		t.Fatalf("%+v %v", fr, err)
	}
	if !bytes.Equal(read(t, a.path(rel)), slices.Concat(base, leaving())) || len(leftBeside(t, a, rel)) != 0 {
		t.Fatal("not put back")
	}
	if cr := a.cut(t); cr.Pieces != 0 || len(cr.Anew) != 0 {
		t.Fatalf("%+v", cr)
	}
}

// What was set aside is kept 30 days.
func TestWhatIsSetAsideIsKept30Days(t *testing.T) {
	a, _, _, _, _ := oldWindow(t, leaving())
	if r := a.runPlace(t); r.SetAside != 1 {
		t.Fatalf("%+v", r)
	}
	s := a.placer()
	s.Now = func() time.Time { return time.Now().Add(29 * 24 * time.Hour) }
	if _, err := s.Run(); err != nil || len(copied(t, a)) != 1 {
		t.Fatalf("gone too soon: %v", err)
	}
	s.Now = func() time.Time { return time.Now().Add(31 * 24 * time.Hour) }
	if _, err := s.Run(); err != nil || len(copied(t, a)) != 0 {
		t.Fatalf("kept too long: %v", err)
	}
}

// A tail that failed the chain check (an old window's local command, written
// after what came was added) is set aside back to the end of what came, not
// to where the two parted; one with something said is not.
func TestATailThatFailedTheChainCheckIsSetAsideBackToWhatCame(t *testing.T) {
	t.Run("silent", func(t *testing.T) {
		a, b, rel, _ := behind(t)
		if r := b.runPlace(t); r.Added != 1 {
			t.Fatalf("%+v", r)
		}
		// b's old window, opened on the old end, runs /rename and is left.
		appendTo(t, b.path(rel), renamed("Old", "a1"))
		age(t, b.path(rel))
		b.cut(t)
		// Set aside, it hides nothing: not said as failing.
		r := b.runPlace(t)
		if len(r.ChainFails) != 0 || r.ChainChecks == 0 || r.SetAside != 1 || len(r.Forks) != 1 || r.Forks[0].Would != "silent end set aside" ||
			!bytes.Equal(read(t, b.path(rel)), read(t, a.path(rel))) {
			t.Fatalf("%+v", r)
		}
		// The name given in it is carried by the machine where it went on.
		age(t, a.path(rel))
		a.cut(t)
		if r := a.runPlace(t); r.Alike != 1 || r.Added != 0 || len(r.NamesCarried) != 1 {
			t.Fatalf("the other machine: %+v", r)
		}
	})
	t.Run("said", func(t *testing.T) {
		a, b, rel, _ := behind(t)
		if r := b.runPlace(t); r.Added != 1 {
			t.Fatalf("%+v", r)
		}
		appendTo(t, b.path(rel), slices.Concat(renamed("Old", "a1"), stamped("user", "w1", "lmOld", at(40))))
		age(t, b.path(rel))
		b.cut(t)
		mine := read(t, b.path(rel))
		if r := b.runPlace(t); r.SetAside != 0 || !bytes.Equal(read(t, b.path(rel)), mine) {
			t.Fatalf("%+v", r)
		}
		if r := a.runPlace(t); r.Added != 0 || r.NotAdded[whyChain] != 1 || len(r.ChainFails) != 1 {
			t.Fatalf("the other machine: %+v", r)
		}
	})
}

// promptCommand is what a prompt command (a skill, a command of a person's
// own) typed in a window writes before its answer: the person's line, sent to
// the model with their words, then its body (the review's probe N2).
func promptCommand() []byte {
	cmd := labLine("user", map[string]any{"uuid": "c1", "parentUuid": "a1", "timestamp": at(30).UTC().Format(time.RFC3339), "isSidechain": false,
		"message": map[string]any{"role": "user", "content": "<command-message>review is running</command-message>\n<command-name>/review</command-name>\n<command-args>the payments module double charges, fix it</command-args>"}})
	body := labLine("user", map[string]any{"uuid": "c2", "parentUuid": "c1", "isMeta": true, "isSidechain": false,
		"message": map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": "Review the code.\n\nARGUMENTS: the payments module double charges, fix it"}}}})
	return slices.Concat(cmd, body)
}

// A prompt command's line is said, and a tail that holds one is never set
// aside, its answer to come or not (found by the second review of 15b2a). A
// local command's, followed by its output, says nothing.
func TestAPromptCommandIsSaidAndNeverSetAside(t *testing.T) {
	if r := Read(promptCommand()); len(r.Said) == 0 {
		t.Fatal("a prompt command was not said")
	}
	if r := Read(talkLine("command", "oc1", "a1", "t1")); len(r.Said) != 0 {
		t.Fatal("a local command was said")
	}
	tail := func(b []byte) string {
		p := filepath.Join(t.TempDir(), "tail.jsonl")
		write(t, p, b)
		f, _, err := openShared(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		_, _, loud, err := readTail(f, 0, int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		return loud
	}
	for name, c := range map[string]struct {
		b    []byte
		loud bool
	}{
		"a prompt command":                   {promptCommand(), true},
		"a prompt command, its body to come": {promptCommand()[:bytes.IndexByte(promptCommand(), '\n')+1], true},
		"a local command, as written before": {talkLine("command", "oc1", "a1", "t1"), false},
		"/rename, as 2.1.354 writes it":      {renamed("Old", "a1"), false},
	} {
		if got := tail(c.b) != ""; got != c.loud {
			t.Errorf("%s: loud %v", name, got)
		}
	}
	a, _, rel, base, _ := oldWindow(t, promptCommand())
	if r := a.runPlace(t); r.SetAside != 0 || !bytes.Equal(read(t, a.path(rel)), slices.Concat(base, promptCommand())) {
		t.Fatalf("%+v", r)
	}
}

// What Claude Code wrote by the file's name as it was set aside is put
// together with it, at each step a turn may stop at, nothing replaced: one
// that wrote by the name again as they were put together keeps its line too.
func TestPuttingTogetherReplacesNothing(t *testing.T) {
	for _, step := range []string{"", "aside-moved", "aside-join-made", "aside-joined", "again"} {
		t.Run(step, func(t *testing.T) {
			a, _, rel, base, _ := oldWindow(t, leaving())
			late := labLine("cost-state", map[string]any{"late": true})
			again := labLine("cost-state", map[string]any{"again": true})
			s := a.placer()
			s.testHook = func(at, path string) {
				if at == "aside-renamed" {
					write(t, path, late)
				}
			}
			if _, err := s.Run(); err != nil {
				t.Fatal(err)
			}
			age(t, a.path(rel))
			want := slices.Concat(base, leaving(), late)
			switch step {
			case "":
			case "again":
				// Claude Code writes by the name again as the two are joined:
				// the name is taken, nothing is replaced, and it is moved too
				// at the next turn.
				s := a.placer()
				s.testHook = func(at, path string) {
					if at == "aside-join-made" {
						write(t, path, again)
					}
				}
				fr, err := s.Forward()
				if err != nil || len(fr.Waiting) != 1 || !strings.Contains(fr.Waiting[0], whyCameBack) || !bytes.Equal(read(t, a.path(rel)), again) {
					t.Fatalf("%+v %v", fr, err)
				}
				age(t, a.path(rel))
				want = slices.Concat(want, again)
			default:
				cutForwardAt(t, a.placer(), step)
			}
			fr := a.forward(t)
			if len(fr.Dropped) != 1 || !strings.Contains(fr.Dropped[0], "put together") {
				t.Fatalf("%+v", fr)
			}
			if got := read(t, a.path(rel)); !bytes.Equal(got, want) || len(leftBeside(t, a, rel)) != 0 {
				t.Fatalf("%q, left beside %v", got, leftBeside(t, a, rel))
			}
		})
	}
}

// Renamed aside, and the group's pieces of the end gone from the index: it is
// put back under its name, as it was (found by the second review of 15b2a).
func TestRenamedAsideWithItsEndMissingIsPutBack(t *testing.T) {
	a, b, rel, base, _ := oldWindow(t, leaving())
	cutAt(t, a.placer(), "aside-renamed")
	ix, err := LoadIndex(a.root, filepath.Join(t.TempDir(), "ix.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ix.Pieces[rel] {
		if p.Machine == machineB {
			if err := os.Rename(filepath.Join(a.root, filepath.FromSlash(p.Path)), filepath.Join(t.TempDir(), "away")); err != nil {
				t.Fatal(err)
			}
		}
	}
	fr := a.forward(t)
	if len(fr.Dropped) != 1 || !strings.Contains(fr.Dropped[0], putBack) {
		t.Fatalf("%+v", fr)
	}
	if !bytes.Equal(read(t, a.path(rel)), slices.Concat(base, leaving())) || len(leftBeside(t, a, rel)) != 0 {
		t.Fatal("not put back")
	}
	_ = b
}

// A leave puts back what a note renamed aside, never over a file there; one
// it cannot put back is said, by where it is.
func TestPutBackAsideBeforeALeave(t *testing.T) {
	a, _, rel, base, _ := oldWindow(t, leaving())
	cutAt(t, a.placer(), "aside-renamed")
	notesPath := filepath.Join(a.home, "writing.json")
	dir := func() (string, error) { return a.projects, nil }
	// The name taken: not put back, said by where it is.
	write(t, a.path(rel), []byte("{}\n"))
	if err := PutBackAside(notesPath, dir); err == nil || !strings.Contains(err.Error(), a.path(rel)+asideSuffix) {
		t.Fatalf("%v", err)
	}
	if err := os.Remove(a.path(rel)); err != nil {
		t.Fatal(err)
	}
	if err := PutBackAside(notesPath, dir); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(read(t, a.path(rel)), slices.Concat(base, leaving())) || len(leftBeside(t, a, rel)) != 0 {
		t.Fatal("not put back")
	}
	// No note of a file set aside: the projects folder is not asked.
	if err := PutBackAside(filepath.Join(t.TempDir(), "none.json"), func() (string, error) { return "", errors.New("asked") }); err != nil {
		t.Fatal(err)
	}
}

// effortTail is a local command as Claude Code 2.1.301 to 2.1.305 wrote it, as
// user lines, with lines between its own and its output, as found in real
// files (the third review's probe).
func effortTail(between ...[]byte) []byte {
	stamp := at(30).UTC().Format(time.RFC3339)
	caveat := labLine("user", map[string]any{"uuid": "e0", "parentUuid": "a1", "isMeta": true, "isSidechain": false, "timestamp": stamp,
		"message": map[string]any{"role": "user", "content": "<local-command-caveat>Caveat: the messages below were generated by the user while running local commands.</local-command-caveat>"}})
	inv := labLine("user", map[string]any{"uuid": "e1", "parentUuid": "e0", "isSidechain": false, "timestamp": stamp,
		"message": map[string]any{"role": "user", "content": "<command-name>/effort</command-name>\n            <command-message>effort</command-message>\n            <command-args>high</command-args>"}})
	out := labLine("user", map[string]any{"uuid": "e3", "parentUuid": "e2", "isSidechain": false, "timestamp": stamp,
		"message": map[string]any{"role": "user", "content": "<local-command-stdout>Set effort level to high</local-command-stdout>"}})
	return slices.Concat(caveat, inv, slices.Concat(between...), out)
}

// A local command whose output comes after an attachment or a task's line
// says nothing, as said.go and the tail's reader tell alike; one whose output
// comes after a person's line, or an assistant's, or never, is said (found by
// the third review of 15b2a).
func TestALocalCommandSaysNothingWhateverComesBeforeItsOutput(t *testing.T) {
	stamp := at(30).UTC().Format(time.RFC3339)
	attachment := labLine("attachment", map[string]any{"uuid": "e2", "parentUuid": "e1", "isSidechain": false, "timestamp": stamp,
		"attachment": map[string]any{"type": "mcp_instructions_delta"}})
	task := labLine("user", map[string]any{"uuid": "e2", "parentUuid": "e1", "isSidechain": false, "timestamp": stamp, "origin": map[string]any{"kind": "task-notification"},
		"message": map[string]any{"role": "user", "content": "<task-notification>done</task-notification>"}})
	person := stamped("user", "e2", "e1", at(30))
	answer := stamped("assistant", "e2", "e1", at(30))
	for name, c := range map[string]struct {
		b          []byte
		said, loud bool
	}{
		"nothing between":       {effortTail(), false, false},
		"an attachment between": {effortTail(attachment), false, false},
		// Said by nobody; in a tail, a kind not known to be silent, all the
		// same (research 76).
		"a task's line between":       {effortTail(task), false, true},
		"a person's line between":     {effortTail(person), true, true},
		"an assistant's line between": {effortTail(answer), true, true},
		"no output":                   {effortTail()[:bytes.LastIndex(effortTail()[:len(effortTail())-1], []byte("\n"))+1], true, true},
	} {
		if got := len(Read(c.b).Said) > 0; got != c.said {
			t.Errorf("%s: said %v", name, got)
		}
		p := filepath.Join(t.TempDir(), "tail.jsonl")
		write(t, p, c.b)
		f, _, err := openShared(p)
		if err != nil {
			t.Fatal(err)
		}
		_, _, loud, err := readTail(f, 0, int64(len(c.b)))
		_ = f.Close()
		if err != nil || (loud != "") != c.loud {
			t.Errorf("%s: loud %q %v", name, loud, err)
		}
	}
	a, b, rel, _, _ := oldWindow(t, slices.Concat(effortTail(attachment), leaving()))
	if r := a.runPlace(t); r.SetAside != 1 || !bytes.Equal(read(t, a.path(rel)), read(t, b.path(rel))) {
		t.Fatalf("an old window left after /effort is not set aside: %+v", r)
	}
}

// A line written into a file moved beside, after the joining had the name, and
// a turn stopped right after it was added: it is in the conversation once (the
// third review's probe): the note says how far each part is put together.
func TestALineAddedAfterTheJoiningIsAddedOnce(t *testing.T) {
	a, _, rel, base, _ := oldWindow(t, leaving())
	late := labLine("cost-state", map[string]any{"late": true})
	e1 := labLine("cost-state", map[string]any{"inflight": 1})
	y := labLine("cost-state", map[string]any{"byname": 1})
	s := a.placer()
	s.testHook = func(step, path string) {
		if step == "aside-renamed" {
			write(t, path, late)
		}
	}
	if _, err := s.Run(); err != nil {
		t.Fatal(err)
	}
	age(t, a.path(rel))
	s = a.placer()
	s.testHook = func(step, path string) {
		if step == "aside-joined" {
			appendTo(t, path+cameSuffix+"1", e1) // an append under way into the moved file
			appendTo(t, path, y)                 // Claude Code's next line, by the name
		}
	}
	if fr, err := s.Forward(); err != nil || len(fr.Waiting) != 1 {
		t.Fatalf("%+v %v", fr, err)
	}
	age(t, a.path(rel))
	cutForwardAt(t, a.placer(), "aside-joined-more")
	age(t, a.path(rel))
	if fr := a.forward(t); len(fr.Dropped) != 1 || !strings.Contains(fr.Dropped[0], "put together") {
		t.Fatalf("%+v", fr)
	}
	if got := read(t, a.path(rel)); !bytes.Equal(got, slices.Concat(base, leaving(), late, y, e1)) || len(leftBeside(t, a, rel)) != 0 {
		t.Fatalf("%q", got)
	}
}

// What was renamed aside grows after the joining had the name (a late append
// through a handle opened on the file before): the joining never goes back to
// being made, and what it grew by is added at the end, once (the third
// review's probe).
func TestWhatWasSetAsideGrowingAfterTheJoiningIsAddedOnce(t *testing.T) {
	a, _, rel, base, _ := oldWindow(t, leaving())
	late := labLine("cost-state", map[string]any{"late": true})
	e := labLine("cost-state", map[string]any{"intoaside": 1})
	s := a.placer()
	s.testHook = func(step, path string) {
		if step == "aside-renamed" {
			write(t, path, late)
		}
	}
	if _, err := s.Run(); err != nil {
		t.Fatal(err)
	}
	age(t, a.path(rel))
	cutForwardAt(t, a.placer(), "aside-joined")
	appendTo(t, a.path(rel)+asideSuffix, e)
	age(t, a.path(rel))
	if fr := a.forward(t); len(fr.Dropped) != 1 {
		t.Fatalf("%+v", fr)
	}
	if got := read(t, a.path(rel)); !bytes.Equal(got, slices.Concat(base, leaving(), late, e)) || len(leftBeside(t, a, rel)) != 0 {
		t.Fatalf("%q", got)
	}
}

// Before a leave: a file whose name holds the end already (a turn stopped at
// step 6) is finished, not put back; one renamed aside with nothing under its
// name is put back; one being put together refuses the leave, said with where
// it is (the third review's probe).
func TestALeaveSettlesWhatWasSetAside(t *testing.T) {
	for _, step := range []string{"aside-placed", "aside-made", "aside-removed"} {
		t.Run(step, func(t *testing.T) {
			a, b, rel, base, _ := oldWindow(t, leaving())
			cutAt(t, a.placer(), step)
			if err := PutBackAside(filepath.Join(a.home, "writing.json"), func() (string, error) { return a.projects, nil }); err != nil {
				t.Fatal(err)
			}
			want := read(t, b.path(rel))
			if step == "aside-made" {
				want = slices.Concat(base, leaving())
			}
			if !bytes.Equal(read(t, a.path(rel)), want) || len(leftBeside(t, a, rel)) != 0 {
				t.Fatalf("%q, left beside %v", read(t, a.path(rel)), leftBeside(t, a, rel))
			}
			if got := copied(t, a); len(got) != 1 {
				t.Fatalf("the tail is not kept: %d", len(got))
			}
		})
	}
	t.Run("being put together", func(t *testing.T) {
		a, _, rel, _, _ := oldWindow(t, leaving())
		s := a.placer()
		s.testHook = func(step, path string) {
			if step == "aside-renamed" {
				write(t, path, labLine("cost-state", map[string]any{"late": true}))
			}
		}
		if _, err := s.Run(); err != nil {
			t.Fatal(err)
		}
		age(t, a.path(rel))
		cutForwardAt(t, a.placer(), "aside-moved")
		err := PutBackAside(filepath.Join(a.home, "writing.json"), func() (string, error) { return a.projects, nil })
		if err == nil || !strings.Contains(err.Error(), "a turn must finish") || !strings.Contains(err.Error(), a.path(rel)) {
			t.Fatalf("%v", err)
		}
	})
}

// The bytes before where it parts change in the file renamed aside, after the
// rename and before the end is made: nothing is placed, it is put back under
// its name as it is, and it is said.
func TestTheBytesBeforeWhereItPartsChangedAfterTheRename(t *testing.T) {
	a, _, rel, base, _ := oldWindow(t, leaving())
	s := a.placer()
	var changed []byte
	s.testHook = func(step, path string) {
		if step != "aside-renamed" {
			return
		}
		b := read(t, path+asideSuffix)
		changed = bytes.Replace(b, []byte("hello u1"), []byte("HELLO u1"), 1)
		f, err := os.OpenFile(path+asideSuffix, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(changed, 0); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
	r, err := s.Run()
	if err != nil || r.SetAside != 0 || r.NotAdded[whyBefore] != 1 || !slices.ContainsFunc(r.Problems, func(p string) bool { return strings.HasSuffix(p, whyBefore+putBack) }) {
		t.Fatalf("%+v %v", r, err)
	}
	if !bytes.Equal(read(t, a.path(rel)), changed) || bytes.Equal(changed, slices.Concat(base, leaving())) || len(leftBeside(t, a, rel)) != 0 {
		t.Fatal("not put back as it is")
	}
	if _, err := os.Stat(filepath.Join(a.home, "writing.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the note stays")
	}
}

// Opened, or in doubt, once the end is made and before it is placed (step 5,
// the reading after the first has passed): it is put back under its name, the
// file made is taken away, the note goes, and it is said.
func TestOpenOrInDoubtOnceTheEndIsMadeIsPutBack(t *testing.T) {
	for _, why := range []string{whyOpen, whyDoubt} {
		t.Run(why, func(t *testing.T) {
			a, _, rel, base, _ := oldWindow(t, leaving())
			s := a.placer()
			made := false
			s.Open = func() (map[string]bool, error) {
				switch {
				case !made:
					return map[string]bool{}, nil
				case why == whyDoubt:
					return nil, errors.New("a registration does not read")
				}
				return map[string]bool{conv: true}, nil
			}
			s.testHook = func(step, _ string) {
				if step == "aside-made" {
					made = true
				}
			}
			r, err := s.Run()
			if err != nil || r.SetAside != 0 || r.NotAdded[why] != 1 || !slices.ContainsFunc(r.Problems, func(p string) bool { return strings.HasSuffix(p, why+putBack) }) {
				t.Fatalf("%+v %v", r, err)
			}
			if !bytes.Equal(read(t, a.path(rel)), slices.Concat(base, leaving())) || len(leftBeside(t, a, rel)) != 0 {
				t.Fatal("not put back as it was")
			}
			if _, err := os.Stat(filepath.Join(a.home, "writing.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("the note stays")
			}
		})
	}
}
