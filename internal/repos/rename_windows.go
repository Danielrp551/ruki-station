package repos

import (
	"errors"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// renamePatience bounds how long a rename held off by another program is
// tried again.
const renamePatience = 10 * time.Second

// renameNew gives the folder from the name to, on the same volume, only if
// to is free: MoveFileEx without MOVEFILE_REPLACE_EXISTING refuses a name
// that is taken, by a file or a folder. A program that has a file of the
// folder open for a moment (Defender scanning what a clone wrote, the
// indexer) holds it off: it is tried again for a while (84, S5).
func renameNew(from, to string) error {
	f, err := windows.UTF16PtrFromString(extended(from))
	if err != nil {
		return err
	}
	t, err := windows.UTF16PtrFromString(extended(to))
	if err != nil {
		return err
	}
	deadline := time.Now().Add(renamePatience)
	for {
		err = windows.MoveFileEx(f, t, windows.MOVEFILE_WRITE_THROUGH)
		if err == nil {
			return nil
		}
		passing := errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
		if !passing || time.Now().After(deadline) {
			if errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_FILE_EXISTS) {
				err = os.ErrExist
			}
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// extended returns a long absolute path in the \\?\ form, which MoveFileEx
// needs past MAX_PATH, as internal/atomicfile does.
func extended(path string) string {
	switch {
	case len(path) < 248, strings.HasPrefix(path, `\\?\`), strings.HasPrefix(path, `\\.\`):
		return path
	case strings.HasPrefix(path, `\\`):
		return `\\?\UNC\` + path[2:]
	}
	return `\\?\` + path
}

// syncFolder has nothing to do: MOVEFILE_WRITE_THROUGH waited for the name,
// and Windows cannot flush a folder.
func syncFolder(string) error { return nil }
