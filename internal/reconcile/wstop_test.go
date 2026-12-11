package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// Step 12a: a first synchronization that ends only after a whole scan, a
// cycle bounded by its deadline and by a person's stop request, and change
// bodies of format 2 (design 21, revision R1, R5, R6, R12).

// askedBy writes at file a stop request of another process, made at.
func askedBy(t *testing.T, file string, at time.Time) {
	t.Helper()
	data, err := json.Marshal(stopRequest{PID: os.Getpid() + 1, At: at.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A stop request holds while it is another process's, readable, younger
// than StopWait and not dated past the clock; this process's own is not
// obeyed, and withdrawing removes only its own.
func TestAStopRequestHoldsOnlyWhileItShould(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "stop")
	now := time.Now()
	if asked, stale := StopAsked(file, now); asked || stale != "" {
		t.Errorf("no request: %v, %q", asked, stale)
	}
	if asked, _ := StopAsked("", now); asked {
		t.Error("no file named")
	}
	askedBy(t, file, now.Add(-time.Minute))
	if asked, stale := StopAsked(file, now); !asked || stale != "" {
		t.Errorf("another's request of a minute ago: %v, %q", asked, stale)
	}
	for _, c := range []struct {
		name string
		at   time.Time
	}{{"older than StopWait", now.Add(-StopWait - time.Minute)}, {"dated past the clock", now.Add(2 * time.Minute)}} {
		askedBy(t, file, c.at)
		if asked, stale := StopAsked(file, now); asked || stale == "" {
			t.Errorf("%s: %v, %q", c.name, asked, stale)
		}
	}
	fresh := fmt.Sprintf(`{"pid":0,"at":%d}`, now.Unix())
	for _, garbage := range []string{"not json", `{"pid":0,"at":5}`, `{"pid":7}`, fresh, strings.Repeat("x", 300)} {
		if err := os.WriteFile(file, []byte(garbage), 0o600); err != nil {
			t.Fatal(err)
		}
		if asked, stale := StopAsked(file, now); asked || stale == "" {
			t.Errorf("%q: %v, %q", garbage, asked, stale)
		}
	}
	// This process's own: not obeyed, and withdrawn.
	if err := AskToStop(file); err != nil {
		t.Fatal(err)
	}
	if asked, _ := StopAsked(file, time.Now()); asked {
		t.Error("this process's own request is obeyed")
	}
	if err := WithdrawStop(file); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("this process's own request is still there: %v", err)
	}
	// Another's, written over this process's since: left.
	askedBy(t, file, time.Now())
	if err := WithdrawStop(file); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("another's request was withdrawn: %v", err)
	}
	if err := WithdrawStop(filepath.Join(dir, "none")); err != nil {
		t.Errorf("withdrawing none: %v", err)
	}
}

// A cycle asked to stop before it began stops at its first check, having
// published and written nothing; a scheduled one does not start at all; a
// stale request stops neither.
func TestACycleAskedToStopStops(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	laptop.cycle(t)
	laptop.put(t, "b.md", "b\n")
	stop := filepath.Join(t.TempDir(), "stop")
	askedBy(t, stop, time.Now())
	p := laptop.policy()
	p.StopFile = stop
	r, err := WorkspaceCycle(ctx, laptop.Machine, p)
	if err != nil || !r.Cut || r.Published != 0 || !slices.ContainsFunc(r.CycleNotes, func(n string) bool { return strings.HasPrefix(n, "the scan was asked to stop") }) {
		t.Errorf("asked to stop: %+v, %v", r, err)
	}
	p.Scheduled = true
	if _, err := WorkspaceCycle(ctx, laptop.Machine, p); !errors.Is(err, ErrStopAsked) {
		t.Errorf("a scheduled cycle asked to stop: %v", err)
	}
	askedBy(t, stop, time.Now().Add(-StopWait-time.Minute))
	if r, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil || r.Cut || r.Published != 1 || !slices.ContainsFunc(r.CycleNotes, func(n string) bool { return strings.Contains(n, "is passed by") }) {
		t.Errorf("a stale request, passed by and said: %+v, %v", r, err)
	}
	// The receiver too stops before it writes.
	askedBy(t, stop, time.Now())
	q := pc.policy()
	q.StopFile = stop
	if r, err := WorkspaceCycle(ctx, pc.Machine, q); err != nil || !r.Cut || len(r.Written) != 0 {
		t.Errorf("the PC asked to stop: %+v, %v", r, err)
	}
	if len(pc.files(t)) != 0 {
		t.Errorf("the PC wrote %v", pc.files(t))
	}
	q.StopFile = ""
	if r := pc.cycle(t); len(r.Written) != 2 {
		t.Errorf("the PC's next cycle: %+v", r)
	}
}

// stopAtPut is a remote that, once n blobs are put, asks the cycle to stop,
// and answers no put from the n-th on before the cycle has seen the stop:
// its policy's stopSeen is the remote's seenBy (stopWatched).
//
// It slept 300 ms after the n-th put before: the cycle's other puts went on
// meanwhile, and on a loaded machine (the CI's Ubuntu) every blob was put
// before the watch read the request, so the cycle was not cut.
type stopAtPut struct {
	*remote.Folder
	n      int64
	file   string
	t      *testing.T
	puts   atomic.Int64
	seen   chan struct{}
	seenBy func()
}

// stopWatched returns a stopAtPut over f, and p with the watch to tell it.
func stopWatched(t *testing.T, f *remote.Folder, n int64, file string, p WorkspacePolicy) (*stopAtPut, WorkspacePolicy) {
	s := &stopAtPut{Folder: f, n: n, file: file, t: t, seen: make(chan struct{})}
	s.seenBy = sync.OnceFunc(func() { close(s.seen) })
	p.stopSeen = s.seenBy
	return s, p
}

func (s *stopAtPut) PutFile(ctx context.Context, name string, f io.ReaderAt, size int64, sum [32]byte) error {
	err := s.Folder.PutFile(ctx, name, f, size, sum)
	if !strings.HasPrefix(name, "blobs/") {
		return err
	}
	put := s.puts.Add(1)
	if put == s.n {
		askedBy(s.t, s.file, time.Now())
	}
	if put >= s.n {
		select {
		case <-s.seen:
		case <-ctx.Done():
		case <-time.After(time.Minute):
			// Said once: the others waiting go on with it.
			s.seenBy()
			s.t.Error("the cycle never saw the stop it was asked")
		}
	}
	return err
}

// A cycle asked to stop while it puts hands out no more puts, publishes
// what it stored, and the next goes on; a rename's two versions go
// together, never one alone.
func TestACycleStoppedWhileItPutsPublishesWhatItStored(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "moved/from.md", "moved\n")
	laptop.cycle(t)
	laptop.rename(t, "moved/from.md", "moved/to.md")
	const files = 40
	for i := range files {
		laptop.put(t, fmt.Sprintf("f%02d.md", i), fmt.Sprintf("file %d\n", i))
	}
	f, ok := laptop.Remote.(*remote.Folder)
	if !ok {
		t.Fatalf("the remote is a %T", laptop.Remote)
	}
	stop := filepath.Join(t.TempDir(), "stop")
	slow := laptop
	var p WorkspacePolicy
	slow.Remote, p = stopWatched(t, f, 5, stop, slow.policy())
	p.StopFile, p.stopPoll = stop, 10*time.Millisecond
	r, err := WorkspaceCycle(ctx, slow.Machine, p)
	if err != nil || !r.Cut || r.Published == 0 || r.Published >= files+2 {
		t.Fatalf("stopped while it put: published %d of %d, cut %v, %v", r.Published, files+2, r.Cut, err)
	}
	first := r.Published
	if err := os.Remove(stop); err != nil {
		t.Fatal(err)
	}
	r = laptop.cycle(t)
	if first+r.Published != files+2 {
		t.Errorf("published %d, then %d: want %d in all", first, r.Published, files+2)
	}
	pc.cycle(t)
	got := pc.files(t)
	if _, from := got["moved/from.md"]; from || got["moved/to.md"] != "moved\n" || len(got) != files+1 {
		t.Errorf("the PC holds %d files: %v", len(got), got["moved/to.md"])
	}
}

// A batch stores at most batchBytes of new contents: more go in more
// records.
func TestABatchIsBoundedByItsBytes(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 6 {
		laptop.put(t, fmt.Sprintf("f%d.md", i), strings.Repeat(fmt.Sprint(i), 400)+"\n")
	}
	me := laptop.Identity.Machine
	s := openSession(t, laptop.Machine)
	before := s.state.Logs[me].Seq
	s.close()
	p := laptop.policy()
	p.batchBytes = 1000
	r, err := WorkspaceCycle(ctx, laptop.Machine, p)
	if err != nil || r.Published != 6 {
		t.Fatalf("published %d: %v", r.Published, err)
	}
	s = openSession(t, laptop.Machine)
	if records := s.state.Logs[me].Seq - before; records != 3 {
		t.Errorf("6 files of 401 bytes in batches of 1,000 bytes went in %d records, want 3", records)
	}
	before = s.state.Logs[me].Seq
	s.close()
	// Contents the group holds already cost a batch nothing.
	for i := range 6 {
		laptop.put(t, fmt.Sprintf("again/f%d.md", i), strings.Repeat(fmt.Sprint(i), 400)+"\n")
	}
	if r, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil || r.Published != 6 {
		t.Fatalf("published %d again: %v", r.Published, err)
	}
	s = openSession(t, laptop.Machine)
	defer s.close()
	if records := s.state.Logs[me].Seq - before; records != 1 {
		t.Errorf("6 files of contents the group holds went in %d records, want 1", records)
	}
}

// A cycle stopped before its merges began keeps what an earlier cycle said
// of the copies it held back: found by the independent review of step 12a,
// it said none, and a person's let then let nothing through.
func TestAStopBeforeTheMergesKeepsTheCopiesSaid(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	whole := []string{"a.md", "b.md", "c.md"}
	for _, f := range whole {
		laptop.put(t, f, "base\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	for _, f := range whole {
		laptop.put(t, f, "the laptop's\n")
		pc.put(t, f, "the PC's\n")
	}
	laptop.cycle(t)
	p := pc.policy()
	p.MaxNewCopies = 2
	if r, err := WorkspaceCycle(ctx, pc.Machine, p); err != nil || len(r.Copies) != 0 {
		t.Fatalf("the capped cycle: %+v, %v", r, err)
	}
	// A change of the PC's own, published; then a stop, seen before the
	// merges begin.
	pc.put(t, "x.md", "x\n")
	// The cycle goes on only once its watch has seen the stop: a sleep of
	// 300 ms let a loaded machine's watch read the request too late.
	stop := filepath.Join(t.TempDir(), "stop")
	seen := make(chan struct{})
	p.StopFile, p.stopPoll, p.stopSeen = stop, 10*time.Millisecond, sync.OnceFunc(func() { close(seen) })
	r, err := workspaceCycle(ctx, pc.Machine, p, func(step string) error {
		if step == "record" {
			askedBy(t, stop, time.Now())
			select {
			case <-seen:
			case <-time.After(time.Minute):
				t.Error("the cycle never saw the stop it was asked")
			}
		}
		return nil
	})
	if err != nil || !r.Cut || r.Published != 1 || len(r.Merged) != 0 {
		t.Fatalf("stopped before the merges: %+v, %v", r, err)
	}
	p.StopFile, p.LetCopies = "", true
	if r, err := WorkspaceCycle(ctx, pc.Machine, p); err != nil || len(r.Copies) != 3 {
		t.Errorf("let through after the stop: %+v, %v", r, err)
	}
}

// A first synchronization whose first scan is cut goes on as one: found by
// the independent review of step 12's design, the cut scan ended it, and
// the next cycle took an older copy of a file for a change made apart (a
// conflict copy, for good) and removed a file the group had deleted, made
// again here. The same root, its first cycle whole, does as the design
// means.
func TestACutFirstScanDoesNotEndTheFirstSynchronization(t *testing.T) {
	t.Parallel()
	for _, cut := range []bool{true, false} {
		laptop, pc := workspaceStations(t)
		for _, text := range []string{"first\n", "second\n", "third\n"} {
			laptop.put(t, "b.md", text)
			laptop.cycle(t)
		}
		laptop.put(t, "gone.md", "was here\n")
		laptop.cycle(t)
		info, err := os.Stat(filepath.Join(laptop.root, "gone.md"))
		if err != nil {
			t.Fatal(err)
		}
		laptop.remove(t, "gone.md")
		laptop.cycle(t)
		// The PC's root: an older copy, b.md as its second version, gone.md
		// from a backup with its time kept.
		pc.put(t, "b.md", "second\n")
		pc.put(t, "gone.md", "was here\n")
		if err := os.Chtimes(filepath.Join(pc.root, "gone.md"), time.Time{}, info.ModTime()); err != nil {
			t.Fatal(err)
		}
		if cut {
			p := pc.policy()
			p.Deadline, p.scanBy = time.Hour, -time.Second
			r, err := WorkspaceCycle(ctx, pc.Machine, p)
			if err != nil || !r.Cut {
				t.Fatalf("the cut cycle: %+v, %v", r, err)
			}
			s := openSession(t, pc.Machine)
			settling := s.state.Settling
			s.close()
			if !settling {
				t.Error("a cut first scan ended the first synchronization")
			}
		}
		r := pc.cycle(t)
		files := pc.files(t)
		if files["b.md"] != "third\n" || files["gone.md"] != "was here\n" || len(r.Copies) != 0 || len(r.Merged) != 0 || r.Published != 1 || len(files) != 2 {
			t.Errorf("cut %v: published %d, merged %v, copies %v; the PC holds %v", cut, r.Published, r.Merged, r.Copies, files)
		}
	}
}

// A change record carries when it was published and the release that
// published it.
func TestAChangeCarriesItsTimeAndRelease(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	p := laptop.policy()
	p.Release = "v0.12.0-test"
	if _, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil {
		t.Fatal(err)
	}
	s := openSession(t, laptop.Machine)
	me := laptop.Identity.Machine
	seq := s.state.Logs[me].Seq
	key := s.key
	s.close()
	object, err := laptop.Remote.Get(ctx, ledger.Name(me, seq), workspaceMaxRecord)
	if err != nil {
		t.Fatal(err)
	}
	r, err := laptop.Class.Open(object, me, seq, laptop.Identity.Public().Signing)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := laptop.Class.OpenBody(key, r)
	if err != nil {
		t.Fatal(err)
	}
	b, err := decodeWorkspaceBody(plain)
	if err != nil || b.Format != 2 || b.Release != "v0.12.0-test" || time.Since(time.Unix(b.Time, 0)).Abs() > time.Hour {
		t.Errorf("the body: format %d, release %q, time %d: %v", b.Format, b.Release, b.Time, err)
	}
	p.Release = "not a release"
	if _, err := WorkspaceCycle(ctx, laptop.Machine, p); err == nil || !strings.Contains(err.Error(), "names no release") {
		t.Errorf("a policy naming no release: %v", err)
	}
}

// A first synchronization goes on while a content of this machine's could
// not be stored: what it made is not all published.
func TestAFirstSynchronizationGoesOnWhileAContentIsNotStored(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	laptop.cycle(t)
	pc.put(t, "mine.md", "the PC's own\n")
	f, ok := pc.Remote.(*remote.Folder)
	if !ok {
		t.Fatalf("the remote is a %T", pc.Remote)
	}
	refusing := pc
	refusing.Remote = &refusingBlobs{f}
	if r := refusing.cycle(t); r.Published != 0 || !slices.Contains(r.Frozen, "mine.md") {
		t.Fatalf("a content not stored: %+v", r)
	}
	if !settling(t, pc) {
		t.Error("the first synchronization ended with a content of the PC's not stored")
	}
	if r := pc.cycle(t); r.Published != 1 || settling(t, pc) {
		t.Errorf("stored the next cycle: %+v, settling %v", r, settling(t, pc))
	}
}

// What a cycle said of the copies it held back is said no more once a cycle
// makes them all.
func TestCopiesSaidGoOnceMade(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	whole := []string{"a.md", "b.md", "c.md"}
	for _, f := range whole {
		laptop.put(t, f, "base\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	for _, f := range whole {
		laptop.put(t, f, "the laptop's\n")
		pc.put(t, f, "the PC's\n")
	}
	laptop.cycle(t)
	if r := cappedCopies(t, pc, 2, false); len(r.Copies) != 0 {
		t.Fatalf("the capped cycle: %+v", r)
	}
	if r := cappedCopies(t, pc, 5, false); len(r.Copies) != 3 {
		t.Fatalf("under a cap of 5: %+v", r)
	}
	s := openSession(t, pc.Machine)
	defer s.close()
	if len(s.state.CopiesSaid) != 0 {
		t.Errorf("still said: %v", s.state.CopiesSaid)
	}
}

// A first synchronization goes on while a file the group knows could not be
// read: until then, the file here may be an older copy of a version, which
// the newer head is written over, not a change made apart. Found by the
// independent review of step 12a's tests: a scan whole but for such a file
// ended it, and the next cycle made the older copy a conflict.
func TestAFileTheGroupKnowsUnreadKeepsTheFirstSynchronization(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for _, text := range []string{"first\n", "second\n", "third\n"} {
		laptop.put(t, "b.md", text)
		laptop.cycle(t)
	}
	pc.put(t, "b.md", "second\n")
	release := unreadable(t, filepath.Join(pc.root, "b.md"))
	r := pc.cycle(t)
	release()
	if !settling(t, pc) {
		t.Errorf("a file the group knows, unread, ended the first synchronization: %+v", r)
	}
	r = pc.cycle(t)
	if files := pc.files(t); files["b.md"] != "third\n" || len(r.Copies) != 0 || len(r.Merged) != 0 {
		t.Errorf("once read: merged %v, copies %v; the PC holds %v", r.Merged, r.Copies, files)
	}
}
