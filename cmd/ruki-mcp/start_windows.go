package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// start starts the command of a with its keys in its environment, and waits
// for it: Windows has no way for a program to become another. What it starts
// ends with this, however this ends, as it is all in one job.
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
	cmd := exec.Command(path, a.command[1:]...) //nolint:noctx // it lives as long as the server's session
	if !isProgram(path) {
		if cmd, err = throughShell(path, a.command[1:]); err != nil {
			return 0, err
		}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), keys...)
	if err := inJob(); err != nil {
		return 0, err
	}
	// The console gives Ctrl-C to every process on it: it is the server's to
	// answer, as with the launchers (design 34, finding 2).
	interrupts := make(chan os.Signal, 8)
	signal.Notify(interrupts, os.Interrupt)
	go func() {
		for range interrupts { //nolint:revive // the signals are taken, nothing more.
		}
	}()
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("starting %s: %w", path, errors.Unwrap(err))
	}
	_ = cmd.Wait() // an exit code other than 0 is the program's to say
	return cmd.ProcessState.ExitCode(), nil
}

// inJob puts this process in a job that ends with it, before it starts
// anything: what it starts is born there. The job's handle is never closed: the
// system does it when this process ends.
func inJob() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("a job for the server: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE}}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil { //nolint:gosec // G103: the system's own way to take it
		return fmt.Errorf("a job for the server: %w", err)
	}
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		return fmt.Errorf("a job for the server: %w", err)
	}
	return nil
}

// isProgram tells what Windows starts by itself from what its shell does
// (npx.cmd).
func isProgram(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".exe" || ext == ".com"
}

// throughShell is the command that has the system's shell run the file at path
// with args, each of them to arrive as it is. Nothing of them may be taken by
// the shell: an address with & in it would be cut there, and the rest run.
func throughShell(path string, args []string) (*exec.Cmd, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, fmt.Errorf("the system's folder: %w", err)
	}
	line, err := shellLine(path, args)
	if err != nil {
		return nil, err
	}
	shell := filepath.Join(system, "cmd.exe")
	return &exec.Cmd{Path: shell, Args: []string{shell}, SysProcAttr: &syscall.SysProcAttr{CmdLine: line}}, nil
}

// shellLine is a command line for cmd.exe, quoted as Claude Code quotes the same:
// each argument for the program that reads it at last, and then each of the
// shell's own signs twice, as the file takes them in (%*) and gives them on.
func shellLine(path string, args []string) (string, error) {
	parts := []string{shellSign.ReplaceAllString(path, "^$0")}
	for _, a := range args {
		if strings.ContainsAny(a, "\r\n\x00") {
			return "", errors.New("an argument has a line's end in it, which the system's shell cannot be given")
		}
		a = beforeQuote.ReplaceAllString(a, `$1$1\"`)
		a = `"` + atEnd.ReplaceAllString(a, "$1$1") + `"`
		a = shellSign.ReplaceAllString(shellSign.ReplaceAllString(a, "^$0"), "^$0")
		parts = append(parts, a)
	}
	return `cmd.exe /d /s /c "` + strings.Join(parts, " ") + `"`, nil
}

var (
	// shellSign is what cmd.exe reads as more than itself.
	shellSign = regexp.MustCompile("[()\\[\\]%!^\"`<>&|;, *?]")
	// beforeQuote are a quote and the backslashes before it, which are doubled,
	// and atEnd those at an argument's end, before the quote that closes it.
	beforeQuote = regexp.MustCompile(`(\\*)"`)
	atEnd       = regexp.MustCompile(`(\\+)$`)
)
