//go:build !windows

package claudestate

import "path/filepath"

// RealPath resolves path to the folder it finally refers to. Outside Windows
// symbolic links are the only kind, and EvalSymlinks follows them.
func RealPath(path string) (string, error) { return filepath.EvalSymlinks(path) }
