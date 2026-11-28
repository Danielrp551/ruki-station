// Package proc finds the processes working inside a folder.
//
// On Windows a process whose current directory is inside a folder holds a
// handle that stops the folder from being renamed, and the rename fails with
// a bare "Access is denied" that names nobody. Finding them first lets a move
// say who to close.
package proc

import (
	"errors"
	"path/filepath"
	"strings"
)

// ErrUnsupported means this system offers no way to read another process's
// current directory.
var ErrUnsupported = errors.New("proc: reading another process's working directory is not supported on this system")

// Process is one process working inside the folder asked about.
type Process struct {
	PID, PPID int
	Name      string
	Cwd       string
}

// WorkingIn returns the processes of this user whose current directory is
// dir or inside it. Processes it cannot read, those of other users or
// protected ones, are skipped: they cannot be told, and a later rename that
// they block still fails safely.
func WorkingIn(dir string) ([]Process, error) {
	all, err := list()
	if err != nil {
		return nil, err
	}
	var out []Process
	for _, p := range all {
		if inside(p.Cwd, dir) {
			out = append(out, p)
		}
	}
	return out, nil
}

// inside reports whether path is dir or below it, ignoring case and a
// trailing separator, as Windows does.
func inside(path, dir string) bool {
	if path == "" {
		return false
	}
	p := strings.ToLower(filepath.Clean(path))
	d := strings.ToLower(filepath.Clean(dir))
	return p == d || strings.HasPrefix(p, strings.TrimSuffix(d, string(filepath.Separator))+string(filepath.Separator))
}
