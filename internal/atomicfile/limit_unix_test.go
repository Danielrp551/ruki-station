//go:build unix

package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A file may hold more than it said when it was opened: one written to as it
// is read, or one whose size the system does not report, as a pipe's. The
// limit holds as it is read, not only as it is opened: a pipe says it holds
// nothing, and is written far more than the limit and the pipe's own buffer.
// The reader must stop at the limit, so the writer is left with no reader and
// its write fails; a reader that read on would have let it finish.
func TestReadFileLimitHoldsAsItReads(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("no named pipes here: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		w, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			done <- err
			return
		}
		_, err = w.WriteString(strings.Repeat("x", 4<<20))
		_ = w.Close()
		done <- err
	}()
	got, err := ReadFileLimit(path, 1000)
	if !errors.Is(err, ErrTooLarge) || got != nil {
		t.Errorf("ReadFileLimit of a pipe written past the limit = %d bytes, %v, want ErrTooLarge", len(got), err)
	}
	if err := <-done; !errors.Is(err, syscall.EPIPE) {
		t.Errorf("the writer's write = %v, want EPIPE: the reader read past its limit", err)
	}
}
