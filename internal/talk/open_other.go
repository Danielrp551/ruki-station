//go:build !windows

package talk

import (
	"fmt"
	"os"
	"syscall"
)

// openShared opens path to read, not following a link, and returns its
// identity: its device and inode, which a rename over it changes.
func openShared(path string) (*os.File, string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, "", err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, "", err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		_ = f.Close()
		return nil, "", fmt.Errorf("talk: %s has no identity", path)
	}
	return f, fmt.Sprintf("%x-%x", uint64(st.Dev), uint64(st.Ino)), nil //nolint:unconvert,gosec // Dev's type differs by system
}

// links is how many names the file at path has.
func links(path string) (uint32, error) {
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		return 0, err
	}
	return uint32(st.Nlink), nil //nolint:gosec,unconvert // Nlink's type differs by system
}
