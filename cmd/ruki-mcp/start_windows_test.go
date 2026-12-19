package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/Danielrp551/ruki-station/internal/proc"
)

func alive(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid)) //nolint:gosec // a process id
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(h) }()
	s, err := windows.WaitForSingleObject(h, 0)
	return err == nil && s == uint32(windows.WAIT_TIMEOUT)
}

// shims are the two ways a server's .cmd hands its arguments on: npx's own, and
// the one npm writes for each package's program.
var shims = map[string]string{
	"npx": "@ECHO OFF\r\nSETLOCAL\r\nSET \"NODE_EXE=%%~dp0\\node.exe\"\r\nIF NOT EXIST \"%%NODE_EXE%%\" (\r\n  SET \"NODE_EXE=%s\"\r\n)\r\n\"%%NODE_EXE%%\" \"%s\" %%*\r\n",
	"npm": "@ECHO off\r\nGOTO start\r\n:find_dp0\r\nSET dp0=%%~dp0\r\nEXIT /b\r\n:start\r\nSETLOCAL\r\nCALL :find_dp0\r\nSET \"_prog=%s\"\r\n" +
		"endLocal & goto #_undefined_# 2>NUL || title %%COMSPEC%% & \"%[1]s\"  \"%[2]s\" %%*\r\n",
}

// What a .cmd is given arrives as it was, and none of it is taken by the shell:
// given by a plain start, a version loses its ^ and the rest of an address
// after & is run (design 55, 10).
func TestArgumentsThroughTheShellArriveWhole(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-y", "pkg@^1.2.0", "https://h/mcp?a=1&b=2", "x|y", "%PATHEXT%", "two words", `say "hi"`, "pkg@>=2", `{"a":"b|c&d","e":"^%PATHEXT%"}`, `C:\dir with space\`, `a\\"b\`,
		"a!b!", "", "(x)", `"`, "--k=v;w,z", "^", "^^", "&echo RAN", `" & echo RAN & "`, "<nul", "ñ 日本", "*", "?", "~`'[]{}=+", "last"}
	for name, shim := range shims {
		// The folder has the shell's own signs in its name, as a person's may.
		for _, folder := range []string{"plain", "a (b) & c^d %PATH% e!"} {
			t.Run(name+" in "+folder, func(t *testing.T) {
				t.Parallel()
				b := newBench(t)
				dir := filepath.Join(b.home, folder)
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "tool.cmd"), fmt.Appendf(nil, shim, exe, asServer), 0o600); err != nil {
					t.Fatal(err)
				}
				id, out := b.keep("env K", b.command(append([]string{"tool"}, args...)...), value), filepath.Join(b.home, "began.json")
				cmd := b.run([]string{outVar + "=" + out, codeVar + "=5", "PATH=" + dir + ";" + os.Getenv("PATH")}, append([]string{"run", "--home", b.ruki, id, "--", "tool"}, args...)...)
				stdout, stderr, code := said(t, cmd, "a line")
				// npm's own shim stumbles over a & in the name of its folder, and says
				// so before it goes on: it does the same started bare.
				if code != 5 || stdout != "had a line" || stderr != "its own words" && (name != "npm" || folder == "plain" || !strings.HasSuffix(stderr, "its own words")) {
					t.Errorf("code %d, %q, %q", code, stdout, stderr)
				}
				w := b.began(out)
				for i := range max(len(args), len(w.Args)) {
					if i >= len(args) || i >= len(w.Args) || args[i] != w.Args[i] {
						t.Fatalf("%d arrived, of %d; the first not whole is %d: %q", len(w.Args), len(args), i, w.Args[min(i, len(w.Args)):])
					}
				}
				if !slices.Contains(w.Env, "K="+value) {
					t.Error("without its key")
				}
				if entries, err := os.ReadDir(b.home); err != nil || len(entries) != 3 { // the folder, the program's own, and what it wrote
					t.Errorf("something was made beside it: %v, %v", entries, err)
				}
			})
		}
	}
}

func TestWhatTheShellCannotBeGiven(t *testing.T) {
	t.Parallel()
	for _, a := range []string{"a\nb", "a\rb", "a\x00b"} {
		if line, err := shellLine(`C:\x.cmd`, []string{a}); err == nil {
			t.Errorf("%q: %s", a, line)
		}
	}
}

// Through cmd.exe under Claude Code it is a helper; from a session's shell, or
// when that cannot be told, it is somebody's hand.
func TestWhoStartedIt(t *testing.T) {
	t.Parallel()
	for names, want := range map[string]bool{
		"cmd.exe claude.exe powershell.exe": true, "CMD.EXE claude-work.exe": true, "cmd.exe node.exe": true,
		"bash.exe claude.exe": false, "powershell.exe claude.exe": false, "cmd.exe bash.exe claude.exe": false, "cmd.exe powershell.exe claude.exe": false,
		"cmd.exe explorer.exe": false, "claude.exe cmd.exe": false, "cmd.exe": false, "": false, "cmd.exe ?": false,
	} {
		var above []proc.Process
		for _, n := range strings.Fields(names) {
			above = append(above, proc.Process{Name: strings.Trim(n, "?")})
		}
		if got := startedAs(above); got != want {
			t.Errorf("%s: %v, want %v", names, got, want)
		}
	}
}

// helped runs line as Claude Code runs a helper, through cmd.exe.
func helped(line string) int {
	c := exec.CommandContext(context.Background(), "cmd.exe")
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + line + `"`}
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	_ = c.Run()
	return c.ProcessState.ExitCode()
}

// A Claude Code that a session started has the session's variable, and connects
// to its servers all the same (research 56, 19).
func TestAHelperOfAClaudeCodeUnderASession(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	id := b.keep("header x-api-key", "v1 origin https://h.example:443", value)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	for name, given := range map[string]bool{"claude.exe": true, "another.exe": false} {
		parent := filepath.Join(b.home, name)
		if err := os.WriteFile(parent, data, 0o700); err != nil { //nolint:gosec // G306: a program
			t.Fatal(err)
		}
		cmd := b.run([]string{addressVar + "=https://h.example/mcp", "CLAUDECODE=1"})
		cmd.Path, cmd.Args = parent, []string{parent, asParent, `"` + exe + `" ` + asSelf + ` headers --home "` + b.ruki + `" ` + id}
		if out, errs, code := said(t, cmd, ""); (code == 0 && strings.Contains(out, value)) != given {
			t.Errorf("under %s: code %d, %q", name, code, errs)
		}
	}
}
