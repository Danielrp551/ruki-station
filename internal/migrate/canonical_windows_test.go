//go:build windows

package migrate

import (
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// The first CI run failed because GitHub's Windows runners name the temporary
// folder with a short name, C:\Users\RUNNER~1\...; a short name expands to
// the long one Claude Code and git report.
func TestCanonicalExpandsWindowsShortNames(t *testing.T) {
	t.Parallel()
	long := filepath.Join(tempDir(t), "A folder with a long name")
	mkdir(t, long)
	p, err := windows.UTF16PtrFromString(long)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(p, &buf[0], uint32(len(buf)))
	short := windows.UTF16ToString(buf[:n])
	if err != nil || strings.EqualFold(short, long) {
		t.Skip("this volume does not keep short names")
	}
	if got := canonical(short); got != long {
		t.Errorf("canonical(%s) = %s, want %s", short, got, long)
	}
	if got := canonical(filepath.Join(short, "not-yet")); got != filepath.Join(long, "not-yet") {
		t.Errorf("canonical of a missing tail under a short name = %s", got)
	}
}
