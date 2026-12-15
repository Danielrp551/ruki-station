package station

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// quietly keeps a program from opening a window: the scheduled cycle has none.
func quietly(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
