package reconcile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Tests of the independent review of step 9b1, the root's marker, taken in:
// each showed a defect, fixed since, and its comment says the defect as it
// was.

// Defect: publish writes the marker with the cycle's new number after every
// batch's commit, even a batch none of whose versions was published (each
// content failed to be stored: changed while read, unreadable, no name
// free). Then nothing flushed the state's head, so the state on disk still
// says the cycle before. A stop after that, before the final save (a stop at
// "save", the process killed, Ctrl-C in the write step), leaves a marker one
// cycle ahead of the state, and the next cycle refuses this machine's sound
// root as "this machine's state restored from a backup"; mark refuses it too
// without force.
func TestABatchThatPublishedNothingLeavesASoundRootTaken(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	laptop.cycle(t)
	laptop.put(t, "b.md", "b\n")
	_, err := workspaceCycle(ctx, laptop.Machine, laptop.policy(), func(step string) error {
		switch step {
		case "scan":
			// Gone once scanned: its content cannot be stored, and the
			// batch publishes nothing.
			if err := os.Remove(filepath.Join(laptop.root, "b.md")); err != nil {
				t.Fatal(err)
			}
		case "save":
			return errCrash
		}
		return nil
	})
	if !errors.Is(err, errCrash) {
		t.Fatalf("the stopped cycle: %v", err)
	}
	if _, err := WorkspaceCycle(ctx, laptop.Machine, laptop.policy()); err != nil {
		t.Fatalf("the next cycle on this machine's own root, as it left it: %v", err)
	}
}

// Defect: the write step keeps each file it writes, and the path's version
// here, for good (store.wrote), but the state's cycle number is written
// only by a flush (a publish or the final save). A cycle stopped in its
// write step (a blob that cannot be fetched is fatal there; a process
// killed) changes the root and Local while the state and the marker keep
// the last saved cycle. A root restored from a backup taken before two such
// cycles carries a marker of that very cycle, passes the check, and the
// files those cycles wrote are published as deleted: every other machine
// removes them. Two saved cycles in their place would have stopped it.
func TestARootRestoredFromBeforeCyclesStoppedInTheirWriteStops(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.cycle(t)
	backup := rootMarkOf(t, laptop) // the backup is taken here
	stopInWrite := func(step string) error {
		if step == "write" {
			return errCrash
		}
		return nil
	}
	for _, name := range []string{"a.md", "b.md"} {
		pc.put(t, name, name+" from the PC\n")
		pc.cycle(t)
		if _, err := workspaceCycle(ctx, laptop.Machine, laptop.policy(), stopInWrite); !errors.Is(err, errCrash) {
			t.Fatalf("the laptop's cycle that writes %s: %v", name, err)
		}
		if _, ok := laptop.files(t)[name]; !ok {
			t.Fatalf("the laptop's cycle did not write %s", name)
		}
	}
	// The backup restored: neither file, the marker as it was then.
	laptop.remove(t, "a.md")
	laptop.remove(t, "b.md")
	setMark(t, laptop, backup)
	_, err := WorkspaceCycle(ctx, laptop.Machine, laptop.policy())
	if errors.Is(err, ErrRoot) {
		return
	}
	pc.cycle(t)
	t.Errorf("a root restored from before two cycles that wrote into it: the cycle gave %v, and the PC now holds %v", err, pc.files(t))
}
