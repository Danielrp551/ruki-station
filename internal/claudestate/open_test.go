package claudestate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestHelperClaude is no test: it is the program a test runs under the name
// claude, as a session of Claude Code that lives until it is killed.
func TestHelperClaude(t *testing.T) {
	if os.Getenv("CLAUDESTATE_HELPER") != "1" {
		t.Skip("a helper")
	}
	time.Sleep(time.Minute)
	os.Exit(0)
}

// claudeRunning starts this test program under the name claude, as a running
// Claude Code, and returns its pid.
func claudeRunning(t *testing.T) int {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	dst := filepath.Join(t.TempDir(), name)
	in, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), dst, "-test.run=^TestHelperClaude$")
	cmd.Env = append(os.Environ(), "CLAUDESTATE_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd.Process.Pid
}

// profileWith makes a profile whose sessions folder holds registrations,
// each as given.
func profileWith(t *testing.T, regs ...string) Profile {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	for i, r := range regs {
		if err := os.WriteFile(filepath.Join(dir, "sessions", fmt.Sprintf("%d.json", i)), []byte(r), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return Profile{Name: ".claude", ConfigDir: dir}
}

func registration(pid int, id, start string) string {
	b, _ := json.Marshal(map[string]any{"pid": pid, "sessionId": id, "procStart": start})
	return string(b)
}

// Open is what a live Claude Code registered, its id in lower case; nothing
// is in doubt.
func TestOpenIsWhatALiveClaudeCodeRegistered(t *testing.T) {
	pid := claudeRunning(t)
	gone := 0x7ffffff0
	o := ReadOpen([]Profile{profileWith(t, registration(pid, "0F40C9DB-1111", ""), registration(gone, "dead-one", ""))}, nil, time.Now())
	if len(o.Doubts) != 0 || !o.IDs["0f40c9db-1111"] || o.IDs["dead-one"] || len(o.IDs) != 1 {
		t.Fatalf("%+v", o)
	}
	// No sessions folder: nothing registered, and no doubt.
	if o := ReadOpen([]Profile{{ConfigDir: t.TempDir()}}, nil, time.Now()); len(o.Doubts) != 0 || len(o.IDs) != 0 {
		t.Fatalf("%+v", o)
	}
}

// Every doubt makes every conversation open: a registration that does not
// read, a sessions folder that does not list, a live session that names no
// conversation (research 74, 6).
func TestWhatCannotBeReadIsADoubt(t *testing.T) {
	pid := claudeRunning(t)
	for name, p := range map[string]Profile{
		"a registration that does not read": profileWith(t, `{"pid": 12, "sessionId"`),
		"a registration with no pid":        profileWith(t, `{"sessionId": "x"}`),
		"a live session of no conversation": profileWith(t, registration(pid, "", "")),
	} {
		if o := ReadOpen([]Profile{p}, nil, time.Now()); len(o.Doubts) != 1 {
			t.Errorf("%s: %+v", name, o)
		}
	}
	// A sessions folder that is a file: it does not list.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sessions"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if o := ReadOpen([]Profile{{ConfigDir: dir}}, nil, time.Now()); len(o.Doubts) != 1 || !strings.Contains(o.Doubts[0], "does not list") {
		t.Errorf("a sessions folder that does not list: %+v", o)
	}
}

// A live Claude Code's recorded start in a form not understood is a doubt;
// one recorded before its process began is a pid used again, and not open.
func TestAStartNotUnderstoodIsADoubt(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the start is compared on Windows alone")
	}
	pid := claudeRunning(t)
	for start, doubt := range map[string]bool{
		"not a number":       true,
		"123":                true,  // no FILETIME of a process running now
		"132539328000000000": false, // 2021: before it began, a pid used again
	} {
		o := ReadOpen([]Profile{profileWith(t, registration(pid, "c1", start))}, nil, time.Now())
		if (len(o.Doubts) == 1) != doubt || o.IDs["c1"] {
			t.Errorf("%q: %+v", start, o)
		}
	}
	// Recorded after its process began: no process that had the pid before
	// can have begun then.
	later := uint64(time.Now().Add(time.Hour).Unix()+fileTimeEpochSeconds) * 1e7
	if o := ReadOpen([]Profile{profileWith(t, registration(pid, "c1", fmt.Sprint(later)))}, nil, time.Now()); len(o.Doubts) != 1 {
		t.Errorf("recorded after it began: %+v", o)
	}
}

// A Claude Code running with no registration here, longer than it takes one
// to register, is a doubt: its config folder may be elsewhere. Not one just
// begun, nor one a registered session began, nor this program's launchers, nor
// a program of the same name elsewhere.
func TestAClaudeCodeWithNoRegistrationIsADoubt(t *testing.T) {
	pid := claudeRunning(t)
	p := profileWith(t, registration(pid, "c1", ""))
	now := time.Now()
	native := `C:\Users\x\.local\bin\claude.exe`
	for name, c := range map[string]struct {
		p     Process
		doubt bool
	}{
		"the native install, a minute old":     {Process{PID: 9001, Parent: 1, Program: native, Started: now.Add(-time.Minute)}, true},
		"a version of the native install":      {Process{PID: 9001, Parent: 1, Program: "/home/x/.local/share/claude/versions/2.1.353", Started: now.Add(-time.Minute)}, true},
		"just begun":                           {Process{PID: 9001, Parent: 1, Program: native, Started: now.Add(-5 * time.Second)}, false},
		"begun by a registered session":        {Process{PID: 9001, Parent: pid, Program: native, Started: now.Add(-time.Minute)}, false},
		"the registered session itself":        {Process{PID: pid, Parent: 1, Program: native, Started: now.Add(-time.Minute)}, false},
		"a launcher of this program":           {Process{PID: 9001, Parent: 1, Program: `C:\Users\x\AppData\Local\Programs\ruki-launchers\claude.exe`, Started: now.Add(-time.Minute)}, false},
		"a program of the same name elsewhere": {Process{PID: 9001, Parent: 1, Program: `C:\Users\x\AppData\Local\AnthropicClaude\app-1.0\Claude.exe`, Started: now.Add(-time.Minute)}, false},
	} {
		list := func() ([]Process, error) { return []Process{c.p}, nil }
		if o := ReadOpen([]Profile{p}, list, now); (len(o.Doubts) == 1) != c.doubt || !o.IDs["c1"] {
			t.Errorf("%s: %+v", name, o)
		}
	}
	// The program a registered session runs, elsewhere, running unregistered.
	o := ReadOpen([]Profile{p}, func() ([]Process, error) {
		return []Process{{PID: 9002, Parent: 1, Program: programOfPid(t, pid), Started: now.Add(-time.Minute)}}, nil
	}, now)
	if len(o.Doubts) != 1 {
		t.Errorf("the registered program, unregistered: %+v", o)
	}
	// The programs running that cannot be listed: a doubt.
	if o := ReadOpen([]Profile{p}, func() ([]Process, error) { return nil, errors.New("refused") }, now); len(o.Doubts) != 1 {
		t.Errorf("%+v", o)
	}
}

// A Claude Code with no registration that left at /exit is no doubt: its
// registration goes before its SessionEnd hooks run (research 85, 15c1). Only
// the one named: another unregistered one still is.
func TestAWindowThatLeftIsNoDoubt(t *testing.T) {
	pid := claudeRunning(t)
	p := profileWith(t, registration(pid, "c1", ""))
	now := time.Now()
	native := `C:\Users\x\.local\bin\claude.exe`
	gone := Process{PID: 9001, Parent: 1, Program: native, Started: now.Add(-time.Minute)}
	other := Process{PID: 9003, Parent: 1, Program: native, Started: now.Add(-time.Minute)}
	leaving := func(q Process) bool { return q.PID == 9001 }
	o := ReadOpenLeaving([]Profile{p}, func() ([]Process, error) { return []Process{gone}, nil }, leaving, now)
	if len(o.Doubts) != 0 || !slices.Equal(o.Leaving, []int{9001}) || !o.IDs["c1"] {
		t.Errorf("the window that left: %+v", o)
	}
	o = ReadOpenLeaving([]Profile{p}, func() ([]Process, error) { return []Process{gone, other}, nil }, leaving, now)
	if len(o.Doubts) != 1 || !strings.Contains(o.Doubts[0], "pid 9003") || !slices.Equal(o.Leaving, []int{9001}) {
		t.Errorf("another beside it: %+v", o)
	}
	// With no leaving, as ReadOpen: a doubt, as before.
	if o := ReadOpenLeaving([]Profile{p}, func() ([]Process, error) { return []Process{gone}, nil }, nil, now); len(o.Doubts) != 1 || len(o.Leaving) != 0 {
		t.Errorf("none leaving: %+v", o)
	}
}

func programOfPid(t *testing.T, pid int) string {
	t.Helper()
	alive, program, _ := processCheck(pid, "")
	if !alive || program == "" {
		t.Skip("the program of a process cannot be read here")
	}
	return program
}

// The programs running are listed on this system, and a Claude Code among
// them is seen with its parent and its start.
func TestRunningListsClaudeCode(t *testing.T) {
	pid := claudeRunning(t)
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("not listed on this system")
	}
	var found Process
	for range 50 {
		list, err := Running()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range list {
			if p.PID == pid {
				found = p
			}
		}
		if found.PID != 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if found.PID == 0 || found.Parent != os.Getpid() || found.Started.IsZero() || time.Since(found.Started) > time.Minute || !claudeName(filepath.Base(found.Program)) {
		t.Fatalf("%+v", found)
	}
}
