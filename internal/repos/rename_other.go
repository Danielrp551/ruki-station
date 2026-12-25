//go:build !windows && !linux && !darwin

package repos

import (
	"errors"
	"os"
)

// renameNew is refused on a system with no rename that keeps a taken name:
// rename(2) would replace an empty folder.
func renameNew(from, to string) error {
	return &os.LinkError{Op: "rename", Old: from, New: to, Err: errors.ErrUnsupported}
}
