//go:build darwin

package claudestate

import (
	"bytes"

	"golang.org/x/sys/unix"
)

// programOf is the program pid runs, or "" when it cannot be read. The
// kern.procargs2 sysctl returns the argument count as a 32-bit integer
// followed by the executable path, NUL terminated; reading it needs no
// privilege for the user's own processes.
func programOf(pid int) string {
	buf, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(buf) <= 4 {
		return ""
	}
	path := buf[4:]
	if i := bytes.IndexByte(path, 0); i >= 0 {
		path = path[:i]
	}
	return string(path)
}
