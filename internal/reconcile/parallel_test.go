package reconcile

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/remote"
)

// overlapping is a remote on which storing or reading a blob takes a while.
// It counts those calls and the most that were under way at once; it can
// refuse the n-th blob put at once, fail the first get of every blob, and
// run a function at each blob get, given its count.
type overlapping struct {
	remote.Remote
	d          time.Duration
	puts, gets atomic.Int32
	now, most  atomic.Int32
	refuseAt   int32
	failFirst  bool
	tried      sync.Map
	onGet      func(n int32)
	// late is set when a blob get past the first readAhead starts while
	// another is under way.
	late atomic.Bool
	// paired has each call wait until two were under way at once, however slowly
	// a loaded machine begins the second.
	paired bool
}

var errRefused = errors.New("refused by the test")

func (o *overlapping) busy() func() {
	n := o.now.Add(1)
	if n >= 2 && o.gets.Load() > readAhead {
		o.late.Store(true)
	}
	for {
		m := o.most.Load()
		if n <= m || o.most.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(o.d)
	for until := time.Now().Add(time.Minute); o.paired && o.most.Load() < 2 && time.Now().Before(until); {
		time.Sleep(time.Millisecond)
	}
	return func() { o.now.Add(-1) }
}

func (o *overlapping) Put(ctx context.Context, name string, data []byte) error {
	if !strings.HasPrefix(name, "blobs/") {
		return o.Remote.Put(ctx, name, data)
	}
	if err := ctx.Err(); err != nil {
		return err // as a remote does, which sends nothing then
	}
	if n := o.puts.Add(1); n == o.refuseAt {
		return errRefused
	}
	defer o.busy()()
	return o.Remote.Put(ctx, name, data)
}

func (o *overlapping) Get(ctx context.Context, name string, limit int64) ([]byte, error) {
	if !strings.HasPrefix(name, "blobs/") {
		return o.Remote.Get(ctx, name, limit)
	}
	if err := ctx.Err(); err != nil {
		return nil, err // as a remote does, which sends nothing then
	}
	n := o.gets.Add(1)
	if o.onGet != nil {
		o.onGet(n)
	}
	defer o.busy()()
	if _, again := o.tried.LoadOrStore(name, true); o.failFirst && !again {
		return nil, errRefused
	}
	return o.Remote.Get(ctx, name, limit)
}

// through returns s with its remote seen through o.
func through(s station, o *overlapping) station {
	o.Remote = s.Remote
	s.Remote = o
	return s
}

// filesIn counts the files below dir.
func filesIn(t *testing.T, dir string) int32 {
	t.Helper()
	var n int32
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			n++
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
	return n
}

// Over the internet each blob waits a round trip: a first publish of 1,386
// files to R2 one after another took about 15 minutes. A cycle stores and
// reads blobs several at once, never more than parallelism, and reads no
// further ahead of what it writes than readAhead; it asks the remote for
// nothing more than it did one at a time.
func TestACycleStoresAndReadsSeveralBlobsAtOnce(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	const files, distinct = 150, 120
	for i := range files {
		// Files 30 to 59 hold what files 0 to 29 hold, all read in the first
		// readAhead: 120 contents.
		n := i
		if i >= 30 && i < 60 {
			n = i - 30
		}
		laptop.write(t, fmt.Sprintf("C--src-acme-billing/memory/n%03d.md", i), memoryText("2026-11-30T10:00:00Z", fmt.Sprintf("Note %d.\n", n)))
	}
	out := &overlapping{d: 5 * time.Millisecond}
	if r, err := Cycle(ctx, through(laptop, out).Machine, laptop.tree, policy()); err != nil || r.Published != files {
		t.Fatalf("the publish = %+v, %v", r, err)
	}
	// Two files with one content store it twice, the second finding it there.
	if got, most := out.puts.Load(), out.most.Load(); got != files || most < 2 || most > parallelism {
		t.Errorf("the publish made %d blob puts, at most %d at once; want %d, and from 2 to %d at once", got, most, files, parallelism)
	}

	// Saying what a cycle would do reads ahead as well, past the first
	// readAhead too, a content once.
	dry := &overlapping{d: 5 * time.Millisecond}
	if r, err := Preview(ctx, through(pc, dry).Machine, pc.tree, policy()); err != nil || len(r.Written) != files {
		t.Fatalf("the preview = %+v, %v", r, err)
	}
	if got := dry.gets.Load(); got != distinct || !dry.late.Load() {
		t.Errorf("the preview made %d blob gets, past the first %d several at once %v; want %d, several at once", got, readAhead, dry.late.Load(), distinct)
	}

	in := &overlapping{d: 5 * time.Millisecond}
	var ahead atomic.Int32
	in.onGet = func(n int32) {
		if n := n - filesIn(t, pc.tree.projects); n > ahead.Load() {
			ahead.Store(n)
		}
	}
	if r, err := Cycle(ctx, through(pc, in).Machine, pc.tree, policy()); err != nil || len(r.Written) != files {
		t.Fatalf("the receipt = %+v, %v", r, err)
	}
	if got, most := in.gets.Load(), in.most.Load(); got != distinct || most < 2 || most > parallelism {
		t.Errorf("the receipt made %d blob gets, at most %d at once; want %d, one for each content, and from 2 to %d at once", got, most, distinct, parallelism)
	}
	if n := ahead.Load(); n > readAhead || n < parallelism || !in.late.Load() {
		t.Errorf("the receipt read %d blobs ahead of what it wrote, past the first %d several at once %v; want from %d to %d, several at once", n, readAhead, in.late.Load(), parallelism, readAhead)
	}
	sameTrees(t, laptop, pc)
}

// A cycle stopped while reading ahead writes nothing it did not read, and
// leaves the rest to the next cycle.
func TestACycleStoppedWhileReadingAhead(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	const files = 40
	for i := range files {
		laptop.write(t, fmt.Sprintf("C--src-acme-billing/memory/n%03d.md", i), memoryText("2026-11-30T10:00:00Z", fmt.Sprintf("Note %d.\n", i)))
	}
	laptop.cycle(t)
	stop, cancel := context.WithCancel(ctx)
	defer cancel()
	in := &overlapping{d: 20 * time.Millisecond}
	in.onGet = func(n int32) {
		if n == 3 {
			cancel()
		}
	}
	r, err := Cycle(stop, through(pc, in).Machine, pc.tree, policy())
	if err == nil && len(r.Written) == files {
		t.Fatalf("a cycle stopped at its third blob wrote all %d files", files)
	}
	if n := in.gets.Load(); n > parallelism+2 {
		t.Errorf("%d blob gets were made; once stopped, none starts", n)
	}
	pc.cycle(t)
	sameTrees(t, laptop, pc)
}

// A blob that cannot be stored stops the publish: no blob put is sent once
// the others are told to stop, and the record that would name it is not
// published. The next cycle publishes it all.
func TestABlobNotStoredStopsThePublish(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	pc.cycle(t) // reads what the pair was set up with
	const files = 60
	for i := range files {
		laptop.write(t, fmt.Sprintf("C--src-acme-billing/memory/n%03d.md", i), memoryText("2026-11-30T10:00:00Z", fmt.Sprintf("Note %d.\n", i)))
	}
	out := &overlapping{d: 20 * time.Millisecond, refuseAt: 5}
	if _, err := Cycle(ctx, through(laptop, out).Machine, laptop.tree, policy()); !errors.Is(err, errRefused) {
		t.Fatalf("a publish with a blob refused = %v", err)
	}
	// Sent: those before the refused one, at most parallelism-1 under way
	// with it, and those let in by a put ending before the others are told
	// to stop, which under the race detector, sealing slowly, can be as many
	// again; 9 and 12 were seen there.
	if n, most := out.puts.Load(), out.refuseAt+2*parallelism; n > most {
		t.Errorf("%d of %d blob puts were sent; the refused one stops the publish, so at most %d", n, files, most)
	}
	if r := pc.cycle(t); r.Read != 0 || len(r.Written) != 0 {
		t.Errorf("a record was published with a blob refused: the PC read %d and wrote %v", r.Read, r.Written)
	}
	if r := laptop.cycle(t); r.Published != files {
		t.Errorf("the next cycle published %d, want %d", r.Published, files)
	}
	pc.cycle(t)
	sameTrees(t, laptop, pc)
}

// A crash while blobs are being stored stops the cycle there: a blob stored
// after it, as one under way, is no step done. The next cycle publishes all.
func TestNothingIsDoneAfterACrashWhileStoring(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	const files = 30
	for i := range files {
		laptop.write(t, fmt.Sprintf("C--src-acme-billing/memory/n%03d.md", i), memoryText("2026-11-30T10:00:00Z", fmt.Sprintf("Note %d.\n", i)))
	}
	out := &overlapping{d: 20 * time.Millisecond, paired: true}
	var steps []string
	if _, err := cycle(ctx, through(laptop, out).Machine, laptop.tree, policy(), crashAt(1, &steps)); !errors.Is(err, errCrash) || !slices.Equal(steps, []string{"blob"}) {
		t.Fatalf("the crashed cycle = %v after %v", err, steps)
	}
	if out.most.Load() < 2 {
		t.Fatalf("no two blobs were stored at once: the crash met nothing under way")
	}
	if r := laptop.cycle(t); r.Published != files {
		t.Errorf("the cycle after the crash published %d, want %d", r.Published, files)
	}
	pc.cycle(t)
	sameTrees(t, laptop, pc)
}

func TestEach(t *testing.T) {
	t.Parallel()
	t.Run("none", func(t *testing.T) {
		if err := each(ctx, 0, 4, func(context.Context, int) error { panic("called") }); err != nil {
			t.Error(err)
		}
	})
	t.Run("at most limit at once, every one once", func(t *testing.T) {
		var now, most atomic.Int32
		seen := make([]atomic.Int32, 50)
		err := each(ctx, 50, 3, func(_ context.Context, i int) error {
			n := now.Add(1)
			defer now.Add(-1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			seen[i].Add(1)
			time.Sleep(time.Millisecond)
			return nil
		})
		if err != nil || most.Load() != 3 {
			t.Errorf("each = %v, at most %d at once; want 3", err, most.Load())
		}
		for i := range seen {
			if seen[i].Load() != 1 {
				t.Errorf("%d was done %d times", i, seen[i].Load())
			}
		}
	})
	t.Run("the first error stops it", func(t *testing.T) {
		var calls atomic.Int32
		cancelled := make(chan bool, 1)
		err := each(ctx, 100, 4, func(ctx context.Context, i int) error {
			calls.Add(1)
			switch i {
			case 0:
				select {
				case <-ctx.Done():
					cancelled <- true
				case <-time.After(5 * time.Second):
					cancelled <- false
				}
			case 10:
				return errRefused
			default:
				time.Sleep(time.Millisecond)
			}
			return nil
		})
		if !errors.Is(err, errRefused) {
			t.Errorf("each = %v, want the first error", err)
		}
		if !<-cancelled {
			t.Error("a call under way was not told to stop")
		}
		if n := calls.Load(); n > 11+3 {
			t.Errorf("%d calls were made; after the 11th failed none starts, so at most 14", n)
		}
	})
	t.Run("a context done", func(t *testing.T) {
		done, cancel := context.WithCancel(ctx)
		cancel()
		var calls atomic.Int32
		err := each(done, 10, 4, func(context.Context, int) error { calls.Add(1); return nil })
		if !errors.Is(err, context.Canceled) || calls.Load() != 0 {
			t.Errorf("each with its context done = %v after %d calls", err, calls.Load())
		}
	})
}

// refusing is a tree that cannot hold one path.
type refusing struct {
	tree
	path string
}

func (r refusing) Locate(path string) (string, error) {
	if path == r.path {
		return "", errRefused
	}
	return r.tree.Locate(path)
}

// A path this machine cannot hold is not read ahead, as it was not read.
func TestAPathNotHeldHereIsNotReadAhead(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	const files = 10
	for i := range files {
		laptop.write(t, fmt.Sprintf("C--src-acme-billing/memory/n%03d.md", i), memoryText("2026-11-30T10:00:00Z", fmt.Sprintf("Note %d.\n", i)))
	}
	laptop.cycle(t)
	in := &overlapping{}
	refused := refusing{pc.tree, "C--src-acme-billing/memory/n004.md"}
	r, err := Cycle(ctx, through(pc, in).Machine, refused, policy())
	if err != nil || len(r.Written) != files-1 || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "n004.md") {
		t.Fatalf("a cycle with one path not held = %+v, %v", r, err)
	}
	if n := in.gets.Load(); n != files-1 {
		t.Errorf("%d blob gets were made, want %d: none for the path not held", n, files-1)
	}
}

// Saying what a merge would do reads the version merged in, and nothing for
// what the merge makes, which is nowhere but in the cycle.
func TestAPreviewOfAMergeReadsOnlyWhatIsMerged(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, fileA, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, fileA, memoryText("2026-11-29T12:00:00Z", strings.Replace(threeParagraphs, "First", "First, laptop,", 1)))
	laptop.cycle(t)
	pc.write(t, fileA, memoryText("2026-11-29T11:00:00Z", strings.Replace(threeParagraphs, "Third", "Third, PC,", 1)))
	in := &overlapping{}
	r, err := Preview(ctx, through(pc, in).Machine, pc.tree, policy())
	if err != nil || !slices.Equal(r.Merged, []string{fileA}) || len(r.Conflicts) != 0 {
		t.Fatalf("the preview of a merge = %+v, %v", r, err)
	}
	if n := in.gets.Load(); n != 1 {
		t.Errorf("the preview of a merge made %d blob gets, want 1: the laptop's version", n)
	}
}

// Reading ahead holds at most aheadBytes besides the cache: past it, a
// window's blobs are read when written.
func TestReadingAheadHoldsSoManyBytesAtMost(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	const files = 40
	for i := range files {
		laptop.write(t, fmt.Sprintf("C--src-acme-billing/memory/n%03d.md", i), memoryText("2026-11-30T10:00:00Z", fmt.Sprintf("Note %d.\n", i)))
	}
	laptop.cycle(t)
	in := &overlapping{d: 5 * time.Millisecond}
	var ahead atomic.Int32
	in.onGet = func(n int32) {
		if n := n - filesIn(t, pc.tree.projects); n > ahead.Load() {
			ahead.Store(n)
		}
	}
	p := policy()
	p.aheadBytes = 1 // past it with the first blob read
	if r, err := Cycle(ctx, through(pc, in).Machine, pc.tree, p); err != nil || len(r.Written) != files {
		t.Fatalf("the receipt = %+v, %v", r, err)
	}
	if n, got := ahead.Load(), in.gets.Load(); n > parallelism || got != files {
		t.Errorf("%d blobs were read ahead of what was written, in %d gets; want at most the %d read at once before the first came back, in %d", n, got, parallelism, files)
	}
	sameTrees(t, laptop, pc)
}

// A read that fails fails the path it was for: a path after it in the same
// window that wants the same blob reads it again, as it did before reading
// ahead.
func TestAReadThatFailsIsTriedAgainForTheNextPath(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	same := memoryText("2026-11-30T10:00:00Z", "One content.\n")
	laptop.write(t, fileA, same)
	laptop.write(t, fileB, same)
	laptop.cycle(t)
	dry := &overlapping{failFirst: true}
	r, err := Preview(ctx, through(pc, dry).Machine, pc.tree, policy())
	if err != nil || !slices.Equal(r.Written, []string{fileB}) || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], fileA) {
		t.Fatalf("a preview whose first read of the one blob fails = %+v, %v; want %s written, %s noted", r, err, fileB, fileA)
	}
	in := &overlapping{failFirst: true}
	r, err = Cycle(ctx, through(pc, in).Machine, pc.tree, policy())
	if err != nil || !slices.Equal(r.Written, []string{fileB}) || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], fileA) {
		t.Fatalf("a receipt whose first read of the one blob fails = %+v, %v; want %s written, %s noted", r, err, fileB, fileA)
	}
	pc.cycle(t)
	sameTrees(t, laptop, pc)
}

// One content stored by two machines, under a name of each, is read once.
func TestOneContentUnderTwoNamesIsReadOnce(t *testing.T) {
	t.Parallel()
	laptop, pc, work := trio(t)
	same := memoryText("2026-11-30T10:00:00Z", "One content.\n")
	laptop.write(t, fileA, same)
	laptop.cycle(t)
	pc.write(t, fileB, same)
	pc.cycle(t)
	if a, b := headBlob(t, pc.Machine, fileA), headBlob(t, pc.Machine, fileB); a == b {
		t.Fatalf("both versions name the blob %s; the test wants one of each machine", a)
	}
	in := &overlapping{}
	if r, err := Cycle(ctx, through(work, in).Machine, work.tree, policy()); err != nil || len(r.Written) != 2 {
		t.Fatalf("the work machine's receipt = %+v, %v", r, err)
	}
	if n := in.gets.Load(); n != 1 {
		t.Errorf("one content under two names was read %d times, want once", n)
	}
	sameTrees(t, pc, work)
}

// Content this machine already has is not read again: a file put back to
// what it held before is written from this machine's store.
func TestContentHeldHereIsNotReadAhead(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	first := memoryText("2026-11-30T10:00:00Z", "First.\n")
	laptop.write(t, fileA, first)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, fileA, memoryText("2026-11-30T11:00:00Z", "Second.\n"))
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, fileA, first)
	laptop.cycle(t)
	in := &overlapping{}
	if r, err := Cycle(ctx, through(pc, in).Machine, pc.tree, policy()); err != nil || !slices.Equal(r.Written, []string{fileA}) {
		t.Fatalf("the PC's receipt of a content it had = %+v, %v", r, err)
	}
	if n := in.gets.Load(); n != 0 {
		t.Errorf("a content the PC had was read %d times from the remote, want none", n)
	}
	sameTrees(t, laptop, pc)
}

// Once a step crashed the cycle, every step says that crash, and the hook
// is not asked again.
func TestStepsSayTheCrash(t *testing.T) {
	t.Parallel()
	var calls int
	s := &steps{crash: func(string) error {
		calls++
		if calls == 2 {
			return errCrash
		}
		return nil
	}}
	for i, want := range []error{nil, errCrash, errCrash, errCrash} {
		if err := s.step("blob"); !errors.Is(err, want) {
			t.Errorf("step %d = %v, want %v", i+1, err, want)
		}
	}
	if calls != 2 {
		t.Errorf("the hook was asked %d times, want 2", calls)
	}
}
