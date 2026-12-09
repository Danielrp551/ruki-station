package reconcile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/remote"
)

// sendCycle runs a cycle on w with the sender's caps p sets, letting what an
// earlier cycle held back go if let.
func sendCycle(t *testing.T, w wstation, set func(*WorkspacePolicy), let bool) WorkspaceReport {
	t.Helper()
	p := w.policy()
	set(&p)
	p.LetSend = let
	r, err := WorkspaceCycle(ctx, w.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// unsentSaid returns the note of a cycle that held back past the sender's
// caps, "" for none.
func unsentSaid(r WorkspaceReport) string {
	for _, n := range r.CycleNotes {
		if strings.HasPrefix(n, "this machine's change would send ") {
			return n
		}
	}
	return ""
}

// Past the cap on edits, every edit of the change waits, unsent, said in
// one note, cycle after cycle, while what else changed goes; let through,
// they go, and the other machine gets them.
func TestEditsPastTheCapWaitUnsentUntilLetThrough(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 6)
	laptop.cycle(t)
	pc.cycle(t)
	for i := range 6 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	laptop.put(t, "new.md", "a new file\n")
	caps := func(p *WorkspacePolicy) { p.MaxEdits = 5 }
	for i := range 2 {
		r := sendCycle(t, laptop, caps, false)
		said := unsentSaid(r)
		if len(r.NotSent) != 6 || !strings.Contains(said, "6 edits (5 one change may): 6 files wait, unsent, until let through (docs/...)") {
			t.Fatalf("cycle %d: not sent %v, said %q", i+1, r.NotSent, said)
		}
		if len(r.Frozen) != 0 {
			t.Errorf("cycle %d: what waits is said one by one too: %v", i+1, r.Frozen)
		}
	}
	pc.cycle(t)
	if files := pc.files(t); files["new.md"] != "a new file\n" || files["docs/f000.md"] == "edited\n" {
		t.Errorf("the PC holds %v", files)
	}
	st, err := Inspect(laptop.Identity, laptop.State)
	if err != nil || len(st.NotSent) != 6 {
		t.Errorf("status lists %v unsent: %v", st.NotSent, err)
	}
	if r := sendCycle(t, laptop, caps, true); len(r.NotSent) != 0 || r.Published != 6 {
		t.Errorf("let through: %+v", r)
	}
	pc.cycle(t)
	same(t, laptop, pc)
}

// A let goes by what was said, file by file: a file changed again since
// waits as anything new is judged, and what was said goes though more was
// changed since (an approval is never undone by the next edit).
func TestALetGoesByWhatWasSaid(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 6)
	laptop.cycle(t)
	pc.cycle(t)
	caps := func(p *WorkspacePolicy) { p.MaxEdits = 2 }
	for i := range 3 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	if r := sendCycle(t, laptop, caps, false); len(r.NotSent) != 3 {
		t.Fatalf("held back %v", r.NotSent)
	}
	// f000 changed again, and three more edited: four new edits, past two.
	for i := range 4 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", []int{0, 3, 4, 5}[i]), "edited again\n")
	}
	r := sendCycle(t, laptop, caps, true)
	if !slices.Equal(r.NotSent, []string{"docs/f000.md", "docs/f003.md", "docs/f004.md", "docs/f005.md"}) {
		t.Errorf("not sent %v, want the file changed since and the new edits", r.NotSent)
	}
	pc.cycle(t)
	if files := pc.files(t); files["docs/f001.md"] != "edited\n" || files["docs/f002.md"] != "edited\n" || files["docs/f000.md"] == "edited again\n" {
		t.Errorf("the PC holds %v", files)
	}
}

// What a change admitted goes on while it is not yet published, and counts
// in the change: here a remote refusing every blob keeps four admitted edits
// from going; the next cycle sends them, never held, and holds two new
// ones, past the cap with them.
func TestWhatAChangeAdmittedGoesOnAndCounts(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 6)
	laptop.cycle(t)
	pc.cycle(t)
	caps := func(p *WorkspacePolicy) { p.MaxEdits = 5 }
	for i := range 4 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	f, ok := laptop.Remote.(*remote.Folder)
	if !ok {
		t.Fatalf("the remote is a %T", laptop.Remote)
	}
	refusing := laptop
	refusing.Remote = &refusingBlobs{f}
	if r := sendCycle(t, refusing, caps, false); r.Published != 0 || len(r.NotSent) != 0 {
		t.Fatalf("with no blob stored: %+v", r)
	}
	for i := 4; i < 6; i++ {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	if r := sendCycle(t, laptop, caps, false); !slices.Equal(r.NotSent, []string{"docs/f004.md", "docs/f005.md"}) || r.Published != 4 {
		t.Errorf("the admitted four and two new: %+v", r)
	}
}

// While anything waits, the change's deletions wait with it: a refactor's
// edits and the files they replace go together.
func TestDeletionsWaitWithAHeldChange(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "docs", 5)
	laptop.cycle(t)
	pc.cycle(t)
	for i := range 3 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	laptop.remove(t, "docs/f004.md")
	r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.MaxEdits = 2 }, false)
	if !slices.Contains(r.NotSent, "docs/f004.md") || len(r.NotSent) != 4 {
		t.Errorf("not sent %v", r.NotSent)
	}
	pc.cycle(t)
	if _, ok := pc.files(t)["docs/f004.md"]; !ok {
		t.Error("the deletion went while the edits waited")
	}
}

// Files put back as an older version had them, content and time (a backup
// restored), are capped on their own, tighter than edits.
func TestFilesPutBackTimeAndAllWait(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := range 3 {
		path := fmt.Sprintf("f%d.md", i)
		laptop.put(t, path, "as it was\n")
		if err := os.Chtimes(filepath.Join(laptop.root, path), time.Time{}, old); err != nil {
			t.Fatal(err)
		}
	}
	laptop.cycle(t)
	for i := range 3 {
		laptop.put(t, fmt.Sprintf("f%d.md", i), "changed since\n")
	}
	laptop.cycle(t)
	// The backup's files come back, content and time.
	for i := range 3 {
		path := fmt.Sprintf("f%d.md", i)
		laptop.put(t, path, "as it was\n")
		if err := os.Chtimes(filepath.Join(laptop.root, path), time.Time{}, old.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.MaxRestored = 2 }, false)
	if len(r.NotSent) != 3 || !strings.Contains(unsentSaid(r), "3 files put back as an older version was, time and all (2)") {
		t.Errorf("not sent %v, said %q", r.NotSent, unsentSaid(r))
	}
	// Put back by a person, who writes the time they write, it is an edit.
	for i := range 3 {
		laptop.put(t, fmt.Sprintf("f%d.md", i), "as it was\n")
	}
	if r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.MaxRestored = 2 }, false); len(r.NotSent) != 0 {
		t.Errorf("edits of the time they were made: not sent %v", r.NotSent)
	}
}

// Past the cap on new bytes, every version of a new content waits; one of a
// content the group holds already (a copy) costs nothing, and goes.
func TestNewBytesPastTheCapWait(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "kept.md", "a content the group holds\n")
	laptop.cycle(t)
	laptop.put(t, "a.bin", strings.Repeat("a", 600))
	laptop.put(t, "b.bin", strings.Repeat("b", 600))
	laptop.put(t, "copy.md", "a content the group holds\n")
	r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.MaxNewBytes = 1000 }, false)
	if !slices.Equal(r.NotSent, []string{"a.bin", "b.bin"}) || !strings.Contains(unsentSaid(r), "1.2 KiB of new contents (1000 bytes)") {
		t.Errorf("not sent %v, said %q", r.NotSent, unsentSaid(r))
	}
}

// New files and deletions past their caps wait; a folder renamed is neither
// (its files' arrivals bring nothing new, its deletions go with them).
func TestNewFilesAndDeletionsPastTheirCapsWait(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	putMany(t, laptop, "old", 3)
	putMany(t, laptop, "gone", 3)
	laptop.put(t, "stays.md", "stays\n")
	laptop.cycle(t)
	// New files of their own contents: putMany's all hold one, which a
	// deletion of another would pair with as a rename.
	for i := range 3 {
		laptop.put(t, fmt.Sprintf("fresh/f%03d.md", i), fmt.Sprintf("fresh %d", i))
	}
	caps := func(p *WorkspacePolicy) { p.MaxNewFiles, p.MaxDeleted = 2, 2 }
	r := sendCycle(t, laptop, caps, false)
	if len(r.NotSent) != 3 || !strings.Contains(unsentSaid(r), "3 new files (2)") {
		t.Errorf("new files: not sent %v, said %q", r.NotSent, unsentSaid(r))
	}
	for i := range 3 {
		laptop.remove(t, fmt.Sprintf("gone/f%03d.md", i))
	}
	r = sendCycle(t, laptop, func(p *WorkspacePolicy) { p.MaxNewFiles, p.MaxDeleted = 10, 2 }, false)
	if !strings.Contains(unsentSaid(r), "3 deletions (2)") || slices.Contains(r.NotSent, "fresh/f000.md") {
		t.Errorf("deletions: not sent %v, said %q", r.NotSent, unsentSaid(r))
	}
	for i := range 3 {
		laptop.put(t, fmt.Sprintf("gone/f%03d.md", i), fmt.Sprintf("f%03d\n", i))
	}
	laptop.cycle(t)
	if err := os.Rename(filepath.Join(laptop.root, "old"), filepath.Join(laptop.root, "moved")); err != nil {
		t.Fatal(err)
	}
	if r := sendCycle(t, laptop, caps, false); len(r.NotSent) != 0 || r.Published != 6 {
		t.Errorf("a folder renamed: %+v", r)
	}
	// Moved back, to paths that hold no file now: no edits either.
	if err := os.Rename(filepath.Join(laptop.root, "moved"), filepath.Join(laptop.root, "old")); err != nil {
		t.Fatal(err)
	}
	if r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.MaxEdits = 2 }, false); len(r.NotSent) != 0 || r.Published != 6 {
		t.Errorf("a folder moved back: %+v", r)
	}
}

// The budget of a day counts what earlier cycles sent: past it, more waits.
func TestTheDayBudgetCountsEarlierCycles(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	caps := func(p *WorkspacePolicy) { p.DayVersions = 5 }
	putMany(t, laptop, "a", 3)
	if r := sendCycle(t, laptop, caps, false); len(r.NotSent) != 0 {
		t.Fatalf("the first three: %v", r.NotSent)
	}
	putMany(t, laptop, "b", 3)
	r := sendCycle(t, laptop, caps, false)
	if len(r.NotSent) != 3 || !strings.Contains(unsentSaid(r), "6 versions in a day (5)") {
		t.Errorf("three more: not sent %v, said %q", r.NotSent, unsentSaid(r))
	}
}

// What the sender's caps admitted and held is kept by the store, read back,
// written anew by a compaction, and let go of entry by entry.
func TestTheSendersSetsAreKept(t *testing.T) {
	t.Parallel()
	dir, s, _ := newTestStore(t)
	going := map[string]sendEntry{"a.md": {Content: "ca", Size: 1}, "gone.md": {}}
	said := map[string]sendEntry{"b.md": {Content: "cb", Size: 2}}
	if err := s.keepSend(going, said); err != nil {
		t.Fatal(err)
	}
	if err := s.keepSend(map[string]sendEntry{"a.md": {Content: "ca2", Size: 3}, "gone.md": {}}, said); err != nil {
		t.Fatal(err)
	}
	if err := s.commit(); err != nil {
		t.Fatal(err)
	}
	want := map[string]sendEntry{"a.md": {Content: "ca2", Size: 3}, "gone.md": {}}
	s.close()
	read, _ := openTestStore(t, dir)
	if !mapsEq(read.going, want) || !mapsEq(read.said, said) {
		t.Errorf("read back: going %v, said %v", read.going, read.said)
	}
	if err := read.compact(); err != nil {
		t.Fatal(err)
	}
	if err := read.keepSend(want, nil); err != nil {
		t.Fatal(err)
	}
	if err := read.commit(); err != nil {
		t.Fatal(err)
	}
	read.close()
	again, _ := openTestStore(t, dir)
	if !mapsEq(again.going, want) || len(again.said) != 0 {
		t.Errorf("after a compaction and a let: going %v, said %v", again.going, again.said)
	}
}

// mapsEq tells whether a and b hold the same entries.
func mapsEq(a, b map[string]sendEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// As many edits as one change may go.
func TestAsManyEditsAsAChangeMayGo(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	putMany(t, laptop, "docs", 3)
	laptop.cycle(t)
	for i := range 3 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	if r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.MaxEdits = 3 }, false); len(r.NotSent) != 0 {
		t.Errorf("three edits where three may go: not sent %v", r.NotSent)
	}
}

// A file moved over a file the group keeps writes over it: an edit.
func TestAMoveOverAFileTheGroupKeepsIsAnEdit(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 2 {
		laptop.put(t, fmt.Sprintf("kept%d.md", i), fmt.Sprintf("kept %d\n", i))
		laptop.put(t, fmt.Sprintf("other%d.md", i), fmt.Sprintf("other %d\n", i))
	}
	laptop.cycle(t)
	for i := range 2 {
		if err := os.Rename(filepath.Join(laptop.root, fmt.Sprintf("other%d.md", i)), filepath.Join(laptop.root, fmt.Sprintf("kept%d.md", i))); err != nil {
			t.Fatal(err)
		}
	}
	r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.MaxEdits = 1 }, false)
	if len(r.NotSent) != 4 || !strings.Contains(unsentSaid(r), "2 edits (1 one change may)") {
		t.Errorf("two moves over kept files: not sent %v, said %q", r.NotSent, unsentSaid(r))
	}
}

// A change published in batches and stopped between them is one change:
// the next cycle sends what it admitted, its deletion too, though new edits
// past the cap with what it published wait.
func TestAChangeStoppedBetweenItsBatchesCountsWhatItPublished(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	putMany(t, laptop, "docs", 7)
	laptop.cycle(t)
	for i := range 3 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	laptop.remove(t, "docs/f006.md")
	p := laptop.policy()
	p.MaxEdits, p.versions = 5, 2
	_, err := workspaceCycle(ctx, laptop.Machine, p, func(step string) error {
		if step == "record" {
			return errCrash
		}
		return nil
	})
	if !errors.Is(err, errCrash) {
		t.Fatalf("the cycle stopped after its first batch: %v", err)
	}
	for i := 3; i < 6; i++ {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	r, err := WorkspaceCycle(ctx, laptop.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.NotSent, []string{"docs/f003.md", "docs/f004.md", "docs/f005.md"}) || r.Published != 2 {
		t.Errorf("the rest of the change and three new edits: %+v", r)
	}
}

// What a change admitted, at paths a cut scan could not read, stays
// admitted: the next cycle that reads them sends them.
func TestWhatWasAdmittedStaysThroughACutScan(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	putMany(t, laptop, "docs", 6)
	laptop.cycle(t)
	caps := func(p *WorkspacePolicy) { p.MaxEdits = 5 }
	for i := range 4 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	f, ok := laptop.Remote.(*remote.Folder)
	if !ok {
		t.Fatalf("the remote is a %T", laptop.Remote)
	}
	refusing := laptop
	refusing.Remote = &refusingBlobs{f}
	if r := sendCycle(t, refusing, caps, false); r.Published != 0 {
		t.Fatalf("with no blob stored: %+v", r)
	}
	cut := laptop.policy()
	caps(&cut)
	cut.Deadline, cut.scanBy = time.Hour, -time.Second
	if _, err := WorkspaceCycle(ctx, laptop.Machine, cut); err != nil {
		t.Fatal(err)
	}
	for i := 4; i < 6; i++ {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	if r := sendCycle(t, laptop, caps, false); r.Published != 4 || len(r.NotSent) != 2 {
		t.Errorf("the four admitted and two new: %+v", r)
	}
}

// One new content sent at two paths in one batch is charged once.
func TestAContentSentTwiceIsChargedOnce(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	caps := func(p *WorkspacePolicy) { p.DayNewBytes = 1000 }
	laptop.put(t, "a.bin", strings.Repeat("x", 600))
	laptop.put(t, "b.bin", strings.Repeat("x", 600))
	if r := sendCycle(t, laptop, caps, false); len(r.NotSent) != 0 {
		t.Fatalf("one content of 600 bytes at two paths: not sent %v", r.NotSent)
	}
	laptop.put(t, "c.bin", strings.Repeat("y", 300))
	if r := sendCycle(t, laptop, caps, false); len(r.NotSent) != 0 {
		t.Errorf("900 bytes in a day of 1000: not sent %v", r.NotSent)
	}
}

// Deleting conflict copies is how a person resolves them: the sender's cap
// on deletions does not count them, as the receivers' do not (step 10).
func TestDeletingConflictCopiesIsNotCountedBySendersCaps(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for i := range 2 {
		laptop.put(t, fmt.Sprintf("f%d.md", i), "base\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	for i := range 2 {
		laptop.put(t, fmt.Sprintf("f%d.md", i), fmt.Sprintf("the laptop's %d\n", i))
		pc.put(t, fmt.Sprintf("f%d.md", i), fmt.Sprintf("the PC's %d\n", i))
	}
	laptop.cycle(t)
	r := pc.cycle(t)
	if len(r.Copies) != 2 {
		t.Fatalf("the PC made copies %v", r.Copies)
	}
	for _, c := range r.Copies {
		pc.remove(t, c)
	}
	if r := sendCycle(t, pc, func(p *WorkspacePolicy) { p.MaxDeleted = 1 }, false); len(r.NotSent) != 0 {
		t.Errorf("two copies deleted: not sent %v", r.NotSent)
	}
}

// The day's budget forgets what was sent more than a day ago, and a time
// ahead of the clock (the clock set back).
func TestTheDayBudgetForgetsWhatIsNotOfTheDay(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.cycle(t)
	s, err := open(laptop.Machine)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.state.SendDay = []sendDay{
		{At: now.Add(-25 * time.Hour).UnixNano(), Versions: 100},
		{At: now.Add(2 * time.Hour).UnixNano(), Versions: 100},
	}
	err = s.save()
	s.close()
	if err != nil {
		t.Fatal(err)
	}
	putMany(t, laptop, "docs", 3)
	if r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.DayVersions = 5 }, false); len(r.NotSent) != 0 {
		t.Errorf("three versions in a day whose budget is five: not sent %v, said %q", r.NotSent, unsentSaid(r))
	}
}

// What was admitted and published is let go: the same content at the same
// path later, after another machine's version was written there, is judged
// anew, not taken for what was admitted then.
func TestWhatWasPublishedIsNoLongerAdmitted(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "base\n")
	laptop.put(t, "b.md", "base\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, "a.md", "the laptop's\n")
	laptop.cycle(t)
	pc.cycle(t)
	pc.put(t, "a.md", "the PC's\n")
	pc.cycle(t)
	laptop.cycle(t) // the PC's written here
	// The laptop puts its own back, and edits another: two edits, past one.
	laptop.put(t, "a.md", "the laptop's\n")
	laptop.put(t, "b.md", "edited\n")
	if r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.MaxEdits = 1 }, false); len(r.NotSent) != 2 {
		t.Errorf("two edits past one: not sent %v", r.NotSent)
	}
}
