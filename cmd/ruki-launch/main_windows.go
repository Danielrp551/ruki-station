// Command ruki-launch starts Claude Code with one profile. It is copied once
// per profile as <launcher>.exe, beside a <launcher>.launch that names the
// real program and the profile's folder (design 33, step 14d).
//
// It passes its own command line on as it came, keeps the console's Ctrl-C
// and Ctrl-Break for the program, waits for it and exits with its code.
// With RUKI_LAUNCH_EXPLAIN=1 it says what it would do and starts nothing.
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/Danielrp551/ruki-station/internal/launch"
)

var version = "dev"

func main() {
	os.Exit(run(os.Stdout, os.Stderr))
}

func run(stdout, stderr io.Writer) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "ruki-launch: cannot tell its own path: %v\n", err)
		return launch.RefusedCode
	}
	file := launch.FileFor(exe)
	who := strings.TrimSuffix(filepath.Base(file), launch.Ext)
	refuse := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "ruki-launch (%s): %s\n", who, fmt.Sprintf(format, a...))
		return launch.RefusedCode
	}
	f, err := launch.Read(file)
	if err != nil {
		return refuse("%v", err)
	}
	environ := os.Environ()
	if launch.StartedByLauncher(environ, os.Getppid()) {
		return refuse("started by another launcher; a launcher starts the real program, never a launcher")
	}
	if d := launch.Depth(environ); d >= launch.MaxDepth {
		return refuse("started through %d launchers already: launchers are starting each other through another program", d)
	}
	if err := launch.Check(f, exe); err != nil {
		return refuse("%s: %v", file, err)
	}
	raw := windows.UTF16PtrToString(windows.GetCommandLine())
	line, err := launch.CommandLine(f.Program, raw, exe)
	if err != nil {
		return refuse("%v", err)
	}
	env := launch.Env(environ, f, os.Getpid())
	if cwd, err := os.Getwd(); err == nil {
		if home, err := os.UserHomeDir(); err == nil && launch.InHome(cwd, home) {
			fmt.Fprintf(stderr, "ruki-launch (%s): starting in the home folder, which Claude Code takes as a project\n", who)
		}
	}
	if v, _ := launch.Lookup(environ, launch.ExplainVar); v == "1" {
		explain(stdout, file, f, environ, line)
		return launch.ExplainCode
	}

	// The console gives Ctrl-C and Ctrl-Break to every process on it: the
	// program decides what they mean, and the launcher waits for it. A
	// handler is needed: without one, or with signal.Ignore, Windows ends the
	// launcher at once and the shell and Claude Code share the console
	// (design 34, finding 2). A handler routine is not inherited.
	interrupts := make(chan os.Signal, 8)
	signal.Notify(interrupts, os.Interrupt)
	go func() {
		for range interrupts { //nolint:revive // the signals are taken, nothing more.
		}
	}()

	cmd := &exec.Cmd{
		Path:        f.Program,
		Args:        []string{f.Program},
		Env:         env,
		Stdin:       os.Stdin,
		Stdout:      os.Stdout,
		Stderr:      os.Stderr,
		SysProcAttr: &syscall.SysProcAttr{CmdLine: line},
	}
	if err := cmd.Start(); err != nil {
		return refuse("starting %s: %v", f.Program, err)
	}
	_ = cmd.Wait() // an exit code other than 0 is the program's to say, not an error here.
	return cmd.ProcessState.ExitCode()
}

// explain says what the launcher would do, starting nothing.
func explain(w io.Writer, file string, f launch.File, environ []string, line string) {
	fmt.Fprintf(w, "ruki-launch %s explains, starting nothing (%s=1):\n", version, launch.ExplainVar)
	fmt.Fprintf(w, "  launcher's file: %s\n", file)
	fmt.Fprintf(w, "  program:         %s\n", f.Program)
	switch _, inSession := launch.Lookup(environ, launch.SessionVar); {
	case !f.IsDefault():
		fmt.Fprintf(w, "  profile:         %s=%s\n", launch.ConfigVar, f.ConfigDir)
	case inSession:
		if v, ok := launch.Lookup(environ, launch.ConfigVar); ok {
			fmt.Fprintf(w, "  profile:         %s kept as inherited, inside a Claude Code session: %s\n", launch.ConfigVar, v)
		} else {
			fmt.Fprintf(w, "  profile:         the default (%s unset)\n", launch.ConfigVar)
		}
	default:
		fmt.Fprintf(w, "  profile:         the default (%s removed)\n", launch.ConfigVar)
	}
	if len(f.Unset) > 0 {
		fmt.Fprintf(w, "  removed:         %s\n", strings.Join(f.Unset, ", "))
	}
	fmt.Fprintf(w, "  command line:    %s\n", line)
}
