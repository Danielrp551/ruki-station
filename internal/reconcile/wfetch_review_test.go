package reconcile

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/remote/s3fake"
)

// Tests of what the independent review of step 13a found: written from its
// findings and the mutations that survived the first tests.

// noise returns n bytes that do not compress, the same for the same seed.
func noise(seed uint64, n int) string {
	r := rand.New(rand.NewPCG(seed, 13))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return string(b)
}

// A content two files of a pass hold is fetched once, though the second is
// far past the first one's window: its fetch is kept until the last job of
// the pass that takes it (found by the review: it was fetched again).
func TestAContentHeldPastItsWindowIsFetchedOnce(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for i := range 40 {
		content := fmt.Sprintf("content %d %s\n", i, strings.Repeat("y", 300+i))
		if i == 0 || i == 39 {
			content = "held by the first and the last\n"
		}
		laptop.put(t, fmt.Sprintf("f/file-%04d.txt", i), content)
	}
	laptop.cycle(t)
	slow := newLatentBlobs(pc.Remote, 5*time.Millisecond)
	pc.Remote = slow
	r := pc.cycle(t)
	if len(r.Written) != 40 {
		t.Fatalf("wrote %d of 40", len(r.Written))
	}
	for name, n := range slow.byName {
		if n != 1 {
			t.Errorf("%s fetched %d times in one pass", name, n)
		}
	}
	same(t, laptop, pc)
	if left := tempsIn(t, pc.State); len(left) > 0 {
		t.Errorf("temps left: %v", left)
	}
}

// The bytes fetched ahead stay within the budget: with room for 3 blobs of
// contents that do not compress, no more than 3 are under way at once.
func TestBytesFetchedAheadStayWithinTheBudget(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	const size = 1 << 20
	for i := range 12 {
		laptop.put(t, fmt.Sprintf("f/file-%04d.bin", i), noise(uint64(i), size))
	}
	laptop.cycle(t)
	slow := newLatentBlobs(pc.Remote, 20*time.Millisecond)
	pc.Remote = slow
	p := pc.policy()
	p.fetchGets = 16
	p.fetchBytes = 3 * ledger.SealedLimitV2(size)
	r, err := WorkspaceCycle(ctx, pc.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Written) != 12 {
		t.Fatalf("wrote %d of 12", len(r.Written))
	}
	if most := slow.most.Load(); most > 3 {
		t.Errorf("%d gets at once with room for 3", most)
	}
	same(t, laptop, pc)
}

// The look ahead goes on through a pass: what a blob held is freed once its
// file is written, so a budget for 3 keeps blobs fetched ahead to the end.
// Counted as the temps waiting at each write, which a slower writer only
// makes more of (gets at once would count fewer on a loaded machine).
func TestTheLookAheadKeepsGoingThroughAPass(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	const size = 256 << 10
	for i := range 30 {
		laptop.put(t, fmt.Sprintf("f/file-%04d.bin", i), noise(uint64(100+i), size))
	}
	laptop.cycle(t)
	pc.Remote = newLatentBlobs(pc.Remote, 10*time.Millisecond)
	p := pc.policy()
	p.fetchGets = 16
	p.fetchBytes = 3 * ledger.SealedLimitV2(size)
	var mu sync.Mutex
	var waiting []int
	count := func(step string) error {
		if step == "write" {
			n := len(tempsIn(t, pc.State))
			mu.Lock()
			waiting = append(waiting, n)
			mu.Unlock()
		}
		return nil
	}
	r, err := workspaceCycle(ctx, pc.Machine, p, count)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Written) != 30 {
		t.Fatalf("wrote %d of 30", len(r.Written))
	}
	if most := slices.Max(waiting[len(waiting)/2 : len(waiting)-3]); most < 2 {
		t.Errorf("%d blobs fetched ahead at most in the pass's second half: the look ahead stopped (%v)", most, waiting)
	}
	same(t, laptop, pc)
}

// With no answer to slow down, the gets at once stay at their most.
func TestGetsStayAtTheirMostWithNoSlowDown(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	sent(t, laptop, 320, 32, false)
	// Each get long enough that the windows fill under any load: gets at
	// once are then the gate's, not the writers' pace.
	slow := newLatentBlobs(pc.Remote, 150*time.Millisecond)
	pc.Remote = slow
	r := pc.cycle(t)
	if len(r.Written) != 320 {
		t.Fatalf("wrote %d of 320", len(r.Written))
	}
	if most := slices.Max(slow.atOnce[len(slow.atOnce)/4 : 3*len(slow.atOnce)/4]); most < fetchGets/2 {
		t.Errorf("%d gets at once mid-pass, with no slow-down and %d allowed", most, fetchGets)
	}
	same(t, laptop, pc)
}

// The look ahead takes a writer's jobs in order and stops at the first whose
// blob finds no room: none past it is fetched before it.
func TestTheLookAheadStopsInOrder(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for i := range 20 {
		size := 1 << 10
		if i == 3 {
			size = 300 << 10 // larger than the whole budget
		}
		laptop.put(t, fmt.Sprintf("f/file-%04d.bin", i), noise(uint64(200+i), size))
	}
	laptop.cycle(t)
	slow := newLatentBlobs(pc.Remote, 20*time.Millisecond)
	pc.Remote = slow
	p := pc.policy()
	p.fetchGets = 16
	p.fetchBytes = 3 * ledger.SealedLimitV2(1<<10)
	r, err := WorkspaceCycle(ctx, pc.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Written) != 20 {
		t.Fatalf("wrote %d of 20", len(r.Written))
	}
	big := -1
	for k, name := range slow.order {
		if slow.sizes[name] > 100<<10 {
			big = k
		}
	}
	if big < 0 {
		t.Fatal("the large blob was not fetched")
	}
	if big > 3 {
		t.Errorf("%d gets started before the large blob's, the 4th file: the look ahead went past it", big)
	}
	same(t, laptop, pc)
}

// countedSlowDowns is a remote's count of answers that said to slow down.
type countedSlowDowns struct{ n atomic.Uint64 }

func (c *countedSlowDowns) Throttled() uint64 { return c.n.Load() }

// The gets at once are halved each time the remote said to slow down since
// the last get, down to fetchGetsLeast, and given back one each
// fetchGrowAfter gets it did not, up to where they started (found by the
// review: a burst of 503 left a whole pass at 4). Counted on the gate, not
// timed: a pass's tail has few gets at once whatever the gate allows.
func TestTheGetsAreHalvedAndGivenBack(t *testing.T) {
	t.Parallel()
	slow := &countedSlowDowns{}
	f := &fetches{gets: newGate(fetchGets), throttle: slow}
	size := func() int {
		f.gets.mu.Lock()
		defer f.gets.mu.Unlock()
		return f.gets.size
	}
	slow.n.Add(1)
	f.paced()
	if got := size(); got != fetchGets/2 {
		t.Errorf("after a slow-down the gate is %d, want %d", got, fetchGets/2)
	}
	slow.n.Add(3) // three answers since the last get: halved once
	f.paced()
	if got := size(); got != fetchGets/4 {
		t.Errorf("after three more the gate is %d, want %d", got, fetchGets/4)
	}
	for range 5 {
		slow.n.Add(1)
		f.paced()
	}
	if got := size(); got != fetchGetsLeast {
		t.Errorf("after many the gate is %d, want its least %d", got, fetchGetsLeast)
	}
	for range fetchGrowAfter - 1 {
		f.paced()
	}
	if got := size(); got != fetchGetsLeast {
		t.Errorf("the gate grew to %d before %d calm gets", got, fetchGrowAfter)
	}
	f.paced()
	if got := size(); got != fetchGetsLeast+1 {
		t.Errorf("after %d calm gets the gate is %d, want one more", fetchGrowAfter, got)
	}
	for range fetchGrowAfter * fetchGets {
		f.paced()
	}
	if got := size(); got != fetchGets {
		t.Errorf("long calm, the gate is %d, want back to %d and no more", got, fetchGets)
	}
	slow.n.Add(1)
	f.paced()
	if got := size(); got != fetchGets/2 {
		t.Errorf("a slow-down after the calm leaves the gate at %d, want %d", got, fetchGets/2)
	}
}

// A served remote says how many requests it serves at once, 16, and answers
// 503 past them; a cycle fetching from it stays at three fourths of that,
// and is answered no 503 (found by the review: 32 gets refused past 16 gave
// up and stopped the cycle).
func TestAServedRemoteIsKeptUnderWhatItServes(t *testing.T) {
	t.Parallel()
	srv := s3fake.New(t)
	var inFlight, most, refused atomic.Int32
	var counting atomic.Bool
	srv.Fault = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		w.Header().Set(remote.AtOnceHeader, "16")
		if r.Method != http.MethodGet || !strings.Contains(r.URL.Path, "/blobs/") || !counting.Load() {
			return false
		}
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		if n > 16 {
			refused.Add(1)
			w.Header().Set("Retry-After", "1")
			s3fake.WriteError(w, http.StatusServiceUnavailable, "SlowDown")
			return true
		}
		raise(&most, n)
		// Long enough that the windows fill past 16 under any load, as
		// they would without the cap.
		time.Sleep(150 * time.Millisecond)
		return false
	}
	open := func() remote.Remote {
		r, err := remote.OpenS3(remote.S3Config{Endpoint: srv.URL, Bucket: s3fake.Bucket, KeyID: s3fake.KeyID, Prefix: "w1/"}, s3fake.Secret, srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a := Machine{Remote: open(), Identity: newIdentity(t), State: t.TempDir(), Class: ledger.Workspace}
	b := Machine{Remote: open(), Identity: newIdentity(t), State: t.TempDir(), Class: ledger.Workspace}
	if err := Init(ctx, a); err != nil {
		t.Fatal(err)
	}
	enroll(t, a, b)
	laptop, pc := markedStation(t, a), markedStation(t, b)
	sent(t, laptop, 120, 3, false)
	counting.Store(true)
	r := pc.cycle(t)
	if len(r.Written) != 120 {
		t.Fatalf("wrote %d of 120", len(r.Written))
	}
	if n := refused.Load(); n > 0 {
		t.Errorf("%d gets refused by a remote serving 16 at once", n)
	}
	if m := most.Load(); m > 12 {
		t.Errorf("%d gets at once at a remote serving 16, want 12 at most", m)
	}
	if got := strconv.Itoa(pc.Remote.(*remote.S3).AtOnce()); got != "16" {
		t.Errorf("the client took the remote to serve %s at once", got)
	}
	same(t, laptop, pc)
}

// What the fetches hold is accounted for exactly: a writer's look ahead and
// heads over a pass of 60 jobs, some sharing blobs, never hold more than the
// budget, never less than nothing, fetch each blob once, and end holding
// nothing, with no fetch left (found by the review: mutations of the
// accounting survived the tests that time the gets).
func TestWhatTheFetchesHoldIsAccountedForExactly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var mu sync.Mutex
	fetched := map[string]int{}
	sealed := func(blob string) int64 { // a blob seals to less than the most its size may
		var k int64
		_, _ = fmt.Sscanf(blob, "b%d", &k)
		return 1000 + k*997%150000
	}
	stub := func(_ context.Context, blob string, _ int64) (string, int64, error) {
		mu.Lock()
		fetched[blob]++
		mu.Unlock()
		f, err := os.CreateTemp(dir, "fetch-*")
		if err != nil {
			return "", 0, err
		}
		_ = f.Close()
		return f.Name(), sealed(blob), nil
	}
	var jobs []wjob
	needs := map[string]int{}
	for i := range 60 {
		blob := fmt.Sprintf("b%d", i%41)
		jobs = append(jobs, wjob{path: fmt.Sprintf("f/%02d", i), v: Version{Blob: blob, Size: sealed(blob)}})
		needs[blob]++
	}
	const budget = 400_000
	f := &fetches{ctx: ctx, limit: 64 << 20, budget: budget, gets: newGate(4), needs: needs,
		byBlob: map[string]*blobFetch{}, fetch: stub}
	check := func(when string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.held > budget || f.held < 0 {
			t.Fatalf("%s: %d held, budget %d", when, f.held, budget)
		}
	}
	next := 0
	for i, j := range jobs {
		for next = max(next, i); next < len(jobs) && next < i+6; next++ {
			if !f.ahead(jobs[next]) {
				break
			}
			check("after a look ahead")
		}
		e := f.take(j, true)
		<-e.done
		if e.err != nil {
			t.Fatal(e.err)
		}
		check("after a fetch")
		f.release(e)
		check("after a release")
		if i == 20 {
			// A copy from a file here that changed is fetched instead
			// (do's fallback): b5, whose second job (46) is still to come,
			// is taken once more than counted, and let go.
			x := f.take(wjob{path: "elsewhere", v: Version{Blob: "b5", Size: sealed("b5")}}, false)
			<-x.done
			f.release(x)
			check("after a fetch not counted")
		}
	}
	f.mu.Lock()
	held, left := f.held, len(f.byBlob)
	f.mu.Unlock()
	if held != 0 || left != 0 {
		t.Errorf("a pass ended holding %d bytes and %d fetches", held, left)
	}
	f.close()
	for blob, n := range fetched {
		if n != 1 {
			t.Errorf("%s fetched %d times", blob, n)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("%d temps left", len(entries))
	}
}
