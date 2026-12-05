package atomicfile

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/link"
)

func TestReplaceWritesAndReplaces(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.md")
	if err := Replace(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := Replace(path, []byte("second")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "second" {
		t.Errorf("the file holds %q", got)
	}
	if left := leftovers(t, dir); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
	if err := Replace(filepath.Join(dir, "missing", "notes.md"), []byte("x")); err == nil {
		t.Error("Replace made a missing folder")
	}
}

// A prepared replacement is in place only once committed, and an aborted
// one leaves nothing behind.
func TestPrepareCommitAndAbort(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.md")
	if err := Replace(path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	p, err := Prepare(path, []byte("new"))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "old" {
		t.Fatalf("a prepared replacement is in place before its commit: %q", got)
	}
	if err := p.Commit(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Fatalf("after the commit the file holds %q", got)
	}
	q, err := Prepare(path, []byte("never"))
	if err != nil {
		t.Fatal(err)
	}
	q.Abort()
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Errorf("an aborted replacement changed the file: %q", got)
	}
	if left := leftovers(t, dir); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

// A replacement written as it goes is prepared only when its writing ends
// well: one that fails leaves the file as it was and nothing beside it.
func TestPrepareFromPreparesOnlyWhatWasWrittenWhole(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "store")
	if err := Replace(path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("the source broke")
	_, err := PrepareFrom(path, func(w io.Writer) error {
		if _, err := w.Write([]byte("half of the new")); err != nil {
			return err
		}
		return failed
	})
	if !errors.Is(err, failed) {
		t.Errorf("PrepareFrom with a failing writer = %v", err)
	}
	if left := leftovers(t, dir); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
	p, err := PrepareFrom(path, func(w io.Writer) error {
		_, err := io.WriteString(w, "new, written as it went")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Commit(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new, written as it went" {
		t.Errorf("after the commit the file holds %q", got)
	}
}

// The folder may be reached through a link, as a memory folder shared
// between profiles is.
func TestReplaceThroughALinkedFolder(t *testing.T) {
	t.Parallel()
	real := filepath.Join(t.TempDir(), "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(t.TempDir(), "linked")
	if err := link.Dir(linked, real); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"first", "second"} {
		if err := Replace(filepath.Join(linked, "notes.md"), []byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(real, "notes.md")); string(got) != "second" {
		t.Errorf("the real folder holds %q", got)
	}
	if _, isLink := link.Target(linked); !isLink {
		t.Error("the link is no longer a link")
	}
}

func TestReplaceKeepsPermissions(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps no Unix permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.md")
	if err := Replace(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("a new file has %v, want 0600", info.Mode().Perm())
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Replace(path, []byte("again")); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o644 {
		t.Errorf("a replaced file has %v, want the 0644 it had", info.Mode().Perm())
	}
}

// On Windows a file held open by another program, as Claude Code holds a
// memory file while it reads it, cannot be replaced until it is closed;
// Replace waits for it rather than fail.
func TestReplaceWaitsForAReaderToClose(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "notes.md")
	if err := Replace(path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = f.Close()
	}()
	if err := Replace(path, []byte("new")); err != nil {
		t.Fatalf("Replace while a reader held the file = %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Errorf("the file holds %q", got)
	}
}

// A file open here for reading can still be replaced, at once, as Claude
// Code's own readers let it be, and the reader goes on reading the version
// it opened.
func TestAFileBeingReadCanBeReplaced(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "notes.md")
	if err := Replace(path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	f, err := open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	began := time.Now()
	if err := Replace(path, []byte("new")); err != nil {
		t.Fatalf("Replace while the file was open here = %v", err)
	}
	if took := time.Since(began); retried(took) {
		t.Errorf("Replace waited %v for a file open here", took)
	}
	if got, err := io.ReadAll(f); err != nil || string(got) != "old" {
		t.Errorf("the reader read %q (%v), want the version it opened", got, err)
	}
	if got, err := ReadFile(path); err != nil || string(got) != "new" {
		t.Errorf("the file holds %q (%v)", got, err)
	}
}

// A folder in the way is refused at once, not waited for as a file another
// program holds, and stays a folder.
func TestReplacingAFolderIsRefusedAtOnce(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "notes.md")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if err := Replace(path, []byte("x")); err == nil {
		t.Fatal("Replace took the place of a folder")
	}
	if took := time.Since(began); retried(took) {
		t.Errorf("Replace over a folder took %v: it was tried again", took)
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		t.Errorf("the folder is gone: %v", err)
	}
	if left := leftovers(t, filepath.Dir(path)); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

// Readers reading while a writer replaces see one whole version each time.
func TestReadersSeeTheOldFileOrTheNew(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "notes.md")
	body := bytes.Repeat([]byte("memory line\n"), 32<<10/12)
	version := func(i int) []byte {
		content := append(fmt.Appendf(nil, "version %d\n", i), body...)
		sum := sha256.Sum256(content)
		return append(sum[:], content...)
	}
	if err := Replace(path, version(0)); err != nil {
		t.Fatal(err)
	}
	var done atomic.Bool
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			for !done.Load() {
				data, err := ReadFile(path)
				if err != nil {
					errs <- err
					return
				}
				sum := sha256.Sum256(data[sha256.Size:])
				if !bytes.Equal(data[:sha256.Size], sum[:]) {
					errs <- fmt.Errorf("read %d bytes that are no whole version", len(data))
					return
				}
			}
		})
	}
	for i := 1; i <= 60; i++ {
		if err := Replace(path, version(i)); err != nil {
			t.Fatalf("replace %d: %v", i, err)
		}
	}
	done.Store(true)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
