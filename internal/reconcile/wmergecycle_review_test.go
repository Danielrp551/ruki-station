package reconcile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/remote"
)

// Tests of the independent review of step 10b (the merge phase of the
// cycle), taken in: each showed a defect, fixed since, and its comment
// says the defect as it was.

// threeStations makes a workspace group of three machines, each with a
// root of its own, marked.
func threeStations(t *testing.T) (laptop, pc, desk wstation) {
	t.Helper()
	l, p, root := workspacePair(t)
	d := workspaceMachine(t, root)
	enroll(t, l, d)
	return markedStation(t, l), markedStation(t, p), markedStation(t, d)
}

// stoppedAt runs a cycle on w that stops at its first step named at, as a
// crash would there.
func stoppedAt(t *testing.T, w wstation, at string) {
	t.Helper()
	_, err := workspaceCycle(ctx, w.Machine, w.policy(), func(step string) error {
		if step == at {
			return errCrash
		}
		return nil
	})
	if !errors.Is(err, errCrash) {
		t.Fatalf("a cycle to stop at %s: %v", at, err)
	}
}

// Defect: a swap of two files' contents on one machine is never written on
// the others. Since 10b an overwrite waits for its old content to arrive at
// another path from the same change (wcycle.go write(), awaitArrivals over
// "over"). Here a.md's old content arrives at b.md and b.md's at a.md: each
// overwrite waits for the other, both are frozen ("its content was to arrive
// at ... which was not written"), every cycle, for good. Before 10b both
// were written (do() even fetches the content when the file it copies from
// was written over meanwhile: "two files swapped"). What should happen: the
// PC comes to hold the swap, as the laptop does.
func TestASwapOfTwoFilesIsWrittenOnTheOtherMachine(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "first\n")
	laptop.put(t, "b.md", "second one\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, "a.md", "second one\n")
	laptop.put(t, "b.md", "first\n")
	laptop.cycle(t)
	var r WorkspaceReport
	for range 3 {
		r = pc.cycle(t)
	}
	if files := pc.files(t); files["a.md"] != "second one\n" || files["b.md"] != "first\n" {
		t.Errorf("after three cycles the PC holds %q; its last cycle froze %v: %v", files, r.Frozen, r.Notes)
	}
}

// Defect: with three heads, where the last in the order of their contents'
// names holds the content of the base (a machine that changed the file and
// changed it back) and the other two merge by lines, foldSides returns its
// merge by lines with Lines unset and Keep.Content the placeholder "merged"
// (wmerge.go foldSides: mergeByContent's "a side left as the base had it
// gives way" returns acc, the placeholder, as a side). mergePath
// (wmergecycle.go, the default case) trusts Lines and publishes a version
// whose Content is "merged": no content name, no blob of it, the merge
// never written. What should happen: the desk merges both edits into one
// file, and every machine comes to hold it.
func TestAHeadAsTheBaseHadItGivesWayToAMergeByLines(t *testing.T) {
	t.Parallel()
	laptop, pc, desk := threeStations(t)
	m := laptop.Machine
	// A base whose content name sorts after both edits', so that the desk's
	// head (the base's content) is folded last.
	text := func(first, middle, last string) string {
		return first + "\nb\nc\n" + middle + "\ne\nf\n" + last + "\n"
	}
	var base, onLaptop, onPC, want, middle string
	for i := 0; base == ""; i++ {
		middle = fmt.Sprintf("d %d", i)
		b := text("a", middle, "g")
		name := contentNameOn(t, m, b)
		for j := range 64 {
			l, p := text(fmt.Sprintf("A %d", j), middle, "g"), text("a", middle, fmt.Sprintf("G %d", j))
			if contentNameOn(t, m, l) < name && contentNameOn(t, m, p) < name {
				base, onLaptop, onPC = b, l, p
				want = text(fmt.Sprintf("A %d", j), middle, fmt.Sprintf("G %d", j))
				break
			}
		}
	}
	laptop.put(t, "a.md", base)
	laptop.cycle(t)
	pc.cycle(t)
	desk.cycle(t)
	// The desk changes it, then changes it back: its head holds the base's
	// content, a version of its own.
	desk.put(t, "a.md", text("a", "D, longer", "g"))
	desk.cycle(t)
	desk.put(t, "a.md", base)
	desk.cycle(t)
	// The laptop and the PC publish their edits and stop before merging.
	laptop.put(t, "a.md", onLaptop)
	stoppedAt(t, laptop, "record")
	pc.put(t, "a.md", onPC)
	stoppedAt(t, pc, "record")
	_, err := WorkspaceCycle(ctx, desk.Machine, desk.policy())
	if err != nil {
		// Every machine that holds the three heads stops the same way, every
		// cycle.
		var stopped []string
		for _, w := range []wstation{laptop, pc, desk, laptop, pc, desk} {
			if _, err := WorkspaceCycle(ctx, w.Machine, w.policy()); err != nil {
				stopped = append(stopped, w.Identity.Machine[:8])
			}
		}
		t.Fatalf("the desk's merge stopped its cycle: %v; the cycles after it that stopped too: %v", err, stopped)
	}
	for range 2 {
		for _, w := range []wstation{laptop, pc, desk} {
			if _, err := WorkspaceCycle(ctx, w.Machine, w.policy()); err != nil {
				t.Fatalf("a cycle after the merge: %v", err)
			}
		}
	}
	s := openSession(t, desk.Machine)
	defer s.close()
	for _, h := range s.graph.Heads("a.md") {
		if v, _ := s.graph.Version(h); v.Content == mergedContent {
			t.Errorf("a version of a.md names its content %q", v.Content)
		}
	}
	for _, w := range []wstation{laptop, pc, desk} {
		if got := w.files(t)["a.md"]; got != want {
			t.Errorf("a machine holds %q, want %q", got, want)
		}
	}
}

// slowBlobs is a folder remote whose blobs take delay to fetch, as over a
// slow link; records are fetched at once.
type slowBlobs struct {
	*remote.Folder
	delay time.Duration
}

func (s *slowBlobs) GetTo(ctx context.Context, name string, limit int64, sink remote.Sink) (remote.Info, error) {
	if strings.HasPrefix(name, "blobs/") {
		time.Sleep(s.delay)
	}
	return s.Folder.GetTo(ctx, name, limit, sink)
}

func (s *slowBlobs) Get(ctx context.Context, name string, limit int64) ([]byte, error) {
	if strings.HasPrefix(name, "blobs/") {
		time.Sleep(s.delay)
	}
	return s.Folder.Get(ctx, name, limit)
}

// slowly returns w seeing its remote through slowBlobs.
func slowly(t *testing.T, w wstation, delay time.Duration) wstation {
	t.Helper()
	f, ok := w.Remote.(*remote.Folder)
	if !ok {
		t.Fatalf("the machine's remote is a %T", w.Remote)
	}
	w.Remote = &slowBlobs{Folder: f, delay: delay}
	return w
}

// apartMany makes n text files changed apart on the laptop and the PC, the
// PC's published, the laptop's on its disk only.
func apartMany(t *testing.T, laptop, pc wstation, n int) {
	t.Helper()
	for i := range n {
		laptop.put(t, fmt.Sprintf("f%02d.md", i), "1\n2\n3\n4\n5\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	for i := range n {
		pc.put(t, fmt.Sprintf("f%02d.md", i), "one\n2\n3\n4\n5\n")
		laptop.put(t, fmt.Sprintf("f%02d.md", i), "1\n2\n3\n4\nfive\n")
	}
	pc.cycle(t)
}

// Defect: merges that take longer than what is left of a cycle's deadline
// are never published, cycle after cycle. mergeAll merges every path
// before it publishes any; once past the deadline it breaks out of its
// loop and calls publish, whose first act is `if c.late() { return errCut }`
// (wcycle.go publish): what this cycle merged is dropped, and the next
// cycle starts again from the first path, and is cut again. The design
// (decision 1) says a cycle past its deadline stops between merges, "as
// between batches", and the next goes on; here the next starts over. What
// should happen: the merges made before the deadline are published (merge
// and publish batch by batch), so a few cycles get through them all.
func TestMergesBeforeTheDeadlineArePublished(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	const n = 20
	apartMany(t, laptop, pc, n)
	slow := slowly(t, laptop, 300*time.Millisecond)
	p := slow.policy()
	p.Deadline = 3 * time.Second
	published := 0
	for i := range 4 {
		r, err := WorkspaceCycle(ctx, slow.Machine, p)
		if err != nil {
			t.Fatal(err)
		}
		if i > 0 {
			published += r.Published
		}
		t.Logf("cycle %d: cut %v, published %d, merged %d", i+1, r.Cut, r.Published, len(r.Merged))
	}
	if published == 0 {
		t.Errorf("four cycles of the laptop, each past its deadline, published none of the %d merges", n)
	}
}

// Defect: Report.Merged names paths whose merge was never published. In
// mergePath the path goes into c.r.Merged (and Conflicts, Copies, Notes)
// as soon as it is merged in memory; mergeAll may then publish nothing (a
// cycle cut at its deadline, as here; a merge whose blob could not be
// stored, frozen by publish). What should happen: a path reported merged
// is one whose merge was published this cycle.
func TestAMergeReportedIsAMergePublished(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	const n = 20
	apartMany(t, laptop, pc, n)
	slow := slowly(t, laptop, 300*time.Millisecond)
	p := slow.policy()
	p.Deadline = 3 * time.Second
	r, err := WorkspaceCycle(ctx, slow.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	s := openSession(t, laptop.Machine)
	defer s.close()
	for _, path := range r.Merged {
		if heads := s.graph.Heads(path); len(heads) != 1 {
			t.Errorf("%s is reported merged and has %d heads (cut %v, published %d)", path, len(heads), r.Cut, r.Published)
		}
	}
	if len(r.Merged) == 0 {
		t.Skip("no merge was made before the deadline on this machine: the defect is not reached")
	}
}

// Defect (the code does not do what the design's revision says): item 5
// says that in a first synchronization, with nothing at the path, a file
// whose content any version of that path held is that version, and the
// newer head is written over it. local() (wcycle.go, heldBefore) makes an
// exception the revision does not: where every head is a deletion, the
// stale file is published as made again, and every machine gets back a
// file the group deleted. And it is not even consistent: placed(), run
// first, adopts a stale file whose time is still its version's (a backup
// restored with its times), and that one is removed. Here one stale backup
// holds two files the laptop deleted, one with its time kept and one
// without: the first is removed, the second comes back to the laptop. What
// should happen: both are taken as the versions they are, and both stay
// deleted.
//
// Taken in with the other answer: the independent review of the cycle
// (TestAFileMadeAgainOnAPathDeletedTravels) found a file a person had
// just made there, on a machine's first cycle, removed by that cycle, and
// the two cannot be told apart. A file is not removed from the disk in
// front of its owner for a content a deleted version held: both are made
// again, whatever their time, and deleting them again ends it.
func TestAStaleFileTheGroupDeletedIsMadeAgainWhateverItsTime(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "keep.md", "kept\n")
	laptop.put(t, "timed.md", "deleted since, its time kept\n")
	laptop.put(t, "untimed.md", "deleted since, its time not kept\n")
	laptop.cycle(t)
	info, err := os.Stat(filepath.Join(laptop.root, "timed.md"))
	if err != nil {
		t.Fatal(err)
	}
	laptop.remove(t, "timed.md")
	laptop.remove(t, "untimed.md")
	laptop.cycle(t)
	// The PC's first synchronization, onto a backup of the root taken
	// before the deletions.
	pc.put(t, "keep.md", "kept\n")
	pc.put(t, "timed.md", "deleted since, its time kept\n")
	if err := os.Chtimes(filepath.Join(pc.root, "timed.md"), time.Time{}, info.ModTime()); err != nil {
		t.Fatal(err)
	}
	pc.put(t, "untimed.md", "deleted since, its time not kept\n")
	r := pc.cycle(t)
	laptop.cycle(t)
	if files := laptop.files(t); len(files) != 3 {
		t.Errorf("the laptop holds %v after the PC's first synchronization (the PC published %d, removed %v)", files, r.Published, r.Removed)
	}
}

// Defect: an edit lost silently in a merge of three heads. mergePath folds
// every head over one base, the best common ancestor of all of them
// (wmergecycle.go baseOf, BestAncestorsOf(heads...)). When two heads share
// a newer ancestor than the third, they are merged over the older one: a
// line one of them changed back to what the older base had looks unchanged,
// and the other's line from the newer ancestor wins, with no conflict and
// no copy. Here every machine took x (line 3 "3" became "X"); the laptop
// then changed line 3 back and line 7, the PC changed line 9; the desk,
// which had not written x, changed line 1. Merged over v0, the laptop's
// change of line 3 is lost: X comes back. What should happen: the
// laptop's and the PC's heads are merged over x, their common base (as
// git's recursive merge would), and the result holds every edit:
// "one 2 3 4 5 6 seven 8 nine".
func TestAMergeOfThreeHeadsKeepsALineChangedBack(t *testing.T) {
	t.Parallel()
	laptop, pc, desk := threeStations(t)
	laptop.put(t, "a.md", "1\n2\n3\n4\n5\n6\n7\n8\n9\n")
	for _, w := range []wstation{laptop, pc, desk} {
		w.cycle(t)
	}
	laptop.put(t, "a.md", "1\n2\nX\n4\n5\n6\n7\n8\n9\n")
	laptop.cycle(t)
	pc.cycle(t)
	// The desk changes line 1 of v0, publishing before it writes x.
	desk.put(t, "a.md", "one\n2\n3\n4\n5\n6\n7\n8\n9\n")
	stoppedAt(t, desk, "record")
	// The laptop changes x's line 3 back and its line 7; the PC its line 9.
	laptop.put(t, "a.md", "1\n2\n3\n4\n5\n6\nseven\n8\n9\n")
	stoppedAt(t, laptop, "record")
	pc.put(t, "a.md", "1\n2\nX\n4\n5\n6\n7\n8\nnine\n")
	stoppedAt(t, pc, "record")
	r := desk.cycle(t)
	if got, want := desk.files(t)["a.md"], "one\n2\n3\n4\n5\n6\nseven\n8\nnine\n"; got != want {
		t.Errorf("the desk merged a.md into %q, want %q (merged %v, conflicts %v, copies %v)", got, want, r.Merged, r.Conflicts, r.Copies)
	}
}
