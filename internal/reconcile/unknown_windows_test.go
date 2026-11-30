//go:build windows

package reconcile

import (
	"testing"

	"golang.org/x/sys/windows"
)

// On Windows another process holding the file open with no sharing makes it
// unreadable, as an editor or a backup tool can.
func init() {
	unreadable = func(t *testing.T, path string) func() {
		t.Helper()
		p, err := windows.UTF16PtrFromString(path)
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			t.Fatal(err)
		}
		return func() { _ = windows.CloseHandle(h) }
	}
}
