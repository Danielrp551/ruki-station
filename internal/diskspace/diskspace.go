// Package diskspace tells how much room is left on a disk.
package diskspace

// Free returns the bytes available to this user on the volume holding
// path, which must exist.
func Free(path string) (uint64, error) { f, _, err := space(path); return f, err }

// Size returns the size of the volume holding path, which must exist.
func Size(path string) (uint64, error) { _, s, err := space(path); return s, err }
