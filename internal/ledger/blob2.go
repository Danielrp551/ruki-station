package ledger

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"math/bits"
	"strconv"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"

	"github.com/Danielrp551/ruki-station/internal/seal"
)

// Blobs of the second format hold working files (milestone 3): any size up
// to a limit, read and written as streams, never held whole. A blob is a
// sealed stream (seal.Stream: age's format, chunks of 64 KiB) bound to the
// epoch and the blob's name, holding:
//
//	codec           1 byte: 0 none, 2 zstd
//	content size    8 bytes, big-endian
//	pieces          the content as the codec writes it, in pieces of at
//	                most 64 KiB each led by its length as a uvarint, then a
//	                piece of length 0
//	padding         zeros, to the Padmé length of all the above, and of
//	                1 KiB at least
//
// zstd's frames must have a window, or a single-segment frame a content
// size, of at most 8 MiB: a reader refuses more, which it would have to
// hold. Frames that hold nothing after the content (empty, or skippable)
// are taken: what the blob gives still hashes to its name.
//
// The codec is zstd at its default level, or none when a trial on the first
// 64 KiB says the content does not shrink (images, video, archives, Office
// files: measured, research/09). The pieces tell where the content ends, so
// the padding can follow it without the compressed size being known before
// it is written. The padding hides a blob's exact size: Padmé leaves at most
// O(log log n) bits of it, for at most 12% more bytes (3% above 64 KiB),
// and no payload is shorter than 1 KiB, so small files are not told apart
// by their size (found by the review: a few bytes' difference showed). A
// reader takes exactly that padding, and the stream's end right after it.
//
// A blob is named by the SHA-256 of its content, under a key of its own
// (seal.NameOf): the scan's hash names a file without reading it again, and
// a reader checks, once it has read the whole content, that it hashes to
// the name.

const (
	codecNone = 0
	codecZstd = 2
)

// trialSize is how much of a content is tried before choosing its codec.
const trialSize = 64 << 10

// keptByTrial is how much of the trial zstd must keep, at most, for the
// content to be compressed: what saves less than 5% is stored as it is.
const keptByTrial = 0.95

// pieceSize is the most a piece holds: a reader refuses a longer one.
const pieceSize = 64 << 10

// minPayload is the length no payload is padded below.
const minPayload = 1 << 10

// zstdWindow is the window zstd compresses content larger than smallContent
// with, and the most a reader accepts: a blob asking for more was not
// written by this program, and would make a reader hold that much.
const zstdWindow = 8 << 20

// smallContent is the largest content compressed with a window of its size:
// a window, and the history zstd keeps for it, need be no larger than the
// content. Measured: an encoder holds 17.8 MiB at its peak with a window
// of 8 MiB, 9.6 MiB with WithLowerEncoderMem, 2.6 MiB with a window of
// 1 MiB (found by the review: each seal held 19 MiB). Larger windows pay on
// large files: on 450 MB of real logs, CSV and JSON a window of 8 MiB
// stored 22.5% against 23.1% at 1 MiB, and half on some JSON exports.
const smallContent = 1 << 20

// blobNameUse is what a v2 blob's name is taken as (seal.NameOf).
const blobNameUse = "blob-v2"

// BlobNameV2 returns where machine stores, in an epoch, the content whose
// SHA-256 is sum: under the machine, so no two machines ever write one
// name, and by a keyed name of the hash, so the remote learns nothing of
// the content from it. try is "" for the first place, as for BlobNameTry:
// another try gets a name of its own, with try as a suffix.
func BlobNameV2(machine string, key seal.EpochKey, sum [sha256.Size]byte, try string) string {
	if try == "" {
		return "blobs/" + machine + "/" + seal.NameOf(key, blobNameUse, sum[:])
	}
	return "blobs/" + machine + "/" + seal.NameOf(key, blobNameUse, sum[:], []byte(try)) + "." + try
}

// SealedLimitV2 is the most bytes a v2 blob of content of at most limit
// bytes can hold: zstd's worst case, the pieces' lengths, the padding, the
// stream's tags and header, and more.
func SealedLimitV2(limit int64) int64 { return limit + limit/4 + 64<<10 }

// ErrChangedWhileRead reports content that was not what its size and hash
// said when it was sealed: a file that changed while it was read. Nothing
// written is to be stored. An error reading the content or writing the
// blob is never this one: it is returned as it is.
var ErrChangedWhileRead = errors.New("ledger: the content changed while it was read")

// ErrNotItsName reports a blob that does not hold the content its name says.
var ErrNotItsName = errors.New("ledger: the blob does not hold the content its name says")

// SealBlobV2 seals the content src yields, size bytes whose SHA-256 is sum,
// as the blob to be stored at name, into dst, and returns how many bytes it
// wrote. It reads src once, holding at most about 10 MiB however large the
// content is (2.6 MiB up to 1 MiB of content, measured). Content that is
// not size bytes hashing to sum is ErrChangedWhileRead, and what was
// written to dst is not to be stored.
func SealBlobV2(key seal.EpochKey, epoch uint64, name string, dst io.Writer, src io.Reader, size int64, sum [sha256.Size]byte) (int64, error) {
	machine, try, err := parseBlobNameV2(name)
	switch {
	case err != nil:
		return 0, err
	case size < 0:
		return 0, fmt.Errorf("ledger: blob %s: a size of %d", name, size)
	case BlobNameV2(machine, key, sum, try) != name:
		// A blob stored under another content's name would never open.
		return 0, fmt.Errorf("%w: %s is not the name of the content to seal", ErrNotItsName, name)
	}
	out := &counter{w: dst}
	w, err := seal.Stream(key, out, blobContextV2(epoch, name)...)
	if err != nil {
		return 0, fmt.Errorf("ledger: %w", err)
	}
	// Read no more than one byte past size: a file that grew is told by it.
	in := &hasher{r: io.LimitReader(src, size+1), h: sha256.New()}
	br := bufio.NewReaderSize(in, trialSize)
	head, err := br.Peek(trialSize)
	if err != nil && !errors.Is(err, io.EOF) {
		return out.n, fmt.Errorf("ledger: reading the content of %s: %w", name, err)
	}
	payload := &counter{w: w}
	codec, trial := choose(head)
	var top [9]byte
	top[0] = codec
	binary.BigEndian.PutUint64(top[1:], uint64(size))
	_, err = payload.Write(top[:])
	pieces := &pieceWriter{w: payload}
	if err == nil {
		err = encode(pieces, br, codec, head, trial, size)
	}
	if err == nil {
		err = pieces.Close()
	}
	// Found by the review: an error reading the content, or writing the
	// blob, was taken for a content that changed, which a caller retries
	// later as normal: it is told as it is.
	switch {
	case in.err != nil:
		return out.n, fmt.Errorf("ledger: reading the content of %s: %w", name, in.err)
	case out.err != nil:
		return out.n, fmt.Errorf("ledger: writing blob %s: %w", name, out.err)
	case in.n != size || [sha256.Size]byte(in.h.Sum(nil)) != sum:
		return out.n, fmt.Errorf("%w: %d bytes read of %d", ErrChangedWhileRead, in.n, size)
	case err != nil:
		return out.n, fmt.Errorf("ledger: %w", err)
	}
	if err := pad(payload, padTo(payload.n)-payload.n); err != nil {
		return out.n, fmt.Errorf("ledger: writing blob %s: %w", name, err)
	}
	if err := w.Close(); err != nil {
		return out.n, fmt.Errorf("ledger: writing blob %s: %w", name, err)
	}
	return out.n, nil
}

// zstd's encoders and decoders are made once and kept for the next blob:
// each holds its tables and window, and making one for each of tens of
// thousands of small files cost 1.7 MB and about a millisecond each
// (measured).
var (
	smallEncoders = encoderPool(smallContent)
	largeEncoders = encoderPool(zstdWindow)
	decoders      = sync.Pool{New: func() any {
		dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(zstdWindow))
		if err != nil {
			panic(fmt.Sprintf("ledger: zstd's options: %v", err))
		}
		return dec
	}}
)

func encoderPool(window int) *sync.Pool {
	return &sync.Pool{New: func() any {
		enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1),
			zstd.WithWindowSize(window), zstd.WithLowerEncoderMem(true),
			zstd.WithEncoderCRC(false)) // the stream authenticates it
		if err != nil {
			panic(fmt.Sprintf("ledger: zstd's options: %v", err))
		}
		return enc
	}}
}

// encodersFor returns the encoders for a content of size bytes.
func encodersFor(size int64) *sync.Pool {
	if size <= smallContent {
		return smallEncoders
	}
	return largeEncoders
}

// choose returns the codec for content whose first bytes are head, and what
// zstd made of head when it is all the content: small contents are not
// compressed twice.
func choose(head []byte) (byte, []byte) {
	if len(head) == 0 {
		return codecNone, nil
	}
	enc := smallEncoders.Get().(*zstd.Encoder)
	defer smallEncoders.Put(enc)
	trial := enc.EncodeAll(head, nil)
	if float64(len(trial)) > keptByTrial*float64(len(head)) {
		return codecNone, nil
	}
	return codecZstd, trial
}

// encode writes the content br holds, size bytes whose first are head, to
// w with codec. A content shorter than the trial is written as the trial
// made it.
func encode(w io.Writer, br *bufio.Reader, codec byte, head, trial []byte, size int64) error {
	if codec == codecZstd && len(head) < trialSize {
		if _, err := br.Discard(len(head)); err != nil {
			return err
		}
		if _, err := w.Write(trial); err != nil {
			return err
		}
		// Anything past head would be a file that grew: drained, and told
		// by the size read.
		_, err := io.Copy(io.Discard, br)
		return err
	}
	if codec == codecNone {
		_, err := io.Copy(w, br)
		return err
	}
	// The frame says the content's size: a reader then holds a window no
	// larger than the content, and content of another size fails Close.
	pool := encodersFor(size)
	enc := pool.Get().(*zstd.Encoder)
	enc.ResetContentSize(w, size)
	if _, err := io.Copy(enc, br); err != nil {
		return err // the encoder, mid-frame, is not kept
	}
	if err := enc.Close(); err != nil {
		return err // as for a content of another size than said
	}
	enc.Reset(io.Discard) // lets go of w
	pool.Put(enc)
	return nil
}

// OpenBlobV2 returns a reader of the content of the v2 blob stored at name,
// read from src, and the content's size, at most limit. It reads src as the
// reader is read, holding about 9 MiB at most, zstd's window of 8 MiB
// (measured; found by the review: said "a few MiB"). The Read that gives the last
// byte of the content checks the whole blob first, and returns io.EOF with
// it: sealed with key for this epoch and name, unaltered, its padding all
// zeros and of its length, and its content hashing to its name; anything
// else is an error, and what was read is not to be used. A caller reading
// exactly the size it was given is checked too (found by the review: the
// check waited for a Read past the content). Close releases the reader.
func OpenBlobV2(key seal.EpochKey, epoch uint64, name string, src io.Reader, limit int64) (io.ReadCloser, int64, error) {
	machine, try, err := parseBlobNameV2(name)
	if err != nil {
		return nil, 0, err
	}
	plain, err := seal.OpenStream(key, src, blobContextV2(epoch, name)...)
	if err != nil {
		return nil, 0, fmt.Errorf("ledger: blob %s: %w", name, err)
	}
	taken := &taking{r: plain}
	br := bufio.NewReaderSize(taken, 64<<10)
	var top [9]byte
	if _, err := io.ReadFull(br, top[:]); err != nil {
		return nil, 0, fmt.Errorf("ledger: blob %s: %w", name, noEOF(err))
	}
	said := binary.BigEndian.Uint64(top[1:])
	if limit < 0 || said > math.MaxInt64 || int64(said) > limit { //nolint:gosec // G115: said is at most MaxInt64 there
		return nil, 0, fmt.Errorf("%w: %s holds %d bytes, more than %d", ErrTooLarge, name, said, limit)
	}
	size := int64(said) //nolint:gosec // G115: checked just above
	r := &blobReader{name: name, machine: machine, try: try, key: key, size: size,
		pieces: &pieceReader{r: br}, rest: br, taken: taken, h: sha256.New()}
	switch top[0] {
	case codecNone:
		r.content = r.pieces
	case codecZstd:
		dec := decoders.Get().(*zstd.Decoder)
		if err := dec.Reset(r.pieces); err != nil {
			return nil, 0, fmt.Errorf("ledger: blob %s: %w", name, err)
		}
		r.content, r.dec = dec, dec
	default:
		return nil, 0, fmt.Errorf("ledger: blob %s uses codec %d, which this program does not know", name, top[0])
	}
	return r, size, nil
}

// blobReader is the content of a v2 blob, checked as it is read.
type blobReader struct {
	name, machine, try string
	key                seal.EpochKey
	size               int64
	content            io.Reader
	dec                *zstd.Decoder
	pieces             *pieceReader
	rest               *bufio.Reader
	taken              *taking
	h                  hash.Hash
	n                  int64
	err                error
}

func (r *blobReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	n, err := r.content.Read(p)
	if int64(n) > r.size-r.n {
		r.err = fmt.Errorf("%w: %s holds more than the %d bytes it says", ErrNotItsName, r.name, r.size)
		return 0, r.err
	}
	r.n += int64(n)
	r.h.Write(p[:n])
	switch {
	case err != nil && !errors.Is(err, io.EOF):
		r.err = fmt.Errorf("ledger: blob %s: %w", r.name, err)
		return 0, r.err
	case err == nil && r.n < r.size:
		return n, nil
	}
	// All the content said is here, or the content ended: the blob is
	// checked whole before the last bytes are given.
	if r.err = r.end(err != nil); r.err != nil {
		return 0, r.err
	}
	r.err = io.EOF
	return n, io.EOF
}

// end checks, once the content is read, all it says and all that follows:
// the content's end, the padding, the stream's end, the name. ended says
// the content's reader has said its end already.
func (r *blobReader) end(ended bool) error {
	if r.n != r.size {
		return fmt.Errorf("%w: %s holds %d bytes, and says %d", ErrNotItsName, r.name, r.n, r.size)
	}
	var scratch [512]byte
	for !ended {
		n, err := r.content.Read(scratch[:])
		switch {
		case n > 0:
			return fmt.Errorf("%w: %s holds more than the %d bytes it says", ErrNotItsName, r.name, r.size)
		case errors.Is(err, io.EOF):
			ended = true
		case err != nil:
			return fmt.Errorf("ledger: blob %s: %w", r.name, err)
		}
	}
	// A guard: zstd's decoder reads the pieces to their end, looking for a
	// frame after the content, and fails on one it cannot read; any it can,
	// empty or skippable, gives nothing (found by the review: the comment
	// said more was refused).
	if n, err := r.pieces.Read(scratch[:]); n > 0 || !errors.Is(err, io.EOF) {
		return fmt.Errorf("ledger: blob %s: its pieces hold more than its content: %w", r.name, noEOF(err))
	}
	// The padding, exactly of its length, then the stream's end, where the
	// stream checks its last chunk.
	used := r.taken.n - int64(r.rest.Buffered())
	for left := padTo(used) - used; left > 0; {
		n, err := r.rest.Read(scratch[:min(int64(len(scratch)), left)])
		for _, b := range scratch[:n] {
			if b != 0 {
				return fmt.Errorf("ledger: blob %s: its padding is not zeros", r.name)
			}
		}
		left -= int64(n)
		if err != nil && (left > 0 || !errors.Is(err, io.EOF)) {
			return fmt.Errorf("ledger: blob %s: its padding: %w", r.name, noEOF(err))
		}
	}
	switch n, err := r.rest.Read(scratch[:1]); {
	case n > 0:
		return fmt.Errorf("ledger: blob %s: more than its padding follows its content", r.name)
	case !errors.Is(err, io.EOF):
		return fmt.Errorf("ledger: blob %s: after its padding: %w", r.name, err)
	}
	// The name is made again from the hash the content has: nothing of the
	// hash is in the name, which is keyed.
	if BlobNameV2(r.machine, r.key, [sha256.Size]byte(r.h.Sum(nil)), r.try) != r.name {
		return fmt.Errorf("%w: %s", ErrNotItsName, r.name)
	}
	return nil
}

// Close releases the reader, whose decoder serves the next blob.
func (r *blobReader) Close() error {
	if r.dec != nil {
		_ = r.dec.Reset(nil) // lets go of the blob
		decoders.Put(r.dec)
		r.dec = nil
	}
	r.content, r.pieces, r.rest, r.taken = nil, nil, nil, nil
	r.err = errors.New("ledger: the blob's reader is closed")
	return nil
}

// parseBlobNameV2 returns the machine and the try of a v2 blob's name, for
// the name to be made again from the content's hash once it is read.
func parseBlobNameV2(name string) (string, string, error) {
	rest, ok := strings.CutPrefix(name, "blobs/")
	machine, last, ok2 := strings.Cut(rest, "/")
	if !ok || !ok2 || machine == "" || last == "" {
		return "", "", fmt.Errorf("ledger: %q is not a blob's name", name)
	}
	_, try, _ := strings.Cut(last, ".")
	return machine, try, nil
}

// counter counts what is written through it, and keeps its first error.
type counter struct {
	w   io.Writer
	n   int64
	err error
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	if err != nil && c.err == nil {
		c.err = err
	}
	return n, err
}

// hasher hashes and counts what is read through it, and keeps its first
// error other than the end. A source that gives nothing many times over,
// without an error, is io.ErrNoProgress (found by the review: zstd's
// encoder read it for ever, and bufio's own guard was taken for a content
// that changed).
type hasher struct {
	r     io.Reader
	h     hash.Hash
	n     int64
	err   error
	empty int
}

// maxEmptyReads is how many reads in a row may give nothing, as bufio's.
const maxEmptyReads = 100

func (h *hasher) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	h.h.Write(p[:n])
	h.n += int64(n)
	if n == 0 && err == nil && len(p) > 0 {
		if h.empty++; h.empty >= maxEmptyReads {
			err = io.ErrNoProgress
		}
	} else {
		h.empty = 0
	}
	if err != nil && !errors.Is(err, io.EOF) && h.err == nil {
		h.err = err
	}
	return n, err
}

// taking counts what is read through it.
type taking struct {
	r io.Reader
	n int64
}

func (t *taking) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	t.n += int64(n)
	return n, err
}

// pieceWriter writes what it is given in pieces, each led by its length.
type pieceWriter struct {
	w   io.Writer
	buf []byte
}

func (p *pieceWriter) Write(b []byte) (int, error) {
	n := len(b)
	for len(b) > 0 {
		room := pieceSize - len(p.buf)
		take := min(room, len(b))
		p.buf = append(p.buf, b[:take]...)
		b = b[take:]
		if len(p.buf) == pieceSize {
			if err := p.flush(); err != nil {
				return 0, err
			}
		}
	}
	return n, nil
}

func (p *pieceWriter) flush() error {
	if len(p.buf) == 0 {
		return nil
	}
	if _, err := p.w.Write(binary.AppendUvarint(nil, uint64(len(p.buf)))); err != nil { //nolint:gosec // G115: a length is never negative
		return err
	}
	if _, err := p.w.Write(p.buf); err != nil {
		return err
	}
	p.buf = p.buf[:0]
	return nil
}

// Close writes what is left, and the piece of length 0 that ends them.
func (p *pieceWriter) Close() error {
	if err := p.flush(); err != nil {
		return err
	}
	_, err := p.w.Write([]byte{0})
	return err
}

// pieceReader reads the pieces a pieceWriter wrote, to the piece of length
// 0, where it says io.EOF.
type pieceReader struct {
	r    *bufio.Reader
	left int
	done bool
}

func (p *pieceReader) Read(b []byte) (int, error) {
	if p.done {
		return 0, io.EOF
	}
	if p.left == 0 {
		n, err := binary.ReadUvarint(p.r)
		if err != nil {
			return 0, fmt.Errorf("a piece's length: %w", noEOF(err))
		}
		if n > pieceSize {
			return 0, fmt.Errorf("a piece of %d bytes, more than any written", n)
		}
		if n == 0 {
			p.done = true
			return 0, io.EOF
		}
		p.left = int(n) // at most pieceSize
	}
	n, err := p.r.Read(b[:min(len(b), p.left)])
	p.left -= n
	if errors.Is(err, io.EOF) {
		return n, io.ErrUnexpectedEOF // the end comes only after the last piece
	}
	return n, err
}

// noEOF makes an end met where more was due an unexpected one.
func noEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// pad writes n zeros to w.
func pad(w io.Writer, n int64) error {
	zeros := make([]byte, min(n, 32<<10))
	for n > 0 {
		k, err := w.Write(zeros[:min(int64(len(zeros)), n)])
		if err != nil {
			return err
		}
		n -= int64(k)
	}
	return nil
}

// padTo returns the length a payload of n bytes is padded to.
func padTo(n int64) int64 { return padme(max(n, minPayload)) }

// padme returns the length Padmé pads n to (Nikitin et al., "Reducing
// Metadata Leakage from Encrypted Files and Communication with PURBs",
// PETS 2019): n rounded up so that only its top floor(log2 e)+1 bits after
// the first may be ones, where e = floor(log2 n). It never adds more than
// 12% (at most 3% from 64 KiB), and leaves O(log log n) bits of n.
func padme(n int64) int64 {
	if n < 2 {
		return n
	}
	e := bits.Len64(uint64(n)) - 1
	s := bits.Len(uint(e)) // e is at least 1 here
	mask := int64(1)<<(e-s) - 1
	return (n + mask) &^ mask
}

func blobContextV2(epoch uint64, name string) []string {
	return []string{"blob-v2", strconv.FormatUint(epoch, 10), name}
}
