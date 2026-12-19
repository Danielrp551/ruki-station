//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// start becomes the command of a, with its keys in its environment. It returns
// only when it could not.
func start(a asked) (int, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 0, fmt.Errorf("the home folder: %w", err)
	}
	keys, err := envFor(a, home)
	if err != nil {
		return 0, err
	}
	path, err := exec.LookPath(a.command[0])
	if err != nil {
		return 0, fmt.Errorf("%s is not found: %w", a.command[0], errors.Unwrap(err))
	}
	err = syscall.Exec(path, a.command, withKeys(os.Environ(), keys)) //nolint:gosec // G204: the command that the keys are for
	return 0, fmt.Errorf("starting %s: %w", path, err)
}

// withKeys is environ with keys in the place of what had their names: of two
// with one name, which one a program reads is its own.
func withKeys(environ, keys []string) []string {
	out := make([]string, 0, len(environ)+len(keys))
	for _, e := range environ {
		name, _, _ := strings.Cut(e, "=")
		given := false
		for _, k := range keys {
			given = given || strings.HasPrefix(k, name+"=")
		}
		if !given {
			out = append(out, e)
		}
	}
	return append(out, keys...)
}
