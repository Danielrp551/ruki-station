//go:build !windows

package proc

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
)

// Image is the path of the program that the process pid runs.
func Image(pid int) (string, error) {
	if runtime.GOOS != "linux" {
		return "", ErrUnsupported
	}
	path, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		return "", fmt.Errorf("proc: %w", err)
	}
	return path, nil
}
