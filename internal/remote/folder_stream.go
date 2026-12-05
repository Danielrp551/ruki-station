package remote

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"strconv"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// ErrSum reports bytes that are not the ones their SHA-256 named: a file
// that changed after it was hashed, or a body altered on its way.
var ErrSum = errors.New("remote: the bytes are not the ones their SHA-256 names")

// errBodyCut reports a body that did not arrive whole: it ended before the
// length it said, or reading it failed. The sender's doing, as a client
// that hung up, never the storage's.
var errBodyCut = errors.New("remote: the body did not arrive whole")

// Stat returns the size of the object called name and a tag of its size and
// time. An object is never replaced in a folder, so the tag changes only if
// someone writes the folder behind the remote's back, and not always then:
// it is a change detector, as every Tag is.
func (f *Folder) Stat(ctx context.Context, name string) (Info, error) {
	path, err := f.object(ctx, name)
	if err != nil {
		return Info{}, err
	}
	info, err := os.Lstat(path) //nolint:gosec // G703: a name in the grammar (CheckName), below the root
	if err != nil {
		return Info{}, fmt.Errorf("remote: %w", err)
	}
	return Info{Size: info.Size(), Tag: folderTag(info)}, nil
}

// folderTag is a tag of a file's size and modification time.
func folderTag(info fs.FileInfo) string {
	return strconv.FormatInt(info.Size(), 16) + "-" + strconv.FormatInt(info.ModTime().UnixNano(), 16)
}

// PutFile stores the size bytes body holds under name if the name is free,
// and only if their SHA-256 is sum.
func (f *Folder) PutFile(ctx context.Context, name string, body io.ReaderAt, size int64, sum [32]byte) error {
	if size < 0 {
		return fmt.Errorf("remote: storing %s: a body of %d bytes", name, size)
	}
	return f.putFrom(ctx, name, io.NewSectionReader(body, 0, size), size, func(got [32]byte) error {
		if got != sum {
			return fmt.Errorf("%w: %s", ErrSum, name)
		}
		return nil
	})
}

// putFrom stores size bytes read from r under name if the name is free: they
// are written to a temporary file while hashed, and the name is given only
// when there were exactly size of them and check takes their SHA-256. A
// server streams a request's body through it, so that a large object costs
// it a file, not its size in memory.
func (f *Folder) putFrom(ctx context.Context, name string, r io.Reader, size int64, check func([32]byte) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := f.path(name)
	if err != nil {
		return err
	}
	if err := f.makeFolders(name); err != nil {
		return err
	}
	in := &hashing{r: contextReader{ctx, io.LimitReader(r, past(size))}, h: sha256.New()}
	err = atomicfile.CreateNewFrom(path, in, func() error {
		if in.n != size {
			return fmt.Errorf("%w: %d bytes came of the %d said", errBodyCut, in.n, size)
		}
		var sum [32]byte
		in.h.Sum(sum[:0])
		return check(sum)
	})
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return fmt.Errorf("remote: storing %s: %w: %w", name, errBodyCut, ctx.Err())
	case in.err != nil:
		return fmt.Errorf("remote: storing %s: %w: %w", name, errBodyCut, in.err)
	}
	return fmt.Errorf("remote: storing %s: %w", name, err)
}

// GetTo writes the object called name, of at most limit bytes, to sink.
func (f *Folder) GetTo(ctx context.Context, name string, limit int64, sink Sink) (Info, error) {
	if limit < 0 {
		return Info{}, fmt.Errorf("remote: a limit of %d bytes", limit)
	}
	file, info, err := f.open(ctx, name)
	if err != nil {
		return Info{}, err
	}
	defer func() { _ = file.Close() }()
	if info.Size() > limit {
		return Info{}, fmt.Errorf("%w: %s holds %d bytes, more than %d", ErrTooLarge, name, info.Size(), limit)
	}
	if err := sink.Reset(); err != nil {
		return Info{}, err
	}
	out := &sinkWriter{w: sink}
	n, err := io.Copy(out, io.LimitReader(contextReader{ctx, file}, past(limit)))
	switch {
	case out.err != nil:
		return Info{}, out.err
	case err != nil:
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Info{}, ctxErr
		}
		return Info{}, fmt.Errorf("remote: reading %s: %w", name, err)
	case n > limit:
		return Info{}, fmt.Errorf("%w: %s holds more than %d bytes", ErrTooLarge, name, limit)
	case n != info.Size():
		return Info{}, fmt.Errorf("remote: reading %s: %d bytes of the %d it held", name, n, info.Size())
	}
	return Info{Size: n, Tag: folderTag(info)}, nil
}

// open opens the object called name to read it, once every check a read
// makes has passed, and returns it with what the open file says of itself.
func (f *Folder) open(ctx context.Context, name string) (*os.File, fs.FileInfo, error) {
	path, err := f.object(ctx, name)
	if err != nil {
		return nil, nil, err
	}
	file, err := atomicfile.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("remote: %w", err)
	}
	info, err := file.Stat()
	switch {
	case err != nil:
		_ = file.Close()
		return nil, nil, fmt.Errorf("remote: %w", err)
	case info.IsDir():
		_ = file.Close()
		return nil, nil, fmt.Errorf("remote: %s %w", path, errNotObject)
	}
	return file, info, nil
}

// hashing hashes and counts what is read through it, and keeps the error a
// read failed with, if any.
type hashing struct {
	r   io.Reader
	h   hash.Hash
	n   int64
	err error
}

func (h *hashing) Read(b []byte) (int, error) {
	n, err := h.r.Read(b)
	h.h.Write(b[:n])
	h.n += int64(n)
	if err != nil && !errors.Is(err, io.EOF) {
		h.err = err
	}
	return n, err
}

// contextReader stops reading once its context is done, so that a large
// copy stops when asked.
type contextReader struct {
	ctx context.Context //nolint:containedctx // a reader's Read takes no context
	r   io.Reader
}

func (c contextReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}

// sinkWriter keeps the sink's own error apart from the source's: a disk
// full where the object goes is not a read to try again.
type sinkWriter struct {
	w   io.Writer
	err error
}

func (s *sinkWriter) Write(b []byte) (int, error) {
	n, err := s.w.Write(b)
	if err != nil {
		s.err = err
	}
	return n, err
}
