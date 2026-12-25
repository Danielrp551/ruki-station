//go:build !windows

package repos

import "syscall"

// processAlive tells whether the process pid runs.
func processAlive(pid int) bool { return syscall.Kill(pid, 0) == nil }
