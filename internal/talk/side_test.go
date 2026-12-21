package talk

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const sideRel = project + "/" + conv + "/subagents/agent-x.meta.json"

// sided sets up a conversation of a's with a side file at its first version,
// written at first, cut ten minutes ago: when a piece is first found here is
// the real time, and a machine's clock is behind it but where a test says.
func sided(t *testing.T, first time.Time) (a, b *machine) {
	t.Helper()
	root := t.TempDir()
	a, b = newMachine(t, machineA, root), newMachine(t, machineB, root)
	a.clock, b.clock = time.Now().Add(-10*time.Minute), time.Now().Add(-10*time.Minute)
	write(t, a.path(project+"/"+conv+".jsonl"), stamped("user", "u1", "", at(0)))
	version(t, a, "version 1", first)
	return a, b
}

// version writes the side file on m as content, of time at, and cuts it.
func version(t *testing.T, m *machine, content string, at time.Time) {
	t.Helper()
	write(t, m.path(sideRel), []byte(content))
	if err := os.Chtimes(m.path(sideRel), at, at); err != nil {
		t.Fatal(err)
	}
	m.cut(t)
}

// A side file this machine has none of is placed at its newest version by its
// writer's time: its versions are no two ends (research 73, side files).
func TestASideFileNotHereIsPlacedAtItsNewest(t *testing.T) {
	now := time.Now()
	a, b := sided(t, now.Add(-time.Hour))
	a.clock = now.Add(-5 * time.Minute)
	version(t, a, "version 2, longer", now.Add(-30*time.Minute))
	r := b.runPlace(t)
	if r.Placed != 2 || r.NotPlaced["more than one end"] != 0 || len(r.Forks) != 0 {
		t.Fatalf("%+v", r)
	}
	if got := read(t, b.path(sideRel)); string(got) != "version 2, longer" {
		t.Fatalf("%q", got)
	}
}

// A version that came after this machine's copy, and whose writer's time is
// later, is put in its place whole; nothing of it is sent back.
func TestASideFileNewerByBothCountsIsPutInPlace(t *testing.T) {
	now := time.Now()
	a, b := sided(t, now.Add(-time.Hour))
	if r := b.runPlace(t); r.Placed != 2 {
		t.Fatalf("%+v", r)
	}
	a.clock = now.Add(-5 * time.Minute)
	version(t, a, "version 2", now.Add(-30*time.Minute))
	r := b.runPlace(t)
	if r.SidePut != 1 || len(r.TwoMachines) != 0 {
		t.Fatalf("%+v", r)
	}
	if got := read(t, b.path(sideRel)); string(got) != "version 2" {
		t.Fatalf("%q", got)
	}
	if info, err := os.Stat(b.path(sideRel)); err != nil || !info.ModTime().Equal(now.Add(-30*time.Minute)) {
		t.Fatalf("its time is not its writer's: %v %v", info.ModTime(), err)
	}
	if cr := b.cut(t); cr.Pieces != 0 {
		t.Fatalf("sent back: %+v", cr)
	}
	if r := b.runPlace(t); r.SidePut != 0 {
		t.Fatalf("put again: %+v", r)
	}
	// What this machine writes after it goes to the other.
	b.clock = now.Add(-time.Minute)
	version(t, b, "version 3", now.Add(-10*time.Minute))
	if r := a.runPlace(t); r.SidePut != 1 {
		t.Fatalf("back: %+v", r)
	}
	if got := read(t, a.path(sideRel)); string(got) != "version 3" {
		t.Fatalf("%q", got)
	}
}

// This machine wrote its own after the other's came, its clock behind: the
// counts disagree, and it was changed on two machines. Its own stays, and it
// is said (the owner's D15b-2; research 74, 7).
func TestASideFileChangedOnTwoMachinesKeepsItsOwn(t *testing.T) {
	now := time.Now()
	a, b := sided(t, now.Add(-time.Hour))
	b.runPlace(t)
	a.clock = now.Add(-5 * time.Minute)
	version(t, a, "version 2, the other's", now.Add(-10*time.Minute))
	b.runShadow(t) // found here, as the cycle brings it
	b.clock = now.Add(2 * time.Minute)
	version(t, b, "version 2, this one's", now.Add(-20*time.Minute))
	r := b.runPlace(t)
	if r.SidePut != 0 || len(r.TwoMachines) != 1 || r.TwoMachines[0] != sideRel {
		t.Fatalf("%+v", r)
	}
	if got := read(t, b.path(sideRel)); string(got) != "version 2, this one's" {
		t.Fatalf("%q", got)
	}
	// The other machine keeps its own too.
	if r := a.runPlace(t); r.SidePut != 0 || len(r.TwoMachines) != 1 {
		t.Fatalf("the other: %+v", r)
	}
	if got := read(t, a.path(sideRel)); string(got) != "version 2, the other's" {
		t.Fatalf("%q", got)
	}
}

// This machine's own version was cut before the other's came, and the other's
// writer's time is later: newer by both, put in place.
func TestASideFileThatCameAfterThisMachinesOwnIsPutInPlace(t *testing.T) {
	now := time.Now()
	a, b := sided(t, now.Add(-time.Hour))
	b.runPlace(t)
	b.clock = now.Add(-time.Minute)
	version(t, b, "version 2, this one's", now.Add(-20*time.Minute))
	a.runShadow(t)
	a.clock = now.Add(-5 * time.Minute)
	version(t, a, "version 3, the other's", now.Add(-10*time.Minute))
	if r := b.runPlace(t); r.SidePut != 1 {
		t.Fatalf("%+v", r)
	}
	if got := read(t, b.path(sideRel)); string(got) != "version 3, the other's" {
		t.Fatalf("%q", got)
	}
}

// Its conversation open here, a side file is not put in place; nor one
// written in the last minute.
func TestASideFileOfAnOpenConversationWaits(t *testing.T) {
	now := time.Now()
	a, b := sided(t, now.Add(-time.Hour))
	b.runPlace(t)
	a.clock = now.Add(-5 * time.Minute)
	version(t, a, "version 2", now.Add(-30*time.Minute))
	if r := b.runPlace(t, conv); r.SidePut != 0 || r.NotAdded[whyOpen] != 1 {
		t.Fatalf("%+v", r)
	}
	if got := read(t, b.path(sideRel)); string(got) != "version 1" {
		t.Fatalf("%q", got)
	}
}

// A side file this machine wrote in the last minute waits, though a version
// newer by both counts came after it.
func TestASideFileWrittenInTheLastMinuteWaits(t *testing.T) {
	now := time.Now()
	a, b := sided(t, now.Add(-time.Hour))
	b.runPlace(t)
	b.clock = now.Add(-30 * time.Second)
	version(t, b, "version 2, this one's", now.Add(-30*time.Second))
	a.clock = now.Add(-5 * time.Minute)
	version(t, a, "version 3, the other's", now.Add(time.Minute))
	if r := b.runPlace(t); r.SidePut != 0 || r.NotAdded[whyTouched] != 1 {
		t.Fatalf("%+v", r)
	}
	if got := read(t, b.path(sideRel)); string(got) != "version 2, this one's" {
		t.Fatalf("%q", got)
	}
}

// A temporary file of this program's own, left in a conversation's folder by
// a turn stopped as it put a file in place, is never sent.
func TestThisProgramsTemporaryFilesAreNotCut(t *testing.T) {
	a := newMachine(t, machineA, t.TempDir())
	write(t, a.path(project+"/"+conv+".jsonl"), stamped("user", "u1", "", at(0)))
	write(t, a.path(project+"/"+conv+"/subagents/.tmp-123456"), []byte("half"))
	if r := a.cut(t); r.Files != 1 {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(filepath.Join(a.root, project, conv, "subagents")); err == nil {
		t.Fatal("a piece of it was made")
	}
}
