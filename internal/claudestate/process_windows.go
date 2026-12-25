//go:build windows

package claudestate

import (
	"errors"
	"math"
	"strconv"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// processState reports whether pid is a running process created at procStart,
// a FILETIME in decimal, and the path of the program it runs, empty when that
// cannot be read. An empty procStart only checks that the pid is running.
func processState(pid int, procStart string) (alive bool, program string) {
	alive, program, start := processCheck(pid, procStart)
	switch start {
	case startEarlier, startLater, startStrange:
		// Not the start recorded: another process has the pid now.
		return false, program
	}
	return alive, program
}

// processCheck is processState with what was found of the start time Claude
// Code recorded, against the process's own.
func processCheck(pid int, procStart string) (alive bool, program string, start startCheck) {
	if pid <= 0 || pid > math.MaxUint32 {
		return false, "", startNone // not a pid Windows can have handed out
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		// No such process is the one answer that proves it is gone. Anything
		// else, such as access denied, means it exists.
		return !errors.Is(err, windows.ERROR_INVALID_PARAMETER), "", startNone
	}
	defer func() { _ = windows.CloseHandle(h) }()

	var code uint32
	if windows.GetExitCodeProcess(h, &code) == nil && code != uint32(windows.STATUS_PENDING) {
		return false, "", startNone // exited; the handle only keeps its record alive
	}
	program = imagePath(h)
	if procStart == "" {
		return true, program, startNone
	}
	want, err := strconv.ParseUint(procStart, 10, 64)
	if err != nil {
		return true, program, startUnread
	}
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return true, program, startNone
	}
	got := uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime)
	switch {
	case got == want:
		return true, program, startSame
	case !plausibleFiletime(want, time.Now()):
		return true, program, startStrange
	case want > got:
		// Recorded after this process began: no process that had the pid
		// before it can have begun then, so it is not a pid used again.
		return true, program, startLater
	}
	return true, program, startEarlier
}

// plausibleFiletime tells whether ft can be the FILETIME of a process that
// runs now: after the year 2000, and not later than a day from now.
func plausibleFiletime(ft uint64, now time.Time) bool {
	const y2000 = 946684800 // in Unix seconds
	low := uint64(y2000+fileTimeEpochSeconds) * 1e7
	high := uint64(now.Add(24*time.Hour).Unix()+fileTimeEpochSeconds) * 1e7 //nolint:gosec // now is after 1970
	return ft >= low && ft <= high
}

// ProcessStart is when the process pid began, as Claude Code records it in a
// registration: a FILETIME in decimal; "" when it cannot be read.
func ProcessStart(pid int) string {
	if pid <= 0 || pid > math.MaxUint32 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return ""
	}
	return strconv.FormatUint(uint64(created.HighDateTime)<<32|uint64(created.LowDateTime), 10)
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

// Running lists the programs running on this machine whose name may be
// Claude Code's (claude, claude-something): their pid, their parent's, their
// program and when they began. One that cannot be looked at (gone, or of
// another user) is left out.
func Running() ([]Process, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(snap) }()
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var out []Process
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if !claudeName(windows.UTF16ToString(e.ExeFile[:])) {
			continue
		}
		h, oerr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.ProcessID)
		if oerr != nil {
			continue
		}
		var created, exited, kernel, user windows.Filetime
		terr := windows.GetProcessTimes(h, &created, &exited, &kernel, &user)
		program := imagePath(h)
		_ = windows.CloseHandle(h)
		if terr != nil {
			continue
		}
		out = append(out, Process{PID: int(e.ProcessID), Parent: int(e.ParentProcessID), Program: program,
			Started: time.Unix(0, created.Nanoseconds())})
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return out, err
	}
	return out, nil
}

// StartedAs tells whether p, as Running listed it, began at start, a start
// as ProcessStart says it: the same process, not another given its pid since.
func StartedAs(p Process, start string) bool {
	v, err := strconv.ParseUint(start, 10, 64)
	if err != nil || v == 0 || p.Started.IsZero() {
		return false
	}
	// Compared as FILETIMEs: one taken to nanoseconds wraps for a value no
	// clock gives, and two such would compare alike.
	ft := windows.NsecToFiletime(p.Started.UnixNano())
	return uint64(ft.HighDateTime)<<32|uint64(ft.LowDateTime) == v
}
