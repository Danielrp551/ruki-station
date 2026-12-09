package reconcile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/lockfile"
)

// Tests of what a cycle keeps of itself for a status (design, step 13,
// 13e and R12).

// A cycle keeps what it did: when, how it ended, its counts; a failed one
// says why; a cut one says so; a refused one keeps the last as it was.
func TestACycleKeepsWhatItDid(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	if _, found, err := LastCycle(laptop.State); found || err != nil {
		t.Fatalf("before any cycle: %v, %v", found, err)
	}
	laptop.put(t, "a.md", "a\n")
	before := time.Now().Add(-time.Second)
	r := laptop.cycle(t)
	res, found, err := LastCycle(laptop.State)
	if err != nil || !found || res.Outcome != "done" || res.Published != r.Published || res.Published == 0 ||
		res.Began.Before(before) || res.Ended.Before(res.Began) || time.Since(res.Ended) > time.Minute {
		t.Errorf("a cycle done: %+v, %v, %v (published %d)", res, found, err, r.Published)
	}

	failed := errors.New("failed at the scan")
	_, err = workspaceCycle(ctx, laptop.Machine, laptop.policy(), func(step string) error {
		if step == "scan" {
			return failed
		}
		return nil
	})
	if res, _, rerr := LastCycle(laptop.State); !errors.Is(err, failed) || rerr != nil || res.Outcome != "failed" || res.Error != failed.Error() {
		t.Errorf("a cycle failed: %+v, %v, %v", res, err, rerr)
	}

	p := laptop.policy()
	p.Deadline = time.Nanosecond
	if r, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil || !r.Cut {
		t.Fatalf("the cut cycle: %+v, %v", r, err)
	}
	cut, _, _ := LastCycle(laptop.State)
	if cut.Outcome != "cut" {
		t.Errorf("a cycle cut: %+v", cut)
	}

	// Refused before it holds the lock and the approval: no cycle ran.
	kept, _, _ := LastCycle(laptop.State)
	if _, err := WorkspaceCycle(ctx, laptop.Machine, laptop.gated()); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("a cycle not approved: %v", err)
	}
	if res, _, _ := LastCycle(laptop.State); res != kept {
		t.Errorf("a refused cycle changed the last: %+v, was %+v", res, kept)
	}
	// The lock held: another cycle runs, whose own result it keeps.
	held, err := lockfile.Acquire(filepath.Join(laptop.State, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = WorkspaceCycle(ctx, laptop.Machine, laptop.policy())
	_ = held.Release()
	if !errors.Is(err, lockfile.ErrHeld) {
		t.Fatalf("a cycle meeting the lock held: %v", err)
	}
	if res, _, _ := LastCycle(laptop.State); res != kept {
		t.Errorf("a cycle meeting the lock held kept a result: %+v, was %+v", res, kept)
	}
}

// A result the machine stopping left unread is said as such; an error is
// cut to fit.
func TestALastCycleThatDoesNotReadIsSaid(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(state, lastCycle), make([]byte, 30), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, found, err := LastCycle(state); !found || err == nil || !strings.Contains(err.Error(), "does not read") {
		t.Errorf("a result of zeros: %v, %v", found, err)
	}
	c := &wrun{start: time.Now()}
	long := errors.New(strings.Repeat("x", maxResult))
	keepLastCycle(state, resultOf(c, long, time.Now()))
	res, _, err := LastCycle(state)
	if err != nil || res.Outcome != "failed" || len(res.Error) > maxResult/2+3 {
		t.Errorf("a long error: %d bytes, %v", len(res.Error), err)
	}
}

// A cycle under way is told by its mark, and when it began.
func TestACycleUnderWayIsTold(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	if _, found := CycleUnderWay(state); found {
		t.Error("a cycle under way with no mark")
	}
	if err := os.WriteFile(filepath.Join(state, cycleMark), []byte("2026-12-07T20:47:59Z\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if began, found := CycleUnderWay(state); !found || !began.Equal(time.Date(2026, 12, 7, 20, 47, 59, 0, time.UTC)) {
		t.Errorf("began %v, %v", began, found)
	}
	if err := os.WriteFile(filepath.Join(state, cycleMark), make([]byte, 21), 0o600); err != nil {
		t.Fatal(err)
	}
	if began, found := CycleUnderWay(state); !found || !began.IsZero() {
		t.Errorf("a mark of zeros: %v, %v", began, found)
	}
}

// Found by the independent review of step 13e, each failing against the
// change as it was reviewed.

// A result read while a cycle writes it is the old or the new, never one
// half written: a status reads it without the lock.
func TestAResultIsNeverReadHalfWritten(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	c := &wrun{start: time.Now()}
	keepLastCycle(state, resultOf(c, nil, time.Now()))
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				keepLastCycle(state, resultOf(c, nil, time.Now()))
			}
		}
	}()
	torn, reads := 0, 0
	var said error
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); reads++ {
		if _, _, err := LastCycle(state); err != nil {
			torn++
			said = err
		}
	}
	close(stop)
	<-done
	if torn > 0 {
		t.Errorf("%d of %d reads while a cycle wrote its result did not read; the last: %v", torn, reads, said)
	}
}

// An error whose <, > and & are escaped is cut to fit, so the result reads.
func TestAnEscapedErrorIsCutToFit(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	c := &wrun{start: time.Now()}
	long := errors.New("remote: the service answered 502: " + strings.Repeat("<p>&amp;</p>", 400))
	keepLastCycle(state, resultOf(c, long, time.Now()))
	res, found, err := LastCycle(state)
	if !found || err != nil || res.Outcome != "failed" || !strings.HasPrefix(res.Error, "remote: the service answered 502: <p>") {
		t.Errorf("a failed cycle's result with an error of %d bytes: %v, %v, %q", len(long.Error()), found, err, res.Error[:min(len(res.Error), 60)])
	}
}

// A state that does not open fails the cycle before it holds the lock: kept
// as the last cycle, failed, so a status says it.
func TestAStateThatDoesNotOpenIsKeptAsFailed(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.cycle(t)
	// The laptop's state opened with another machine's identity: it does
	// not open, as a damaged one does not.
	m := laptop.Machine
	m.Identity = pc.Identity
	if _, err := WorkspaceCycle(ctx, m, laptop.policy()); err == nil || errors.Is(err, lockfile.ErrHeld) {
		t.Fatalf("a cycle over a state that does not open: %v", err)
	}
	if res, _, err := LastCycle(laptop.State); err != nil || res.Outcome != "failed" || res.Error == "" {
		t.Errorf("the last cycle: %+v, %v", res, err)
	}
}

// A result counts what the log counts: copies written and copies not yet
// written here both, as published.
func TestAResultCountsTheCopiesNotYetHere(t *testing.T) {
	t.Parallel()
	c := &wrun{start: time.Now(), r: WorkspaceReport{Kept: []string{"k.bin"}, Copies: []string{"k.conflict-1.bin"}, CopiesLater: []string{"l.conflict-2.bin"}}}
	if res := resultOf(c, nil, time.Now()); res.Copies != 2 || res.Kept != 1 {
		t.Errorf("copies %d, kept %d", res.Copies, res.Kept)
	}
}
