package main

import (
	"os"

	"github.com/Danielrp551/ruki-station/internal/launch"
)

// byHand tells whether this was run in the shell of a session of Claude Code,
// and not by Claude Code to connect. The variable alone does not tell: what a
// session starts (a terminal, an editor, claude mcp list) hands it on.
func byHand() bool {
	return os.Getenv(launch.SessionVar) != "" && !byClaudeCode()
}
