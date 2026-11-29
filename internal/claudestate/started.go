package claudestate

import (
	"runtime"
	"strconv"
	"time"
)

// fileTimeEpochSeconds is 1601-01-01 in Unix time, the origin of a Windows
// FILETIME, which counts 100-nanosecond intervals.
const fileTimeEpochSeconds = 11644473600

// StartedAt is when the session's process started, and false when that cannot
// be told. Only Windows registrations record it in a documented form, a
// FILETIME; elsewhere the start is unknown and callers should assume the
// session may be old.
func (s Session) StartedAt() (time.Time, bool) {
	if runtime.GOOS != "windows" || s.ProcStart == "" {
		return time.Time{}, false
	}
	// A FILETIME fits in an int64 until the year 30828.
	ft, err := strconv.ParseInt(s.ProcStart, 10, 64)
	if err != nil || ft < fileTimeEpochSeconds*1e7 {
		return time.Time{}, false
	}
	unix100ns := ft - fileTimeEpochSeconds*1e7
	return time.Unix(unix100ns/1e7, unix100ns%1e7*100), true
}
