package proc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A test binary started with this variable set only sleeps, so the test has a
// child process whose working directory it chooses.
const sleepEnv = "RUKI_PROC_TEST_SLEEP"

// A test binary started with this variable set prints the pids of its own
// ancestors, one per line, and exits.
const ancestorsEnv = "RUKI_PROC_TEST_ANCESTORS"

func TestMain(m *testing.M) {
	if os.Getenv(sleepEnv) != "" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if os.Getenv(ancestorsEnv) != "" {
		as, err := Ancestors()
		if err != nil {
			fmt.Println("error:", err)
			os.Exit(1)
		}
		for _, a := range as {
			fmt.Println(a.PID)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// The process that started this one, the shell behind it and so on are its
// ancestors. A move run from a terminal inside the folder is blocked by that
// terminal, and saying so is the only useful message.
func TestAncestorsIncludeTheProcessThatStartedIt(t *testing.T) {
	if _, err := Ancestors(); errors.Is(err, ErrUnsupported) {
		t.Skip("this system cannot list process ancestry")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), self)
	cmd.Env = append(os.Environ(), ancestorsEnv+"=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("child: %v: %s", err, out)
	}
	lines := strings.Fields(string(out))
	if len(lines) == 0 || lines[0] != strconv.Itoa(os.Getpid()) {
		t.Fatalf("the child's ancestors are %v; want them to start with this process, %d", lines, os.Getpid())
	}
	mine, err := Ancestors()
	if err != nil {
		t.Fatal(err)
	}
	for i, a := range mine {
		if i+1 >= len(lines) || lines[i+1] != strconv.Itoa(a.PID) {
			t.Errorf("the child's ancestry %v does not continue with this process's own %d at %d", lines, a.PID, i+1)
			break
		}
	}
}

func TestWorkingInFindsAProcessWhoseDirectoryIsInside(t *testing.T) {
	// In the form the system reports a process's directory, as migrate gives
	// it: the temporary folder may be reached through a link, as on macOS.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(root, "deep", "er")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), self)
	cmd.Dir = inner
	cmd.Env = append(os.Environ(), sleepEnv+"=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	var found []Process
	deadline := time.Now().Add(10 * time.Second)
	for {
		found, err = WorkingIn(root)
		if errors.Is(err, ErrUnsupported) {
			t.Skip("this system cannot tell a process's working directory")
		}
		if err != nil {
			t.Fatalf("WorkingIn: %v", err)
		}
		if has(found, cmd.Process.Pid) || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !has(found, cmd.Process.Pid) {
		t.Fatalf("WorkingIn(%s) = %+v, want pid %d working in %s", root, found, cmd.Process.Pid, inner)
	}

	// A sibling whose name starts the same way is not inside.
	others, err := WorkingIn(root + "-sibling")
	if err != nil {
		t.Fatalf("WorkingIn sibling: %v", err)
	}
	if has(others, cmd.Process.Pid) {
		t.Errorf("pid %d reported inside %s-sibling, which only shares a prefix", cmd.Process.Pid, root)
	}
}

func has(ps []Process, pid int) bool {
	for _, p := range ps {
		if p.PID == pid {
			return true
		}
	}
	return false
}
