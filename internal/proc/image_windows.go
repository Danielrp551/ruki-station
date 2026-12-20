//go:build windows

package proc

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// Image is the path of the program that the process pid runs.
func Image(pid int) (string, error) {
	if pid <= 0 {
		return "", fmt.Errorf("proc: no process %d", pid)
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid)) //nolint:gosec // G115: a process id
	if err != nil {
		return "", fmt.Errorf("proc: %w", err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf)) //nolint:gosec // G115: a constant
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", fmt.Errorf("proc: %w", err)
	}
	return windows.UTF16ToString(buf[:n]), nil
}
