//go:build !windows

package remote

import (
	"errors"
	"syscall"
)

// diskFull tells whether err says the disk had no room for what was written.
func diskFull(err error) bool { return errors.Is(err, syscall.ENOSPC) }
