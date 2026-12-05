//go:build !windows

package workspace

import (
	"os"
	"testing"
)

// folderLink makes link lead to the folder target: a symbolic link.
func folderLink(t *testing.T, link, target string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}
