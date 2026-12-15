//go:build !windows

package station

import "os/exec"

func quietly(*exec.Cmd) {}
