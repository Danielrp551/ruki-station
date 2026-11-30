package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/proc"
)

// A test binary started with this variable set only sleeps, so a test can
// have a process working in a folder of its choosing.
const sleepEnv = "RUKI_MIGRATE_TEST_SLEEP"

// A test binary started with launchEnv stands in for a terminal: it starts
// itself again with planEnv, from a folder outside the move, and passes on
// what that one prints. The one started with planEnv builds the plan the
// variable holds and prints each busy process as "<pid> <launcher>", then
// the plan's refusal.
const (
	launchEnv = "RUKI_MIGRATE_TEST_LAUNCH"
	planEnv   = "RUKI_MIGRATE_TEST_PLAN"
)

func TestMain(m *testing.M) {
	if os.Getenv(sleepEnv) != "" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if v := os.Getenv(launchEnv); v != "" {
		os.Exit(launchPlan(v))
	}
	if v := os.Getenv(planEnv); v != "" {
		os.Exit(printPlan(v))
	}
	os.Exit(m.Run())
}

func launchPlan(opts string) int {
	self, err := os.Executable()
	if err != nil {
		return 1
	}
	cmd := exec.CommandContext(context.Background(), self)
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), launchEnv+"=", planEnv+"="+opts)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if cmd.Run() != nil {
		return 1
	}
	return 0
}

func printPlan(opts string) int {
	var o Options
	if err := json.Unmarshal([]byte(opts), &o); err != nil {
		fmt.Println("error:", err)
		return 1
	}
	p, err := Build(o)
	if err != nil {
		fmt.Println("error:", err)
		return 1
	}
	for _, b := range p.Busy {
		fmt.Println(b.PID, b.Launcher)
	}
	fmt.Println("ready:", p.Ready())
	return 0
}

// Twice in the first real migrations the process in the way was the terminal
// the move was started from, and in PowerShell cd had not moved it out. The
// refusal says so, instead of naming a pid the owner has to look up.
func TestTheTerminalTheMoveRunsFromIsNamedAsSuch(t *testing.T) {
	if _, err := proc.Ancestors(); errors.Is(err, proc.ErrUnsupported) {
		t.Skip("this system cannot list process ancestry")
	}
	f := newApplyFixture(t)
	opts, err := json.Marshal(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	terminal := exec.CommandContext(t.Context(), self)
	terminal.Dir = filepath.Join(f.from, "pipelines")
	terminal.Env = append(os.Environ(), launchEnv+"="+string(opts))
	out, err := terminal.Output()
	if err != nil {
		t.Fatalf("terminal: %v: %s", err, out)
	}
	if want := fmt.Sprintf("%d true", terminal.Process.Pid); !strings.Contains(string(out), want) {
		t.Errorf("plan output:\n%s\nwant the terminal, pid %d, marked as the launcher", out, terminal.Process.Pid)
	}
	if !strings.Contains(string(out), "the terminal ruki-station runs in") {
		t.Errorf("refusal:\n%s\nwant it to say the process is the terminal ruki-station runs in", out)
	}
}

// A shell or an editor sitting in the folder stops Windows from renaming it,
// and the rename only says "Access is denied". The plan names the process
// first, and apply refuses before touching anything.
func TestAProcessWorkingInsideIsNamedAndBlocksTheMove(t *testing.T) {
	if _, err := proc.WorkingIn(tempDir(t)); errors.Is(err, proc.ErrUnsupported) {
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
	_, err = Apply(ApplyOptions{Options: Options{Home: f.home, From: f.from, To: f.to}, StateDir: tempDir(t)})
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
	if _, err := proc.WorkingIn(tempDir(t)); errors.Is(err, proc.ErrUnsupported) {
		t.Skip("this system cannot tell a process's working directory")
	}
	f := newApplyFixture(t)
	res, err := Apply(ApplyOptions{Options: Options{Home: f.home, From: f.from, To: f.to}, StateDir: tempDir(t)})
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

// startClaude starts a process that passes for a Claude Code session: this
// test binary, copied under the name Claude Code's own binary has, sleeping
// in dir. It returns the pid and, where the system reports it, the creation
// time a registration records. A registration naming the test binary itself
// is what another program, such as a peer tool's ghost peer, leaves.
func startClaude(t *testing.T, dir string) (pid int, created uint64) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin := filepath.Join(tempDir(t), name)
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, b, 0o700); err != nil { //nolint:gosec // G306: the test runs it
		t.Fatal(err)
	}
	// Linux refuses to run a file that is open for writing, and another
	// parallel test that forks in the moment after the write can hold the
	// descriptor of the file just written (go.dev/issue/22315): "text file
	// busy". The gate met it once on Linux. The descriptor closes as soon as
	// that child execs, so starting is tried again, as Go's own script tests
	// do.
	var cmd *exec.Cmd
	for attempt := 0; ; attempt++ {
		cmd = exec.CommandContext(t.Context(), bin)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), sleepEnv+"=1")
		err := cmd.Start()
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.ETXTBSY) || attempt == 20 {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	pid = cmd.Process.Pid
	if snap, err := proc.Take(); err == nil {
		for _, p := range snap {
			if p.PID == pid {
				created = p.Created
			}
		}
	}
	return pid, created
}

// register writes a Claude Code session registration for pid into the default
// profile of home, recording its start when known, as Claude Code does on
// Windows.
func register(t *testing.T, home string, pid int, created uint64, name, cwd string) {
	t.Helper()
	start := ""
	if created != 0 {
		start = fmt.Sprintf(`,"procStart":"%d"`, created)
	}
	reg := fmt.Sprintf(`{"pid":%d,"sessionId":"s-%d","cwd":%q,"name":%q%s}`, pid, pid, cwd, name, start)
	write(t, filepath.Join(home, ".claude", "sessions", fmt.Sprintf("%d.json", pid)), reg)
}

// a peer tool's ghost peers register in Claude Code's sessions folder with every
// field a session has, so that sessions see them. Found holding up the
// removal of a bridge on a real machine. The program behind the pid is not
// Claude Code, so the registration is not a session: it neither stops a move
// nor keeps a bridge in place.
func TestARegistrationByAnotherProgramIsNotASession(t *testing.T) {
	switch runtime.GOOS {
	case "windows", "linux", "darwin":
	default:
		t.Skip("this system cannot tell which program another process runs")
	}
	t.Parallel()
	f := newApplyFixture(t)
	// This test binary is the other program; its start is left out, which
	// would make a real session count as one from before any bridge.
	register(t, f.home, os.Getpid(), 0, "ws-home", f.from)

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(p.Live) != 0 {
		t.Errorf("Live = %+v, want no session: the registration is another program's", p.Live)
	}
	if _, err := Apply(bridgeOpts(t, f)); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if err := Unbridge(f.home, f.from, f.to, false); err != nil {
		t.Fatalf("Unbridge held up by another program's registration: %v", err)
	}
}

func busy(p *Plan, pid int) bool {
	for _, b := range p.Busy {
		if b.PID == pid {
			return true
		}
	}
	return false
}
