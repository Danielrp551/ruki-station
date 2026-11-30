//go:build windows

package claudestate

import (
	"fmt"
	"strings"

	"golang.org/x/sys/windows"
)

// RealPath resolves path to the folder it finally refers to, following
// junctions and symbolic links.
//
// filepath.EvalSymlinks is not enough on Windows: since Go 1.23 it no longer
// follows mount points, which is what an NTFS junction is, and every Claude
// Code profile on the machine this was written for shares its projects folder
// through one. The operating system knows the final path of an open handle,
// so it is asked directly.
func RealPath(path string) (string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(p, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", fmt.Errorf("claudestate: opening %s: %w", path, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()

	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(windows.MAX_LONG_PATH), 0)
	if err != nil {
		return "", fmt.Errorf("claudestate: resolving %s: %w", path, err)
	}
	final := windows.UTF16ToString(buf[:n])
	// The API answers in the \\?\ form; everything else here uses plain paths.
	// A network path keeps the two backslashes it starts with.
	if rest, ok := strings.CutPrefix(final, `\\?\UNC\`); ok {
		return `\\` + rest, nil
	}
	return strings.TrimPrefix(final, `\\?\`), nil
}
