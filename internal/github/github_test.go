package github

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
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
