//go:build !windows

package repos

import (
	"errors"
	"os"
	"syscall"
)

// syncFolder flushes the folder that holds a new name, so the name survives
// a power cut with what it names.
func syncFolder(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	if err := d.Sync(); err != nil && !errors.Is(err, errors.ErrUnsupported) && !errors.Is(err, syscall.EINVAL) {
		return err
	}
	return nil
}
