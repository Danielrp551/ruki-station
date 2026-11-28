package proc

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A test binary started with this variable set only sleeps, so the test has a
// child process whose working directory it chooses.
const sleepEnv = "RUKI_PROC_TEST_SLEEP"

func TestMain(m *testing.M) {
	if os.Getenv(sleepEnv) != "" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestWorkingInFindsAProcessWhoseDirectoryIsInside(t *testing.T) {
	root := t.TempDir()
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
