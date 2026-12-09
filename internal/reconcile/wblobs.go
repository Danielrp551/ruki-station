package reconcile

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// The workspace class's contents on their way to and from the remote
// (design, items 7 and 8): a file is sealed from disk into a temp of the
// state folder, put from there, the temp removed; a blob is fetched into a
// temp, opened from it as it is read, the temp removed once read. Through a
// remote that streams, as every remote here does, nothing holds a whole
// content: sealing holds about 10 MiB, opening about 9 MiB, whatever the
// size (measured, 64 MiB that compress: 11.1 and 9.6 MiB; that do not: 2.0
// and 1.4 MiB). The temps are atomicfile's, so what a stop leaves is
// swept when the store is next opened.

// contentNameUse is what a workspace version's Content names: the content's
// SHA-256 under a key of its own, so the scan's hash names a file without
// reading it again and reveals nothing of it to the remote.
const contentNameUse = "content-v2"

// contentName is the Content of a workspace version of a content whose
// SHA-256 is sum.
func (s *session) contentName(sum [sha256.Size]byte) string {
	return seal.NameOf(s.key, contentNameUse, sum[:])
}

// storeBlob stores the content of the file at full, of size bytes hashing
// to sum as the scan read it, as this machine's blob of that content, and
// returns the blob's name. A content this machine stored before is not
// stored again (the blob journal). A file that is not what the scan read
// is ledger.ErrChangedWhileRead, and nothing is stored: the next scan
// reads it again.
//
// A name already taken is taken by this content when a cycle stopped after
// storing it and before keeping that it did: the blob there is read and its
// content checked, and kept if it is this one. Otherwise, as the content of
// another (a remote tampered with), the next of the content's names is
// tried, and once they are all taken, a name with a random part no one can
// tell beforehand, as memory's BlobNameAfterTries (found by the independent
// review: a remote that took every name stopped the content for good). A
// content no name holds is an error matching remote.ErrConflict.
//
// storeBlob may run in several goroutines at once, the cycle's 8 puts,
// while nothing else writes the store: found by the independent review, two
// at once took the process down.
func (s *session) storeBlob(ctx context.Context, full string, size int64, sum [sha256.Size]byte) (string, error) {
	key := hex.EncodeToString(sum[:])
	s.storeMu.Lock()
	name, ok := s.store.blob(key)
	s.storeMu.Unlock()
	if ok {
		return name, nil
	}
	// A preview's session puts nothing, and names the blob as the first
	// try would (wpreview.go).
	if s.dry {
		return ledger.BlobNameV2(s.m.Identity.Machine, s.key, sum, ""), nil
	}
	for try := range ledger.BlobTries + 1 {
		// Found by the independent review: sealing up to the largest file
		// for a cycle already stopped is not done.
		if err := ctx.Err(); err != nil {
			return "", err
		}
		suffix := ""
		switch {
		case try == ledger.BlobTries:
			var nonce [8]byte
			_, _ = rand.Read(nonce[:])
			suffix = "r" + hex.EncodeToString(nonce[:])
		case try > 0:
			suffix = strconv.Itoa(try)
		}
		name := ledger.BlobNameV2(s.m.Identity.Machine, s.key, sum, suffix)
		err := s.putBlob(ctx, name, full, size, sum)
		if errors.Is(err, fs.ErrExist) {
			ours, herr := s.holds(ctx, name, size)
			if herr != nil {
				return "", herr
			}
			if !ours {
				continue
			}
			err = nil
		}
		if err != nil {
			return "", err
		}
		s.storeMu.Lock()
		err = s.store.storedBlob(key, name)
		s.storeMu.Unlock()
		if err != nil {
			return "", err
		}
		return name, nil
	}
	return "", fmt.Errorf("%w: every name of the content of %s is taken by other content", remote.ErrConflict, full)
}

// errUnreadable reports a file that cannot be opened to be sealed: held by
// another program that shares no reading (Access, Outlook), or denied.
var errUnreadable = errors.New("reconcile: the file cannot be read now")

// putBlob seals the file at full as the blob called name into a temp, and
// puts it, hashing it as it is sealed for the remote's check.
func (s *session) putBlob(ctx context.Context, name, full string, size int64, sum [sha256.Size]byte) error {
	src, err := atomicfile.OpenNow(full)
	if err != nil {
		return fmt.Errorf("%w: %w", errUnreadable, err)
	}
	defer func() { _ = src.Close() }()
	temp, err := os.CreateTemp(s.m.State, atomicfile.TempPrefix+"seal-*")
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	defer func() {
		_ = temp.Close()
		_ = os.Remove(temp.Name())
	}()
	h := sha256.New()
	n, err := ledger.SealBlobV2(s.key, s.state.Epoch, name, io.MultiWriter(temp, h), src, size, sum)
	if err != nil {
		return err
	}
	if st, ok := s.m.Remote.(remote.Streamer); ok {
		return st.PutFile(ctx, name, temp, n, [sha256.Size]byte(h.Sum(nil)))
	}
	sealed, err := io.ReadAll(io.NewSectionReader(temp, 0, n))
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	return s.m.Remote.Put(ctx, name, sealed)
}

// holds tells whether the blob called name holds the content of size bytes
// named by it, reading it through: a blob that opens and reads whole under
// a name holds the content the name says (ledger.OpenBlobV2 checks it). A
// blob that does not is another's; one that cannot be fetched is an error.
func (s *session) holds(ctx context.Context, name string, size int64) (bool, error) {
	rc, _, err := s.openBlob(ctx, name, size)
	// An object larger than any blob of this content is another's: found
	// by the independent review, it stopped the content at every cycle.
	if errors.Is(err, errBlobUnread) || errors.Is(err, remote.ErrTooLarge) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = rc.Close() }()
	if _, err := io.Copy(io.Discard, rc); err != nil {
		// Read from the temp: what fails is the blob's own check.
		return false, nil //nolint:nilerr // a blob that does not read whole is not this content
	}
	return true, nil
}

// errBlobUnread reports a blob fetched that does not open: not sealed with
// this group's key for its name, altered, or of more than the limit.
var errBlobUnread = errors.New("reconcile: the blob does not open")

// openBlob fetches the blob called name into a temp and returns a reader
// of its content, of at most limit bytes, and the content's size. The blob
// is checked whole by the Read that gives the content's last byte
// (ledger.OpenBlobV2): what was read before is not to be kept unless that
// Read succeeds. Close removes the temp. A blob not there is an error
// matching fs.ErrNotExist.
func (s *session) openBlob(ctx context.Context, name string, limit int64) (io.ReadCloser, int64, error) {
	path, _, err := s.fetchBlob(ctx, name, limit)
	if err != nil {
		return nil, 0, err
	}
	rc, size, err := s.openFetched(path, name, limit)
	if err != nil {
		_ = os.Remove(path)
		return nil, 0, err
	}
	return &blobReader{rc: rc, drop: func() { _ = os.Remove(path) }}, size, nil
}

// fetchBlob fetches the blob called name, of a content of at most limit
// bytes, into a temp of the state folder, and returns the temp's path and
// the blob's sealed size. It opens nothing: what the blob holds is checked
// when the temp is opened (openFetched). The caller removes the temp. A
// blob not there is an error matching fs.ErrNotExist.
func (s *session) fetchBlob(ctx context.Context, name string, limit int64) (string, int64, error) {
	temp, err := os.CreateTemp(s.m.State, atomicfile.TempPrefix+"fetch-*")
	if err != nil {
		return "", 0, fmt.Errorf("reconcile: %w", err)
	}
	var n int64
	sealedLimit := ledger.SealedLimitV2(limit)
	if st, ok := s.m.Remote.(remote.Streamer); ok {
		var info remote.Info
		info, err = st.GetTo(ctx, name, sealedLimit, fileSink{temp})
		n = info.Size
	} else {
		var sealed []byte
		if sealed, err = s.m.Remote.Get(ctx, name, sealedLimit); err == nil {
			n, err = io.Copy(temp, bytes.NewReader(sealed))
		}
	}
	if cerr := temp.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("reconcile: %w", cerr)
	}
	if err != nil {
		_ = os.Remove(temp.Name())
		return "", 0, err
	}
	return temp.Name(), n, nil
}

// openFetched opens the blob called name that fetchBlob put in the temp at
// path, and returns a reader of its content, of at most limit bytes, and
// the content's size. The blob is checked whole by the Read that gives the
// content's last byte (ledger.OpenBlobV2): what was read before is not to
// be kept unless that Read succeeds. Close closes the temp, and leaves it.
func (s *session) openFetched(path, name string, limit int64) (io.ReadCloser, int64, error) {
	f, err := os.Open(path) //nolint:gosec // G304: a temp of this machine's own state folder
	if err != nil {
		// Held by another program a moment (a scanner): the file waits for
		// the next cycle, as a blob that does not open (found by the
		// independent review of step 13a: it stopped the cycle).
		return nil, 0, fmt.Errorf("%w: %s: %w", errBlobUnread, name, err)
	}
	rc, size, err := ledger.OpenBlobV2(s.key, s.state.Epoch, name, f, limit)
	if err != nil {
		_ = f.Close()
		return nil, 0, fmt.Errorf("%w: %s: %w", errBlobUnread, name, err)
	}
	return &blobReader{rc: rc, drop: func() { _ = f.Close() }}, size, nil
}

// blobReader is the content of a fetched blob, its temp removed when
// closed.
type blobReader struct {
	rc   io.ReadCloser
	drop func()
}

func (f *blobReader) Read(p []byte) (int, error) { return f.rc.Read(p) }

func (f *blobReader) Close() error {
	err := f.rc.Close()
	f.drop()
	return err
}

// fileSink is a remote.Sink of a temp file: emptied for every try.
type fileSink struct{ f *os.File }

func (s fileSink) Write(p []byte) (int, error) { return s.f.Write(p) }

func (s fileSink) Reset() error {
	if err := s.f.Truncate(0); err != nil {
		return err
	}
	_, err := s.f.Seek(0, io.SeekStart)
	return err
}
