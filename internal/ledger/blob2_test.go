package ledger

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/Danielrp551/ruki-station/internal/seal"
)

var v2Key = seal.EpochKey([32]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32})

func text(n int) []byte {
	line := []byte("2026-12-02,acme,42.0,\"a line of a report that repeats\"\n")
	return bytes.Repeat(line, n/len(line)+1)[:n]
}

func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// sealV2 seals content as machine m1's first blob for it, and returns the
// name and the blob.
func sealV2(t *testing.T, content []byte) (string, []byte) {
	t.Helper()
	sum := sha256.Sum256(content)
	name := BlobNameV2("m1", v2Key, sum, "")
	var out bytes.Buffer
	n, err := SealBlobV2(v2Key, 7, name, &out, bytes.NewReader(content), int64(len(content)), sum)
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(out.Len()) {
		t.Errorf("SealBlobV2 says %d bytes, wrote %d", n, out.Len())
	}
	return name, out.Bytes()
}

func openV2(name string, sealed []byte, limit int64) ([]byte, error) {
	r, size, err := OpenBlobV2(v2Key, 7, name, bytes.NewReader(sealed), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	content, err := io.ReadAll(r)
	if err == nil && int64(len(content)) != size {
		return content, errors.New("the size said is not the size read")
	}
	return content, err
}

// payloadOf opens a blob's stream and returns its payload, as written.
func payloadOf(t *testing.T, name string, sealed []byte) []byte {
	t.Helper()
	r, err := seal.OpenStream(v2Key, bytes.NewReader(sealed), blobContextV2(7, name)...)
	if err != nil {
		t.Fatal(err)
	}
	p, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBlobsV2OpenAtEverySizeAndCodec(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		content []byte
		codec   byte
	}{
		{"empty", nil, codecNone},
		{"one byte", []byte("x"), codecNone},
		{"small text", text(1000), codecZstd},
		{"small random", random(1000), codecNone},
		{"text one short of the trial", text(trialSize - 1), codecZstd},
		{"text of the trial", text(trialSize), codecZstd},
		{"text one past the trial", text(trialSize + 1), codecZstd},
		{"random past the trial", random(trialSize + 1), codecNone},
		{"3 MiB of text", text(3<<20 + 7), codecZstd},
		{"3 MiB random", random(3<<20 + 7), codecNone},
		// 9 + 2 + 2,037 + the end of the pieces is 2,049: without that end,
		// 2,048, a length the padding leaves as it is, so no zero of the
		// padding stands in for it.
		{"random to a length padded as it is", random(2037), codecNone},
		{"text then random", append(text(trialSize), random(1<<20)...), codecZstd},
	} {
		name, sealed := sealV2(t, tc.content)
		got, err := openV2(name, sealed, 1<<30)
		if err != nil || !bytes.Equal(got, tc.content) {
			t.Errorf("%s: opened %d bytes of %d, %v", tc.name, len(got), len(tc.content), err)
		}
		if p := payloadOf(t, name, sealed); p[0] != tc.codec || binary.BigEndian.Uint64(p[1:9]) != uint64(len(tc.content)) {
			t.Errorf("%s: codec %d size %d, want codec %d", tc.name, p[0], binary.BigEndian.Uint64(p[1:9]), tc.codec)
		}
		if int64(len(sealed)) > SealedLimitV2(int64(len(tc.content))) {
			t.Errorf("%s: %d bytes sealed, more than the limit of %d", tc.name, len(sealed), SealedLimitV2(int64(len(tc.content))))
		}
	}
}

// Padmé leaves few bits of a length, adds at most 12%, at most 3% from
// 64 KiB, and never shortens.
func TestPadme(t *testing.T) {
	t.Parallel()
	for n := int64(0); n < 1<<20; n += 1 + n/997 {
		p := padme(n)
		switch {
		case p < n:
			t.Fatalf("padme(%d) = %d, shorter", n, p)
		case n >= 2 && float64(p-n) > 0.125*float64(n):
			t.Fatalf("padme(%d) = %d, more than 12.5%% more", n, p)
		case n >= 64<<10 && float64(p-n) > 0.0313*float64(n):
			t.Fatalf("padme(%d) = %d, more than 3%% more", n, p)
		case padme(p) != p:
			t.Fatalf("padme(%d) = %d, which pads again to %d", n, p, padme(p))
		}
		if n >= 2 {
			e := bits.Len64(uint64(p)) - 1
			s := bits.Len64(uint64(e))
			if low := p & (int64(1)<<(e-s) - 1); low != 0 {
				t.Fatalf("padme(%d) = %d keeps low bits %b", n, p, low)
			}
		}
	}
	// The values of the paper's Table 1 and around.
	for n, want := range map[int64]int64{0: 0, 1: 1, 2: 2, 9: 10, 100: 104, 1000: 1024, 1_000_000: 1_015_808} {
		if got := padme(n); got != want {
			t.Errorf("padme(%d) = %d, want %d", n, got, want)
		}
	}
}

// Contents of nearly the same size seal to the same size: the remote does
// not learn a file's exact size.
func TestBlobsV2HideTheExactSize(t *testing.T) {
	t.Parallel()
	_, a := sealV2(t, random(1_000_000))
	_, b := sealV2(t, random(1_000_100))
	if len(a) != len(b) {
		t.Errorf("1,000,000 and 1,000,100 random bytes sealed to %d and %d bytes", len(a), len(b))
	}
}

func TestSealingContentThatChangedWhileRead(t *testing.T) {
	t.Parallel()
	content := text(200 << 10)
	sum := sha256.Sum256(content)
	name := BlobNameV2("m1", v2Key, sum, "")
	for what, tc := range map[string]struct {
		src  []byte
		size int64
	}{
		"other bytes":   {append(text(200<<10-1), 'X'), int64(len(content))},
		"shrank":        {content[:len(content)-1], int64(len(content))},
		"grew":          {append(bytes.Clone(content), 'X'), int64(len(content))},
		"small and new": {[]byte("other"), 5},
	} {
		_, err := SealBlobV2(v2Key, 7, name, io.Discard, bytes.NewReader(tc.src), tc.size, sum)
		if !errors.Is(err, ErrChangedWhileRead) {
			t.Errorf("%s: %v, want ErrChangedWhileRead", what, err)
		}
	}
}

// A blob opens only under its name, in its epoch, with its key; and its
// content must be the one its name says, checked once read.
func TestABlobV2OpensOnlyAsItself(t *testing.T) {
	t.Parallel()
	name, sealed := sealV2(t, text(100<<10))
	other, _ := sealV2(t, text(100<<10+1))
	if _, _, err := OpenBlobV2(v2Key, 7, other, bytes.NewReader(sealed), 1<<30); !errors.Is(err, seal.ErrOpen) {
		t.Errorf("under another name: %v", err)
	}
	if _, _, err := OpenBlobV2(v2Key, 8, name, bytes.NewReader(sealed), 1<<30); !errors.Is(err, seal.ErrOpen) {
		t.Errorf("in another epoch: %v", err)
	}
	if _, _, err := OpenBlobV2(seal.EpochKey{}, 7, name, bytes.NewReader(sealed), 1<<30); !errors.Is(err, seal.ErrOpen) {
		t.Errorf("with another key: %v", err)
	}
	// Sealed under the name of another content: it is not sealed; and one
	// that is, as only a machine with the key could, opens, and reading it
	// to the end says so, never io.EOF.
	wrong := BlobNameV2("m1", v2Key, sha256.Sum256([]byte("another")), "")
	content := text(100 << 10)
	var out bytes.Buffer
	if _, err := SealBlobV2(v2Key, 7, wrong, &out, bytes.NewReader(content), int64(len(content)), sha256.Sum256(content)); !errors.Is(err, ErrNotItsName) || out.Len() != 0 {
		t.Errorf("sealing under another content's name: %v, %d bytes written", err, out.Len())
	}
	encoded := encodedOf(t, content)
	_, forged := hostile(t, []byte("another"), padded(cat(top(codecZstd, uint64(len(content))), pieces(encoded))))
	if got, err := openV2(wrong, forged, 1<<30); !errors.Is(err, ErrNotItsName) {
		t.Errorf("a blob under another content's name: %d bytes, %v", len(got), err)
	}
	for _, name := range []string{"m1/x", "blobs/", "blobs/m1/", "blobs//x"} {
		if _, err := SealBlobV2(v2Key, 7, name, io.Discard, bytes.NewReader(nil), 0, sha256.Sum256(nil)); err == nil {
			t.Errorf("sealed as %q", name)
		}
	}
	if _, err := SealBlobV2(v2Key, 7, name, io.Discard, bytes.NewReader(nil), -1, sha256.Sum256(nil)); err == nil {
		t.Error("sealed with a size of -1")
	}
	// Another machine's name, another try.
	for _, n := range []string{"blobs/m2/" + strings.TrimPrefix(name, "blobs/m1/"), name + ".1"} {
		if _, _, err := OpenBlobV2(v2Key, 7, n, bytes.NewReader(sealed), 1<<30); err == nil {
			t.Errorf("opened as %s", n)
		}
	}
	first := BlobNameV2("m1", v2Key, sha256.Sum256(content), "")
	tried := BlobNameV2("m1", v2Key, sha256.Sum256(content), "3")
	if !strings.HasSuffix(tried, ".3") || strings.TrimSuffix(tried, ".3") == first {
		t.Errorf("a try's name %s, the first's %s: the try is not keyed in", tried, first)
	}
}

func TestABlobV2LargerThanTheLimitIsRefusedBeforeItIsRead(t *testing.T) {
	t.Parallel()
	name, sealed := sealV2(t, text(1<<20))
	if _, _, err := OpenBlobV2(v2Key, 7, name, bytes.NewReader(sealed), 1<<20-1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("OpenBlobV2 = %v, want ErrTooLarge", err)
	}
	if got, err := openV2(name, sealed, 1<<20); err != nil || len(got) != 1<<20 {
		t.Errorf("at its size: %d bytes, %v", len(got), err)
	}
}

func TestABlobV2AlteredDoesNotOpen(t *testing.T) {
	t.Parallel()
	content := random(300 << 10)
	name, sealed := sealV2(t, content)
	for _, at := range []int{0, 30, 150, len(sealed) / 2, len(sealed) - 1} {
		changed := bytes.Clone(sealed)
		changed[at] ^= 0x80
		if got, err := openV2(name, changed, 1<<30); err == nil || bytes.Equal(got, content) {
			t.Errorf("byte %d changed: %d bytes, %v", at, len(got), err)
		}
	}
	for _, cut := range []int{len(sealed) - 1, len(sealed) - 100<<10, 200} {
		if got, err := openV2(name, sealed[:cut], 1<<30); err == nil || bytes.Equal(got, content) {
			t.Errorf("cut at %d: %d bytes, %v", cut, len(got), err)
		}
	}
}

// hostile seals payload as a blob of content's name, as only a machine with
// the key could: what a broken or hostile writer might store.
func hostile(t *testing.T, content, payload []byte) (string, []byte) {
	t.Helper()
	name := BlobNameV2("m1", v2Key, sha256.Sum256(content), "")
	var out bytes.Buffer
	w, err := seal.Stream(v2Key, &out, blobContextV2(7, name)...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return name, out.Bytes()
}

func top(codec byte, size uint64) []byte {
	b := []byte{codec, 0, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint64(b[1:], size)
	return b
}

func piece(b []byte) []byte {
	return append(binary.AppendUvarint(nil, uint64(len(b))), b...)
}

// padded pads payload as a writer does.
func padded(payload []byte) []byte {
	return append(payload, make([]byte, padTo(int64(len(payload)))-int64(len(payload)))...)
}

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

// pieces splits b into pieces as a writer does, with the end.
func pieces(b []byte) []byte {
	var out []byte
	for len(b) > 0 {
		n := min(len(b), pieceSize)
		out = append(out, piece(b[:n])...)
		b = b[n:]
	}
	return append(out, 0)
}

// Each blob below is named after its own content and is as a writer makes
// it but for one thing, which alone refuses it, with what it says. (Found
// by the review: some failed for another reason than the one they named.)
func TestABlobV2NotAsWrittenIsRefused(t *testing.T) {
	t.Parallel()
	content := []byte("the content\n")
	long := bytes.Repeat([]byte{'z'}, pieceSize+1)
	wide := bytes.Repeat(content, 2<<20) // 24 MiB
	var frame bytes.Buffer
	enc, err := zstd.NewWriter(&frame, zstd.WithWindowSize(16<<20))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = enc.Write(wide)
	_ = enc.Close()
	twelve := encodedOf(t, content)
	for _, tc := range []struct {
		what    string
		content []byte
		payload []byte
		says    string
		is      error
	}{
		{"an unknown codec", content, padded(cat(top(1, 12), pieces(content))), "codec 1", nil},
		{"a piece too long", long, padded(cat(top(codecNone, uint64(len(long))), piece(long), []byte{0})), "more than any written", nil},
		{"no end of the pieces", content, cat(top(codecNone, 12), piece(content)), "", io.ErrUnexpectedEOF},
		{"padding not zeros", content, func() []byte { b := padded(cat(top(codecNone, 12), pieces(content))); b[len(b)-1] = 1; return b }(), "not zeros", nil},
		{"padding too long", content, append(padded(cat(top(codecNone, 12), pieces(content))), 0), "more than its padding", nil},
		{"padding too short", content, func() []byte { b := padded(cat(top(codecNone, 12), pieces(content))); return b[:len(b)-1] }(), "", io.ErrUnexpectedEOF},
		{"no padding", content, cat(top(codecNone, 12), pieces(content)), "", io.ErrUnexpectedEOF},
		{"more than it says", content, padded(cat(top(codecNone, 11), pieces(content))), "more than the 11 bytes", ErrNotItsName},
		{"less than it says", content, padded(cat(top(codecNone, 13), pieces(content))), "holds 12 bytes, and says 13", ErrNotItsName},
		{"cut in its size", content, top(codecNone, 12)[:5], "", io.ErrUnexpectedEOF},
		{"a window of 16 MiB", wide, padded(cat(top(codecZstd, uint64(len(wide))), pieces(frame.Bytes()))), "", zstd.ErrWindowSizeExceeded},
		{"zstd that is not zstd", content, padded(cat(top(codecZstd, 12), pieces(content))), "", zstd.ErrMagicMismatch},
		// Three bytes are taken for the start of another frame, cut short.
		{"zstd, then more", content, padded(cat(top(codecZstd, 12), pieces(append(bytes.Clone(twelve), 1, 2, 3)))), "", io.ErrUnexpectedEOF},
		{"zstd, then a frame of more", content, padded(cat(top(codecZstd, 12), pieces(append(bytes.Clone(twelve), encodedOf(t, []byte("x"))...)))), "more than the 12 bytes", ErrNotItsName},
		{"none, cut in a piece", content, cat(top(codecNone, 12), binary.AppendUvarint(nil, 12), content[:5]), "", io.ErrUnexpectedEOF},
		{"a piece's length cut off", content, cat(top(codecNone, 12), []byte{0x80}), "", io.ErrUnexpectedEOF},
	} {
		name, sealed := hostile(t, tc.content, tc.payload)
		got, err := openV2(name, sealed, 64<<20)
		if err == nil || tc.says != "" && !strings.Contains(err.Error(), tc.says) || tc.is != nil && !errors.Is(err, tc.is) {
			t.Errorf("%s: %d bytes, %v", tc.what, len(got), err)
		}
	}
	// As written, each opens: the cases above fail for what they say.
	for _, c := range [][]byte{content, long} {
		name, sealed := hostile(t, c, padded(cat(top(codecNone, uint64(len(c))), pieces(c))))
		if got, err := openV2(name, sealed, 1<<20); err != nil || !bytes.Equal(got, c) {
			t.Errorf("as written: %d bytes, %v", len(got), err)
		}
	}
	name, sealed := hostile(t, content, padded(cat(top(codecZstd, 12), pieces(twelve))))
	if got, err := openV2(name, sealed, 1<<20); err != nil || !bytes.Equal(got, content) {
		t.Errorf("as written, zstd: %q, %v", got, err)
	}
}

// A blob read for exactly the size it says is checked whole by the Read
// that gives its last byte (found by the review: a reader stopping at the
// size never reached the check).
func TestABlobV2ReadToItsSizeIsChecked(t *testing.T) {
	t.Parallel()
	content := random(150_000)
	name, sealed := sealV2(t, content)
	for _, cut := range []int{len(sealed) - 1, len(sealed) - 17} {
		r, size, err := OpenBlobV2(v2Key, 7, name, bytes.NewReader(sealed[:cut]), 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, size)
		if _, err := io.ReadFull(r, buf); err == nil {
			t.Errorf("cut at %d of %d: read in full", cut, len(sealed))
		}
		_ = r.Close()
	}
	r, size, err := OpenBlobV2(v2Key, 7, name, bytes.NewReader(sealed), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, size)
	if _, err := io.ReadFull(r, buf); err != nil || !bytes.Equal(buf, content) {
		t.Errorf("read in full: %v", err)
	}
	if n, err := r.Read(buf[:1]); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("after the end: %d, %v", n, err)
	}
	_ = r.Close()
	if n, err := r.Read(buf[:1]); n != 0 || err == nil || errors.Is(err, io.EOF) {
		t.Errorf("after Close: %d, %v", n, err)
	}
	// One that holds more than it says, read for what it says: the byte
	// past it is found by the check, not by a Read past the size.
	twelve := []byte("the content\n")
	// Named after the 11 bytes it says: only the byte past them tells.
	name, sealed = hostile(t, twelve[:11], padded(cat(top(codecNone, 11), pieces(twelve))))
	r, size, err = OpenBlobV2(v2Key, 7, name, bytes.NewReader(sealed), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(r, make([]byte, size)); !errors.Is(err, ErrNotItsName) {
		t.Errorf("a blob holding more, read for what it says: %v", err)
	}
	_ = r.Close()
}

// failingAfter fails once n bytes have gone through it.
type failingAfter struct {
	n    int64
	err  error
	r    io.Reader
	w    io.Writer
	past int64
}

func (f *failingAfter) Read(p []byte) (int, error) {
	if f.past >= f.n {
		return 0, f.err
	}
	k, err := f.r.Read(p[:min(int64(len(p)), f.n-f.past)])
	f.past += int64(k)
	return k, err
}

func (f *failingAfter) Write(p []byte) (int, error) {
	if f.past+int64(len(p)) > f.n {
		return 0, f.err
	}
	f.past += int64(len(p))
	return f.w.Write(p)
}

// An error reading the content, or writing the blob, is returned as it is,
// wherever it falls, never taken for a content that changed (found by the
// review).
func TestSealingTellsItsOwnErrors(t *testing.T) {
	t.Parallel()
	content := noise(1 << 20) // so the blob is as long as the content
	sum := sha256.Sum256(content)
	name := BlobNameV2("m1", v2Key, sum, "")
	failure := errors.New("the disk failed")
	for _, at := range []int64{10, 100 << 10, 600 << 10} {
		src := &failingAfter{n: at, err: failure, r: bytes.NewReader(content)}
		if _, err := SealBlobV2(v2Key, 7, name, io.Discard, src, int64(len(content)), sum); !errors.Is(err, failure) || errors.Is(err, ErrChangedWhileRead) {
			t.Errorf("reading failed at %d: %v", at, err)
		}
	}
	// Writing fails too at the last bytes, which only the stream's Close
	// writes.
	var whole counting
	if _, err := SealBlobV2(v2Key, 7, name, &whole, bytes.NewReader(content), int64(len(content)), sum); err != nil {
		t.Fatal(err)
	}
	for _, at := range []int64{10, 100 << 10, 600 << 10, whole.n - 10} {
		dst := &failingAfter{n: at, err: failure, w: io.Discard}
		if _, err := SealBlobV2(v2Key, 7, name, dst, bytes.NewReader(content), int64(len(content)), sum); !errors.Is(err, failure) || errors.Is(err, ErrChangedWhileRead) {
			t.Errorf("writing failed at %d: %v", at, err)
		}
	}
}

// Small files are not told apart by their size: every payload is padded
// to 1 KiB at least (found by the review: a few bytes' difference showed).
func TestSmallBlobsV2AllSealToOneSize(t *testing.T) {
	t.Parallel()
	_, first := sealV2(t, nil)
	for _, n := range []int{1, 2, 3, 21, 40, 100, 500, 1000} {
		if _, sealed := sealV2(t, random(n)); len(sealed) != len(first) {
			t.Errorf("%d random bytes seal to %d, none to %d", n, len(sealed), len(first))
		}
	}
}

// generated yields n bytes of text without holding them.
type generated struct{ n, at int64 }

func (g *generated) Read(p []byte) (int, error) {
	if g.at >= g.n {
		return 0, io.EOF
	}
	line := "2026-12-02,acme,42.0,\"a line of a report that repeats\"\n"
	k := 0
	for k < len(p) && g.at < g.n {
		p[k] = line[g.at%int64(len(line))]
		k++
		g.at++
	}
	return k, nil
}

func sumOf(n int64) [sha256.Size]byte {
	h := sha256.New()
	_, _ = io.Copy(h, &generated{n: n})
	return [sha256.Size]byte(h.Sum(nil))
}

// peak runs f and returns the most heap held while it ran, sampled every
// 100 us with the collector running often, the pools of zstd's encoders and
// decoders emptied first.
func peak(f func()) uint64 {
	old := debug.SetGCPercent(5)
	defer debug.SetGCPercent(old)
	runtime.GC()
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	var top atomic.Uint64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > top.Load() {
				top.Store(m.HeapAlloc)
			}
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Microsecond):
			}
		}
	}()
	f()
	close(stop)
	<-done
	return top.Load() - min(top.Load(), base.HeapAlloc)
}

// Sealing and opening hold what a stream needs, not the content: the most
// heap held is about the same for content eight times larger, compressed
// or not. (Found by the review: the earlier test counted what was
// allocated, garbage too, and missed 19 MiB held by each seal.)
func TestBlobsV2AreNotHeldWhole(t *testing.T) {
	held := func(n int64, plain bool) uint64 {
		var src func() io.Reader
		var sum [sha256.Size]byte
		if plain {
			content := noise(int(n))
			sum = sha256.Sum256(content)
			src = func() io.Reader { return bytes.NewReader(content) }
		} else {
			sum = sumOf(n)
			src = func() io.Reader { return &generated{n: n} }
		}
		name := BlobNameV2("m1", v2Key, sum, "")
		f, err := os.CreateTemp(t.TempDir(), "blob")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		in := src()
		return peak(func() {
			if _, err := SealBlobV2(v2Key, 7, name, f, in, n, sum); err != nil {
				t.Fatal(err)
			}
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			r, _, err := OpenBlobV2(v2Key, 7, name, f, n)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := io.Copy(io.Discard, r); err != nil || got != n {
				t.Fatalf("read %d of %d, %v", got, n, err)
			}
			_ = r.Close()
		})
	}
	// Up to 1 MiB, an encoder of a window of 1 MiB: 2.6 MiB, not 9.6.
	if little := held(500<<10, false); little > 6<<20 {
		t.Errorf("%.1f MiB held for 500 KiB", float64(little)/(1<<20))
	}
	for _, plain := range []bool{false, true} {
		small, large := held(8<<20, plain), held(64<<20, plain)
		// Sealing's share is let go before opening takes its own, or after, as
		// the collector runs: compressed, 10 MiB or 18 are seen of either size.
		// Held against each other they are measured again while they differ, the
		// most seen of the small and the least of the large: content that is held
		// whole is more each time.
		for n := 0; n < 8 && large > small+8<<20; n++ {
			small, large = max(small, held(8<<20, plain)), min(large, held(64<<20, plain))
		}
		t.Logf("compressed %v: at most %.1f MiB held for 8 MiB, %.1f MiB for 64 MiB", !plain, float64(small)/(1<<20), float64(large)/(1<<20))
		if large > 24<<20 || large > small+8<<20 {
			t.Errorf("compressed %v: %.1f MiB held for 8 MiB of content and %.1f MiB for 64 MiB", !plain, float64(small)/(1<<20), float64(large)/(1<<20))
		}
	}
	// Plain noise of 64 MiB is held by the test itself: the measure above
	// is of what sealing and opening add to it.
}

// The reference blobs in testdata are blobs this version sealed, with
// v2Key, epoch 7, each beside its name: one of text, zstd in one piece, and
// one of bytes that do not compress, none in three pieces over three of the
// stream's chunks. testdata/blob_v2_reference.py, a second implementation
// (age's format, the stanza, the pieces, the padding, libzstd, the keyed
// name), opens them, checks their names, and prints the SHA-256 of what
// each holds: the values below. A change that would make blobs already on a
// remote unreadable fails here.
var referenceBlobs = []struct {
	file    string
	content func() []byte
	sum     string
}{
	{"blob-v2", func() []byte { return append(text(100<<10), []byte("the end\n")...) }, "6589f1e96656f98eb28591fe4b7d8c6f84e0841476f802353a8eb068b4a476ed"},
	{"blob-v2-none", func() []byte { return noise(150_000) }, "e7c28b67eea2c6eba30c0d40d63f4ea0472c80e04ebacf96142ba3bd14c18a5a"},
}

// noise returns n bytes that do not compress: SHA-256 of a counter.
func noise(n int) []byte {
	var out []byte
	for i := uint64(0); len(out) < n; i++ {
		sum := sha256.Sum256(binary.BigEndian.AppendUint64(nil, i))
		out = append(out, sum[:]...)
	}
	return out[:n]
}

func TestWhatThisVersionSealedAsABlobV2StillOpens(t *testing.T) {
	t.Parallel()
	for _, ref := range referenceBlobs {
		content := ref.content()
		name := BlobNameV2("m1", v2Key, sha256.Sum256(content), "")
		sealed, err := os.ReadFile("testdata/" + ref.file + ".age")
		if os.IsNotExist(err) && os.Getenv("RUKI_WRITE_TESTDATA") != "" {
			_, sealed = sealV2(t, content)
			if err := os.WriteFile("testdata/"+ref.file+".age", sealed, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile("testdata/"+ref.file+".name", []byte(name+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			err = nil
		}
		if err != nil {
			t.Fatal(err)
		}
		got, err := openV2(name, sealed, 1<<20)
		if err != nil {
			t.Fatalf("%s: %v", ref.file, err)
		}
		sum := sha256.Sum256(got)
		if !bytes.Equal(got, content) || hex.EncodeToString(sum[:]) != ref.sum {
			t.Errorf("%s: opened %d bytes, SHA-256 %x", ref.file, len(got), sum)
		}
	}
}

// encodedOf returns content as zstd writes it, in one frame.
func encodedOf(t *testing.T, content []byte) []byte {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = enc.Close() }()
	return enc.EncodeAll(content, nil)
}

// Blobs sealed and opened at once share zstd's encoders and decoders from
// pools: each must get its own, whole (run with -race).
func TestBlobsV2InParallel(t *testing.T) {
	t.Parallel()
	done := make(chan error)
	for g := range 8 {
		go func() {
			for i := range 20 {
				content := text(1000 + g*997 + i*7919)
				if i%3 == 0 {
					content = random(len(content))
				}
				sum := sha256.Sum256(content)
				name := BlobNameV2("m1", v2Key, sum, "")
				var out bytes.Buffer
				if _, err := SealBlobV2(v2Key, 7, name, &out, bytes.NewReader(content), int64(len(content)), sum); err != nil {
					done <- err
					return
				}
				got, err := openV2(name, out.Bytes(), 1<<30)
				if err != nil || !bytes.Equal(got, content) {
					done <- fmt.Errorf("goroutine %d, blob %d: %d bytes: %w", g, i, len(got), err)
					return
				}
			}
			done <- nil
		}()
	}
	for range 8 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

// pulled counts what is read of a source that never ends.
type pulled struct{ n int64 }

func (p *pulled) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = 'x'
	}
	p.n += int64(len(b))
	return len(b), nil
}

// A file that grows while it is sealed is read no further than its size
// said, and one byte to tell it grew: one being written without end does
// not keep the sealer reading.
func TestSealingReadsNoFurtherThanTheSize(t *testing.T) {
	t.Parallel()
	for _, size := range []int64{10, 200 << 10} {
		src := &pulled{}
		content := bytes.Repeat([]byte("x"), int(size))
		sum := sha256.Sum256(content)
		_, err := SealBlobV2(v2Key, 7, BlobNameV2("m1", v2Key, sum, ""), io.Discard, src, size, sum)
		if !errors.Is(err, ErrChangedWhileRead) || src.n > size+1+trialSize {
			t.Errorf("%d bytes said: %v, %d read", size, err, src.n)
		}
	}
}

// A blob tells zstd its content's size, so a reader of a small one holds a
// window of that size, not of 8 MiB.
func TestOpeningASmallBlobHoldsLittle(t *testing.T) {
	content := text(300 << 10)
	name, sealed := sealV2(t, content)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for range 10 {
		if _, err := openV2(name, sealed, 1<<20); err != nil {
			t.Fatal(err)
		}
	}
	runtime.ReadMemStats(&after)
	if each := (after.TotalAlloc - before.TotalAlloc) / 10; each > 4<<20 {
		t.Errorf("opening 300 KiB allocated %d KiB", each>>10)
	}
}

// counting counts what is written to it.
type counting struct{ n int64 }

func (c *counting) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

// A blob that says a small size and expands to much more gives no more than
// it says: a reader stops there, whatever a machine with the key wrote.
func TestABlobGivesNoMoreThanItSays(t *testing.T) {
	t.Parallel()
	bomb := encodedOf(t, make([]byte, 32<<20))
	var payload []byte
	payload = append(payload, top(codecZstd, 10)...)
	for len(bomb) > 0 {
		n := min(len(bomb), pieceSize)
		payload = append(payload, piece(bomb[:n])...)
		bomb = bomb[n:]
	}
	payload = append(payload, 0)
	name, sealed := hostile(t, []byte("0123456789"), payload)
	r, _, err := OpenBlobV2(v2Key, 7, name, bytes.NewReader(sealed), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	got := &counting{}
	if _, err := io.Copy(got, r); err == nil || got.n > 10 {
		t.Errorf("gave %d bytes, %v", got.n, err)
	}
}

// testdata/blob-v2-python.age was written by testdata/blob_v2_reference.py
// alone (--write), from the format's description, with libzstd: Go's reader
// opens what a writer it did not come from wrote.
func TestABlobV2AnotherImplementationWroteOpens(t *testing.T) {
	t.Parallel()
	sealed, err := os.ReadFile("testdata/blob-v2-python.age")
	if err != nil {
		t.Fatal(err)
	}
	name, err := os.ReadFile("testdata/blob-v2-python.name")
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Repeat([]byte("written by a second implementation\n"), 3000)
	if strings.TrimSpace(string(name)) != BlobNameV2("m1", v2Key, sha256.Sum256(want), "") {
		t.Fatalf("its name %q is not the content's", name)
	}
	got, err := openV2(strings.TrimSpace(string(name)), sealed, 1<<20)
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("opened %d bytes, %v", len(got), err)
	}
}

// python returns a Python that has the modules given, or skips the test.
func python(t *testing.T, modules string) string {
	t.Helper()
	for _, name := range []string{"python3", "python"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if exec.CommandContext(t.Context(), path, "-I", "-c", "import "+modules).Run() == nil {
			return path
		}
	}
	t.Skipf("no Python with %s", modules)
	return ""
}

// The second implementation opens the reference blobs this version sealed,
// as the sums pinned above say, when a Python with its modules is here.
func TestTheReferenceOpensTheBlobsV2(t *testing.T) {
	t.Parallel()
	out, err := exec.CommandContext(t.Context(), python(t, "cryptography, zstandard"), "-I", "testdata/blob_v2_reference.py").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, ref := range referenceBlobs {
		if !strings.Contains(string(out), ref.file+" codec") || !strings.Contains(string(out), "sha256: "+ref.sum) {
			t.Errorf("the reference says %s", out)
		}
	}
}

// stalling gives its content, then nothing, without an error, for ever.
type stalling struct {
	r     io.Reader
	after int64
	reads int
}

func (s *stalling) Read(p []byte) (int, error) {
	if s.after <= 0 {
		s.reads++
		return 0, nil
	}
	n, err := s.r.Read(p[:min(int64(len(p)), s.after)])
	s.after -= int64(n)
	return n, err
}

// A source that stops giving anything, without an error, is
// io.ErrNoProgress, at once, and never taken for a content that changed
// (found by the review: zstd's encoder read it for ever).
func TestSealingASourceThatStalls(t *testing.T) {
	t.Parallel()
	for _, content := range [][]byte{text(300 << 10), noise(300 << 10)} {
		sum := sha256.Sum256(content)
		src := &stalling{r: bytes.NewReader(content), after: 200 << 10}
		_, err := SealBlobV2(v2Key, 7, BlobNameV2("m1", v2Key, sum, ""), io.Discard, src, int64(len(content)), sum)
		if !errors.Is(err, io.ErrNoProgress) || errors.Is(err, ErrChangedWhileRead) || src.reads > 2*maxEmptyReads {
			t.Errorf("%v after %d empty reads", err, src.reads)
		}
	}
}
