package station

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/carried"
)

// The files that a profile carries, over the real group (design 61): what the
// engine says of them is what the turn goes by.

// filesPair are two machines whose default profile's files are kept alike, each
// step some minutes after the one before.
type filesPair struct {
	t          *testing.T
	laptop, pc Station
	now        *time.Time
}

func newFilesPair(t *testing.T) filesPair {
	t.Helper()
	laptop, pc := publishedPair(t)
	cycleOf(t, laptop)
	approvedIn(t, pc.Config())
	cycleOf(t, pc)
	if _, err := pc.AdoptConfig(ctx, AdoptOptions{MachineOnly: true}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(time.Hour)
	clock := func() time.Time { return now }
	laptop.clock, pc.clock = clock, clock
	p := filesPair{t, laptop, pc, &now}
	for _, s := range []Station{laptop, pc} {
		approvedIn(t, s.Config())
		cycleOf(t, s)
		r, err := s.RunFiles(ctx, "default", carried.Options{Yes: true})
		if err != nil || len(r.Steps) != 1 || r.Steps[0].What != carried.Remember { // the agent that both have
			t.Fatalf("%+v, %v", r, err)
		}
	}
	return p
}

// turn is what the scheduled cycle does of them.
func (p filesPair) turn(s Station) carried.Result {
	p.t.Helper()
	*p.now = p.now.Add(2 * time.Minute)
	var out carried.Result
	if err := s.FilesLoop(ctx, time.Now(), func(f Files) {
		if f.Err != nil {
			p.t.Fatalf("%s: %v", f.ID, f.Err)
		}
		for _, step := range f.Result.Steps {
			if step.Err != nil {
				p.t.Errorf("%s: %v", step.Path, step.Err)
			}
		}
		out = f.Result
	}); err != nil {
		p.t.Fatal(err)
	}
	return out
}

func (p filesPair) settle() {
	p.t.Helper()
	for range 2 {
		for _, s := range []Station{p.laptop, p.pc} {
			cycleOf(p.t, s)
			p.turn(s)
		}
	}
}

func liveOf(s Station, rel string) string {
	return filepath.Join(s.UserHome, ".claude", filepath.FromSlash(rel))
}

func (p filesPair) has(s Station, rel string) string {
	p.t.Helper()
	data, err := os.ReadFile(liveOf(s, rel))
	if errors.Is(err, os.ErrNotExist) {
		return "(none)"
	}
	if err != nil {
		p.t.Fatal(err)
	}
	return string(data)
}

func waitsIn(r carried.Result) []carried.Step {
	return slices.DeleteFunc(slices.Clone(r.Steps), func(s carried.Step) bool { return s.What != carried.Wait })
}

// answer gives one answer to what waits in s.
func (p filesPair) answer(s Station, a carried.Answer) {
	p.t.Helper()
	take := map[string]carried.Answer{}
	for _, w := range waitsIn(p.turn(s)) {
		take[w.Code] = a
	}
	if len(take) == 0 {
		p.t.Fatal("nothing waits")
	}
	if _, err := s.AnswerFiles(ctx, take); err != nil {
		p.t.Fatal(err)
	}
}

// Two machines' changes of one file: of other lines, both are in it on both; of
// the same ones, it waits on both, and one answer is good for the two.
func TestChangesOfOneFileOnTwoMachines(t *testing.T) {
	t.Parallel()
	p := newFilesPair(t)
	writeAt(t, liveOf(p.laptop, "CLAUDE.md"), "a\nb\nc\nd\ne\n")
	p.settle()
	if got := p.has(p.pc, "CLAUDE.md"); got != "a\nb\nc\nd\ne\n" {
		t.Fatalf("%q", got)
	}
	writeAt(t, liveOf(p.laptop, "CLAUDE.md"), "A\nb\nc\nd\ne\n")
	writeAt(t, liveOf(p.pc, "CLAUDE.md"), "a\nb\nc\nd\nE\n")
	p.turn(p.laptop)
	p.turn(p.pc)
	p.settle()
	for _, s := range []Station{p.laptop, p.pc} {
		if got := p.has(s, "CLAUDE.md"); got != "A\nb\nc\nd\nE\n" {
			t.Errorf("of other lines: %q", got)
		}
	}
	writeAt(t, liveOf(p.laptop, "CLAUDE.md"), "A\nb\nthe laptop's\nd\nE\n")
	writeAt(t, liveOf(p.pc, "CLAUDE.md"), "A\nb\nthe PC's\nd\nE\n")
	p.turn(p.laptop)
	p.turn(p.pc)
	p.settle()
	for s, own := range map[*Station]string{&p.laptop: "the laptop's", &p.pc: "the PC's"} {
		ws := waitsIn(p.turn(*s))
		if len(ws) != 1 || ws[0].Why != carried.InConflict || !strings.Contains(p.has(*s, "CLAUDE.md"), own) {
			t.Errorf("of the same lines: %+v; %q", ws, p.has(*s, "CLAUDE.md"))
		}
	}
	p.answer(p.pc, carried.TakeMine)
	p.settle()
	for _, s := range []Station{p.laptop, p.pc} {
		if got := p.has(s, "CLAUDE.md"); got != "A\nb\nthe PC's\nd\nE\n" {
			t.Errorf("answered: %q", got)
		}
		if r := p.turn(s); len(r.Steps) != 0 {
			t.Errorf("not at rest: %+v", r.Steps)
		}
	}
}

// Of two changes that the group cannot join, one is kept whole: on the machine of
// the other it waits, and the copy that the group keeps of it comes to nobody.
func TestChangesThatTheGroupCannotJoin(t *testing.T) {
	t.Parallel()
	p := newFilesPair(t)
	writeAt(t, liveOf(p.laptop, "keybindings.json"), "{\n  \"a\": 1\n}\n")
	p.settle()
	writeAt(t, liveOf(p.laptop, "keybindings.json"), "{\n  \"a\": 2\n}\n")
	writeAt(t, liveOf(p.pc, "keybindings.json"), "{\n  \"a\": 3\n}\n")
	p.turn(p.laptop)
	p.turn(p.pc)
	p.settle()
	var lost Station
	asks := 0
	for _, s := range []Station{p.laptop, p.pc} {
		if ws := waitsIn(p.turn(s)); len(ws) == 1 && ws[0].Why == carried.Both && ws[0].Beside == 1 {
			lost, asks = s, asks+1
		}
		if found, err := filepath.Glob(liveOf(s, "*conflict*")); err != nil || len(found) != 0 {
			t.Errorf("a copy came to a profile: %v, %v", found, err)
		}
	}
	if asks != 1 {
		t.Fatalf("asked on %d machines: %s, %s", asks, p.has(p.laptop, "keybindings.json"), p.has(p.pc, "keybindings.json"))
	}
	mine := p.has(lost, "keybindings.json")
	p.answer(lost, carried.TakeMine)
	p.settle()
	for _, s := range []Station{p.laptop, p.pc} {
		if got := p.has(s, "keybindings.json"); got != mine {
			t.Errorf("%q, want %q", got, mine)
		}
		if r := p.turn(s); len(r.Steps) != 0 {
			t.Errorf("not at rest: %+v", r.Steps)
		}
		for path := range rootFiles(t, s) {
			if strings.Contains(path, "conflict") {
				t.Errorf("%s is there still", path)
			}
		}
	}
}

// What the root of one machine loses is published by nobody, and is put back; what
// its owner deletes goes from both, and is told once.
func TestAFileLostAndAFileDeleted(t *testing.T) {
	t.Parallel()
	p := newFilesPair(t)
	for _, rel := range []string{"CLAUDE.md", "rules/a.md", "commands/c.md"} {
		writeAt(t, liveOf(p.laptop, rel), "the text of "+rel+"\n")
	}
	p.settle()
	root, err := p.laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "global", "files", "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(root, "global", "files", "rules", "a.md"), "\x00\x00\x00\x00")
	r, err := p.laptop.Config().WorkspaceSync(ctx, WorkspaceOptions{})
	if err != nil || r.Published != 0 || !slices.Equal(slices.Sorted(slices.Values(r.Lost)), []string{"global/files/CLAUDE.md", "global/files/rules/a.md"}) {
		t.Errorf("published %d, lost %v, %v", r.Published, r.Lost, err)
	}
	put := p.turn(p.laptop)
	if len(put.Steps) != 2 || put.Steps[0].What != carried.PutBack || !put.Steps[0].Did || !put.Steps[1].Did {
		t.Errorf("%+v", put.Steps)
	}
	p.settle()
	for _, s := range []Station{p.laptop, p.pc} {
		if p.has(s, "CLAUDE.md") != "the text of CLAUDE.md\n" || p.has(s, "rules/a.md") != "the text of rules/a.md\n" || readRoot(t, s, "global/files/rules/a.md") != "the text of rules/a.md\n" {
			t.Errorf("%q, %q", p.has(s, "CLAUDE.md"), p.has(s, "rules/a.md"))
		}
	}

	told := func(s Station) []string {
		t.Helper()
		w := s.WhatWaits(ctx, "x", time.Now())
		if err := w.Remember(); err != nil || len(w.Unread) != 0 {
			t.Errorf("unread %v, %v", w.Unread, err)
		}
		return slices.Concat(w.Files.Came, []string{"/"}, w.Files.Went, []string{"/"}, w.Files.Gone, []string{"/"}, w.Files.Asks)
	}
	if got := told(p.pc); !slices.Equal(got, []string{"CLAUDE.md", "a.md", "c.md", "/", "/", "/"}) {
		t.Errorf("what came is told as %v", got)
	}
	if err := os.Remove(liveOf(p.laptop, "commands/c.md")); err != nil {
		t.Fatal(err)
	}
	p.turn(p.laptop)
	p.turn(p.laptop)
	p.settle()
	if got := p.has(p.pc, "commands/c.md"); got != "(none)" {
		t.Errorf("it is there still: %q", got)
	}
	if got := told(p.pc); !slices.Equal(got, []string{"/", "c.md", "/", "/"}) {
		t.Errorf("what went is told as %v", got)
	}
	if got := told(p.laptop); !slices.Equal(got, []string{"/", "/", "c.md", "/"}) {
		t.Errorf("what was deleted is told as %v", got)
	}
	if got := told(p.pc); len(got) != 3 {
		t.Errorf("told again: %v", got)
	}
}

// What the group's own scan takes for a secret, by its name, never leaves, and is
// not said to be alike; with no yes a profile is not looked into by a cycle.
func TestFilesThatTheGroupWouldHold(t *testing.T) {
	t.Parallel()
	p := newFilesPair(t)
	writeAt(t, liveOf(p.laptop, "agents/credentials.md"), "an agent of credentials\n")
	if ws := waitsIn(p.turn(p.laptop)); len(ws) != 1 || ws[0].Why != carried.Refused {
		t.Errorf("%+v", ws)
	}
	if _, err := p.laptop.AnswerFiles(ctx, map[string]carried.Answer{"00000000": carried.TakeMine}); !errors.Is(err, ErrNoCode) {
		t.Errorf("%v", err)
	}
	if w := p.laptop.WhatWaits(ctx, "x", time.Now()); !slices.Equal(w.Files.Asks, []string{"credentials.md"}) {
		t.Errorf("%+v", w.Files)
	}
	p.answer(p.laptop, carried.TakeApart)
	if ws := waitsIn(p.turn(p.laptop)); len(ws) != 0 {
		t.Errorf("%+v", ws)
	}
	now, err := p.laptop.FilesNow(ctx)
	if err != nil {
		t.Fatal(err)
	}
	on := map[string]bool{}
	for _, n := range now {
		on[n.ID] = !n.Yes.IsZero()
	}
	if !maps.Equal(on, map[string]bool{"default": true, "work": false}) {
		t.Errorf("%v", on)
	}
	if _, err := p.laptop.RunFiles(ctx, "none", carried.Options{Yes: true}); !errors.Is(err, ErrNoProfile) {
		t.Errorf("%v", err)
	}
	// Nobody's turn for a day, seen twice, is told.
	day := p.now.Add(staleAfter + time.Hour)
	saw := p.laptop.readSeen()
	if got := p.laptop.filesStopped(saw, day); len(got) != 0 {
		t.Errorf("seen for the first time: %v", got)
	}
	saw.keep()
	if got := p.laptop.filesStopped(p.laptop.readSeen(), day.Add(seenAgain+time.Minute)); !slices.Equal(got, []string{"default"}) {
		t.Errorf("seen again: %v", got)
	}
	if was, err := p.laptop.StopFiles("default"); !was || err != nil {
		t.Errorf("%v, %v", was, err)
	}
	if r := p.turn(p.laptop); len(r.Steps)+r.Alike != 0 {
		t.Errorf("it goes on: %+v", r)
	}
}

// The laptop's change is in the PC's, which has one more: the group keeps the PC's
// text whole, and nothing was lost to ask about.
func TestAChangeThatTheOthersHas(t *testing.T) {
	t.Parallel()
	p := newFilesPair(t)
	writeAt(t, liveOf(p.laptop, "CLAUDE.md"), "a\nb\nc\nd\ne\n")
	p.settle()
	writeAt(t, liveOf(p.laptop, "CLAUDE.md"), "A\nb\nc\nd\ne\n")
	writeAt(t, liveOf(p.pc, "CLAUDE.md"), "A\nb\nc\nd\nE\n")
	p.turn(p.laptop)
	p.turn(p.pc)
	p.settle()
	for _, s := range []Station{p.laptop, p.pc} {
		if got := p.has(s, "CLAUDE.md"); got != "A\nb\nc\nd\nE\n" || len(waitsIn(p.turn(s))) != 0 {
			t.Errorf("%q, %+v", got, waitsIn(p.turn(s)))
		}
	}
}

// Two folders of one name but for its capitals are one on Windows: the files of
// both come to both.
func TestFoldersOfOtherCapitals(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("they are two folders here")
	}
	t.Parallel()
	p := newFilesPair(t)
	writeAt(t, liveOf(p.laptop, "commands/Git/x.md"), "x\n")
	writeAt(t, liveOf(p.pc, "commands/git/y.md"), "y\n")
	p.turn(p.laptop)
	p.turn(p.pc)
	p.settle()
	p.settle()
	for _, s := range []Station{p.laptop, p.pc} {
		if p.has(s, "commands/git/x.md") != "x\n" || p.has(s, "commands/git/y.md") != "y\n" {
			t.Errorf("%q, %q", p.has(s, "commands/git/x.md"), p.has(s, "commands/git/y.md"))
		}
		if r := p.turn(s); len(r.Steps) != 0 {
			t.Errorf("not at rest: %+v", r.Steps)
		}
	}
}

// A cycle puts back what the root lost of them with a yes to nobody's files.
func TestACyclePutsBackWithNoYes(t *testing.T) {
	t.Parallel()
	laptop, _ := publishedPair(t)
	const rel = "profiles/default/files/agents/x.md"
	want := readRoot(t, laptop, rel)
	root, err := laptop.Config().Root()
	if err != nil || want == "" {
		t.Fatal(want, err)
	}
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
	if r, _, err := laptop.ConfigSync(ctx, WorkspaceOptions{}, time.Now()); err != nil || !slices.Equal(r.Lost, []string{rel}) {
		t.Errorf("lost %v, %v", r.Lost, err)
	}
	if got := readRoot(t, laptop, rel); got != want {
		t.Errorf("%q", got)
	}
	if r, _, err := laptop.ConfigSync(ctx, WorkspaceOptions{}, time.Now()); err != nil || len(r.Lost)+r.Published != 0 {
		t.Errorf("the next: lost %v, published %d, %v", r.Lost, r.Published, err)
	}
}
