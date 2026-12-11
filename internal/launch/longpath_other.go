//go:build !windows

package launch

// longPath is path: only Windows has short names.
func longPath(path string) string { return path }
