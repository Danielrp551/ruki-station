//go:build !windows

package claudestate

import (
	"errors"
	"os"
	"syscall"
)

// processState reports whether pid is running, and the path of the program it
// runs, empty when that cannot be read. The creation time Claude Code records
// outside Windows is not in a documented form, so it is not compared; a
// reused pid makes the session look live, which errs on the safe side.
func processState(pid int, _ string) (alive bool, program string) {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false, ""
	}
	err = p.Signal(syscall.Signal(0))
	if err != nil && !errors.Is(err, os.ErrPermission) {
		return false, ""
	}
	return true, programOf(pid)
}

// processCheck is processState with what was found of the start time: never
// compared here.
func processCheck(pid int, procStart string) (bool, string, startCheck) {
	alive, program := processState(pid, procStart)
	return alive, program, startNone
}

// ProcessStart is when the process pid began, in the form Claude Code records
// it: not documented outside Windows, so "", never compared.
func ProcessStart(int) string { return "" }

// StartedAs tells whether p began at start, a start as ProcessStart says it:
// never outside Windows, where ProcessStart says none.
func StartedAs(Process, string) bool { return false }
