package migrate

import (
	"context"
	"os/exec"
	"time"
)

// gitTimeout bounds each git command. A git that hangs, on a lock left by a
// crashed process for instance, then fails one step, which is reported,
// instead of holding the whole migration and its lock forever.
const gitTimeout = 2 * time.Minute

// runGit runs git with args and returns its standard output, or with combined
// set, standard output and error together for a message.
func runGit(combined bool, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	if combined {
		return cmd.CombinedOutput()
	}
	return cmd.Output()
}
