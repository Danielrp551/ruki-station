package reconcile

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// latentBlobs is a remote whose blob gets each take d, as R2's take about
// 245 ms, and that counts them: at once, in all, and by name. With
// slowAbove set, a get started while more than that many are under way is
// told to slow down (Throttled counts them), as a served remote answers 503
// past its 16.
type latentBlobs struct {
	remote.Remote
	d         time.Duration
	slowAbove int32
	// fail, when set, answers a get in place of the remote, when it
	// returns an error: the k-th get (from 1) of blob name.
	fail func(name string, k int32) error

	now, most, gets atomic.Int32
	slowdowns       atomic.Uint64
	mu              sync.Mutex
	byName          map[string]int
	atOnce          []int32  // how many were under way as each get started, in order
	order           []string // the blobs, as their gets started
	sizes           map[string]int
}

func newLatentBlobs(r remote.Remote, d time.Duration) *latentBlobs {
	return &latentBlobs{Remote: r, d: d, byName: map[string]int{}, sizes: map[string]int{}}
}

func raise(a *atomic.Int32, n int32) {
	for {
		m := a.Load()
		if n <= m || a.CompareAndSwap(m, n) {
			return
		}
	}
}

func (s *latentBlobs) Get(ctx context.Context, name string, limit int64) ([]byte, error) {
	if !strings.HasPrefix(name, "blobs/") {
		return s.Remote.Get(ctx, name, limit)
	}
	n := s.now.Add(1)
	defer s.now.Add(-1)
	s.gets.Add(1)
	raise(&s.most, n)
	if s.slowAbove > 0 && n > s.slowAbove {
		s.slowdowns.Add(1)
	}
	s.mu.Lock()
	s.byName[name]++
	k := int32(s.byName[name])
	s.atOnce = append(s.atOnce, n)
	s.order = append(s.order, name)
	s.mu.Unlock()
	select {
	case <-time.After(s.d):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if s.fail != nil {
		if err := s.fail(name, k); err != nil {
			return nil, err
		}
	}
	data, err := s.Remote.Get(ctx, name, limit)
	s.mu.Lock()
	s.sizes[name] = len(data)
	s.mu.Unlock()
	return data, err
}

func (s *latentBlobs) Throttled() uint64 { return s.slowdowns.Load() }

// sent puts files on laptop, as many as given, in the folders given, each
// of its own content unless same is set, and publishes them.
func sent(t *testing.T, laptop wstation, files, folders int, same bool) {
	t.Helper()
	for i := range files {
		content := fmt.Sprintf("content %d %s\n", i, strings.Repeat("x", 500+i))
		if same {
			content = "one content for all\n"
		}
		laptop.put(t, fmt.Sprintf("f%02d/file-%04d.txt", i%folders, i), content)
	}
	laptop.cycle(t)
}

// tempsIn returns the temps a cycle left in a state folder.
func tempsIn(t *testing.T, state string) []string {
	t.Helper()
	entries, err := os.ReadDir(state)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), atomicfile.TempPrefix) {
			out = append(out, e.Name())
		}
	}
	return out
}

// A writer has the blobs of its next jobs fetched while it writes: a
// folder's files are fetched several at once, never more than the gets
// allowed, and written in their order (design, step 13, 13a).
func TestAWriterFetchesAheadInItsFolder(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	sent(t, laptop, 60, 1, false)
	slow := newLatentBlobs(pc.Remote, 20*time.Millisecond)
	pc.Remote = slow
	p := pc.policy()
	p.fetchGets = 6
	// The temps held while the writer writes: its window's, each let go
	// once its file is written, not kept to the pass's end.
	var mostTemps atomic.Int32
	count := func(step string) error {
		if step == "write" {
			raise(&mostTemps, int32(len(tempsIn(t, pc.State))))
		}
		return nil
	}
	r, err := workspaceCycle(ctx, pc.Machine, p, count)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Written) != 60 {
		t.Fatalf("wrote %d of 60", len(r.Written))
	}
	if most := slow.most.Load(); most < 2 || most > 6 {
		t.Errorf("%d gets at once in one folder, want 2 to 6", most)
	}
	if most := mostTemps.Load(); most > fetchWindow+1 {
		t.Errorf("%d temps held at once, more than a window's %d and the head", most, fetchWindow)
	}
	if !slices.IsSorted(r.Written) {
		t.Errorf("one folder's files written out of order: %v", r.Written)
	}
	same(t, laptop, pc)
	if left := tempsIn(t, pc.State); len(left) > 0 {
		t.Errorf("temps left: %v", left)
	}
}

// A content many files hold is fetched once in a pass.
func TestAContentManyFilesHoldIsFetchedOnce(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	sent(t, laptop, 40, 4, true)
	slow := newLatentBlobs(pc.Remote, 5*time.Millisecond)
	pc.Remote = slow
	r := pc.cycle(t)
	if len(r.Written) != 40 {
		t.Fatalf("wrote %d of 40", len(r.Written))
	}
	if n := slow.gets.Load(); n != 1 {
		t.Errorf("%d gets of one content", n)
	}
	same(t, laptop, pc)
	if left := tempsIn(t, pc.State); len(left) > 0 {
		t.Errorf("temps left: %v", left)
	}
}

// The bytes fetched ahead and not yet written are bounded: with room for
// none, each writer fetches its next job alone, when it reaches it.
func TestBytesFetchedAheadAreBounded(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	sent(t, laptop, 30, 1, false)
	slow := newLatentBlobs(pc.Remote, 10*time.Millisecond)
	pc.Remote = slow
	p := pc.policy()
	p.fetchBytes = 1
	r, err := WorkspaceCycle(ctx, pc.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Written) != 30 {
		t.Fatalf("wrote %d of 30", len(r.Written))
	}
	if most := slow.most.Load(); most != 1 {
		t.Errorf("%d gets at once with no room ahead, want 1", most)
	}
	same(t, laptop, pc)
}

// The gets at once are shared by every writer.
func TestGetsAtOnceAreSharedByTheWriters(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	sent(t, laptop, 120, 12, false)
	slow := newLatentBlobs(pc.Remote, 15*time.Millisecond)
	pc.Remote = slow
	p := pc.policy()
	p.fetchGets = 5
	r, err := WorkspaceCycle(ctx, pc.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Written) != 120 {
		t.Fatalf("wrote %d of 120", len(r.Written))
	}
	if most := slow.most.Load(); most > 5 {
		t.Errorf("%d gets at once, more than the 5 allowed", most)
	}
	same(t, laptop, pc)
}

// A remote that says to slow down halves the gets at once, down to
// fetchGetsLeast, as a served remote that takes 16 requests at once needs.
func TestARemoteThatSaysToSlowDownHalvesTheGets(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	sent(t, laptop, 200, 8, false)
	slow := newLatentBlobs(pc.Remote, 15*time.Millisecond)
	slow.slowAbove = fetchGetsLeast
	pc.Remote = slow
	r := pc.cycle(t)
	if len(r.Written) != 200 {
		t.Fatalf("wrote %d of 200", len(r.Written))
	}
	if slow.slowdowns.Load() == 0 {
		t.Fatal("no get was told to slow down: the test proves nothing")
	}
	// The first gets meet the remote at 32 at once; once it said to slow
	// down, each time halving, the second half of the gets is under way at
	// fetchGetsLeast or about.
	late := slow.atOnce[len(slow.atOnce)/2:]
	if most := slices.Max(late); most > 2*fetchGetsLeast {
		t.Errorf("%d gets at once in the second half, after the remote said to slow down %d times", most, slow.slowdowns.Load())
	}
	same(t, laptop, pc)
}

// A cycle stopped while blobs are fetched ahead leaves no temp, and the next
// writes what is left.
func TestACycleStoppedWhileFetchingAheadLeavesNoTemp(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	sent(t, laptop, 80, 2, false)
	slow := newLatentBlobs(pc.Remote, 20*time.Millisecond)
	pc.Remote = slow
	var stops atomic.Int32
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopAt := func(step string) error {
		if step == "write" && stops.Add(1) == 10 {
			cancel()
		}
		return nil
	}
	if _, err := workspaceCycle(cctx, pc.Machine, pc.policy(), stopAt); err == nil {
		t.Fatal("a cycle whose context ended said nothing")
	}
	if left := tempsIn(t, pc.State); len(left) > 0 {
		t.Errorf("temps left by a stopped cycle: %v", left)
	}
	pc.Remote = slow.Remote
	pc.cycle(t)
	same(t, laptop, pc)
}

// free counts the tokens a gate lets in now, taking them, without waiting:
// a timeout would count short on a loaded machine.
func free(g *gate) int {
	n := 0
	for {
		select {
		case <-g.tokens:
			n++
		default:
			return n
		}
	}
}

func TestTheGateShrinksAndGrowsBack(t *testing.T) {
	t.Parallel()
	g := newGate(8)
	for range 6 {
		if err := g.acquire(ctx); err != nil {
			t.Fatal(err)
		}
	}
	g.halve(2) // to 4: the 2 free tokens go now, 2 of the 6 held as they come back
	for range 6 {
		g.release()
	}
	got := free(g)
	if got != 4 {
		t.Errorf("a gate of 8 halved lets %d in, want 4", got)
	}
	for range got {
		g.release()
	}
	g.halve(3)
	g.halve(3)
	got = free(g)
	if got != 3 {
		t.Errorf("a gate halved past its least lets %d in, want 3", got)
	}
	for range got {
		g.release()
	}
	for range 10 {
		g.grow()
	}
	got = free(g)
	if got != 8 {
		t.Errorf("a gate grown back lets %d in, want its most, 8", got)
	}
	for range got {
		g.release()
	}
	// A token had once the context ended is given back.
	done, cancel := context.WithCancel(ctx)
	cancel()
	if err := g.acquire(done); err == nil {
		t.Error("a gate let in once the context ended")
	}
	if got := free(g); got != 8 {
		t.Errorf("a gate cancelled at acquire kept a token: %d free of 8", got)
	}
}

// Folders go to the queue with fewest jobs, largest first, each folder to
// one queue by its fold, jobs in their order in it.
func TestQueuesAreFilledByLoad(t *testing.T) {
	t.Parallel()
	job := func(dir, name string) wjob { return wjob{path: dir + "/" + name, dir: dir} }
	var jobs []wjob
	for i := range 9 {
		jobs = append(jobs, job("big", fmt.Sprintf("%02d", i)))
	}
	for i := range 4 {
		jobs = append(jobs, job("mid", fmt.Sprintf("%02d", i)), job("MID", fmt.Sprintf("x%02d", i)))
	}
	for i := range 3 {
		jobs = append(jobs, job(fmt.Sprintf("small%d", i), "a"))
	}
	jobs = append(jobs, wjob{path: "skipped/a", dir: "skipped", skip: true})
	queues := queuesByLoad(jobs, 3)
	sizes := []int{len(queues[0]), len(queues[1]), len(queues[2])}
	if !slices.Equal(sizes, []int{9, 8, 3}) {
		t.Errorf("queue sizes %v, want [9 8 3]: big alone, mid and MID as one folder, the small ones last", sizes)
	}
	at := map[string]int{}
	for k, j := range jobs {
		at[j.path] = k
	}
	for _, q := range queues {
		for k, j := range q {
			if j.skip {
				t.Errorf("a skipped job queued: %s", j.path)
			}
			if k > 0 && at[q[k-1].path] > at[j.path] {
				t.Errorf("jobs out of their order: %s before %s", q[k-1].path, j.path)
			}
		}
	}
	for _, j := range queues[1] {
		if workspace.Fold(j.dir) != workspace.Fold("mid") {
			t.Errorf("queue 1 holds %s", j.path)
		}
	}
}

// A blob fetched holds its own sealed bytes of the budget, not the most its
// content's size may seal to: contents that compress leave room for many
// more fetched and waiting to be written. Told with the fetch injected: a
// count of blobs waiting at each write depends on which is faster, the
// writer or the fetches, and a CI runner on macOS had the writer win.
func TestAFetchHoldsItsBlobsOwnBytes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const size, sealedSize = 60000, 900
	stub := func(context.Context, string, int64) (string, int64, error) {
		f, err := os.CreateTemp(dir, "fetch-*")
		if err != nil {
			return "", 0, err
		}
		_ = f.Close()
		return f.Name(), sealedSize, nil
	}
	f := &fetches{ctx: ctx, limit: 64 << 20, budget: 3 * ledger.SealedLimitV2(size), gets: newGate(4),
		needs: map[string]int{"a": 1, "b": 1, "c": 1, "d": 1}, byBlob: map[string]*blobFetch{}, fetch: stub}
	job := func(blob string) wjob { return wjob{v: Version{Blob: blob, Size: size}} }
	for _, b := range []string{"a", "b", "c"} {
		if !f.ahead(job(b)) {
			t.Fatalf("no room for %s, the budget being 3 of them", b)
		}
	}
	if f.ahead(job("d")) {
		t.Fatal("a fourth reserved past the budget")
	}
	for _, b := range []string{"a", "b", "c"} {
		<-f.take(job(b), true).done
	}
	f.mu.Lock()
	held := f.held
	f.mu.Unlock()
	if held != 3*sealedSize {
		t.Errorf("3 blobs fetched hold %d bytes, want their own %d", held, 3*sealedSize)
	}
	if !f.ahead(job("d")) {
		t.Error("no room for a fourth once the three held only their own bytes")
	}
	f.close()
}
