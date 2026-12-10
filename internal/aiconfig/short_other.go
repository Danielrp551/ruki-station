//go:build !windows

package aiconfig

// shortName is path itself: only Windows gives a folder a second, 8.3 name.
func shortName(path string) string { return path }
