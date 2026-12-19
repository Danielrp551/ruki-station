package main

import (
	"strings"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/proc"
)

// byClaudeCode tells whether this was started as Claude Code starts a helper:
// through cmd.exe, by itself (design 54, B19). A shell of a session is another
// program, or is under one.
func byClaudeCode() bool {
	above, err := proc.Ancestors()
	return err == nil && startedAs(above)
}

func startedAs(above []proc.Process) bool {
	// One whose name does not read is not given the benefit of the doubt here: a
	// server seen to fail costs less than a key in a conversation.
	return len(above) > 1 && strings.EqualFold(above[0].Name, "cmd.exe") && above[1].Name != "" && claudestate.MayBeClaudeCode(above[1].Name)
}
