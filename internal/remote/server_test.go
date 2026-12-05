package remote

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Danielrp551/ruki-station/internal/link"
)

// testServer is a server over a folder of its own, its clock at now, its
// one key taken while taken is set.
func testServer(t *testing.T, now time.Time, change func(*ServerConfig)) (http.Handler, *Folder, *atomic.Bool) {
	t.Helper()
	root := t.TempDir()
	f, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	taken := &atomic.Bool{}
	taken.Store(true)
	c := ServerConfig{
		Bucket: "ruki", Host: testHost, MaxObject: 64,
		Secret: func(id string) (string, bool) { return testSecret, id == testKeyID && taken.Load() },
		Now:    func() time.Time { return now },
		Logf:   func(format string, args ...any) { t.Errorf("the server failed: "+format, args...) },
	}
	if change != nil {
		change(&c)
	}
	h, err := NewServer(f, c)
	if err != nil {
		t.Fatal(err)
	}
	return h, f, taken
}

type answerSeen struct {
	status int
	code   string
	header http.Header
	body   string
}

func ask(h http.Handler, r *http.Request, body []byte) answerSeen {
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	out := answerSeen{status: w.Code, header: w.Header(), body: w.Body.String()}
	if code, ok := strings.CutPrefix(out.body[strings.Index(out.body, "<Code>")+1:], "Code>"); ok && strings.Contains(out.body, "<Error>") {
		out.code, _, _ = strings.Cut(code, "</Code>")
	}
	return out
}

// Every answer the server gives besides the promises: each refusal with the
// status and code S3 gives it, and nothing stored by a refused put.
func TestServerAnswers(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	put := func(name string, body []byte, extra ...header) *http.Request {
		return signedTestRequest(http.MethodPut, "/ruki/"+name, testHost, now, testKeyID, testSecret, body, append([]header{{"If-None-Match", "*"}}, extra...)...)
	}
	get := func(name, rng string) *http.Request {
		return signedTestRequest(http.MethodGet, "/ruki/"+name, testHost, now, testKeyID, testSecret, nil, header{"Range", rng})
	}
	list := func(query string) *http.Request {
		return signedTestRequest(http.MethodGet, "/ruki?"+query, testHost, now, testKeyID, testSecret, nil)
	}
	h, f, taken := testServer(t, now, nil)
	if a := ask(h, put("logs/m1/1", []byte("0123456789")), []byte("0123456789")); a.status != http.StatusOK {
		t.Fatalf("a put = %+v", a)
	}
	if a := ask(h, put("empty", nil), nil); a.status != http.StatusOK {
		t.Fatalf("a put of nothing = %+v", a)
	}
	for _, c := range []struct {
		name   string
		r      *http.Request
		body   []byte
		status int
		code   string
	}{
		{"the same name again", put("logs/m1/1", []byte("other")), []byte("other"), http.StatusPreconditionFailed, "PreconditionFailed"},
		{"a put with no condition", signedTestRequest(http.MethodPut, "/ruki/b", testHost, now, testKeyID, testSecret, []byte("x")), []byte("x"), http.StatusBadRequest, "InvalidArgument"},
		{"a put with another condition", put("b", []byte("x"), header{"If-Match", "*"}), []byte("x"), http.StatusOK, ""},
		{"a body over the most an object holds", put("c", bytes.Repeat([]byte("x"), 65)), bytes.Repeat([]byte("x"), 65), http.StatusRequestEntityTooLarge, "EntityTooLarge"},
		{"a body that is not the one signed", put("d", []byte("x")), []byte("y"), http.StatusBadRequest, "XAmzContentSHA256Mismatch"},
		{"a name outside the grammar", put("Upper", []byte("x")), []byte("x"), http.StatusBadRequest, "InvalidArgument"},
		{"another bucket", signedTestRequest(http.MethodGet, "/other/a", testHost, now, testKeyID, testSecret, nil, header{"Range", "bytes=0-9"}), nil, http.StatusNotFound, "NoSuchBucket"},
		{"a delete", signedTestRequest(http.MethodDelete, "/ruki/logs/m1/1", testHost, now, testKeyID, testSecret, nil), nil, http.StatusMethodNotAllowed, "MethodNotAllowed"},
		{"a post", signedTestRequest(http.MethodPost, "/ruki/logs/m1/1", testHost, now, testKeyID, testSecret, nil), nil, http.StatusMethodNotAllowed, "MethodNotAllowed"},
		{"a put of the bucket", signedTestRequest(http.MethodPut, "/ruki", testHost, now, testKeyID, testSecret, nil, header{"If-None-Match", "*"}), nil, http.StatusMethodNotAllowed, "MethodNotAllowed"},
		{"a get of a name with a slash at its end", get("logs/", "bytes=0-9"), nil, http.StatusBadRequest, "InvalidArgument"},
		{"a get with no range", signedTestRequest(http.MethodGet, "/ruki/logs/m1/1", testHost, now, testKeyID, testSecret, nil), nil, http.StatusBadRequest, "InvalidRange"},
		{"a range from the middle", get("logs/m1/1", "bytes=2-5"), nil, http.StatusBadRequest, "InvalidRange"},
		{"a range with no end", get("logs/m1/1", "bytes=0-"), nil, http.StatusBadRequest, "InvalidRange"},
		{"a range with a leading zero", get("logs/m1/1", "bytes=0-05"), nil, http.StatusBadRequest, "InvalidRange"},
		{"a missing object", get("logs/m1/2", "bytes=0-9"), nil, http.StatusNotFound, "NoSuchKey"},
		{"a folder where an object is asked for", get("logs/m1", "bytes=0-9"), nil, http.StatusNotFound, "NoSuchKey"},
		{"a parameter not taken", list("list-type=2&max-keys=5"), nil, http.StatusBadRequest, "InvalidArgument"},
		{"a parameter twice", list("list-type=2&prefix=a%2F&prefix=b%2F"), nil, http.StatusBadRequest, "InvalidArgument"},
		{"another list type", list("list-type=1"), nil, http.StatusBadRequest, "InvalidArgument"},
		{"another encoding", list("encoding-type=xml&list-type=2"), nil, http.StatusBadRequest, "InvalidArgument"},
		{"another delimiter", list("delimiter=-&list-type=2"), nil, http.StatusBadRequest, "InvalidArgument"},
		{"a prefix with no slash", list("list-type=2&prefix=logs"), nil, http.StatusBadRequest, "InvalidArgument"},
		{"a prefix outside the grammar", list("list-type=2&prefix=Logs%2F"), nil, http.StatusBadRequest, "InvalidArgument"},
		{"a token never given", list("continuation-token=%21%21&list-type=2"), nil, http.StatusBadRequest, "InvalidArgument"},
		{"a get of an object with a query", signedTestRequest(http.MethodGet, "/ruki/logs/m1/1?versionId=1", testHost, now, testKeyID, testSecret, nil, header{"Range", "bytes=0-9"}), nil, http.StatusBadRequest, "InvalidArgument"},
		{"a put of an object with a query", signedTestRequest(http.MethodPut, "/ruki/q?acl=", testHost, now, testKeyID, testSecret, []byte("x"), header{"If-None-Match", "*"}), []byte("x"), http.StatusBadRequest, "InvalidArgument"},
		{"a name longer than 1024 bytes", put(strings.Repeat(strings.Repeat("x", 200)+"/", 5)+strings.Repeat("y", 20), []byte("x")), []byte("x"), http.StatusBadRequest, "InvalidArgument"},
	} {
		if a := ask(h, c.r, c.body); a.status != c.status || a.code != c.code {
			t.Errorf("%s: %d %s, want %d %s (%s)", c.name, a.status, a.code, c.status, c.code, a.body)
		}
	}
	for _, name := range []string{"c", "d"} {
		if _, err := f.Get(context.Background(), name, 100); err == nil {
			t.Errorf("a refused put stored %s", name)
		}
	}

	// Ranges, as R2 answers them.
	a := ask(h, get("logs/m1/1", "bytes=0-3"), nil)
	if a.status != http.StatusPartialContent || a.header.Get("Content-Range") != "bytes 0-3/10" || a.body != "0123" {
		t.Errorf("the start of an object = %d %q %q", a.status, a.header.Get("Content-Range"), a.body)
	}
	a = ask(h, get("logs/m1/1", "bytes=0-99"), nil)
	if a.status != http.StatusPartialContent || a.header.Get("Content-Range") != "bytes 0-9/10" || a.body != "0123456789" {
		t.Errorf("all of an object = %d %q %q", a.status, a.header.Get("Content-Range"), a.body)
	}
	a = ask(h, get("empty", "bytes=0-9"), nil)
	if a.status != http.StatusRequestedRangeNotSatisfiable || a.header.Get("Content-Range") != "bytes */0" {
		t.Errorf("an empty object = %d %q", a.status, a.header.Get("Content-Range"))
	}

	// A request from the open internet, as Funnel marks it, signed or not.
	r := get("logs/m1/1", "bytes=0-9")
	r.Header.Set("Tailscale-Funnel-Request", "?1")
	if a := ask(h, r, nil); a.status != http.StatusForbidden || strings.Contains(a.body, "0123") {
		t.Errorf("a request from the internet = %d %s", a.status, a.body)
	}

	// A key taken away while the server runs.
	taken.Store(false)
	if a := ask(h, get("logs/m1/1", "bytes=0-9"), nil); a.status != http.StatusForbidden || a.code != "InvalidAccessKeyId" {
		t.Errorf("a key taken away = %d %s", a.status, a.code)
	}
}

// A put the disk has no room for is refused, once, with an answer the
// client does not send again; nothing is stored.
func TestServerRefusesAPutWithNoRoom(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	var asked atomic.Int64
	h, f, _ := testServer(t, now, func(c *ServerConfig) {
		c.Room = func(size int64) error {
			asked.Store(size)
			return errors.New("12 bytes left on the disk")
		}
	})
	body := []byte("0123456789")
	r := signedTestRequest(http.MethodPut, "/ruki/a", testHost, now, testKeyID, testSecret, body, header{"If-None-Match", "*"})
	if a := ask(h, r, body); a.status != http.StatusConflict || a.code != "NotEnoughRoom" || !strings.Contains(a.body, "12 bytes left") {
		t.Errorf("a put with no room = %d %s %s", a.status, a.code, a.body)
	}
	if asked.Load() != int64(len(body)) {
		t.Errorf("room was asked for %d bytes, want %d", asked.Load(), len(body))
	}
	if _, err := f.Get(context.Background(), "a", 100); err == nil {
		t.Error("a put with no room stored it")
	}
}

// Something other than a plain folder on the way to a name, as a link
// planted in the server's folder, is said, not read through and not taken
// for a missing object.
func TestServerSaysWhatIsNotAPlainFolder(t *testing.T) {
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
	get := signedTestRequest(http.MethodGet, "/ruki/logs/1", testHost, now, testKeyID, testSecret, nil, header{"Range", "bytes=0-9"})
	if a := ask(h, get, nil); a.status != http.StatusConflict || a.code != "NotAPlainFolder" || strings.Contains(a.body, "outside") {
		t.Errorf("a get through a link = %d %s %s", a.status, a.code, a.body)
	}
	put := signedTestRequest(http.MethodPut, "/ruki/logs/2", testHost, now, testKeyID, testSecret, []byte("x"), header{"If-None-Match", "*"})
	if a := ask(h, put, []byte("x")); a.status != http.StatusConflict || a.code != "NotAPlainFolder" {
		t.Errorf("a put through a link = %d %s", a.status, a.code)
	}
	if err := os.Mkdir(filepath.Join(outside, "m1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "m1", "secret-name"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"delimiter=%2F&list-type=2&prefix=logs%2F", "list-type=2&prefix=logs%2F", "list-type=2&prefix=logs%2Fm1%2F"} {
		list := signedTestRequest(http.MethodGet, "/ruki?"+query, testHost, now, testKeyID, testSecret, nil)
		if a := ask(h, list, nil); a.status != http.StatusConflict || a.code != "NotAPlainFolder" || strings.Contains(a.body, "<Key>") || strings.Contains(a.body, "secret-name") {
			t.Errorf("a listing through a link, %s = %d %s %s", query, a.status, a.code, a.body)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "2")); err == nil {
		t.Error("a put wrote through a link")
	}
}

// A file larger than an object may be, planted in the server's folder, is
// read no further than a client takes: asked for less than it holds, its
// size is said, and the client sees it is too large; asked for all of it,
// more than the server serves, that is said, once, with an answer the
// client does not send again.
func TestServerReadsNoMoreThanAnObjectHolds(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	h, f, _ := testServer(t, now, nil)
	if err := os.WriteFile(filepath.Join(f.root, "big"), bytes.Repeat([]byte("x"), 100), 0o600); err != nil {
		t.Fatal(err)
	}
	get := func(rng string) answerSeen {
		return ask(h, signedTestRequest(http.MethodGet, "/ruki/big", testHost, now, testKeyID, testSecret, nil, header{"Range", rng}), nil)
	}
	if a := get("bytes=0-50"); a.status != http.StatusPartialContent || a.header.Get("Content-Range") != "bytes 0-50/100" || len(a.body) != 51 {
		t.Errorf("51 bytes of 100 asked for = %d %q, %d bytes", a.status, a.header.Get("Content-Range"), len(a.body))
	}
	for _, rng := range []string{"bytes=0-1000", "bytes=0-100"} {
		if a := get(rng); a.status != http.StatusConflict || a.code != "TooLargeToServe" || strings.Contains(a.body, "xxxx") {
			t.Errorf("%s of 100 bytes, an object holding 64 = %d %s %q", rng, a.status, a.code, a.body)
		}
	}
	// Asked for less than all of it, but more than an object holds: what an
	// object holds, and the size, which the client sees is more than it asked.
	if a := get("bytes=0-80"); a.status != http.StatusPartialContent || a.header.Get("Content-Range") != "bytes 0-64/100" || len(a.body) != 65 {
		t.Errorf("81 bytes of 100 asked for = %d %q, %d bytes", a.status, a.header.Get("Content-Range"), len(a.body))
	}
}

// The server's folder gone, as a disk unplugged, is said as a bucket that
// is not there, which the client never reads as objects gone.
func TestServerSaysItsFolderIsGone(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	var logged []string
	h, f, _ := testServer(t, now, func(c *ServerConfig) {
		c.Logf = func(format string, args ...any) { logged = append(logged, format) }
	})
	if err := os.Remove(f.root); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		r    *http.Request
		body []byte
	}{
		{signedTestRequest(http.MethodGet, "/ruki/a", testHost, now, testKeyID, testSecret, nil, header{"Range", "bytes=0-9"}), nil},
		{signedTestRequest(http.MethodGet, "/ruki?list-type=2&prefix=logs%2F", testHost, now, testKeyID, testSecret, nil), nil},
		{signedTestRequest(http.MethodPut, "/ruki/a", testHost, now, testKeyID, testSecret, []byte("x"), header{"If-None-Match", "*"}), []byte("x")},
	} {
		if a := ask(h, c.r, c.body); a.status != http.StatusNotFound || a.code != "NoSuchBucket" {
			t.Errorf("%s %s with the folder gone = %d %s", c.r.Method, c.r.URL, a.status, a.code)
		}
	}
	if len(logged) == 0 {
		t.Error("the folder gone was not logged")
	}
	// A file where the folder was is no folder either.
	if err := os.WriteFile(f.root, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	get := signedTestRequest(http.MethodGet, "/ruki/a", testHost, now, testKeyID, testSecret, nil, header{"Range", "bytes=0-9"})
	if a := ask(h, get, nil); a.status != http.StatusNotFound || a.code != "NoSuchBucket" {
		t.Errorf("a get with a file where the folder was = %d %s", a.status, a.code)
	}
}

// A body is refused when it is said to be larger than an object may hold,
// before it is read; and a body with no length said, as one sent in chunks,
// is refused before it is read: found by the review of the workspace engine,
// a put is written to a file as it arrives, and the room for it is known
// only from its length. R2 refuses such a put too, and the client always
// says the length.
func TestServerRefusesABodyTooLarge(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	h, f, _ := testServer(t, now, nil)
	small := []byte("ten bytes!")
	r := signedTestRequest(http.MethodPut, "/ruki/said", testHost, now, testKeyID, testSecret, small, header{"If-None-Match", "*"})
	r.Body = io.NopCloser(bytes.NewReader(small))
	r.ContentLength = 1000
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a body said to be 1000 bytes = %d", w.Code)
	}
	big := bytes.Repeat([]byte("x"), 65)
	r = signedTestRequest(http.MethodPut, "/ruki/chunked", testHost, now, testKeyID, testSecret, big, header{"If-None-Match", "*"})
	r.Body = io.NopCloser(bytes.NewReader(big))
	r.ContentLength = -1
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusLengthRequired || !strings.Contains(w.Body.String(), "MissingContentLength") {
		t.Errorf("a body of 65 bytes with no length said = %d %s", w.Code, w.Body.String())
	}
	for _, name := range []string{"said", "chunked"} {
		if _, err := f.Get(context.Background(), name, 1000); err == nil {
			t.Errorf("%s was stored", name)
		}
	}
}

// A put is streamed to a file and given its name only when it is whole and
// the bytes its signature promised: a body cut short is refused as
// incomplete, one altered on its way as not matching its hash, and neither
// leaves anything behind, not even a temporary file.
func TestServerStoresAPutOnlyWhole(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	h, f, _ := testServer(t, now, func(c *ServerConfig) { c.Logf = nil })
	body := []byte("forty bytes of an object, sent in full.!")
	r := signedTestRequest(http.MethodPut, "/ruki/cut", testHost, now, testKeyID, testSecret, body, header{"If-None-Match", "*"})
	r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body[:25]), iotest.ErrReader(io.ErrUnexpectedEOF)))
	r.ContentLength = int64(len(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "IncompleteBody") {
		t.Errorf("a body cut short = %d %s", w.Code, w.Body.String())
	}
	short := signedTestRequest(http.MethodPut, "/ruki/short", testHost, now, testKeyID, testSecret, body, header{"If-None-Match", "*"})
	short.Body = io.NopCloser(bytes.NewReader(body[:25]))
	short.ContentLength = int64(len(body))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, short)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "IncompleteBody") {
		t.Errorf("a body that ends before its length = %d %s", w.Code, w.Body.String())
	}
	altered := bytes.Clone(body)
	altered[3] ^= 1
	if a := ask(h, signedTestRequest(http.MethodPut, "/ruki/altered", testHost, now, testKeyID, testSecret, body, header{"If-None-Match", "*"}), altered); a.status != http.StatusBadRequest || a.code != "XAmzContentSHA256Mismatch" {
		t.Errorf("a body altered on its way = %d %s", a.status, a.code)
	}
	if a := ask(h, signedTestRequest(http.MethodPut, "/ruki/whole", testHost, now, testKeyID, testSecret, body, header{"If-None-Match", "*"}), body); a.status != http.StatusOK {
		t.Errorf("a whole body = %d %s", a.status, a.code)
	}
	entries, err := os.ReadDir(f.root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"whole"}) {
		t.Errorf("the folder holds %v, want only the whole object", names)
	}
}

// A HEAD is answered with the object's size and a tag, the tag a get gives
// too, and no body; one of an object not there, with 404.
func TestServerAnswersAHead(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	h, f, _ := testServer(t, now, nil)
	if err := f.Put(context.Background(), "logs/m1/1", []byte("a record")); err != nil {
		t.Fatal(err)
	}
	head := ask(h, signedTestRequest(http.MethodHead, "/ruki/logs/m1/1", testHost, now, testKeyID, testSecret, nil), nil)
	if head.status != http.StatusOK || head.header.Get("Content-Length") != "8" || head.header.Get("ETag") == "" || head.body != "" {
		t.Errorf("a HEAD = %d, length %q, tag %q, body %q", head.status, head.header.Get("Content-Length"), head.header.Get("ETag"), head.body)
	}
	get := ask(h, signedTestRequest(http.MethodGet, "/ruki/logs/m1/1", testHost, now, testKeyID, testSecret, nil, header{"Range", "bytes=0-99"}), nil)
	if get.status != http.StatusPartialContent || get.body != "a record" || get.header.Get("ETag") != head.header.Get("ETag") {
		t.Errorf("a get = %d %q, tag %q; the HEAD's %q", get.status, get.body, get.header.Get("ETag"), head.header.Get("ETag"))
	}
	if missing := ask(h, signedTestRequest(http.MethodHead, "/ruki/logs/m1/2", testHost, now, testKeyID, testSecret, nil), nil); missing.status != http.StatusNotFound {
		t.Errorf("a HEAD of nothing = %d", missing.status)
	}
}

// A listing is cut into pages of PageSize entries, each with a token to
// read on; one level shows only what is a name's object or folder, never a
// link or what is outside the grammar.
func TestServerListsInPagesAndOneLevel(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	h, f, _ := testServer(t, now, func(c *ServerConfig) { c.PageSize = 2 })
	for _, name := range []string{"logs/a/1", "logs/b/1", "logs/c", "logs/d"} {
		if err := f.Put(context.Background(), name, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	for _, planted := range []string{"Bad Name", "x (1)"} {
		if err := os.Mkdir(filepath.Join(f.root, "logs", planted), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.root, "logs", planted+".md"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := link.Dir(filepath.Join(f.root, "logs", "linked"), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	var seen []string
	query := "delimiter=%2F&list-type=2&prefix=logs%2F"
	for page := 0; ; page++ {
		a := ask(h, signedTestRequest(http.MethodGet, "/ruki?"+query, testHost, now, testKeyID, testSecret, nil), nil)
		if a.status != http.StatusOK {
			t.Fatalf("page %d = %d %s", page, a.status, a.body)
		}
		for _, part := range strings.Split(a.body, "<")[1:] {
			if v, ok := strings.CutPrefix(part, "Key>"); ok {
				seen = append(seen, v)
			}
			if v, ok := strings.CutPrefix(part, "Prefix>"); ok {
				seen = append(seen, v)
			}
		}
		if !strings.Contains(a.body, "<IsTruncated>true</IsTruncated>") {
			break
		}
		if !strings.Contains(a.body, "<KeyCount>2</KeyCount>") || page > 3 {
			t.Fatalf("page %d is truncated but not full: %s", page, a.body)
		}
		token := a.body[strings.Index(a.body, "<NextContinuationToken>")+len("<NextContinuationToken>"):]
		token, _, _ = strings.Cut(token, "<")
		query = "continuation-token=" + token + "&delimiter=%2F&list-type=2&prefix=logs%2F"
	}
	want := []string{"logs/a/", "logs/b/", "logs/c", "logs/d"}
	if strings.Join(seen, " ") != strings.Join(want, " ") {
		t.Errorf("listed %v, want %v", seen, want)
	}
}

// A server needs its bucket, its Host, its keys and the most an object may
// hold.
func TestNewServerNeedsItsConfiguration(t *testing.T) {
	t.Parallel()
	f, err := OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	good := ServerConfig{Bucket: "ruki", Host: testHost, MaxObject: 1, Secret: func(string) (string, bool) { return "", false }}
	if _, err := NewServer(f, good); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*ServerConfig){
		"a bucket name outside the grammar": func(c *ServerConfig) { c.Bucket = "Ruki" },
		"no host":                           func(c *ServerConfig) { c.Host = "" },
		"no keys":                           func(c *ServerConfig) { c.Secret = nil },
		"no most an object holds":           func(c *ServerConfig) { c.MaxObject = 0 },
		"a most that overflows":             func(c *ServerConfig) { c.MaxObject = math.MaxInt64 },
	} {
		c := good
		change(&c)
		if _, err := NewServer(f, c); err == nil {
			t.Errorf("%s: a server was made", name)
		}
	}
}
