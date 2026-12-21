//go:build !windows && !linux

package claudestate

// Running cannot list the programs of this system: none is said, and a Claude
// Code with no registration here is not seen (macOS, for one).
func Running() ([]Process, error) { return nil, nil }
