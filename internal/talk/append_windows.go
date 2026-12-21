package talk

import (
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// appendAccess is what a handle that adds at the end of a conversation's file
// may do (research 73, step 2; 74, 9): read, add at the end, and read and set
// its attributes. Never FILE_WRITE_DATA nor any generic right to write: with
// it, a write after a read at 0 wrote over the file's start (measured on
// Windows 11, 74). With FILE_APPEND_DATA alone, every write goes at the end,
// wherever the handle last read.
const appendAccess = windows.FILE_READ_DATA | windows.FILE_APPEND_DATA | windows.FILE_READ_ATTRIBUTES | windows.FILE_WRITE_ATTRIBUTES | windows.SYNCHRONIZE

// cutAccess is what a handle that cuts this program's own bytes back from a
// conversation's file may do: read, and write data, which setting its end
// needs. Nothing is ever written through it.
const cutAccess = windows.FILE_READ_DATA | windows.FILE_WRITE_DATA | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE

// shareAll is every kind of sharing: Claude Code never finds a conversation's
// file held by this program (design 67, T16).
const shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

// appendFile is a conversation's file opened to add at its end only, sharing
// all, never through a link.
type appendFile struct {
	*os.File
	h windows.Handle
}

// openAppend opens path to add at its end only, and returns its identity.
func openAppend(path string) (*appendFile, string, error) {
	f, id, err := openWith(path, appendAccess)
	if err != nil {
		return nil, "", err
	}
	return &appendFile{File: f, h: windows.Handle(f.Fd())}, id, nil
}

// openCut opens path to cut it back, and returns its identity.
func openCut(path string) (*os.File, string, error) { return openWith(path, cutAccess) }

// openWith opens the file at path with access, sharing all, refusing a link
// as openShared does.
func openWith(path string, access uint32) (*os.File, string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, "", err
	}
	h, err := windows.CreateFile(p, access, shareAll, nil, windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, "", &os.PathError{Op: "open", Path: path, Err: err}
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return nil, "", &os.PathError{Op: "open", Path: path, Err: err}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = windows.CloseHandle(h)
		return nil, "", fmt.Errorf("talk: %s is a link", path)
	}
	id := fmt.Sprintf("%08x-%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
	return os.NewFile(uintptr(h), path), id, nil
}

// Append adds b at the end of the file, in one write: the handle has no right
// to write anywhere else, and no place is given.
func (a *appendFile) Append(b []byte) error {
	if len(b) == 0 {
		return nil
	}
	var n uint32
	if err := windows.WriteFile(a.h, b, &n, nil); err != nil {
		return &os.PathError{Op: "write", Path: a.Name(), Err: err}
	}
	if int(n) != len(b) {
		return fmt.Errorf("talk: %d bytes of %d written to %s", n, len(b), a.Name())
	}
	return nil
}

// SetTime sets the file's time of last writing, through the handle.
func (a *appendFile) SetTime(t time.Time) error {
	ft := windows.NsecToFiletime(t.UnixNano())
	if err := windows.SetFileTime(a.h, nil, nil, &ft); err != nil {
		return &os.PathError{Op: "settime", Path: a.Name(), Err: err}
	}
	return nil
}
