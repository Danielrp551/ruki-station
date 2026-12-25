package repos

import (
	"os"

	"golang.org/x/sys/unix"
)

// renameNew gives the folder from the name to only if to is free:
// rename(2) would replace an empty folder there, renamex_np with
// RENAME_EXCL never does (84, S5). A file system that cannot is refused,
// not raced.
func renameNew(from, to string) error {
	if err := unix.RenamexNp(from, to, unix.RENAME_EXCL); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}
