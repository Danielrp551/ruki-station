package talk

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func (m *machine) placer(open ...string) Shadow {
	s := m.shadow(open...)
	s.Place = true
	return s
}

func (m *machine) runPlace(t *testing.T, open ...string) ShadowReport {
	t.Helper()
	r, err := m.placer(open...).Run()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range r.Problems {
		t.Errorf("place on %s: %s", m.id[:1], p)
	}
	return r
}

// A conversation that came, and that this machine has none of, goes into
// Claude Code's folder with the bytes it has on the other machine, is cut on
// from there, and is no more in the shadow.
func TestAConversationThatCameIsPlaced(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	// A time gone by: a time to come is placed as now.
	a.clock = time.Unix(1_700_000_000, 0)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2")))
	write(t, a.path(project+"/"+conv+"/tool-results/toolu_1.txt"), []byte("a result"))
	a.cut(t)
	r := b.runPlace(t)
	if r.Placed != 2 || r.Held != 0 || len(r.NotPlaced) != 0 {
		t.Fatalf("%+v", r)
	}
	if got := read(t, b.path(rel)); !bytes.Equal(got, read(t, a.path(rel))) {
		t.Fatal("what was placed is not the other machine's file")
	}
	if got := read(t, b.path(project+"/"+conv+"/tool-results/toolu_1.txt")); string(got) != "a result" {
		t.Fatalf("the tool's result: %q", got)
	}
	if _, err := os.Stat(filepath.Join(b.home, "shadow", filepath.FromSlash(rel))); err == nil {
		t.Fatal("the shadow still holds it")
	}
	// Cut on from there: nothing to send of it.
	if cr := b.cut(t); cr.Pieces != 0 {
		t.Fatalf("a placed file was cut again: %+v", cr)
	}
	// Its time is when the other machine last wrote it.
	if info, err := os.Stat(b.path(rel)); err != nil || info.ModTime().Unix() != a.clock.Unix() {
		t.Fatalf("its time: %v, %v", info.ModTime(), err)
	}
	// What the other machine says next leaves this file behind, written into
	// by no one in this delivery: its conversation is open here.
	appendTo(t, a.path(rel), talkLine("user", "u2", "a1", "t3"))
	a.cut(t)
	if r := b.runPlace(t, conv); r.Behind != 1 || r.Placed != 0 || r.Written != 0 {
		t.Fatalf("after it grew there: %+v", r)
	}
	// What this machine says next goes on from what it was placed as.
	appendTo(t, b.path(rel), talkLine("user", "ub", "a1", "t4"))
	if cr := b.cut(t); cr.Pieces != 1 || len(cr.Anew) != 0 {
		t.Fatalf("going on here: %+v", cr)
	}
}

func TestWhatIsNotToBePlacedIsNot(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)

	// Open here (its id registered): staged, not placed.
	if r := b.runPlace(t, conv); r.Placed != 0 || r.NotPlaced["open here"] != 1 || r.Held != 1 {
		t.Fatalf("open: %+v", r)
	}
	// Older than this machine keeps: neither placed nor kept.
	old := b.placer()
	old.KeepDays = 1
	old.Now = func() time.Time { return a.clock.Add(48 * time.Hour) }
	if r, _ := old.Run(); r.Placed != 0 || r.NotPlaced["older than this machine keeps"] != 1 {
		t.Fatalf("old: %+v", r)
	}
	// Placed, then deleted here (aged out, or by a person): not brought back.
	if r := b.runPlace(t); r.Placed != 1 {
		t.Fatalf("%+v", r)
	}
	if err := os.Remove(b.path(rel)); err != nil {
		t.Fatal(err)
	}
	appendTo(t, a.path(rel), talkLine("assistant", "a1", "u1", "t2"))
	a.cut(t)
	if r := b.runPlace(t); r.Placed != 0 || r.NotPlaced["gone here"] != 1 || r.Held != 0 {
		t.Fatalf("gone: %+v", r)
	}
	if _, err := os.Stat(b.path(rel)); err == nil {
		t.Fatal("a conversation gone here came back")
	}
}

func TestTwoEndsAreNotPlaced(t *testing.T) {
	root := t.TempDir()
	a, c, b := newMachine(t, machineA, root), newMachine(t, "cccccccccccccccccccccccccccccccc", root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := talkLine("user", "u1", "", "t1")
	write(t, a.path(rel), base)
	write(t, c.path(rel), base)
	a.cut(t)
	c.cut(t)
	appendTo(t, a.path(rel), talkLine("user", "ua", "u1", "t2"))
	appendTo(t, c.path(rel), talkLine("user", "uc", "u1", "t3"))
	a.cut(t)
	c.cut(t)
	if r := b.runPlace(t); r.Placed != 0 || r.NotPlaced["more than one end"] != 1 {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(b.path(rel)); err == nil {
		t.Fatal("one of two ends was placed")
	}
}

// A file that took the name between the look and the placing is never
// written over.
func TestAFileThereIsNeverWrittenOver(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	b.runShadow(t) // put together, placing off
	var state shadowState
	if err := json.Unmarshal(read(t, filepath.Join(b.home, "shadow.json")), &state); err != nil {
		t.Fatal(err)
	}
	ix, _ := LoadIndex(root, filepath.Join(t.TempDir(), "ix.json"))
	heads, _ := TreeOf(rel, ix.Pieces[rel]).Heads()
	write(t, b.path(rel), []byte("its own\n"))
	if _, err := b.placer().place(rel, heads[0], rel, state.Files[rel], time.Now(), nil); !errors.Is(err, errPlaced) {
		t.Fatalf("placed over a file: %v", err)
	}
	if got := read(t, b.path(rel)); string(got) != "its own\n" {
		t.Fatalf("the file here is %q", got)
	}
}

// What the shadow does not hold whole, as its state says, is never placed.
func TestWhatTheShadowDoesNotHoldWholeIsNotPlaced(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	b.runShadow(t)
	var state shadowState
	if err := json.Unmarshal(read(t, filepath.Join(b.home, "shadow.json")), &state); err != nil {
		t.Fatal(err)
	}
	ix, _ := LoadIndex(root, filepath.Join(t.TempDir(), "ix.json"))
	heads, _ := TreeOf(rel, ix.Pieces[rel]).Heads()
	was := state.Files[rel]
	was.Sum = sumOf([]byte("another content"))
	if _, err := b.placer().place(rel, heads[0], rel, was, time.Now(), nil); err == nil {
		t.Fatal("placed what the shadow does not hold whole")
	}
	if _, err := os.Stat(b.path(rel)); err == nil {
		t.Fatal("it is there")
	}
}

// stamped is a line of a conversation at a time Claude Code would write.
func stamped(kind, uuid, parent string, at time.Time) []byte {
	return talkLine(kind, uuid, parent, at.UTC().Format(time.RFC3339Nano))
}

// A placed conversation is dated at its last line, and its age is that line's,
// not when it was cut (found by the independent review, 71).
func TestAPlacedConversationIsDatedAtItsLastLine(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	last := time.Date(2026, 11, 3, 10, 30, 0, 0, time.UTC)
	write(t, a.path(rel), slices.Concat(stamped("user", "u1", "", last.Add(-time.Hour)), stamped("assistant", "a1", "u1", last), talkLine("control", "", "", "")))
	a.cut(t)
	young := b.placer()
	young.KeepDays = 30
	young.Now = func() time.Time { return last.Add(40 * 24 * time.Hour) }
	if r, _ := young.Run(); r.Placed != 0 || r.NotPlaced["older than this machine keeps"] != 1 {
		t.Fatalf("cut today, its last line 40 days ago, it was placed: %+v", r)
	}
	if r := b.runPlace(t); r.Placed != 1 {
		t.Fatalf("%+v", r)
	}
	if info, err := os.Stat(b.path(rel)); err != nil || !info.ModTime().Equal(last) {
		t.Fatalf("its time: %v, %v", info.ModTime(), err)
	}
}

// What the cutter remembers that does not read places nothing, and is never
// written over (71, the blocker).
func TestACutterStateThatDoesNotReadPlacesNothing(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	broken := []byte("{not json")
	write(t, filepath.Join(b.home, "cut.json"), broken)
	r, err := b.placer().Run()
	if err != nil || r.Placed != 0 || len(r.Problems) == 0 {
		t.Fatalf("%+v %v", r, err)
	}
	if got := read(t, filepath.Join(b.home, "cut.json")); !bytes.Equal(got, broken) {
		t.Fatal("what the cutter remembers was written over")
	}
	if _, err := os.Stat(b.path(rel)); err == nil {
		t.Fatal("placed")
	}
}

// A file of a conversation's folder goes only with its conversation: never
// one of a conversation gone here, nor one whose conversation is not here.
func TestAConversationsFolderGoesWithIt(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	side := project + "/" + conv + "/subagents/agent-x.jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	write(t, a.path(side), talkLine("assistant", "s1", "", "t1"))
	a.cut(t)
	// Its conversation open here: neither goes.
	if r := b.runPlace(t, conv); r.Placed != 0 || r.NotPlaced["its conversation is not here"] != 1 {
		t.Fatalf("open: %+v", r)
	}
	if r := b.runPlace(t); r.Placed != 2 {
		t.Fatalf("%+v", r)
	}
	if got := read(t, b.path(side)); !bytes.Equal(got, read(t, a.path(side))) {
		t.Fatal("the subagent is not as there")
	}
	// The conversation deleted here; a new subagent of it comes: not placed.
	if err := os.RemoveAll(b.path(project + "/" + conv)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(b.path(rel)); err != nil {
		t.Fatal(err)
	}
	write(t, a.path(project+"/"+conv+"/subagents/agent-y.jsonl"), talkLine("assistant", "s2", "", "t2"))
	a.cut(t)
	if r := b.runPlace(t); r.Placed != 0 || r.NotPlaced["gone here"] != 3 {
		t.Fatalf("gone: %+v", r)
	}
}

// A conversation whose id is here in another project is not placed: one id in
// two projects is found by neither.
func TestAConversationHereInAnotherProjectIsNotPlaced(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	write(t, a.path(project+"/"+conv+".jsonl"), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	write(t, b.path("C--src-moved/"+conv+".jsonl"), talkLine("user", "u1", "", "t1"))
	if r := b.runPlace(t); r.Placed != 0 || r.NotPlaced["its conversation is here in another project"] != 1 {
		t.Fatalf("%+v", r)
	}
}

// A conversation cut into a piece that ends in the middle of a line, as a line
// longer than a piece leaves, is not placed until its line ends.
func TestAConversationEndingMidLineIsNotPlaced(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), bytes.Repeat([]byte("z"), MaxPiece+10))
	a.cut(t)
	if r := b.runPlace(t); r.Placed != 0 || r.NotPlaced["it ends in the middle of a line"] != 1 {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(b.path(rel)); err == nil {
		t.Fatal("placed mid-line")
	}
}

// A file the cutter does not know, whose content the group has whole, is taken
// as cut: nothing is sent again (a turn stopped between placing and
// remembering, 71).
func TestAFileTheGroupHasWholeIsNotCutAgain(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2")))
	a.cut(t)
	write(t, b.path(rel), read(t, a.path(rel)))
	if r := b.cut(t); r.Pieces != 0 {
		t.Fatalf("a file the group has whole was cut again: %+v", r)
	}
	appendTo(t, b.path(rel), talkLine("user", "u2", "a1", "t3"))
	if r := b.cut(t); r.Pieces != 1 || len(r.Anew) != 0 {
		t.Fatalf("going on: %+v", r)
	}
	if sr := a.runShadow(t); len(sr.Forks) != 0 || sr.Behind != 1 {
		t.Fatalf("the laptop: %+v", sr)
	}
}

// A session that opens the conversation as it is about to be placed stops it.
func TestASessionOpenedAsItIsPlacedStopsIt(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	s := b.placer()
	calls := 0
	s.Open = func() (map[string]bool, error) {
		calls++
		if calls == 1 {
			return map[string]bool{}, nil
		}
		return map[string]bool{conv: true}, nil
	}
	r, err := s.Run()
	if err != nil || r.Placed != 0 || r.NotPlaced["open here"] != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := os.Stat(b.path(rel)); err == nil {
		t.Fatal("placed while it opened")
	}
}

// A file of the shadow with another name (one placed whose name there could
// not be taken away) is never written into: what changes there goes beside.
func TestAShadowFileWithAnotherNameIsNeverWrittenInto(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	b.runShadow(t)
	shadowFile := filepath.Join(b.home, "shadow", filepath.FromSlash(rel))
	other := filepath.Join(t.TempDir(), "other.jsonl")
	if err := os.Link(shadowFile, other); err != nil {
		t.Skip("no hard links here:", err)
	}
	before := read(t, other)
	appendTo(t, a.path(rel), talkLine("assistant", "a1", "u1", "t2"))
	a.cut(t)
	b.runShadow(t)
	if got := read(t, other); !bytes.Equal(got, before) {
		t.Fatal("a file with another name was written into")
	}
	if got := read(t, shadowFile); !bytes.Equal(got, read(t, a.path(rel))) {
		t.Fatal("the shadow did not take what came")
	}
}
