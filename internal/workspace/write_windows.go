//go:build windows

package workspace

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// reOpenFile opens again the file of a handle, with other access and sharing:
// no path is looked up, so it is the same file whatever its path names now.
var reOpenFile = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReOpenFile")

func reopen(f *os.File, access, share uint32) (windows.Handle, error) {
	r, _, err := reOpenFile.Call(f.Fd(), uintptr(access), uintptr(share), 0)
	runtime.KeepAlive(f)
	if h := windows.Handle(r); h != windows.InvalidHandle {
		return h, nil
	}
	return windows.InvalidHandle, err
}

// keepWritersOut returns f opened again so that no other program can open
// it for writing while it is open, though it can still be replaced or
// removed (it shares delete). A program that has it open for writing makes
// it ErrBusy. f is closed.
func keepWritersOut(f *os.File) (*os.File, error) {
	defer func() { _ = f.Close() }()
	h, err := reopen(f, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, fmt.Errorf("%w: it is open for writing", ErrBusy)
	}
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), f.Name()), nil
}

// busy tells an error of another program holding the file.
func busy(err error) error {
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return fmt.Errorf("%w: %w", ErrBusy, err)
	}
	return err
}

// refusal tells why replacing or removing the file old, open, failed with
// err: ErrBusy when another program has it open without sharing its
// deletion, ErrRefused when its access list keeps this user from deleting
// it, nil when neither, which leaves this writer's own hold of it: a file
// system without POSIX renames refuses to replace or remove a file that is
// open. Go falls back from a POSIX rename to the classic one, whose error is
// access denied whatever the cause (measured), so the cause is asked of the
// file itself, by opening it again for deletion. (Found by the second
// review: access denied was taken for in use.)
func refusal(old *os.File, err error) error {
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return fmt.Errorf("%w: %w", ErrBusy, err)
	}
	h, perr := reopen(old, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	switch {
	case perr == nil:
		_ = windows.CloseHandle(h)
		return nil
	case errors.Is(perr, windows.ERROR_SHARING_VIOLATION):
		return fmt.Errorf("%w: %w", ErrBusy, err)
	case errors.Is(perr, windows.ERROR_ACCESS_DENIED):
		return fmt.Errorf("%w: its access list here keeps it from being replaced or removed: %w", ErrRefused, err)
	}
	return err
}

// GetFinalPathNameByHandle's flags, which x/sys does not name: the path as
// the disk spells it, without its volume.
const (
	fileNameNormalized = 0x0
	volumeNameNone     = 0x4
)

// diskName returns the name the disk gives the file old now, if it is base
// by its fold: Windows takes a name in any case, and a replacement by the
// name a listing gave would undo a rename of its case made since.
func diskName(old *os.File, base string) string {
	var buf [windows.MAX_LONG_PATH]uint16
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(old.Fd()), &buf[0], uint32(len(buf)), fileNameNormalized|volumeNameNone)
	runtime.KeepAlive(old)
	if err != nil || int(n) > len(buf) {
		return base
	}
	full := windows.UTF16ToString(buf[:n])
	name := full[strings.LastIndexByte(full, '\\')+1:]
	if Fold(name) != Fold(base) {
		return base // another hard link's name
	}
	return name
}

// kept are the marks of a file a new one would not have, and keeps.
const kept = windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_SYSTEM | windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED

// fileBasicInfo is FILE_BASIC_INFO; times of 0 are left as they are.
type fileBasicInfo struct {
	CreationTime, LastAccessTime, LastWriteTime, ChangeTime int64
	FileAttributes                                          uint32
	_                                                       uint32
}

// protect gives the temp, in folder, what of old's protection a new file
// would not have: its hidden and system marks now, and its access list,
// when its owner set one rather than it being only inherited from its
// folder, once the temp is in old's place (found by the review: an
// owner-only list became the folder's, which let others change the file).
// It returns keep: keep(true) puts the list on the file the temp has become,
// through a handle of the temp kept open meanwhile, and keep(false) lets the
// handle go. The list waits so that one denying deletion cannot keep the
// temp from being renamed, or removed when the write fails (found by the
// second review: temps no one could delete, every cycle). A list wholly
// inherited, the usual, is the temp's already.
func protect(folder *os.Root, temp string, old *os.File) (func(placed bool) error, error) {
	none := func(bool) error { return nil }
	var d windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(old.Fd()), &d); err != nil {
		return none, err
	}
	marks := d.FileAttributes & kept
	sd, err := windows.GetSecurityInfo(windows.Handle(old.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return none, err
	}
	control, _, err := sd.Control()
	if err != nil {
		return none, err
	}
	dacl, _, err := sd.DACL()
	if err != nil && !errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return none, err
	}
	protected := control&windows.SE_DACL_PROTECTED != 0
	own := dacl != nil && (protected || explicit(dacl))
	if marks == 0 && !own {
		return none, nil
	}
	t, err := folder.Open(temp)
	if err != nil {
		return none, err
	}
	defer func() { _ = t.Close() }()
	h, err := reopen(t, windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES|windows.READ_CONTROL|windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if err != nil {
		return none, err
	}
	if marks != 0 {
		var info fileBasicInfo
		err := windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))) //nolint:gosec // G103: a fileBasicInfo, laid out as the system's, with its own size
		if err == nil {
			info = fileBasicInfo{FileAttributes: info.FileAttributes | marks}
			err = windows.SetFileInformationByHandle(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))) //nolint:gosec // G103: as above
		}
		if err != nil {
			_ = windows.CloseHandle(h)
			return none, err
		}
	}
	return func(placed bool) error {
		defer func() { _ = windows.CloseHandle(h) }()
		if !placed || !own {
			return nil
		}
		how := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
		if protected {
			how = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
		}
		err := windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT, how, nil, nil, dacl, nil)
		runtime.KeepAlive(sd) // dacl lies in sd
		return err
	}, nil
}

// explicit tells whether an access list holds an entry its file's owner set
// on it, not inherited from its folder.
func explicit(dacl *windows.ACL) bool {
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, i, &ace) != nil {
			return true // unread: taken for the owner's, so kept
		}
		if ace.Header.AceFlags&windows.INHERITED_ACE == 0 {
			return true
		}
	}
	return false
}
