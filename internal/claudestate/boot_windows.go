//go:build windows

package claudestate

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// getTickCount64 is how long the system has run, in milliseconds, sleep and
// hibernation included.
var getTickCount64 = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetTickCount64")

// BootTime is when the machine last started, and false when that cannot be
// told: now less how long the system has run.
func BootTime() (time.Time, bool) {
	if getTickCount64.Find() != nil {
		return time.Time{}, false
	}
	now := time.Now()
	lo, hi, _ := getTickCount64.Call()
	ms := uint64(lo)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		// A 32-bit program is given the 64 bits in two halves.
		ms |= uint64(hi) << 32
	}
	if ms == 0 || ms > uint64(100*365*24*time.Hour/time.Millisecond) {
		return time.Time{}, false
	}
	return now.Add(-time.Duration(ms) * time.Millisecond), true //nolint:gosec // bounded above
}
