//go:build windows

package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A file another program holds without sharing is tried for the whole of
// patience before the error is given back, not half of it.
func TestRetryWaitsForAllOfItsPatience(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "held.md")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	began := time.Now()
	if _, err := ReadFile(path); err == nil {
		t.Fatal("a file held without sharing was read")
	}
	if took := time.Since(began); took < patience*9/10 || took > patience*3/2 {
		t.Errorf("the retries lasted %v, want about %v", took, patience)
	}
}
