package reconcile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A cycle that finds the mark of the one before says it did not end, among
// the cycle's own notes, and leaves no mark when it ends (design, step 13,
// R10).
func TestACycleSaysTheOneBeforeItDidNotEnd(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	mark := filepath.Join(laptop.State, cycleMark)
	if err := os.WriteFile(mark, []byte("2026-12-07T20:47:59Z\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := laptop.cycle(t)
	if note := noteHaving(r.CycleNotes, "did not end"); note == "" || !strings.Contains(note, "began at 2026-12-0") {
		t.Errorf("not said, with when it began: %v", r.CycleNotes)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the cycle left its mark")
	}
	if r := laptop.cycle(t); noteHaving(r.CycleNotes, "did not end") != "" {
		t.Errorf("a cycle after one that ended said it did not: %v", r.CycleNotes)
	}
}

// A mark the machine stopping left as zeros is said as well, when it began
// not known.
func TestAMarkThatDoesNotReadIsSaid(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	mark := filepath.Join(laptop.State, cycleMark)
	if err := os.WriteFile(mark, make([]byte, 21), 0o600); err != nil {
		t.Fatal(err)
	}
	r := laptop.cycle(t)
	if note := noteHaving(r.CycleNotes, "did not end"); note == "" || !strings.Contains(note, "a time not kept") {
		t.Errorf("a mark of zeros not said: %v", r.CycleNotes)
	}
	// One that cannot be read at all, larger than any mark.
	if err := os.WriteFile(mark, make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	r = laptop.cycle(t)
	if note := noteHaving(r.CycleNotes, "did not end"); note == "" || !strings.Contains(note, "a time not kept") {
		t.Errorf("a mark that does not read not said: %v", r.CycleNotes)
	}
}

// A cycle holds its mark while it runs, so that one stopped hard leaves it.
func TestACycleHoldsItsMarkWhileItRuns(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	var seen, missing atomic.Int32
	look := func(string) error {
		if _, err := os.Stat(filepath.Join(laptop.State, cycleMark)); err != nil {
			missing.Add(1)
		} else {
			seen.Add(1)
		}
		return nil
	}
	if _, err := workspaceCycle(ctx, laptop.Machine, laptop.policy(), look); err != nil {
		t.Fatal(err)
	}
	if seen.Load() == 0 || missing.Load() > 0 {
		t.Errorf("the mark was there at %d steps and missing at %d", seen.Load(), missing.Load())
	}
	// It holds when the cycle began, for the next to say.
	var began string
	_, err := workspaceCycle(ctx, laptop.Machine, laptop.policy(), func(step string) error {
		if step == "read" {
			data, _ := os.ReadFile(filepath.Join(laptop.State, cycleMark))
			began = strings.TrimSpace(string(data))
		}
		return nil
	})
	if at, perr := time.Parse(time.RFC3339, began); err != nil || perr != nil || time.Since(at) > time.Minute || time.Since(at) < -time.Second {
		t.Errorf("the mark holds %q (%v)", began, err)
	}
}

// A cycle refused before it holds the lock and the approval leaves a mark
// there as it is: the mark is a cycle's under way.
func TestARefusedCycleLeavesTheMarkAlone(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	mark := filepath.Join(laptop.State, cycleMark)
	const was = "2026-12-07T20:47:59Z\n"
	if err := os.WriteFile(mark, []byte(was), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := WorkspaceCycle(ctx, laptop.Machine, laptop.gated()); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("a cycle not approved: %v", err)
	}
	if data, err := os.ReadFile(mark); err != nil || string(data) != was {
		t.Errorf("a refused cycle changed the mark: %q, %v", data, err)
	}
}

// A cycle that fails takes its mark away as it returns; one that panics
// leaves it, and the next says it did not end.
func TestAFailedCycleTakesItsMarkAndAPanicLeavesIt(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	mark := filepath.Join(laptop.State, cycleMark)
	failed := errors.New("failed at the scan")
	_, err := workspaceCycle(ctx, laptop.Machine, laptop.policy(), func(step string) error {
		if step == "scan" {
			return failed
		}
		return nil
	})
	if !errors.Is(err, failed) {
		t.Fatalf("the cycle: %v", err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("a failed cycle left its mark, to be said as one that did not end")
	}
	func() {
		defer func() { _ = recover() }()
		_, _ = workspaceCycle(ctx, laptop.Machine, laptop.policy(), func(step string) error {
			if step == "scan" {
				panic("a cycle that panics")
			}
			return nil
		})
	}()
	if _, err := os.Stat(mark); err != nil {
		t.Errorf("a cycle that panicked took its mark: %v", err)
	}
	if r := laptop.cycle(t); noteHaving(r.CycleNotes, "did not end") == "" {
		t.Errorf("the cycle after a panic did not say it: %v", r.CycleNotes)
	}
}
