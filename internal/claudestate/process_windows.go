//go:build windows

package claudestate

import (
	"errors"
	"math"
	"strconv"

	"golang.org/x/sys/windows"
)

// processMatches reports whether pid is a running process created at
// procStart, a FILETIME in decimal. An empty procStart only checks that the
// pid is running.
func processMatches(pid int, procStart string) bool {
	if pid <= 0 || pid > math.MaxUint32 {
		return false // not a pid Windows can have handed out
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		// No such process is the one answer that proves it is gone. Anything
		// else, such as access denied, means it exists.
		return !errors.Is(err, windows.ERROR_INVALID_PARAMETER)
	}
	defer func() { _ = windows.CloseHandle(h) }()

	var code uint32
	if windows.GetExitCodeProcess(h, &code) == nil && code != uint32(windows.STATUS_PENDING) {
		return false // exited; the handle only keeps its record alive
	}
	if procStart == "" {
		return true
	}
	want, err := strconv.ParseUint(procStart, 10, 64)
	if err != nil {
		return true
	}
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return true
	}
	return uint64(created.HighDateTime)<<32|uint64(created.LowDateTime) == want
}
