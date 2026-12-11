package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/Danielrp551/ruki-station/internal/launch"
	"github.com/Danielrp551/ruki-station/internal/link"
)

// The test binary plays four parts, told by the name it was copied under: a
// launcher (claude-*.exe, beside a .launch), the real program (child*.exe,
// which writes down what it was given), a harness that drives the console in
// a console of its own (harness*.exe), and the tests themselves. The name is
// read long: started by its 8.3 name a launcher sees CLAUDE~1.EXE, and taken
// for the tests it would start them again without end.
func TestMain(m *testing.M) {
	exe, err := os.Executable()
	if err == nil {
		switch base := strings.ToLower(filepath.Base(longName(exe))); {
		case strings.HasPrefix(base, "child"):
			os.Exit(child())
		case strings.HasPrefix(base, "harness"):
			os.Exit(harness())
		case strings.HasPrefix(base, "claude-"):
			os.Exit(run(os.Stdout, os.Stderr))
		}
	}
	if os.Getenv("RUKI_TEST_RECORD") != "" {
		// A copy started by a test under a name no part answers to: never run
		// the tests from inside a test.
		fmt.Fprintf(os.Stderr, "a test copy started as %s, which no part answers to\n", exe)
		os.Exit(2)
	}
	os.Exit(m.Run())
}

// record is what the child writes down.
type record struct {
	Raw       string   `json:"raw"`
	Args      []string `json:"args"`
	PPID      int      `json:"ppid"`
	Cwd       string   `json:"cwd"`
	Env       []string `json:"env"`
	Interrupt bool     `json:"interrupt"`
}

// watched are the variables the child writes down, in any case.
var watched = []string{launch.ConfigVar, "CLAUDE_CODE_PLUGIN_CACHE_DIR", launch.ParentVar, launch.DepthVar, "RUKI_TEST_KEEP"}

func child() int {
	r := record{
		Raw:  windows.UTF16PtrToString(windows.GetCommandLine()),
		Args: os.Args,
		PPID: os.Getppid(),
	}
	r.Cwd, _ = os.Getwd()
	if os.Getenv("RUKI_TEST_STDIO") == "1" {
		// What comes in goes out; and a line on the error stream.
		_, _ = io.Copy(os.Stdout, os.Stdin)
		fmt.Fprint(os.Stderr, "the child's error stream")
	}
	for _, e := range os.Environ() {
		for _, w := range watched {
			if len(e) > len(w) && strings.EqualFold(e[:len(w)+1], w+"=") {
				r.Env = append(r.Env, e)
			}
		}
	}
	out := os.Getenv("RUKI_TEST_RECORD")
	save := func() {
		data, _ := json.Marshal(r)
		_ = os.WriteFile(out, data, 0o600)
	}
	if wait := os.Getenv("RUKI_TEST_WAIT"); wait != "" {
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt)
		save()
		_ = os.WriteFile(out+".ready", nil, 0o600)
		ms, _ := strconv.Atoi(wait)
		select {
		case <-c:
			r.Interrupt = true
			save()
			time.Sleep(300 * time.Millisecond)
			return 7
		case <-time.After(time.Duration(ms) * time.Millisecond):
			return 9
		}
	}
	save()
	code, _ := strconv.ParseUint(os.Getenv("RUKI_TEST_EXIT"), 10, 32)
	return int(code)
}

var procSetConsoleCtrlHandler = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler")

// harness runs in a console of its own: it starts the launcher there, sends
// the console a control event once the child is ready, and writes down how
// the launcher ended. Its own handler keeps it alive through the event; a
// handler routine is not inherited by what it starts.
func harness() int {
	c := make(chan os.Signal, 8)
	signal.Notify(c, os.Interrupt)
	go func() {
		for range c { //nolint:revive // the harness's own events, taken.
		}
	}()
	out := os.Getenv("RUKI_TEST_OUT")
	say := func(s string) { _ = os.WriteFile(out, []byte(s), 0o600) }
	// "Ignore Ctrl-C" is inherited from the processes that started the tests
	// (a shell that starts each program in a group of its own sets it), and
	// would hide the event from the launcher and the program alike; restore
	// what a terminal gives, for this harness and what it starts.
	if r, _, err := procSetConsoleCtrlHandler.Call(0, 0); r == 0 {
		say("restoring Ctrl-C: " + err.Error())
		return 0
	}
	cmd := exec.CommandContext(context.Background(), os.Getenv("RUKI_TEST_LAUNCHER"), "--resume", "x")
	if err := cmd.Start(); err != nil {
		say("start: " + err.Error())
		return 0
	}
	ready := os.Getenv("RUKI_TEST_RECORD") + ".ready"
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			say("the child never got ready")
			return 0
		}
	}
	event := uint32(windows.CTRL_C_EVENT)
	if os.Getenv("RUKI_TEST_EVENT") == "break" {
		event = windows.CTRL_BREAK_EVENT
	}
	if err := windows.GenerateConsoleCtrlEvent(event, 0); err != nil {
		_ = cmd.Process.Kill()
		say("event: " + err.Error())
		return 0
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
		say(fmt.Sprintf("exit %d", cmd.ProcessState.ExitCode()))
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		say("the launcher was still running")
	}
	return 0
}

// layout is one test's folders: a launcher in L, the real program in R.
type layout struct {
	dir, launcher, program, profile string
}

func newLayout(t *testing.T) layout {
	t.Helper()
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	l := layout{
		dir:      dir,
		launcher: filepath.Join(dir, "L", "claude-longer.exe"),
		// The real program is the test binary with a byte more, so that it is
		// not a copy of the launcher, which a launcher refuses to start.
		program: filepath.Join(dir, "R", "child.exe"),
		profile: filepath.Join(dir, ".claude-t"),
	}
	for path, data := range map[string][]byte{l.launcher: bin, l.program: append(slices.Clone(bin), 'x')} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(l.profile, 0o755); err != nil {
		t.Fatal(err)
	}
	l.write(t, l.launcher, launch.File{Format: launch.Format, Tool: "claude", Program: l.program,
		ConfigDir: l.profile, Unset: []string{"CLAUDE_CODE_PLUGIN_CACHE_DIR"}})
	return l
}

func (l layout) write(t *testing.T, launcher string, f launch.File) {
	t.Helper()
	data, err := launch.Encode(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launch.FileFor(launcher), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// baseEnv is this process's environment without what a Claude Code session
// running the tests would add, so each test says what it wants.
func baseEnv(extra ...string) []string {
	var out []string
	for _, e := range os.Environ() {
		n, _, _ := strings.Cut(e, "=")
		if strings.EqualFold(n, launch.SessionVar) || strings.EqualFold(n, launch.ConfigVar) ||
			strings.EqualFold(n, launch.ParentVar) || strings.EqualFold(n, launch.ExplainVar) ||
			strings.HasPrefix(strings.ToUpper(n), "RUKI_TEST_") {
			continue
		}
		out = append(out, e)
	}
	return append(out, extra...)
}

type result struct {
	code           int
	stdout, stderr string
	rec            *record
}

// start starts exe with exactly the command line given, and reads what the
// child wrote down, if it ran.
func start(t *testing.T, exe, line string, env []string, dir string) result {
	t.Helper()
	rec := filepath.Join(t.TempDir(), "record.json")
	var stdout, stderr bytes.Buffer
	cmd := &exec.Cmd{
		Path:        exe,
		Args:        []string{exe},
		Env:         append(slices.Clone(env), "RUKI_TEST_RECORD="+rec),
		Dir:         dir,
		Stdout:      &stdout,
		Stderr:      &stderr,
		SysProcAttr: &syscall.SysProcAttr{CmdLine: line},
	}
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("starting %s: %v", line, err)
	}
	r := result{code: cmd.ProcessState.ExitCode(), stdout: stdout.String(), stderr: stderr.String()}
	if data, err := os.ReadFile(rec); err == nil {
		r.rec = &record{}
		if err := json.Unmarshal(data, r.rec); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func quote(path string) string { return `"` + path + `"` }

func TestArgumentsReachTheProgramAsADirectStartGivesThem(t *testing.T) {
	l := newLayout(t)
	tails := []string{
		``,
		`--resume abc`,
		`-p "hello world"`,
		`"say \"hi\""`,
		`a&echo INJECTED`,
		`%USERNAME% ^ ^^ !x!`,
		`"" x ""`,
		`"trailing\\" next`,
		`back\slash\\ "q\\\"x"`,
		"tab\tseparated\t\targs",
		`two  blanks`,
		`ñandú 日本 "emoji 🙂"`,
		`"a""b" c`,
		`--resume 4f6c9a2e-1234-5678-9abc-def012345678 --model opus`,
	}
	starts := map[string]func(string) string{
		"quoted":        quote,
		"unquoted":      func(p string) string { return p },
		"partly quoted": func(p string) string { return quote(filepath.Dir(p)) + `\` + filepath.Base(p) },
		"upper case":    func(p string) string { return quote(strings.ToUpper(p)) },
	}
	for how, name := range starts {
		for _, tail := range tails {
			viaLauncher, direct := name(l.launcher), quote(l.program)
			if tail != "" {
				viaLauncher += " " + tail
				direct += " " + tail
			}
			got := start(t, l.launcher, viaLauncher, baseEnv(), l.dir)
			want := start(t, l.program, direct, baseEnv(), l.dir)
			if got.code != 0 || got.rec == nil || want.rec == nil {
				t.Fatalf("%s, %q: exit %d, %s", how, tail, got.code, got.stderr)
			}
			if !slices.Equal(got.rec.Args[1:], want.rec.Args[1:]) {
				t.Errorf("%s, %q: the program got %q, a direct start %q", how, tail, got.rec.Args[1:], want.rec.Args[1:])
			}
			if got.rec.Args[0] != l.program {
				t.Errorf("%s, %q: the program's own name is %q, not %q", how, tail, got.rec.Args[0], l.program)
			}
			if !strings.HasPrefix(got.rec.Raw, quote(l.program)) || !strings.HasSuffix(got.rec.Raw, tail) {
				t.Errorf("%s, %q: the program's command line is %q", how, tail, got.rec.Raw)
			}
		}
	}
}

func TestACommandLineThatBeginsWithABlankIsRefused(t *testing.T) {
	l := newLayout(t)
	r := start(t, l.launcher, " --resume abc", baseEnv(), l.dir)
	if r.code != launch.RefusedCode || r.rec != nil || !strings.Contains(r.stderr, "begins with a blank") {
		t.Errorf("exit %d, started %v: %s", r.code, r.rec != nil, r.stderr)
	}
}

// cmd accepts a line whose own name holds an escaped quote ("<folder>\"x.exe
// a b), which programs read in two ways: refused rather than guessed.
func TestAnOwnNameHoldingAQuoteIsRefused(t *testing.T) {
	l := newLayout(t)
	line := `"` + filepath.Dir(l.launcher) + `\"` + filepath.Base(l.launcher) + ` --resume abc`
	r := start(t, l.launcher, line, baseEnv(), l.dir)
	if r.code != launch.RefusedCode || r.rec != nil || !strings.Contains(r.stderr, "holds a quote") {
		t.Errorf("exit %d, started %v: %s", r.code, r.rec != nil, r.stderr)
	}
}

// A raw caller may name the launcher unquoted although its path holds a
// blank: the whole path is its own name, and the arguments after it reach
// the program, with no stray first one.
func TestAnUnquotedPathWithABlankIsTakenWhole(t *testing.T) {
	l := newLayout(t)
	spaced := filepath.Join(l.dir, "with blank", "claude-spaced.exe")
	if err := os.MkdirAll(filepath.Dir(spaced), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(l.launcher, spaced); err != nil {
		t.Fatal(err)
	}
	l.write(t, spaced, launch.File{Format: launch.Format, Tool: "claude", Program: l.program, ConfigDir: l.profile})
	r := start(t, spaced, spaced+" --resume abc", baseEnv(), l.dir)
	if r.code != 0 || r.rec == nil || !slices.Equal(r.rec.Args[1:], []string{"--resume", "abc"}) {
		t.Errorf("exit %d, %+v, %s", r.code, r.rec, r.stderr)
	}
}

// The program gets the launcher's standard input, output and error, and its
// working folder, as a direct start gives them.
func TestStreamsAndTheFolderPassThrough(t *testing.T) {
	l := newLayout(t)
	work := filepath.Join(l.dir, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(exe, line string) (string, string, *record) {
		t.Helper()
		rec := filepath.Join(t.TempDir(), "record.json")
		var stdout, stderr bytes.Buffer
		cmd := &exec.Cmd{
			Path:        exe,
			Args:        []string{exe},
			Env:         baseEnv("RUKI_TEST_RECORD="+rec, "RUKI_TEST_STDIO=1"),
			Dir:         work,
			Stdin:       strings.NewReader("piped in\nsecond line\n"),
			Stdout:      &stdout,
			Stderr:      &stderr,
			SysProcAttr: &syscall.SysProcAttr{CmdLine: line},
		}
		if err := cmd.Run(); err != nil {
			t.Fatalf("%s: %v %s", line, err, stderr.String())
		}
		var r record
		data, err := os.ReadFile(rec)
		if err != nil || json.Unmarshal(data, &r) != nil {
			t.Fatalf("%s: no record (%v)", line, err)
		}
		return stdout.String(), stderr.String(), &r
	}
	gotOut, gotErr, gotRec := run(l.launcher, quote(l.launcher))
	wantOut, wantErr, wantRec := run(l.program, quote(l.program))
	if gotOut != wantOut || gotOut != "piped in\nsecond line\n" {
		t.Errorf("standard output %q, a direct start's %q", gotOut, wantOut)
	}
	if gotErr != wantErr || !strings.Contains(gotErr, "the child's error stream") {
		t.Errorf("standard error %q, a direct start's %q", gotErr, wantErr)
	}
	if !launch.InHome(gotRec.Cwd, work) || !launch.InHome(wantRec.Cwd, work) {
		t.Errorf("the working folder is %q, a direct start's %q, want %q", gotRec.Cwd, wantRec.Cwd, work)
	}
}

func TestTooManyLaunchersDeepRefuses(t *testing.T) {
	l := newLayout(t)
	r := start(t, l.launcher, quote(l.launcher), baseEnv(launch.DepthVar+"="+strconv.Itoa(launch.MaxDepth)), l.dir)
	if r.code != launch.RefusedCode || r.rec != nil || !strings.Contains(r.stderr, "launchers") {
		t.Errorf("exit %d, started %v: %s", r.code, r.rec != nil, r.stderr)
	}
	r = start(t, l.launcher, quote(l.launcher), baseEnv(launch.DepthVar+"="+strconv.Itoa(launch.MaxDepth-1)), l.dir)
	if r.code != 0 || r.rec == nil || !slices.Contains(r.rec.Env, launch.DepthVar+"="+strconv.Itoa(launch.MaxDepth)) {
		t.Errorf("one launcher short of the most: exit %d, %v, %s", r.code, r.rec, r.stderr)
	}
}

// A program that passes the checks but that Windows will not start (it
// begins like a program and is not one) is said, and nothing runs.
func TestAProgramWindowsWillNotStartIsSaid(t *testing.T) {
	l := newLayout(t)
	broken := filepath.Join(l.dir, "B", "claude.exe")
	if err := os.MkdirAll(filepath.Dir(broken), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(broken, []byte("MZ, and nothing a loader can read"), 0o755); err != nil {
		t.Fatal(err)
	}
	l.write(t, l.launcher, launch.File{Format: launch.Format, Tool: "claude", Program: broken, ConfigDir: l.profile})
	r := start(t, l.launcher, quote(l.launcher), baseEnv(), l.dir)
	if r.code != launch.RefusedCode || !strings.Contains(r.stderr, "starting "+broken) {
		t.Errorf("exit %d: %s", r.code, r.stderr)
	}
}

func TestTheProfileVariable(t *testing.T) {
	l := newLayout(t)
	def := filepath.Join(l.dir, "L", "claude-d.exe")
	if err := os.Link(l.launcher, def); err != nil {
		t.Fatal(err)
	}
	l.write(t, def, launch.File{Format: launch.Format, Tool: "claude", Program: l.program,
		Unset: []string{"CLAUDE_CODE_PLUGIN_CACHE_DIR"}})
	parent := []string{`claude_config_dir=C:\from\the\parent`, `Claude_Code_Plugin_Cache_Dir=C:\cache`,
		"RUKI_TEST_KEEP=1"}
	for name, tc := range map[string]struct {
		launcher string
		env      []string
		want     string // the profile variable the program sees; "" for none
	}{
		"a named profile":                      {l.launcher, parent, launch.ConfigVar + "=" + l.profile},
		"the default":                          {def, parent, ""},
		"the default in a session":             {def, append(slices.Clone(parent), "CLAUDECODE=1"), `claude_config_dir=C:\from\the\parent`},
		"the default in a session, none given": {def, []string{"CLAUDECODE=1"}, ""},
		"a named profile in a session":         {l.launcher, append(slices.Clone(parent), "CLAUDECODE=1"), launch.ConfigVar + "=" + l.profile},
	} {
		r := start(t, tc.launcher, quote(tc.launcher), baseEnv(tc.env...), l.dir)
		if r.code != 0 || r.rec == nil {
			t.Fatalf("%s: exit %d, %s", name, r.code, r.stderr)
		}
		var profile []string
		for _, e := range r.rec.Env {
			switch n, _, _ := strings.Cut(e, "="); {
			case strings.EqualFold(n, launch.ConfigVar):
				profile = append(profile, e)
			case strings.EqualFold(n, "CLAUDE_CODE_PLUGIN_CACHE_DIR"):
				t.Errorf("%s: %s reached the program", name, e)
			}
		}
		if (tc.want == "" && len(profile) != 0) || (tc.want != "" && !slices.Equal(profile, []string{tc.want})) {
			t.Errorf("%s: the program saw %q, want %q", name, profile, tc.want)
		}
		if slices.Contains(tc.env, "RUKI_TEST_KEEP=1") && !slices.Contains(r.rec.Env, "RUKI_TEST_KEEP=1") {
			t.Errorf("%s: the rest of the environment was not passed on", name)
		}
		if !slices.Contains(r.rec.Env, launch.ParentVar+"="+strconv.Itoa(r.rec.PPID)) {
			t.Errorf("%s: the parent marker is not the launcher's process id %d: %q", name, r.rec.PPID, r.rec.Env)
		}
	}
}

func TestExitCodesPassThrough(t *testing.T) {
	l := newLayout(t)
	for _, code := range []uint32{0, 1, 3, 255, 256, 0xC000013A} {
		r := start(t, l.launcher, quote(l.launcher), baseEnv("RUKI_TEST_EXIT="+strconv.FormatUint(uint64(code), 10)), l.dir)
		if uint32(r.code) != code || r.rec == nil {
			t.Errorf("the program exited %#x; the launcher %#x (%s)", code, uint32(r.code), r.stderr)
		}
	}
}

func TestExplainStartsNothing(t *testing.T) {
	l := newLayout(t)
	r := start(t, l.launcher, quote(l.launcher)+" --resume abc", baseEnv(launch.ExplainVar+"=1"), l.dir)
	if r.code != launch.ExplainCode || r.rec != nil {
		t.Fatalf("exit %d, started %v", r.code, r.rec != nil)
	}
	for _, want := range []string{l.program, launch.ConfigVar + "=" + l.profile, "CLAUDE_CODE_PLUGIN_CACHE_DIR",
		quote(l.program) + " --resume abc"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("the explanation does not say %q:\n%s", want, r.stdout)
		}
	}
}

func TestExplainSaysWhatTheDefaultLauncherDoesWithTheProfile(t *testing.T) {
	l := newLayout(t)
	l.write(t, l.launcher, launch.File{Format: launch.Format, Tool: "claude", Program: l.program})
	for name, tc := range map[string]struct {
		env  []string
		says string
	}{
		"outside a session":                  {[]string{`CLAUDE_CONFIG_DIR=C:\x`}, "removed"},
		"inside a session, a profile given":  {[]string{"CLAUDECODE=1", `claude_config_dir=C:\x`}, `kept as inherited, inside a Claude Code session: C:\x`},
		"inside a session, no profile given": {[]string{"CLAUDECODE=1"}, "unset"},
	} {
		r := start(t, l.launcher, quote(l.launcher), baseEnv(append(tc.env, launch.ExplainVar+"=1")...), l.dir)
		if r.code != launch.ExplainCode || r.rec != nil || !strings.Contains(r.stdout, tc.says) {
			t.Errorf("%s: exit %d, started %v:\n%s", name, r.code, r.rec != nil, r.stdout)
		}
	}
}

func TestWhatALauncherRefuses(t *testing.T) {
	l := newLayout(t)
	good := launch.File{Format: launch.Format, Tool: "claude", Program: l.program, ConfigDir: l.profile}
	copyOfLauncher := filepath.Join(l.dir, "C", "claude.exe")
	bin, err := os.ReadFile(l.launcher)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(copyOfLauncher), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copyOfLauncher, bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(l.dir, "S", "claude.cmd")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("@echo off\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(l.dir, "L", "claude-o.exe")
	if err := os.Link(l.launcher, other); err != nil {
		t.Fatal(err)
	}
	l.write(t, other, good)
	// A launcher of another release in another folder: other bytes, its own
	// file beside it. Only that file tells it for a launcher.
	elsewhere := filepath.Join(l.dir, "E", "claude-e.exe")
	if err := os.MkdirAll(filepath.Dir(elsewhere), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(elsewhere, append(slices.Clone(bin), 'e', 'e'), 0o755); err != nil {
		t.Fatal(err)
	}
	l.write(t, elsewhere, good)
	for name, tc := range map[string]struct {
		file string // the .launch's content; empty means none
		says string
	}{
		"no file":            {"", "no launcher's file at"},
		"not JSON":           {"format=1", "not a launcher's file"},
		"an unknown field":   {`{"format":1,"tool":"claude","program":"x","shell":"cmd"}`, "unknown field"},
		"sealed secrets":     {`{"format":1,"tool":"claude","program":"x","env_sealed":{}}`, "sealed secrets"},
		"another format":     {`{"format":2,"tool":"claude","program":"x"}`, "format is 2"},
		"a relative program": {jsonFile(t, launch.File{Format: 1, Tool: "claude", Program: `R\child.exe`}), "absolute"},
		"a script":           {jsonFile(t, launch.File{Format: 1, Tool: "claude", Program: script}), "not an .exe"},
		"a missing program":  {jsonFile(t, launch.File{Format: 1, Tool: "claude", Program: l.program + ".gone.exe"}), "does not exist"},
		"itself":             {jsonFile(t, launch.File{Format: 1, Tool: "claude", Program: l.launcher}), "launcher"},
		"another launcher":   {jsonFile(t, launch.File{Format: 1, Tool: "claude", Program: other}), "launcher"},
		"a copy of itself":   {jsonFile(t, launch.File{Format: 1, Tool: "claude", Program: copyOfLauncher}), "copy of it"},
		"a launcher elsewhere": {jsonFile(t, launch.File{Format: 1, Tool: "claude", Program: elsewhere}),
			"launcher's file is beside it"},
		"a missing profile":  {jsonFile(t, launch.File{Format: 1, Tool: "claude", Program: l.program, ConfigDir: l.profile + "-gone"}), "not a folder"},
		"a relative profile": {jsonFile(t, launch.File{Format: 1, Tool: "claude", Program: l.program, ConfigDir: ".claude-t"}), "not an absolute path"},
	} {
		path := launch.FileFor(l.launcher)
		_ = os.Remove(path)
		if tc.file != "" {
			if err := os.WriteFile(path, []byte(tc.file), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		r := start(t, l.launcher, quote(l.launcher)+" --resume abc", baseEnv(), l.dir)
		if r.code != launch.RefusedCode || r.rec != nil || !strings.Contains(r.stderr, tc.says) {
			t.Errorf("%s: exit %d, started %v: %s", name, r.code, r.rec != nil, r.stderr)
		}
	}
}

func jsonFile(t *testing.T, f launch.File) string {
	t.Helper()
	data, err := launch.Encode(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestALauncherStartedByALauncherRefuses(t *testing.T) {
	l := newLayout(t)
	r := start(t, l.launcher, quote(l.launcher), baseEnv(launch.ParentVar+"="+strconv.Itoa(os.Getpid())), l.dir)
	if r.code != launch.RefusedCode || r.rec != nil || !strings.Contains(r.stderr, "another launcher") {
		t.Errorf("exit %d, started %v: %s", r.code, r.rec != nil, r.stderr)
	}
	r = start(t, l.launcher, quote(l.launcher), baseEnv(launch.ParentVar+"=1"), l.dir)
	if r.code != 0 || r.rec == nil {
		t.Errorf("a launcher started from what another launcher started (a session) was refused: %s", r.stderr)
	}
}

func TestALauncherReadsTheFileBesideThePathItWasStartedBy(t *testing.T) {
	l := newLayout(t)
	ok := func(name, exe, line string) {
		t.Helper()
		if r := start(t, exe, line, baseEnv(), l.dir); r.code != 0 || r.rec == nil {
			t.Errorf("%s: exit %d, %s", name, r.code, r.stderr)
		}
	}
	refused := func(name, exe string) {
		t.Helper()
		if r := start(t, exe, quote(exe), baseEnv(), l.dir); r.code != launch.RefusedCode || r.rec != nil {
			t.Errorf("%s: exit %d, started %v", name, r.code, r.rec != nil)
		}
	}

	junction := filepath.Join(l.dir, "J")
	if err := link.Dir(junction, filepath.Join(l.dir, "L")); err != nil {
		t.Fatal(err)
	}
	viaJunction := filepath.Join(junction, "claude-longer.exe")
	ok("through a junction", viaJunction, quote(viaJunction))
	upper := strings.ToUpper(l.launcher)
	ok("in upper case", upper, quote(upper))
	if short := shortName(l.launcher); short != l.launcher {
		ok("by its short name", short, short)
		// PowerShell starts a program named by its short name so that the
		// program sees that short name as its own path (design 34, finding 4).
		ps := exec.CommandContext(t.Context(), "powershell", "-NoProfile", "-NonInteractive", "-Command",
			"& '"+short+"' --resume abc; exit $LASTEXITCODE")
		rec := filepath.Join(t.TempDir(), "record.json")
		ps.Env = baseEnv("RUKI_TEST_RECORD=" + rec)
		ps.Dir = l.dir
		out, err := ps.CombinedOutput()
		if _, statErr := os.Stat(rec); err != nil || statErr != nil {
			t.Errorf("started by its short name from PowerShell: %v %s", err, out)
		}
	} else {
		t.Log("short names are off on this volume: the 8.3 case is not tried")
	}

	hard := filepath.Join(l.dir, "H", "claude-h.exe")
	if err := os.MkdirAll(filepath.Dir(hard), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(l.launcher, hard); err != nil {
		t.Fatal(err)
	}
	refused("a hard link with no file of its own", hard)

	renamed := filepath.Join(l.dir, "L", "claude-renamed.exe")
	if err := os.Link(l.launcher, renamed); err != nil {
		t.Fatal(err)
	}
	refused("a renamed copy", renamed)

	sym := filepath.Join(l.dir, "Y", "claude-sym.exe")
	if err := os.MkdirAll(filepath.Dir(sym), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(l.launcher, sym); err != nil {
		t.Logf("file links need a privilege here (%v): the symlink case is not tried", err)
		return
	}
	other := filepath.Join(l.dir, ".claude-sym")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	l.write(t, sym, launch.File{Format: launch.Format, Tool: "claude", Program: l.program, ConfigDir: other})
	r := start(t, sym, quote(sym), baseEnv(), l.dir)
	if r.code != 0 || r.rec == nil || !slices.Contains(r.rec.Env, launch.ConfigVar+"="+other) {
		t.Errorf("through a file link the launcher did not read the file beside the link: exit %d, %v, %s", r.code, r.rec, r.stderr)
	}
}

// longName is the test's own way to make a name long, apart from the code
// under test, so that a fault there shows as the launcher's, not as a test
// copy that cannot tell its part.
func longName(path string) string {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	buf := make([]uint16, 4096)
	n, err := windows.GetLongPathName(p, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || int(n) >= len(buf) {
		return path
	}
	return windows.UTF16ToString(buf[:n])
}

func shortName(path string) string {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	buf := make([]uint16, 1024)
	n, err := windows.GetShortPathName(p, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || int(n) >= len(buf) {
		return path
	}
	return windows.UTF16ToString(buf[:n])
}

func TestStartingInTheHomeFolderIsSaid(t *testing.T) {
	l := newLayout(t)
	home := filepath.Join(l.dir, "home")
	if err := os.Mkdir(home, 0o755); err != nil {
		t.Fatal(err)
	}
	r := start(t, l.launcher, quote(l.launcher), baseEnv("USERPROFILE="+home), strings.ToUpper(home))
	if r.code != 0 || r.rec == nil || !strings.Contains(r.stderr, "home folder") {
		t.Errorf("exit %d, started %v: %q", r.code, r.rec != nil, r.stderr)
	}
	r = start(t, l.launcher, quote(l.launcher), baseEnv("USERPROFILE="+home), l.dir)
	if strings.Contains(r.stderr, "home folder") {
		t.Errorf("another folder was said to be the home: %q", r.stderr)
	}
}

// The console gives Ctrl-C and Ctrl-Break to every process on it. The
// launcher must leave them to the program, wait for it and return its code;
// the test runs in a console of its own, so the events reach nothing else.
func TestCtrlCAndCtrlBreakAreLeftToTheProgram(t *testing.T) {
	l := newLayout(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	h := filepath.Join(l.dir, "harness.exe")
	if err := os.WriteFile(h, bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"c", "break"} {
		out := filepath.Join(l.dir, "out-"+event)
		rec := filepath.Join(l.dir, "rec-"+event+".json")
		cmd := exec.CommandContext(t.Context(), h)
		cmd.Env = baseEnv("RUKI_TEST_LAUNCHER="+l.launcher, "RUKI_TEST_EVENT="+event, "RUKI_TEST_OUT="+out,
			"RUKI_TEST_RECORD="+rec, "RUKI_TEST_WAIT=10000")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
		if err := cmd.Run(); err != nil {
			t.Fatalf("%s: the harness: %v", event, err)
		}
		said, _ := os.ReadFile(out)
		if string(said) != "exit 7" {
			t.Errorf("%s: the launcher did not wait for the program and return its code: %q", event, said)
		}
		var r record
		if data, err := os.ReadFile(rec); err != nil || json.Unmarshal(data, &r) != nil || !r.Interrupt {
			t.Errorf("%s: the program did not get the event (%v)", event, err)
		}
	}
}
