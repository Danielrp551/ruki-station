//go:build !windows

package main

import "time"

// processBegun is about when this process began: where the system's own time
// of it is not read, as its package's start.
func processBegun() time.Time { return processStarted }
