//go:build windows

package main

import (
	"time"

	"golang.org/x/sys/windows"
)

// processBegun is when this process was made, as the system says: its start
// counts in the hook's time (the review of 15c, F2).
func processBegun() time.Time {
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(windows.CurrentProcess(), &created, &exited, &kernel, &user) != nil {
		return processStarted
	}
	return time.Unix(0, created.Nanoseconds())
}
