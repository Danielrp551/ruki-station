//go:build windows

package atomicfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// folder is a folder held open to replace files within it.
type folder struct {
	path   string
	handle windows.Handle
}

// openFolder opens path, a folder, as os.OpenRoot does.
func openFolder(path string) (*folder, error) {
	p, err := windows.UTF16PtrFromString(longName(path))
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	return &folder{path: path, handle: h}, nil
}

func (f *folder) Close() error { return windows.CloseHandle(f.handle) }

// replace puts the file named from in the place of the one named to, both
// in the folder, as one step: a reader finds the old file or the new, never
// none. It asks for POSIX semantics, which replace a file even while another
// program has it open, if that program shares delete, as Claude Code does.
//
// When a reader that does not share delete, as os.Open does not, has the
// file open, the POSIX rename is refused with a sharing violation, and it is
// tried again, never the classic rename. os.Root tries the classic one at
// once, on that refusal as on any other. Measured on Windows 11, with four
// readers asking for the name in a loop under the load of this project's
// whole test suite: in 16,000 classic replacements the name went missing
// once, for 63 ms, and was refused as access denied, which is what a file
// being deleted answers, 8 times; in 16,000 POSIX replacements, neither
// ever. This project's test of readers racing a writer, which read through
// os.ReadFile until then, had met that missing name twice, both readers at
// once.
//
// Any other refusal falls back to the classic rename, as os.Root does: a
// file system without POSIX semantics answers in more ways than are known,
// and there the classic rename is the only one. The WSL file system and a
// share served by Windows answer STATUS_INVALID_PARAMETER (measured), ReFS
// ERROR_NOT_SUPPORTED (rust-lang/rust#138133).
func (f *folder) replace(from, to string) error {
	err := renameIn(f.handle, from, to, setRename)
	if err == nil {
		return nil
	}
	// A folder in the way is refused at once, as os.Root refuses it, not
	// taken for a file held by another program and tried again.
	if info, lerr := os.Lstat(filepath.Join(f.path, to)); lerr == nil && info.IsDir() {
		err = syscall.EEXIST
	}
	return &os.LinkError{Op: "rename", Old: filepath.Join(f.path, from), New: filepath.Join(f.path, to), Err: err}
}

// renameInfo is FILE_RENAME_INFORMATION_EX, and FILE_RENAME_INFORMATION,
// whose first field is a boolean where this one's is flags, in the same
// place. The name is relative to RootDirectory.
type renameInfo struct {
	Flags          uint32
	RootDirectory  windows.Handle
	FileNameLength uint32
	FileName       [windows.MAX_PATH]uint16
}

// The information classes of NtSetInformationFile that rename.
const (
	fileRenameInformation   = 10
	fileRenameInformationEx = 65
)

// renameCall sets rename information of one class on handle; tests stand
// in for the system with it.
type renameCall func(handle windows.Handle, info *renameInfo, class uint32) error

// setRename is the renameCall Replace makes. A test that stands in for it
// must not run in parallel with others.
var setRename renameCall = ntRename

func ntRename(handle windows.Handle, info *renameInfo, class uint32) error {
	return windows.NtSetInformationFile(handle, &windows.IO_STATUS_BLOCK{}, (*byte)(unsafe.Pointer(info)), uint32(unsafe.Sizeof(*info)), class) //nolint:gosec // G103: a renameInfo, laid out as the system's, with its own size
}

// renameIn renames from to to, both in the folder dir, with POSIX semantics
// and, where the file system does not support them, the classic rename.
func renameIn(dir windows.Handle, from, to string, set renameCall) error {
	name, err := windows.NewNTUnicodeString(from)
	if err != nil {
		return err
	}
	attrs := &windows.OBJECT_ATTRIBUTES{RootDirectory: dir, ObjectName: name}
	attrs.Length = uint32(unsafe.Sizeof(*attrs))
	var h windows.Handle
	err = windows.NtCreateFile(&h, windows.SYNCHRONIZE|windows.DELETE, attrs, &windows.IO_STATUS_BLOCK{}, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return errno(err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return renameHandle(h, dir, to, set)
}

// renameHandle renames the file open as h to name, in the folder dir.
func renameHandle(h, dir windows.Handle, name string, set renameCall) error {
	target, err := windows.UTF16FromString(name)
	if err != nil {
		return err
	}
	if len(target) > windows.MAX_PATH {
		return syscall.EINVAL
	}
	info := renameInfo{
		Flags:          windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS,
		RootDirectory:  dir,
		FileNameLength: uint32((len(target) - 1) * 2), //nolint:gosec // G115: at most MAX_PATH characters, checked above
	}
	copy(info.FileName[:], target)
	err = set(h, &info, fileRenameInformationEx)
	if err == nil || heldOpen(err) {
		return errno(err)
	}
	info.Flags = 1 // ReplaceIfExists
	return errno(set(h, &info, fileRenameInformation))
}

// heldOpen tells whether a rename with POSIX semantics was refused because
// another program has the file open without sharing delete: the refusal
// measured whenever such a reader held the file, and the one the classic
// rename is not tried for (see replace).
func heldOpen(err error) bool {
	st, ok := errors.AsType[windows.NTStatus](err)
	return ok && st == windows.STATUS_SHARING_VIOLATION
}

// errno turns an NT status into the Windows error it stands for, which
// retry and the errors package know.
func errno(err error) error {
	if st, ok := errors.AsType[windows.NTStatus](err); ok {
		return st.Errno()
	}
	return err
}
