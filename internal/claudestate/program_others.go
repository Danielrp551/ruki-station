//go:build !windows && !linux && !darwin

package claudestate

// programOf cannot tell the program of another process on this system. An
// unknown program counts as Claude Code, which keeps callers on the safe side.
func programOf(int) string { return "" }
