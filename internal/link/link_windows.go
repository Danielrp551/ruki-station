//go:build windows

package link

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// dir makes a junction: an empty folder with a mount point reparse point.
// The layout is REPARSE_DATA_BUFFER's MountPointReparseBuffer: the target in
// NT form (\??\C:\...) as the substitute name and in DOS form as the print
// name, each terminated by a NUL that the lengths leave out.
func dir(path, target string) error {
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	if err := os.Mkdir(path, 0o755); err != nil { //nolint:gosec // G301: a junction carries no permissions of its own
		return err
	}
	if err := setMountPoint(path, abs); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("link: making %s point at %s: %w", path, abs, err)
	}
	return nil
}

// maxReparseData is what a reparse point may carry after its 8-byte header:
// MAXIMUM_REPARSE_DATA_BUFFER_SIZE is 16 KiB. Every length below is checked
// against it, which also keeps each one within its 16-bit field.
const maxReparseData = 16*1024 - 8

func setMountPoint(path, target string) error {
	sub := utf16.Encode([]rune(`\??\` + target))
	printName := utf16.Encode([]rune(target))
	subBytes, printBytes := 2*len(sub), 2*len(printName)
	// Four 16-bit header fields, then both names, each followed by a NUL.
	size := 8 + subBytes + 2 + printBytes + 2
	if size > maxReparseData {
		return fmt.Errorf("%s is too long to be a junction's target", target)
	}
	data := make([]byte, size)
	binary.LittleEndian.PutUint16(data[0:], 0)                  // SubstituteNameOffset
	binary.LittleEndian.PutUint16(data[2:], uint16(subBytes))   //nolint:gosec // G115: bounded by maxReparseData above; SubstituteNameLength
	binary.LittleEndian.PutUint16(data[4:], uint16(subBytes+2)) //nolint:gosec // G115: bounded by maxReparseData above; PrintNameOffset
	binary.LittleEndian.PutUint16(data[6:], uint16(printBytes)) //nolint:gosec // G115: bounded by maxReparseData above; PrintNameLength
	for i, c := range sub {
		binary.LittleEndian.PutUint16(data[8+2*i:], c)
	}
	for i, c := range printName {
		binary.LittleEndian.PutUint16(data[8+subBytes+2+2*i:], c)
	}
	buf := make([]byte, 8+size)
	binary.LittleEndian.PutUint32(buf[0:], windows.IO_REPARSE_TAG_MOUNT_POINT)
	binary.LittleEndian.PutUint16(buf[4:], uint16(size)) // ReparseDataLength
	copy(buf[8:], data)

	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var returned uint32
	return windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &buf[0], uint32(len(buf)), nil, 0, &returned, nil) //nolint:gosec // G115: at most 16 KiB, checked above
}

// target reads a junction or a symbolic link back, through Go's own reader
// of reparse points.
func target(path string) (string, bool) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		return "", false
	}
	t, err := os.Readlink(path)
	if err != nil {
		return "", false
	}
	t = strings.TrimPrefix(t, `\??\`)
	t = strings.TrimPrefix(t, `\\?\`)
	return t, true
}
