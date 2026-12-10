package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/remote/s3fake"
)

// openFake opens a remote on a fake bucket, its waits between tries cut to
// nothing.
func openFake(t *testing.T, f *s3fake.Server, prefix string) *S3 {
	t.Helper()
	s, err := OpenS3(S3Config{Endpoint: f.URL, Bucket: s3fake.Bucket, Prefix: prefix, KeyID: s3fake.KeyID}, s3fake.Secret, f.Client())
	if err != nil {
		t.Fatal(err)
	}
	s.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	return s
}

// raw answers a request with exactly the bytes given, then closes the
// connection: for answers net/http would not write, as a body with no
// length that ends early.
func raw(t *testing.T, w http.ResponseWriter, answer string) {
	t.Helper()
	conn, buf, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = conn.Close() }()
	_, _ = buf.WriteString(answer)
	_ = buf.Flush()
}

func TestS3UnderAPrefixSeesNothingBeside(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	s := openFake(t, f, "team/a/")
	f.Plant("team/b/format", []byte("theirs"))
	f.Plant("team/ab/logs/m1/1", []byte("theirs"))
	f.Plant("format", []byte("theirs"))
	if err := s.Put(t.Context(), "format", []byte("ours")); err != nil {
		t.Fatal(err)
	}
	if got, err := s.List(t.Context(), ""); err != nil || !slices.Equal(got, []string{"format"}) {
		t.Errorf("List = %v, %v; want only its own", got, err)
	}
	if got, err := s.Get(t.Context(), "format", 10); err != nil || string(got) != "ours" {
		t.Errorf("Get(format) = %q, %v", got, err)
	}
}

// Failures a later try may not meet are tried again, the waits growing;
// the rest are not; and a failure that lasts is returned.
func TestS3RetriesWhatMaySucceed(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		status    int
		code      string
		failures  int64
		succeeds  bool
		wantTries int64
	}{
		{http.StatusServiceUnavailable, "ServiceUnavailable", 2, true, 3},
		{http.StatusInternalServerError, "InternalError", 3, true, 4},
		{http.StatusTooManyRequests, "SlowDown", 1, true, 2},
		{http.StatusConflict, "ConditionalRequestConflict", 1, true, 2},
		{http.StatusBadRequest, "RequestTimeout", 1, true, 2},
		{520, "", 1, true, 2}, // Cloudflare's own
		{http.StatusInternalServerError, "InternalError", 100, false, attempts},
		{http.StatusServiceUnavailable, "SlowDown", 100, false, attempts},
		{http.StatusServiceUnavailable, "ServiceUnavailable", 100, false, attempts},
		{http.StatusNotImplemented, "NotImplemented", 100, false, 1},
		{http.StatusForbidden, "AccessDenied", 100, false, 1},
		{http.StatusBadRequest, "InvalidArgument", 100, false, 1},
	} {
		f := s3fake.New(t)
		s := openFake(t, f, "")
		var waits []time.Duration
		s.sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
		var seen atomic.Int64
		f.Fault = func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
			if seen.Add(1) <= c.failures {
				s3fake.WriteError(w, c.status, c.code)
				return true
			}
			return false
		}
		err := s.Put(t.Context(), "format", []byte("1\n"))
		if (err == nil) != c.succeeds {
			t.Errorf("%d %s %d times: Put = %v, want success %v", c.status, c.code, c.failures, err, c.succeeds)
		}
		if got := f.Requests(); got != c.wantTries {
			t.Errorf("%d %s: %d requests, want %d", c.status, c.code, got, c.wantTries)
		}
		// Answers that say to slow down are counted, for a reader fetching
		// many at once to lower how many (step 13, 13a); others are not.
		var slowed uint64
		if c.status == http.StatusTooManyRequests || c.status == http.StatusServiceUnavailable {
			slowed = uint64(min(c.failures, c.wantTries))
		}
		if got := s.Throttled(); got != slowed {
			t.Errorf("%d %s: %d answers counted as saying to slow down, want %d", c.status, c.code, got, slowed)
		}
		// A put's waits: a step that doubles from backoff, or from
		// slowBackoff after a 429 or a 503, never under a second (R2 takes
		// one write a second to a name), and a draw of up to the step again
		// (step 13, 13b).
		base := backoff
		if slowed > 0 {
			base = slowBackoff
		}
		for i, w := range waits {
			if step := max(putSpacing, base<<i); w < step || w >= 2*step {
				t.Errorf("%d %s: wait %d was %v, want %v to under %v", c.status, c.code, i, w, step, 2*step)
			}
		}
		if !c.succeeds && c.wantTries == attempts && (!strings.Contains(fmt.Sprint(err), "gave up") || !errors.Is(err, ErrUnavailable)) {
			t.Errorf("a failure that lasts = %v, want it said that it gave up, as ErrUnavailable", err)
		}
		if !c.succeeds && c.wantTries < attempts && errors.Is(err, ErrUnavailable) {
			t.Errorf("a failure no try may mend = %v, said as ErrUnavailable", err)
		}
		// Slowed down is a 429, or a 503 that says SlowDown: R2's
		// ServiceUnavailable is the remote down, not busy.
		want := c.status == http.StatusTooManyRequests || c.status == http.StatusServiceUnavailable && c.code == "SlowDown"
		if !c.succeeds && c.wantTries == attempts && SlowedDown(err) != want {
			t.Errorf("%d %s: a failure that lasts said slowed down %v, want %v", c.status, c.code, SlowedDown(err), want)
		}
	}
}

// A get's waits: a step that doubles from backoff, and a draw of up to the
// step again, with no floor: the spacing of puts is a put's.
func TestS3GetWaitsDoubleWithADraw(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	s := openFake(t, f, "")
	var waits []time.Duration
	s.sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	f.Fault = func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		s3fake.WriteError(w, http.StatusInternalServerError, "InternalError")
		return true
	}
	for range 50 {
		_, err := s.Get(t.Context(), "format", 10)
		if !errors.Is(err, ErrUnavailable) || SlowedDown(err) {
			t.Fatalf("a get the remote never served = %v, want ErrUnavailable, not slowed down", err)
		}
	}
	least, most := map[int]time.Duration{}, map[int]time.Duration{}
	for k, w := range waits {
		i := k % (attempts - 1)
		if step := backoff << i; w < step || w >= 2*step {
			t.Errorf("wait %d was %v, want %v to under %v", i, w, step, 2*step)
		}
		if least[i] == 0 || w < least[i] {
			least[i] = w
		}
		most[i] = max(most[i], w)
	}
	for i := range attempts - 1 {
		if least[i] == most[i] {
			t.Errorf("wait %d was %v in all 50 gets: no draw", i, least[i])
		}
	}
}

// After a 503, a get's step doubles from slowBackoff, not backoff: a busy or
// troubled remote is given longer.
func TestS3WaitsLongerAfterAnAnswerToSlowDown(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	s := openFake(t, f, "")
	var waits []time.Duration
	s.sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	f.Fault = func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		s3fake.WriteError(w, http.StatusServiceUnavailable, "SlowDown")
		return true
	}
	for range 20 {
		if _, err := s.Get(t.Context(), "format", 10); !errors.Is(err, ErrUnavailable) || !SlowedDown(err) {
			t.Fatalf("a get answered 503 SlowDown every time = %v, want ErrUnavailable, slowed down", err)
		}
	}
	for k, w := range waits {
		i := k % (attempts - 1)
		if step := slowBackoff << i; w < step || w >= 2*step {
			t.Errorf("wait %d after an answer to slow down was %v, want %v to under %v", i, w, step, 2*step)
		}
	}
}

// A cancelled wait between tries stops the request at once.
func TestS3StopsRetryingWhenCancelled(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	s := openFake(t, f, "")
	f.Fault = func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		s3fake.WriteError(w, http.StatusServiceUnavailable, "ServiceUnavailable")
		return true
	}
	ctx, cancel := context.WithCancel(t.Context())
	s.sleep = func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() }
	if err := s.Put(ctx, "format", []byte("1\n")); !errors.Is(err, context.Canceled) {
		t.Errorf("Put cancelled while waiting = %v, want context.Canceled", err)
	}
	if got := f.Requests(); got != 1 {
		t.Errorf("%d requests, want 1", got)
	}
}

// Found by the independent review: a connection that stops moving, in an
// answer or in an upload, held the request, and a cycle with it, for good.
// An attempt that moves no byte for the stall time is cut and tried again,
// and the request fails in bounded time.
func TestS3AStalledConnectionIsCut(t *testing.T) {
	t.Parallel()
	// Closing a test server waits for its handlers; release lets the stalled
	// ones go, so it is registered after the servers, to run before them.
	release := make(chan struct{})
	f := s3fake.New(t)
	f.Plant("blobs/m1/x", bytes.Repeat([]byte("x"), 1000))
	f.Fault = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method != http.MethodGet {
			return false
		}
		if strings.HasSuffix(r.URL.Path, "/silent") { // takes the request, never answers
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return true
		}
		w.Header().Set("Content-Range", "bytes 0-999/1000")
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("xxxx"))
		w.(http.Flusher).Flush()
		select { // and nothing more
		case <-release:
		case <-r.Context().Done():
		}
		return true
	}
	s := openFake(t, f, "")
	s.stall = 150 * time.Millisecond
	began := time.Now()
	_, err := s.Get(t.Context(), "blobs/m1/x", 1<<20)
	if err == nil || !errors.Is(err, errStalled) {
		t.Errorf("a get whose answer stalls = %v, want errStalled", err)
	}
	if took := time.Since(began); took > 20*time.Second {
		t.Errorf("the stalled get took %v", took)
	}

	// No answer at all: cut by the watchdog, well before the transport's
	// minute of waiting for headers.
	began = time.Now()
	_, err = s.Get(t.Context(), "blobs/m1/silent", 100)
	if err == nil || !errors.Is(err, errStalled) {
		t.Errorf("a get never answered = %v, want errStalled", err)
	}
	if took := time.Since(began); took > 20*time.Second {
		t.Errorf("the unanswered get took %v", took)
	}

	// An upload the service stops reading.
	sink := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(sink.Close)
	t.Cleanup(func() { close(release) })
	s2, err := OpenS3(S3Config{Endpoint: sink.URL, Bucket: s3fake.Bucket, KeyID: s3fake.KeyID}, s3fake.Secret, nil)
	if err != nil {
		t.Fatal(err)
	}
	s2.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	s2.stall = 150 * time.Millisecond
	began = time.Now()
	err = s2.Put(t.Context(), "blobs/m1/big", bytes.Repeat([]byte("y"), 64<<20))
	if err == nil || !errors.Is(err, errStalled) {
		t.Errorf("a put the service stops reading = %v, want errStalled", err)
	}
	if took := time.Since(began); took > 30*time.Second {
		t.Errorf("the stalled put took %v", took)
	}
}

// A connection that moves slowly but steadily is not cut.
func TestS3ASlowConnectionIsNotCut(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	f.Fault = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method != http.MethodGet {
			return false
		}
		w.Header().Set("Content-Range", "bytes 0-9/10")
		w.Header().Set("Content-Length", "10")
		w.WriteHeader(http.StatusPartialContent)
		for range 10 {
			time.Sleep(40 * time.Millisecond)
			_, _ = w.Write([]byte("z"))
			w.(http.Flusher).Flush()
		}
		return true
	}
	s := openFake(t, f, "")
	s.stall = 150 * time.Millisecond
	if got, err := s.Get(t.Context(), "blobs/m1/slow", 100); err != nil || string(got) != "zzzzzzzzzz" {
		t.Errorf("a slow, steady get = %q, %v", got, err)
	}
}

// The answer to a put is lost after the bucket stored it: the put is sent
// again and finds the name taken, by itself. Store, as every caller uses,
// counts the same bytes as stored.
func TestS3ALostAnswerToAPutIsSettled(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	s := openFake(t, f, "")
	var dropped atomic.Bool
	f.Fault = func(w http.ResponseWriter, r *http.Request, body []byte) bool {
		if r.Method != http.MethodPut || dropped.Swap(true) {
			return false
		}
		f.Serve(httptest.NewRecorder(), r, body)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return true
		}
		_ = conn.Close() // stored, and no answer
		return true
	}
	if err := Store(t.Context(), s, "logs/m1/000001", []byte("record")); err != nil {
		t.Fatalf("Store after a lost answer = %v", err)
	}
	if got, err := s.Get(t.Context(), "logs/m1/000001", 100); err != nil || string(got) != "record" {
		t.Errorf("the object = %q, %v", got, err)
	}
	if !dropped.Load() {
		t.Error("no answer was lost")
	}
}

// A body cut short is never taken for the object, whether it said how long
// it was or only which part it was; and one that says neither is refused.
// The last two were found by the independent review.
func TestS3ACutBodyIsNeverAnObject(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		answer string
		// final answers are not tried again: no later try mends them.
		final bool
	}{
		"length":            {"HTTP/1.1 206 Partial Content\r\nContent-Range: bytes 0-7999/8000\r\nContent-Length: 8000\r\nConnection: close\r\n\r\nabcdefgh", false},
		"range, no length":  {"HTTP/1.1 206 Partial Content\r\nContent-Range: bytes 0-7999/8000\r\nConnection: close\r\n\r\nabcdefgh", false},
		"a part short":      {"HTTP/1.1 206 Partial Content\r\nContent-Range: bytes 0-7/8000\r\nContent-Length: 8\r\nConnection: close\r\n\r\nabcdefgh", false},
		"neither":           {"HTTP/1.1 200 OK\r\nConnection: close\r\n\r\nabcdefgh", true},
		"a part of nothing": {"HTTP/1.1 206 Partial Content\r\nContent-Length: 8\r\nConnection: close\r\n\r\nabcdefgh", true},
	} {
		for _, always := range []bool{false, true} {
			f := s3fake.New(t)
			s := openFake(t, f, "")
			f.Plant("blobs/m1/x", bytes.Repeat([]byte("abcdefgh"), 1000))
			var cuts atomic.Int64
			f.Fault = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
				if r.Method != http.MethodGet || (!always && cuts.Load() > 0) {
					return false
				}
				cuts.Add(1)
				raw(t, w, c.answer)
				return true
			}
			got, err := s.Get(t.Context(), "blobs/m1/x", 1<<20)
			switch {
			case (always || c.final) && err == nil:
				t.Errorf("%s, always %v: Get = %d bytes, want an error", name, always, len(got))
			case !always && !c.final && (err != nil || len(got) != 8000):
				t.Errorf("%s, one body cut: Get = %d bytes, %v; want the 8000", name, len(got), err)
			case c.final && f.Requests() != 1:
				t.Errorf("%s: %d requests, want 1: no later try mends it", name, f.Requests())
			}
		}
	}
}

// A service that ignores the range sends the whole object; the limit is
// still kept.
func TestS3KeepsTheLimitWhenTheRangeIsIgnored(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	f.IgnoreRange = true
	s := openFake(t, f, "")
	f.Plant("blobs/m1/x", bytes.Repeat([]byte("x"), 100))
	if _, err := s.Get(t.Context(), "blobs/m1/x", 99); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Get past the limit = %v, want ErrTooLarge", err)
	}
	if got, err := s.Get(t.Context(), "blobs/m1/x", 100); err != nil || len(got) != 100 {
		t.Errorf("Get within the limit = %d bytes, %v", len(got), err)
	}
}

// A get asks for no more than one byte past the limit, so that a larger
// object is never sent whole.
func TestS3AsksForNoMoreThanItMayRead(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	s := openFake(t, f, "")
	f.Plant("blobs/m1/x", bytes.Repeat([]byte("x"), 1000))
	for _, limit := range []int64{0, 99, 1 << 20} {
		_, _ = s.Get(t.Context(), "blobs/m1/x", limit)
	}
	if got, want := f.Ranges(), []string{"bytes=0-0", "bytes=0-99", "bytes=0-1048576"}; !slices.Equal(got, want) {
		t.Errorf("ranges asked for = %q, want %q", got, want)
	}
}

// R2's S3 endpoint speaks HTTP/1.1 only (it refuses HTTP/2 when offered),
// where a connection carries the next request only when the answer before
// was read to its end. Every kind of answer, the ones left unread too (a
// name taken, locked or not; an object past the limit, ranged or whole),
// leaves the client's own connection ready for the next request; only an
// answer with more left than drainMax is dropped rather than read on.
func TestS3CarriesEveryAnswerOnOneConnection(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	var conns atomic.Int64
	srv := httptest.NewUnstartedServer(f) // HTTP/1.1
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	s, err := OpenS3(S3Config{Endpoint: srv.URL, Bucket: s3fake.Bucket, KeyID: s3fake.KeyID}, s3fake.Secret, nil) // the client it makes itself
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	f.Plant("blobs/m1/big", bytes.Repeat([]byte("x"), 100))
	for _, c := range []struct {
		name string
		do   func(i int) error
		want error
	}{
		{"a new name", func(i int) error { return s.Put(ctx, fmt.Sprintf("logs/m1/%d", i), []byte("x")) }, nil},
		{"a name taken", func(int) error { return s.Put(ctx, "logs/m1/1", []byte("x")) }, fs.ErrExist},
		{"a name taken and locked", func(int) error { f.Locked = true; return s.Put(ctx, "logs/m1/1", []byte("x")) }, fs.ErrExist},
		{"an object read", func(int) error { _, err := s.Get(ctx, "blobs/m1/big", 100); return err }, nil},
		{"an object past the limit", func(int) error { _, err := s.Get(ctx, "blobs/m1/big", 10); return err }, ErrTooLarge},
		{"one sent whole past the limit", func(int) error {
			f.IgnoreRange = true
			_, err := s.Get(ctx, "blobs/m1/big", 10)
			f.IgnoreRange = false
			return err
		}, ErrTooLarge},
		{"an object not there", func(int) error { _, err := s.Get(ctx, "logs/m1/9", 10); return err }, fs.ErrNotExist},
		{"a listing", func(int) error { _, err := s.List(ctx, "logs"); return err }, nil},
		{"folders", func(int) error { _, err := s.Dirs(ctx, "logs", 10); return err }, nil},
	} {
		for i := range 3 {
			if err := c.do(i); !errors.Is(err, c.want) {
				t.Fatalf("%s: %v, want %v", c.name, err, c.want)
			}
		}
		if n := conns.Load(); n != 1 {
			t.Fatalf("after %s: %d connections, want the first one only", c.name, n)
		}
	}

	// A quarter of a MiB left unread, more than drainMax: the connection is
	// dropped, not read on.
	f.Plant("blobs/m1/huge", bytes.Repeat([]byte("x"), 1<<20))
	if _, err := s.Get(ctx, "blobs/m1/huge", 256<<10); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Get past the limit = %v, want ErrTooLarge", err)
	}
	if _, err := s.Get(ctx, "blobs/m1/big", 100); err != nil {
		t.Fatal(err)
	}
	if n := conns.Load(); n != 2 {
		t.Errorf("after an answer with 256 KiB left: %d connections, want a second one", n)
	}
}

// When the service does not say an object's size, which HTTP allows, the
// byte past the limit is what tells an object of exactly the limit from a
// larger one.
func TestS3KeepsTheLimitWhenTheSizeIsUnknown(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	f.UnknownTotal = true
	s := openFake(t, f, "")
	f.Plant("blobs/m1/x", bytes.Repeat([]byte("x"), 100))
	for limit, ok := range map[int64]bool{99: false, 100: true, 101: true, 0: false} {
		got, err := s.Get(t.Context(), "blobs/m1/x", limit)
		switch {
		case ok && (err != nil || len(got) != 100):
			t.Errorf("Get with a limit of %d = %d bytes, %v; want all 100", limit, len(got), err)
		case !ok && !errors.Is(err, ErrTooLarge):
			t.Errorf("Get with a limit of %d = %d bytes, %v; want ErrTooLarge", limit, len(got), err)
		}
	}
}

// A range from 0 is unsatisfiable only for an empty object, so a 416 is an
// empty object even without the Content-Range that says so (found by the
// independent review); one that says the object is not empty is an error.
func TestS3A416IsAnEmptyObject(t *testing.T) {
	t.Parallel()
	for answer, empty := range map[string]bool{
		"HTTP/1.1 416 Requested Range Not Satisfiable\r\nContent-Length: 0\r\nConnection: close\r\n\r\n":                             true,
		"HTTP/1.1 416 Requested Range Not Satisfiable\r\nContent-Range: bytes */0\r\nContent-Length: 0\r\nConnection: close\r\n\r\n": true,
		"HTTP/1.1 416 Requested Range Not Satisfiable\r\nContent-Range: bytes */5\r\nContent-Length: 0\r\nConnection: close\r\n\r\n": false,
	} {
		f := s3fake.New(t)
		f.Fault = func(w http.ResponseWriter, r *http.Request, _ []byte) bool { raw(t, w, answer); return true }
		s := openFake(t, f, "")
		got, err := s.Get(t.Context(), "blobs/m1/x", 100)
		if empty != (err == nil && got != nil && len(got) == 0) {
			t.Errorf("%q: Get = %q, %v; want empty %v", answer[:60], got, err, empty)
		}
	}
}

// A service that answers a listing without end is read no further than the
// bound, and that is an error; one that answers the token it was given is
// not read past that page.
func TestS3AListingWithoutEndIsCut(t *testing.T) {
	t.Parallel()
	for _, same := range []bool{false, true} {
		f := s3fake.New(t)
		s := openFake(t, f, "")
		s.maxPages = 5
		var page atomic.Int64
		f.Fault = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			n := page.Add(1)
			if same {
				n = 1
			}
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprintf(w, "<ListBucketResult><IsTruncated>true</IsTruncated><NextContinuationToken>t%d</NextContinuationToken><Contents><Key>logs/m%d/1</Key></Contents></ListBucketResult>", n, n)
			return true
		}
		_, errList := s.List(t.Context(), "logs")
		_, errDirs := s.Dirs(t.Context(), "logs", 100)
		for _, err := range []error{errList, errDirs} {
			if err == nil {
				t.Errorf("same token %v: a listing without end was read whole", same)
			}
		}
		want := int64(2 * s.maxPages)
		if same {
			want = 2 * 2 // the first page, and the one that gave the token back
		}
		if got := f.Requests(); got != want {
			t.Errorf("same token %v: %d requests, want %d", same, got, want)
		}
	}
}

// Found by the independent review: an answer of 200 that is not a listing,
// an error among them, read as an empty listing, and Init would have taken
// a used remote for an empty one.
func TestS3AnAnswerThatIsNotAListingIsNotEmpty(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	f.Fault = func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte("<Error><Code>InternalError</Code></Error>"))
		return true
	}
	s := openFake(t, f, "")
	if got, err := s.List(t.Context(), ""); err == nil {
		t.Errorf("List answered with an error document = %v, nil; want an error", got)
	}
	if got, err := s.Dirs(t.Context(), "logs", 10); err == nil {
		t.Errorf("Dirs answered with an error document = %v, nil; want an error", got)
	}
}

// Found by the independent review: one key holding a character XML cannot
// carry made every listing over it fail. Keys are asked for URL-encoded, so
// such a key is only a key that is not a name, passed by.
func TestS3AKeyXMLCannotCarryIsPassedBy(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	s := openFake(t, f, "")
	if err := s.Put(t.Context(), "requests/m1", []byte("x")); err != nil {
		t.Fatal(err)
	}
	f.Plant("requests/m\x01", []byte("planted"))
	f.Plant("requests/m\x01x/1", []byte("planted"))
	if got, err := s.List(t.Context(), "requests"); err != nil || !slices.Equal(got, []string{"requests/m1"}) {
		t.Errorf("List = %v, %v; want [requests/m1]", got, err)
	}
	if got, err := s.Dirs(t.Context(), "requests", 10); err != nil || len(got) != 0 {
		t.Errorf("Dirs = %v, %v; want none", got, err)
	}
}

// Keys are decoded only when the service says it encoded them: one that
// ignores the asking sends keys as they are, and a key planted as "m%31"
// must not be read as the name "m1".
func TestS3AKeyNotEncodedIsNotDecoded(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	f.IgnoreEncoding = true
	s := openFake(t, f, "")
	if err := s.Put(t.Context(), "requests/m2", []byte("x")); err != nil {
		t.Fatal(err)
	}
	f.Plant("requests/m%31", []byte("planted"))
	f.Plant("requests/d%31/1", []byte("planted"))
	if got, err := s.List(t.Context(), "requests"); err != nil || !slices.Equal(got, []string{"requests/m2"}) {
		t.Errorf("List = %v, %v; want [requests/m2]", got, err)
	}
	if got, err := s.Dirs(t.Context(), "requests", 10); err != nil || len(got) != 0 {
		t.Errorf("Dirs = %v, %v; want none", got, err)
	}
}

// A bucket not there is an error, never an object not there: read as one,
// a misnamed bucket would make every record read before look gone.
func TestS3ABucketNotThereIsNotAnObjectNotThere(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	s, err := OpenS3(S3Config{Endpoint: f.URL, Bucket: "other-bucket", KeyID: s3fake.KeyID}, s3fake.Secret, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	_, err = s.Get(t.Context(), "logs/m1/000001", 100)
	if err == nil || errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "NoSuchBucket") {
		t.Errorf("Get from a bucket not there = %v, want an error that is not fs.ErrNotExist", err)
	}
}

// The secret is never shown: not by printing the configuration, which does
// not hold it, nor the remote, even held where its String cannot be called
// (found by the independent review), nor in an error.
func TestS3NeverShowsTheSecret(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	const secret = "a-wrong-secret-xyz"
	c := S3Config{Endpoint: f.URL, Bucket: s3fake.Bucket, KeyID: s3fake.KeyID}
	s, err := OpenS3(c, secret, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	type holder struct {
		remote *S3
		value  S3
	}
	h := holder{remote: s, value: *s}
	shown := []string{
		fmt.Sprint(s), fmt.Sprintf("%+v", s), fmt.Sprintf("%#v", s),
		fmt.Sprint(*s), fmt.Sprintf("%+v", *s), fmt.Sprintf("%#v", *s),
		fmt.Sprintf("%+v", h), fmt.Sprintf("%#v", h),
	}
	_, err = s.Get(t.Context(), "format", 10)
	if err == nil || !strings.Contains(err.Error(), "SignatureDoesNotMatch") {
		t.Errorf("Get with a wrong secret = %v, want SignatureDoesNotMatch", err)
	}
	shown = append(shown, fmt.Sprint(err), fmt.Sprint(s.Put(t.Context(), "format", []byte("x"))))
	_, err = s.List(t.Context(), "")
	shown = append(shown, fmt.Sprint(err))
	for _, text := range shown {
		if strings.Contains(text, secret) {
			t.Errorf("the secret was shown: %s", text)
		}
	}
}

// A redirect is never followed: a signed request goes nowhere but where it
// was meant to.
func TestS3FollowsNoRedirect(t *testing.T) {
	t.Parallel()
	var reached atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Store(true) }))
	t.Cleanup(elsewhere.Close)
	f := s3fake.New(t)
	f.Fault = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusTemporaryRedirect)
		return true
	}
	s := openFake(t, f, "")
	if _, err := s.Get(t.Context(), "format", 10); err == nil {
		t.Error("a redirected get succeeded")
	}
	if reached.Load() {
		t.Error("the redirect was followed")
	}
}

func TestS3OpenRefusesWhatIsNotABucket(t *testing.T) {
	t.Parallel()
	good := S3Config{Endpoint: "https://0123456789abcdef.r2.cloudflarestorage.com", Bucket: "ruki", KeyID: "id"}
	if _, err := OpenS3(good, "secret", nil); err != nil {
		t.Fatalf("a good configuration: %v", err)
	}
	for name, change := range map[string]func(*S3Config, *string){
		"http to another machine": func(c *S3Config, _ *string) { c.Endpoint = "http://example.com" },
		"a path":                  func(c *S3Config, _ *string) { c.Endpoint += "/ruki" },
		"a query":                 func(c *S3Config, _ *string) { c.Endpoint += "?x=1" },
		"user info":               func(c *S3Config, _ *string) { c.Endpoint = "https://me@example.com" },
		"no host":                 func(c *S3Config, _ *string) { c.Endpoint = "https://" },
		"a bucket in capitals":    func(c *S3Config, _ *string) { c.Bucket = "Ruki" },
		"a bucket too short":      func(c *S3Config, _ *string) { c.Bucket = "ab" },
		"a bucket with a slash":   func(c *S3Config, _ *string) { c.Bucket = "a/b" },
		"no key id":               func(c *S3Config, _ *string) { c.KeyID = "" },
		"no secret":               func(_ *S3Config, s *string) { *s = "" },
		"a prefix with no slash":  func(c *S3Config, _ *string) { c.Prefix = "team" },
		"a prefix out of grammar": func(c *S3Config, _ *string) { c.Prefix = "Team/" },
		"a prefix of a slash":     func(c *S3Config, _ *string) { c.Prefix = "/" },
	} {
		c, secret := good, "secret"
		change(&c, &secret)
		if _, err := OpenS3(c, secret, nil); err == nil {
			t.Errorf("%s: OpenS3 accepted %v", name, c)
		}
	}
	for _, loopback := range []string{"http://127.0.0.1:9000", "http://localhost:9000", "http://[::1]:9000"} {
		c := good
		c.Endpoint = loopback
		if _, err := OpenS3(c, "secret", nil); err != nil {
			t.Errorf("http on this machine (%s) refused: %v", loopback, err)
		}
	}
}

// A default port is left out of the host sent, and signed, as the SDKs do,
// and any other is kept.
func TestS3LeavesADefaultPortOut(t *testing.T) {
	t.Parallel()
	for endpoint, host := range map[string]string{
		"https://acct.r2.cloudflarestorage.com:443":  "acct.r2.cloudflarestorage.com",
		"https://acct.r2.cloudflarestorage.com":      "acct.r2.cloudflarestorage.com",
		"https://acct.r2.cloudflarestorage.com:8443": "acct.r2.cloudflarestorage.com:8443",
		"http://127.0.0.1:80":                        "127.0.0.1",
		"http://[::1]:80":                            "[::1]",
		"http://[::1]:9000":                          "[::1]:9000",
	} {
		s, err := OpenS3(S3Config{Endpoint: endpoint, Bucket: "ruki", KeyID: "id"}, "secret", nil)
		if err != nil {
			t.Fatal(err)
		}
		if s.base.Host != host {
			t.Errorf("%s: host %q, want %q", endpoint, s.base.Host, host)
		}
	}
}

// An answer refusing the access key says so, and what most likely to mend;
// a 403 for the clock, or another status, is no refusal (found in the first
// real run of the config group, 14c5).
func TestARefusedKeyIsSaidAsSuch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status     int
		code, says string
		refused    bool
	}{
		{http.StatusForbidden, "SignatureDoesNotMatch", "the secret is most likely not this access key's", true},
		{http.StatusForbidden, "InvalidAccessKeyId", "the service knows no access key of this id", true},
		{http.StatusForbidden, "AccessDenied", "the key may lack a right this needs, or the endpoint is not the one meant", true},
		{http.StatusUnauthorized, "Unauthorized", "the service did not take this access key", true},
		{http.StatusUnauthorized, "", "its id or its secret is most likely wrong", true},
		{http.StatusForbidden, "RequestTimeTooSkewed", "this machine's clock is off", false},
		{http.StatusBadRequest, "SignatureDoesNotMatch", "", false},
		{http.StatusNotFound, "NoSuchBucket", "the bucket is not there", false},
	} {
		err := fmt.Errorf("wrapped: %w", &answer{op: "GET", name: "format.json", status: tc.status, code: tc.code})
		if got := KeyRefused(err); got != tc.refused {
			t.Errorf("%d %s: refused %v, want %v", tc.status, tc.code, got, tc.refused)
		}
		if !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%d %s says %q, not %q", tc.status, tc.code, err, tc.says)
		}
		if !tc.refused && strings.Contains(err.Error(), "access key") {
			t.Errorf("%d %s is said as a refused key: %q", tc.status, tc.code, err)
		}
	}
	if KeyRefused(fs.ErrNotExist) || KeyRefused(nil) {
		t.Error("an error that is no answer was taken for a refused key")
	}
}

// A bucket signed to with a secret that is not the key's refuses the key,
// and the client says so.
func TestASecretThatIsNotTheKeysIsRefused(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	r, err := OpenS3(S3Config{Endpoint: f.URL, Bucket: s3fake.Bucket, KeyID: s3fake.KeyID}, "not the secret", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Get(context.Background(), "format.json", 1<<10)
	if !KeyRefused(err) || errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "SignatureDoesNotMatch") {
		t.Errorf("a get signed with another secret: %v", err)
	}
}
