package diskspace

import (
	"path/filepath"
	"testing"
)

// A disk that holds a temporary folder has some room left, and a path that
// is not there is an error, not a disk with none.
func TestFree(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if n, err := Free(dir); err != nil || n == 0 {
		t.Errorf("Free(%s) = %d, %v", dir, n, err)
	}
	if _, err := Free(filepath.Join(dir, "missing", "deeper")); err == nil {
		t.Error("a path that is not there has room")
	}
}
