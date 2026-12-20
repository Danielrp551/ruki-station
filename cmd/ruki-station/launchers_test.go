package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/launch"
	"github.com/Danielrp551/ruki-station/internal/launchers"
	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
)

// config launchers, through the command line: the profiles the config group
// declares, previewed then made, in a folder of their own; what keeps them
// from being made is said, and nothing is made.
func TestConfigLaunchersThroughTheCommandLine(t *testing.T) {
	m := newMachine(t)
	put := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(m.home, ".claude-work", "settings.json"), "{}")
	for _, name := range []string{"projects", "sessions"} {
		store := filepath.Join(m.home, ".claude", name)
		if err := os.MkdirAll(store, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := link.Dir(filepath.Join(m.home, ".claude-work", name), store); err != nil {
			t.Fatal(err)
		}
	}
	base := t.TempDir()
	dir := filepath.Join(base, "launchers")
	source := filepath.Join(base, "station", "ruki-launch.exe")
	scripts := filepath.Join(base, "scripts")
	put(source, launchBuild(t))
	put(filepath.Join(m.home, ".local", "bin", "claude.exe"), "MZ the real one")
	put(filepath.Join(scripts, "claude-work.bat"), "@echo off\r\nset \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\nclaude.exe %*\r\n")
	oldDir, oldSource, oldSearches := launcherDir, launchSource, launcherSearches
	t.Cleanup(func() { launcherDir, launchSource, launcherSearches = oldDir, oldSource, oldSearches })
	launcherDir = func() (string, error) { return dir, nil }
	launchSource = func() (string, error) { return source, nil }
	launcherSearches = func() []launchers.Search {
		return []launchers.Search{{Label: "new terminals", Dirs: []string{scripts}, User: true}}
	}

	for _, args := range [][]string{{}, {"--preview", "--apply"}, {"--preview", "x"}, {"--claude", "x.exe"}, {"--renew", "--apply"}, {"--renew", "--claude", "x.exe"}} {
		if _, errs, code := m.cli(t, append([]string{"config", "launchers"}, args...)...); code != 2 || !strings.Contains(errs, "usage: ruki-station config launchers") {
			t.Errorf("launchers %v: %d %s", args, code, errs)
		}
	}
	if out, errs, code := m.cli(t, "config", "launchers", "--renew"); code != 0 || !strings.Contains(out, "There are no launchers") {
		t.Errorf("--renew with none, outside a config group: %d %s %s", code, out, errs)
	}
	if _, errs, code := m.cli(t, "config", "launchers", "--preview"); code != 1 || !strings.Contains(errs, "config group") {
		t.Errorf("outside a config group: %d %s", code, errs)
	}
	if _, errs, code := m.cli(t, "config", "init", "--remote", t.TempDir()); code != 0 {
		t.Fatal(errs)
	}
	if _, errs, code := m.cli(t, "config", "launchers", "--preview"); code != 1 || !strings.Contains(errs, "declares no profile for this machine") {
		t.Errorf("before adoption: %d %s", code, errs)
	}
	if _, errs, code := m.cli(t, "config", "adopt"); code != 0 {
		t.Fatal(errs)
	}

	out, errs, code := m.cli(t, "config", "launchers", "--preview")
	if code != 0 {
		t.Fatalf("preview: %d %s", code, errs)
	}
	for _, want := range []string{"Launchers in " + dir, "nothing is changed",
		"Each starts " + filepath.Join(m.home, ".local", "bin", "claude.exe") + " and is a copy of " + source,
		"claude           default    program new     .launch new     CLAUDE_CONFIG_DIR removed (the default profile)",
		"claude-work      work       program new     .launch new     CLAUDE_CONFIG_DIR=" + filepath.Join(m.home, ".claude-work"),
		"Each clears CLAUDE_CODE_PLUGIN_CACHE_DIR",
		"new terminals: cmd, PowerShell " + filepath.Join(scripts, "claude-work.bat") + "; Git Bash, Node and Python nothing",
		"The folder is not in the user PATH.", "$d = '" + dir + "'", "-Type ExpandString",
		"Once it is first, the launchers come before: " + filepath.Join(scripts, "claude-work.bat") + "."} {
		if !strings.Contains(out, want) {
			t.Errorf("the preview lacks %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("the preview made the folder")
	}

	// One apply at a time.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := lockfile.Acquire(filepath.Join(dir, launchers.LockName))
	if err != nil {
		t.Fatal(err)
	}
	if _, errs, code := m.cli(t, "config", "launchers", "--apply"); code != 1 || !strings.Contains(errs, "another config launchers --apply is running") {
		t.Errorf("while another applies: %d %s", code, errs)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	out, errs, code = m.cli(t, "config", "launchers", "--apply")
	if code != 0 || !strings.Contains(out, "Wrote the program of: claude, claude-work.") || !strings.Contains(out, "Wrote the .launch of: claude, claude-work.") ||
		!strings.Contains(out, "$env:"+launch.ExplainVar+" = '1'; & '"+filepath.Join(dir, "claude.exe")+"'") {
		t.Fatalf("apply: %d %s\n%s", code, errs, out)
	}
	f, err := launch.Read(filepath.Join(dir, "claude-work"+launch.Ext))
	if err != nil || f.ConfigDir != filepath.Join(m.home, ".claude-work") || f.Program != filepath.Join(m.home, ".local", "bin", "claude.exe") {
		t.Errorf("claude-work.launch: %+v %v", f, err)
	}
	if out, _, code := m.cli(t, "config", "launchers", "--apply"); code != 0 || !strings.Contains(out, "Every launcher was already as it should be.") {
		t.Errorf("apply again: %d\n%s", code, out)
	}

	if out, _, code := m.cli(t, "config", "launchers", "--renew"); code != 0 || !strings.Contains(out, "of this release already") {
		t.Errorf("--renew with nothing new: %d\n%s", code, out)
	}

	// Another real program, named relative to the working folder.
	t.Chdir(m.home)
	put(filepath.Join(m.home, "bin", "claude.exe"), "MZ another real one")
	out, _, code = m.cli(t, "config", "launchers", "--apply", "--claude", filepath.Join("bin", "claude.exe"))
	if code != 0 || !strings.Contains(out, "program same    .launch changed") || strings.Contains(out, "Wrote the program of") {
		t.Errorf("another program: %d\n%s", code, out)
	}
	if f, err := launch.Read(filepath.Join(dir, "claude"+launch.Ext)); err != nil || f.Program != filepath.Join(m.home, "bin", "claude.exe") {
		t.Errorf("claude.launch: %+v %v", f, err)
	}

	// A file Ruki did not make: said, and nothing made.
	put(filepath.Join(dir, "notes.txt"), "mine")
	out, errs, code = m.cli(t, "config", "launchers", "--apply")
	if code != 1 || !strings.Contains(errs, "nothing was made") || !strings.Contains(out, "Files in the folder Ruki did not make, never touched:\n  "+filepath.Join(dir, "notes.txt")) {
		t.Errorf("a foreign file: %d %s\n%s", code, errs, out)
	}
	if _, _, code := m.cli(t, "config", "launchers", "--preview"); code != 0 {
		t.Errorf("a preview with a problem: %d", code)
	}
}

var (
	launchOnce  sync.Once
	launchBytes []byte
	launchErr   error
)

// launchBuild is a Windows build of ruki-launch, made once, as a release
// makes it: config launchers copies nothing else.
func launchBuild(t *testing.T) string {
	t.Helper()
	launchOnce.Do(func() {
		out := filepath.Join(os.TempDir(), "ruki-station-test-launch-"+strings.ReplaceAll(t.Name(), "/", "-")+".exe")
		build := exec.CommandContext(context.Background(), "go", "build", "-trimpath", "-ldflags", "-s -w", "-o", out, "github.com/Danielrp551/ruki-station/cmd/ruki-launch")
		build.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
		if b, err := build.CombinedOutput(); err != nil {
			launchErr = err
			launchBytes = b
			return
		}
		launchBytes, launchErr = os.ReadFile(out)
		_ = os.Remove(out)
	})
	if launchErr != nil {
		t.Fatalf("building ruki-launch: %v\n%s", launchErr, launchBytes)
	}
	return string(launchBytes)
}

// PATHEXT is read as cmd reads it: lower case, with their dots, once each;
// none gives Windows' own.
func TestPathExts(t *testing.T) {
	t.Setenv("PATHEXT", ".COM;.EXE;;.exe; .BAT ;cmd")
	if got := pathExts(); !slices.Equal(got, []string{".com", ".exe", ".bat"}) {
		t.Errorf("got %v", got)
	}
	t.Setenv("PATHEXT", "")
	if got := pathExts(); !slices.Equal(got, []string{".com", ".exe", ".bat", ".cmd"}) {
		t.Errorf("none gives %v", got)
	}
}

// A path is quoted for PowerShell whatever quotes it holds: each of the
// four characters PowerShell takes for a single quote is doubled.
func TestPSQuote(t *testing.T) {
	if got := psQuote("C:\\Users\\D\u2019Angelo O'Brien\u2018\u201a\u201b"); got != "'C:\\Users\\D\u2019\u2019Angelo O''Brien\u2018\u2018\u201a\u201a\u201b\u201b'" {
		t.Errorf("got %s", got)
	}
}

// What each shell runs is said, the shells that run one command together.
func TestSayRuns(t *testing.T) {
	if got := sayRuns([]string{"a", "a", "", ""}); got != "cmd, PowerShell a; Git Bash, Node and Python nothing" {
		t.Errorf("got %q", got)
	}
	if got := sayRuns([]string{"a", "b", "a", "a"}); got != "cmd, Git Bash, Node and Python a; PowerShell b" {
		t.Errorf("got %q", got)
	}
}
