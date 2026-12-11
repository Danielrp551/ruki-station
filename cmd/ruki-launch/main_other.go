//go:build !windows

// Command ruki-launch starts Claude Code with one profile on Windows, where a
// script launcher cannot pass arguments on unchanged (design 33, step 14d).
// Elsewhere a shell alias does the same job, so it starts nothing here.
package main

import (
	"fmt"
	"os"

	"github.com/Danielrp551/ruki-station/internal/launch"
)

func main() {
	fmt.Fprintln(os.Stderr, "ruki-launch starts Claude Code profiles on Windows; on this system an alias that sets CLAUDE_CONFIG_DIR does the same")
	os.Exit(launch.RefusedCode)
}
