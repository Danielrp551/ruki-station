package reconcile

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/remote"
)

// Tests of the independent review of step 9a, taken in: each showed a defect, fixed
// since, and its comment says the defect as it was.

// A widening's scan cut short forgets the hold that made the widening wait:
// the folder the old rule kept out is unknown in the cycle that first judges
// by the new rules, its hold is taken out of the store, and the next cycle
// publishes what is in it, never said, never let in. The hold lies below
// the folder the scan could not list.
func TestACutScanKeepsTheHoldAWideningWaitsOn(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".rukiignore", "proj/exports/\n")
	laptop.put(t, "proj/exports/big.csv", "kept out\n")
	if r := laptop.cycle(t); r.Published != 1 {
		t.Fatalf("published %d, want the ignore file alone", r.Published)
	}
	laptop.put(t, ".rukiignore", "# no rule left\n")
	laptop.cycle(t) // publishes the new ignore file, still holding by the old
	laptop.cycle(t) // the old rule holds one cycle more: the last kept scan was judged by it
	// The first cycle that judges by the new rules alone: its scan runs out
	// of time before it lists proj/.
	p := laptop.policy()
	p.Deadline, p.scanBy = time.Hour, -time.Second
	if _, err := workspaceCycle(ctx, laptop.Machine, p, nil); err != nil {
		t.Fatal(err)
	}
	r := laptop.cycle(t)
	if r.Published != 0 || !slices.Equal(r.Waiting, []string{"proj/exports/big.csv"}) {
		t.Errorf("after a cut scan: published %d, waiting %v", r.Published, r.Waiting)
	}
	pc.cycle(t)
	if _, ok := pc.files(t)["proj/exports/big.csv"]; ok {
		t.Error("what the old rule kept out went up, never let in")
	}
}

// A file a rule held, too large when the rule goes, is held by its size
// from then on: the store's hold of it is no longer a widening's, and once
// the file is small again (a log rotated) it goes up, never let in.
func TestAWideningHeldBySizeStillWaitsOnceTheFileShrinks(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	p := laptop.policy()
	p.BlobLimit = 100
	run := func(w wstation) WorkspaceReport {
		t.Helper()
		r, err := WorkspaceCycle(ctx, w.Machine, WorkspacePolicy{Root: w.root, BlobLimit: p.BlobLimit, ungated: true})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	laptop.put(t, ".rukiignore", "*.log\n")
	laptop.put(t, "app.log", strings.Repeat("a log line\n", 20)) // larger than kept, and ignored
	run(laptop)
	laptop.put(t, ".rukiignore", "# no rule left\n")
	run(laptop) // publishes the new ignore file, still holding by the old
	run(laptop) // the old rule holds one cycle more: the last kept scan was judged by it
	if r := run(laptop); !slices.Equal(r.Held, nil) || r.Published != 0 {
		t.Fatalf("the cycle judging by the new rules alone, the log held by its size: held %v, published %d", r.Held, r.Published)
	}
	laptop.put(t, "app.log", "rotated\n")
	r := run(laptop)
	if r.Published != 0 || !slices.Equal(r.Waiting, []string{"app.log"}) {
		t.Errorf("the log rotated: published %d, waiting %v", r.Published, r.Waiting)
	}
	run(pc)
	if _, ok := pc.files(t)["app.log"]; ok {
		t.Error("what the old rule kept out went up, never let in")
	}
}

// LetIn lets in every widening of its cycle, not the ones said: a rule
// lifted elsewhere that first stops holding in the cycle a person lets in
// what waited lets in what it held with what was said, never said itself.
func TestLetInLetsInOnlyWhatWasSaid(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".rukiignore", "exports/\nprivate/\n")
	laptop.cycle(t)
	pc.cycle(t)
	pc.put(t, "exports/p.csv", "p\n")
	pc.put(t, "private/diary.md", "not for the bucket\n")
	if r := pc.cycle(t); r.Published != 0 {
		t.Fatalf("the PC published %d", r.Published)
	}
	laptop.put(t, ".rukiignore", "private/\n")
	laptop.cycle(t)
	pc.cycle(t) // takes the new rules first, and holds by the old one cycle more
	if r := pc.cycle(t); !slices.Equal(r.Waiting, []string{"exports/p.csv"}) {
		t.Fatalf("waiting %v", r.Waiting)
	}
	// The person lets exports/p.csv in; meanwhile the laptop lifts private/.
	laptop.put(t, ".rukiignore", "# none\n")
	laptop.cycle(t)
	pc.cycle(t) // takes the new rules first, and holds by the old one cycle more
	pol := pc.policy()
	pol.LetIn = true
	r, err := WorkspaceCycle(ctx, pc.Machine, pol)
	if err != nil {
		t.Fatal(err)
	}
	// Asked of the PC: the laptop's own old rule still holds private/ there
	// this cycle, so its files would not tell.
	if r.Published != 1 || !slices.Equal(r.Waiting, []string{"private/diary.md"}) {
		t.Errorf("let in what was never said as waiting: published %d, waiting %v, notes %v", r.Published, r.Waiting, r.Notes)
	}
}

// The hold a widening keeps in the store covers, for status, a path the
// group tracks and this machine synchronizes: status lists it as held. And
// when a hold later starts over that path, it is never said, as the store
// held it already.
func TestAWaitingHoldNeitherMisleadsStatusNorSilencesANewHold(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".rukiignore", "exports/\n")
	laptop.put(t, "exports/l.csv", "l\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, ".rukiignore", "# none\n")
	laptop.cycle(t)
	laptop.cycle(t) // the old rule holds one cycle more: the last kept scan was judged by it
	if r := laptop.cycle(t); !slices.Equal(r.Waiting, []string{"exports/l.csv"}) {
		t.Fatalf("waiting %v", r.Waiting)
	}
	pc.cycle(t) // takes the new rules
	pc.put(t, "exports/p.csv", "p\n")
	if r := pc.cycle(t); r.Published != 1 {
		t.Fatalf("the PC published %d", r.Published)
	}
	if r := laptop.cycle(t); !slices.Equal(r.Written, []string{"exports/p.csv"}) || len(r.Held) != 0 {
		t.Fatalf("the laptop wrote %v, held %v", r.Written, r.Held)
	}
	st, err := Inspect(laptop.Identity, laptop.State)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range st.Held {
		if h.Path == "exports/p.csv" {
			t.Errorf("status lists as held a path synchronized here: %+v", h)
		}
	}
	laptop.put(t, ".rukiignore", "exports/\n")
	r := laptop.cycle(t)
	if !slices.Contains(r.Held, "exports/p.csv") || len(notesFor(r, "exports/p.csv")) != 1 {
		t.Errorf("a hold starting now: held %v, notes %v", r.Held, r.Notes)
	}
}

// A path the group deleted, below a folder now held here, is frozen and
// said every cycle: the hold is said once only of what the group tracks.
func TestAPathDeletedBelowAHoldIsNotSaid(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "proj/a.md", "a\n")
	laptop.put(t, "proj/old.md", "old\n")
	laptop.cycle(t)
	laptop.remove(t, "proj/old.md")
	if r := laptop.cycle(t); r.Published != 1 {
		t.Fatalf("published %d", r.Published)
	}
	if err := os.Mkdir(filepath.Join(laptop.root, "proj", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if r := laptop.cycle(t); !slices.Equal(r.Held, []string{"proj/a.md"}) || len(notesFor(r, "proj/old.md")) != 0 {
		t.Errorf("the cycle the hold starts: held %v, notes %v", r.Held, r.Notes)
	}
	for i := range 2 {
		if r := laptop.cycle(t); len(r.Frozen) != 0 || len(notesFor(r, "proj/old.md")) != 0 {
			t.Errorf("cycle %d after the hold: frozen %v, notes %v", i+1, r.Frozen, r.Notes)
		}
	}
}

// Two machines that make the ignore file at once, by names of one fold, make
// two paths of it; a machine's union holds by one path's versions alone, so
// what the other's rules keep out goes up from it.
func TestTheUnionTakesTheIgnoreFilesOtherName(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".RukiIgnore", "# the laptop's\n")
	pc.put(t, ".rukiignore", "exports/\n")
	done := false
	_, err := workspaceCycle(ctx, laptop.Machine, laptop.policy(), func(step string) error {
		if step == "scan" && !done {
			done = true
			pc.cycle(t) // the PC publishes its ignore file, not having read the laptop's
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	laptop.cycle(t) // reads the PC's ignore file, the rule exports/
	laptop.put(t, "exports/a.csv", "a\n")
	if r := laptop.cycle(t); r.Published != 0 {
		t.Errorf("the laptop published %d, what the PC's ignore file keeps out", r.Published)
	}
	// Two names of one fold are left as they are, said: neither is written
	// first over the other (one file to Windows), nor made beside it.
	if r := pc.cycle(t); slices.Contains(r.Written, ".RukiIgnore") || pc.files(t)[".rukiignore"] != "exports/\n" {
		t.Errorf("the PC wrote %v; it holds %v", r.Written, pc.files(t))
	}
}

// The ignore file written first is not in the report: the cycle that changes
// this machine's rules does not say it wrote the file that holds them.
func TestTheIgnoreFileWrittenFirstIsReported(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".rukiignore", "*.log\n")
	laptop.put(t, "stays.md", "stays\n") // not every file goes: that waits (wguards.go)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, ".rukiignore", "*.log\nexports/\n")
	laptop.cycle(t)
	r := pc.cycle(t)
	if got := pc.files(t)[".rukiignore"]; got != "*.log\nexports/\n" {
		t.Fatalf("the PC's ignore file is %q", got)
	}
	if !slices.Contains(r.Written, ".rukiignore") {
		t.Errorf("written %v, notes %v: the ignore file is not said", r.Written, r.Notes)
	}
	laptop.remove(t, ".rukiignore")
	laptop.cycle(t)
	r = pc.cycle(t)
	if _, ok := pc.files(t)[".rukiignore"]; ok {
		t.Fatal("the PC's ignore file is still there")
	}
	if !slices.Contains(r.Removed, ".rukiignore") {
		t.Errorf("removed %v, notes %v: the ignore file's removal is not said", r.Removed, r.Notes)
	}
}

// A path the group tracks that this machine's rules hold, with no folder of
// it here, is refused by the writer and frozen, said every cycle, and not
// counted as held: a machine that joins a group whose shared rule holds a
// folder of hundreds of tracked files says each, every cycle.
func TestAPathTheRulesHoldWithNoFolderHereIsHeld(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	pc.put(t, "exports/x.csv", "x\n")
	pc.cycle(t)
	laptop.put(t, ".rukiignore", "exports/\n")
	laptop.cycle(t)
	for i := range 2 {
		r := laptop.cycle(t)
		if len(notesFor(r, "exports/x.csv")) != 0 || !slices.Equal(r.Held, []string{"exports/x.csv"}) {
			t.Errorf("cycle %d: held %v, frozen %v, notes %v", i+1, r.Held, r.Frozen, r.Notes)
		}
	}
}

// Status lists only the held paths this machine took: a path the group
// tracks that this machine holds and never had is counted in the report,
// whose note says status lists them, and missing from status.
func TestStatusListsAHeldPathThisMachineNeverHad(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "proj/a.md", "a\n")
	laptop.cycle(t)
	pc.cycle(t)
	if err := os.Mkdir(filepath.Join(pc.root, "proj", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	pc.cycle(t)
	laptop.put(t, "proj/new.md", "new\n")
	laptop.cycle(t)
	r := pc.cycle(t)
	st, err := Inspect(pc.Identity, pc.State)
	if err != nil {
		t.Fatal(err)
	}
	var listed []string
	for _, h := range st.Held {
		listed = append(listed, h.Path)
	}
	if !slices.Equal(listed, r.Held) {
		t.Errorf("the report holds %v, status lists %v", r.Held, listed)
	}
}

// A tracked file moved into a folder whose widening waits is published as
// deleted, its arrival waiting: the other machines remove it, and only the
// machine it waits on keeps it, though the cycle holds the arrival that
// pairs with the deletion.
func TestAFileMovedIntoAWaitingFolderIsKeptElsewhere(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".rukiignore", "exports/\n")
	laptop.put(t, "exports/l.csv", "l\n")
	laptop.put(t, "notes/a.md", "a\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, ".rukiignore", "# none\n")
	laptop.cycle(t)
	laptop.cycle(t) // the old rule holds one cycle more: the last kept scan was judged by it
	if r := laptop.cycle(t); !slices.Equal(r.Waiting, []string{"exports/l.csv"}) {
		t.Fatalf("waiting %v", r.Waiting)
	}
	if err := os.MkdirAll(filepath.Join(laptop.root, "exports"), 0o700); err != nil {
		t.Fatal(err)
	}
	laptop.rename(t, "notes/a.md", "exports/a.md")
	r := laptop.cycle(t)
	pc.cycle(t)
	if _, ok := pc.files(t)["notes/a.md"]; !ok {
		t.Errorf("the PC removed notes/a.md, which waits on the laptop as exports/a.md: published %d, waiting %v", r.Published, r.Waiting)
	}
}

// Another machine's LetIn releases this machine's own file at the same path:
// the path is tracked once the other publishes it, so this machine's file,
// held here by the old rule and never let in here, goes up as a second head.
func TestAnotherMachinesLetInLeavesThisMachinesFile(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".rukiignore", "exports/\n")
	laptop.put(t, "exports/x.csv", "the laptop's, not for the bucket\n")
	laptop.cycle(t)
	pc.cycle(t)
	pc.put(t, "exports/x.csv", "the PC's\n")
	pc.cycle(t)
	laptop.put(t, ".rukiignore", "# none\n")
	laptop.cycle(t)
	laptop.cycle(t) // the old rule holds one cycle more: the last kept scan was judged by it
	if r := laptop.cycle(t); !slices.Equal(r.Waiting, []string{"exports/x.csv"}) {
		t.Fatalf("the laptop: waiting %v", r.Waiting)
	}
	pc.cycle(t) // takes the new rules first, and holds by the old one cycle more
	if r := pc.cycle(t); !slices.Equal(r.Waiting, []string{"exports/x.csv"}) {
		t.Fatalf("the PC: waiting %v", r.Waiting)
	}
	pol := pc.policy()
	pol.LetIn = true
	if r, err := WorkspaceCycle(ctx, pc.Machine, pol); err != nil || r.Published != 1 {
		t.Fatalf("the PC lets in: published %d, %v", r.Published, err)
	}
	if r := laptop.cycle(t); r.Published != 0 {
		t.Errorf("the laptop published %d, its own file never let in here; waiting %v", r.Published, r.Waiting)
	}
}

// A scan cut short forgets the holds it did not reach: a tracked path held
// here is said again as first held by the next full scan.
func TestACutScanDoesNotMakeAHoldBeSaidAgain(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "proj/a.md", "a\n")
	laptop.cycle(t)
	if err := os.Mkdir(filepath.Join(laptop.root, "proj", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if r := laptop.cycle(t); len(notesFor(r, "proj/a.md")) != 1 {
		t.Fatalf("the first hold: notes %v", r.Notes)
	}
	p := laptop.policy()
	p.Deadline, p.scanBy = time.Hour, -time.Second
	if _, err := workspaceCycle(ctx, laptop.Machine, p, nil); err != nil {
		t.Fatal(err)
	}
	if r := laptop.cycle(t); len(notesFor(r, "proj/a.md")) != 0 {
		t.Errorf("after a cut scan the hold is said again: %v", notesFor(r, "proj/a.md"))
	}
}

// The head written first takes the place of the version this machine last
// took before the scan: the old version's rules are out of the union in the
// very cycle a widening head arrives, so a folder made here since the last
// scan, which the old rule kept out when it was made, goes up at once.
func TestAHeadWrittenFirstLetsInNothingTheLastScanNeverSaw(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".rukiignore", "exports/\n")
	laptop.cycle(t)
	pc.cycle(t) // the PC takes the rule
	pc.put(t, "exports/new.csv", "made on the PC under the rule\n")
	laptop.put(t, ".rukiignore", "# none\n")
	laptop.cycle(t)
	first := pc.cycle(t)
	second := pc.cycle(t)
	laptop.cycle(t)
	if _, ok := laptop.files(t)["exports/new.csv"]; ok {
		t.Errorf("what the old rule kept out went up, never let in: the PC published %d then %d, waiting %v then %v",
			first.Published, second.Published, first.Waiting, second.Waiting)
	}
}

// The rules of the version this machine last took are fetched from the
// remote whenever the file here differs: a blob of it the remote damaged
// stops every cycle of this machine for good, its owner's own edit of the
// ignore file included, which never goes up to replace it.
func TestADamagedBlobOfTheIgnoreFileStopsNoCycle(t *testing.T) {
	t.Parallel()
	l, _, remoteRoot := workspacePair(t)
	laptop := markedStation(t, l)
	laptop.put(t, ".rukiignore", "exports/\n")
	laptop.cycle(t)
	s := openSession(t, laptop.Machine)
	v, _ := s.graph.Version(s.state.Local[".rukiignore"])
	s.close()
	plantAt(t, remoteRoot, v.Blob, []byte("damaged"))
	laptop.put(t, ".rukiignore", "exports/\nprivate/\n")
	for i := range 2 {
		if _, err := WorkspaceCycle(ctx, laptop.Machine, laptop.policy()); err != nil {
			t.Errorf("cycle %d: %v", i+1, err)
		}
	}
}

// cancelAfterBlob is a folder remote that cancels a cycle's context once it
// has given the first blob: a cycle stopped right after it took a content.
type cancelAfterBlob struct {
	*remote.Folder
	cancel context.CancelFunc
}

func (c *cancelAfterBlob) GetTo(ctx context.Context, name string, limit int64, sink remote.Sink) (remote.Info, error) {
	info, err := c.Folder.GetTo(ctx, name, limit, sink)
	if strings.HasPrefix(name, "blobs/") {
		c.cancel()
	}
	return info, err
}

func (c *cancelAfterBlob) Get(ctx context.Context, name string, limit int64) ([]byte, error) {
	data, err := c.Folder.Get(ctx, name, limit)
	if strings.HasPrefix(name, "blobs/") {
		c.cancel()
	}
	return data, err
}

// A cycle stopped after the head is written first and before the scan
// leaves the old version's rules nowhere: the next cycle's union is the head
// alone, and its scan has no hold of the last scan to tell the widening by,
// for what was made since. Keeping the old rules for one more cycle in
// memory would not close it; the rules the last saved scan used must be
// kept with it.
func TestAStopAfterTheHeadIsWrittenFirstKeepsTheOldRules(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, ".rukiignore", "exports/\n")
	laptop.cycle(t)
	pc.cycle(t)
	pc.put(t, "exports/new.csv", "made on the PC under the rule\n")
	laptop.put(t, ".rukiignore", "# none\n")
	laptop.cycle(t)
	f, ok := pc.Remote.(*remote.Folder)
	if !ok {
		t.Fatalf("the PC's remote is a %T", pc.Remote)
	}
	stopping, cancel := context.WithCancel(ctx)
	defer cancel()
	m := pc.Machine
	m.Remote = &cancelAfterBlob{Folder: f, cancel: cancel}
	if _, err := WorkspaceCycle(stopping, m, pc.policy()); err == nil {
		t.Fatal("the cycle did not stop")
	}
	if got := pc.files(t)[".rukiignore"]; got != "# none\n" {
		t.Fatalf("the head was not written first: %q", got)
	}
	pc.cycle(t)
	pc.cycle(t)
	laptop.cycle(t)
	if _, ok := laptop.files(t)["exports/new.csv"]; ok {
		t.Error("what the old rule kept out went up, never let in")
	}
}
