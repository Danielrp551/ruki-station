package claudestate

import (
	"slices"
	"strings"
)

// Cleared is the environment without what would point Claude Code at a
// profile, or at a session it would take itself to run in.
func Cleared(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(v string) bool {
		name, _, _ := strings.Cut(strings.ToUpper(v), "=")
		return strings.HasPrefix(name, "CLAUDE") || strings.HasPrefix(name, "ANTHROPIC")
	})
}
