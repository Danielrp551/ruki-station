package reconcile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// The tests of the independent review of the workspace cycle (step 7f,
// part 3), each failing against the cycle as it was reviewed, taken in. Each
// comment says the defect it was written for, fixed since.

// reviewedStations is workspaceStations, with the remote's folder.
func reviewedStations(t *testing.T) (laptop, pc wstation, remoteRoot string) {
	t.Helper()
	l, p, root := workspacePair(t)
	return markedStation(t, l), markedStation(t, p), root
}

// foldsCase tells whether the temp folders' file system takes names that
// differ in case alone for one file (Windows, macOS).
func foldsCase(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "case-probe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(dir, "CASE-PROBE"))
	return err == nil
}

func (w wstation) rename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(filepath.Join(w.root, filepath.FromSlash(from)), filepath.Join(w.root, filepath.FromSlash(to))); err != nil {
		t.Fatal(err)
	}
}

// deletionsOf counts the deletions of path in m's change records.
func deletionsOf(t *testing.T, m Machine, path string) int {
	t.Helper()
	n := 0
	for _, rec := range changeRecords(t, m) {
		for _, v := range rec {
			if v.Path == path && v.Content == "" {
				n++
			}
		}
	}
	return n
}

// Where case is folded (Windows, macOS), renaming a file or a folder by case
// alone, as Explorer does, leaves the old name Unknown in the scan (its Lstat
// finds the file), the cycle keeps the old name's cache entry because it is
// "within unknown" (wcycle.go:340-344), and the next scan finds it Unknown
// again: the paths are frozen for good, and the other machine's edits never
// arrive. Design 09 D: a case-only rename changes nothing elsewhere; a write
// uses the case on disk.
func TestACaseOnlyRenameLeavesNothingFrozen(t *testing.T) {
	if !foldsCase(t) {
		t.Skip("a file system that tells case apart: see the next test")
	}
	t.Parallel()
	laptop, pc, _ := reviewedStations(t)
	laptop.put(t, "doc.md", "one\n")
	laptop.put(t, "Notes/a.md", "a\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.rename(t, "doc.md", "Doc.md")
	laptop.rename(t, "Notes", "notes")
	for range 2 {
		laptop.cycle(t)
	}
	pc.put(t, "doc.md", "two, from the PC\n")
	pc.put(t, "Notes/a.md", "a, from the PC\n")
	pc.cycle(t)
	laptop.cycle(t)
	r := laptop.cycle(t)
	got := laptop.files(t)
	if got["Doc.md"] != "two, from the PC\n" || got["notes/a.md"] != "a, from the PC\n" {
		t.Errorf("the PC's edits never reached the laptop after a case-only rename there: %q", got)
	}
	if len(r.Frozen) != 0 {
		t.Errorf("still left as they are, cycles later: %q", r.Notes)
	}
}

// Where case is told apart (Linux), the same rename makes the scan say the
// old name Gone, the cycle maps the new name onto the old path (name(), by
// fold), and publishes a deletion of a file that is on disk: the other
// machine removes its copy.
func TestACaseOnlyRenamePublishesNoDeletionWhereCaseCounts(t *testing.T) {
	if foldsCase(t) {
		t.Skip("a file system that folds case: see the test before")
	}
	t.Parallel()
	laptop, pc, _ := reviewedStations(t)
	laptop.put(t, "doc.md", "one\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.rename(t, "doc.md", "Doc.md")
	laptop.cycle(t)
	if n := deletionsOf(t, laptop.Machine, "doc.md"); n != 0 {
		t.Errorf("a case-only rename published %d deletion(s) of doc.md, whose file is on disk", n)
	}
	pc.cycle(t)
	if got, ok := pc.files(t)["doc.md"]; !ok || got != "one\n" {
		t.Errorf("the PC's copy became %q (there: %v)", got, ok)
	}
}

// A file the owner makes on a machine whose Local does not have its path yet
// (it has not run since another machine made and deleted that path), with
// the content the path first had: local() makes a version with no parents,
// whose id is the old first version's (the id is path, content, parents), so
// adopt()'s own rule "with nothing at the path, only a head is adopted" is
// bypassed; the old version is published again, Local is set to it, and the
// write step "fast-forwards" to the deletion: the file just made is removed
// by the cycle that published it, and the other machine never gets it.
func TestAFileMadeAgainOnAPathDeletedTravels(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := reviewedStations(t)
	laptop.put(t, "pkg/init.py", "package pkg\n")
	laptop.put(t, "stays.md", "stays\n") // not every file goes: that waits (wguards.go)
	laptop.cycle(t)
	laptop.remove(t, "pkg/init.py")
	laptop.cycle(t)
	// The PC has not run since; its owner makes the file now.
	pc.put(t, "pkg/init.py", "package pkg\n")
	r := pc.cycle(t)
	if _, ok := pc.files(t)["pkg/init.py"]; !ok {
		t.Errorf("the file the owner just made on the PC was removed by its cycle: removed %q, published %d", r.Removed, r.Published)
	}
	laptop.cycle(t)
	if _, ok := laptop.files(t)["pkg/init.py"]; !ok {
		t.Error("the file made on the PC never reached the laptop")
	}
}

// The same cause with another content: the version made has no parent
// though the path's one head is a deletion, so the path has two heads and is
// frozen on both machines until a merge (step 10); the file never travels.
// A machine whose Local had recorded the deletion (any cycle after reading
// it) would have made a child of it, and the file would have travelled.
func TestAFileMadeOnAPathDeletedElsewhereTravels(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := reviewedStations(t)
	laptop.put(t, "old.md", "old\n")
	laptop.put(t, "stays.md", "stays\n") // not every file goes: that waits (wguards.go)
	laptop.cycle(t)
	laptop.remove(t, "old.md")
	laptop.cycle(t)
	pc.put(t, "old.md", "new, made on the PC\n")
	pc.cycle(t)
	r := laptop.cycle(t)
	if got := laptop.files(t)["old.md"]; got != "new, made on the PC\n" {
		t.Errorf("the laptop holds %q; frozen: %q", got, r.Notes)
	}
}

// A removal the cycle made, killed before its journal line (between
// Writer.Remove and wrote): the disk is as after it, Local and the cache as
// before. The next cycle sees the path Gone and publishes a deletion with
// Local as its parent, instead of adopting the deletion head that descends
// from Local (design 11, item 4 adopts contents only). When that head is not
// a child of Local (the other machine edited, then deleted), the path gets
// two deletion heads and is frozen on both machines; a file made there later
// never travels. (Simulated by removing the file on the PC: the same state.)
func TestARemovalStoppedBeforeItIsKeptIsAdopted(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := reviewedStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.put(t, "stays.md", "stays\n") // not every file goes: that waits (wguards.go)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, "a.md", "two\n")
	laptop.cycle(t)
	laptop.remove(t, "a.md")
	laptop.cycle(t)
	pc.remove(t, "a.md") // what the PC's killed removal left
	for range 2 {
		pc.cycle(t)
		laptop.cycle(t)
	}
	laptop.put(t, "a.md", "three\n")
	laptop.cycle(t)
	r := pc.cycle(t)
	if got := pc.files(t)["a.md"]; got != "three\n" {
		t.Errorf("the PC holds %q; frozen: %q", got, r.Notes)
	}
}

// lostAnswer is a remote whose answer to the first put of one of its own
// log's records is lost after the record is stored, as a connection that
// drops then: the record is there, the cycle stops.
type lostAnswer struct {
	remote.Remote
	prefix string
	lost   bool
}

func (l *lostAnswer) Put(ctx context.Context, name string, data []byte) error {
	err := l.Remote.Put(ctx, name, data)
	if err == nil && !l.lost && strings.HasPrefix(name, l.prefix) {
		l.lost = true
		return errors.New("the connection dropped after the put")
	}
	return err
}

// A record stored whose answer is lost (or a kill between the record and
// the store's flush): the next cycle reads its own record back, but Local
// still has the old version, and a deletion is never adopted: the same
// deletion is published a second time.
func TestADeletionIsPublishedOnceAfterALostAnswer(t *testing.T) {
	t.Parallel()
	laptop, _, _ := reviewedStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.put(t, "stays.md", "stays\n") // not every file goes: that waits (wguards.go)
	laptop.cycle(t)
	laptop.remove(t, "a.md")
	l := &lostAnswer{Remote: notStreaming{laptop.Remote}, prefix: "logs/" + laptop.Identity.Machine + "/"}
	lossy := laptop
	lossy.Remote = l
	if _, err := WorkspaceCycle(ctx, lossy.Machine, lossy.policy()); err == nil {
		t.Fatal("the cycle whose answer was lost did not stop")
	}
	laptop.cycle(t)
	if n := deletionsOf(t, laptop.Machine, "a.md"); n != 1 {
		t.Errorf("the deletion of a.md was published %d times", n)
	}
}

// A blob that does not open (damaged on the remote, or larger than this
// machine's limit) is a fatal error in do() (wcycle.go:808): every cycle of
// the receiver stops at it, for good, and its other paths are written or not
// as the writers raced. Memory's cycle met this in its second review
// (errUnusable: "a hostile remote, or a blob half copied by a file-sync tool,
// can withhold one file, not every other").
func TestABlobThatDoesNotOpenWithholdsOnlyItsFile(t *testing.T) {
	t.Parallel()
	laptop, pc, root := reviewedStations(t)
	laptop.put(t, "a.md", strings.Repeat("a", 4000))
	laptop.put(t, "b.md", "b\n")
	laptop.cycle(t)
	var blob string
	for _, rec := range changeRecords(t, laptop.Machine) {
		for _, v := range rec {
			if v.Path == "a.md" {
				blob = v.Blob
			}
		}
	}
	full := filepath.Join(root, filepath.FromSlash(blob))
	_ = os.Chmod(full, 0o600)
	if err := os.WriteFile(full, []byte(strings.Repeat("damaged", 600)), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if _, err := WorkspaceCycle(ctx, pc.Machine, pc.policy()); err != nil {
			t.Errorf("cycle %d of the PC stopped at one blob: %v", i+1, err)
		}
	}
	if got := pc.files(t)["b.md"]; got != "b\n" {
		t.Errorf("the PC holds b.md as %q", got)
	}
}

// failingPuts is a remote that refuses every blob put, as one out of reach.
type failingPuts struct{ remote.Remote }

func (f failingPuts) Put(ctx context.Context, name string, data []byte) error {
	if strings.HasPrefix(name, "blobs/") {
		return errors.New("the remote cannot be reached")
	}
	return f.Remote.Put(ctx, name, data)
}

// A file read by a scan whose content was not published (the cycle stopped
// at a put), then made unreadable (on Windows: a program holding it without
// sharing its reading, as Access or Outlook do): the next scans trust its
// cached hash by its listing and never open it, local() makes its version
// again, storeBlob cannot open it, and that error is not one of
// pathOnlyStore's: every cycle stops before publishing or writing anything
// else, for as long as the file is held.
func TestAFileUnreadableAfterItsScanWithholdsOnlyItself(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("made unreadable by its mode here; on Windows a program holding it does the same")
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	t.Parallel()
	laptop, pc, _ := reviewedStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.put(t, "b.md", "b\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, "a.md", "two\n")
	laptop.put(t, "b.md", "b, edited\n")
	failing := laptop
	failing.Remote = failingPuts{notStreaming{laptop.Remote}}
	if _, err := WorkspaceCycle(ctx, failing.Machine, failing.policy()); err == nil {
		t.Fatal("a cycle whose puts all failed did not stop")
	}
	a := filepath.Join(laptop.root, "a.md")
	if err := os.Chmod(a, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(a, 0o600) })
	for i := range 2 {
		if _, err := WorkspaceCycle(ctx, laptop.Machine, laptop.policy()); err != nil {
			t.Errorf("cycle %d stopped at one file it cannot read now: %v", i+1, err)
		}
	}
	pc.cycle(t)
	if got := pc.files(t)["b.md"]; got != "b, edited\n" {
		t.Errorf("the PC holds b.md as %q", got)
	}
}

// A write killed after its temp was written leaves the Writer's temp
// (.tmp-<random>) in the person's folder, up to 64 MiB; design 11 item 9 and
// sub-step 7f ("the temp sweep") have cycles sweep them; none does.
func TestTempsAStoppedWriteLeftAreSwept(t *testing.T) {
	t.Parallel()
	laptop, _, _ := reviewedStations(t)
	laptop.put(t, "d/a.md", "a\n")
	laptop.cycle(t)
	temp := filepath.Join(laptop.root, "d", atomicfile.TempPrefix+"ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	if err := os.WriteFile(temp, []byte(strings.Repeat("x", 1<<16)), 0o600); err != nil {
		t.Fatal(err)
	}
	laptop.cycle(t)
	laptop.cycle(t)
	if _, err := os.Stat(temp); err == nil {
		names := slices.Collect(func(yield func(string) bool) {
			for n := range laptop.files(t) {
				if !yield(n) {
					return
				}
			}
		})
		slices.Sort(names)
		t.Errorf("a killed write's temp is still there after two cycles (files: %q)", names)
	}
}

// A folder replaced by a link (a junction on Windows, as when a folder is
// moved to another drive and linked back): the scan says the link and never
// enters it, but its confirmGone Lstats the files below it through the link,
// and the cycle, which freezes only Unknown and Held, takes those the link's
// target lacks for deleted and publishes their deletions: the other machine
// removes them. Design 09 D: a path that crosses a link is said and skipped.
func TestFilesBelowAFolderReplacedByALinkAreNotDeleted(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := reviewedStations(t)
	laptop.put(t, "data/x.md", "x\n")
	laptop.put(t, "data/y.md", "y\n")
	laptop.cycle(t)
	pc.cycle(t)
	elsewhere := t.TempDir()
	if err := os.WriteFile(filepath.Join(elsewhere, "y.md"), []byte("y\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(laptop.root, "data")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(laptop.root, "data")); err != nil {
		t.Skipf("no link can be made here: %v", err)
	}
	r := laptop.cycle(t)
	if n := deletionsOf(t, laptop.Machine, "data/x.md"); n != 0 {
		t.Errorf("a file below a link was published deleted (notes %q)", r.Notes)
	}
	pc.cycle(t)
	if got := pc.files(t)["data/x.md"]; got != "x\n" {
		t.Errorf("the PC's copy became %q", got)
	}
}

// A first-sync write killed between Writer.Write and its journal line (the
// kill the design's item 4 asks to test, "with an edit on the other machine
// meanwhile"): the file holds the version written, with that version's time,
// and Local has nothing at the path. The other machine edits it again. With
// nothing at the path, adopt() takes heads only, so the cycle publishes the
// file as a new version with no parent: two heads, frozen on both machines.
// (Simulated by placing the file as the Writer does: the same state.)
func TestAFirstWriteStoppedBeforeItIsKeptIsAdopted(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := reviewedStations(t)
	laptop.put(t, "n.md", "zero\n")
	laptop.cycle(t)
	laptop.put(t, "n.md", "one\n")
	laptop.cycle(t)
	src, err := os.Stat(filepath.Join(laptop.root, "n.md"))
	if err != nil {
		t.Fatal(err)
	}
	// What the PC's killed first cycle left: n.md as version "one", with its
	// time; nothing kept of it.
	pc.put(t, "n.md", "one\n")
	if err := os.Chtimes(filepath.Join(pc.root, "n.md"), time.Time{}, src.ModTime()); err != nil {
		t.Fatal(err)
	}
	laptop.put(t, "n.md", "two\n")
	laptop.cycle(t)
	r := pc.cycle(t)
	if got := pc.files(t)["n.md"]; got != "two\n" {
		t.Errorf("the PC holds %q; frozen: %q", got, r.Notes)
	}
}
