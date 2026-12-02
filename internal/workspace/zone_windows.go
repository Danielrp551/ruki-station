//go:build windows

package workspace

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// zoneStreamName is the stream Windows keeps a file's zone in.
const zoneStreamName = "Zone.Identifier"

// zoneSize bounds what is read of a zone stream: the zone is in its first
// lines, and the addresses after it can be long.
const zoneSize = 4 << 10

// zoneOf returns the zone the open file f is marked with. Its stream is
// opened through f's own handle, so it is the stream of the file read,
// whatever its path names by now.
func zoneOf(f *os.File) (int, error) {
	h, err := openStream(f, windows.GENERIC_READ, windows.FILE_OPEN)
	if errors.Is(err, windows.STATUS_OBJECT_NAME_NOT_FOUND) || err != nil && !streams(f) {
		return zoneNone, nil
	}
	if err != nil {
		return 0, fmt.Errorf("its Mark of the Web could not be read: %w", err)
	}
	s := os.NewFile(uintptr(h), f.Name()+":"+zoneStreamName)
	defer func() { _ = s.Close() }()
	data, err := io.ReadAll(io.LimitReader(s, zoneSize))
	if err != nil {
		return 0, fmt.Errorf("its Mark of the Web could not be read: %w", err)
	}
	return parseZone(data), nil
}

// mark writes zone into the zone stream of f, a file open for writing, or
// nothing for no zone.
func mark(f *os.File, zone int) error {
	if zone == zoneNone {
		return nil
	}
	h, err := openStream(f, windows.GENERIC_WRITE, windows.FILE_OVERWRITE_IF)
	if err != nil && !streams(f) {
		return nil // the file system cannot keep it
	}
	if err != nil {
		return fmt.Errorf("its Mark of the Web could not be written: %w", err)
	}
	s := os.NewFile(uintptr(h), f.Name()+":"+zoneStreamName)
	_, err = s.Write(zoneStream(zone))
	if cerr := s.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("its Mark of the Web could not be written: %w", err)
	}
	return nil
}

// streams tells whether f's file system keeps named streams: FAT, exFAT and
// some shares do not, and a file there has no zone (pointed out by the
// review, unmeasured: this machine has only NTFS).
func streams(f *os.File) bool {
	var flags uint32
	err := windows.GetVolumeInformationByHandle(windows.Handle(f.Fd()), nil, 0, nil, nil, &flags, nil, 0)
	return err != nil || flags&windows.FILE_NAMED_STREAMS != 0
}

// openStream opens f's zone stream relative to f's handle (NtCreateFile
// with the file as its root): a path would name whatever is there now.
func openStream(f *os.File, access, disposition uint32) (windows.Handle, error) {
	name, err := windows.NewNTUnicodeString(":" + zoneStreamName)
	if err != nil {
		return 0, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(f.Fd()), ObjectName: name}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var h windows.Handle
	err = windows.NtCreateFile(&h, access|windows.SYNCHRONIZE, &attrs, &windows.IO_STATUS_BLOCK{}, nil,
		windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		disposition, windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_NON_DIRECTORY_FILE, 0, 0)
	runtime.KeepAlive(f)
	return h, err
}
