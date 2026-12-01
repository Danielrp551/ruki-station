// Package diskspace tells how much room is left on a disk.
package diskspace

// Free returns the bytes available to this user on the volume holding
// path, which must exist.
func Free(path string) (uint64, error) { return free(path) }
