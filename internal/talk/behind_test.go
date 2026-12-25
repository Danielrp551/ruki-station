package talk

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// Step 15c (research 79; review 80): what a turn leaves for the hooks.

// hooked is m's placer, leaving what it finds for the hooks.
func (m *machine) hooked(open ...string) Shadow {
	s := m.placer(open...)
	s.BehindPath = filepath.Join(m.home, "behind.json")
	s.LeftDir = filepath.Join(m.home, "exits")
	return s
}

// turn runs s and says what it left for the hooks.
func (m *machine) turn(t *testing.T, s Shadow) (ShadowReport, Behind) {
	t.Helper()
	r, err := s.Run()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range r.Problems {
		t.Errorf("place on %s: %s", m.id[:1], p)
	}
	b, err := ReadBehind(s.BehindPath)
	if err != nil {
		t.Fatal(err)
	}
	return r, b
}

// one is the one entry b names for rel, or fails.
func one(t *testing.T, b Behind, rel, why string) BehindEntry {
	t.Helper()
	key, rest, _ := strings.Cut(rel, "/")
	got := b.Named(key, strings.TrimSuffix(rest, ".jsonl"), time.Now(), false)
	if len(got) != 1 || got[0].Why != why {
		t.Fatalf("want one %s: %+v", why, b)
	}
	return got[0]
}

// none tells that b names nothing for rel.
func none(t *testing.T, b Behind, rel string) {
	t.Helper()
	key, rest, _ := strings.Cut(rel, "/")
	if got := b.Named(key, strings.TrimSuffix(rest, ".jsonl"), time.Now(), false); len(got) != 0 {
		t.Fatalf("named: %+v", got)
	}
}

func still(t *testing.T, m *machine, rel string, e BehindEntry, pid int, start string) string {
	t.Helper()
	got, err := Still(m.path(rel), e, pid, start)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// A window open here on a conversation behind what the other machine said is
// named, with what came: its first node, the machine, when its words were
// said; held while it is open, and lately; and once what came is added, not
// named, and the entry left from before finds it added (B4).
func TestAWindowBehindIsNamed(t *testing.T) {
	a, b, rel, _ := behind(t)
	_ = a
	r, got := b.turn(t, b.hooked(conv))
	if r.Added != 0 || !got.Placing || !got.Holds(time.Now()) || time.Duration(got.Until-got.At) != BehindFor || got.Projects != b.projects {
		t.Fatalf("%+v %+v", r, got)
	}
	e := one(t, got, rel, WhyBehind)
	if e.Came.UUID != "u2" || e.Came.Machine != machineA[:8] || e.Came.First != at(2).UnixNano() || e.Came.Last == 0 || e.Size != int64(len(read(t, b.path(rel)))) {
		t.Fatalf("%+v", e)
	}
	if len(r.Named) != 1 {
		t.Fatalf("not said: %+v", r.Named)
	}
	if s := still(t, b, rel, e, 1, ""); s != StillSo {
		t.Fatalf("still: %s", s)
	}
	// Closed now, but open lately: named still.
	_, got = b.turn(t, b.hooked())
	one(t, got, rel, WhyBehind)
	// Two minutes on, what came is added: named no more, and the entry left
	// from before finds it added.
	s := b.hooked()
	s.Now = func() time.Time { return time.Now().Add(3 * time.Minute) }
	r, got = b.turn(t, s)
	if r.Added != 1 {
		t.Fatalf("%+v", r)
	}
	none(t, got, rel)
	if s := still(t, b, rel, e, 1, ""); s != StillAdded {
		t.Fatalf("after the adding: %s", s)
	}
}

// What a peek, a /rename or names carried add on the other machine says
// nothing: a window here is never stopped for it (B6).
func TestASilentPieceOfTheOtherMachineNamesNothing(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
	write(t, a.path(rel), base)
	a.cut(t)
	write(t, b.path(rel), base)
	age(t, b.path(rel))
	b.cut(t)
	appendTo(t, a.path(rel), slices.Concat(names("Peeked"), leaving()))
	a.cut(t)
	r, got := b.turn(t, b.hooked(conv))
	if r.Behind != 1 {
		t.Fatalf("%+v", r)
	}
	none(t, got, rel)
}

// A prompt stopped writes a silent line, which is cut: the window's file is
// then a head set aside, and still named, as parted-silent; and so after a
// second prompt in the same window (B1).
func TestAStoppedPromptKeepsTheWindowNamed(t *testing.T) {
	a, _, rel, _, _ := oldWindow(t, stopped("si1", "a1"))
	_, got := a.turn(t, a.hooked(conv))
	e := one(t, got, rel, WhyPartedSilent)
	if e.Came.UUID != "u2" || e.Size != int64(len(read(t, a.path(rel)))) {
		t.Fatalf("%+v", e)
	}
	if s := still(t, a, rel, e, 1, ""); s != StillSo {
		t.Fatalf("still: %s", s)
	}
	appendTo(t, a.path(rel), node("informational", "si2", "si1", at(22)))
	age(t, a.path(rel))
	a.cut(t)
	_, got = a.turn(t, a.hooked(conv))
	e2 := one(t, got, rel, WhyPartedSilent)
	if e2.Size <= e.Size {
		t.Fatalf("%+v", e2)
	}
	// Set aside once closed a while: a new file under the name, and the entry
	// left from before finds another file (B4).
	_, got = a.turn(t, a.hooked())
	one(t, got, rel, WhyPartedSilent)
	s := a.hooked()
	s.Now = func() time.Time { return time.Now().Add(3 * time.Minute) }
	r, got := a.turn(t, s)
	if r.SetAside != 1 {
		t.Fatalf("%+v", r)
	}
	none(t, got, rel)
	if s := still(t, a, rel, e2, 1, ""); s != StillAnother {
		t.Fatalf("after the setting aside: %s", s)
	}
}

// What does not pass by itself once the window is closed never names it
// (B2): a doubt, a tail 15b2a refuses, the disk's floor, placing off.
func TestWhatDoesNotPassByItselfNamesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		tail []byte
		set  func(s *Shadow)
	}{
		"a doubt": {stopped("si1", "a1"), func(s *Shadow) {
			s.Open = func() (map[string]bool, error) { return nil, errors.New("a registration does not read") }
		}},
		"a line not known to be silent": {slices.Concat(stopped("si1", "a1"), labLine("queue-operation", map[string]any{"operation": "enqueue", "content": "words"})), nil},
		"the disk at its floor": {stopped("si1", "a1"), func(s *Shadow) {
			s.Free = func(string) (uint64, error) { return 1 << 30, nil }
			s.Floor = 1 << 30
		}},
		"the disk's free space cannot be read": {stopped("si1", "a1"), func(s *Shadow) {
			s.Free = func(string) (uint64, error) { return 0, errors.New("refused") }
		}},
		"something set aside under its other name": {stopped("si1", "a1"), nil},
		"placing off": {stopped("si1", "a1"), func(s *Shadow) { s.Place = false }},
	} {
		t.Run(name, func(t *testing.T) {
			a, _, rel, _, _ := oldWindow(t, c.tail)
			if name == "something set aside under its other name" {
				write(t, a.path(rel)+asideSuffix, []byte("kept\n"))
			}
			s := a.hooked(conv)
			if c.set != nil {
				c.set(&s)
			}
			r, err := s.Run()
			if err != nil {
				t.Fatal(err)
			}
			got, err := ReadBehind(s.BehindPath)
			if err != nil {
				t.Fatal(err)
			}
			none(t, got, rel)
			if len(got.Entries) != 0 || len(r.Named) != 0 {
				t.Fatalf("%+v", got)
			}
			if name == "placing off" && (got.Placing || got.Holds(time.Now())) {
				t.Fatalf("placing off holds: %+v", got)
			}
		})
	}
}

// A file written as its window was opened is named for that window alone,
// read before writing, for as long as that window runs.
func TestAWindowOpenedAsItWasWrittenIsNamed(t *testing.T) {
	_, b, rel, _ := behind(t)
	s := b.hooked()
	looks := 0
	s.Open = func() (map[string]bool, error) {
		looks++
		if looks > 2 {
			return map[string]bool{conv: true}, nil // registered right after
		}
		return map[string]bool{}, nil
	}
	s.Windows = func(id string) []Window {
		if id == conv && looks > 2 {
			return []Window{{PID: 4242, Start: "133"}}
		}
		return nil
	}
	alive := true
	s.Alive = func(pid int, start string) bool { return alive && pid == 4242 && start == "133" }
	r, got := b.turn(t, s)
	if r.Added != 1 || len(r.MayHaveBeenOpened) != 1 {
		t.Fatalf("%+v", r)
	}
	e := one(t, got, rel, WhyReadBefore)
	if len(e.Windows) != 1 || e.Size != int64(len(read(t, b.path(rel)))) || e.Came.Machine != machineA[:8] {
		t.Fatalf("%+v", e)
	}
	if s := still(t, b, rel, e, 4242, "133"); s != StillSo {
		t.Fatalf("its window: %s", s)
	}
	if s := still(t, b, rel, e, 4242, "999"); s != StillOtherWindow {
		t.Fatalf("a pid used again: %s", s)
	}
	if s := still(t, b, rel, e, 77, ""); s != StillOtherWindow {
		t.Fatalf("another window: %s", s)
	}
	// Named again while that window runs, and no more once it ended.
	s2 := b.hooked(conv)
	s2.Alive = s.Alive
	_, got = b.turn(t, s2)
	one(t, got, rel, WhyReadBefore)
	alive = false
	_, got = b.turn(t, s2)
	none(t, got, rel)
}

// A file named and then written by its window after it was cut is not
// compared, and stays named for a while (carryFor), not for ever.
func TestANamedFileNotComparedStaysNamedAWhile(t *testing.T) {
	a, _, rel, _, _ := oldWindow(t, stopped("si1", "a1"))
	_, got := a.turn(t, a.hooked(conv))
	e := one(t, got, rel, WhyPartedSilent)
	appendTo(t, a.path(rel), node("informational", "si2", "si1", at(22)))
	r, got := a.turn(t, a.hooked(conv))
	if len(r.Unsettled) != 1 {
		t.Fatalf("%+v", r)
	}
	if c := one(t, got, rel, WhyPartedSilent); c.Judged != e.Judged {
		t.Fatalf("judged again: %+v", c)
	}
	s := a.hooked(conv)
	s.Now = func() time.Time { return time.Now().Add(carryFor) }
	_, got = a.turn(t, s)
	none(t, got, rel)
}

// Two said heads: the window here is told, once a session, and not stopped
// (D15c-7).
func TestAWindowThatPartedIsNamedSo(t *testing.T) {
	a, _, rel, _, _ := oldWindow(t, slices.Concat(stamped("user", "x1", "a1", at(20)), stamped("assistant", "x2", "x1", at(21))))
	_, got := a.turn(t, a.hooked(conv))
	e := one(t, got, rel, WhyParted)
	if e.Came.Machine != machineB[:8] || e.Came.First != at(2).UnixNano() {
		t.Fatalf("%+v", e)
	}
	if s := still(t, a, rel, e, 1, ""); s != StillSo {
		t.Fatalf("still: %s", s)
	}
	// Closed a while: nothing to tell.
	s := a.hooked()
	s.Now = func() time.Time { return time.Now().Add(3 * time.Minute) }
	_, got = a.turn(t, s)
	none(t, got, rel)
}

// A note left at /exit lets the setting aside go at once: the file as noted,
// no registration naming it, its process ended; a note that does not hold
// any more, or an hour old, goes, and lets nothing go.
func TestANoteLeftAtExit(t *testing.T) {
	for name, c := range map[string]struct {
		alive, changed, old, goes bool
	}{
		"honored":          {goes: true},
		"its process runs": {alive: true},
		"written since":    {changed: true},
		"an hour old":      {old: true},
	} {
		t.Run(name, func(t *testing.T) {
			a, b, rel, _, _ := oldWindow(t, stopped("si1", "a1"))
			if _, err := a.hooked(conv).Run(); err != nil { // open lately, from now on
				t.Fatal(err)
			}
			appendTo(t, a.path(rel), leaving()) // the window leaves now: touched
			now := time.Now()
			n, err := LeftOf(a.path(rel), rel, 4242, "133", now)
			if err != nil {
				t.Fatal(err)
			}
			if c.old {
				n.At = now.Add(-2 * time.Hour).UnixNano()
			}
			if err := WriteLeft(filepath.Join(a.home, "exits"), n); err != nil {
				t.Fatal(err)
			}
			if c.changed {
				appendTo(t, a.path(rel), labLine("cost-state", nil))
			}
			a.cut(t)
			s := a.hooked()
			s.Alive = func(int, string) bool { return c.alive }
			r, err := s.Run()
			if err != nil {
				t.Fatal(err)
			}
			if got := r.SetAside == 1; got != c.goes {
				t.Fatalf("set aside %v: %+v", got, r)
			}
			if c.goes && !bytes.Equal(read(t, a.path(rel)), read(t, b.path(rel))) {
				t.Fatal("not the other machine's")
			}
			_, err = os.Stat(filepath.Join(a.home, "exits", conv+".json"))
			if kept := err == nil; kept != c.alive {
				t.Fatalf("the note kept: %v", kept)
			}
		})
	}
}

// The notes left at /exit are read for the windows that left: those that
// name a process and its start, left in the last 20 s and not from the
// future; not a temporary file, nor one not named .json, nor one that does
// not read (research 85, 15c1).
func TestLeftIn(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	write := func(id string, pid int, start string, at time.Time) {
		t.Helper()
		n := Left{File: "C--src-demo/" + id + ".jsonl", ID: "f-1", Size: 1, Mtime: 1, At: at.UnixNano(), PID: pid, Start: start}
		if err := WriteLeft(dir, n); err != nil {
			t.Fatal(err)
		}
	}
	write("aaaaaaaa-0000-4000-8000-000000000001", 11, "133", now)
	write("aaaaaaaa-0000-4000-8000-000000000002", 12, "", now)                         // no start
	write("aaaaaaaa-0000-4000-8000-000000000003", 0, "133", now)                       // no process
	write("aaaaaaaa-0000-4000-8000-000000000004", 14, "133", now.Add(-30*time.Second)) // 30 s ago
	write("aaaaaaaa-0000-4000-8000-000000000006", 16, "133", now.Add(-10*time.Second)) // 10 s ago
	far := Left{File: "C--src-demo/aaaaaaaa-0000-4000-8000-000000000007.jsonl", ID: "f-1", At: math.MinInt64 + 1, PID: 18, Start: "133"}
	if err := WriteLeft(dir, far); err != nil { // a time that would wrap around
		t.Fatal(err)
	}
	write("aaaaaaaa-0000-4000-8000-000000000005", 15, "133", now.Add(time.Hour)) // from the future
	good := fmt.Sprintf(`{"file":"C--src-demo/x.jsonl","pid":17,"start":"133","at":%d}`, now.UnixNano())
	for name, data := range map[string]string{".tmp-x.json": good, "bad.json": "{", "note.txt": good} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := LeftIn(dir, now)
	slices.SortFunc(got, func(a, b Left) int { return a.PID - b.PID })
	if len(got) != 2 || got[0].PID != 11 || got[0].Start != "133" || got[1].PID != 16 {
		t.Fatalf("%+v", got)
	}
	if got := LeftIn(filepath.Join(dir, "none"), now); got != nil {
		t.Fatalf("no folder: %+v", got)
	}
}

// What a turn leaves holds for five minutes, with placing on; none, empty,
// past its time, or placing off, holds nothing; and a cleared one says
// placing off.
func TestWhatIsLeftHoldsAWhile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "behind.json")
	if b, err := ReadBehind(path); err != nil || b.Holds(time.Now()) {
		t.Fatalf("none: %+v %v", b, err)
	}
	write(t, path, nil)
	if b, err := ReadBehind(path); err != nil || b.Holds(time.Now()) {
		t.Fatalf("empty: %+v %v", b, err)
	}
	now := time.Now()
	e := BehindEntry{File: project + "/" + conv + ".jsonl", Why: WhyBehind}
	if err := writeBehind(path, Behind{At: now.UnixNano(), Until: now.Add(BehindFor).UnixNano(), Placing: true, Entries: []BehindEntry{e}}); err != nil {
		t.Fatal(err)
	}
	b, err := ReadBehind(path)
	if err != nil || len(b.Named(project, strings.ToUpper(conv), now, false)) != 1 || len(b.Named(strings.ToLower(project), conv, now, false)) != 0 ||
		len(b.Named(strings.ToLower(project), conv, now, true)) != 1 {
		t.Fatalf("%+v %v", b, err)
	}
	if b.Holds(now.Add(BehindFor)) || len(b.Named(project, conv, now.Add(BehindFor+time.Second), false)) != 0 {
		t.Fatal("past its time it holds")
	}
	// Never longer than a turn writes, whatever it says (the review of 15c,
	// G5).
	if long := (Behind{At: now.UnixNano(), Until: now.Add(30 * 24 * time.Hour).UnixNano(), Placing: true}); long.Holds(now.Add(BehindFor + time.Second)) {
		t.Fatal("held for as long as it says")
	}
	if err := ClearBehind(path); err != nil {
		t.Fatal(err)
	}
	if b, err := ReadBehind(path); err != nil || b.Placing || b.Holds(time.Now()) {
		t.Fatalf("cleared: %+v %v", b, err)
	}
	if err := ClearBehind(filepath.Join(dir, "none", "behind.json")); err != nil {
		t.Fatalf("with no folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "none")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a folder was made")
	}
	write(t, path, []byte("{not"))
	if _, err := ReadBehind(path); err == nil {
		t.Fatal("one that does not read reads")
	}
	// One an earlier build wrote, its times as text: it holds nothing, and
	// no hook says so at each prompt (the review of 15c, F2).
	old := `{"at":"2026-12-23T17:00:00-05:00","until":"2026-12-23T17:05:00-05:00","placing":true,"projects":"C:\\p",` +
		`"entries":[{"file":"` + project + "/" + conv + `.jsonl","id":"x","size":1,"came":{"machine":"bbbbbbbb","first":"2026-12-23T16:00:00Z"},"why":"behind","judged":"2026-12-23T17:00:00-05:00"}]}`
	write(t, path, []byte(old))
	if b, err := ReadBehind(path); err != nil || b.Holds(time.Now()) || len(b.Entries) != 0 {
		t.Fatalf("an earlier build's: %+v %v", b, err)
	}
}

// A window opened as only what says nothing was added is not named: no false
// stop for a peek on the other machine (B6; the review of 15c, F3).
func TestAWindowOpenedAsSilentLinesWereAddedIsNotNamed(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
	write(t, a.path(rel), base)
	a.cut(t)
	write(t, b.path(rel), base)
	age(t, b.path(rel))
	b.cut(t)
	appendTo(t, a.path(rel), slices.Concat(names("Peeked"), leaving()))
	a.cut(t)
	s := b.hooked()
	looks := 0
	s.Open = func() (map[string]bool, error) {
		if looks++; looks > 2 {
			return map[string]bool{conv: true}, nil
		}
		return map[string]bool{}, nil
	}
	s.Windows = func(string) []Window { return []Window{{PID: 4242}} }
	s.Alive = func(int, string) bool { return true }
	r, got := b.turn(t, s)
	if r.Added != 1 || len(r.MayHaveBeenOpened) != 1 {
		t.Fatalf("%+v", r)
	}
	none(t, got, rel)
}

// The windows that may have read a file before it was written are those the
// reading two seconds after finds, registered no later than half a second
// after the file's own writing ended, or when that cannot be told; never one
// whose process began after it; and, with a doubt at that reading, every one
// it could read (research 79, L8; the review of 15c, G1).
func TestTheWindowsNamedAreThoseRegisteredByTheWritingsEnd(t *testing.T) {
	for name, c := range map[string]struct {
		registered, began, recheck time.Duration
		unknown, doubt             bool
		named                      bool
	}{
		// Read a second after: by the file's own end, not by the reading
		// (the review of 15c, H1).
		"registered 0.8 s after, read a second after": {registered: 800 * time.Millisecond, recheck: time.Second},
		"registered 0.3 s after, read a second after": {registered: 300 * time.Millisecond, recheck: time.Second, named: true},
		"registered before the end":                   {registered: -time.Second, named: true},
		"registered 0.3 s after":                      {registered: 300 * time.Millisecond, named: true},
		"registered 1 s after":                        {registered: time.Second},
		"its registration's time unknown":             {unknown: true, named: true},
		"a doubt at the reading":                      {registered: time.Second, doubt: true, named: true},
		"begun after the writing ended":               {unknown: true, began: time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			_, b, rel, _ := behind(t)
			s := b.hooked()
			s.RecheckAfter = c.recheck
			var written time.Time
			s.testHook = func(step, _ string) {
				if step == "written" {
					written = time.Now()
				}
			}
			looks := 0
			s.Open = func() (map[string]bool, error) {
				looks++
				switch {
				case looks < 3:
					return map[string]bool{}, nil
				case c.doubt:
					return map[string]bool{}, errors.New("a registration does not read")
				}
				return map[string]bool{conv: true}, nil
			}
			s.Windows = func(string) []Window {
				w := Window{PID: 4242}
				if !c.unknown {
					w.Registered = written.Add(c.registered)
				}
				if c.began != 0 {
					w.Began = written.Add(c.began)
				}
				return []Window{w}
			}
			s.Alive = func(int, string) bool { return true }
			r, err := s.Run()
			if err != nil {
				t.Fatal(err)
			}
			got, err := ReadBehind(s.BehindPath)
			if err != nil || r.Added != 1 || len(r.MayHaveBeenOpened) != 1 || looks != 3 || written.IsZero() {
				t.Fatalf("%d looks: %+v %v", looks, r, err)
			}
			if c.named {
				one(t, got, rel, WhyReadBefore)
			} else {
				none(t, got, rel)
			}
		})
	}
}

// A cron's or a /loop's firing ends the transcript with its line (T50); a
// typed prompt's is written after the hook.
func TestAScheduledFiring(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, c := range map[string]struct {
		b    []byte
		want bool
	}{
		"a firing":       {slices.Concat(stamped("user", "u1", "", at(0)), labLine("queue-operation", nil), node("scheduled_task_fire", "f1", "u1", at(1))), true},
		"a typed prompt": {slices.Concat(stamped("user", "u1", "", at(0)), node("scheduled_task_fire", "f1", "u1", at(1)), stamped("assistant", "a1", "f1", at(2))), false},
		"a long last line": {slices.Concat(node("scheduled_task_fire", "f1", "u1", at(1)),
			labLine("cost-state", map[string]any{"pad": strings.Repeat("x", 9<<10)})), false},
		"one line alone": {node("scheduled_task_fire", "f1", "u1", at(1)), true},
		"empty":          {nil, false},
	} {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".jsonl")
		write(t, p, c.b)
		if got, err := ScheduledFire(p); err != nil || got != c.want {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	if _, err := ScheduledFire(filepath.Join(dir, "none.jsonl")); err == nil {
		t.Error("a file not there fired")
	}
}

// The first node after the size judged is found past lines of no node, and a
// file that ends with none has none.
func TestTheFirstNodeAfterTheSizeJudged(t *testing.T) {
	t.Parallel()
	a, b, rel, _ := behind(t)
	_ = a
	_, got := b.turn(t, b.hooked(conv))
	e := one(t, got, rel, WhyBehind)
	// The window wrote its own lines with no node: still behind.
	appendTo(t, b.path(rel), leaving())
	if s := still(t, b, rel, e, 1, ""); s != StillSo {
		t.Fatalf("lines of no node: %s", s)
	}
	// What came, after lines of no node: added.
	write(t, b.path(rel)+".x", slices.Concat(labLine("queue-operation", nil), stamped("user", "u2", "a1", at(2))))
	f, err := os.Open(b.path(rel) + ".x")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if first, _, err := firstNode(f, true); err != nil || first != "u2" {
		t.Fatalf("%q %v", first, err)
	}
}

// A note's temporary file left in the folder of notes, by a hook stopped as
// it wrote it, is taken away once an hour old (the review of 15c, F15).
func TestATemporaryNoteIsTakenAway(t *testing.T) {
	a, _, _, _, _ := oldWindow(t, stopped("si1", "a1"))
	dir := filepath.Join(a.home, "exits")
	old, fresh := filepath.Join(dir, atomicfile.TempPrefix+"1"), filepath.Join(dir, atomicfile.TempPrefix+"2")
	write(t, old, []byte("{"))
	write(t, fresh, []byte("{"))
	then := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, then, then); err != nil {
		t.Fatal(err)
	}
	a.turn(t, a.hooked())
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the old one stays: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("the fresh one went: %v", err)
	}
}

// So for a silent end set aside: the end is the new file's, under the name.
func TestTheWindowsNamedOfAnEndSetAside(t *testing.T) {
	for name, c := range map[string]struct {
		registered time.Duration
		named      bool
	}{"registered 0.3 s after": {300 * time.Millisecond, true}, "registered 1 s after": {time.Second, false}} {
		t.Run(name, func(t *testing.T) {
			a, _, rel, _, _ := oldWindow(t, stopped("si1", "a1"))
			s := a.hooked()
			var placed time.Time
			s.testHook = func(step, _ string) {
				if step == "aside-placed" {
					placed = time.Now()
				}
			}
			looks := 0
			s.Open = func() (map[string]bool, error) {
				if looks++; !placed.IsZero() {
					return map[string]bool{conv: true}, nil
				}
				return map[string]bool{}, nil
			}
			s.Windows = func(string) []Window { return []Window{{PID: 4242, Registered: placed.Add(c.registered)}} }
			s.Alive = func(int, string) bool { return true }
			r, got := a.turn(t, s)
			if r.SetAside != 1 || len(r.MayHaveBeenOpened) != 1 {
				t.Fatalf("%+v", r)
			}
			if c.named {
				one(t, got, rel, WhyReadBefore)
			} else {
				none(t, got, rel)
			}
		})
	}
}

// Nothing a hook reads or writes holds a time as text: one with an offset
// loads the time zone's data, 130 ms and more in a fresh process on Windows
// (the review of 15c, F2, G7).
func TestWhatTheHooksReadHoldsNoTimeAsText(t *testing.T) {
	t.Parallel()
	timeType := reflect.TypeFor[time.Time]()
	var walk func(reflect.Type, string)
	walk = func(ty reflect.Type, at string) {
		switch ty.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			walk(ty.Elem(), at+"[]")
			return
		case reflect.Struct:
		default:
			return
		}
		for i := range ty.NumField() {
			f := ty.Field(i)
			if !f.IsExported() || f.Tag.Get("json") == "-" {
				continue
			}
			if f.Type == timeType {
				t.Errorf("%s.%s is a time written as text", at, f.Name)
				continue
			}
			walk(f.Type, at+"."+f.Name)
		}
	}
	walk(reflect.TypeFor[Behind](), "Behind")
	walk(reflect.TypeFor[Left](), "Left")
}

// Every writing of what came names the windows that may have read before it
// (the review of 15c, H3): one a turn stopped before it looked again, which
// the next turn's Forward takes forward (every window it finds, as the end is
// not known); a set-aside whose cutter's state could not be kept; and one
// whose end took the name, and waits.
func TestEveryWritingNamesItsWindows(t *testing.T) {
	t.Run("taken forward", func(t *testing.T) {
		_, b, rel, _ := behind(t)
		cutAt(t, b.hooked(), "save")
		f := b.forward(t)
		if len(f.Ended) != 1 || f.Ended[0].File != rel {
			t.Fatalf("%+v", f)
		}
		s := b.hooked(conv)
		s.Forwarded = f.Ended
		s.Windows = func(string) []Window { return []Window{{PID: 4242}} }
		s.Alive = func(int, string) bool { return true }
		_, got := b.turn(t, s)
		one(t, got, rel, WhyReadBefore)
	})
	for _, step := range []string{"the cutter's state not kept", "the end placed, and waiting"} {
		t.Run(step, func(t *testing.T) {
			a, _, rel, _, _ := oldWindow(t, stopped("si1", "a1"))
			s := a.hooked()
			var placed time.Time
			s.testHook = func(at, path string) {
				switch {
				case at == "aside-placed":
					placed = time.Now()
					if step == "the end placed, and waiting" {
						// The file under the name does not read as the end
						// any more, on every system: the rest waits. (A folder
						// in place of what was renamed aside opens on Linux,
						// and reads as written into: it does not wait there.)
						if err := os.Truncate(path, 10); err != nil {
							t.Fatal(err)
						}
					}
				case at == "aside-save" && step == "the cutter's state not kept":
					cutPath := filepath.Join(a.home, "cut.json")
					_ = os.Remove(cutPath)
					if err := os.Mkdir(cutPath, 0o700); err != nil {
						t.Fatal(err)
					}
				}
			}
			s.Open = func() (map[string]bool, error) {
				if !placed.IsZero() {
					return map[string]bool{conv: true}, nil
				}
				return map[string]bool{}, nil
			}
			s.Windows = func(string) []Window { return []Window{{PID: 4242, Registered: placed.Add(100 * time.Millisecond)}} }
			s.Alive = func(int, string) bool { return true }
			r, err := s.Run()
			if err != nil {
				t.Fatal(err)
			}
			if step == "the end placed, and waiting" && r.SetAside != 0 {
				t.Fatalf("finished: %+v", r)
			}
			got, err := ReadBehind(s.BehindPath)
			if err != nil {
				t.Fatal(err)
			}
			e := one(t, got, rel, WhyReadBefore)
			if st := still(t, a, rel, e, 4242, ""); st != StillSo {
				t.Fatalf("still: %s", st)
			}
		})
	}
}

// An entry of a reason this release does not know is not carried to the next
// turn, as one it knows is (the review of 15c, G5, H5).
func TestAReasonNotKnownIsNotCarried(t *testing.T) {
	a, _, rel, _, _ := oldWindow(t, stopped("si1", "a1"))
	s := a.hooked(conv)
	_, got := a.turn(t, s)
	one(t, got, rel, WhyPartedSilent)
	got.Entries[0].Why = "of-a-release-to-come"
	if err := writeBehind(s.BehindPath, got); err != nil {
		t.Fatal(err)
	}
	appendTo(t, a.path(rel), node("informational", "si2", "si1", at(22)))
	r, next := a.turn(t, a.hooked(conv))
	if len(r.Unsettled) != 1 || len(next.Entries) != 0 {
		t.Fatalf("carried: %+v", next)
	}
}

// What the disk's floor keeps from being added is said with how much more is
// to be free (the owner's decision of 2026-12-23).
func TestWhatTheFloorKeepsOutIsSaidWithHowMuchToFree(t *testing.T) {
	a, b, rel, base := behind(t)
	s := b.hooked()
	s.Free = func(string) (uint64, error) { return 1 << 30, nil }
	s.Floor = 1 << 30
	r, _ := b.turn(t, s)
	want := uint64(len(read(t, a.path(rel))) - len(base))
	if r.NotAdded[whyNoRoom] != 1 || r.Short != want {
		t.Fatalf("short %d, want %d: %+v", r.Short, want, r)
	}
	s.Free = func(string) (uint64, error) { return 1 << 40, nil }
	if r, _ := b.turn(t, s); r.Short != 0 || r.Added != 1 {
		t.Fatalf("with room: %+v", r)
	}
}

// What this machine itself said, after what its file holds now (its file was
// written anew, shorter), is no word of the other machine: its window is not
// named for it (mutation said-own-counts).
func TestThisMachinesOwnWordsNameNoWindow(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
	write(t, a.path(rel), base)
	a.cut(t)
	write(t, b.path(rel), base)
	age(t, b.path(rel))
	b.cut(t)
	appendTo(t, b.path(rel), slices.Concat(stamped("user", "u2", "a1", at(2)), stamped("assistant", "a2", "u2", at(3))))
	age(t, b.path(rel))
	b.cut(t)
	// Written anew, shorter: what b said is after what its file holds now.
	write(t, b.path(rel), base)
	age(t, b.path(rel))
	b.cut(t)
	r, got := b.turn(t, b.hooked(conv))
	if r.Behind != 1 {
		t.Fatalf("not behind its own words: %+v", r)
	}
	if len(got.Entries) != 0 {
		t.Fatalf("named for its own words: %+v", got.Entries)
	}
}

// An entry a turn could not compare is carried for carryFor at the most:
// judged longer ago, it is not (mutation carried-for-ever).
func TestANamedFileIsNotCarriedPastItsTime(t *testing.T) {
	a, _, rel, _, _ := oldWindow(t, stopped("si1", "a1"))
	s := a.hooked(conv)
	_, got := a.turn(t, s)
	one(t, got, rel, WhyPartedSilent)
	// Judged eleven minutes ago, then written after it was cut: not compared.
	got.Entries[0].Judged = time.Now().Add(-carryFor - time.Minute).UnixNano()
	if err := writeBehind(s.BehindPath, got); err != nil {
		t.Fatal(err)
	}
	appendTo(t, a.path(rel), node("informational", "si2", "si1", at(22)))
	r, next := a.turn(t, a.hooked(conv))
	if len(r.Unsettled) != 1 || len(next.Entries) != 0 {
		t.Fatalf("carried: %+v %+v", r.Unsettled, next.Entries)
	}
}
