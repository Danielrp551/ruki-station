package reconcile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/remote"
)

// Tests of the independent review of sub-step 11a (the sender's caps), taken
// in: each showed a defect, fixed since, and its comment says it as it was.

// downBlobs is a folder remote that stores no blob, as when the network
// goes down while a cycle uploads: an error that stops the cycle, not one
// path.
type downBlobs struct {
	*remote.Folder
}

func (r *downBlobs) PutFile(ctx context.Context, name string, body io.ReaderAt, size int64, sum [32]byte) error {
	if strings.HasPrefix(name, "blobs/") {
		return errors.New("the network is down")
	}
	return r.Folder.PutFile(ctx, name, body, size, sum)
}

func (r *downBlobs) Put(ctx context.Context, name string, data []byte) error {
	if strings.HasPrefix(name, "blobs/") {
		return errors.New("the network is down")
	}
	return r.Folder.Put(ctx, name, data)
}

// Defect (data removed from the disk): a file a machine's first
// synchronization makes again where the group deleted it, its time kept (a
// backup restored, the case TestAStaleFileTheGroupDeletedIsMadeAgainWhatever-
// ItsTime settled), is removed from that machine while the sender's caps
// hold it. local() makes such a file again only while state.Settling
// (wcycle.go:769, "again"); sendCaps holds it (a restored file), and
// local() clears Settling all the same (wcycle.go:875) though nothing of
// the first synchronization was taken in. The next cycle, no longer
// settling, placed() takes the file for the deleted version it was (its
// content, size and time, wcycle.go:775), and write() removes it, the head
// being the deletion. A let does not save it either: nothing is made of it
// for the let to match. What should happen: a file the caps hold stays as
// it is until let through, and is then made again, as the first
// synchronization would have made it.
func TestAFileMadeAgainByAFirstSyncIsNotRemovedWhileHeld(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "keep.md", "kept\n")
	names := []string{"a.md", "b.md"}
	for _, p := range names {
		laptop.put(t, p, "deleted since: "+p+"\n")
	}
	laptop.cycle(t)
	times := map[string]time.Time{}
	for _, p := range names {
		info, err := os.Stat(filepath.Join(laptop.root, p))
		if err != nil {
			t.Fatal(err)
		}
		times[p] = info.ModTime()
		laptop.remove(t, p)
	}
	laptop.cycle(t)
	// The PC's first synchronization, onto a backup of the root taken
	// before the deletions, times kept.
	pc.put(t, "keep.md", "kept\n")
	for _, p := range names {
		pc.put(t, p, "deleted since: "+p+"\n")
		if err := os.Chtimes(filepath.Join(pc.root, p), time.Time{}, times[p]); err != nil {
			t.Fatal(err)
		}
	}
	caps := func(p *WorkspacePolicy) { p.MaxRestored = 1 }
	if r := sendCycle(t, pc, caps, false); !slices.Equal(r.NotSent, names) {
		t.Fatalf("the first synchronization held %v, said %q", r.NotSent, unsentSaid(r))
	}
	r := sendCycle(t, pc, caps, false)
	files := pc.files(t)
	for _, p := range names {
		if _, ok := files[p]; !ok {
			t.Errorf("%s, held by the caps, was removed from the PC (removed %v, not sent %v)", p, r.Removed, r.NotSent)
		}
	}
}

// Defect (a cap passed unasked): what a cycle admits is kept as admitted
// (Going, appended to the store at once by keepSend, wsend.go:255), but
// what it used of the caps (state.SendUsed, SendDay) is kept only in the
// state's head, flushed with the first record published (wlogs.go:195):
// guarded() (wcaps.go:233) does not include them, so nothing saves them
// before the blobs are stored. A cycle stopped before its first record (the
// network down while it uploads, a crash) leaves the admitted versions in
// Going and their count nowhere; the next cycle, of the same change, skips
// them as admitted (wsend.go:151) and judges what is new against the whole
// cap. Here a cap of 5 edits sends one change of 8. Design 3 (and R2):
// "saved with what the guards decided, before anything is stored". What
// should happen: the four edits admitted before count, and the four new
// ones wait.
func TestEditsAdmittedBeforeAFailedUploadAreCounted(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	putMany(t, laptop, "docs", 8)
	laptop.cycle(t)
	caps := func(p *WorkspacePolicy) { p.MaxEdits = 5 }
	for i := range 4 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), fmt.Sprintf("edited %d\n", i))
	}
	f, ok := laptop.Remote.(*remote.Folder)
	if !ok {
		t.Fatalf("the remote is a %T", laptop.Remote)
	}
	down := laptop
	down.Remote = &downBlobs{f}
	p := down.policy()
	caps(&p)
	if _, err := WorkspaceCycle(ctx, down.Machine, p); err == nil {
		t.Fatal("a cycle whose blobs cannot be stored succeeded")
	}
	for i := 4; i < 8; i++ {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), fmt.Sprintf("edited %d\n", i))
	}
	if r := sendCycle(t, laptop, caps, false); r.Published > 5 {
		t.Errorf("a cap of 5 edits sent one change of %d edits (not sent %v)", r.Published, r.NotSent)
	}
}

// Defect (a cap passed unasked; every receiver trips): versions admitted to
// a change whose number was then taken without them (here every blob
// refused, as a file another program holds or a name taken is; the change
// number is spent all the same, wcycle.go:990 and :1045) go on in Going to
// the next change, uncounted there: SendUsed starts from zero for the new
// number (wsend.go:114) and Going is skipped (wsend.go:151). The new change
// carries them and as many again as the cap allows. Here a cap of 5 edits
// sends one change of 6, and the PC, whose receiver's cap is also 5, holds
// the whole change: the harm of the design review's finding 2 (the change
// totals past the cap the receivers then trip), which R2 was for. The
// change's own test, TestWhatAChangeAdmittedIsNotCountedAgain, asserts this
// very outcome (Published 6 under MaxEdits 5). What should happen: what a
// change publishes counts against that change's caps, whenever it was
// admitted; here the two new edits wait.
func TestAChangeCarryingVersionsAdmittedEarlierStaysWithinTheCap(t *testing.T) {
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
	if r := sendCycle(t, refusing, caps, false); r.Published != 0 {
		t.Fatalf("with no blob stored: %+v", r)
	}
	for i := 4; i < 6; i++ {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	r := sendCycle(t, laptop, caps, false)
	p := pc.policy()
	p.MaxOverwritten = 5
	rp, err := WorkspaceCycle(ctx, pc.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	if r.Published > 5 {
		t.Errorf("a cap of 5 edits sent one change of %d edits; the PC, with a cap of 5, holds %v: %q", r.Published, rp.Capped, rp.Notes)
	}
}

// Defect (counts wrongly): undoing a move of a folder (Explorer's Ctrl+Z, a
// git mv back) is taken for files restored from a backup. A move keeps each
// file's time, so the files arriving back hold the content and the time of
// their path's older versions: restoredVersion (wsend.go:284) counts each
// as restored, and as an edit (the path held a content). R4 counts a
// restored file as a backup or another machine's root bringing it back, on
// the premise that "a person's undo ... write[s] the time they write",
// which a move's undo does not. With the defaults, a folder of 51 files
// moved and moved back waits (MaxRestored 50), and one of 501 is past
// MaxEdits too, while moving it the first time goes. What should happen: a
// move back goes as the move did (a rename's arrival whose content is the
// one its paired deletion held is no backup).
func TestAFolderMovedBackIsNotTakenForFilesRestored(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 3 {
		laptop.put(t, fmt.Sprintf("a/f%d.md", i), fmt.Sprintf("file %d\n", i))
	}
	laptop.cycle(t)
	if err := os.Rename(filepath.Join(laptop.root, "a"), filepath.Join(laptop.root, "b")); err != nil {
		t.Fatal(err)
	}
	caps := func(p *WorkspacePolicy) { p.MaxRestored = 2 }
	if r := sendCycle(t, laptop, caps, false); len(r.NotSent) != 0 || r.Published != 6 {
		t.Fatalf("the move: %+v", r)
	}
	if err := os.Rename(filepath.Join(laptop.root, "b"), filepath.Join(laptop.root, "a")); err != nil {
		t.Fatal(err)
	}
	if r := sendCycle(t, laptop, caps, false); len(r.NotSent) != 0 {
		t.Errorf("the move undone waits: not sent %v, said %q", r.NotSent, unsentSaid(r))
	}
}

// Defect (counts wrongly): a new content's bytes are counted once, for the
// first group that holds it (wsend.go:175), whether that group goes or
// waits. When it waits and another group holding the same content goes (a
// copy as a new file), the content is uploaded and counted nowhere: neither
// in the change's used bytes nor in the day's (SendDay), and the next cycle
// finds it known. Here a day budget of 1,000 bytes lets 1,200 go. What
// should happen: a content's bytes count with a group that sends it; z2.md,
// past the day's budget, waits.
func TestNewBytesCountWithTheVersionThatSendsThem(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a1.md", "one\n")
	laptop.put(t, "a2.md", "two\n")
	laptop.put(t, "kept.md", "known\n")
	laptop.cycle(t)
	x := strings.Repeat("x", 600)
	laptop.put(t, "a1.md", x)         // an edit to a new content
	laptop.put(t, "a2.md", "known\n") // an edit to one the group holds
	laptop.put(t, "z1.md", x)         // a new file of the new content
	caps := func(p *WorkspacePolicy) { p.MaxEdits, p.DayNewBytes = 1, 1000 }
	if r := sendCycle(t, laptop, caps, false); !slices.Equal(r.NotSent, []string{"a1.md", "a2.md"}) || r.Published != 1 {
		t.Fatalf("the edits wait and the new file goes: %+v", r)
	}
	laptop.put(t, "z2.md", strings.Repeat("y", 600))
	if r := sendCycle(t, laptop, caps, false); !slices.Contains(r.NotSent, "z2.md") {
		t.Errorf("1,200 bytes of new contents went in a day whose budget is 1,000: not sent %v, published %d", r.NotSent, r.Published)
	}
}

// Defect (a let lost, status wrong): Said is replaced by every cycle with
// what that cycle held (wsend.go:213, 255), and a cycle whose scan was cut
// holds nothing it did not read: the held files, Unknown, are frozen before
// the caps (wcycle.go:745) and dropped from Said, though Going keeps what
// it admitted for such paths (wsend.go:138). Status then says nothing waits
// unsent while six edits wait, and a let given after that cycle lets
// nothing: the edits, unchanged since they were said, are held again and
// must be said and let once more. What should happen: as Going does, Said
// keeps what it held at paths frozen this cycle; status lists the six, and
// the let sends them.
func TestACutScanKeepsWhatWasSaid(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	putMany(t, laptop, "docs", 6)
	laptop.cycle(t)
	for i := range 6 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "edited\n")
	}
	caps := func(p *WorkspacePolicy) { p.MaxEdits = 5 }
	if r := sendCycle(t, laptop, caps, false); len(r.NotSent) != 6 {
		t.Fatalf("held %v", r.NotSent)
	}
	p := laptop.policy()
	caps(&p)
	p.Deadline, p.scanBy = time.Hour, -time.Second
	if r, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil || !r.Cut {
		t.Fatalf("a cycle whose scan was cut: %+v, %v", r, err)
	}
	st, err := Inspect(laptop.Identity, laptop.State)
	if err != nil {
		t.Fatal(err)
	}
	r := sendCycle(t, laptop, caps, true)
	if len(st.NotSent) != 6 || r.Published != 6 {
		t.Errorf("after a cut scan status lists %v unsent, and a let publishes %d (not sent %v)", st.NotSent, r.Published, r.NotSent)
	}
}

// Defect (the code does not do what the design says): R3 and R5 set the
// 24-hour budget of new versions at 5,000 ("from the month", 20 finding 3);
// DefaultDayVersions is 10,000 (wsend.go:30), with nothing said of why. A
// scan cut each cycle slices a rewrite across cycles under every per-change
// cap, and this budget is what bounds it (R3): twice as much goes before
// anything is held. What should happen: 5,000, or the design changed and
// the reason said.
//
// Taken in with the design changed, the reason said (19, "11a after its
// code review"): a folder renamed is two versions a file, and a rename
// sends nothing new, so 5,000 held a folder of 2,500 files renamed; the
// budget is 10,000, the per-change caps bound what is new.
func TestTheDayBudgetOfVersionsIsTheDesigns(t *testing.T) {
	t.Parallel()
	if DefaultDayVersions != 10000 {
		t.Errorf("the default budget of versions a day is %d, the design's 10,000", DefaultDayVersions)
	}
}

// Defect (the note does not say what R5 says it says): "MaxNewBytes trips
// for a machine back after about two weeks offline: said in the note". The
// note (wsend.go:252) says the bytes against the cap and nothing of that,
// so a machine back from a trip is told only that its change is too large.
// What should happen: past the cap on new bytes, the note says a machine
// back after time away trips it.
func TestTheNoteSaysAMachineBackFromAwayTripsTheBytes(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a.bin", strings.Repeat("a", 600))
	laptop.put(t, "b.bin", strings.Repeat("b", 600))
	r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.MaxNewBytes = 1000 }, false)
	said := unsentSaid(r)
	if said == "" {
		t.Fatalf("nothing held: %+v", r)
	}
	if !strings.Contains(said, "offline") && !strings.Contains(said, "away") {
		t.Errorf("the note says nothing of a machine back after time away: %q", said)
	}
}
