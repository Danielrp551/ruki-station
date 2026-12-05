//go:build !windows

package remote

import "syscall"

var diskFullErrnos = []syscall.Errno{syscall.ENOSPC}
