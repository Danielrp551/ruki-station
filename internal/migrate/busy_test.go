package migrate

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/proc"
)

// A test binary started with this variable set only sleeps, so a test can
// have a process working in a folder of its choosing.
const sleepEnv = "RUKI_MIGRATE_TEST_SLEEP"

func TestMain(m *testing.M) {
	if os.Getenv(sleepEnv) != "" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A shell or an editor sitting in the folder stops Windows from renaming it,
// and the rename only says "Access is denied". The plan names the process
// first, and apply refuses before touching anything.
func TestAProcessWorkingInsideIsNamedAndBlocksTheMove(t *testing.T) {
	if _, err := proc.WorkingIn(t.TempDir()); errors.Is(err, proc.ErrUnsupported) {
		t.Skip("this system cannot tell a process's working directory")
	}
	f := newApplyFixture(t)
	dir := filepath.Join(f.from, "pipelines")
	pid := startSleeper(t, dir)

	var p *Plan
	var err error
	deadline := time.Now().Add(10 * time.Second)
	for {
		p, err = Build(Options{Home: f.home, From: f.from, To: f.to})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if busy(p, pid) || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !busy(p, pid) {
		t.Fatalf("Busy = %+v, want pid %d working in %s", p.Busy, pid, dir)
	}
	if err := p.Ready(); err == nil || !strings.Contains(err.Error(), "working inside") {
		t.Errorf("Ready() = %v, want a refusal naming the processes working inside", err)
	}

	before := snapshot(t, filepath.Dir(f.from))
	_, err = Apply(ApplyOptions{Options: Options{Home: f.home, From: f.from, To: f.to}, StateDir: t.TempDir()})
	if err == nil {
		t.Fatal("Apply moved a folder a process is working in")
	}
	if after := snapshot(t, filepath.Dir(f.from)); len(after) != len(before) {
		t.Errorf("Apply changed the tree before refusing: %d entries before, %d after", len(before), len(after))
	}
}

// Undo checks for the same before reversing anything: a process in the moved
// folder would otherwise stop it from moving back after the files had been
// restored, leaving the two halves of the migration apart.
func TestUndoRefusesWhileAProcessWorksInTheMovedFolder(t *testing.T) {
	if _, err := proc.WorkingIn(t.TempDir()); errors.Is(err, proc.ErrUnsupported) {
		t.Skip("this system cannot tell a process's working directory")
	}
	f := newApplyFixture(t)
	res, err := Apply(ApplyOptions{Options: Options{Home: f.home, From: f.from, To: f.to}, StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	startSleeper(t, filepath.Join(f.to, "pipelines"))
	before := snapshot(t, filepath.Dir(f.home))

	// A child gets its working directory when it is created, so it is there
	// before Start returns.
	_, err = Undo(f.home, res.Journal)
	if err == nil {
		t.Fatal("Undo went ahead while a process worked in the moved folder")
	}
	if !strings.Contains(err.Error(), "working inside") {
		t.Errorf("Undo error = %v, want one naming the process working inside", err)
	}
	if after := snapshot(t, filepath.Dir(f.home)); !equalSnapshots(before, after) {
		t.Error("Undo changed files before refusing")
	}
}

func equalSnapshots(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func startSleeper(t *testing.T, dir string) int {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), self)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), sleepEnv+"=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd.Process.Pid
}

func busy(p *Plan, pid int) bool {
	for _, b := range p.Busy {
		if b.PID == pid {
			return true
		}
	}
	return false
}
