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

// createShared makes the file at path, which must not be there, to write and
// read it, never through a link.
func createShared(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
}

// renameFreeOnce renames from to to, in one folder, only if to is free: a second
// name, refused when to is taken, then the first taken away. A turn stopped
// between the two leaves one file under both names, which goAside takes for
// the first.
func renameFreeOnce(from, to string) error {
	if err := os.Link(from, to); err != nil {
		return err
	}
	return os.Remove(from)
}

// takeAwayUnheld takes the file at path away when its bytes are still of size
// and digest sum. Who holds it open cannot be told here: an append under way
// through a handle opened before could be lost. The machines this is used on
// run Windows, where it can (open_windows.go).
func takeAwayUnheld(path string, size int64, sum string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	err = sameBytes(f, size, sum)
	_ = f.Close()
	if err != nil {
		return err
	}
	return os.Remove(path)
}
