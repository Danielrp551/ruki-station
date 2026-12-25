//go:build !windows

package repos

import (
	"os/exec"
	"syscall"
)

// tree is a program started with all it starts in one process group.
type tree struct {
	group int
	own   bool
	cmd   *exec.Cmd
}

// startWhole starts cmd in a process group of its own, which kill ends
// whole. In the owner's console it stays in the console's group: a program
// of another group that reads the terminal, as a credential helper asking,
// would be stopped there; the owner's Ctrl-C ends it with this one. quiet
// says nothing here: no window opens.
func startWhole(cmd *exec.Cmd, quiet bool) (*tree, error) {
	if quiet {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &tree{group: cmd.Process.Pid, own: quiet, cmd: cmd}, nil
}

// kill ends every program of the tree now.
func (t *tree) kill() error {
	if !t.own {
		return t.cmd.Process.Kill()
	}
	return syscall.Kill(-t.group, syscall.SIGKILL)
}

// close ends what is left of the tree.
func (t *tree) close() {
	if t.own {
		_ = syscall.Kill(-t.group, syscall.SIGKILL)
	}
}
