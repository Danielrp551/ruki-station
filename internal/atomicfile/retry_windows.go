//go:build windows

package atomicfile

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// passing tells whether Windows refused an operation for a reason that goes
// away by itself: another program, most often an antivirus scanning a file
// just written, holding the file for a moment. Opening it then fails with a
// sharing violation, or access denied. Go's own tool retries the same two
// errors (src/cmd/internal/robustio, golang.org/issue/31247 and
// golang.org/issue/32188); here the test of readers racing a writer met the
// first in 5 runs of 40, always on the first object of a new folder.
func passing(err error) bool {
	errno, ok := errors.AsType[syscall.Errno](err)
	return ok && (errno == windows.ERROR_SHARING_VIOLATION || errno == windows.ERROR_ACCESS_DENIED)
}
