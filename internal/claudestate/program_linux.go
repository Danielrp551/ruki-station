//go:build linux

package claudestate

import (
	"os"
	"strconv"
)

// programOf is the program pid runs, read from /proc, or "" when unreadable.
func programOf(pid int) string {
	path, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		return ""
	}
	return path
}
