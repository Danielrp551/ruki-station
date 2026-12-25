package repos

import (
	"os"

	"golang.org/x/sys/unix"
)

// renameNew gives the folder from the name to only if to is free:
// rename(2) would replace an empty folder there, renameat2 with
// RENAME_NOREPLACE never does (84, S5). A file system that cannot is
// refused, not raced.
func renameNew(from, to string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}
