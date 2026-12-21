//go:build !windows

package talk

import (
	"fmt"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// appendFile is a conversation's file opened to add at its end only, never
// through a link.
type appendFile struct {
	*os.File
}

// openAppend opens path to add at its end only (O_APPEND: every write goes at
// the end, wherever the file was last read), and returns its identity.
func openAppend(path string) (*appendFile, string, error) {
	f, id, err := openWith(path, os.O_RDWR|os.O_APPEND)
	if err != nil {
		return nil, "", err
	}
	return &appendFile{File: f}, id, nil
}

// openCut opens path to cut it back, and returns its identity.
func openCut(path string) (*os.File, string, error) { return openWith(path, os.O_RDWR) }

// openWith opens the file at path with flag, not following a link, and
// returns its identity, as openShared does.
func openWith(path string, flag int) (*os.File, string, error) {
	f, err := os.OpenFile(path, flag|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, "", err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, "", err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, "", fmt.Errorf("talk: %s has no identity", path)
	}
	return f, fmt.Sprintf("%x-%x", uint64(st.Dev), uint64(st.Ino)), nil //nolint:unconvert,gosec // Dev's type differs by system
}

// Append adds b at the end of the file, in one write.
func (a *appendFile) Append(b []byte) error {
	if len(b) == 0 {
		return nil
	}
	n, err := a.Write(b)
	if err == nil && n != len(b) {
		err = fmt.Errorf("talk: %d bytes of %d written to %s", n, len(b), a.Name())
	}
	return err
}

// SetTime sets the file's times, through the handle.
func (a *appendFile) SetTime(t time.Time) error {
	tv := unix.NsecToTimeval(t.UnixNano())
	return unix.Futimes(int(a.Fd()), []unix.Timeval{tv, tv}) //nolint:gosec // a file's descriptor fits an int
}
