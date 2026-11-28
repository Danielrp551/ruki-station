//go:build !windows

package claudestate

import (
	"errors"
	"os"
	"syscall"
)

// processMatches reports whether pid is running. The creation time Claude
// Code records outside Windows is not in a documented form, so it is not
// compared; a reused pid makes the session look live, which errs on the safe
// side.
func processMatches(pid int, _ string) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, os.ErrPermission)
}
