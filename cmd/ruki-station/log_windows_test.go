//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// A generation a reader holds open, sharing delete as atomicfile's readers
// and many programs do, does not keep the log from moving aside (the
// independent review of step 13c). The classic rename passes this too, a
// reader held still; atomicfile.Rename is for the reader that opens and
// closes, against which the classic rename failed 3 times in 20 (measured
// for atomicfile.Replace), as it tries again.
func TestALogMovesAsideUnderAReader(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sync.log")
	for i := 1; i <= 2; i++ {
		if err := os.WriteFile(fmt.Sprintf("%s.%d", path, i), []byte("older\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reader, err := atomicfile.Open(path + ".2")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	l := cycleLog{path: path, limit: 10}
	at := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	for i := range 2 {
		if err := l.record(at.Add(time.Duration(i)*time.Minute), reconcile.Report{Published: i + 1}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if log := readLog(t, path); strings.Contains(log, "was not moved aside") {
		t.Errorf("a reader sharing delete kept the log from moving aside:\n%s", log)
	}
	if moved := readLog(t, path+".1"); !strings.Contains(moved, "published 1,") {
		t.Errorf("generation 1 holds %q", moved)
	}
}
