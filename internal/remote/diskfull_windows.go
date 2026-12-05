package remote

import (
	"errors"

	"golang.org/x/sys/windows"
)

// diskFull tells whether err says the disk had no room for what was written.
func diskFull(err error) bool {
	return errors.Is(err, windows.ERROR_DISK_FULL) || errors.Is(err, windows.ERROR_HANDLE_DISK_FULL)
}
