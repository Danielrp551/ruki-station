package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMain lets the test program be Claude Code, with the arguments a call
// gives it: it writes what it was run with beside, and answers as it is told.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "plugin" {
		os.Exit(fake(os.Args[2:]))
	}
	os.Exit(m.Run())
}

type ran struct {
	Args []string
	Env  map[string]string
	Dir  string
	// Login is what the folder it is told to look for a login in holds, and
	// Settings those of the folder that it is told is the profile's.
	Login    []string
	Settings string
}

func fake(args []string) int {
	r := ran{Args: args, Env: map[string]string{}}
	for _, v := range os.Environ() {
		name, value, _ := strings.Cut(v, "=")
		r.Env[strings.ToUpper(name)] = value
	}
	r.Dir, _ = os.Getwd()
	files, _ := os.ReadDir(r.Env["CLAUDE_SECURESTORAGE_CONFIG_DIR"])
	for _, f := range files {
		r.Login = append(r.Login, f.Name())
	}
	settings, _ := os.ReadFile(filepath.Join(r.Env["CLAUDE_CONFIG_DIR"], "settings.json"))
	r.Settings = string(settings)
	dir := os.Getenv("FAKE_DIR")
	n, _ := os.ReadDir(dir)
	data, _ := json.Marshal(r)
	_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("%02d.json", len(n))), data, 0o600)
	fmt.Println("Cloning https://user:secret@example.com/o/m.git")
	if d, err := time.ParseDuration(os.Getenv("FAKE_WAIT")); err == nil {
		time.Sleep(d)
		_ = os.WriteFile(filepath.Join(dir, "zz-ended"), nil, 0o600)
	}
	if said := os.Getenv("FAKE_SAYS_" + strings.ToUpper(args[0])); said != "" {
		fmt.Println(said)
		return 1
	}
	fmt.Println(`{"command":"x","outcome":"ok","message":"done"}`)
	return 0
}

func claude(t *testing.T, env ...string) (Claude, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	return Claude{Exe: exe, Dir: filepath.Join(t.TempDir(), "calls"), Env: append(env, "FAKE_DIR="+dir)}, dir
}

func calls(t *testing.T, dir string) []ran {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	var out []ran
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var r ran
		if err := json.Unmarshal(data, &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestUpdate(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CLAUDE_CONFIG_DIR", "another's")
	t.Setenv("ANTHROPIC_API_KEY", "k")
	c, dir := claude(t)
	if err := c.Update(t.Context(), `C:\p`, "a.b-c@m"); err != nil {
		t.Fatal(err)
	}
	got := calls(t, dir)
	want := [][]string{{"marketplace", "update", "m", "--json"}, {"update", "a.b-c@m", "--scope", "user", "--json"}}
	if len(got) != 2 || !slices.Equal(got[0].Args, want[0]) || !slices.Equal(got[1].Args, want[1]) {
		t.Fatalf("ran %+v", got)
	}
	for _, r := range got {
		for name, value := range map[string]string{"CLAUDE_CONFIG_DIR": `C:\p`, "CLAUDECODE": "", "ANTHROPIC_API_KEY": "", "DISABLE_AUTOUPDATER": "1",
			"CLAUDE_CODE_PLUGIN_PREFER_HTTPS": "1", "CLAUDE_CODE_PLUGIN_KEEP_MARKETPLACE_ON_FAILURE": "1", "CLAUDE_CODE_PLUGIN_CACHE_DIR": "", "CLAUDE_CODE_PLUGIN_GIT_TIMEOUT_MS": "",
			"GIT_TERMINAL_PROMPT": "0", "GCM_INTERACTIVE": "never"} {
			if r.Env[name] != value {
				t.Errorf("%v with %s=%q", r.Args, name, r.Env[name])
			}
		}
		if r.Env["CLAUDE_SECURESTORAGE_CONFIG_DIR"] == "" || len(r.Login) > 0 {
			t.Errorf("%v finds a login: %v", r.Args, r.Login)
		}
		if filepath.Base(r.Dir) != "work" {
			t.Errorf("%v in %s", r.Args, r.Dir)
		}
	}
	if left, _ := os.ReadDir(c.Dir); len(left) > 0 {
		t.Errorf("left %v", left)
	}

	// The default profile is the one no variable names.
	c, dir = claude(t)
	if err := c.Update(t.Context(), "", "a@m"); err != nil {
		t.Fatal(err)
	}
	if v, ok := calls(t, dir)[0].Env["CLAUDE_CONFIG_DIR"]; ok {
		t.Errorf("the default's folder is named: %s", v)
	}
}

func TestUpdateThatFails(t *testing.T) {
	for _, tc := range [][2]string{
		{`{"outcome":"failed","failureCode":"error_in_use","message":"https://u:secret@h"}`, "error_in_use"},
		{`{"outcome":"failed","message":"https://u:secret@h"}`, NoReason},
		{`{"outcome":"failed","failureCode":"Please run: rm -rf","message":"x"}`, NoReason},
		{`fatal: https://u:secret@h`, NoAnswer},
		{`{"outcome":"maybe"}`, NoReason},
	} {
		said, want := tc[0], tc[1]
		c, dir := claude(t, "FAKE_SAYS_MARKETPLACE="+said)
		err := c.Update(t.Context(), `C:\p`, "a@m")
		var f Failed
		if !errors.As(err, &f) || f.Code != want || f.Command != "marketplace update" || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", said, err)
		}
		if n := len(calls(t, dir)); n != 1 {
			t.Errorf("%s: %d calls", said, n)
		}
	}
	for _, id := range []string{"", "a", "a@", "@m", "--all@m", "a@--x", "a b@m", "a@m@n", strings.Repeat("a", 70) + "@m", "a@m\n"} {
		c, dir := claude(t)
		if err := c.Update(t.Context(), `C:\p`, id); !errors.Is(err, ErrID) || len(calls(t, dir)) > 0 {
			t.Errorf("%q: %v", id, err)
		}
	}
	c, _ := claude(t)
	c.Exe = filepath.Join(t.TempDir(), "none.exe")
	if err := c.Update(t.Context(), `C:\p`, "a@m"); !errors.Is(err, ErrNotBegun) {
		t.Errorf("a program that is not there: %v", err)
	}
	if left, _ := os.ReadDir(c.Dir); len(left) > 0 {
		t.Errorf("left %v", left)
	}
	c, _ = claude(t)
	if err := os.WriteFile(c.Dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.Update(t.Context(), `C:\p`, "a@m"); !errors.Is(err, ErrNotBegun) {
		t.Errorf("with nowhere to run it: %v", err)
	}
}

// A call is never ended in the middle: one that takes too long, or that the
// owner stops waiting for, goes on by itself.
func TestACallIsLetFinish(t *testing.T) {
	ended := func(dir string) bool {
		for range 100 {
			if _, err := os.Stat(filepath.Join(dir, "zz-ended")); err == nil {
				return true
			}
			time.Sleep(50 * time.Millisecond)
		}
		return false
	}
	c, dir := claude(t, "FAKE_WAIT=1s")
	c.Most = 100 * time.Millisecond
	if err := c.Update(t.Context(), `C:\p`, "a@m"); !errors.Is(err, ErrUnderWay) || !ended(dir) {
		t.Errorf("%v", err)
	}
	c, dir = claude(t, "FAKE_WAIT=1s")
	ctx, stop := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer stop()
	if err := c.Update(ctx, `C:\p`, "a@m"); !errors.Is(err, ErrUnderWay) || !ended(dir) {
		t.Errorf("%v", err)
	}
	if n := len(calls(t, dir)); n != 1 {
		t.Errorf("%d calls after a stop", n)
	}
	// What it left is taken away by a later one.
	left, _ := os.ReadDir(c.Dir)
	if len(left) != 1 {
		t.Fatalf("left %v", left)
	}
	old := time.Now().Add(-2 * time.Hour)
	for range 50 { // until the one that ended lets go of it
		_ = os.Chtimes(filepath.Join(c.Dir, left[0].Name()), old, old)
		c.Env = []string{"FAKE_DIR=" + t.TempDir()}
		if err := c.Update(t.Context(), `C:\p`, "a@m"); err != nil {
			t.Fatal(err)
		}
		if now, _ := os.ReadDir(c.Dir); len(now) == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("it was never taken away")
}

func TestEnough(t *testing.T) {
	for version, want := range map[string]bool{"2.1.341": true, "2.1.346": true, "2.2.0": true, "3.0.0": true, "2.1.340": false, "2.0.999": false, "1.9.9": false,
		"": false, "2.1": false, "2.1.x": false, "2.1.346-beta": false, "2.1.-1": false, "2.1.341.1": false} {
		if got := Enough(version); got != want {
			t.Errorf("%q: %v", version, got)
		}
	}
}
