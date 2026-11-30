package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/link"
)

var ctx = context.Background()

// testLimit is a limit far above any object these tests store.
const testLimit = 1 << 20

// Dirs reads one level: the folders directly below, by name, never what is
// below them, none when the folder is not there, and no more than allowed.
func TestDirsReadsOneLevel(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	f := openFolder(t, root)
	for _, name := range []string{"logs/aa/000000000001", "logs/bb/000000000001", "logs/bb/000000000002", "logs/file"} {
		if err := f.Put(ctx, name, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "logs", "Not A Name"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := f.Dirs(ctx, "logs", 10); err != nil || !slices.Equal(got, []string{"aa", "bb"}) {
		t.Errorf("Dirs(logs) = %v, %v", got, err)
	}
	if got, err := f.Dirs(ctx, "logs", 2); err != nil || len(got) != 2 {
		t.Errorf("Dirs(logs) with a limit of exactly them = %v, %v", got, err)
	}
	if _, err := f.Dirs(ctx, "logs", 1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Dirs(logs) past its limit = %v, want ErrTooLarge", err)
	}
	if got, err := f.Dirs(ctx, "requests", 10); err != nil || got != nil {
		t.Errorf("Dirs of a folder not there = %v, %v", got, err)
	}
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "cc"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(root, "blobs"), outside); err != nil {
		t.Fatal(err)
	}
	if got, err := f.Dirs(ctx, "blobs", 10); err == nil {
		t.Errorf("Dirs through a link = %v, want it refused", got)
	}
}

// Store over a name a huge file was planted at answers a conflict without
// holding the file. Not parallel: it counts what the whole program allocates.
func TestStoreNeverReadsAHugeObjectWhole(t *testing.T) {
	f := openFolder(t, t.TempDir())
	if err := f.Put(ctx, "logs/m1/1", []byte("small")); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(f.root, "logs", "m1", "1"), 64<<20); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	err := Store(ctx, f, "logs/m1/1", []byte("small"))
	runtime.ReadMemStats(&after)
	if !errors.Is(err, ErrConflict) {
		t.Errorf("Store over a planted object = %v, want ErrConflict", err)
	}
	if n := after.TotalAlloc - before.TotalAlloc; n > 16<<20 {
		t.Errorf("Store over a planted object of 64 MiB allocated %d MiB", n>>20)
	}
}

// Found by the independent review: an object was read whole whatever its
// size, so a huge file planted where an object belongs filled every reader's
// memory. A larger object than the reader allows is refused, unread; and a
// name taken by a larger object is a conflict, not read either.
func TestAnObjectLargerThanTheLimitIsRefused(t *testing.T) {
	t.Parallel()
	f := openFolder(t, t.TempDir())
	data := []byte(strings.Repeat("x", 100))
	if err := f.Put(ctx, "logs/m1/1", data); err != nil {
		t.Fatal(err)
	}
	if got, err := f.Get(ctx, "logs/m1/1", 100); err != nil || !bytes.Equal(got, data) {
		t.Errorf("Get with a limit of its size = %d bytes, %v", len(got), err)
	}
	if _, err := f.Get(ctx, "logs/m1/1", 99); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Get with a limit under its size = %v, want ErrTooLarge", err)
	}
	if err := Store(ctx, f, "logs/m1/1", data[:99]); !errors.Is(err, ErrConflict) {
		t.Errorf("Store over a larger object = %v, want ErrConflict", err)
	}
	if err := Store(ctx, f, "logs/m1/1", data); err != nil {
		t.Errorf("Store of what the name holds = %v", err)
	}
}

func openFolder(t *testing.T, root string) *Folder {
	t.Helper()
	f, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// leftovers returns every temporary file below root.
func leftovers(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(d.Name(), atomicfile.TempPrefix) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// Two machines, each with its own Folder on one shared root, race eight
// writers at a time for each name. Exactly one wins every name, the rest are
// told it is taken, the object holds the winner's bytes, and no temporary
// file is left. atomicfile tests the same through each way of publishing.
func TestTwoMachinesRacingForANameNeverBothWin(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, pc := openFolder(t, root), openFolder(t, root)
	const names, writers = 60, 8
	for i := range names {
		name := fmt.Sprintf("logs/race/%06d", i)
		start := make(chan struct{})
		results := make([]error, writers)
		var wg sync.WaitGroup
		for w := range writers {
			machine := laptop
			if w%2 == 1 {
				machine = pc
			}
			wg.Go(func() {
				<-start
				results[w] = machine.Put(ctx, name, fmt.Appendf(nil, "writer %d of name %d\n", w, i))
			})
		}
		close(start)
		wg.Wait()
		winner := -1
		for w, err := range results {
			switch {
			case err == nil && winner >= 0:
				t.Fatalf("%s: writers %d and %d both stored it", name, winner, w)
			case err == nil:
				winner = w
			case !errors.Is(err, fs.ErrExist):
				t.Fatalf("%s: writer %d: %v", name, w, err)
			}
		}
		if winner < 0 {
			t.Fatalf("%s: no writer stored it: %v", name, results)
		}
		got, err := pc.Get(ctx, name, testLimit)
		if want := fmt.Sprintf("writer %d of name %d\n", winner, i); err != nil || string(got) != want {
			t.Fatalf("%s holds %q (%v), want the winner's %q", name, got, err, want)
		}
	}
	if left := leftovers(t, root); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

// Readers on one machine list and read while the other machine writes.
// Every object carries the hash of its own bytes, so a reader that ever saw
// one half written would find the hash wrong.
func TestReadersSeeAnObjectWholeOrNotAtAll(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writer, reader := openFolder(t, root), openFolder(t, root)
	const objects = 120
	body := bytes.Repeat([]byte("memory line\n"), 64<<10/12)

	var done atomic.Bool
	var wg sync.WaitGroup
	var seen atomic.Int64
	errs := make(chan error, 4)
	for range 3 {
		wg.Go(func() {
			for !done.Load() {
				names, err := reader.List(ctx, "blobs")
				if err != nil {
					errs <- err
					return
				}
				for _, n := range names {
					data, err := reader.Get(ctx, n, testLimit)
					if err != nil {
						errs <- fmt.Errorf("get %s: %w", n, err)
						return
					}
					sum := sha256.Sum256(data[sha256.Size:])
					if len(data) < sha256.Size || !bytes.Equal(data[:sha256.Size], sum[:]) {
						errs <- fmt.Errorf("%s was read with %d bytes that do not match their hash", n, len(data))
						return
					}
					seen.Add(1)
				}
			}
		})
	}
	for i := range objects {
		content := append(fmt.Appendf(nil, "object %d\n", i), body...)
		sum := sha256.Sum256(content)
		if err := writer.Put(ctx, fmt.Sprintf("blobs/%04d", i), append(sum[:], content...)); err != nil {
			t.Fatal(err)
		}
	}
	done.Store(true)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if seen.Load() == 0 {
		t.Error("the readers read nothing while the writer wrote")
	}
}

func TestAnObjectIsNeverReplaced(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	f := openFolder(t, root)
	if err := f.Put(ctx, "format", []byte("1\n")); err != nil {
		t.Fatal(err)
	}
	err := f.Put(ctx, "format", []byte("2\n"))
	if !errors.Is(err, fs.ErrExist) {
		t.Fatalf("second put = %v, want an error matching fs.ErrExist", err)
	}
	if got, _ := f.Get(ctx, "format", testLimit); string(got) != "1\n" {
		t.Errorf("format = %q after a refused put", got)
	}
	if left := leftovers(t, root); len(left) > 0 {
		t.Errorf("a refused put left %v", left)
	}

	// A folder holding the name takes it too, and says so at once.
	if err := os.Mkdir(filepath.Join(root, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if err := f.Put(ctx, "logs", []byte("x")); !errors.Is(err, fs.ErrExist) {
		t.Errorf("put over a folder = %v, want an error matching fs.ErrExist", err)
	}
	if took := time.Since(began); took > time.Second {
		t.Errorf("put over a folder took %v: it was retried", took)
	}

	if _, err := f.Get(ctx, "missing", testLimit); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("get of a missing object = %v, want an error matching fs.ErrNotExist", err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := f.Put(cancelled, "late", []byte("x")); !errors.Is(err, context.Canceled) {
		t.Errorf("put with a cancelled context = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "late")); !errors.Is(err, fs.ErrNotExist) {
		t.Error("a put with a cancelled context stored its object")
	}
}

func TestStoreCountsTheSameBytesAsStored(t *testing.T) {
	t.Parallel()
	f := openFolder(t, t.TempDir())
	name := "logs/m1/000001"
	if err := Store(ctx, f, name, []byte("record")); err != nil {
		t.Fatal(err)
	}
	if err := Store(ctx, f, name, []byte("record")); err != nil {
		t.Errorf("storing the same bytes again = %v, want nil", err)
	}
	if err := Store(ctx, f, name, []byte("other")); !errors.Is(err, ErrConflict) {
		t.Errorf("storing other bytes under a taken name = %v, want ErrConflict", err)
	}
	if err := Store(ctx, f, "Bad", []byte("x")); !errors.Is(err, ErrName) {
		t.Errorf("storing under a bad name = %v, want ErrName", err)
	}
}

// A share that is not mounted or a drive that is not plugged in must be an
// error, never an empty remote made in its place on the local disk.
func TestARemoteFolderThatIsGoneIsNotMadeAgain(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	root := filepath.Join(parent, "share")
	if _, err := OpenFolder(root); err == nil {
		t.Error("opened a folder that does not exist")
	}
	if _, err := OpenFolder("share"); err == nil {
		t.Error("opened a relative path")
	}
	write(t, filepath.Join(parent, "file"), "x")
	if _, err := OpenFolder(filepath.Join(parent, "file")); err == nil {
		t.Error("opened a file as a folder")
	}

	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	f := openFolder(t, root)
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"format", "logs/m1/000001"} {
		if err := f.Put(ctx, name, []byte("x")); err == nil {
			t.Errorf("put %s into a root that is gone succeeded", name)
		}
	}
	if _, err := f.List(ctx, ""); err == nil {
		t.Error("listing a root that is gone succeeded")
	}
	if _, err := os.Stat(root); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the root was made again: %v", err)
	}
}

// Only objects are listed: not temporary files, not the copies a file-sync
// tool makes on a conflict, not links, not folders with names outside the
// grammar; and a dir lists what is below it, not what merely starts like it.
func TestListShowsObjectsOnly(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	f := openFolder(t, root)
	objects := []string{"format", "logs/a/000001", "logs/a/000002", "logs/b/000001", "logsx/c"}
	for _, n := range objects {
		if err := f.Put(ctx, n, []byte(n)); err != nil {
			t.Fatal(err)
		}
	}
	for _, stray := range []string{
		atomicfile.TempPrefix + "123",
		"logs/a/" + atomicfile.TempPrefix + "456",
		"logs/a/000003 (1)",
		"logs/a/000001.sync-conflict-20261129-101010-ABCDEFG",
		"logs (1)/a/000001",
		"Logs/a/000001",
	} {
		write(t, filepath.Join(root, filepath.FromSlash(stray)), "stray")
	}
	outside := filepath.Join(t.TempDir(), "outside")
	write(t, filepath.Join(outside, "000009"), "outside")
	if err := link.Dir(filepath.Join(root, "logs", "linked"), outside); err != nil {
		t.Fatal(err)
	}

	for dir, want := range map[string][]string{
		"":        objects,
		"logs":    {"logs/a/000001", "logs/a/000002", "logs/b/000001"},
		"logs/a":  {"logs/a/000001", "logs/a/000002"},
		"missing": nil,
		"format":  nil,
	} {
		got, err := f.List(ctx, dir)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("List(%q) = %v, %v; want %v", dir, got, err, want)
		}
	}
	if _, err := f.Get(ctx, "logs/linked", testLimit); err == nil {
		t.Error("a link was read as an object")
	}
	if _, err := f.Get(ctx, "logs", testLimit); err == nil {
		t.Error("a folder was read as an object")
	}
	if _, err := f.List(ctx, "Logs"); !errors.Is(err, ErrName) {
		t.Errorf("List of a bad name = %v, want ErrName", err)
	}
}

// The root itself may be a link, to a share or a synced folder.
func TestARootReachedThroughALinkWorks(t *testing.T) {
	t.Parallel()
	real := filepath.Join(t.TempDir(), "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "linked")
	if err := link.Dir(root, real); err != nil {
		t.Fatal(err)
	}
	f := openFolder(t, root)
	if err := f.Put(ctx, "logs/m1/000001", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if got, err := f.List(ctx, ""); err != nil || !slices.Equal(got, []string{"logs/m1/000001"}) {
		t.Errorf("List through a linked root = %v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(real, "logs", "m1", "000001")); err != nil {
		t.Errorf("the object is not in the real folder: %v", err)
	}
}

// Past 260 characters Windows needs the \\?\ form unless the machine opted
// into long paths. On a machine that opted in this checks only that the form
// works.
func TestLongPathsWork(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for range 6 {
		root = filepath.Join(root, strings.Repeat("deep", 12))
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	f := openFolder(t, root)
	name := strings.Repeat("n", 60) + "/" + strings.Repeat("o", 60)
	if len(filepath.Join(root, name)) <= 300 {
		t.Fatalf("the path is only %d characters", len(filepath.Join(root, name)))
	}
	if err := f.Put(ctx, name, []byte("deep")); err != nil {
		t.Fatal(err)
	}
	if err := f.Put(ctx, name, []byte("again")); !errors.Is(err, fs.ErrExist) {
		t.Errorf("second put on a long path = %v", err)
	}
	got, err := f.Get(ctx, name, testLimit)
	if err != nil || string(got) != "deep" {
		t.Errorf("get on a long path = %q, %v", got, err)
	}
	if names, err := f.List(ctx, ""); err != nil || !slices.Equal(names, []string{name}) {
		t.Errorf("list on a long path = %v, %v", names, err)
	}
}

// What a cloud-sync client's files look like since Go 1.23 on Windows, a
// regular file with only the irregular bit, holds an object; a junction,
// which looks the same, does not; nor do folders, links, pipes or devices.
func TestWhatCanHoldAnObject(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	write(t, file, "x")
	junction := filepath.Join(dir, "junction")
	if err := link.Dir(junction, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		mode fs.FileMode
		path string
		want bool
	}{
		{0o644, file, true},
		{0o666 | fs.ModeIrregular, file, true},
		{fs.ModeIrregular, junction, false},
		{fs.ModeSymlink, junction, false},
		{fs.ModeDir | 0o755, dir, false},
		{fs.ModeDir | fs.ModeIrregular, dir, false},
		{fs.ModeNamedPipe, file, false},
		{fs.ModeSocket, file, false},
		{fs.ModeDevice | fs.ModeCharDevice, file, false},
	} {
		if got := isObject(c.mode, c.path); got != c.want {
			t.Errorf("isObject(%v, %s) = %v, want %v", c.mode, filepath.Base(c.path), got, c.want)
		}
	}
}

// A temporary file a writer left when it was killed blocks nothing and is
// never listed or read.
func TestAKilledWritersTemporaryFileIsHarmless(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	f := openFolder(t, root)
	write(t, filepath.Join(root, "logs", "m1", atomicfile.TempPrefix+"999"), "half a rec")
	if err := f.Put(ctx, "logs/m1/000001", []byte("record")); err != nil {
		t.Fatal(err)
	}
	if got, err := f.List(ctx, ""); err != nil || !slices.Equal(got, []string{"logs/m1/000001"}) {
		t.Errorf("List = %v, %v", got, err)
	}
	if _, err := f.Get(ctx, "logs/m1/"+atomicfile.TempPrefix+"999", testLimit); !errors.Is(err, ErrName) {
		t.Errorf("a temporary file was readable: %v", err)
	}
}

// Found by the independent review: a link planted inside the remote, where
// one machine's folder of blobs would be, led that machine's writes to a
// place outside the remote. Nothing is read or written through such a link.
func TestALinkPlantedInTheRemoteLeadsNowhere(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	f := openFolder(t, root)
	outside := filepath.Join(t.TempDir(), "somewhere-else")
	write(t, filepath.Join(outside, "already"), "outside")
	if err := os.Mkdir(filepath.Join(root, "blobs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(root, "blobs", "m1"), outside); err != nil {
		t.Fatal(err)
	}
	if err := f.Put(ctx, "blobs/m1/new", []byte("x")); err == nil {
		t.Error("a put through a planted link succeeded")
	}
	if _, err := os.Stat(filepath.Join(outside, "new")); err == nil {
		t.Error("the put wrote outside the remote")
	}
	if _, err := f.Get(ctx, "blobs/m1/already", testLimit); err == nil {
		t.Error("a get read through a planted link")
	}
	// A file where a folder of the name would be is refused as well.
	write(t, filepath.Join(root, "logs"), "a file")
	if err := f.Put(ctx, "logs/m1/000000000001", []byte("x")); err == nil {
		t.Error("a put under a file succeeded")
	}
}
