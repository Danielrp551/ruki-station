//go:build windows

package claudestate

import (
	"io/fs"
	"syscall"
	"time"
)

// createdAt is when the file of info was made, as Windows keeps it.
func createdAt(info fs.FileInfo) (time.Time, bool) {
	d, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok || d == nil {
		return time.Time{}, false
	}
	return time.Unix(0, d.CreationTime.Nanoseconds()), true
}
