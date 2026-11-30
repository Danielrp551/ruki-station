package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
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
	s, err := OpenS3(S3Config{Endpoint: f.URL, Bucket: s3fake.Bucket, Prefix: prefix, KeyID: s3fake.KeyID, Secret: s3fake.Secret}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	return s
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
		{http.StatusInternalServerError, "InternalError", 100, false, attempts},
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
		for i, w := range waits {
			if least := backoff << i; w < least || w >= 2*least {
				t.Errorf("%d %s: wait %d was %v, want at least %v and under %v", c.status, c.code, i, w, least, 2*least)
			}
		}
		if !c.succeeds && c.wantTries == attempts && !strings.Contains(fmt.Sprint(err), "gave up") {
			t.Errorf("a failure that lasts = %v, want it said that it gave up", err)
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

// A body cut short is never taken for the object: the get is tried again,
// and if every try is cut, it fails.
func TestS3ACutBodyIsNeverAnObject(t *testing.T) {
	t.Parallel()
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
			w.Header().Set("Content-Length", "8000")
			w.Header().Set("Content-Range", "bytes 0-7999/8000")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("abcdefgh")) // and the connection ends
			return true
		}
		got, err := s.Get(t.Context(), "blobs/m1/x", 1<<20)
		switch {
		case always && err == nil:
			t.Errorf("every body cut: Get = %d bytes, want an error", len(got))
		case !always && (err != nil || len(got) != 8000):
			t.Errorf("one body cut: Get = %d bytes, %v; want the 8000", len(got), err)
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

// A bucket not there is an error, never an object not there: read as one,
// a misnamed bucket would make every record read before look gone.
func TestS3ABucketNotThereIsNotAnObjectNotThere(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	s, err := OpenS3(S3Config{Endpoint: f.URL, Bucket: "other-bucket", KeyID: s3fake.KeyID, Secret: s3fake.Secret}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	_, err = s.Get(t.Context(), "logs/m1/000001", 100)
	if err == nil || errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "NoSuchBucket") {
		t.Errorf("Get from a bucket not there = %v, want an error that is not fs.ErrNotExist", err)
	}
}

// The secret is never shown: not by printing the configuration or the
// remote, and not in an error, whatever the service answers.
func TestS3NeverShowsTheSecret(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	c := S3Config{Endpoint: f.URL, Bucket: s3fake.Bucket, KeyID: s3fake.KeyID, Secret: "a-wrong-secret-xyz"}
	s, err := OpenS3(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	shown := []string{fmt.Sprint(c), fmt.Sprintf("%+v", c), fmt.Sprintf("%#v", c), fmt.Sprint(s), fmt.Sprintf("%+v", s), fmt.Sprintf("%#v", s)}
	_, err = s.Get(t.Context(), "format", 10)
	if err == nil || !strings.Contains(err.Error(), "SignatureDoesNotMatch") {
		t.Errorf("Get with a wrong secret = %v, want SignatureDoesNotMatch", err)
	}
	shown = append(shown, fmt.Sprint(err), fmt.Sprint(s.Put(t.Context(), "format", []byte("x"))))
	_, err = s.List(t.Context(), "")
	shown = append(shown, fmt.Sprint(err))
	for _, text := range shown {
		if strings.Contains(text, "a-wrong-secret-xyz") {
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
	good := S3Config{Endpoint: "https://0123456789abcdef.r2.cloudflarestorage.com", Bucket: "ruki", KeyID: "id", Secret: "secret"}
	if _, err := OpenS3(good, nil); err != nil {
		t.Fatalf("a good configuration: %v", err)
	}
	for name, change := range map[string]func(*S3Config){
		"http to another machine": func(c *S3Config) { c.Endpoint = "http://example.com" },
		"a path":                  func(c *S3Config) { c.Endpoint += "/ruki" },
		"a query":                 func(c *S3Config) { c.Endpoint += "?x=1" },
		"user info":               func(c *S3Config) { c.Endpoint = "https://me@example.com" },
		"no host":                 func(c *S3Config) { c.Endpoint = "https://" },
		"a bucket in capitals":    func(c *S3Config) { c.Bucket = "Ruki" },
		"a bucket too short":      func(c *S3Config) { c.Bucket = "ab" },
		"a bucket with a slash":   func(c *S3Config) { c.Bucket = "a/b" },
		"no key id":               func(c *S3Config) { c.KeyID = "" },
		"no secret":               func(c *S3Config) { c.Secret = "" },
		"a prefix with no slash":  func(c *S3Config) { c.Prefix = "team" },
		"a prefix out of grammar": func(c *S3Config) { c.Prefix = "Team/" },
		"a prefix of a slash":     func(c *S3Config) { c.Prefix = "/" },
	} {
		c := good
		change(&c)
		if _, err := OpenS3(c, nil); err == nil {
			t.Errorf("%s: OpenS3 accepted %v", name, c)
		}
	}
	for _, loopback := range []string{"http://127.0.0.1:9000", "http://localhost:9000", "http://[::1]:9000"} {
		c := good
		c.Endpoint = loopback
		if _, err := OpenS3(c, nil); err != nil {
			t.Errorf("http on this machine (%s) refused: %v", loopback, err)
		}
	}
}
