package remote

// Found by the independent review of the streaming remote: each of these
// failed before its fix.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/remote/s3fake"
)

// reviewServer is a server over a folder of its own, reached over HTTP by an
// S3 client that does not wait between tries.
func reviewServer(t *testing.T, change func(*ServerConfig)) (*S3, *Folder) {
	t.Helper()
	f, err := OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var h http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	c := ServerConfig{
		Bucket: "ruki", Host: strings.TrimPrefix(srv.URL, "http://"), MaxObject: 64 << 20,
		Secret: func(id string) (string, bool) { return "review secret", id == "REVIEWKEY" },
	}
	if change != nil {
		change(&c)
	}
	h, err = NewServer(f, c)
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenS3(S3Config{Endpoint: srv.URL, Bucket: "ruki", KeyID: "REVIEWKEY"}, "review secret", nil)
	if err != nil {
		t.Fatal(err)
	}
	s.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	return s, f
}

// memSink is a Sink in memory.
type memSink struct{ bytes.Buffer }

func (m *memSink) Reset() error { m.Buffer.Reset(); return nil }

// PutFile of no bytes is refused when sum names other bytes, by every
// remote, as ErrSum: the S3 client signed the hash of nothing in place of
// sum, and stored the empty object.
func TestPutFileOfNoBytesKeepsItsSum(t *testing.T) {
	t.Parallel()
	wrong := sha256.Sum256([]byte("the bytes the caller hashed"))
	server, _ := reviewServer(t, nil)
	folder, err := OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]Streamer{
		"folder": folder,
		"s3fake": openFake(t, s3fake.New(t), ""),
		"server": server,
	} {
		err := s.PutFile(t.Context(), "blobs/m1/empty", bytes.NewReader(nil), 0, wrong)
		_, statErr := s.Stat(t.Context(), "blobs/m1/empty")
		if err == nil || !errors.Is(statErr, fs.ErrNotExist) {
			t.Errorf("%s: PutFile of 0 bytes with a sum naming other bytes = %v; Stat afterwards = %v (want a refusal and nothing stored)", name, err, statErr)
		}
	}
}

// The tag GetTo gives is the one Stat gives, so that a caller that keeps
// the first and compares the second does not read again what did not
// change: the server's 416 for an empty object carried no ETag.
func TestTheServerTagsAnEmptyObjectAsItsHeadDoes(t *testing.T) {
	t.Parallel()
	s, _ := reviewServer(t, nil)
	if err := s.Put(t.Context(), "logs/m1/empty", nil); err != nil {
		t.Fatal(err)
	}
	st, err := s.Stat(t.Context(), "logs/m1/empty")
	if err != nil {
		t.Fatal(err)
	}
	var sink memSink
	got, err := s.GetTo(t.Context(), "logs/m1/empty", 100, &sink)
	if err != nil || got != st {
		t.Errorf("GetTo of the empty object told %+v, %v; Stat told %+v", got, err, st)
	}
}

// The server's folder gone, as a disk unplugged, never reads as objects
// gone: the server answers NoSuchBucket for that reason (see
// TestServerSaysItsFolderIsGone) and Get keeps it apart. A HEAD's answer has
// no body, so its 404 read as an object not there; it is a 409 now.
func TestAStatWithTheServersFolderGoneIsNoObjectGone(t *testing.T) {
	t.Parallel()
	s, f := reviewServer(t, nil)
	if err := s.Put(t.Context(), "logs/m1/1", []byte("a record")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(f.root); err != nil {
		t.Fatal(err)
	}
	_, getErr := s.Get(t.Context(), "logs/m1/1", 100)
	_, statErr := s.Stat(t.Context(), "logs/m1/1")
	if errors.Is(getErr, fs.ErrNotExist) {
		t.Fatalf("Get with the folder gone = %v; the case is not tested", getErr)
	}
	if errors.Is(statErr, fs.ErrNotExist) {
		t.Errorf("Stat with the server's folder gone = %v, which matches fs.ErrNotExist; Get says %v", statErr, getErr)
	}
}

// gated gives size bytes of x once open is closed.
type gated struct {
	open <-chan struct{}
	left int
}

func (g *gated) Read(b []byte) (int, error) {
	<-g.open
	if g.left == 0 {
		return 0, io.EOF
	}
	n := min(len(b), g.left)
	for i := range n {
		b[i] = 'x'
	}
	g.left -= n
	return n, nil
}

// Room is held for a put while its body streams in: puts that arrive
// together were each told there was room for them, and together stored
// more than there was room for.
func TestRoomIsHeldWhileABodyStreams(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	const room, size, puts = 1000, 400, 4
	var root string
	used := func() int64 {
		var n int64
		_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if info, err := d.Info(); err == nil {
					n += info.Size()
				}
			}
			return nil
		})
		return n
	}
	var asked sync.WaitGroup
	asked.Add(puts)
	h, f, _ := testServer(t, now, func(c *ServerConfig) {
		c.MaxObject = 1 << 20
		c.Room = func(n int64) error {
			defer asked.Done()
			if used()+n > room {
				return fmt.Errorf("%d bytes used of %d", used(), room)
			}
			return nil
		}
	})
	root = f.root
	body := bytes.Repeat([]byte("x"), size)
	open := make(chan struct{})
	var wg sync.WaitGroup
	codes := make([]int, puts)
	for i := range puts {
		r := signedTestRequest(http.MethodPut, fmt.Sprintf("/ruki/blobs/m1/%d", i), testHost, now, testKeyID, testSecret, body, header{"If-None-Match", "*"})
		r.Body = io.NopCloser(&gated{open: open, left: size})
		r.ContentLength = size
		wg.Go(func() {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			codes[i] = w.Code
		})
	}
	asked.Wait()
	close(open)
	wg.Wait()
	if got := used(); got > room {
		t.Errorf("%d bytes stored where there was room for %d: answers %v", got, room, codes)
	}
}

// zeros gives n zero bytes, holding none.
type zeros struct{ n, read int64 }

func (z *zeros) Read(b []byte) (int, error) {
	if z.n == 0 {
		return 0, io.EOF
	}
	k := min(int64(len(b)), z.n)
	clear(b[:k])
	z.n -= k
	z.read += k
	return int(k), nil
}

// A request other than a put of an object is refused if it carries a body,
// before a byte of it is read: a get sent with 48 MiB had them all read into
// memory, and sixteen at once cost what the streaming put was made to
// avoid.
func TestABodyOnAGetIsNotRead(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	h, f, _ := testServer(t, now, func(c *ServerConfig) { c.MaxObject = 64 << 20 })
	if err := f.Put(t.Context(), "logs/m1/1", []byte("a record")); err != nil {
		t.Fatal(err)
	}
	const n = 48 << 20
	hash := sha256.New()
	if _, err := io.Copy(hash, &zeros{n: n}); err != nil {
		t.Fatal(err)
	}
	r := signTestRequest(http.MethodGet, "/ruki/logs/m1/1", testHost, now, testKeyID, testSecret, hex.EncodeToString(hash.Sum(nil)), true, header{"Range", "bytes=0-99"})
	body := &zeros{n: n}
	r.Body = io.NopCloser(body)
	r.ContentLength = n
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	runtime.ReadMemStats(&after)
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 1<<20 || body.read > 1<<20 || w.Code != http.StatusBadRequest {
		t.Errorf("a get with a body of %d bytes: the server read %d of them and allocated %d bytes, answering %d", n, body.read, grew, w.Code)
	}
}

// A limit of math.MaxInt64, "no limit" as atomicfile.ReadFile spells it,
// overflowed limit+1 in the LimitReader: GetTo read nothing and failed for
// every object that is not empty. Get too.
func TestGetToWithNoLimit(t *testing.T) {
	t.Parallel()
	folder, err := OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]Streamer{"folder": folder, "s3fake": openFake(t, s3fake.New(t), "")} {
		if err := s.Put(t.Context(), "blobs/m1/x", []byte("abc")); err != nil {
			t.Fatal(err)
		}
		var sink memSink
		if _, err := s.GetTo(t.Context(), "blobs/m1/x", math.MaxInt64, &sink); err != nil || sink.String() != "abc" {
			t.Errorf("%s: GetTo with a limit of MaxInt64 = %v, %q in the sink", name, err, sink.String())
		}
		if got, err := s.Get(t.Context(), "blobs/m1/x", math.MaxInt64); err != nil || string(got) != "abc" {
			t.Errorf("%s: Get with a limit of MaxInt64 = %q, %v", name, got, err)
		}
	}
}

// A put refused before its body is read, as one the disk has no room for,
// is said once to the client, as before: never taken for a network failure
// and sent again whole.
func TestALargePutRefusedForRoomIsSaidOnce(t *testing.T) {
	t.Parallel()
	var asked atomic.Int32
	s, _ := reviewServer(t, func(c *ServerConfig) {
		c.Room = func(int64) error {
			asked.Add(1)
			return errors.New("no room")
		}
	})
	body := bytes.Repeat([]byte("0123456789abcdef"), 32<<20/16)
	err := s.PutFile(t.Context(), "blobs/m1/big", bytes.NewReader(body), int64(len(body)), sha256.Sum256(body))
	if err == nil || !strings.Contains(err.Error(), "NotEnoughRoom") || asked.Load() != 1 {
		t.Errorf("a put of 32 MiB with no room = %v, after %d asks", err, asked.Load())
	}
}

// A HEAD through a link planted in the server's folder is said as what it
// is, never answered with what is outside, nor taken for nothing there.
func TestAHeadThroughALinkIsRefused(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	h, f, _ := testServer(t, now, nil)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "1"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(f.root, "logs"), outside); err != nil {
		t.Fatal(err)
	}
	head := signedTestRequest(http.MethodHead, "/ruki/logs/1", testHost, now, testKeyID, testSecret, nil)
	if a := ask(h, head, nil); a.status != http.StatusConflict || a.header.Get("Content-Length") == "7" {
		t.Errorf("a HEAD through a link = %d %s, length %q", a.status, a.code, a.header.Get("Content-Length"))
	}
}
