package atomicfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func leftovers(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), TempPrefix) {
			found = append(found, e.Name())
		}
	}
	return found
}

// Eight writers race for each path, through the system's own way of
// publishing and through hard links. Exactly one wins each, the rest are told
// it is taken, the file holds the winner's bytes, and no temporary file is
// left.
func TestReadFileLimitHoldsNoMoreThanItAllows(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadFileLimit(path, 10); err != nil || string(got) != "0123456789" {
		t.Errorf("ReadFileLimit(10) = %q, %v", got, err)
	}
	if got, err := ReadFileLimit(path, 9); !errors.Is(err, ErrTooLarge) || got != nil {
		t.Errorf("ReadFileLimit(9) = %q, %v, want ErrTooLarge", got, err)
	}
	if _, err := ReadFileLimit(filepath.Join(t.TempDir(), "missing"), 10); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadFileLimit of a missing file = %v", err)
	}
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadFileLimit(empty, 0); err != nil || got == nil || len(got) != 0 {
		t.Errorf("ReadFileLimit of an empty file = %q (nil %v), %v", got, got == nil, err)
	}
}

// Found by the second independent review: a file cost about three times its
// size to read, and the slice kept twice. It is read into room for what it
// says it holds, as os.ReadFile does. Not parallel: it counts what the whole
// program allocates.
func TestReadFileLimitReadsIntoRoomForWhatTheFileHolds(t *testing.T) {
	const size = 8 << 20
	path := filepath.Join(t.TempDir(), "object")
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	data, err := ReadFileLimit(path, size)
	runtime.ReadMemStats(&after)
	if err != nil || len(data) != size {
		t.Fatalf("read %d bytes, %v", len(data), err)
	}
	if n := after.TotalAlloc - before.TotalAlloc; n > size*5/4 {
		t.Errorf("reading %d MiB allocated %.1f MiB", size>>20, float64(n)/(1<<20))
	}
	if cap(data) > size*5/4 {
		t.Errorf("the slice read keeps %.1f MiB for %d MiB", float64(cap(data))/(1<<20), size>>20)
	}
}

func TestRacingWritersNeverBothWin(t *testing.T) {
	t.Parallel()
	for way, publishWith := range map[string]func(string, string) error{"system": publish, "hard link": publishByLink} {
		t.Run(way, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			const paths, writers = 60, 8
			for i := range paths {
				path := filepath.Join(dir, fmt.Sprintf("%06d", i))
				start := make(chan struct{})
				results := make([]error, writers)
				var wg sync.WaitGroup
				for w := range writers {
					wg.Go(func() {
						<-start
						results[w] = createNew(path, fmt.Appendf(nil, "writer %d of %d\n", w, i), publishWith)
					})
				}
				close(start)
				wg.Wait()
				winner := -1
				for w, err := range results {
					switch {
					case err == nil && winner >= 0:
						t.Fatalf("%s: writers %d and %d both wrote it", path, winner, w)
					case err == nil:
						winner = w
					case !errors.Is(err, fs.ErrExist):
						t.Fatalf("%s: writer %d: %v", path, w, err)
					}
				}
				got, err := ReadFile(path)
				if want := fmt.Sprintf("writer %d of %d\n", winner, i); winner < 0 || err != nil || string(got) != want {
					t.Fatalf("%s holds %q (%v), want the winner's %q", path, got, err, want)
				}
			}
			if left := leftovers(t, dir); len(left) > 0 {
				t.Errorf("temporary files left: %v", left)
			}
		})
	}
}

func TestAFileIsNeverReplaced(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "identity")
	if err := CreateNew(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := CreateNew(path, []byte("second")); !errors.Is(err, fs.ErrExist) {
		t.Errorf("second create = %v, want an error matching fs.ErrExist", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "first" {
		t.Errorf("the file holds %q after a refused create", got)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("the file's permissions are %v (%v), want 0600", info.Mode().Perm(), err)
		}
	}
	// A folder holding the name takes it too, and says so at once.
	folder := filepath.Join(dir, "folder")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if err := CreateNew(folder, []byte("x")); !errors.Is(err, fs.ErrExist) {
		t.Errorf("create over a folder = %v, want an error matching fs.ErrExist", err)
	}
	if took := time.Since(began); retried(took) {
		t.Errorf("create over a folder took %v: it was retried", took)
	}
	if left := leftovers(t, dir); len(left) > 0 {
		t.Errorf("refused creates left %v", left)
	}
}

// The folder must exist: nothing is made on the way.
func TestAMissingFolderIsAnError(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "gone")
	if err := CreateNew(filepath.Join(dir, "file"), []byte("x")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("create in a missing folder = %v, want an error matching fs.ErrNotExist", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the folder was made: %v", err)
	}
}

// A missing file is an answer, not something to wait for.
func TestReadingAMissingFileDoesNotWait(t *testing.T) {
	t.Parallel()
	began := time.Now()
	if _, err := ReadFile(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("read of a missing file = %v", err)
	}
	if took := time.Since(began); retried(took) {
		t.Errorf("read of a missing file took %v", took)
	}
}

// ReadHead reads no more than it is asked for, says the whole file's size,
// and takes an empty file and a missing one as they are.
func TestReadHead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "object")
	if err := os.WriteFile(path, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[int64]string{0: "", 4: "0123", 10: "0123456789", 100: "0123456789"} {
		if data, size, err := ReadHead(path, n); err != nil || string(data) != want || size != 10 {
			t.Errorf("ReadHead(%d) = %q, %d, %v; want %q of 10", n, data, size, err, want)
		}
	}
	empty := filepath.Join(dir, "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if data, size, err := ReadHead(empty, 10); err != nil || len(data) != 0 || size != 0 {
		t.Errorf("ReadHead of an empty file = %q, %d, %v", data, size, err)
	}
	began := time.Now()
	if _, _, err := ReadHead(filepath.Join(dir, "missing"), 10); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadHead of a missing file = %v", err)
	}
	if _, _, err := ReadHead(dir, 10); err == nil {
		t.Error("ReadHead of a folder read something")
	}
	if took := time.Since(began); retried(took) {
		t.Errorf("ReadHead of a missing file and a folder took %v", took)
	}
	if _, _, err := ReadHead(path, -1); err == nil {
		t.Error("ReadHead of -1 bytes")
	}
}

// A folder is not a file held by another program: reading one is refused at
// once.
func TestReadingAFolderIsRefusedAtOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, read := range map[string]func(string) ([]byte, error){
		"ReadFile":      ReadFile,
		"ReadFileLimit": func(p string) ([]byte, error) { return ReadFileLimit(p, 1<<10) },
	} {
		began := time.Now()
		if got, err := read(dir); err == nil {
			t.Errorf("%s of a folder = %q", name, got)
		}
		if took := time.Since(began); retried(took) {
			t.Errorf("%s of a folder took %v: it was tried again", name, took)
		}
	}
}

// Past 260 characters Windows needs the \\?\ form unless the machine opted
// into long paths. On a machine that opted in this checks only that the form
// works.
func TestLongPathsWork(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for range 6 {
		dir = filepath.Join(dir, strings.Repeat("deep", 12))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, strings.Repeat("n", 60))
	if len(path) <= 300 {
		t.Fatalf("the path is only %d characters", len(path))
	}
	if err := CreateNew(path, []byte("deep")); err != nil {
		t.Fatal(err)
	}
	if err := CreateNew(path, []byte("again")); !errors.Is(err, fs.ErrExist) {
		t.Errorf("second create on a long path = %v", err)
	}
	if got, err := ReadFile(path); err != nil || string(got) != "deep" {
		t.Errorf("read on a long path = %q, %v", got, err)
	}
}

// retried tells whether an operation that took took was retried: a retry
// goes on to the end of patience (TestRetryWaitsForAllOfItsPatience measures it).
// A bound of half of it took one slow call for a retry: on Linux, where
// nothing is retried, a single call took up to 1.33 s under the gate's load
// (2026-12-02).
func retried(took time.Duration) bool { return took >= patience }
