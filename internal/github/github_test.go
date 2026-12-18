package github

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const commit = "0123456789abcdef0123456789abcdef01234567"

// fake is GitHub as the client asks it, with left requests this hour.
func fake(t *testing.T, left *atomic.Int64) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/a/b/commits/HEAD", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/vnd.github.sha" || r.Header.Get("Authorization") != "" || r.Header.Get("User-Agent") == "" {
			http.Error(w, "asked otherwise", http.StatusBadRequest)
			return
		}
		w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(left.Add(-1), 10))
		_, _ = w.Write([]byte(commit + "\n"))
	})
	mux.HandleFunc("/repos/a/b/git/trees/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(left.Add(-1), 10))
		if r.URL.Query().Get("recursive") != "1" {
			http.Error(w, "not recursive", http.StatusBadRequest)
			return
		}
		at := strings.TrimPrefix(r.URL.EscapedPath(), "/repos/a/b/git/trees/")
		if at != commit && at != commit+":skills/x%20y" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"sha":"t1","truncated":false,"tree":[{"path":"SKILL.md","mode":"100644","type":"blob","sha":"s1","size":3}]}`))
	})
	mux.HandleFunc("/repos/odd/one/commits/HEAD", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not a commit"))
	})
	mux.HandleFunc("/repos/moved/one/commits/HEAD", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/repositories/7/commits/HEAD", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/repositories/7/commits/HEAD", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a redirect was followed")
		_, _ = w.Write([]byte(commit))
	})
	mux.HandleFunc("/repos/limited/one/commits/HEAD", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		http.Error(w, "rate", http.StatusForbidden)
	})
	mux.HandleFunc("/raw/a/b/"+commit+"/skills/x%20y/SKILL.md", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("credentials were sent")
		}
		_, _ = w.Write([]byte("abc"))
	})
	mux.HandleFunc("/raw/a/b/"+commit+"/large", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, MaxFile+1))
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	c := New()
	c.API, c.Raw = s.URL, s.URL+"/raw"
	return c
}

func TestWhatGitHubIsAsked(t *testing.T) {
	t.Parallel()
	ctx, left := context.Background(), &atomic.Int64{}
	left.Store(60)
	c := fake(t, left)
	if got, err := c.Commit(ctx, "a/b", ""); err != nil || got != commit {
		t.Errorf("the commit: %q, %v", got, err)
	}
	if c.Left() != 59 {
		t.Errorf("left %d", c.Left())
	}
	if tr, err := c.TreeOf(ctx, "a/b", commit, ""); err != nil || tr.SHA != "t1" || len(tr.Entries) != 1 || tr.Entries[0].Path != "SKILL.md" {
		t.Errorf("the tree: %+v, %v", tr, err)
	}
	if tr, err := c.TreeOf(ctx, "a/b", commit, "skills/x y"); err != nil || tr.SHA != "t1" {
		t.Errorf("a folder's tree: %+v, %v", tr, err)
	}
	if b, err := c.File(ctx, "a/b", commit, "skills/x y/SKILL.md"); err != nil || string(b) != "abc" {
		t.Errorf("a file: %q, %v", b, err)
	}
	if _, err := c.File(ctx, "a/b", commit, "large"); !errors.Is(err, ErrAnswer) {
		t.Errorf("a file too large: %v", err)
	}
	if _, err := c.Commit(ctx, "odd/one", ""); !errors.Is(err, ErrAnswer) {
		t.Errorf("a commit that is none: %v", err)
	}
	if _, err := c.Commit(ctx, "moved/one", ""); !errors.Is(err, ErrMoved) {
		t.Errorf("moved: %v", err)
	}
	if _, err := c.TreeOf(ctx, "a/b", strings.Repeat("f", 40), ""); !errors.Is(err, ErrGone) {
		t.Errorf("gone: %v", err)
	}
	if _, err := c.Commit(ctx, "limited/one", ""); !errors.Is(err, ErrLimited) {
		t.Errorf("limited: %v", err)
	}
	for _, repo := range []string{"a", "a/b/c", "../b", "a/..", "a b/c", ""} {
		if _, err := c.Commit(ctx, repo, ""); !errors.Is(err, ErrAnswer) {
			t.Errorf("%q: %v", repo, err)
		}
	}
	for _, at := range []string{"HEAD", "main;x", strings.Repeat("a", 39)} {
		if _, err := c.TreeOf(ctx, "a/b", at, ""); !errors.Is(err, ErrAnswer) {
			t.Errorf("tree at %q: %v", at, err)
		}
	}
	if _, err := c.Commit(ctx, "a/b", "../x"); !errors.Is(err, ErrAnswer) {
		t.Errorf("a ref of dots: %v", err)
	}
}

// Within the reserve nothing more is asked of the API; the files are not of it.
func TestTheReserve(t *testing.T) {
	t.Parallel()
	ctx, left := context.Background(), &atomic.Int64{}
	left.Store(Reserve + 1)
	c := fake(t, left)
	if _, err := c.Commit(ctx, "a/b", ""); err != nil {
		t.Fatal(err)
	}
	asked := left.Load()
	if _, err := c.Commit(ctx, "a/b", ""); !errors.Is(err, ErrLimited) || left.Load() != asked {
		t.Errorf("%v, asked %d", err, asked-left.Load())
	}
	if _, err := c.File(ctx, "a/b", commit, "skills/x y/SKILL.md"); err != nil {
		t.Errorf("a file: %v", err)
	}
}

// What each host says of its limit is its own, and ends all requests to it
// until Begin; how long it goes on is held against the date of the answer.
func TestALimitIsMetOnce(t *testing.T) {
	t.Parallel()
	theirs := time.Now().Add(-300 * 24 * time.Hour) // this machine's clock is wrong
	var api, raw atomic.Int64
	say := map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": strconv.FormatInt(theirs.Add(25*time.Minute).Unix(), 10)}
	status, body := http.StatusForbidden, ""
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/raw/") {
			raw.Add(1)
			_, _ = w.Write([]byte("abc"))
			return
		}
		api.Add(1)
		w.Header().Set("Date", theirs.UTC().Format(http.TimeFormat))
		for k, v := range say {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	c := New()
	c.API, c.Raw = s.URL, s.URL+"/raw"
	for range 3 {
		if _, err := c.Commit(t.Context(), "a/b", ""); !errors.Is(err, ErrLimited) {
			t.Errorf("%v", err)
		}
	}
	wait, err := c.Refused(API)
	if api.Load() != 1 || c.AskedOf(API) != 1 || !errors.Is(err, ErrLimited) || wait < 24*time.Minute || wait > 25*time.Minute+time.Second {
		t.Errorf("asked %d, to wait %v: %v", api.Load(), wait, err)
	}
	if _, err := c.File(t.Context(), "a/b", commit, "x"); err != nil || raw.Load() != 1 {
		t.Errorf("the other host: %v", err)
	}
	if _, err := c.Refused(Raw); err != nil {
		t.Errorf("the other host refused: %v", err)
	}

	for _, e := range []struct {
		status   int
		say      map[string]string
		least    time.Duration
		most     time.Duration
		limited  bool
		requests int64
	}{
		{http.StatusTooManyRequests, nil, -1, -1, true, 1},
		{http.StatusTooManyRequests, map[string]string{"Retry-After": "90"}, 89 * time.Second, 90 * time.Second, true, 1},
		{http.StatusForbidden, map[string]string{"Retry-After": "90", "X-RateLimit-Remaining": "40"}, 89 * time.Second, 90 * time.Second, true, 1},
		{http.StatusForbidden, map[string]string{"Retry-After": "999999"}, longest - time.Second, longest, true, 1},
		{http.StatusForbidden, map[string]string{"X-RateLimit-Remaining": "40"}, -1, -1, false, 2}, // of the repository, and not of the rate
	} {
		status, say, body = e.status, e.say, `{"message":"Repository access blocked"}`
		c.Begin()
		api.Store(0)
		_, err1 := c.Commit(t.Context(), "a/b", "")
		_, err2 := c.Commit(t.Context(), "c/d", "")
		wait, refused := c.Refused(API)
		if errors.Is(err1, ErrLimited) != e.limited || errors.Is(err2, ErrLimited) != e.limited || (refused != nil) != e.limited || api.Load() != e.requests || wait < e.least || wait > e.most {
			t.Errorf("%d %v: %v, %v, asked %d, to wait %v", e.status, e.say, err1, err2, api.Load(), wait)
		}
	}
}

// A host out of reach is tried once, and one held, not at all; the end of the
// caller's time is no silence of the host's.
func TestAHostOutOfReach(t *testing.T) {
	t.Parallel()
	s := httptest.NewServer(http.NotFoundHandler())
	c := New()
	c.API, c.Raw = s.URL, s.URL+"/raw"
	over, stop := context.WithCancel(t.Context())
	stop()
	if _, err := c.Commit(over, "a/b", ""); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
	if _, err := c.Refused(API); err != nil {
		t.Errorf("refused: %v", err)
	}
	s.Close()
	c.Begin()
	for range 3 {
		if _, err := c.Commit(t.Context(), "a/b", ""); !errors.Is(err, ErrUnreachable) {
			t.Errorf("%v", err)
		}
	}
	if wait, err := c.Refused(API); c.Asked() != 1 || !errors.Is(err, ErrUnreachable) || wait >= 0 {
		t.Errorf("asked %d, to wait %v: %v", c.Asked(), wait, err)
	}
	// How long the limit goes on, said before, is not how long a silence does.
	c.Begin()
	c.learn(API, http.Header{"X-Ratelimit-Remaining": {"50"}, "Retry-After": {"90"}})
	if _, err := c.Commit(t.Context(), "a/b", ""); !errors.Is(err, ErrUnreachable) {
		t.Errorf("%v", err)
	}
	if wait, _ := c.Refused(API); wait >= 0 {
		t.Errorf("a silence said to go on for %v", wait)
	}
	// The scheduled cycle has a minute for all: a silence is known before.
	if tr, ok := c.http.Transport.(*http.Transport); !ok || tr.ResponseHeaderTimeout <= 0 || tr.ResponseHeaderTimeout > 30*time.Second || tr.Proxy == nil {
		t.Errorf("%+v", c.http.Transport)
	}
	c.Begin()
	mine := errors.New("held")
	c.Hold(Raw, mine)
	if _, err := c.File(t.Context(), "a/b", commit, "x"); !errors.Is(err, mine) || c.Asked() != 0 {
		t.Errorf("held: %v, asked %d", err, c.Asked())
	}
	if _, err := c.Refused(Raw); err != nil {
		t.Errorf("held is not refused: %v", err)
	}
}

// GitHub's limit for many requests at once may be said in the words alone.
func TestALimitSaidInWords(t *testing.T) {
	t.Parallel()
	var asked atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.Header().Set("X-RateLimit-Remaining", "45")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`))
	}))
	t.Cleanup(s.Close)
	c := New()
	c.API = s.URL
	for range 3 {
		if _, err := c.Commit(t.Context(), "a/b", ""); !errors.Is(err, ErrLimited) {
			t.Errorf("%v", err)
		}
	}
	if wait, err := c.Refused(API); asked.Load() != 1 || !errors.Is(err, ErrLimited) || wait >= 0 {
		t.Errorf("asked %d, to wait %v: %v", asked.Load(), wait, err)
	}
}

// The limit is met by the answer that says that only the reserve is left, and
// not by the request that comes after it.
func TestTheReserveIsMetByTheAnswer(t *testing.T) {
	t.Parallel()
	left := &atomic.Int64{}
	left.Store(Reserve + 2)
	c := fake(t, left)
	for i, limited := range []bool{false, true} {
		if _, err := c.Commit(t.Context(), "a/b", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Refused(API); errors.Is(err, ErrLimited) != limited {
			t.Errorf("after %d: %v", i+1, err)
		}
	}
}

// A host is silent to one request and answers the next, where its user has the
// patience; one that answers none is out of reach, however patient; and neither
// a host nor a proxy that is not there is tried again.
func TestPatience(t *testing.T) {
	t.Parallel()
	var asked atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if strings.HasPrefix(r.URL.Path, "/repos/silent/") {
			panic(http.ErrAbortHandler)
		}
		_, _ = w.Write([]byte(commit))
	}))
	s.Config.SetKeepAlivesEnabled(false)
	t.Cleanup(s.Close)
	c := New()
	c.API, c.Patience = s.URL, 2
	if _, err := c.Commit(t.Context(), "silent/one", ""); !errors.Is(err, ErrUnreachable) || NoConnection(err) {
		t.Errorf("%v", err)
	}
	if _, err := c.Refused(API); !errors.Is(err, ErrUnreachable) {
		t.Errorf("it answered nothing: %v", err)
	}
	if _, err := c.Commit(t.Context(), "a/b", ""); err != nil {
		t.Errorf("after one silence: %v", err)
	}
	if _, err := c.Refused(API); err != nil {
		t.Errorf("it answered: %v", err)
	}
	for range 4 {
		_, _ = c.Commit(t.Context(), "silent/one", "")
	}
	if _, err := c.Refused(API); asked.Load() != 4 || !errors.Is(err, ErrUnreachable) {
		t.Errorf("asked %d: %v", asked.Load(), err)
	}

	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	for _, proxy := range []bool{false, true} {
		c := New()
		c.API, c.Patience = gone.URL, 2
		if proxy {
			c.API = "https://api.example.invalid"
			tr, ok := c.http.Transport.(*http.Transport)
			if !ok {
				t.Fatal("no transport")
			}
			tr.Proxy = func(*http.Request) (*url.URL, error) { return url.Parse(gone.URL) }
		}
		for range 2 {
			if _, err := c.Commit(t.Context(), "a/b", ""); !NoConnection(err) || !errors.Is(err, ErrUnreachable) {
				t.Errorf("proxy %v: %v", proxy, err)
			}
		}
		if c.Asked() != 1 {
			t.Errorf("proxy %v: asked %d", proxy, c.Asked())
		}
	}
}

// An answer that is cut half way is one that does not read, and no silence of
// the host's.
func TestAnAnswerCutHalfWay(t *testing.T) {
	t.Parallel()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write([]byte("half"))
	}))
	t.Cleanup(s.Close)
	c := New()
	c.Raw = s.URL
	if _, err := c.File(t.Context(), "a/b", commit, "x"); !errors.Is(err, ErrAnswer) {
		t.Errorf("%v", err)
	}
	if _, err := c.Refused(Raw); err != nil {
		t.Errorf("refused: %v", err)
	}
}

// A file that takes long comes, as long as more of it comes; one that stops
// half way does not read.
func TestAFileThatTakesLong(t *testing.T) {
	t.Parallel()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flush := http.NewResponseController(w)
		if strings.HasSuffix(r.URL.Path, "/empty") { // it begins, and nothing comes
			_ = flush.Flush()
			<-r.Context().Done()
			return
		}
		for range 6 {
			_, _ = w.Write([]byte("more "))
			_ = flush.Flush()
			select {
			case <-time.After(400 * time.Millisecond):
			case <-r.Context().Done():
			}
			if strings.HasSuffix(r.URL.Path, "/stops") {
				<-r.Context().Done()
				return
			}
		}
	}))
	t.Cleanup(s.Close)
	c := New()
	c.Raw, c.idle = s.URL, 2*time.Second
	if got, err := c.File(t.Context(), "a/b", commit, "slow"); err != nil || string(got) != strings.Repeat("more ", 6) {
		t.Errorf("%q, %v", got, err)
	}
	for _, name := range []string{"stops", "empty"} {
		ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
		if _, err := c.File(ctx, "a/b", commit, name); !errors.Is(err, ErrAnswer) {
			t.Errorf("%s: %v", name, err)
		}
		stop()
	}
}
