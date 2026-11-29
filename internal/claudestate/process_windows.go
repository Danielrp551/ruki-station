//go:build windows

package claudestate

import (
	"errors"
	"math"
	"strconv"

	"golang.org/x/sys/windows"
)

// processState reports whether pid is a running process created at procStart,
// a FILETIME in decimal, and the path of the program it runs, empty when that
// cannot be read. An empty procStart only checks that the pid is running.
func processState(pid int, procStart string) (alive bool, program string) {
	if pid <= 0 || pid > math.MaxUint32 {
		return false, "" // not a pid Windows can have handed out
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		// No such process is the one answer that proves it is gone. Anything
		// else, such as access denied, means it exists.
		return !errors.Is(err, windows.ERROR_INVALID_PARAMETER), ""
	}
	defer func() { _ = windows.CloseHandle(h) }()

	var code uint32
	if windows.GetExitCodeProcess(h, &code) == nil && code != uint32(windows.STATUS_PENDING) {
		return false, "" // exited; the handle only keeps its record alive
	}
	program = imagePath(h)
	if procStart == "" {
		return true, program
	}
	want, err := strconv.ParseUint(procStart, 10, 64)
	if err != nil {
		return true, program
	}
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return true, program
	}
	return uint64(created.HighDateTime)<<32|uint64(created.LowDateTime) == want, program
}

// imagePath is the full path of the program a process runs, in Win32 form.
func imagePath(h windows.Handle) string {
	n := uint32(windows.MAX_LONG_PATH)
	buf := make([]uint16, n)
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}
