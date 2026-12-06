package reconcile

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// rootMarkOf returns the marker in w's root.
func rootMarkOf(t *testing.T, w wstation) rootMark {
	t.Helper()
	m, found, err := readRootMark(w.root)
	if err != nil || !found {
		t.Fatalf("the marker of %s: found %v, %v", w.root, found, err)
	}
	return m
}

// setMark writes m as the marker in w's root.
func setMark(t *testing.T, w wstation, m rootMark) {
	t.Helper()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.root, workspace.RootMarker), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// cycleErr runs a cycle that must stop at ErrRoot, saying why.
func cycleErr(t *testing.T, w wstation, why string) {
	t.Helper()
	_, err := WorkspaceCycle(ctx, w.Machine, w.policy())
	if !errors.Is(err, ErrRoot) || !strings.Contains(err.Error(), why) {
		t.Fatalf("the cycle: %v, want ErrRoot saying %q", err, why)
	}
}

// A root emptied, or with no marker (moved, a drive not mounted, a folder
// put in its place), stops the cycle: nothing it held is taken for deleted.
func TestARootWithNoMarkerStopsTheCycle(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	laptop.put(t, "b/c.md", "c\n")
	laptop.cycle(t)
	pc.cycle(t)
	for _, name := range []string{"a.md", "b", workspace.RootMarker} {
		if err := os.RemoveAll(filepath.Join(laptop.root, name)); err != nil {
			t.Fatal(err)
		}
	}
	cycleErr(t, laptop, "has no marker")
	pc.cycle(t)
	if files := pc.files(t); len(files) != 2 {
		t.Errorf("the PC holds %v: the emptied root was taken for deleted", files)
	}
}

// A copy of another member's root, its marker with it, stops the cycle:
// that machine's files are never published as this one's.
func TestACopyOfAnotherMembersRootStopsTheCycle(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.cycle(t)
	setMark(t, laptop, rootMarkOf(t, pc))
	laptop.put(t, "a.md", "the PC's\n")
	cycleErr(t, laptop, "a copy of that member's root")
	pc.cycle(t)
	if files := pc.files(t); len(files) != 0 {
		t.Errorf("the PC holds %v", files)
	}
}

// A root restored from a backup, its marker of an older cycle with it,
// stops the cycle, even one cycle after the backup: the backup's contents
// never become the group's. Between cycles the marker trails the state by
// one, and a cycle saves its number before it changes the root.
func TestARootRestoredFromABackupStopsTheCycle(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.cycle(t)
	backup := rootMarkOf(t, laptop)
	laptop.put(t, "a.md", "two\n")
	laptop.cycle(t)
	pc.cycle(t)
	setMark(t, laptop, backup)
	laptop.put(t, "a.md", "one\n")
	cycleErr(t, laptop, "a root restored from a backup")
	pc.cycle(t)
	if got := pc.files(t)["a.md"]; got != "two\n" {
		t.Errorf("the PC holds %q", got)
	}
}

// A marker of another group, or of a cycle this machine never reached,
// stops the cycle too.
func TestAMarkerOfAnotherGroupOrALaterCycleStopsTheCycle(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.cycle(t)
	m := rootMarkOf(t, laptop)
	other := m
	other.Group = strings.Repeat("0", len(m.Group))
	setMark(t, laptop, other)
	cycleErr(t, laptop, "another group")
	later := m
	later.Cycle += 2
	setMark(t, laptop, later)
	cycleErr(t, laptop, "this machine's state restored")
	setMark(t, laptop, m)
	laptop.cycle(t)
}

// A marker that does not read, or holds more than a marker, stops the
// cycle; it is never taken for none.
func TestAMarkerThatDoesNotReadStopsTheCycle(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.cycle(t)
	good, err := json.Marshal(rootMarkOf(t, laptop))
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"not JSON":      "marker",
		"more after it": string(good) + "{}",
		"a field more":  strings.Replace(string(good), `{"format"`, `{"x":1,"format"`, 1),
		"no machine":    strings.Replace(string(good), `"machine"`, `"m"`, 1),
		"too large":     string(good) + strings.Repeat(" ", maxRootMark),
	} {
		if err := os.WriteFile(filepath.Join(laptop.root, workspace.RootMarker), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := WorkspaceCycle(ctx, laptop.Machine, laptop.policy()); !errors.Is(err, ErrRoot) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The marker says the last cycle saved; a stop between a save and its
// write leaves it one behind, which a cycle takes and writes as the last
// at once: stops after the save, cycle after cycle, never make the sound
// root look restored.
func TestAMarkerOneCycleBehindIsTakenAndCaughtUp(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.cycle(t)
	m := rootMarkOf(t, laptop)
	for i := range 3 {
		if _, err := workspaceCycle(ctx, laptop.Machine, laptop.policy(), func(step string) error {
			if step == "saved" {
				return errCrash
			}
			return nil
		}); !errors.Is(err, errCrash) {
			t.Fatalf("stop %d after the save: %v", i+1, err)
		}
	}
	laptop.cycle(t)
	if got := rootMarkOf(t, laptop).Cycle; got != m.Cycle+4 {
		t.Errorf("the marker says cycle %d, want %d", got, m.Cycle+4)
	}
}

// A root swapped while the cycle runs (a drive changed, a folder put in its
// place) stops it: between the cycle's save and its marker's write, the
// marker swapped in is never written over; after the scan, nothing is
// published; while it publishes, nothing is written.
func TestARootSwappedDuringTheCycleStopsIt(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	pc.put(t, "from-pc.md", "p\n")
	pc.cycle(t)
	laptop.put(t, "a.md", "a\n")
	swapped := func(at string) {
		t.Helper()
		_, err := workspaceCycle(ctx, laptop.Machine, laptop.policy(), func(step string) error {
			if step == at {
				setMark(t, laptop, rootMarkOf(t, pc))
			}
			return nil
		})
		if !errors.Is(err, ErrRoot) || !strings.Contains(err.Error(), "changed while the cycle ran") {
			t.Fatalf("swapped at %q: %v", at, err)
		}
		if got := rootMarkOf(t, laptop).Machine; got != pc.Identity.Machine {
			t.Errorf("swapped at %q: the marker swapped in was written over", at)
		}
		if _, err := MarkRoot(ctx, laptop.Machine, laptop.root, true); err != nil {
			t.Fatal(err)
		}
	}
	swapped("saved")
	swapped("scan")
	pc.cycle(t)
	if _, ok := pc.files(t)["a.md"]; ok {
		t.Error("published from a root swapped after its scan")
	}
	swapped("record")
	if _, ok := laptop.files(t)["from-pc.md"]; ok {
		t.Error("written into a root swapped while the cycle published")
	}
}

// The marker is the machine's own: never published, never written over by
// another's; a folder below the root holding one (another root, copied in)
// is held, never published.
func TestTheMarkerIsTheMachinesOwnAndACopiedRootIsHeld(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "old/"+workspace.RootMarker, `{"format":1,"group":"g","machine":"m","cycle":9}`)
	laptop.put(t, "old/a.md", "a copy's\n")
	laptop.put(t, "b.md", "b\n")
	if r := laptop.cycle(t); r.Published != 1 {
		t.Errorf("published %d, want b.md alone", r.Published)
	}
	pc.cycle(t)
	if files := pc.files(t); len(files) != 1 {
		t.Errorf("the PC holds %v", files)
	}
	if got := rootMarkOf(t, pc).Machine; got != pc.Identity.Machine {
		t.Errorf("the PC's marker names %s", got)
	}
}

// Marking compares the root with what this machine last saw there: an
// emptied root, another member's, or one restored, is marked only with
// force; a root as it was, its marker lost, is marked.
func TestMarkAsksForForceWhenTheRootMayNotBeThisMachines(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for i := range 10 {
		laptop.put(t, "f"+string(rune('0'+i))+".md", "f\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	marker := filepath.Join(laptop.root, workspace.RootMarker)
	mark := func(force bool) (MarkReport, error) { return MarkRoot(ctx, laptop.Machine, laptop.root, force) }

	// Its marker lost, its files as they were: marked.
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if r, err := mark(false); err != nil || !r.Marked || r.Here != 10 {
		t.Fatalf("a root as it was: %+v, %v", r, err)
	}

	// Another member's marker.
	own := rootMarkOf(t, laptop)
	setMark(t, laptop, rootMarkOf(t, pc))
	if r, err := mark(false); !errors.Is(err, ErrMarkDoubt) || r.Marked || !strings.Contains(err.Error(), "a copy of that member's root") {
		t.Fatalf("another member's: %+v, %v", r, err)
	}
	if rootMarkOf(t, laptop).Machine != pc.Identity.Machine {
		t.Error("written with no force")
	}
	setMark(t, laptop, own)

	// Two of ten files gone: fewer than nine in ten as they were.
	for _, name := range []string{"f0.md", "f1.md"} {
		if err := os.Remove(filepath.Join(laptop.root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	r, err := mark(false)
	if !errors.Is(err, ErrMarkDoubt) || r.Here != 8 || r.Missing != 2 || r.Cached != 10 {
		t.Fatalf("two of ten gone: %+v, %v", r, err)
	}
	if _, found, _ := readRootMark(laptop.root); found {
		t.Error("written with no force")
	}
	if r, err := mark(true); err != nil || !r.Marked {
		t.Fatalf("with force: %+v, %v", r, err)
	}
	laptop.cycle(t)
}

// One file in ten changed, its size the same and its time another, is
// still the root as it was; and a fresh machine, its cache empty and no
// marker, is marked (markedStation).
func TestMarkTakesARootNineInTenAsItWas(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 10 {
		laptop.put(t, "f"+string(rune('0'+i))+".md", "f\n")
	}
	laptop.cycle(t)
	laptop.put(t, "f0.md", "g\n")
	r, err := MarkRoot(ctx, laptop.Machine, laptop.root, false)
	if err != nil || r.Here != 9 || r.Changed != 1 {
		t.Errorf("one in ten changed: %+v, %v", r, err)
	}
}

// A machine that left its group leaves no marker of its own; another's is
// left as it is.
func TestUnmarkRemovesOnlyThisMachinesMarker(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	if err := UnmarkRoot(laptop.root, pc.Identity.Machine); err != nil {
		t.Fatal(err)
	}
	rootMarkOf(t, laptop)
	if err := UnmarkRoot(laptop.root, laptop.Identity.Machine); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := readRootMark(laptop.root); found {
		t.Error("this machine's marker is still there")
	}
}
