//go:build windows

package main

import (
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// talkTask is the scheduled task that runs the conversations group's turn
// (scripts/schedule-sync.ps1 -Group conversations).
const talkTask = "ruki-station conversations sync"

// startTalkTurn starts the conversations' scheduled turn now, and waits for
// the system to take it no longer than most: what is still running then is
// left to end by itself. One that runs already refuses a second, and the
// next minute's turn takes what is left.
func startTalkTurn(most time.Duration) error {
	// The system's own folder, as the system says it: no variable a session
	// sets names the program run.
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	program := filepath.Join(system, "schtasks.exe")
	cmd := exec.Command(program, "/Run", "/TN", talkTask) //nolint:gosec,noctx // G204, G702: Windows' own schtasks, by the system folder's path and fixed arguments; left to end by itself
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		defer func() { _ = recover() }()
		done <- cmd.Wait()
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(most):
		return nil
	}
}
