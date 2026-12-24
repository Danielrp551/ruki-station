//go:build !windows && !linux && !darwin

package claudestate

import "time"

// BootTime cannot tell when this system started: never known.
func BootTime() (time.Time, bool) { return time.Time{}, false }
