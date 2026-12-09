package serve

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// The server listens on this machine's loopback, and nowhere else: the
// other machines reach it through Tailscale Serve only.
func TestTheServerListensOnLoopbackOnly(t *testing.T) {
	t.Parallel()
	c := Config{Dir: t.TempDir(), Keys: OpenKeys(t.TempDir()), Host: "pc.example.ts.net:8443", Bucket: "ruki", MaxObject: 1}
	for _, addr := range []string{"127.0.0.1:47390", "[::1]:47390", "127.0.0.2:47390"} {
		c.Listen = addr
		if _, err := New(c); err != nil {
			t.Errorf("%s: %v", addr, err)
		}
	}
	for _, addr := range []string{"0.0.0.0:47390", ":47390", "[::]:47390", "192.168.0.3:47390", "100.64.0.1:47390", "localhost:47390", "127.0.0.1"} {
		c.Listen = addr
		if _, err := New(c); err == nil {
			t.Errorf("a server listening on %s was made", addr)
		}
	}
}

// startServer serves a folder of its own on the loopback until the test
// ends, and returns a client signed with a key made for it.
func startServer(t *testing.T, change func(*Config)) (*remote.S3, *Keys, string, string) {
	t.Helper()
	dir := t.TempDir()
	keys := OpenKeys(filepath.Join(t.TempDir(), "keys"))
	id, secret, err := keys.Add("laptop")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := ln.Addr().String()
	c := Config{Dir: dir, Keys: keys, Listen: host, Host: host, Bucket: "ruki", MaxObject: 1 << 20}
	if change != nil {
		change(&c)
	}
	s, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("the server stopped with %v", err)
		}
	})
	client, err := remote.OpenS3(remote.S3Config{Endpoint: "http://" + host, Bucket: "ruki", Prefix: "g1/", KeyID: id}, secret, nil)
	if err != nil {
		t.Fatal(err)
	}
	return client, keys, id, dir
}

// The client stores, reads and lists through the server; a key taken away
// is refused from the next request on; the server stops when asked.
func TestAServerServesTheClient(t *testing.T) {
	t.Parallel()
	client, keys, id, dir := startServer(t, nil)
	ctx := context.Background()
	if err := client.Put(ctx, "logs/m1/1", []byte("record")); err != nil {
		t.Fatal(err)
	}
	if err := client.Put(ctx, "logs/m1/1", []byte("other")); !errors.Is(err, fs.ErrExist) {
		t.Errorf("a second put of one name = %v, want it taken", err)
	}
	if got, err := client.Get(ctx, "logs/m1/1", 100); err != nil || string(got) != "record" {
		t.Errorf("Get = %q, %v", got, err)
	}
	if names, err := client.List(ctx, "logs"); err != nil || len(names) != 1 || names[0] != "logs/m1/1" {
		t.Errorf("List = %v, %v", names, err)
	}
	if dirs, err := client.Dirs(ctx, "logs", 10); err != nil || len(dirs) != 1 || dirs[0] != "m1" {
		t.Errorf("Dirs = %v, %v", dirs, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "g1", "logs", "m1", "1")); err != nil || string(data) != "record" {
		t.Errorf("the folder holds %q, %v", data, err)
	}
	if err := keys.Remove(id); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Get(ctx, "logs/m1/1", 100); err == nil || !strings.Contains(err.Error(), "InvalidAccessKeyId") {
		t.Errorf("a get with a key taken away = %v", err)
	}
}

// A put that would leave the disk with less free than kept is refused, and
// says so.
func TestAPutThatWouldFillTheDiskIsRefused(t *testing.T) {
	t.Parallel()
	client, _, _, dir := startServer(t, func(c *Config) { c.MinFree = math.MaxUint64 / 2 })
	err := client.Put(context.Background(), "a", []byte("x"))
	if err == nil || !strings.Contains(err.Error(), "NotEnoughRoom") || !strings.Contains(err.Error(), "keeps") {
		t.Errorf("a put with no room = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "g1", "a")); err == nil {
		t.Error("it was stored")
	}
}

// What a put cut off by a crash leaves behind, a temporary file, is removed
// at start once it is old; nothing else is, and nothing through a link.
func TestStaleTemporaryFilesAreRemoved(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)
	write := func(path string, stale bool) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if stale {
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(dir, "logs", "linked"), outside); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "logs", "m1", ".tmp-123")
	fresh := filepath.Join(dir, "logs", ".tmp-456")
	object := filepath.Join(dir, "logs", "m1", "1")
	notTemp := filepath.Join(dir, "logs", "x.tmp-1")
	throughLink := filepath.Join(outside, ".tmp-789")
	write(stale, true)
	write(fresh, false)
	write(object, true)
	write(notTemp, true)
	write(throughLink, true)
	n, err := removeStaleTemp(dir, time.Now().Add(-staleTemp))
	if err != nil || n != 1 {
		t.Fatalf("removed %d, %v", n, err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Error("the stale temporary file is still there")
	}
	for _, kept := range []string{fresh, object, notTemp, throughLink} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%s was removed", kept)
		}
	}
}

// More requests at once than the server serves are told to try again, with
// an answer the client does try again after.
func TestTooManyRequestsAtOnceAreToldToWait(t *testing.T) {
	t.Parallel()
	entered, release := make(chan struct{}, 2), make(chan struct{})
	h := limit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-release
	}), 1)
	go func() {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
	}()
	<-entered
	// The server is behind such a limit.
	s, err := New(Config{Dir: t.TempDir(), Keys: OpenKeys(t.TempDir()), Listen: "127.0.0.1:0", Host: "h:1", Bucket: "ruki", MaxObject: 1})
	if err != nil {
		t.Fatal(err)
	}
	if l, ok := s.handler.(*limiter); !ok || cap(l.slots) != maxInFlight {
		t.Errorf("the server is not behind a limit of %d requests at once: %T", maxInFlight, s.handler)
	}
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
		close(done)
	}()
	select {
	case <-done:
		close(release)
	case <-time.After(5 * time.Second):
		close(release)
		<-done
		t.Fatal("a request over the limit was served, not told to wait")
	}
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "SlowDown") {
		t.Errorf("a request over the limit = %d %s", w.Code, w.Body.String())
	}
	// Every answer, served or told to wait, says how many the server serves
	// at once, for a client fetching many to keep under it (step 13, 13a).
	if got := w.Header().Get(remote.AtOnceHeader); got != "1" {
		t.Errorf("an answer says the server serves %q at once, want 1", got)
	}
	served := httptest.NewRecorder()
	limit(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), maxInFlight).ServeHTTP(served, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
	if got := served.Header().Get(remote.AtOnceHeader); got != strconv.Itoa(maxInFlight) {
		t.Errorf("a served answer says the server serves %q at once, want %d", got, maxInFlight)
	}
}
