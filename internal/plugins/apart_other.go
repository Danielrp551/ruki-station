//go:build !windows

package plugins

import (
	"os/exec"
	"syscall"
)

// apart makes cmd one that a Ctrl-C given to this program does not reach.
func apart(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
