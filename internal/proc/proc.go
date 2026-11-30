// Package proc finds the processes working inside a folder.
//
// On Windows a process whose current directory is inside a folder holds a
// handle that stops the folder from being renamed, and the rename fails with
// a bare "Access is denied" that names nobody. Finding them first lets a move
// say who to close.
package proc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// ErrUnsupported means this system offers no way to read another process's
// current directory.
var ErrUnsupported = errors.New("proc: reading another process's working directory is not supported on this system")

// Process is one running process.
type Process struct {
	PID, PPID int
	Name      string
	// Cwd is its current directory, empty when it cannot be read.
	Cwd string
	// Created orders processes by creation, in units only comparable with
	// each other; 0 means unknown.
	Created uint64 `json:"-"`
}

// Snapshot is the processes running at one moment. Taking one reads every
// process, so a caller asking several questions takes one and asks it.
type Snapshot []Process

// Take lists the running processes.
func Take() (Snapshot, error) {
	all, err := list()
	return Snapshot(all), err
}

// Ancestors returns the processes the current one descends from, nearest
// first: the shell that started it, the terminal behind that, and so on.
func Ancestors() ([]Process, error) {
	s, err := Take()
	if err != nil {
		return nil, err
	}
	return s.Ancestors(), nil
}

// Ancestors returns the current process's ancestors in the snapshot. The
// chain stops at a parent that cannot be read or is not older than its
// child, which on Windows means its pid now belongs to another process.
func (s Snapshot) Ancestors() []Process {
	byPID := make(map[int]Process, len(s))
	for _, p := range s {
		byPID[p.PID] = p
	}
	var out []Process
	seen := map[int]bool{}
	cur, ok := byPID[os.Getpid()]
	for ok {
		parent, found := byPID[cur.PPID]
		if !found || seen[parent.PID] || parent.PID == cur.PID ||
			parent.Created == 0 || cur.Created == 0 || parent.Created > cur.Created {
			break
		}
		seen[parent.PID] = true
		out = append(out, parent)
		cur = parent
	}
	return out
}

// WorkingIn returns the processes of this user whose current directory is
// dir or inside it. dir is compared as the system reports a process's
// directory, links resolved and names long, so it must be given in that form,
// as migrate gives it. Processes it cannot read, those of other users or
// protected ones, are skipped: they cannot be told, and a later rename that
// they block still fails safely.
func WorkingIn(dir string) ([]Process, error) {
	s, err := Take()
	if err != nil {
		return nil, err
	}
	return s.WorkingIn(dir), nil
}

// WorkingIn returns the processes in the snapshot working inside dir.
func (s Snapshot) WorkingIn(dir string) []Process {
	var out []Process
	for _, p := range s {
		if inside(p.Cwd, dir) {
			out = append(out, p)
		}
	}
	return out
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
