package reconcile

import (
	"cmp"
	"context"
	"os"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Fetching ahead while writing (design, step 13, 13a and its revision R1 to
// R5). A get from R2 takes about 245 ms whatever the number at once, and
// gets a second grow with them up to 32 (measured on both machines; at 64
// fewer); writing a file here takes a few milliseconds. A writer that
// fetched each content when it reached it waited for the network nearly all
// the time: a folder of thousands of files went at 2 to 3 a second. So each
// writer has the blobs of its next jobs fetched while it writes, every
// writer's fetches sharing a number of gets at once and a number of bytes
// held, and each content fetched once in a pass, whatever the jobs that want
// it. A writer still writes its jobs in order, each folder by one writer.

// fetchWindow is how many jobs from the one it writes a writer has fetched
// ahead: at about 245 ms a get and 20 ms a write, some 13 keep it busy.
const fetchWindow = 16

// fetchBytes is the most sealed bytes fetched ahead and not yet written,
// counted for each blob by the most its content's size may seal to until it
// is fetched. A writer's next job is never held by it: one larger than what
// is left is fetched when the writer reaches it, as memory's read-ahead
// does past its budget.
const fetchBytes = 64 << 20

// fetchGets is how many gets of blobs a pass makes at once: the knee
// measured on both machines. A remote that says how many requests it serves
// at once (a served remote: 16) is kept to three fourths of it, room left
// for the puts and records of the machines it serves. A remote that answers
// that it is busy halves it, down to fetchGetsLeast, and each fetchGrowAfter
// gets with no such answer since give one back, up to where it started:
// found by the independent review, a burst of 503 from R2 left a whole pass
// at 4.
const (
	fetchGets      = 32
	fetchGetsLeast = 4
	fetchGrowAfter = 16
)

// gate lets a number of holders in at once, a number that shrinks and grows
// back.
type gate struct {
	tokens chan struct{} // its capacity is the most the gate may be
	mu     sync.Mutex
	size   int
	owed   int // tokens to drop as they come back, the gate shrunk
}

func newGate(n int) *gate {
	g := &gate{tokens: make(chan struct{}, n), size: n}
	for range n {
		g.tokens <- struct{}{}
	}
	return g
}

// acquire waits for a token, or for ctx: a token had once ctx ended is
// given back, so nothing starts after it.
func (g *gate) acquire(ctx context.Context) error {
	select {
	case <-g.tokens:
		if err := ctx.Err(); err != nil {
			g.release()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// release gives a token back, or drops it when the gate shrunk.
func (g *gate) release() {
	g.mu.Lock()
	if g.owed > 0 {
		g.owed--
		g.mu.Unlock()
		return
	}
	g.mu.Unlock()
	g.tokens <- struct{}{}
}

// halve shrinks the gate to half, not below least: the tokens free now go
// at once, the others as they come back.
func (g *gate) halve(least int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	target := max(least, g.size/2)
	g.owed += g.size - target
	g.size = target
	for g.owed > 0 {
		select {
		case <-g.tokens:
			g.owed--
		default:
			return
		}
	}
}

// grow lets one more in, up to the gate's most: a token owed is kept, or
// one is made.
func (g *gate) grow() {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case g.owed > 0:
		g.owed--
		g.size++
	case g.size < cap(g.tokens):
		// Never more tokens than the channel holds: a send that would
		// wait, under the lock, is not made.
		select {
		case g.tokens <- struct{}{}:
			g.size++
		default:
		}
	}
}

// throttler is a remote that counts the times it was told to slow down
// (429, 503): the S3 client.
type throttler interface {
	Throttled() uint64
}

// atOncer is a remote that may have said how many requests it serves at
// once: the S3 client, of a served remote.
type atOncer interface {
	AtOnce() int
}

// blobFetch is one blob's fetch in a pass, shared by the jobs that want it.
type blobFetch struct {
	blob     string
	done     chan struct{} // closed once path and err are set
	path     string        // the temp holding the sealed blob
	err      error
	reserved int64 // the bytes it holds of fetchBytes
	refs     int   // the jobs that want it and have not let it go
}

// fetches are a pass's fetches of blobs, ahead of the writers.
type fetches struct {
	s        *session
	ctx      context.Context
	limit    int64 // the most bytes a content may hold
	budget   int64
	gets     *gate
	throttle throttler
	seen     atomic.Uint64 // the remote's count of slow-downs last acted on
	// fetch fetches a blob into a temp: the session's fetchBlob, or a
	// test's.
	fetch func(ctx context.Context, blob string, limit int64) (string, int64, error)
	// answered is told what the remote did with each fetch (wunavail.go);
	// stopped tells whether the cycle stopped (late): a fetch whose turn
	// comes then gets nothing, untried.
	answered func(error)
	stopped  func() bool
	calm     atomic.Int64 // gets ended since the last slow-down acted on
	// needs is, for each blob, how many jobs of the pass take it from its
	// blob (needsBlob): its fetch is kept until the last of them took it,
	// so each content is fetched once in a pass (found by the independent
	// review: one let go by the jobs of a window was fetched again by a
	// later job).
	needs map[string]int

	mu     sync.Mutex
	held   int64
	byBlob map[string]*blobFetch
	wg     sync.WaitGroup
}

func (c *wrun) newFetches(ctx context.Context, needs map[string]int) *fetches {
	most := cmp.Or(c.p.fetchGets, fetchGets)
	if a, ok := c.s.m.Remote.(atOncer); ok && a.AtOnce() > 0 {
		most = min(most, max(fetchGetsLeast, a.AtOnce()*3/4))
	}
	f := &fetches{s: c.s, ctx: ctx, limit: c.p.BlobLimit, budget: fetchBytes, gets: newGate(most),
		needs: needs, byBlob: map[string]*blobFetch{}, fetch: c.s.fetchBlob, answered: c.answered,
		stopped: c.late}
	if c.p.fetchBytes > 0 {
		f.budget = c.p.fetchBytes
	}
	if t, ok := c.s.m.Remote.(throttler); ok {
		f.throttle = t
		f.seen.Store(t.Throttled())
	}
	return f
}

// needsBlob tells whether job j's content comes from its blob, as content
// would have it: not a removal, nor a content a merge's file or a file here
// holds (read when written, never ahead: their handles are not held).
func (c *wrun) needsBlob(j wjob, local map[string]string) bool {
	if j.v.Content == "" {
		return false
	}
	if _, ok := c.mergedFiles[j.v.Content]; ok && local != nil {
		return false
	}
	_, ok := local[j.v.Content]
	return !ok
}

// newFetch is the fetch of blob, wanted by the jobs needs counts, and by
// one more not counted there.
func (f *fetches) newFetch(blob string, uncounted bool) *blobFetch {
	refs := f.needs[blob]
	if uncounted || refs == 0 {
		refs++
	}
	return &blobFetch{blob: blob, done: make(chan struct{}), refs: refs}
}

// ahead has j's blob fetched for it, unless the bytes held leave no room:
// then it tells so, and the writer's look ahead stops there, in order. A
// blob already fetched, or under way, is j's too.
func (f *fetches) ahead(j wjob) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.byBlob[j.v.Blob]; ok {
		return true
	}
	need := ledger.SealedLimitV2(j.v.Size)
	if f.held+need > f.budget {
		return false
	}
	f.held += need
	e := f.newFetch(j.v.Blob, false)
	e.reserved = need
	f.byBlob[e.blob] = e
	f.start(e)
	return true
}

// take returns j's blob's fetch, for the writer that has reached j, which
// waits for its done: counted means j is one of the jobs needs counts for
// its blob; one that is not (a copy from a file here that changed, fetched
// instead) wants it once more. One no fetch has started is started now,
// held by no bytes of the budget.
func (f *fetches) take(j wjob, counted bool) *blobFetch {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.byBlob[j.v.Blob]
	switch {
	case !ok:
		e = f.newFetch(j.v.Blob, !counted)
		f.byBlob[e.blob] = e
		f.start(e)
	case !counted:
		e.refs++
	}
	return e
}

// start fetches e's blob into a temp.
func (f *fetches) start(e *blobFetch) {
	f.wg.Go(func() {
		defer close(e.done)
		var path string
		var n int64
		err := f.gets.acquire(f.ctx)
		if err == nil && f.stopped != nil && f.stopped() {
			// The cycle gave out, or reached its deadline, while this
			// waited its turn: no writer will take what it would get (found
			// with a remote down: every queued fetch still got).
			f.gets.release()
			err = errUntried
		} else if err == nil {
			path, n, err = f.fetch(f.ctx, e.blob, f.limit)
			f.gets.release()
			f.paced()
			err = asUntried(f.ctx, err)
			if f.answered != nil {
				f.answered(err)
			}
		}
		// A fetch still waiting its turn at the hard deadline is untried
		// too, not a failure that stops the cycle (found by the independent
		// review of step 13b).
		err = asUntried(f.ctx, err)
		f.mu.Lock()
		defer f.mu.Unlock()
		e.path, e.err = path, err
		if err == nil && e.reserved > 0 {
			f.held += n - e.reserved
			e.reserved = n
		}
	})
}

// paced halves the gets at once when the remote said to slow down since the
// last time it was acted on, and gives one back each fetchGrowAfter gets it
// did not.
func (f *fetches) paced() {
	if f.throttle == nil {
		return
	}
	now := f.throttle.Throttled()
	for {
		last := f.seen.Load()
		if now <= last {
			break
		}
		if f.seen.CompareAndSwap(last, now) {
			f.calm.Store(0)
			f.gets.halve(fetchGetsLeast)
			return
		}
	}
	if f.calm.Add(1)%fetchGrowAfter == 0 {
		f.gets.grow()
	}
}

// release lets go of e for one job: the last removes its temp and frees its
// bytes.
func (f *fetches) release(e *blobFetch) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e.refs--
	if e.refs > 0 {
		return
	}
	delete(f.byBlob, e.blob)
	f.held -= e.reserved
	if e.path != "" {
		_ = os.Remove(e.path)
	}
}

// close waits for every fetch, the pass's context ended, and removes what
// no job took: no get or temp outlives the pass.
func (f *fetches) close() {
	f.wg.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range f.byBlob {
		if e.path != "" {
			_ = os.Remove(e.path)
		}
	}
	f.byBlob = nil
	f.held = 0
}

// queuesByLoad puts jobs in n queues, each folder in one, by its fold (a
// writer keeps a folder's listing true to its own writes only): folders by
// their number of jobs, largest first, each to the queue with fewest jobs so
// far, ties to the first queue and by folder. Jobs keep their order in a
// queue. A hash of the folder made the longest of the real first
// synchronization's 8 queues 1.91 times an even share.
func queuesByLoad(jobs []wjob, n int) [][]wjob {
	count := map[string]int{}
	var folders []string
	for _, j := range jobs {
		if j.skip {
			continue
		}
		k := workspace.Fold(j.dir)
		if count[k] == 0 {
			folders = append(folders, k)
		}
		count[k]++
	}
	slices.SortFunc(folders, func(a, b string) int {
		if c := cmp.Compare(count[b], count[a]); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	load := make([]int, n)
	at := make(map[string]int, len(folders))
	for _, k := range folders {
		i := 0
		for q := range load {
			if load[q] < load[i] {
				i = q
			}
		}
		at[k] = i
		load[i] += count[k]
	}
	queues := make([][]wjob, n)
	for _, j := range jobs {
		if j.skip {
			continue
		}
		i := at[workspace.Fold(j.dir)]
		queues[i] = append(queues[i], j)
	}
	return queues
}
