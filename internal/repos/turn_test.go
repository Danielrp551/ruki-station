package repos

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// clock is a test's: a turn of six hours later is a turn's later.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time       { return c.now }
func (c *clock) pass(d time.Duration) { c.now = c.now.Add(d) }

// twoMachines are a laptop and a PC of the lab, sharing a config group's
// root as if its cycles had carried every record: the laptop has a
// repository, the PC none.
func twoMachines(t *testing.T, l *lab) (laptop, pc Machine, c *clock) {
	t.Helper()
	c = &clock{now: time.Now()}
	croot := t.TempDir()
	write := func(id string) func([]byte) error {
		return func(data []byte) error {
			full := filepath.Join(croot, filepath.FromSlash(RecordFile(id)))
			if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
				return err
			}
			return os.WriteFile(full, data, 0o600)
		}
	}
	g := l.git(t, filepath.Join(t.TempDir(), "asked"))
	room := func(string) (uint64, error) { return 1 << 40, nil }
	laptop = Machine{ID: machineA, Root: t.TempDir(), Dir: t.TempDir(), ConfigRoot: croot, Others: []string{machineA, machineB},
		Git: g, Free: room, Write: write(machineA), Now: c.Now, base: l.base}
	pc = Machine{ID: machineB, Root: t.TempDir(), Dir: t.TempDir(), ConfigRoot: croot, Others: []string{machineA, machineB},
		Git: g, Free: room, Write: write(machineB), Now: c.Now, base: l.base}
	return laptop, pc, c
}

var onAC = TurnOptions{Battery: func() bool { return false }, Metered: func() bool { return false }}

func turn(t *testing.T, m Machine, o TurnOptions) TurnReport {
	t.Helper()
	r, err := Turn(context.Background(), m, o)
	if err != nil {
		t.Fatalf("the turn of %s: %v", m.ID[:4], err)
	}
	return r
}

// The repositories follow, end to end: the laptop's record goes, the PC
// waits for a yes, clones by itself once it has one, not on battery; a
// repository removed on the PC is never cloned back there, and the laptop
// keeps its copy and says so; one moved on the laptop is cloned at its new
// path, and its old path is not cloned back on the laptop (84, B1).
func TestTurnsFollow(t *testing.T) {
	l := newLab(t)
	l.serve(t, "example-org", "tool", map[string]string{"main.go": "package main\n"})
	laptop, pc, c := twoMachines(t, l)
	tool := repoAt(t, laptop.Root, "work/tool")
	plainGit(t, tool, "remote", "add", "origin", "https://github.com/example-org/tool.git")
	plainGit(t, tool, "update-ref", "refs/remotes/origin/main", "HEAD")

	if r := turn(t, laptop, onAC); !r.Scanned || !r.Recorded || r.Found != 1 {
		t.Fatalf("the laptop's first turn: %+v", r)
	}
	r := turn(t, pc, onAC)
	if len(r.Cloned) > 0 || r.Summary.Waiting["example-org"] != 1 {
		t.Fatalf("the PC cloned with no yes, or says nothing waits: %+v %+v", r, r.Summary)
	}
	s := open(t, pc)
	if err := s.Approve("example-org", "lab-reader"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	battery := onAC
	battery.Battery = func() bool { return true }
	if r := turn(t, pc, battery); len(r.Cloned) > 0 || r.Held == "" {
		t.Fatalf("the PC cloned on battery: %+v", r)
	}
	metered := onAC
	metered.Metered = func() bool { return true }
	if r := turn(t, pc, metered); len(r.Cloned) > 0 || r.Held == "" {
		t.Fatalf("the PC cloned on a metered connection: %+v", r)
	}
	if r := turn(t, pc, onAC); !slices.Equal(r.Cloned, []string{"work/tool"}) {
		t.Fatalf("the PC did not clone what it had a yes for: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(pc.Root, "work", "tool", "main.go")); err != nil {
		t.Fatal(err)
	}
	st, _ := LoadState(pc.Dir)
	if len(st.Came) != 1 {
		t.Errorf("what came is not kept for the notices: %+v", st.Came)
	}

	// The owner removes it on the PC: after the next scan it is gone there,
	// never cloned back, and the laptop keeps its copy and says so.
	if err := os.RemoveAll(filepath.Join(pc.Root, "work", "tool")); err != nil {
		t.Fatal(err)
	}
	c.pass(7 * time.Hour)
	if r := turn(t, pc, onAC); len(r.Cloned) > 0 || !r.Recorded {
		t.Fatalf("the PC cloned back what was removed there, or did not say it is gone: %+v", r)
	}
	if _, err := os.Lstat(filepath.Join(pc.Root, "work", "tool")); !os.IsNotExist(err) {
		t.Fatal("the PC cloned back what was removed there")
	}
	if r := turn(t, laptop, onAC); !slices.Equal(r.Summary.GoneThere, []string{"work/tool"}) {
		t.Fatalf("the laptop does not say the PC lost it: %+v", r.Summary)
	}
	if _, err := os.Stat(tool); err != nil {
		t.Fatal("the laptop's copy is gone")
	}

}

// A repository moved on the laptop, which the PC has at its old path: the PC
// clones it at the new one, keeps its copy at the old one and says so, and
// the laptop never clones the PC's copy back where it moved it from, which
// would make two copies on each machine (84, B1).
func TestTurnsDoNotUndoAMove(t *testing.T) {
	l := newLab(t)
	l.serve(t, "example-org", "tool", map[string]string{"main.go": "package main\n"})
	laptop, pc, c := twoMachines(t, l)
	tool := repoAt(t, laptop.Root, "work/tool")
	plainGit(t, tool, "remote", "add", "origin", "https://github.com/example-org/tool.git")
	for _, m := range []Machine{laptop, pc} {
		s := open(t, m)
		if err := s.Approve("example-org", "lab-reader"); err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
	turn(t, laptop, onAC)
	if r := turn(t, pc, onAC); !slices.Equal(r.Cloned, []string{"work/tool"}) {
		t.Fatalf("the PC did not clone it: %+v", r)
	}
	if err := os.MkdirAll(filepath.Join(laptop.Root, "moved"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tool, filepath.Join(laptop.Root, "moved", "tool")); err != nil {
		t.Fatal(err)
	}
	c.pass(7 * time.Hour)
	if r := turn(t, laptop, onAC); !r.Recorded {
		t.Fatalf("the laptop's record of the move was not written: %+v", r)
	}
	r := turn(t, pc, onAC)
	if !slices.Equal(r.Cloned, []string{"moved/tool"}) {
		t.Fatalf("the PC did not clone the moved one: %+v", r)
	}
	if !slices.Equal(r.Summary.GoneThere, []string{"work/tool"}) {
		t.Errorf("the PC does not say its copy at the old path is gone on the laptop: %+v", r.Summary)
	}
	if _, err := os.Stat(filepath.Join(pc.Root, "work", "tool", "main.go")); err != nil {
		t.Error("the PC's copy at the old path is gone")
	}
	c.pass(7 * time.Hour)
	if r := turn(t, pc, onAC); !r.Recorded {
		t.Fatalf("the PC's record was not written: %+v", r) // it names both paths
	}
	if r := turn(t, laptop, onAC); len(r.Cloned) > 0 {
		t.Fatalf("the laptop cloned back where it moved one from: %+v", r)
	}
	if _, err := os.Lstat(filepath.Join(laptop.Root, "work", "tool")); !os.IsNotExist(err) {
		t.Fatal("the laptop has the old path again")
	}
}

// A record is written when it changed and at most every six hours; a scan
// is made at most as often.
func TestTurnRecordsAtMostEverySixHours(t *testing.T) {
	l := newLab(t)
	laptop, _, c := twoMachines(t, l)
	repoAt(t, laptop.Root, "a")
	if r := turn(t, laptop, onAC); !r.Recorded {
		t.Fatalf("%+v", r)
	}
	repoAt(t, laptop.Root, "b")
	c.pass(time.Hour)
	if r := turn(t, laptop, onAC); r.Scanned || r.Recorded {
		t.Fatalf("a turn an hour later scanned or wrote: %+v", r)
	}
	c.pass(6 * time.Hour)
	if r := turn(t, laptop, onAC); !r.Scanned || !r.Recorded || r.Found != 2 {
		t.Fatalf("a turn six hours later: %+v", r)
	}
	c.pass(7 * time.Hour)
	if r := turn(t, laptop, onAC); !r.Scanned || r.Recorded {
		t.Fatalf("a record that did not change was written again: %+v", r)
	}
}
