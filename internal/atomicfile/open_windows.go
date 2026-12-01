//go:build windows

package atomicfile

import (
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// open opens path to read it as os.Open does, but sharing delete as well as
// read and write, as Node does, and so Claude Code. While it is open, the
// file can still be replaced with POSIX semantics, as Replace here replaces
// it, and deleted, and the reader goes on reading the version it opened. A
// classic rename, as os.Rename and Node's fs.rename make, still waits for
// it to be closed, as it waits for any reader. os.Open does not share delete
// (Go 1.26, syscall.Open; golang.org/issue/32088), so a file read through it
// cannot be replaced at all until it is closed: measured, the POSIX rename
// was refused whenever such a reader had the file open, and two such
// readers, reading in a loop, held a replacement off past its two seconds of
// retries in 2 package runs of 40 under load.
func open(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(longName(path))
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	// FILE_FLAG_BACKUP_SEMANTICS as os.Open sets it for reading: a folder
	// opens, and reading it is refused at once, not taken for a file held by
	// another program and tried again.
	h, err := windows.CreateFile(p, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// longName is path as the system takes it past MAX_PATH on a machine that
// did not opt into long paths: absolute, clean, in the \\?\ form, as os.Open
// makes it (fixLongPath). A path short enough is left as it is.
func longName(path string) string {
	if len(path) < 248 {
		return path
	}
	if !filepath.IsAbs(path) {
		abs, err := filepath.Abs(path)
		if err != nil {
			return path
		}
		path = abs
	}
	return extended(filepath.Clean(path))
}
