package reconcile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/ledger"
)

// Tests of the independent review of step 9b3 (the receiver's caps), taken
// in: each showed a defect, fixed since, and its comment says the defect as
// it was.

// A removal is not counted when its sender cycle made its content anywhere
// (wcaps.go, made), not only where that content still arrives here, as the
// design has it: files moved in one cycle and deleted in the next, both read
// here together (this machine was off, or cycles less often), are removed
// here counted for neither cycle, past the cap. Read apart, the deletion is
// held back.
func TestAMoveThenADeletionReadTogetherAreCapped(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for i := range 10 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), fmt.Sprintf("file %d\n", i))
	}
	laptop.put(t, "moved/stays.md", "s\n")
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	for i := range 6 {
		laptop.rename(t, fmt.Sprintf("docs/f%03d.md", i), fmt.Sprintf("moved/f%03d.md", i))
	}
	laptop.cycle(t)
	for i := range 6 {
		laptop.remove(t, fmt.Sprintf("moved/f%03d.md", i))
	}
	laptop.cycle(t)
	r := cappedCycle(t, pc, false)
	if len(r.Removed) > 5 || len(r.Capped) == 0 {
		t.Errorf("removed %d files here, capped %v", len(r.Removed), r.Capped)
	}
}

// A removal is not counted when its sender cycle made its content at any
// one other path: one arrival stands for any number of removals, where the
// sender pairs a deletion with an arrival one to one. A sender cycle that
// deletes many files of one content (empty files, a license copied in each
// folder) and makes one new file of it has them all removed here, past the
// cap, and none is held back with the rest of that cycle.
func TestOneArrivalExcusesOneRemovalOfItsContent(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	removeMany(t, laptop, "docs", 0, 10)
	laptop.put(t, "new.md", "f\n")
	laptop.cycle(t)
	r := cappedCycle(t, pc, false)
	if len(r.Removed) > 5 || len(r.Capped) == 0 {
		t.Errorf("removed %d files here, capped %v", len(r.Removed), r.Capped)
	}
}

// LetThrough lets a sender cycle through whole once any of it was said: a
// cycle said for its overwrites has its removals, read after and never
// said, let through with them. Capped keeps neither what kind was said nor
// compares the count it keeps.
func TestLetThroughLetsThroughNoRemovalNeverSaid(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	for i := range 6 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	removeMany(t, laptop, "docs", 10, 16)
	p := laptop.policy()
	p.versions = 6
	read := false
	if _, err := workspaceCycle(ctx, laptop.Machine, p, func(step string) error {
		if step == "record" && !read {
			read = true
			if r := cappedCycle(t, pc, false); len(r.Capped) != 1 || len(r.Removed) != 0 || len(r.Written) != 0 {
				t.Errorf("the edits alone: capped %v, removed %v, written %v", r.Capped, r.Removed, r.Written)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r := cappedCycle(t, pc, true); len(r.Removed) != 0 {
		t.Errorf("letting through the overwrites said, the PC removed %d files never said: notes %q", len(r.Removed), r.Notes)
	}
}

// The same, within one kind: said for six removals, a cycle lets through
// twelve, the rest of the sender's cycle read after it was said.
func TestLetThroughLetsThroughNoMoreThanWasSaid(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	removeMany(t, laptop, "docs", 0, 12)
	p := laptop.policy()
	p.versions = 6
	read := false
	if _, err := workspaceCycle(ctx, laptop.Machine, p, func(step string) error {
		if step == "record" && !read {
			read = true
			if r := cappedCycle(t, pc, false); len(r.Capped) != 1 || len(r.Removed) != 0 {
				t.Errorf("the first six: capped %v, removed %v", r.Capped, r.Removed)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r := cappedCycle(t, pc, true); len(r.Removed) > 6 {
		t.Errorf("six said, the PC removed %d: notes %q", len(r.Removed), r.Notes)
	}
}

// A sender's change is counted by the number of the cycle that published
// each part: a sender cycle stopped midway (a crash, or its deadline, which
// a large change of contents meets as a matter of course) publishes the rest
// under its next cycle's number, and each part, within the cap, goes.
func TestAChangeStoppedMidwayIsCountedWhole(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	removeMany(t, laptop, "docs", 0, 8)
	p := laptop.policy()
	p.versions = 4
	batches := 0
	if _, err := workspaceCycle(ctx, laptop.Machine, p, func(step string) error {
		if step == "blob" {
			if batches++; batches == 2 {
				return errCrash
			}
		}
		return nil
	}); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	laptop.cycle(t)
	if r := cappedCycle(t, pc, false); len(r.Removed) > 5 {
		t.Errorf("one change of 8 deletions: the PC removed %d, capped %v", len(r.Removed), r.Capped)
	}
}

// What a sender cycle wrote over here is counted, once done, by its
// version's parent, not by what this machine had: a file the sender deleted
// and made again has a deletion for parent, so writing it over a file here
// counts as nothing done. A sender cycle that makes again files whose
// deletion this machine did not take (a folder regenerated while this
// machine was away, or the deletion held back here) writes over any number
// of them here, read in parts within the cap.
func TestOverwritesOfFilesMadeAgainAreCountedOnceDone(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	removeMany(t, laptop, "docs", 0, 12)
	laptop.cycle(t)
	for i := range 12 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "made again\n")
	}
	p := laptop.policy()
	p.versions = 4
	var written int
	parts := 0
	if _, err := workspaceCycle(ctx, laptop.Machine, p, func(step string) error {
		if step == "record" && parts < 2 {
			parts++
			r := cappedCycle(t, pc, false)
			written += len(r.Written)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if written > 5 {
		t.Errorf("one sender cycle wrote over %d files here, past the cap of 5", written)
	}
}

// An arrival whose content is the file's here already is counted as an
// overwrite: a sender that undoes a change held back here (files deleted by
// mistake, put back as they were) is held back again, as writing over files
// that would not change.
func TestFilesPutBackAsTheyWereAreNoOverwrites(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	removeMany(t, laptop, "docs", 0, 6)
	laptop.cycle(t)
	if r := cappedCycle(t, pc, false); len(r.Capped) != 1 {
		t.Fatalf("the deletions: capped %v", r.Capped)
	}
	putMany(t, laptop, "docs", 6)
	laptop.cycle(t)
	if r := cappedCycle(t, pc, false); len(r.Capped) != 0 {
		t.Errorf("the files put back as they were: capped %v, notes %q", r.Capped, r.Notes)
	}
	same(t, laptop, pc)
}

// A let through is decided only in write(), after this machine publishes:
// a cycle that lets through and stops before its writes (a crash, or its
// deadline, while it publishes its own changes) leaves nothing of it, and
// the next cycle holds the sender cycle back again, said, as if a person had
// not let it through. The change saves 9b2's LetGo before publishing for
// this very reason.
func TestWhatWasLetThroughSurvivesAStopBeforeTheWrites(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 20)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	removeMany(t, laptop, "docs", 0, 6)
	laptop.cycle(t)
	if r := cappedCycle(t, pc, false); len(r.Capped) != 1 {
		t.Fatalf("the deletions: capped %v", r.Capped)
	}
	pc.put(t, "mine.md", "m\n")
	p := pc.policy()
	p.MaxRemoved, p.MaxOverwritten, p.LetThrough = 5, 5, true
	if _, err := workspaceCycle(ctx, pc.Machine, p, func(step string) error {
		if step == "blob" {
			return errCrash
		}
		return nil
	}); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	if r := cappedCycle(t, pc, false); len(r.Removed) != 6 {
		t.Errorf("after the stop: capped %v, removed %d", r.Capped, len(r.Removed))
	}
}

// A file a capped overwrite holds back counts as staying here (wcycle.go,
// replaced is taken after capJobs), so a rename's removal whose arrival is
// held here goes, as the content is still in that file; when the overwrite
// is let through, that file is written over and the content is nowhere
// here. Without the cap both jobs were of one cycle, and the removal
// waited.
func TestACappedOverwriteKeepsARenamesRemovalWaiting(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "docs/p.md", "X\n")
	laptop.put(t, "docs/q.md", "X\n")
	putMany(t, laptop, "other", 5)
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	if err := os.MkdirAll(filepath.Join(pc.root, "keep", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	cappedCycle(t, pc, false)
	if err := os.Mkdir(filepath.Join(laptop.root, "keep"), 0o700); err != nil {
		t.Fatal(err)
	}
	laptop.rename(t, "docs/p.md", "keep/p.md")
	laptop.put(t, "docs/q.md", "Y\n")
	for i := range 5 {
		laptop.put(t, fmt.Sprintf("other/f%03d.md", i), "edited\n")
	}
	laptop.cycle(t)
	cappedCycle(t, pc, false)
	cappedCycle(t, pc, true)
	files := pc.files(t)
	for _, content := range files {
		if content == "X\n" {
			return
		}
	}
	t.Errorf("the content moved into a place held on the PC is nowhere there: %v", files)
}

// The caps walk every version the graph holds, building a key of each, and
// every path here, each cycle, even when no job removes or writes over a
// file here: about 0.3 s a cycle at 100,000 versions over 70,000 paths on
// the review's machine (a session's load of 100,000 versions takes 1.3 s
// there), ten times that at 1,000,000.
func TestTheCapsCostNothingWhenNothingIsCounted(t *testing.T) {
	g := newGraph(ledger.Workspace)
	st := &state{Local: map[string]string{}}
	s := newStore(filepath.Join(t.TempDir(), storeFile))
	paths := 70_000
	last := make([]string, paths)
	for i := range 100_000 {
		p := i % paths
		v := Version{Path: fmt.Sprintf("src/projects/notes/file-%06d.md", p), Content: fmt.Sprintf("%064x", i), Blob: "b", Size: 1}
		if last[p] != "" {
			v.Parents = []string{last[p]}
		}
		id, err := g.Add(v)
		if err != nil {
			t.Fatal(err)
		}
		last[p] = id
		st.Local[v.Path] = id
		s.origins[id] = origin{Machine: storeMachine, Cycle: uint64(i/500 + 1)} //nolint:gosec // G115: small
	}
	c := &wrun{s: &session{state: st, graph: g, store: s}, frozen: map[string]string{}, capped: map[string]string{}}
	took := time.Hour
	for range 3 {
		start := time.Now()
		_, _, _ = c.capJobs(nil, nil, nil)
		took = min(took, time.Since(start))
	}
	if took > 30*time.Millisecond {
		t.Errorf("the caps with nothing to count took %v at 100,000 versions", took)
	}
}
