//go:build !windows

package plugins

// far tells whether a drive is one of the network: only Windows has drives.
func far(string) bool { return false }
