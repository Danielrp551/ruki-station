//go:build !windows

package apply

import (
	"os/exec"
	"syscall"
	"time"
)

// runWhole runs cmd, and ends whatever it started with it, or linger after
// it: in a group of its own.
func runWhole(cmd *exec.Cmd, linger time.Duration) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Start(); err != nil {
		return err
	}
	group := cmd.Process.Pid
	defer func() {
		time.Sleep(linger)
		_ = syscall.Kill(-group, syscall.SIGKILL)
	}()
	return cmd.Wait()
}
