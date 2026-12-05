package reconcile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// putting is a folder remote that counts the blobs put.
type putting struct {
	*remote.Folder
	mu   sync.Mutex
	puts int
}

func (p *putting) PutFile(ctx context.Context, name string, body io.ReaderAt, size int64, sum [32]byte) error {
	p.mu.Lock()
	p.puts++
	p.mu.Unlock()
	return p.Folder.PutFile(ctx, name, body, size, sum)
}

// onDisk writes content to a file of its own and returns its path and the
// content's SHA-256.
func onDisk(t *testing.T, content []byte) (string, [sha256.Size]byte) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, sha256.Sum256(content)
}

// readBlob reads the content of the blob called name through m's session.
func readBlob(t *testing.T, s *session, name string, limit int64) ([]byte, error) {
	t.Helper()
	rc, size, err := s.openBlob(ctx, name, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	got, err := io.ReadAll(rc)
	if err == nil && int64(len(got)) != size {
		t.Errorf("a blob read %d bytes and said it held %d", len(got), size)
	}
	return got, err
}

// temps returns the names of the temps left in dir.
func temps(t *testing.T, dir string) []string {
	t.Helper()
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range des {
		if strings.HasPrefix(d.Name(), ".tmp-") {
			out = append(out, d.Name())
		}
	}
	return out
}

// A content is stored once, under its name, kept in the blob journal; the
// other machine reads it back; nothing is left in either state folder.
func TestAWorkspaceContentIsStoredOnceAndReadBack(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := workspacePair(t)
	p := &putting{Folder: laptop.Remote.(*remote.Folder)}
	laptop.Remote = p
	content := []byte("a workspace file\n")
	path, sum := onDisk(t, content)
	s := openSession(t, laptop)
	name, err := s.storeBlob(ctx, path, int64(len(content)), sum)
	if err != nil {
		t.Fatal(err)
	}
	if want := ledger.BlobNameV2(laptop.Identity.Machine, s.key, sum, ""); name != want {
		t.Errorf("stored as %s, want %s", name, want)
	}
	if again, err := s.storeBlob(ctx, path, int64(len(content)), sum); err != nil || again != name || p.puts != 1 {
		t.Errorf("stored again: %s, %v, %d puts", again, err, p.puts)
	}
	s.close()
	if left := temps(t, laptop.State); len(left) != 0 {
		t.Errorf("left in the laptop's state: %q", left)
	}
	other := openSession(t, pc)
	got, err := readBlob(t, other, name, 1<<20)
	if err != nil || !bytes.Equal(got, content) {
		t.Errorf("read back %q, %v", got, err)
	}
	if left := temps(t, pc.State); len(left) != 0 {
		t.Errorf("left in the PC's state: %q", left)
	}
	if _, _, err := other.openBlob(ctx, name+"x", 1<<20); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a blob not there = %v", err)
	}
	if left := temps(t, pc.State); len(left) != 0 {
		t.Errorf("left after a blob not there: %q", left)
	}
}

// A name taken that cannot be read now is an error: the content is not put
// under another of its names for want of a reading.
func TestAWorkspaceContentWhoseNameCannotBeReadIsNotRenamed(t *testing.T) {
	t.Parallel()
	laptop, _, _ := workspacePair(t)
	content := []byte("taken, unread\n")
	path, sum := onDisk(t, content)
	s := openSession(t, laptop)
	first := ledger.BlobNameV2(laptop.Identity.Machine, s.key, sum, "")
	if err := s.putBlob(ctx, first, path, int64(len(content)), sum); err != nil {
		t.Fatal(err)
	}
	f := &flaky{Remote: laptop.Remote}
	f.fail = func(name string) bool { return name == first }
	s.m.Remote = f
	if name, err := s.storeBlob(ctx, path, int64(len(content)), sum); !errors.Is(err, errReset) {
		t.Errorf("a content whose name cannot be read now = %s, %v", name, err)
	}
	if _, ok := s.store.blob(sumKey(sum)); ok {
		t.Error("a content whose name could not be read was kept as stored")
	}
}

// full is a remote every name of which is taken, by bytes that are no blob.
type full struct{ *remote.Folder }

func (full) PutFile(context.Context, string, io.ReaderAt, int64, [32]byte) error {
	return fs.ErrExist
}

func (full) GetTo(_ context.Context, _ string, _ int64, sink remote.Sink) (remote.Info, error) {
	_, err := sink.Write([]byte("no blob at all"))
	return remote.Info{Size: 14}, err
}

// A content no name of which is free, the random one included, is a
// conflict, which the cycle tells from an error that stops it.
func TestAContentNoNameHoldsIsAConflict(t *testing.T) {
	t.Parallel()
	laptop, _, _ := workspacePair(t)
	laptop.Remote = full{laptop.Remote.(*remote.Folder)}
	content := []byte("nowhere\n")
	path, sum := onDisk(t, content)
	s := openSession(t, laptop)
	if name, err := s.storeBlob(ctx, path, int64(len(content)), sum); !errors.Is(err, remote.ErrConflict) {
		t.Errorf("a content no name holds = %s, %v", name, err)
	}
}

// A cycle stopped seals nothing more: found by the independent review,
// each try read and sealed the largest file for nothing.
func TestAContentIsNotSealedForACycleStopped(t *testing.T) {
	t.Parallel()
	laptop, _, _ := workspacePair(t)
	p := &putting{Folder: laptop.Remote.(*remote.Folder)}
	laptop.Remote = p
	content := []byte("never sealed\n")
	path, sum := onDisk(t, content)
	s := openSession(t, laptop)
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.storeBlob(stopped, path, int64(len(content)), sum); !errors.Is(err, context.Canceled) {
		t.Errorf("a content stored for a cycle stopped = %v", err)
	}
	if p.puts != 0 {
		t.Errorf("a cycle stopped put %d blobs", p.puts)
	}
}

// A file sink is emptied for each try: a try cut short leaves nothing of
// itself in what the next one writes.
func TestAFileSinkIsEmptiedForEachTry(t *testing.T) {
	t.Parallel()
	f, err := os.Create(filepath.Join(t.TempDir(), "sink"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	sink := fileSink{f}
	if _, err := sink.Write([]byte("a first try, cut short")); err != nil {
		t.Fatal(err)
	}
	if err := sink.Reset(); err != nil {
		t.Fatal(err)
	}
	if _, err := sink.Write([]byte("whole")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(f.Name()); string(got) != "whole" {
		t.Errorf("the sink holds %q", got)
	}
}

func sumKey(sum [sha256.Size]byte) string { return hex.EncodeToString(sum[:]) }

// A content is named alike by every machine of its group, which is how a
// receiver tells a content is the one its version names, and differently
// by another group, so its name tells the remote nothing; a content name is
// never a blob's.
func TestAWorkspaceContentIsNamedByItsGroup(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := workspacePair(t)
	other, _, _ := workspacePair(t)
	sum := sha256.Sum256([]byte("one content\n"))
	a, b, c := openSession(t, laptop), openSession(t, pc), openSession(t, other)
	if a.contentName(sum) != b.contentName(sum) {
		t.Error("two machines of one group name one content differently")
	}
	if a.contentName(sum) == c.contentName(sum) {
		t.Error("two groups name one content alike")
	}
	if a.contentName(sum) == a.contentName(sha256.Sum256([]byte("another\n"))) {
		t.Error("two contents have one name")
	}
	if blob := ledger.BlobNameV2(laptop.Identity.Machine, a.key, sum, ""); strings.HasSuffix(blob, a.contentName(sum)) {
		t.Error("a content's name is its blob's")
	}
}

// A file that is not what its scan read is not stored, and nothing is left.
func TestAWorkspaceFileChangedSinceItsScanIsNotStored(t *testing.T) {
	t.Parallel()
	laptop, _, root := workspacePair(t)
	path, sum := onDisk(t, []byte("as scanned\n"))
	if err := os.WriteFile(path, []byte("as edited since\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := openSession(t, laptop)
	if _, err := s.storeBlob(ctx, path, int64(len("as scanned\n")), sum); !errors.Is(err, ledger.ErrChangedWhileRead) {
		t.Errorf("a file changed since its scan, stored = %v", err)
	}
	name := ledger.BlobNameV2(laptop.Identity.Machine, s.key, sum, "")
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(name))); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("something was stored: %v", err)
	}
	if left := temps(t, laptop.State); len(left) != 0 {
		t.Errorf("left: %q", left)
	}
}

// A name taken by this very content, stored by a cycle stopped before it
// kept that it did, is taken as stored; a name taken by other bytes, as a
// remote tampered with leaves, makes the content go under its next name.
func TestAWorkspaceContentWhoseNameIsTaken(t *testing.T) {
	t.Parallel()
	laptop, pc, root := workspacePair(t)
	content := []byte("taken\n")
	path, sum := onDisk(t, content)
	s := openSession(t, laptop)
	first := ledger.BlobNameV2(laptop.Identity.Machine, s.key, sum, "")
	if err := s.putBlob(ctx, first, path, int64(len(content)), sum); err != nil {
		t.Fatal(err)
	}
	if name, err := s.storeBlob(ctx, path, int64(len(content)), sum); err != nil || name != first {
		t.Errorf("a content its own name already holds: %s, %v", name, err)
	}

	other := []byte("planted under another's name\n")
	opath, osum := onDisk(t, other)
	planted := ledger.BlobNameV2(laptop.Identity.Machine, s.key, osum, "")
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, filepath.FromSlash(planted))), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(planted)), []byte("not a blob at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, err := s.storeBlob(ctx, opath, int64(len(other)), osum)
	if err != nil || name != ledger.BlobNameV2(laptop.Identity.Machine, s.key, osum, "1") {
		t.Fatalf("a content whose name holds other bytes: %s, %v", name, err)
	}
	s.close()
	reader := openSession(t, pc)
	if got, err := readBlob(t, reader, name, 1<<20); err != nil || !bytes.Equal(got, other) {
		t.Errorf("read under its next name: %q, %v", got, err)
	}
	if _, err := readBlob(t, reader, planted, 1<<20); !errors.Is(err, errBlobUnread) {
		t.Errorf("the planted bytes read as a blob: %v", err)
	}
}

// A blob altered on the remote, or of more than the limit, is not read:
// its check fails by the end of the content at the latest.
func TestAWorkspaceBlobAlteredIsNotRead(t *testing.T) {
	t.Parallel()
	laptop, pc, root := workspacePair(t)
	content := bytes.Repeat([]byte("a blob\n"), 1000)
	path, sum := onDisk(t, content)
	s := openSession(t, laptop)
	name, err := s.storeBlob(ctx, path, int64(len(content)), sum)
	if err != nil {
		t.Fatal(err)
	}
	s.close()
	reader := openSession(t, pc)
	if _, err := readBlob(t, reader, name, int64(len(content))-1); err == nil {
		t.Error("a blob of more than the limit was read")
	}
	full := filepath.Join(root, filepath.FromSlash(name))
	sealed, err := os.ReadFile(full)
	if err != nil {
		t.Fatal(err)
	}
	sealed[len(sealed)/2] ^= 1
	if err := os.Chmod(full, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, sealed, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := readBlob(t, reader, name, 1<<20); err == nil {
		t.Errorf("an altered blob was read: %d bytes", len(got))
	}
	if left := temps(t, pc.State); len(left) != 0 {
		t.Errorf("left: %q", left)
	}
}

// Through a remote that does not stream, contents go and come all the
// same.
func TestAWorkspaceContentGoesThroughARemoteThatDoesNotStream(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := workspacePair(t)
	laptop.Remote = notStreaming{laptop.Remote}
	pc.Remote = notStreaming{pc.Remote}
	content := []byte("plain\n")
	path, sum := onDisk(t, content)
	s := openSession(t, laptop)
	name, err := s.storeBlob(ctx, path, int64(len(content)), sum)
	if err != nil {
		t.Fatal(err)
	}
	s.close()
	if got, err := readBlob(t, openSession(t, pc), name, 1<<20); err != nil || !bytes.Equal(got, content) {
		t.Errorf("read back %q, %v", got, err)
	}
}

// peakHeap runs f and returns the most heap held while it ran, sampled
// every 100 us with the collector running often.
func peakHeap(f func()) uint64 {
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

// The largest file kept, 64 MiB that do not compress, goes to the remote
// and comes back holding a small part of it at a time (design, item 8).
func TestAWorkspaceContentOfTheLargestSizeIsStreamed(t *testing.T) {
	if testing.Short() {
		t.Skip("64 MiB each way")
	}
	laptop, pc, _ := workspacePair(t)
	const size = 64 << 20
	path := filepath.Join(t.TempDir(), "large")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	r := rand.NewChaCha8([32]byte{7})
	if _, err := io.CopyN(io.MultiWriter(f, h), r, size); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	sum := [sha256.Size]byte(h.Sum(nil))
	s := openSession(t, laptop)
	var name string
	stored := peakHeap(func() {
		name, err = s.storeBlob(ctx, path, size, sum)
	})
	if err != nil {
		t.Fatal(err)
	}
	s.close()
	reader := openSession(t, pc)
	var back [sha256.Size]byte
	read := peakHeap(func() {
		rc, _, err := reader.openBlob(ctx, name, size)
		if err != nil {
			t.Error(err)
			return
		}
		h := sha256.New()
		_, err = io.Copy(h, rc)
		_ = rc.Close()
		if err != nil {
			t.Error(err)
		}
		back = [sha256.Size]byte(h.Sum(nil))
	})
	if back != sum {
		t.Error("the content read back is not the one stored")
	}
	const bound = 24 << 20
	if stored > bound || read > bound {
		t.Errorf("storing held %d MiB, reading %d MiB; want at most %d", stored>>20, read>>20, bound>>20)
	}
	t.Logf("64 MiB: storing held %.1f MiB, reading %.1f MiB", float64(stored)/(1<<20), float64(read)/(1<<20))
}
