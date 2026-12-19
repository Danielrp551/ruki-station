package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// asClaude has the test's own program stand for Claude Code's: it writes how it
// was started to the file that this names, and ends with the code in codeVar.
const (
	asClaude = "RUKI_TEST_AS_CLAUDE"
	codeVar  = "RUKI_TEST_CODE"
)

type started struct {
	Args, Env []string
	In, Dir   string
	Beside    []string
}

func TestMain(m *testing.M) {
	out := os.Getenv(asClaude)
	if out == "" {
		os.Exit(m.Run())
	}
	in, _ := io.ReadAll(os.Stdin)
	s := started{Args: os.Args[1:], Env: os.Environ(), In: string(in)}
	s.Dir, _ = os.Getwd()
	entries, _ := os.ReadDir(".")
	for _, e := range entries {
		s.Beside = append(s.Beside, e.Name())
	}
	data, _ := json.Marshal(s)
	if os.WriteFile(out, data, 0o600) != nil {
		os.Exit(9)
	}
	if os.Getenv(codeVar) != "" {
		_, _ = os.Stderr.WriteString("it says " + value)
		os.Exit(3)
	}
	os.Exit(0)
}

// Claude Code's commands are run over the profile and nothing of the session
// that this may be in, in a folder with nothing, with no login to find, and with
// the entry where no program of the machine reads it.
func TestHowClaudeCodeIsCalled(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "the session's")
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("ANTHROPIC_API_KEY", "the session's")
	dir := t.TempDir()
	out, scratch := filepath.Join(dir, "out"), filepath.Join(dir, "scratch")
	entry := json.RawMessage(`{"command":"p","note":"` + value + `"}`)
	for _, c := range []struct {
		profile string
		call    func(CLI) error
		args    []string
		in      string
	}{
		{"C:/p", func(c CLI) error { return c.Add(t.Context(), "-x", entry) }, []string{"mcp", "add-json", "--scope", "user", "--", "-x", "-"}, string(entry)},
		{"C:/p", func(c CLI) error { return c.Remove(t.Context(), "-x") }, []string{"mcp", "remove", "--scope", "user", "--", "-x"}, ""},
		{"", func(c CLI) error { return c.Remove(t.Context(), "a") }, []string{"mcp", "remove", "--scope", "user", "--", "a"}, ""},
	} {
		if err := c.call(CLI{Exe: exe, Profile: c.profile, Dir: scratch, Env: []string{asClaude + "=" + out}}); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		var s started
		if err := json.Unmarshal(data, &s); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(s.Args, c.args) || s.In != c.in || len(s.Beside) != 0 {
			t.Errorf("%q with %q, beside %v", s.Args, s.In, s.Beside)
		}
		login := ""
		var claude []string
		for _, e := range s.Env {
			if v, ok := strings.CutPrefix(e, "CLAUDE_SECURESTORAGE_CONFIG_DIR="); ok {
				login = v
			} else if strings.HasPrefix(e, "CLAUDE") || strings.HasPrefix(e, "ANTHROPIC") {
				claude = append(claude, e)
			}
		}
		slices.Sort(claude)
		want := []string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1"}
		if c.profile != "" {
			want = append(want, "CLAUDE_CONFIG_DIR="+c.profile)
		}
		if !slices.Equal(claude, want) {
			t.Errorf("run with %v, want %v", claude, want)
		}
		if !strings.HasPrefix(login, scratch) || login == s.Dir {
			t.Errorf("its logins are looked for in %q", login)
		}
		if left, err := os.ReadDir(scratch); err != nil || len(left) != 0 {
			t.Errorf("it left %v, %v", left, err)
		}
	}
	// What it says is not said on: it may have what is in the file in it.
	err = CLI{Exe: exe, Dir: scratch, Env: []string{asClaude + "=" + out, codeVar + "=3"}}.Add(t.Context(), "a", entry)
	if err == nil || !strings.Contains(err.Error(), "ended with 3") || strings.Contains(err.Error(), value) {
		t.Errorf("%v", err)
	}
	if err := (CLI{Exe: filepath.Join(dir, "none"), Dir: scratch}).Remove(t.Context(), "a"); err == nil || errors.Is(err, ErrUnderWay) {
		t.Errorf("with no program: %v", err)
	}
	// With no time left none is begun.
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	if err := (CLI{Exe: exe, Dir: scratch, Env: []string{asClaude + "=" + out}}).Remove(ctx, "a"); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("begun with no time left: %v", err)
	}
}
