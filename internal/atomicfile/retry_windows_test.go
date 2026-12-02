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

// OpenNow tries once: a file another program holds without sharing is
// refused at once, not after patience; one held sharing read and write, as
// editors and Office hold what they have open, is read.
func TestOpenNowTriesOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	held, shared := filepath.Join(dir, "held.md"), filepath.Join(dir, "shared.md")
	for _, p := range []string{held, shared} {
		if err := os.WriteFile(p, []byte("content"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hold := func(path string, share uint32) {
		p, err := windows.UTF16PtrFromString(path)
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = windows.CloseHandle(h) })
	}
	hold(held, 0)
	hold(shared, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	began := time.Now()
	if f, err := OpenNow(held); err == nil {
		_ = f.Close()
		t.Error("a file held without sharing was opened")
	}
	if took := time.Since(began); took > patience/4 {
		t.Errorf("refusing a held file took %v: OpenNow waited", took)
	}
	f, err := OpenNow(shared)
	if err != nil {
		t.Fatalf("a file held sharing read and write = %v", err)
	}
	defer func() { _ = f.Close() }()
	data := make([]byte, 7)
	if _, err := f.Read(data); err != nil || string(data) != "content" {
		t.Errorf("read %q, %v", data, err)
	}
}
