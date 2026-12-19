package main

import (
	"context"
	"encoding/json"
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

	"github.com/Danielrp551/ruki-station/internal/mcpkey"
)

const value = "Zk4Tq9Lw2Xc7Vb1N-made-up"

// The test's own program stands for the others: for this one, started as
// Claude Code starts it, and for a server.
const (
	asSelf   = "as-ruki-mcp"
	asServer = "as-a-server"
	asParent = "as-claude-code"
)

// outVar is where a server says how it was started, and codeVar the code it
// ends with; stayVar has it start another like itself, and stay.
const (
	outVar  = "RUKI_MCP_TEST_OUT"
	codeVar = "RUKI_MCP_TEST_CODE"
	stayVar = "RUKI_MCP_TEST_STAY"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case asSelf:
			os.Exit(do(os.Args[2:], os.Stdout, os.Stderr))
		case asServer:
			os.Exit(serve(os.Args[2:]))
		case asParent:
			os.Exit(helped(os.Args[2]))
		}
	}
	os.Exit(m.Run())
}

// began is what a server was started with.
type began struct {
	Args, Env []string
	Dir       string
	PIDs      []int
}

func serve(args []string) int {
	b := began{Args: args, Env: os.Environ(), PIDs: []int{os.Getpid()}}
	b.Dir, _ = os.Getwd()
	stay := os.Getenv(stayVar)
	if stay == "2" {
		c := exec.CommandContext(context.Background(), os.Args[0], asServer)
		c.Env = append(os.Environ(), stayVar+"=1", outVar+"=")
		if c.Start() != nil {
			return 9
		}
		b.PIDs = append(b.PIDs, c.Process.Pid)
	}
	if out := os.Getenv(outVar); out != "" {
		data, _ := json.Marshal(b)
		if os.WriteFile(out+".new", data, 0o600) != nil || os.Rename(out+".new", out) != nil {
			return 9
		}
	}
	if stay != "" {
		time.Sleep(time.Minute)
	}
	line, _ := io.ReadAll(os.Stdin)
	fmt.Printf("had %s", line)
	fmt.Fprint(os.Stderr, "its own words")
	var code int
	_, _ = fmt.Sscan(os.Getenv(codeVar), &code)
	return code
}

// bench is a machine: a home, and the program's own folder in it.
type bench struct {
	t          *testing.T
	home, ruki string
	kept       mcpkey.Kept
}

func newBench(t *testing.T) bench {
	t.Helper()
	home := t.TempDir()
	b := bench{t: t, home: home, ruki: filepath.Join(home, ".ruki-station")}
	b.kept = mcpkey.KeptIn(b.ruki)
	return b
}

func (b bench) keep(field string, place mcpkey.Place, v string) string {
	b.t.Helper()
	k, err := mcpkey.New(field, place, v)
	if err != nil {
		b.t.Fatal(err)
	}
	id := mcpkey.NewID()
	if err := b.kept.Save(id, k); err != nil {
		b.t.Fatal(err)
	}
	return id
}

func (b bench) command(words ...string) mcpkey.Place {
	b.t.Helper()
	p, err := mcpkey.Command(words[0], words[1:], b.home)
	if err != nil {
		b.t.Fatal(err)
	}
	return p
}

// run starts the program itself with args, and env beside what there is.
func (b bench) run(env []string, args ...string) *exec.Cmd {
	b.t.Helper()
	exe, err := os.Executable()
	if err != nil {
		b.t.Fatal(err)
	}
	cmd := exec.CommandContext(b.t.Context(), exe, append([]string{asSelf}, args...)...)
	cmd.Dir = b.home
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(e, "CLAUDE") }),
		append([]string{"USERPROFILE=" + b.home, "HOME=" + b.home}, env...)...)
	return cmd
}

// said runs cmd with in as its input, and returns what it wrote and its code.
func said(t *testing.T, cmd *exec.Cmd, in string) (stdout, stderr string, code int) {
	t.Helper()
	var o, e strings.Builder
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(in), &o, &e
	if err := cmd.Run(); cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return o.String(), e.String(), cmd.ProcessState.ExitCode()
}

func (b bench) began(out string) began {
	b.t.Helper()
	data, err := os.ReadFile(out)
	if err != nil {
		b.t.Fatalf("the server was not started: %v", err)
	}
	var w began
	if err := json.Unmarshal(data, &w); err != nil {
		b.t.Fatal(err)
	}
	return w
}

func TestHeadersAreGivenToTheServerTheyAreFor(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	const place = mcpkey.Place("v1 origin https://h.example:443")
	a, c := b.keep("header x-api-key", place, value), b.keep("header Authorization", place, "Bearer "+value)
	env := []string{addressVar + "=https://h.example/mcp?tools=a"}
	out, errs, code := said(t, b.run(env, "headers", "--home", b.ruki, a, c), "")
	var got map[string]string
	if code != 0 || errs != "" || json.Unmarshal([]byte(out), &got) != nil || len(got) != 2 || got["x-api-key"] != value || got["Authorization"] != "Bearer "+value {
		t.Errorf("code %d, %q, %q", code, out, errs)
	}
}

// Whatever keeps it from giving all the keys, it gives none, says why, ends
// with an error, and no key is in what it says.
func TestNothingIsGivenBut(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	here := addressVar + "=https://h.example/mcp"
	good := b.keep("header x-api-key", "v1 origin https://h.example:443", value)
	prog := b.keep("env K", b.command("npx", "-y", "a"), value)
	broken := b.keep("header x-b", "v1 origin https://h.example:443", value)
	if err := os.WriteFile(filepath.Join(b.ruki, "config", "kept", broken+".json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		env  []string
		args []string
		says string
		code int
	}{
		"to another address":        {[]string{addressVar + "=https://i.example/mcp"}, []string{"headers", "--home", b.ruki, good}, "another server", failed},
		"to the same in the open":   {[]string{addressVar + "=http://h.example/mcp"}, []string{"headers", "--home", b.ruki, good}, "another server", failed},
		"to nobody said":            {nil, []string{"headers", "--home", b.ruki, good}, "did not say", failed},
		"a program's key":           {[]string{here}, []string{"headers", "--home", b.ruki, prog}, "another server", failed},
		"one that is not here":      {[]string{here}, []string{"headers", "--home", b.ruki, good, "0123456789abcdef"}, "not kept", failed},
		"one that does not open":    {[]string{here}, []string{"headers", "--home", b.ruki, good, broken}, "does not open", failed},
		"from another folder":       {[]string{here}, []string{"headers", "--home", b.home, good}, "not kept", failed},
		"in a session's shell":      {[]string{here, "CLAUDECODE=1"}, []string{"headers", "--home", b.ruki, good}, "--check", failed},
		"another command":           {nil, []string{"run", "--home", b.ruki, prog, "--", "npx", "-y", "b"}, "another server", refused},
		"one argument more":         {nil, []string{"run", "--home", b.ruki, prog, "--", "npx", "-y", "a", "--x"}, "another server", refused},
		"what prints its variables": {nil, []string{"run", "--home", b.ruki, prog, "--", "env"}, "another server", refused},
		"an address's key":          {nil, []string{"run", "--home", b.ruki, good, "--", "npx", "-y", "a"}, "another server", refused},
		"no id":                     {nil, []string{"headers", "--home", b.ruki}, "usage", misuse},
		"what is no id":             {nil, []string{"headers", "--home", b.ruki, "../" + good}, "usage", misuse},
		"no folder":                 {nil, []string{"headers", good}, "usage", misuse},
		"another word for it":       {[]string{here}, []string{"headers", "--house", b.ruki, good}, "usage", misuse},
		"no program":                {nil, []string{"run", "--home", b.ruki, prog, "--"}, "usage", misuse},
		"no end of the ids":         {nil, []string{"run", "--home", b.ruki, prog}, "usage", misuse},
		"headers with a program":    {nil, []string{"headers", "--home", b.ruki, good, "--", "x"}, "usage", misuse},
		"nothing":                   {nil, nil, "usage", misuse},
		"what it does not do":       {nil, []string{"show", good}, "usage", misuse},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, errs, code := said(t, b.run(c.env, c.args...), "")
			if code != c.code || out != "" || !strings.Contains(errs, c.says) {
				t.Errorf("code %d, want %d; %q; %q, want %q in it", code, c.code, out, errs, c.says)
			}
			if strings.Contains(out+errs, value) {
				t.Errorf("the key is said: %q %q", out, errs)
			}
		})
	}
}

func TestAProgramIsStartedWithItsKeys(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	odd := []string{asServer, "two words", `say "hi"`, `C:\dir with space\`, "", "%PATH%", "a&b", "--", "--home"}
	place := b.command(append([]string{exe}, odd...)...)
	first, second := b.keep("env ZOTERO_API_KEY", place, value), b.keep("env OTHER", place, value+"2")
	out := filepath.Join(b.home, "began.json")
	cmd := b.run([]string{outVar + "=" + out, codeVar + "=7", "OTHER=what was there", "PLAIN=1"},
		append([]string{"run", "--home", b.ruki, first, second, "--", exe}, odd...)...)
	stdout, stderr, code := said(t, cmd, "a line")
	if code != 7 || stdout != "had a line" || stderr != "its own words" {
		t.Errorf("code %d, %q, %q", code, stdout, stderr)
	}
	w := b.began(out)
	if !slices.Equal(w.Args, odd[1:]) {
		t.Errorf("started with %q, want %q", w.Args, odd[1:])
	}
	for _, e := range []string{"ZOTERO_API_KEY=" + value, "OTHER=" + value + "2", "PLAIN=1"} {
		if !slices.Contains(w.Env, e) {
			name, _, _ := strings.Cut(e, "=")
			t.Errorf("without %s", name)
		}
	}
	if n := len(slices.DeleteFunc(slices.Clone(w.Env), func(e string) bool { return !strings.HasPrefix(e, "OTHER=") })); n != 1 {
		t.Errorf("OTHER is there %d times", n)
	}
	if want, err := filepath.EvalSymlinks(b.home); err != nil || !sameFolder(w.Dir, want) {
		t.Errorf("started in %s, want %s (%v)", w.Dir, want, err)
	}
}

func sameFolder(a, b string) bool {
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

func TestAProgramThatIsNotThere(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	id := b.keep("env K", b.command("ruki-no-such-program", "x"), value)
	out, errs, code := said(t, b.run(nil, "run", "--home", b.ruki, id, "--", "ruki-no-such-program", "x"), "")
	if code != refused || out != "" || !strings.Contains(errs, "ruki-no-such-program is not found") || strings.Contains(errs, value) {
		t.Errorf("code %d, %q, %q", code, out, errs)
	}
}

// With the server's process ended, however it was, nothing it started stays.
func TestNothingIsLeftRunning(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("it becomes the program there: what that leaves is its own")
	}
	b := newBench(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	id, out := b.keep("env K", b.command(exe, asServer), value), filepath.Join(b.home, "began.json")
	cmd := b.run([]string{outVar + "=" + out, stayVar + "=2"}, "run", "--home", b.ruki, id, "--", exe, asServer)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, "the server starts", func() bool { _, err := os.Stat(out); return err == nil })
	w := b.began(out)
	if len(w.PIDs) != 2 || !alive(w.PIDs[0]) || !alive(w.PIDs[1]) {
		t.Fatalf("not running: %v", w.PIDs)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	until(t, "both end", func() bool { return !alive(w.PIDs[0]) && !alive(w.PIDs[1]) })
}

func until(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !is(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited for long: %s", what)
		}
	}
}
