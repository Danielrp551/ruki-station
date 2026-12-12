package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The tests' own Claude Code is this test's program: asked for a doctor, it
// is one, whatever its environment, and never runs the tests again.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "doctor" {
		os.Exit(fakeDoctor(os.Getenv("RUKI_TEST_DOCTOR")))
	}
	os.Exit(m.Run())
}

func fakeDoctor(kind string) int {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	file := filepath.Join(dir, "settings.json")
	if n := os.Getenv("RUKI_TEST_COUNT"); n != "" {
		f, err := os.OpenFile(n, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.WriteString("x")
			_ = f.Close()
		}
	}
	for _, v := range os.Environ() {
		if name, _, _ := strings.Cut(strings.ToUpper(v), "="); strings.HasPrefix(name, "ANTHROPIC") || strings.HasPrefix(name, "CLAUDE") && name != "CLAUDE_CONFIG_DIR" {
			fmt.Printf("%s: %s is set\n", file, name)
		}
	}
	if here, _ := os.Getwd(); here != "" {
		if entries, _ := os.ReadDir(here); len(entries) > 0 {
			fmt.Printf("%s: run from a folder that is not empty\n", file)
		}
	}
	switch kind {
	case "hangs":
		time.Sleep(time.Minute)
	case "beats": // what one that hangs started: it ends by itself, and starts nothing
		for range 200 {
			if f, err := os.OpenFile(os.Getenv("RUKI_TEST_BEAT"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
				_, _ = f.WriteString("x")
				_ = f.Close()
			}
			time.Sleep(50 * time.Millisecond)
		}
		return 0
	case "starts one and hangs":
		exe, _ := os.Executable()
		child := exec.CommandContext(context.Background(), exe, "doctor")
		child.Env = append(os.Environ(), "RUKI_TEST_DOCTOR=beats")
		_ = child.Start()
		time.Sleep(time.Minute)
	case "fails once":
		if mark := os.Getenv("RUKI_TEST_BEAT"); mark != "" {
			if _, err := os.Stat(mark); err != nil {
				_ = os.WriteFile(mark, nil, 0o600)
				fmt.Printf("%s: a bad moment\n", file)
				return 1
			}
		}
	case "says nothing":
		return 0
	case "takes anything":
		fmt.Println("All good")
		return 0
	case "takes nothing":
		fmt.Printf("%s: something is wrong\n", file)
		return 1
	}
	data, err := os.ReadFile(file)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	var s struct {
		Days        any            `json:"cleanupPeriodDays"`
		Permissions map[string]any `json:"permissions"`
		Key         string         `json:"apiKeyHelper"`
		Env         map[string]string
	}
	if err := json.Unmarshal(data, &s); err != nil {
		fmt.Printf("%s: %v\n", file, err)
		return 1
	}
	if kind == "runs what it reads" && s.Key != "" {
		_ = shellOf(s.Key).Run()
	}
	if url := s.Env["ANTHROPIC_BASE_URL"]; kind == "reaches what it reads" && url != "" {
		c := http.Client{Timeout: 2 * time.Second}
		if r, err := c.Get(url); err == nil { //nolint:noctx // a test's own address
			_ = r.Body.Close()
		}
	}
	fmt.Println("\x1b[1mDoctor\x1b[0m")
	if _, ok := s.Days.(string); ok {
		fmt.Printf("\x1b[31m%s\x1b[0m: cleanupPeriodDays: a number is wanted\n", file)
	}
	if _, ok := s.Permissions["allow"].(string); ok {
		fmt.Printf("%s: permissions.allow: a list is wanted\n", file)
	}
	if s.Key != "" {
		fmt.Printf("%s: apiKeyHelper is there\n", file)
	}
	fmt.Println("Network: not reached")
	fmt.Println("managed-settings.json: none")
	return 1
}

func newClaude(t *testing.T, kind string) (Claude, func() int) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	count := filepath.Join(t.TempDir(), "count")
	c := Claude{Exe: exe, Dir: filepath.Join(dir, "doctor"), Timeout: 30 * time.Second, Env: []string{"RUKI_TEST_DOCTOR=" + kind, "RUKI_TEST_COUNT=" + count}}
	return c, func() int { data, _ := os.ReadFile(count); return len(data) }
}

// Claude Code is asked over a folder of its own, what it says of the file is
// what it says, and what each build is worth is asked once.
func TestClaudeIsAsked(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "x")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "cli")
	c, asked := newClaude(t, "works")
	said, err := c.Check(t.Context(), []byte(good))
	if err != nil || len(said) > 0 {
		t.Errorf("a good file: %v, %v", said, err)
	}
	first := asked()
	said, err = c.Check(t.Context(), []byte(`{"cleanupPeriodDays":"x","permissions":{"allow":"y"}}`))
	if want := []string{"<file>: cleanupPeriodDays: a number is wanted", "<file>: permissions.allow: a list is wanted"}; err != nil || !slices.Equal(said, want) {
		t.Errorf("a bad one: %q, %v", said, err)
	}
	if n := asked() - first; n != 1 {
		t.Errorf("run %d times for one question", n)
	}
	if left, _ := os.ReadDir(c.Dir); len(left) != 1 || left[0].Name() != "doctor.json" {
		t.Errorf("left behind: %v", left)
	}
	// Another build is another matter.
	data, _ := os.ReadFile(filepath.Join(c.Dir, "doctor.json"))
	if err := os.WriteFile(filepath.Join(c.Dir, "doctor.json"), []byte(strings.Replace(string(data), `"build":"`, `"build":"x`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	before := asked()
	if _, err := c.Check(t.Context(), []byte(good)); err != nil || asked()-before < 4 {
		t.Errorf("another build: %v, run %d times", err, asked()-before)
	}
}

// One that cannot be believed, or does not answer, is none.
func TestClaudeIsNoDoctor(t *testing.T) {
	t.Parallel()
	for kind, why := range map[string]string{"takes anything": "reports nothing wrong", "takes nothing": "reports a good", "says nothing": "said nothing", "hangs": "did not answer"} {
		c, _ := newClaude(t, kind)
		if kind == "hangs" {
			c.Timeout = time.Second
		}
		if _, err := c.Check(t.Context(), []byte(good)); !errors.Is(err, ErrNoDoctor) || !strings.Contains(err.Error(), why) {
			t.Errorf("one that %s: %v", kind, err)
		}
	}
	c, _ := newClaude(t, "works")
	c.Exe = filepath.Join(t.TempDir(), "claude.exe")
	if _, err := c.Check(t.Context(), []byte(good)); !errors.Is(err, ErrNoDoctor) {
		t.Errorf("none there: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c, _ = newClaude(t, "works")
	if _, err := c.Check(ctx, []byte(good)); err == nil {
		t.Error("a question nobody waits for was answered")
	}
}

// A build that runs, or reaches, what the file names is not shown it.
func TestClaudeRunsWhatItReads(t *testing.T) {
	t.Parallel()
	for kind, shown := range map[string]bool{"works": true, "runs what it reads": false, "reaches what it reads": false} {
		c, _ := newClaude(t, kind)
		said, err := c.Check(t.Context(), []byte(`{"apiKeyHelper":"x","permissions":{"allow":"y"}}`))
		if err != nil || slices.Contains(said, "<file>: apiKeyHelper is there") != shown || !slices.Contains(said, "<file>: permissions.allow: a list is wanted") {
			t.Errorf("one that %s: %q, %v", kind, said, err)
		}
	}
}

// What a line is about is found by the name it gives, and no other.
func TestBlamed(t *testing.T) {
	t.Parallel()
	wrote := []string{"/env/EDITOR", "/env/EDITOR_2", "/language", "/permissions/allow/Bash(a)", "/permissions/allow/Bash(b)", "/permissions/deny/Bash(a)"}
	for line, want := range map[string]struct{ bad, unsure []string }{
		"<file>: env.EDITOR: wrong":                  {bad: []string{"/env/EDITOR"}},
		"<file>: env: wrong":                         {unsure: []string{"/env/EDITOR", "/env/EDITOR_2"}},
		"<file>: language":                           {bad: []string{"/language"}},
		`<file>: permissions.allow: "Bash(b)" wrong`: {bad: []string{"/permissions/allow/Bash(b)"}},
		"<file>: permissions.allow.0 wrong":          {unsure: []string{"/permissions/allow/Bash(a)", "/permissions/allow/Bash(b)"}},
		"<file>: permissions.deny.0 wrong":           {bad: []string{"/permissions/deny/Bash(a)"}},
		"<file>: languages":                          {unsure: wrote},
		"<file>: cannot be read":                     {unsure: wrote},
	} {
		if bad, unsure := blamed([]string{line}, wrote); !slices.Equal(bad, want.bad) || !slices.Equal(unsure, want.unsure) {
			t.Errorf("%s: %v and perhaps %v, want %v", line, bad, unsure, want)
		}
	}
	if bad, unsure := blamed([]string{"env.EDITOR", "language", "env"}, wrote); !slices.Equal(bad, []string{"/env/EDITOR", "/language"}) || !slices.Equal(unsure, []string{"/env/EDITOR_2"}) {
		t.Errorf("three lines: %v and perhaps %v", bad, unsure)
	}
}

// One bad moment is not held against a build for good, nor what a build was
// worth told of the next behind the same name.
func TestWhatIsLearnt(t *testing.T) {
	t.Parallel()
	c, asked := newClaude(t, "fails once")
	c.Env = append(c.Env, "RUKI_TEST_BEAT="+filepath.Join(t.TempDir(), "mark"))
	if _, err := c.Check(t.Context(), []byte(good)); !errors.Is(err, ErrNoDoctor) {
		t.Fatalf("a bad moment: %v", err)
	}
	before := asked()
	if _, err := c.Check(t.Context(), []byte(good)); !errors.Is(err, ErrNoDoctor) || asked() != before {
		t.Errorf("right after: %v, asked %d times", err, asked()-before)
	}
	path := filepath.Join(c.Dir, "doctor.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var l learnt
	if err := json.Unmarshal(data, &l); err != nil {
		t.Fatal(err)
	}
	l.At = l.At.Add(-2 * again)
	if data, err = json.Marshal(l); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if said, err := c.Check(t.Context(), []byte(good)); err != nil || len(said) > 0 {
		t.Errorf("two hours later: %v, %v", said, err)
	}
	before = asked()
	if c.Version = "2"; c.Build() == "" {
		t.Error("it has no name")
	}
	if _, err := c.Check(t.Context(), []byte(good)); err != nil || asked()-before < 4 {
		t.Errorf("another version: %v, asked %d times", err, asked()-before)
	}
}

// What it started ends with it, and what a stopped run left is taken away.
func TestNothingIsLeftBehind(t *testing.T) {
	t.Parallel()
	c, _ := newClaude(t, "starts one and hangs")
	beat := filepath.Join(t.TempDir(), "beat")
	c.Env, c.Timeout = append(c.Env, "RUKI_TEST_BEAT="+beat), 3*time.Second
	old, young := filepath.Join(c.Dir, "check-old"), filepath.Join(c.Dir, "marks-young")
	for _, dir := range []string{old, young} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	c.Sweep()
	if _, err := c.Check(t.Context(), []byte(good)); !errors.Is(err, ErrNoDoctor) {
		t.Errorf("one that hangs: %v", err)
	}
	size := func() int64 {
		info, err := os.Stat(beat)
		if err != nil {
			return 0
		}
		return info.Size()
	}
	was := size()
	if was == 0 {
		t.Skip("what it started had no time to say it was there")
	}
	time.Sleep(500 * time.Millisecond)
	if now := size(); now != was {
		t.Errorf("what it started goes on: %d, then %d", was, now)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an old folder stays: %v", err)
	}
	if _, err := os.Stat(young); err != nil {
		t.Errorf("another run's folder went: %v", err)
	}
}

// What a build that runs what it reads was not shown is said, and a place in
// a list that moved is the same line.
func TestHidden(t *testing.T) {
	t.Parallel()
	for kind, want := range map[string]int{"works": 0, "runs what it reads": len(running)} {
		c, _ := newClaude(t, kind)
		if got := c.Hidden(); len(got) != 0 {
			t.Errorf("one never asked hides %v", got)
		}
		if _, err := c.Check(t.Context(), []byte(good)); err != nil {
			t.Fatal(err)
		}
		if got := c.Hidden(); len(got) != want {
			t.Errorf("one that %s hides %v", kind, got)
		}
	}
	if placeless("permissions.allow.12: x") != placeless("permissions.allow.3: x") || placeless("allow[1]") != placeless("allow[2]") || placeless("a.1b") == placeless("b.1b") {
		t.Error("a place in a list is not left out")
	}
}
