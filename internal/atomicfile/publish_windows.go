//go:build windows

package atomicfile

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// publish gives temp the name with MoveFileEx without
// MOVEFILE_REPLACE_EXISTING, which fails when the name exists.
// MOVEFILE_WRITE_THROUGH returns only once the move is on disk.
func publish(temp, name string) error {
	from, err := windows.UTF16PtrFromString(extended(temp))
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(extended(name))
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return &os.LinkError{Op: "rename", Old: temp, New: name, Err: err}
	}
	return nil
}

// extended returns a long absolute path in the \\?\ form, which MoveFileEx
// needs past MAX_PATH unless the machine opted into long paths; os does the
// same for its own calls. Below 248 characters, the limit Windows sets on
// folders, the path is left as it is.
func extended(path string) string {
	switch {
	case len(path) < 248, strings.HasPrefix(path, `\\?\`), strings.HasPrefix(path, `\\.\`):
		return path
	case strings.HasPrefix(path, `\\`):
		return `\\?\UNC\` + path[2:]
	}
	return `\\?\` + path
}

// syncDir has nothing to do: MOVEFILE_WRITE_THROUGH already waited for the
// name to reach the disk, and Windows cannot flush a folder handle.
func syncDir(string) error { return nil }
