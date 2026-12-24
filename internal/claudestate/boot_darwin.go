//go:build darwin

package claudestate

import (
	"time"

	"golang.org/x/sys/unix"
)

// BootTime is when the machine last started, as kern.boottime says, and false
// when that cannot be told.
func BootTime() (time.Time, bool) {
	tv, err := unix.SysctlTimeval("kern.boottime")
	if err != nil || tv.Sec <= 0 {
		return time.Time{}, false
	}
	return time.Unix(tv.Sec, int64(tv.Usec)*1000), true
}
