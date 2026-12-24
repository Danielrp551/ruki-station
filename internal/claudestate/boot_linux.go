//go:build linux

package claudestate

import "time"

// BootTime is when the machine last started, from /proc/stat, and false when
// that cannot be told.
func BootTime() (time.Time, bool) {
	t, err := bootTime()
	return t, err == nil
}
