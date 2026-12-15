package reconcile

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/remote"
)

// unavailable is a failure of the remote after its tries, as the S3 client
// says it (remote.ErrUnavailable).
func unavailable(what string) error {
	return fmt.Errorf("remote: get %s: gave up after 4 tries: %w: the service answered 500 InternalError", what, remote.ErrUnavailable)
}

// slowedDown is an answer to slow down, as the S3 client's says it is one.
type slowedDown struct{}

func (slowedDown) Error() string  { return "the service answered 503 SlowDown" }
func (slowedDown) SlowDown() bool { return true }

// noteHaving returns the first of notes holding s, or "".
func noteHaving(notes []string, s string) string {
	for _, n := range notes {
		if strings.Contains(n, s) {
			return n
		}
	}
	return ""
}

// A blob the remote does not give now withholds its file alone: the cycle
// writes the others, says it, and ends well; the next writes the one left
// (design, step 13, 13b).
func TestAGetTheRemoteLeavesUnansweredWithholdsOnlyItsFile(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	sent(t, laptop, 20, 2, false)
	slow := newLatentBlobs(pc.Remote, time.Millisecond)
	var bad atomic.Value
	slow.fail = func(name string, _ int32) error {
		bad.CompareAndSwap(nil, name)
		if bad.Load() == name {
			return unavailable(name)
		}
		return nil
	}
	pc.Remote = slow
	r := pc.cycle(t)
	if len(r.Written) != 19 {
		t.Errorf("wrote %d of 20, one blob left unanswered", len(r.Written))
	}
	if r.Cut {
		t.Error("one object left unanswered stopped the cycle")
	}
	if noteHaving(r.CycleNotes, "1 object not taken or given now") == "" {
		t.Errorf("not said: %v", r.Notes)
	}
	slow.fail = nil
	pc.cycle(t)
	same(t, laptop, pc)
}

// unansweredPuts is a remote that does not take the puts of blobs fail says.
type unansweredPuts struct {
	remote.Remote
	mu    sync.Mutex
	puts  int
	fail  func(k int) error // the k-th blob put (from 1)
	delay time.Duration     // before each blob put, or until the put is cut
}

func (f *unansweredPuts) Put(ctx context.Context, name string, data []byte) error {
	if strings.HasPrefix(name, "blobs/") && f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if strings.HasPrefix(name, "blobs/") && f.fail != nil {
		f.mu.Lock()
		f.puts++
		k := f.puts
		f.mu.Unlock()
		if err := f.fail(k); err != nil {
			return err
		}
	}
	return f.Remote.Put(ctx, name, data)
}

// A blob the remote does not take now keeps its file out of this cycle's
// publish alone: the others go, the cycle ends well, and the next publishes
// the one left.
func TestAPutTheRemoteLeavesUnansweredWaitsForTheNextPublish(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for i := range 10 {
		laptop.put(t, fmt.Sprintf("f/file-%02d.txt", i), fmt.Sprintf("content %d\n", i))
	}
	puts := &unansweredPuts{Remote: laptop.Remote, fail: func(k int) error {
		if k == 3 {
			return unavailable("a blob")
		}
		return nil
	}}
	laptop.Remote = puts
	r := laptop.cycle(t)
	if r.Published != 9 {
		t.Errorf("published %d of 10, one put left unanswered", r.Published)
	}
	if noteHaving(r.CycleNotes, "1 object not taken or given now") == "" {
		t.Errorf("not said: %v", r.Notes)
	}
	puts.fail = nil
	if r := laptop.cycle(t); r.Published != 1 {
		t.Errorf("the next cycle published %d, want the one left", r.Published)
	}
	pc.cycle(t)
	same(t, laptop, pc)
}

// A remote that leaves unansweredRun objects in a row unanswered is down,
// not one object: the cycle stops as cut, says it, and the next goes on.
func TestObjectsUnansweredInARowStopTheCycle(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	sent(t, laptop, 60, 6, false)
	slow := newLatentBlobs(pc.Remote, 2*time.Millisecond)
	slow.fail = func(name string, _ int32) error { return unavailable(name) }
	pc.Remote = slow
	p := pc.policy()
	p.fetchGets = 2
	r, err := WorkspaceCycle(ctx, pc.Machine, p)
	if err != nil {
		t.Fatalf("a remote down ended the cycle with %v, want it cut", err)
	}
	if !r.Cut {
		t.Error("a remote leaving every object unanswered did not stop the cycle")
	}
	if n := slow.gets.Load(); n > 2*unansweredRun {
		t.Errorf("%d gets tried of a remote down: it did not stop at %d in a row", n, unansweredRun)
	}
	if noteHaving(r.CycleNotes, "in a row unanswered") == "" {
		t.Errorf("not said: %v", r.Notes)
	}
	slow.fail = nil
	pc.cycle(t)
	same(t, laptop, pc)
}

// What the remote did with each object: an answer ends a run, one
// unanswered adds to it, an answer to slow down does not (the gets are
// halved for those), and the run reaching unansweredRun gives out.
func TestTheRunOfUnansweredObjects(t *testing.T) {
	t.Parallel()
	c := &wrun{}
	for range unansweredRun - 1 {
		c.answered(unavailable("x"))
	}
	c.answered(nil)
	for range unansweredRun - 1 {
		c.answered(unavailable("x"))
	}
	if c.gaveOut.Load() {
		t.Error("gave out with no run of unansweredRun: an answer did not end the run")
	}
	for range 3 * unansweredRun {
		c.answered(fmt.Errorf("%w: %w", remote.ErrUnavailable, slowedDown{}))
	}
	if c.gaveOut.Load() {
		t.Error("answers to slow down counted toward giving out")
	}
	c.answered(fmt.Errorf("%w: %w", errUntried, context.DeadlineExceeded))
	if c.gaveOut.Load() {
		t.Error("an object the cycle's end cut counted toward giving out")
	}
	c.answered(unavailable("x"))
	if !c.gaveOut.Load() || !strings.Contains(fmt.Sprint(c.gaveOutBy.Load()), "gave up") {
		t.Errorf("a run of %d did not give out, by %v", unansweredRun, c.gaveOutBy.Load())
	}
	if n := c.unansweredAll.Load(); n != int32(2*(unansweredRun-1)+3*unansweredRun+2) {
		t.Errorf("%d objects counted unanswered", n)
	}
}

// A request cut by the cycle's hard deadline is untried, not failed; one
// cut otherwise is said as it was.
func TestARequestTheHardDeadlineCutIsUntried(t *testing.T) {
	t.Parallel()
	hard, end := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer end()
	if err := asUntried(hard, context.DeadlineExceeded); !errors.Is(err, errUntried) || !unanswered(err) {
		t.Errorf("a request the hard deadline cut = %v", err)
	}
	if err := asUntried(hard, nil); err != nil {
		t.Errorf("no failure became %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := asUntried(cancelled, context.Canceled); errors.Is(err, errUntried) {
		t.Errorf("a request a stop cut = %v, said untried", err)
	}
	for _, err := range []error{unavailable("x"), fmt.Errorf("%w", errUntried)} {
		if !pathOnlyStore(err) || !mergeReadFailed(err) {
			t.Errorf("%v stops more than its object", err)
		}
		if _, stop := contentFailed(wjob{path: "p"}, err); !stop {
			t.Errorf("%v did not withhold its file", err)
		}
		if d, _ := contentFailed(wjob{path: "p"}, err); d.fatal != nil {
			t.Errorf("%v stopped the cycle", err)
		}
	}
}

// Blob requests under way at the cycle's hard deadline are cut there: the
// cycle ends as cut, its files untried, and the next writes them.
func TestTheHardDeadlineCutsBlobRequests(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	sent(t, laptop, 10, 1, false)
	slow := newLatentBlobs(pc.Remote, time.Minute)
	pc.Remote = slow
	p := pc.policy()
	// Long enough for the gets to have begun on a loaded runner: with 3 s the
	// deadline came first once in CI, and there was nothing to cut.
	p.Deadline = 8 * time.Second
	p.hardAfter = time.Millisecond
	start := time.Now()
	r, err := WorkspaceCycle(ctx, pc.Machine, p)
	if err != nil {
		t.Fatalf("a cycle cut at its hard deadline ended with %v", err)
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("the cycle took %v, its gets of a minute not cut", took)
	}
	if !r.Cut || len(r.Written) != 0 {
		t.Errorf("cut %v, wrote %d", r.Cut, len(r.Written))
	}
	if noteHaving(r.CycleNotes, "not taken or given now") == "" {
		t.Errorf("not said: %v", r.Notes)
	}
	slow.d = time.Millisecond
	pc.cycle(t)
	same(t, laptop, pc)
}

// Puts under way at the cycle's hard deadline are cut there: the cycle ends
// as cut, nothing published, and the next publishes them (found by the
// independent review of step 13b: puts ran on past it).
func TestPutsAreCutAtTheHardDeadline(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for i := range 3 {
		laptop.put(t, fmt.Sprintf("f/file-%d.txt", i), fmt.Sprintf("content %d\n", i))
	}
	puts := &unansweredPuts{Remote: laptop.Remote, delay: time.Minute}
	laptop.Remote = puts
	p := laptop.policy()
	p.Deadline = 3 * time.Second
	p.hardAfter = time.Millisecond
	start := time.Now()
	r, err := WorkspaceCycle(ctx, laptop.Machine, p)
	if err != nil {
		t.Fatalf("a cycle whose puts the hard deadline cut ended with %v", err)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("the cycle took %v, its puts of a minute not cut", took)
	}
	if r.Published != 0 || noteHaving(r.CycleNotes, "not taken or given now") == "" {
		t.Errorf("published %d, notes %v", r.Published, r.Notes)
	}
	puts.delay = 0
	if r := laptop.cycle(t); r.Published != 3 {
		t.Errorf("the next cycle published %d of 3", r.Published)
	}
	pc.cycle(t)
	same(t, laptop, pc)
}

// A fetch still waiting its turn at the hard deadline is untried, not a
// failure that stops the cycle (found by the independent review of step
// 13b: the cycle ended with "context deadline exceeded").
func TestAFetchWaitingItsTurnAtTheHardDeadlineIsUntried(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	sent(t, laptop, 10, 5, false)
	slow := newLatentBlobs(pc.Remote, time.Minute)
	pc.Remote = slow
	p := pc.policy()
	p.fetchGets = 1
	p.Deadline = 3 * time.Second
	p.hardAfter = time.Millisecond
	r, err := WorkspaceCycle(ctx, pc.Machine, p)
	if err != nil {
		t.Fatalf("fetches waiting at the hard deadline ended the cycle with %v", err)
	}
	if !r.Cut || len(r.Written) != 0 {
		t.Errorf("cut %v, wrote %d", r.Cut, len(r.Written))
	}
	slow.d = time.Millisecond
	pc.cycle(t)
	same(t, laptop, pc)
}

// A merge whose contents the remote does not give now leaves the path as
// it is, said, counted among the objects not given; the cycle ends well and
// the next merges it.
func TestAMergeTheRemoteLeavesUnansweredWaits(t *testing.T) {
	t.Parallel()
	l, p, _ := workspacePair(t)
	laptop, pc := markedStation(t, l), markedStation(t, p)
	apart(t, laptop, pc, "a.md", "1\n2\n3\n4\n5\n", "one\n2\n3\n4\n5\n", "1\n2\n3\n4\nfive\n")
	slow := newLatentBlobs(pc.Remote, time.Millisecond)
	slow.fail = func(name string, _ int32) error { return unavailable(name) }
	pc.Remote = slow
	r := pc.cycle(t)
	if len(r.Merged) != 0 || !slices.Contains(r.Frozen, "a.md") {
		t.Errorf("merged %v, frozen %v", r.Merged, r.Frozen)
	}
	if note := noteHaving(r.CycleNotes, "not taken or given now"); note == "" || note != r.CycleNotes[0] {
		t.Errorf("not said among the cycle's notes: %v", r.CycleNotes)
	}
	slow.fail = nil
	pc.cycle(t)
	laptop.cycle(t)
	same(t, laptop, pc)
	if got := pc.files(t)["a.md"]; got != "one\n2\n3\n4\nfive\n" {
		t.Errorf("merged to %q", got)
	}
}

// A remote that gives out while the merges are published stops them too:
// merges are published past the deadline, not past a remote that does not
// answer (found by the independent review of step 13b: nothing tested it).
func TestARemoteGivingOutStopsTheMergesPublish(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	const n = 30
	// Each file a content of its own, base and both sides: one blob a
	// merge, not one for all (as apartMany's).
	for i := range n {
		laptop.put(t, fmt.Sprintf("f%02d.md", i), fmt.Sprintf("%d\n2\n3\n4\n5\n", i))
	}
	laptop.cycle(t)
	pc.cycle(t)
	for i := range n {
		pc.put(t, fmt.Sprintf("f%02d.md", i), fmt.Sprintf("one %d\n2\n3\n4\n5\n", i))
		laptop.put(t, fmt.Sprintf("f%02d.md", i), fmt.Sprintf("%d\n2\n3\n4\nfive %d\n", i, i))
	}
	pc.cycle(t)
	puts := &unansweredPuts{Remote: laptop.Remote}
	var merged atomic.Int32
	puts.fail = func(k int) error {
		if k > n { // the laptop's own n edits go; the merges' do not
			merged.Add(1)
			return unavailable("a merge's blob")
		}
		return nil
	}
	laptop.Remote = puts
	r, err := WorkspaceCycle(ctx, laptop.Machine, laptop.policy())
	if err != nil {
		t.Fatalf("a remote giving out ended the cycle with %v", err)
	}
	if !r.Cut || noteHaving(r.CycleNotes, "in a row unanswered") == "" {
		t.Errorf("cut %v, notes %v", r.Cut, r.Notes)
	}
	if got := merged.Load(); got >= n {
		t.Errorf("%d merges' puts tried of a remote that gave out at %d in a row", got, unansweredRun)
	}
	puts.fail = nil
	laptop.cycle(t)
	pc.cycle(t)
	same(t, laptop, pc)
}

// A merge's blob read under way at the cycle's hard deadline is cut there:
// the path waits, the cycle ends as cut, not a minute later.
func TestAMergeReadIsCutAtTheHardDeadline(t *testing.T) {
	t.Parallel()
	l, p, _ := workspacePair(t)
	laptop, pc := markedStation(t, l), markedStation(t, p)
	apart(t, laptop, pc, "a.md", "1\n2\n3\n4\n5\n", "one\n2\n3\n4\n5\n", "1\n2\n3\n4\nfive\n")
	slow := newLatentBlobs(pc.Remote, time.Minute)
	pc.Remote = slow
	policy := pc.policy()
	policy.Deadline = 3 * time.Second
	policy.hardAfter = time.Millisecond
	start := time.Now()
	r, err := WorkspaceCycle(ctx, pc.Machine, policy)
	if err != nil {
		t.Fatalf("a merge read cut at the hard deadline ended the cycle with %v", err)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("the cycle took %v, its merge's read of a minute not cut", took)
	}
	if len(r.Merged) != 0 || !slices.Contains(r.Frozen, "a.md") {
		t.Errorf("merged %v, frozen %v", r.Merged, r.Frozen)
	}
	slow.d = time.Millisecond
	pc.cycle(t)
	laptop.cycle(t)
	same(t, laptop, pc)
}
