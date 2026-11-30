//go:build !windows

package reconcile

import (
	"os"
	"testing"
)

// Elsewhere a file with no permissions is unreadable, as one written by
// another user can be; root reads it all the same, so the test is skipped
// there.
func init() {
	unreadable = func(t *testing.T, path string) func() {
		t.Helper()
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		if f, err := os.Open(path); err == nil {
			_ = f.Close()
			_ = os.Chmod(path, 0o600)
			t.Skip("this user reads files without permissions")
		}
		return func() { _ = os.Chmod(path, 0o600) }
	}
}
