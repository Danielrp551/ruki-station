package remote

import (
	"syscall"

	"golang.org/x/sys/windows"
)

var diskFullErrnos = []syscall.Errno{windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL}
