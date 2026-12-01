package reconcile

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
)

// trio makes three members of one remote, each with its memory folder: the
// laptop made it and enrolled the PC and the work machine.
func trio(t *testing.T) (laptop, pc, work station) {
	t.Helper()
	l, p, root := pair(t)
	w := machine(t, root)
	enroll(t, l, w)
	return station{l, tree{t.TempDir()}}, station{p, tree{t.TempDir()}}, station{w, tree{t.TempDir()}}
}

// cycleFails runs a cycle that must fail with ErrLeft, saying want.
func cycleFails(t *testing.T, s station, want string) {
	t.Helper()
	_, err := Cycle(ctx, s.Machine, s.tree, policy())
	if !errors.Is(err, ErrLeft) || !strings.Contains(err.Error(), want) {
		t.Fatalf("cycle on %s = %v, want ErrLeft saying %q", s.Identity.Machine[:8], err, want)
	}
}

// The real use: the laptop is lost, its access key deleted, and the PC
// leaves the remote taking it away. The work machine stops there rather
// than take anything more from the laptop, even what the laptop wrote after
// the leave; the laptop, if it still runs, stops too; the PC, which left,
// does nothing more there; and leaving again changes nothing.
func TestLeavingTakesAMachineAway(t *testing.T) {
	t.Parallel()
	laptop, pc, work := trio(t)
	laptop.write(t, notesPath, memoryText("2026-12-01T10:00:00Z", "Shared before.\n"))
	laptop.cycle(t)
	pc.cycle(t)
	work.cycle(t)
	sameTrees(t, laptop, work)
	before := work.snapshot(t)

	taken, err := Leave(ctx, pc.Machine, []string{laptop.Identity.Machine}, "laptop lost")
	if err != nil || !slices.Equal(taken, []string{laptop.Identity.Machine}) {
		t.Fatalf("Leave = %v, %v", taken, err)
	}
	pcSeq := logSeq(t, pc.Machine, pc.Identity.Machine)

	// The laptop, not seeing the PC's leave, publishes an edit after it.
	h := &hiding{}
	h.set(logFrom(pc.Identity.Machine, pcSeq))
	stale := behind(laptop, h)
	stale.write(t, notesPath, memoryText("2026-12-01T11:00:00Z", "Written by whoever has the laptop.\n"))
	stale.cycle(t)
	laptopSeq := logSeq(t, laptop.Machine, laptop.Identity.Machine)

	cycleFails(t, work, "taking away "+laptop.Identity.Machine)
	if got := work.snapshot(t); len(got) != len(before) || got[notesPath] != before[notesPath] {
		t.Errorf("the work machine took the laptop's edit after the leave: %q", got[notesPath])
	}
	// Once it knows of the leave, it reads the laptop's log no further.
	s := openSession(t, work.Machine)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	s.close()
	known := logSeq(t, work.Machine, laptop.Identity.Machine)
	st, err := Inspect(work.Identity, work.State)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range st.Members {
		if m.TakenAway != (m.Machine == laptop.Identity.Machine) || m.Left != (m.Machine == pc.Identity.Machine) {
			t.Errorf("status of %s: left %v, taken away %v", m.Machine[:8], m.Left, m.TakenAway)
		}
	}
	stale.write(t, notesPath, memoryText("2026-12-01T11:30:00Z", "Written again.\n"))
	stale.cycle(t)
	if logSeq(t, laptop.Machine, laptop.Identity.Machine) <= laptopSeq {
		t.Fatal("the laptop published nothing more")
	}
	s = openSession(t, work.Machine)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	if got := s.state.Logs[laptop.Identity.Machine].Seq; got != known {
		t.Errorf("the work machine read the laptop's log from %d to %d, knowing it was taken away", known, got)
	}
	s.close()

	cycleFails(t, laptop, "took this machine away")
	cycleFails(t, pc, "this machine left it")
	again, err := Leave(ctx, pc.Machine, nil, "")
	if err != nil || !slices.Equal(again, taken) || logSeq(t, pc.Machine, pc.Identity.Machine) != pcSeq {
		t.Errorf("leaving again = %v, %v; the log went from %d to %d", again, err, pcSeq, logSeq(t, pc.Machine, pc.Identity.Machine))
	}
}

// A member that leaves without taking any machine away, as when moving to
// another remote, leaves the others synchronizing with each other, told of
// it; the last of them is stopped, since nobody reads what it publishes.
func TestAMachineLeavingAloneLeavesTheOthersTold(t *testing.T) {
	t.Parallel()
	laptop, pc, work := trio(t)
	laptop.write(t, notesPath, memoryText("2026-12-01T10:00:00Z", "One.\n"))
	laptop.cycle(t)
	work.cycle(t)
	if _, err := Leave(ctx, pc.Machine, nil, "moved to the bucket"); err != nil {
		t.Fatal(err)
	}
	work.write(t, notesPath, memoryText("2026-12-01T12:00:00Z", "Two.\n"))
	r := work.cycle(t)
	if !slices.ContainsFunc(r.Notes, func(n string) bool {
		return strings.Contains(n, "machine "+pc.Identity.Machine+" left this remote for another") && strings.Contains(n, `"moved to the bucket"`)
	}) {
		t.Errorf("notes = %q", r.Notes)
	}
	laptop.cycle(t)
	sameTrees(t, laptop, work)
	// Status says what the last cycle that finished knew.
	st, err := Inspect(laptop.Identity, laptop.State)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range st.Members {
		if m.Left != (m.Machine == pc.Identity.Machine) || m.TakenAway {
			t.Errorf("status of %s: left %v, taken away %v", m.Machine[:8], m.Left, m.TakenAway)
		}
	}

	if _, err := Leave(ctx, work.Machine, nil, ""); err != nil {
		t.Fatal(err)
	}
	cycleFails(t, laptop, "every other machine left it")
}

// A machine taken away reads its own log still: when its state is behind
// what it published, as after a cycle stopped between publishing and saving,
// its own leave goes where its log ends, not on top of a record it wrote.
func TestAMachineTakenAwayLeavesWhereItsLogEnds(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	// The machine taken away is the one whose log is read last, so that it
	// knows it was taken away before it comes to its own log.
	if laptop.Identity.Machine < pc.Identity.Machine {
		laptop, pc = pc, laptop
	}
	laptop.write(t, notesPath, memoryText("2026-12-01T10:00:00Z", "One.\n"))
	laptop.cycle(t)
	saved, err := os.ReadFile(filepath.Join(laptop.State, stateFile))
	if err != nil {
		t.Fatal(err)
	}
	laptop.write(t, notesPath, memoryText("2026-12-01T11:00:00Z", "Two.\n"))
	laptop.cycle(t)
	if err := os.WriteFile(filepath.Join(laptop.State, stateFile), saved, 0o600); err != nil {
		t.Fatal(err)
	}
	pc.cycle(t)
	if _, err := Leave(ctx, pc.Machine, []string{laptop.Identity.Machine}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Leave(ctx, laptop.Machine, nil, "taken away"); err != nil {
		t.Errorf("the laptop's own leave: %v", err)
	}
}

func TestLeaveRefusesWhatIsNotATakingAway(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := pair(t)
	stranger := machine(t, t.TempDir())
	for name, c := range map[string]struct {
		removed []string
		note    string
	}{
		"itself":       {[]string{pc.Identity.Machine}, ""},
		"a stranger":   {[]string{stranger.Identity.Machine}, ""},
		"twice":        {[]string{laptop.Identity.Machine, laptop.Identity.Machine}, ""},
		"not an id":    {[]string{"laptop"}, ""},
		"a long note":  {nil, strings.Repeat("x", maxNote+1)},
		"two lines":    {nil, "one\ntwo"},
		"a line ended": {nil, "one\r"},
	} {
		if _, err := Leave(ctx, pc, c.removed, c.note); err == nil {
			t.Errorf("%s: Leave succeeded", name)
		}
	}
	if seq := logSeq(t, pc, pc.Identity.Machine); seq != 0 {
		t.Errorf("a refused leave wrote record %d", seq)
	}
	if _, err := Leave(ctx, pc, nil, strings.Repeat("x", maxNote)); err != nil {
		t.Errorf("a note of exactly the most bytes: %v", err)
	}
}

// Nobody is let into a remote a member left taking machines away: the
// machine taken away may still write there.
func TestNobodyIsLetIntoARemoteBeingLeft(t *testing.T) {
	t.Parallel()
	laptop, pc, root := pair(t)
	if _, err := Leave(ctx, pc, []string{laptop.Identity.Machine}, ""); err != nil {
		t.Fatal(err)
	}
	newcomer := machine(t, root)
	fp, err := Request(ctx, newcomer)
	if err != nil {
		t.Fatal(err)
	}
	if err := Enroll(ctx, laptop, newcomer.Identity.Machine, fp); !errors.Is(err, ErrLeft) {
		t.Errorf("Enroll on a remote being left = %v", err)
	}
}

// A leave record is checked like every record: one that takes away no valid
// machine, or its own writer, is a log not as its writer wrote it.
func TestALeaveRecordThatTakesAwayNoMachineIsTampering(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"not json":     `{`,
		"not an id":    `{"removed":["laptop"]}`,
		"its own name": `{"removed":["WRITER"]}`,
	} {
		laptop, pc, _ := pair(t)
		second, err := pc.Remote.Get(ctx, ledger.Name(laptop.Identity.Machine, 2), ledger.MaxRecord)
		if err != nil {
			t.Fatal(err)
		}
		appendSigned(t, laptop, ledger.Record{Machine: laptop.Identity.Machine, Seq: 3, Prev: ledger.Digest(second), Epoch: 1, Kind: ledger.Leave,
			Body: []byte(strings.ReplaceAll(body, "WRITER", laptop.Identity.Machine))})
		s := openSession(t, pc)
		if err := s.readLogs(ctx); !errors.Is(err, ErrTampered) {
			t.Errorf("%s: reading = %v, want ErrTampered", name, err)
		}
		s.close()
	}
}

// A machine leaves once: what its first leave record says stands.
func TestTheFirstLeaveOfALogStands(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := pair(t)
	second, err := pc.Remote.Get(ctx, ledger.Name(laptop.Identity.Machine, 2), ledger.MaxRecord)
	if err != nil {
		t.Fatal(err)
	}
	leave := func(seq uint64, prev []byte, body string) []byte {
		r := ledger.Record{Machine: laptop.Identity.Machine, Seq: seq, Prev: ledger.Digest(prev), Epoch: 1, Kind: ledger.Leave, Body: []byte(body)}
		appendSigned(t, laptop, r)
		object, err := pc.Remote.Get(ctx, ledger.Name(r.Machine, seq), ledger.MaxRecord)
		if err != nil {
			t.Fatal(err)
		}
		return object
	}
	third := leave(3, second, `{"note":"first"}`)
	leave(4, third, `{"removed":["`+pc.Identity.Machine+`"],"note":"second"}`)
	s := openSession(t, pc)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	if d := s.state.Left[laptop.Identity.Machine]; d.Seq != 3 || d.Note != "first" || len(d.Removed) != 0 {
		t.Errorf("the laptop's departure = %+v, want its first", d)
	}
}
