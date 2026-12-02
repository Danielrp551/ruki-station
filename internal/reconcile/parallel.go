package reconcile

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/Danielrp551/ruki-station/internal/ledger"
)

// parallelism is how many blobs a cycle stores, or reads ahead, at once.
// Over the internet each waits a round trip: a put to R2 took about 0.67 s
// (step 4), so a first publish of 1,386 files one after another took about
// 15 minutes. Eight is as many connections as the S3 client keeps open to a
// host (MaxIdleConnsPerHost), and half of what a served remote takes at once.
const parallelism = 8

// readAhead is how many paths a cycle reads the content of before writing
// them.
const readAhead = 64

// aheadBytes is the most sealed bytes a cycle reads ahead of writing, past
// what it holds in its cache. A blob may expand to 64 MiB: found by the
// independent review, a window of blobs that large held up to 4 GiB more.
// Past it, a window's blobs are read when written, one at a time.
const aheadBytes = 32 << 20

// read is what reading a blob from the remote returned.
type read struct {
	sealed []byte
	err    error
}

// readAheadOf reads, several at once, what writing paths, or saying what
// writing them would do, reads one at a time otherwise: for the head of each
// path this machine can hold, its content from this machine's store into the
// cache, or else its blob from the remote, once for each content. What a
// remote read returns, bytes or error, is kept for content, which opens and
// checks it and says what is wrong as it did reading it then. What was read
// ahead before is dropped.
func (c *run) readAheadOf(ctx context.Context, paths []string) {
	s := c.s
	c.ahead = map[string]read{}
	var blobs []string
	seen := map[string]bool{}
	for _, path := range paths {
		if _, err := c.tree.Locate(path); err != nil {
			continue
		}
		id := s.graph.Heads(path)[0]
		if _, ok := c.cache[id]; ok {
			continue
		}
		v, ok := s.graph.Version(id)
		if !ok || v.Content == "" || seen[v.Content] {
			continue
		}
		if data, ok := s.objects().get(v.Content); ok {
			c.cache[id] = data
			continue
		}
		seen[v.Content] = true
		blobs = append(blobs, v.Blob)
	}
	budget := c.p.aheadBytes
	if budget <= 0 {
		budget = aheadBytes
	}
	var held atomic.Int64
	got := make([]*read, len(blobs))
	limit := ledger.SealedLimit(c.p.BlobLimit)
	_ = each(ctx, len(blobs), parallelism, func(ctx context.Context, k int) error {
		if held.Load() >= budget {
			return nil // read when written
		}
		sealed, err := s.m.Remote.Get(ctx, blobs[k], limit)
		held.Add(int64(len(sealed)))
		got[k] = &read{sealed, err}
		return nil
	})
	for k, blob := range blobs {
		if got[k] != nil {
			c.ahead[blob] = *got[k]
		}
	}
}

// get returns blob from what was read ahead, or else reads it. What it
// returns from there it lets go of, but for an error: the next path to want
// the blob reads it again, as it did before reading ahead; and when only
// saying what a cycle would do, which keeps no copy, for the bytes.
func (c *run) get(ctx context.Context, blob string) ([]byte, error) {
	if r, ok := c.ahead[blob]; ok {
		if r.err != nil || !c.preview {
			delete(c.ahead, blob)
		}
		return r.sealed, r.err
	}
	return c.s.m.Remote.Get(ctx, blob, ledger.SealedLimit(c.p.BlobLimit))
}

// steps takes the steps calls made at once report to a cycle's crash hook,
// one at a time. In the tests the hook can crash the cycle: from then on no
// step counts as done, and every call says that crash, so that whichever
// call returns first, the cycle stops with it. Found by the independent
// review: a call that said another error first stopped the cycle with that.
type steps struct {
	mu      sync.Mutex
	crash   func(step string) error
	crashed error
}

func (s *steps) step(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.crashed == nil {
		s.crashed = s.crash(name)
	}
	return s.crashed
}

// each calls do for every i in [0, n), at most limit at once, and returns
// the first error. After an error, or once ctx is done, no call is begun
// whose context is done by then, and the context the calls under way were
// given is cancelled; each returns once they are all done.
func each(ctx context.Context, n, limit int, do func(context.Context, int) error) error {
	inner, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg    sync.WaitGroup
		once  sync.Once
		first error
	)
	slots := make(chan struct{}, limit)
	for i := range n {
		select {
		case slots <- struct{}{}:
		case <-inner.Done():
		}
		if inner.Err() != nil {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			if inner.Err() != nil {
				return
			}
			if err := do(inner, i); err != nil {
				once.Do(func() {
					first = err
					cancel()
				})
			}
		})
	}
	wg.Wait()
	if first != nil {
		return first
	}
	return ctx.Err()
}
