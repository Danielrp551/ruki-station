package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/remote/s3fake"
)

// Stat says what it cannot rely on: a weak ETag is no tag, a server that
// answers no HEAD cannot tell, and a HEAD's 404 is an object not there.
func TestS3StatSaysWhatItCannotTell(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	s := openFake(t, f, "")
	if err := s.Put(t.Context(), "logs/m1/1", []byte("a record")); err != nil {
		t.Fatal(err)
	}
	var answer atomic.Int32
	f.Fault = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method != http.MethodHead {
			return false
		}
		switch answer.Load() {
		case 1:
			w.Header().Set("Content-Length", "8")
			w.Header().Set("ETag", `W/"weak"`)
			w.WriteHeader(http.StatusOK)
		case 2:
			w.WriteHeader(http.StatusMethodNotAllowed)
		default:
			return false
		}
		return true
	}
	if info, err := s.Stat(t.Context(), "logs/m1/1"); err != nil || info.Size != 8 || info.Tag == "" {
		t.Errorf("Stat = %+v, %v", info, err)
	}
	answer.Store(1)
	if info, err := s.Stat(t.Context(), "logs/m1/1"); err != nil || info.Size != 8 || info.Tag != "" {
		t.Errorf("Stat with a weak ETag = %+v, %v; want no tag", info, err)
	}
	answer.Store(2)
	if _, err := s.Stat(t.Context(), "logs/m1/1"); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("Stat of a server that answers no HEAD = %v, want errors.ErrUnsupported", err)
	}
	answer.Store(0)
	if _, err := s.Stat(t.Context(), "logs/m1/2"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat of nothing = %v, want fs.ErrNotExist", err)
	}
}

// An answer that brings fewer bytes than it said is tried again, the sink
// emptied first: it ends holding the object, once.
func TestS3GetToTriesAgainWhatWasCutShort(t *testing.T) {
	t.Parallel()
	f := s3fake.New(t)
	s := openFake(t, f, "")
	data := []byte("0123456789")
	if err := s.Put(t.Context(), "blobs/m1/x", data); err != nil {
		t.Fatal(err)
	}
	var cut atomic.Bool
	f.Fault = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method != http.MethodGet || cut.Swap(true) {
			return false
		}
		w.Header().Set("Content-Range", "bytes 0-9/10")
		w.Header().Set("Content-Length", "5")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(data[:5])
		return true
	}
	var sink resettable
	info, err := s.GetTo(t.Context(), "blobs/m1/x", 100, &sink)
	if err != nil || !bytes.Equal(sink.Bytes(), data) || info.Size != 10 || sink.resets != 2 {
		t.Errorf("GetTo = %+v, %v, %q in the sink after %d resets", info, err, sink.String(), sink.resets)
	}
}

type resettable struct {
	bytes.Buffer
	resets  int
	onWrite func()
}

func (r *resettable) Write(b []byte) (int, error) {
	if r.onWrite != nil {
		r.onWrite()
	}
	return r.Buffer.Write(b)
}

func (r *resettable) Reset() error {
	r.resets++
	r.Buffer.Reset()
	return nil
}

// deaf is a transport that never looks at a request's context, as one with
// its bytes already in hand would not: it reads a request's body to its end
// and answers with bytes in memory.
type deaf struct{ answer []byte }

func (d deaf) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return nil, err
		}
	}
	h := http.Header{}
	status := http.StatusOK
	if r.Method == http.MethodGet {
		status = http.StatusPartialContent
		h.Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(d.answer)-1, len(d.answer)))
	}
	return &http.Response{StatusCode: status, Header: h, ContentLength: int64(len(d.answer)),
		Body: io.NopCloser(bytes.NewReader(d.answer)), Request: r}, nil
}

// A copy stopped midway stops at the next read, whatever the transport
// does with the context: found by the mutations of the streaming remote,
// net/http notices a cancel when it gets to it, and a body already in
// hand was read to its end.
func TestS3StopsMidwayWhateverTheTransport(t *testing.T) {
	t.Parallel()
	data := bytes.Repeat([]byte("0123456789abcdef"), 1<<20/16)
	s, err := OpenS3(S3Config{Endpoint: "http://127.0.0.1:9", Bucket: s3fake.Bucket, KeyID: s3fake.KeyID}, s3fake.Secret,
		&http.Client{Transport: deaf{answer: data}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	var sink resettable
	sink.onWrite = cancel
	if _, err := s.GetTo(ctx, "blobs/m1/x", 2<<20, &sink); !errors.Is(err, context.Canceled) {
		t.Errorf("GetTo cancelled at its first write = %v, after %d bytes", err, sink.Len())
	}
	ctx, cancel = context.WithCancel(t.Context())
	var reads atomic.Int32
	body := readerAt(func(b []byte, off int64) (int, error) {
		reads.Add(1)
		cancel()
		return bytes.NewReader(data).ReadAt(b, off)
	})
	if err := s.PutFile(ctx, "blobs/m1/y", body, int64(len(data)), sha256.Sum256(data)); !errors.Is(err, context.Canceled) {
		t.Errorf("PutFile cancelled at its first read = %v", err)
	}
	if n := reads.Load(); n > 2 {
		t.Errorf("the body was read %d times after the cancel", n)
	}
}

type readerAt func([]byte, int64) (int, error)

func (f readerAt) ReadAt(b []byte, off int64) (int, error) { return f(b, off) }
