//go:build darwin

package atomicfile

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// publish gives temp the name with renamex_np and RENAME_EXCL, which fails
// when the name exists. A file system that does not support the flag answers
// ENOTSUP (rename(2)); it gets a hard link instead.
func publish(temp, name string) error {
	err := unix.RenamexNp(temp, name, unix.RENAME_EXCL)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EINVAL) {
		return publishByLink(temp, name)
	}
	if err != nil {
		return &os.LinkError{Op: "rename", Old: temp, New: name, Err: err}
	}
	return nil
}
