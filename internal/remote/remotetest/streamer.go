package remotetest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/remote"
)

// The promises a Streamer keeps besides a Remote's: what Stat tells, files
// stored only when they are the bytes their hash names, objects written to a
// sink that holds exactly them.

func streamers(t *testing.T, h Handles) (a, b remote.Streamer) {
	t.Helper()
	a, okA := h.A.(remote.Streamer)
	b, okB := h.B.(remote.Streamer)
	if !okA || !okB {
		t.Fatalf("%T is not a remote.Streamer", h.A)
	}
	return a, b
}

// memorySink is a sink in memory that counts its resets.
type memorySink struct {
	bytes.Buffer
	resets int
	fail   error
	// onWrite runs at every write, before it.
	onWrite func()
}

func (m *memorySink) Reset() error {
	m.resets++
	m.Buffer.Reset()
	return nil
}

func (m *memorySink) Write(b []byte) (int, error) {
	if m.onWrite != nil {
		m.onWrite()
	}
	if m.fail != nil {
		return 0, m.fail
	}
	return m.Buffer.Write(b)
}

// Stat tells an object's size and a tag, the same tag GetTo gives for the
// bytes it delivers, so a reader can keep the one and compare the other; the
// tag stays while the object does and changes with its bytes.
func statTellsSizeAndTag(t *testing.T, h Handles) {
	a, b := streamers(t, h)
	if _, err := b.Stat(t.Context(), "logs/m1/1"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat of nothing = %v, want an error matching fs.ErrNotExist", err)
	}
	put(t, a, "logs/m1/1", []byte("a record"))
	info, err := b.Stat(t.Context(), "logs/m1/1")
	if err != nil || info.Size != 8 || info.Tag == "" {
		t.Fatalf("Stat = %+v, %v; want 8 bytes and a tag", info, err)
	}
	if again, err := a.Stat(t.Context(), "logs/m1/1"); err != nil || again != info {
		t.Errorf("Stat again = %+v, %v; want %+v", again, err, info)
	}
	var sink memorySink
	got, err := b.GetTo(t.Context(), "logs/m1/1", limit, &sink)
	if err != nil || got != info {
		t.Errorf("GetTo told %+v, %v; Stat told %+v", got, err, info)
	}
	put(t, a, "empty", nil)
	empty, err := b.Stat(t.Context(), "empty")
	if err != nil || empty.Size != 0 || empty.Tag == "" {
		t.Errorf("Stat of the empty object = %+v, %v", empty, err)
	}
	// An empty object's get is a 416 over S3, which may carry no tag: then
	// none, and the caller reads it whole, nothing; never another tag.
	if got, err := b.GetTo(t.Context(), "empty", limit, &memorySink{}); err != nil || got.Size != 0 || (got.Tag != "" && got.Tag != empty.Tag) {
		t.Errorf("GetTo of the empty object told %+v, %v; Stat told %+v", got, err, empty)
	}
	if h.Plant == nil {
		return
	}
	h.Plant("logs/m1/1", []byte("another record, rewritten behind the remote's back"))
	if changed, err := b.Stat(t.Context(), "logs/m1/1"); err != nil || changed.Tag == info.Tag || changed.Size == info.Size {
		t.Errorf("Stat after the bytes changed = %+v, %v; it was %+v", changed, err, info)
	}
}

// PutFile stores the bytes it is given, the first size of them, under a free
// name only, and nothing when they are not the bytes sum names.
func putFileStoresOnlyWhatItsSumNames(t *testing.T, h Handles) {
	a, b := streamers(t, h)
	body := bytes.Repeat([]byte("0123456789abcdef"), 3<<20/16+5) // over 3 MiB, not a power of two
	sum := sha256.Sum256(body)
	if err := a.PutFile(t.Context(), "blobs/m1/large", bytes.NewReader(body), int64(len(body)), sum); err != nil {
		t.Fatalf("PutFile: %v", err)
	}
	if got, err := b.Get(t.Context(), "blobs/m1/large", limit); err != nil || !bytes.Equal(got, body) {
		t.Errorf("the stored file read back as %d bytes, %v; want %d", len(got), err, len(body))
	}
	if err := b.PutFile(t.Context(), "blobs/m1/large", bytes.NewReader([]byte("x")), 1, sha256.Sum256([]byte("x"))); !errors.Is(err, fs.ErrExist) {
		t.Errorf("PutFile over an object = %v, want an error matching fs.ErrExist", err)
	}
	head := sha256.Sum256(body[:100])
	if err := a.PutFile(t.Context(), "blobs/m1/head", bytes.NewReader(body), 100, head); err != nil {
		t.Fatalf("PutFile of the first 100 bytes: %v", err)
	}
	if got, err := b.Get(t.Context(), "blobs/m1/head", limit); err != nil || !bytes.Equal(got, body[:100]) {
		t.Errorf("the first 100 bytes stored as %q, %v", got, err)
	}
	if err := a.PutFile(t.Context(), "blobs/m1/empty", bytes.NewReader(nil), 0, sha256.Sum256(nil)); err != nil {
		t.Errorf("PutFile of nothing: %v", err)
	}
	// Bytes that changed after they were hashed.
	changed := bytes.Clone(body)
	changed[len(changed)/2] ^= 1
	if err := a.PutFile(t.Context(), "blobs/m1/changed", bytes.NewReader(changed), int64(len(changed)), sum); !errors.Is(err, remote.ErrSum) {
		t.Errorf("PutFile of bytes their sum does not name = %v, want ErrSum", err)
	}
	if _, err := b.Stat(t.Context(), "blobs/m1/changed"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("bytes their sum does not name were stored: %v", err)
	}
	if err := a.PutFile(t.Context(), "blobs/m1/negative", bytes.NewReader(nil), -1, sum); err == nil {
		t.Error("PutFile of -1 bytes")
	}
}

// GetTo resets the sink before it writes, so it holds the object and nothing
// else; keeps the limit; and says a sink's own failure as it is.
func getToFillsTheSinkWithTheObject(t *testing.T, h Handles) {
	a, b := streamers(t, h)
	data := bytes.Repeat([]byte("abc"), 1000)
	put(t, a, "blobs/m1/x", data)
	sink := memorySink{}
	sink.WriteString("left from a try before")
	info, err := b.GetTo(t.Context(), "blobs/m1/x", limit, &sink)
	if err != nil || !bytes.Equal(sink.Bytes(), data) || info.Size != int64(len(data)) || sink.resets == 0 {
		t.Errorf("GetTo = %+v, %v, %d bytes in the sink after %d resets", info, err, sink.Len(), sink.resets)
	}
	if _, err := b.GetTo(t.Context(), "blobs/m1/x", int64(len(data)), &memorySink{}); err != nil {
		t.Errorf("GetTo with a limit of its size = %v", err)
	}
	// An object said to be too large is not read at all.
	for _, l := range []int64{int64(len(data)) - 1, 0} {
		var sink memorySink
		if _, err := b.GetTo(t.Context(), "blobs/m1/x", l, &sink); !errors.Is(err, remote.ErrTooLarge) || sink.resets != 0 {
			t.Errorf("GetTo with a limit of %d = %v, after %d resets of the sink; want ErrTooLarge, none", l, err, sink.resets)
		}
	}
	if _, err := b.GetTo(t.Context(), "blobs/m1/x", -1, &memorySink{}); err == nil {
		t.Error("GetTo with a limit of -1")
	}
	put(t, a, "empty", nil)
	empty := memorySink{}
	empty.WriteString("left")
	if info, err := b.GetTo(t.Context(), "empty", 0, &empty); err != nil || info.Size != 0 || empty.Len() != 0 {
		t.Errorf("GetTo of the empty object = %+v, %v, %q in the sink", info, err, empty.String())
	}
	if _, err := b.GetTo(t.Context(), "missing", limit, &memorySink{}); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("GetTo of nothing = %v, want an error matching fs.ErrNotExist", err)
	}
	// A sink's own failure is said once, never taken for the network's and
	// tried again.
	full := errors.New("the disk is full")
	failing := memorySink{fail: full}
	if _, err := b.GetTo(t.Context(), "blobs/m1/x", limit, &failing); !errors.Is(err, full) || failing.resets != 1 {
		t.Errorf("GetTo into a sink that fails = %v, after %d tries; want its error, after one", err, failing.resets)
	}
}

// The streamer's calls refuse names outside the grammar, and do nothing
// when their context is done.
func streamerCallsRefuseAndStop(t *testing.T, h Handles) {
	a, b := streamers(t, h)
	x := []byte("x")
	for _, name := range []string{"../escape", "Upper/x", ""} {
		if _, err := a.Stat(t.Context(), name); !errors.Is(err, remote.ErrName) {
			t.Errorf("Stat(%q) = %v, want ErrName", name, err)
		}
		if err := a.PutFile(t.Context(), name, bytes.NewReader(x), 1, sha256.Sum256(x)); !errors.Is(err, remote.ErrName) {
			t.Errorf("PutFile(%q) = %v, want ErrName", name, err)
		}
		if _, err := a.GetTo(t.Context(), name, limit, &memorySink{}); !errors.Is(err, remote.ErrName) {
			t.Errorf("GetTo(%q) = %v, want ErrName", name, err)
		}
	}
	put(t, a, "logs/m1/1", x)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := a.PutFile(cancelled, "late", bytes.NewReader(x), 1, sha256.Sum256(x)); !errors.Is(err, context.Canceled) {
		t.Errorf("PutFile with a cancelled context = %v", err)
	}
	if _, err := b.Stat(t.Context(), "late"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("PutFile with a cancelled context stored its object: %v", err)
	}
	if _, err := b.Stat(cancelled, "logs/m1/1"); !errors.Is(err, context.Canceled) {
		t.Errorf("Stat with a cancelled context = %v", err)
	}
	if _, err := b.GetTo(cancelled, "logs/m1/1", limit, &memorySink{}); !errors.Is(err, context.Canceled) {
		t.Errorf("GetTo with a cancelled context = %v", err)
	}
}

// A copy stopped midway, its context cancelled while the bytes move, stops
// there: what it was getting is not given as whole, what it was putting is
// not stored. A cycle out of time does not finish a blob of 80 MiB first.
func aCallStoppedMidwayStops(t *testing.T, h Handles) {
	a, b := streamers(t, h)
	data := bytes.Repeat([]byte("0123456789abcdef"), 1<<20/16) // 1 MiB, past any one read
	put(t, a, "blobs/m1/x", data)
	ctx, cancel := context.WithCancel(t.Context())
	sink := memorySink{onWrite: cancel}
	if _, err := b.GetTo(ctx, "blobs/m1/x", limit, &sink); !errors.Is(err, context.Canceled) {
		t.Errorf("GetTo cancelled at its first write = %v, after %d bytes; want context.Canceled", err, sink.Len())
	}
	ctx, cancel = context.WithCancel(t.Context())
	body := cancelling{r: bytes.NewReader(data), cancel: cancel}
	if err := a.PutFile(ctx, "blobs/m1/stopped", body, int64(len(data)), sha256.Sum256(data)); !errors.Is(err, context.Canceled) {
		t.Errorf("PutFile cancelled at its first read = %v, want context.Canceled", err)
	}
	if _, err := b.Stat(t.Context(), "blobs/m1/stopped"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("PutFile stopped midway stored its object: %v", err)
	}
	// A body shorter than the size said is not stored as if it were whole.
	short := data[:1000]
	if err := a.PutFile(t.Context(), "blobs/m1/short", bytes.NewReader(short), 2000, sha256.Sum256(short)); err == nil {
		t.Error("PutFile of 1000 bytes said to be 2000 stored them")
	}
	if _, err := b.Stat(t.Context(), "blobs/m1/short"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a body shorter than said was stored: %v", err)
	}
}

// cancelling cancels its context at the first read of it.
type cancelling struct {
	r      *bytes.Reader
	cancel func()
}

func (c cancelling) ReadAt(b []byte, off int64) (int, error) {
	c.cancel()
	return c.r.ReadAt(b, off)
}
