package reconcile

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/seal"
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

// roles makes a trio and names its machines for a taking away: the machine
// taken away, the one that leaves taking it, and the one that stays. With
// takenFirst the log of the machine taken away is the first in the order
// logs are read in, else the last: what a member concludes must not depend
// on it.
func roles(t *testing.T, takenFirst bool) (taken, leaver, stayer station) {
	t.Helper()
	a, b, c := trio(t)
	ms := []station{a, b, c}
	slices.SortFunc(ms, func(x, y station) int { return strings.Compare(x.Identity.Machine, y.Identity.Machine) })
	if takenFirst {
		return ms[0], ms[1], ms[2]
	}
	return ms[2], ms[1], ms[0]
}

// cycleFails runs a cycle that must fail with ErrLeft, saying want.
func cycleFails(t *testing.T, s station, want string) error {
	t.Helper()
	_, err := Cycle(ctx, s.Machine, s.tree, policy())
	if !errors.Is(err, ErrLeft) || !strings.Contains(err.Error(), want) {
		t.Fatalf("cycle on %s = %v, want ErrLeft saying %q", s.Identity.Machine[:8], err, want)
	}
	return err
}

// staleView returns s seeing the remote as it was before leaver's record at
// seq, as a machine that has not read it yet.
func staleView(s, leaver station, seq uint64) station {
	h := &hiding{}
	h.set(logFrom(leaver.Identity.Machine, seq))
	return behind(s, h)
}

func bothOrders(t *testing.T, test func(t *testing.T, takenFirst bool)) {
	t.Helper()
	for _, takenFirst := range []bool{true, false} {
		name := "taken read last"
		if takenFirst {
			name = "taken read first"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, takenFirst)
		})
	}
}

// The real use: a machine is lost and another leaves the remote taking it
// away. The machine that stays stops there and never takes what the lost
// one wrote after the leave, whichever log it reads first; it keeps what it
// learned, so status says it and the next cycle reads nothing. The lost
// machine, if it still runs, stops too; the one that left does nothing more
// there; and leaving again changes nothing.
func TestLeavingTakesAMachineAway(t *testing.T) {
	t.Parallel()
	bothOrders(t, func(t *testing.T, takenFirst bool) {
		taken, leaver, stayer := roles(t, takenFirst)
		taken.write(t, notesPath, memoryText("2026-12-01T10:00:00Z", "Shared before.\n"))
		taken.cycle(t)
		leaver.cycle(t)
		stayer.cycle(t)
		before := stayer.snapshot(t)
		takenRead := logSeq(t, stayer.Machine, taken.Identity.Machine)

		gone, err := Leave(ctx, leaver.Machine, []string{taken.Identity.Machine}, "laptop lost")
		if err != nil || !slices.Equal(gone, []string{taken.Identity.Machine}) {
			t.Fatalf("Leave = %v, %v", gone, err)
		}
		leaveSeq := logSeq(t, leaver.Machine, leaver.Identity.Machine)

		stale := staleView(taken, leaver, leaveSeq)
		stale.write(t, notesPath, memoryText("2026-12-01T11:00:00Z", "Written by whoever has it.\n"))
		stale.cycle(t)

		cycleFails(t, stayer, "taking away "+taken.Identity.Machine)
		if got := stayer.snapshot(t); len(got) != len(before) || got[notesPath] != before[notesPath] {
			t.Errorf("the machine that stays took the edit made after the leave: %q", got[notesPath])
		}
		if got := logSeq(t, stayer.Machine, taken.Identity.Machine); got != takenRead {
			t.Errorf("the machine that stays kept the taken machine's log read to %d, not %d", got, takenRead)
		}
		st, err := Inspect(stayer.Identity, stayer.State)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range st.Members {
			if m.TakenAway != (m.Machine == taken.Identity.Machine) || m.Left != (m.Machine == leaver.Identity.Machine) {
				t.Errorf("status of %s: left %v, taken away %v", m.Machine[:8], m.Left, m.TakenAway)
			}
		}
		// The next cycle reads nothing at all.
		h := &hiding{}
		h.set(func(string) bool { t.Error("a cycle on a remote left read it"); return false })
		cycleFails(t, behind(stayer, h), "taking away")

		cycleFails(t, taken, "took this machine away")
		cycleFails(t, leaver, "this machine left it")
		again, err := Leave(ctx, leaver.Machine, nil, "")
		if err != nil || !slices.Equal(again, gone) || logSeq(t, leaver.Machine, leaver.Identity.Machine) != leaveSeq {
			t.Errorf("leaving again = %v, %v", again, err)
		}
	})
}

// A leave of its own by a machine taken away, taking away the one that
// took it, makes it no more trusted: both are read no further, and the
// machine that stays stops. Its note, which could send a person anywhere,
// is never shown.
func TestALeaveByAMachineTakenAwayGainsItNothing(t *testing.T) {
	t.Parallel()
	bothOrders(t, func(t *testing.T, takenFirst bool) {
		taken, leaver, stayer := roles(t, takenFirst)
		taken.cycle(t)
		if _, err := Leave(ctx, leaver.Machine, []string{taken.Identity.Machine}, ""); err != nil {
			t.Fatal(err)
		}
		stale := staleView(taken, leaver, logSeq(t, leaver.Machine, leaver.Identity.Machine))
		if _, err := Leave(ctx, stale.Machine, []string{leaver.Identity.Machine}, "we all moved to s3://elsewhere/x"); err != nil {
			t.Fatal(err)
		}
		err := cycleFails(t, stayer, "taking away")
		if strings.Contains(err.Error(), "elsewhere") || !strings.Contains(err.Error(), "taking away "+leaver.Identity.Machine) {
			t.Errorf("the machine that stays is told %v", err)
		}
		s := openSession(t, stayer.Machine)
		if !s.takenAway(leaver.Identity.Machine) || !s.takenAway(taken.Identity.Machine) {
			t.Error("the machine that stays trusts one of the two")
		}
		s.close()
	})
}

// A record a machine taken away writes after the leave, that does not read,
// hides nothing: the machine that stays says the remote was left, not that
// its logs were tampered with.
func TestABadRecordOfAMachineTakenAwayHidesNothing(t *testing.T) {
	t.Parallel()
	bothOrders(t, func(t *testing.T, takenFirst bool) {
		taken, leaver, stayer := roles(t, takenFirst)
		taken.write(t, notesPath, memoryText("2026-12-01T10:00:00Z", "One.\n"))
		taken.cycle(t)
		stayer.cycle(t)
		if _, err := Leave(ctx, leaver.Machine, []string{taken.Identity.Machine}, ""); err != nil {
			t.Fatal(err)
		}
		last := logSeq(t, taken.Machine, taken.Identity.Machine)
		object, err := taken.Remote.Get(ctx, ledger.Name(taken.Identity.Machine, last), ledger.MaxRecord)
		if err != nil {
			t.Fatal(err)
		}
		appendSigned(t, taken.Machine, ledger.Record{Machine: taken.Identity.Machine, Seq: last + 1, Prev: ledger.Digest(object), Epoch: 1, Kind: ledger.Enroll, Body: []byte(`{`)})
		if err := cycleFails(t, stayer, "taking away"); errors.Is(err, ErrTampered) {
			t.Errorf("the machine that stays is told %v", err)
		}
	})
}

// A machine taken away has nothing more to say in the remote: nobody reads
// its log there.
func TestAMachineTakenAwayHasNothingToLeaveThere(t *testing.T) {
	t.Parallel()
	taken, leaver, _ := roles(t, true)
	if _, err := Leave(ctx, leaver.Machine, []string{taken.Identity.Machine}, ""); err != nil {
		t.Fatal(err)
	}
	before := logSeq(t, taken.Machine, taken.Identity.Machine)
	if _, err := Leave(ctx, taken.Machine, nil, ""); !errors.Is(err, ErrLeft) || !strings.Contains(err.Error(), "--offline") {
		t.Errorf("the leave of a machine taken away = %v", err)
	}
	if got := logSeq(t, taken.Machine, taken.Identity.Machine); got != before {
		t.Errorf("it wrote record %d", got)
	}
}

// The program never writes after a leave, so nothing after one is read: an
// enrollment a machine that left appears to make later lets nobody in.
func TestNothingAfterALeaveIsRead(t *testing.T) {
	t.Parallel()
	laptop, pc, work := trio(t)
	if _, err := Leave(ctx, pc.Machine, nil, ""); err != nil {
		t.Fatal(err)
	}
	seq := logSeq(t, pc.Machine, pc.Identity.Machine)
	object, err := pc.Remote.Get(ctx, ledger.Name(pc.Identity.Machine, seq), ledger.MaxRecord)
	if err != nil {
		t.Fatal(err)
	}
	stranger := machine(t, t.TempDir())
	body, err := json.Marshal(enrollment{Member: keysOf(stranger.Identity), Members: map[string]memberKeys{stranger.Identity.Machine: keysOf(stranger.Identity)}})
	if err != nil {
		t.Fatal(err)
	}
	appendSigned(t, pc.Machine, ledger.Record{Machine: pc.Identity.Machine, Seq: seq + 1, Prev: ledger.Digest(object), Epoch: 1, Kind: ledger.Enroll, Body: body})
	for range 2 {
		work.cycle(t)
		laptop.cycle(t)
	}
	for _, s := range []station{work, laptop} {
		ses := openSession(t, s.Machine)
		if _, in := ses.state.Members[stranger.Identity.Machine]; in || ses.state.Logs[pc.Identity.Machine].Seq != seq {
			t.Errorf("%s read past the leave: members %v, the log read to %d", s.Identity.Machine[:8], members(ses), ses.state.Logs[pc.Identity.Machine].Seq)
		}
		ses.close()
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
		return strings.Contains(n, "machine "+pc.Identity.Machine+" left this remote for another") && strings.Contains(n, `"moved to the bucket"`) && strings.Contains(n, "then request that remote")
	}) {
		t.Errorf("notes = %q", r.Notes)
	}
	laptop.cycle(t)
	sameTrees(t, laptop, work)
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

// A dry run on a remote left says so and keeps nothing.
func TestADryRunOnARemoteLeftKeepsNothing(t *testing.T) {
	t.Parallel()
	taken, leaver, stayer := roles(t, true)
	if _, err := Leave(ctx, leaver.Machine, []string{taken.Identity.Machine}, ""); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(stayer.State, stateFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Preview(ctx, stayer.Machine, stayer.tree, policy()); !errors.Is(err, ErrLeft) {
		t.Errorf("Preview = %v, want ErrLeft", err)
	}
	if after, _ := os.ReadFile(filepath.Join(stayer.State, stateFile)); !bytes.Equal(after, before) {
		t.Error("a dry run saved the state")
	}
}

// A state that records members that left is written in format 2, which a
// version knowing nothing of leaving refuses by its format; any other, in
// format 1, as always.
func TestAStateWithDeparturesIsOfFormatTwo(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := pair(t)
	formatOf := func(m Machine) int {
		data, err := os.ReadFile(filepath.Join(m.State, stateFile))
		if err != nil {
			t.Fatal(err)
		}
		var f struct{ Format int }
		if err := json.Unmarshal(data, &f); err != nil {
			t.Fatal(err)
		}
		return f.Format
	}
	if got := formatOf(laptop); got != 1 {
		t.Errorf("a state with no departure is of format %d", got)
	}
	if _, err := Leave(ctx, pc, nil, ""); err != nil {
		t.Fatal(err)
	}
	if got := formatOf(pc); got != 2 {
		t.Errorf("a state with a departure is of format %d", got)
	}
	if _, err := loadState(pc.State, pc.Identity.Machine); err != nil {
		t.Errorf("a state of format 2 does not load: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(pc.State, stateFile))
	overwrite(t, pc.State, stateFile, bytes.Replace(data, []byte(`"format": 2`), []byte(`"format": 3`), 1))
	if _, err := loadState(pc.State, pc.Identity.Machine); err == nil || !strings.Contains(err.Error(), "format 3") {
		t.Errorf("a state of format 3 = %v", err)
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
		if _, err := Leave(ctx, pc, c.removed, c.note); !errors.Is(err, ErrBadLeave) {
			t.Errorf("%s: Leave = %v, want ErrBadLeave", name, err)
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

// A machine leaves once: what its first leave record says stands, and
// nothing after it is read.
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

// The machine that leaves may be one the machine that stays has not learned
// of yet, enrolled since it last read: the leave counts all the same, before
// anything the machine taken away wrote is taken in.
func TestALeaveByAMachineNotYetKnownCountsAllTheSame(t *testing.T) {
	t.Parallel()
	laptop, pc, root := pair(t)
	lap := station{laptop, tree{t.TempDir()}}
	stayer := station{pc, tree{t.TempDir()}}
	lap.write(t, notesPath, memoryText("2026-12-01T10:00:00Z", "One.\n"))
	lap.cycle(t)
	stayer.cycle(t)
	before := stayer.snapshot(t)
	laptopRead := logSeq(t, stayer.Machine, laptop.Identity.Machine)
	newcomer := machine(t, root)
	enroll(t, laptop, newcomer)
	if _, err := Leave(ctx, newcomer, []string{laptop.Identity.Machine}, ""); err != nil {
		t.Fatal(err)
	}
	stale := staleView(lap, station{newcomer, tree{}}, 1)
	after := memoryText("2026-12-01T11:00:00Z", "After the leave.\n")
	stale.write(t, notesPath, after)
	stale.cycle(t)
	cycleFails(t, stayer, "taking away "+laptop.Identity.Machine)
	if got := stayer.snapshot(t); got[notesPath] != before[notesPath] {
		t.Errorf("the machine that stays took %q", got[notesPath])
	}
	s := openSession(t, stayer.Machine)
	if got := s.state.Logs[laptop.Identity.Machine].Seq; got != laptopRead {
		t.Errorf("the laptop's log was taken in from %d to %d", laptopRead, got)
	}
	for _, v := range s.graph.all() {
		if v.Content == seal.Name(s.key, []byte(after)) {
			t.Errorf("the state holds the version the laptop made after the leave: %s", v.ID())
		}
	}
	s.close()
}
