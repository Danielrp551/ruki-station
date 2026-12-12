package apply

import (
	"context"
	"os/exec"
	"syscall"
)

// shellOf runs command as a program that gives it to the shell does: whole,
// its quotes as they are.
func shellOf(command string) *exec.Cmd {
	cmd := exec.CommandContext(context.Background(), "cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + command + `"`}
	return cmd
}
