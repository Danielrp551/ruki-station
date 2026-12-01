//go:build !windows

package atomicfile

import "os"

// open is os.Open: elsewhere a file open for reading never keeps it from
// being replaced or deleted.
func open(path string) (*os.File, error) { return os.Open(path) }
