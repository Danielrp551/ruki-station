//go:build windows

package migrate

import (
	"context"
	"os/exec"
	"time"
)

// scheduledTasks reads the Task Scheduler's tasks the user can see, with the
// programs each starts, through schtasks, which ships with every Windows.
func scheduledTasks() (map[string][]taskAction, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "schtasks", "/query", "/xml", "ONE").Output()
	if err != nil {
		return nil, err
	}
	return parseTasks(out)
}
