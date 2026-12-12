//go:build !windows

package apply

import (
	"context"
	"os/exec"
)

// shellOf runs command as a program that gives it to the shell does.
func shellOf(command string) *exec.Cmd {
	return exec.CommandContext(context.Background(), "sh", "-c", command)
}
