package reconcile

// The tests of the independent review of the workspace's contents on their
// way to and from the remote (step 7f, part 2), each failing against the
// change as it was reviewed, taken in.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// plantAt writes data where the folder remote rooted at root keeps name.
func plantAt(t *testing.T, root, name string, data []byte) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Found by the independent review: a name taken by an object larger than the content's sealed
// limit (a remote tampered with, or damaged) is "other content" as surely as
// bytes that do not open; storeBlob says the content's next name should be
// tried. holds asks openBlob, whose GetTo fails with remote.ErrTooLarge, an
// error that is not errBlobUnread, so storeBlob stops, and stops again at
// every cycle: the first name is the same each time. memory's storeBlob
// passes any unreadable name by, and remote.Store maps ErrTooLarge to
// ErrConflict.
func TestANameTakenByAnObjectTooLargeIsPassedBy(t *testing.T) {
	t.Parallel()
	laptop, _, root := workspacePair(t)
	content := []byte("small content\n")
	path, sum := onDisk(t, content)
	s := openSession(t, laptop)
	first := ledger.BlobNameV2(laptop.Identity.Machine, s.key, sum, "")
	// One byte more than any blob of this content can be.
	plantAt(t, root, first, make([]byte, ledger.SealedLimitV2(int64(len(content)))+1))
	name, err := s.storeBlob(ctx, path, int64(len(content)), sum)
	if want := ledger.BlobNameV2(laptop.Identity.Machine, s.key, sum, "1"); err != nil || name != want {
		t.Fatalf("a content whose first name holds an object too large: %q, %v; want %s stored", name, err, want)
	}
}

// Found by the independent review: when every one of the BlobTries names holds other bytes,
// storeBlob fails, and every later cycle fails the same way for this
// content. memory's storeBlob has a last, random name for exactly this
// (ledger.BlobNameAfterTries, "found by the second independent review"),
// and design item 5 says the journal keeps "the random after-tries ones
// included".
func TestAContentWhoseEveryNameIsTakenGoesUnderARandomOne(t *testing.T) {
	t.Parallel()
	laptop, pc, root := workspacePair(t)
	content := []byte("every name taken\n")
	path, sum := onDisk(t, content)
	s := openSession(t, laptop)
	for try := range ledger.BlobTries {
		suffix := ""
		if try > 0 {
			suffix = strconv.Itoa(try)
		}
		plantAt(t, root, ledger.BlobNameV2(laptop.Identity.Machine, s.key, sum, suffix), []byte("damaged"))
	}
	name, err := s.storeBlob(ctx, path, int64(len(content)), sum)
	if err != nil {
		t.Fatalf("a content whose %d names are all damaged is never stored: %v", ledger.BlobTries, err)
	}
	s.close()
	if got, err := readBlob(t, openSession(t, pc), name, 1<<20); err != nil || !bytes.Equal(got, content) {
		t.Errorf("read back %q, %v", got, err)
	}
}

// lockstep is a folder remote whose puts return eight at a time, as eight
// puts of like files started together do.
type lockstep struct {
	*remote.Folder
	mu    sync.Mutex
	cond  *sync.Cond
	in    int
	round int
}

func (l *lockstep) PutFile(ctx context.Context, name string, body io.ReaderAt, size int64, sum [32]byte) error {
	err := l.Folder.PutFile(ctx, name, body, size, sum)
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.round
	if l.in++; l.in == 8 {
		l.in, l.round = 0, l.round+1
		l.cond.Broadcast()
		return err
	}
	for l.round == r {
		l.cond.Wait()
	}
	return err
}

// Found by the independent review: the cycle seals and puts 8 at once (design item 9), each
// through storeBlob on one session; storeBlob reads the blob journal
// (store.blob: a map) and appends to it (store.storedBlob: the file, size,
// live and the map) with no lock. Without -race, on Windows, this test kills
// its process with "fatal error: concurrent map read and map write" (3 runs
// of 3); with -race (WSL) the detector reports store.go:486 against
// store.go:857 and store.go:539 against itself. Run it alone: a fatal error
// takes the other tests of the binary with it.
func TestContentsAreStoredEightAtOnce(t *testing.T) {
	t.Parallel()
	laptop, _, _ := workspacePair(t)
	l := &lockstep{Folder: laptop.Remote.(*remote.Folder)}
	l.cond = sync.NewCond(&l.mu)
	laptop.Remote = l
	s := openSession(t, laptop)
	dir := t.TempDir()
	const rounds = 150
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for i := range rounds {
				content := fmt.Appendf(nil, "worker %d, file %d\n", g, i)
				p := filepath.Join(dir, strconv.Itoa(g)+"-"+strconv.Itoa(i))
				if err := os.WriteFile(p, content, 0o600); err != nil {
					t.Error(err)
					return
				}
				if _, err := s.storeBlob(ctx, p, int64(len(content)), sha256.Sum256(content)); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if n := len(s.store.blobs); n != 8*rounds {
		t.Errorf("%d contents stored, %d kept", 8*rounds, n)
	}
}

// A measurement, from the review: the 64 MiB test streams content that does not
// compress, so neither zstd's 8 MiB encoder window nor its decoder's is
// used. This one streams 64 MiB that compress, under the same bound.
func TestCompressibleContentOfTheLargestSizeIsStreamed(t *testing.T) {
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
	words := []string{"alpha ", "beta ", "gamma ", "delta ", "epsilon\n", "zeta ", "eta ", "theta, "}
	r := rand.New(rand.NewChaCha8([32]byte{9}))
	bw := bufio.NewWriterSize(io.MultiWriter(f, h), 64<<10)
	var n int64
	for n < size {
		w := words[r.IntN(len(words))]
		if n+int64(len(w)) > size {
			w = w[:size-n]
		}
		k, err := bw.WriteString(w)
		if err != nil {
			t.Fatal(err)
		}
		n += int64(k)
	}
	if err := bw.Flush(); err != nil {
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
	t.Logf("64 MiB compressible: storing held %.1f MiB, reading %.1f MiB", float64(stored)/(1<<20), float64(read)/(1<<20))
}
