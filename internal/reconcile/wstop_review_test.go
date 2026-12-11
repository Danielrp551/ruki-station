package reconcile

// Tests of the independent review of step 12a, taken in: each showed a
// defect, fixed since, and its comment says it as it was. The review's
// probe of what a real root leaves Unknown was a measurement, not taken.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/remote"
)

// Review of 12a, probe 1: a first synchronization whose scan was whole but
// whose publish was cut (by a stop here; a deadline or the batch's bytes
// cut it alike) ends Settling in local(), before the publish. The groups
// the cut left are made again by the next cycle, no longer settling: a file
// made again here from a backup, its time kept, is then "placed" as the
// version the group deleted, and removed, as R1's finding said of a cut scan.
func TestACutPublishAfterAWholeFirstScanKeepsAFileMadeAgain(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "keep.md", "kept\n")
	laptop.put(t, "zgone.md", "was here\n")
	laptop.cycle(t)
	info, err := os.Stat(filepath.Join(laptop.root, "zgone.md"))
	if err != nil {
		t.Fatal(err)
	}
	laptop.remove(t, "zgone.md")
	if r := laptop.cycle(t); r.Published != 1 {
		t.Fatalf("the laptop's deletion: %+v", r)
	}

	// The PC's root: new files, and zgone.md from a backup, time kept.
	const files = 10
	for i := range files {
		pc.put(t, fmt.Sprintf("a%02d.md", i), fmt.Sprintf("pc file %d\n", i))
	}
	pc.put(t, "zgone.md", "was here\n")
	if err := os.Chtimes(filepath.Join(pc.root, "zgone.md"), time.Time{}, info.ModTime()); err != nil {
		t.Fatal(err)
	}
	f, ok := pc.Remote.(*remote.Folder)
	if !ok {
		t.Fatalf("the remote is a %T", pc.Remote)
	}
	stop := filepath.Join(t.TempDir(), "stop")
	slow := pc
	var p WorkspacePolicy
	slow.Remote, p = stopWatched(t, f, 1, stop, slow.policy())
	p.StopFile, p.stopPoll, p.versions = stop, 5*time.Millisecond, 2
	r, err := WorkspaceCycle(ctx, slow.Machine, p)
	if err != nil || !r.Cut || r.Published == 0 || r.Published >= files+1 {
		t.Fatalf("the first cycle, stopped while it put: published %d, cut %v, %v", r.Published, r.Cut, err)
	}
	s := openSession(t, pc.Machine)
	settling := s.state.Settling
	s.close()
	t.Logf("after a whole scan and a cut publish: published %d, settling %v", r.Published, settling)
	if err := os.Remove(stop); err != nil {
		t.Fatal(err)
	}
	r = pc.cycle(t)
	t.Logf("the PC's next cycle: published %d, removed %v, frozen %v, capped %v, notes %q", r.Published, r.Removed, r.Frozen, r.Capped, r.Notes)
	r3 := pc.cycle(t)
	t.Logf("and the one after: published %d, removed %v, frozen %v, notes %q", r3.Published, r3.Removed, r3.Frozen, r3.Notes)
	s = openSession(t, pc.Machine)
	lv, _ := s.graph.Version(s.state.Local["zgone.md"])
	t.Logf("the PC's Local of zgone.md: %s %+v; heads %v", s.state.Local["zgone.md"], lv, s.graph.Heads("zgone.md"))
	for _, h := range s.graph.Heads("zgone.md") {
		hv, _ := s.graph.Version(h)
		t.Logf("head %s: %+v", h, hv)
	}
	t.Logf("r: notsent %v rewriting %v vanished %v waiting %v held %v written %v", r.NotSent, r.Rewriting, r.Vanished, r.Waiting, r.Held, r.Written)
	s.close()
	got := pc.files(t)
	if got["zgone.md"] != "was here\n" {
		t.Errorf("the file made again on the PC was removed by the cycle after the cut: removed %v; published %d", r.Removed, r.Published)
	}
	laptop.cycle(t)
	if lf := laptop.files(t); lf["zgone.md"] != "was here\n" {
		t.Errorf("the laptop does not hold the file made again: %v", lf)
	}
}

// Control: the same PC, its first cycle not cut, makes the file again.
func TestAWholeFirstCycleKeepsAFileMadeAgain(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "keep.md", "kept\n")
	laptop.put(t, "zgone.md", "was here\n")
	laptop.cycle(t)
	info, err := os.Stat(filepath.Join(laptop.root, "zgone.md"))
	if err != nil {
		t.Fatal(err)
	}
	laptop.remove(t, "zgone.md")
	if r := laptop.cycle(t); r.Published != 1 {
		t.Fatalf("the laptop's deletion: %+v", r)
	}
	for i := range 10 {
		pc.put(t, fmt.Sprintf("a%02d.md", i), fmt.Sprintf("pc file %d\n", i))
	}
	pc.put(t, "zgone.md", "was here\n")
	if err := os.Chtimes(filepath.Join(pc.root, "zgone.md"), time.Time{}, info.ModTime()); err != nil {
		t.Fatal(err)
	}
	pc.cycle(t)
	pc.cycle(t)
	if got := pc.files(t); got["zgone.md"] != "was here\n" {
		t.Errorf("an uncut first cycle removed the file made again: %v", got)
	}
}

// junction makes link a junction to target (no privilege needed).
func junction(t *testing.T, link, target string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		return
	}
	if out, err := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v: %s", err, out)
	}
}

func settling(t *testing.T, w wstation) bool {
	t.Helper()
	s := openSession(t, w.Machine)
	defer s.close()
	return s.state.Settling
}

// Review of 12a, probe 2: one path Unknown every cycle (a junction in the
// root, never followed) keeps the scan from being whole, and so a machine's
// first synchronization from ever ending.
func TestAJunctionKeepsTheFirstSynchronizationForGood(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	laptop.cycle(t)
	junction(t, filepath.Join(pc.root, "linked"), t.TempDir())
	pc.put(t, "mine.md", "mine\n")
	for i := range 4 {
		r := pc.cycle(t)
		if i == 3 {
			t.Logf("the PC's 4th cycle: cut %v, published %d, written %v, notes %q", r.Cut, r.Published, r.Written, r.Notes)
		}
	}
	if settling(t, pc) {
		t.Errorf("after 4 quiet cycles the PC is still in its first synchronization: a junction in its root keeps every scan from being whole")
	}
}

// Review of 12a, probe 3: what a first synchronization never ended does.
// A file the PC's writer put in place, its keeping cut off by a stop, then
// deleted by the laptop: settled, the PC takes it for the version it wrote
// (placed) and removes it; still settling, it takes it for a file made
// again, and publishes it back, undoing the laptop's deletion.
func TestAFirstSynchronizationNeverEndedUndoesADeletion(t *testing.T) {
	t.Parallel()
	for _, link := range []bool{false, true} {
		laptop, pc := workspaceStations(t)
		laptop.put(t, "keep.md", "kept\n")
		laptop.cycle(t)
		if link {
			junction(t, filepath.Join(pc.root, "linked"), t.TempDir())
		}
		pc.cycle(t)
		pc.cycle(t)
		laptop.put(t, "y.md", "y\n")
		laptop.cycle(t)
		if _, err := workspaceCycle(ctx, pc.Machine, pc.policy(), func(step string) error {
			if step == "written" {
				return errCrash
			}
			return nil
		}); !errors.Is(err, errCrash) {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(filepath.Join(pc.root, "y.md")); string(b) != "y\n" {
			t.Fatalf("link %v: the PC's writer did not place y.md", link)
		}
		laptop.remove(t, "y.md")
		if r := laptop.cycle(t); r.Published != 1 {
			t.Fatalf("link %v: the laptop's deletion: %+v", link, r)
		}
		r := pc.cycle(t)
		laptop.cycle(t)
		t.Logf("link %v: settling %v; the PC published %d, removed %v; the laptop holds %v", link, settling(t, pc), r.Published, r.Removed, laptop.files(t))
		if _, back := laptop.files(t)["y.md"]; back {
			t.Errorf("link %v: the laptop's deletion of y.md was undone by the PC", link)
		}
	}
}

// Review of 12a, probe 4: what the release name takes, as the builds name
// a release (goreleaser, git describe, a short hash, a pseudo-version,
// "dev"), and refuses: Go's "(devel)", a branch's name.
func TestAReleaseIsNamedAsBuildsNameIt(t *testing.T) {
	t.Parallel()
	for _, r := range []string{"0.12.0", "v0.11.0-12-g10cde48", "v0.11.0-12-g10cde48-dirty", "0.12.1-SNAPSHOT-10cde48", "10cde48", "dev", "v0.0.0-20261207020406-10cde48a1b2c+dirty"} {
		if !releaseName.MatchString(r) {
			t.Errorf("release %q refused", r)
		}
	}
	for _, r := range []string{"(devel)", "heads/main", "", "v 1", "-v1", strings.Repeat("a", 65)} {
		if releaseName.MatchString(r) {
			t.Errorf("release %q taken", r)
		}
	}
}

// Review of 12a, probe 5: a stop while the merges are published publishes
// those whose contents were stored, but mergeAll returns before tell: the
// cycle reports none of the merges it published, and their notes are lost.
func TestMergesPublishedBeforeAStopAreReported(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	base := "one\ntwo\nthree\nfour\nfive\n"
	laptop.put(t, "m1.md", base)
	laptop.put(t, "m2.md", "uno\ndos\ntres\ncuatro\ncinco\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, "m1.md", "ONE\ntwo\nthree\nfour\nfive\n")
	laptop.put(t, "m2.md", "UNO\ndos\ntres\ncuatro\ncinco\n")
	laptop.cycle(t)
	pc.put(t, "m1.md", "one\ntwo\nthree\nfour\nFIVE\n")
	pc.put(t, "m2.md", "uno\ndos\ntres\ncuatro\nCINCO\n")
	f, ok := pc.Remote.(*remote.Folder)
	if !ok {
		t.Fatalf("the remote is a %T", pc.Remote)
	}
	stop := filepath.Join(t.TempDir(), "stop")
	slow := pc
	var p WorkspacePolicy
	slow.Remote, p = stopWatched(t, f, 3, stop, slow.policy()) // the PC's two edits, then the first merge
	p.StopFile, p.stopPoll, p.versions = stop, 5*time.Millisecond, 1
	r, err := WorkspaceCycle(ctx, slow.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	s := openSession(t, pc.Machine)
	merged := 0
	for _, path := range []string{"m1.md", "m2.md"} {
		if heads := s.graph.Heads(path); len(heads) == 1 {
			if v, _ := s.graph.Version(heads[0]); len(v.Parents) == 2 {
				merged++
			}
		}
	}
	s.close()
	t.Logf("cut %v, published %d, merged reported %v, merges in the graph %d", r.Cut, r.Published, r.Merged, merged)
	if merged != len(r.Merged) {
		t.Errorf("the cycle published %d merges and reported %d: %v", merged, len(r.Merged), r.Merged)
	}
}
