//go:build !windows

package atomicfile

// passing is false: elsewhere Go's own tool retries no read and no rename
// that cannot replace, and the tests here met nothing to retry.
func passing(error) bool { return false }
