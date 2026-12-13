package plugins

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// apart makes cmd one that a Ctrl-C given to this program does not reach, and
// that shows no window. It does not outlive a tool that ends this program with
// all it started: what it was fetching is then fetched again by the next call,
// as since Least a part of a plugin is never taken for the whole.
func apart(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
}
