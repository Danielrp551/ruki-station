package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMain lets the test binary act as a fake claude for claudeVersion:
// RUKI_FAKE_CLAUDE=version says a version; =hang says it and leaves a child
// holding its output open, as a process it started may.
func TestMain(m *testing.M) {
	switch os.Getenv("RUKI_FAKE_CLAUDE") {
	case "version":
		fmt.Println("9.9.9 (Claude Code)")
		os.Exit(0)
	case "hang":
		child := exec.CommandContext(context.Background(), os.Args[0]) //nolint:gosec // G204: the test binary itself
		child.Env = append(os.Environ(), "RUKI_FAKE_CLAUDE=sleep")
		child.Stdout = os.Stdout
		if err := child.Start(); err != nil {
			os.Exit(3)
		}
		fmt.Println("9.9.9 (Claude Code)")
		os.Exit(0)
	case "sleep":
		time.Sleep(15 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// claudeVersion says the version without Claude Code's own name, and does
// not wait past its timeout for a child that holds the output open (found by
// the independent review of 14a: it waited for that child).
func TestClaudeVersionDoesNotWaitForItsChildren(t *testing.T) {
	t.Setenv("RUKI_FAKE_CLAUDE", "version")
	if v := claudeVersion(os.Args[0]); v != "9.9.9" {
		t.Errorf("version %q", v)
	}
	t.Setenv("RUKI_FAKE_CLAUDE", "hang")
	start := time.Now()
	v := claudeVersion(os.Args[0])
	if took := time.Since(start); took > 10*time.Second || v != "9.9.9" {
		t.Errorf("version %q after %v", v, took)
	}
	if v := claudeVersion(filepath.Join(t.TempDir(), "absent.exe")); v != "" {
		t.Errorf("an absent binary's version %q", v)
	}
}

// config inspect says a machine's profiles, launchers and what does not read,
// for a person and as JSON, and changes nothing.
func TestConfigStatusSaysTheSetUp(t *testing.T) {
	m := newMachine(t)
	write := func(rel, text string) {
		t.Helper()
		path := filepath.Join(m.home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".claude/settings.json", `{"model": "opus", "env": {"A_TOKEN": "do-not-show"}}`)
	write(".claude-mini/settings.json", `{}`)
	write(".codex/config.toml", string(make([]byte, 10)))
	write("bin/claude.cmd", "@echo off\r\nset \"CLAUDE_CONFIG_DIR=\"\r\nC:\\Scripts\\Sync-ClaudePlugins.ps1\r\nclaude.exe %*\r\n")
	write("bin/claude-mini.bat", "@echo off\r\nset CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-mini\r\nclaude %*\r\n")
	bin := filepath.Join(m.home, "bin")
	was := configLaunchers
	configLaunchers = func() []string { return []string{bin} }
	t.Cleanup(func() { configLaunchers = was })

	before := snapshot(t, m.home)
	out, errs, code := m.cli(t, "config", "inspect")
	if code != 0 {
		t.Fatalf("config inspect: %d %s", code, errs)
	}
	for _, want := range []string{"Claude Code: not found at ", "Profiles (2):", ".claude (the default): settings 2 keys; plugins 0 enabled, 0 installed at user scope",
		"started by " + filepath.Join(bin, "claude.cmd"), "its launcher runs Sync-ClaudePlugins.ps1 before each start",
		"env variables named as secrets in its settings: A_TOKEN", "runs claude by name, which is " + filepath.Join(bin, "claude.cmd"),
		"config.toml: it is 10 bytes, all zero"} {
		if !strings.Contains(out, want) {
			t.Errorf("config inspect lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "do-not-show") {
		t.Error("a secret value was said")
	}
	out, _, code = m.cli(t, "config", "inspect", "--json")
	var r struct {
		Claude   string `json:"claude"`
		Profiles []struct {
			Name     string   `json:"name"`
			Warnings []string `json:"warnings"`
		} `json:"profiles"`
		ProjectsSplit bool `json:"projectsSplit"`
		Damaged       []struct {
			Path, Why string
		} `json:"damaged"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &r) != nil || len(r.Profiles) != 2 || len(r.Damaged) != 1 || r.ProjectsSplit {
		t.Errorf("config inspect --json: %d\n%s", code, out)
	}
	if after := snapshot(t, m.home); after != before {
		t.Errorf("config inspect changed the home:\n%s\n%s", before, after)
	}
	if _, errs, code := m.cli(t, "config"); code != 2 || !strings.Contains(errs, "ruki-station config inspect") {
		t.Errorf("config with no verb: %d %s", code, errs)
	}
	if _, errs, _ := m.cli(t, "no-such-command"); !strings.Contains(errs, "ruki-station config inspect") {
		t.Errorf("an unknown command's usage leaves config out:\n%s", errs)
	}
}

// snapshot lists every path under root with its size.
func snapshot(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		b.WriteString(rel)
		if !info.IsDir() {
			b.WriteString(" " + strings.Repeat("#", int(min(info.Size(), 64))))
		}
		b.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// config adopt takes only --preview, says the proposal without a secret's
// value, writes --out only into a folder of its own, and changes nothing
// else.
func TestConfigAdoptPreviews(t *testing.T) {
	m := newMachine(t)
	write := func(rel, text string) {
		t.Helper()
		path := filepath.Join(m.home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".claude/settings.json", `{"model": "opus", "language": "es", "env": {"A_TOKEN": "do-not-show"}}`)
	write(".claude-x/settings.json", `{"language": "es", "permissions": {"deny": ["Bash(curl -H 'x-api-key: Ab3dEf9hIjKlMn' x)"]}}`)
	before := snapshot(t, m.home)
	if _, errs, code := m.cli(t, "config", "adopt"); code != 2 || !strings.Contains(errs, "--preview changes nothing") {
		t.Errorf("adopt without --preview: %d %s", code, errs)
	}
	out, errs, code := m.cli(t, "config", "adopt", "--preview")
	if code != 0 {
		t.Fatalf("adopt --preview: %d %s", code, errs)
	}
	for _, want := range []string{"Declarations proposed from this machine's 2 Claude Code profiles; nothing is changed.",
		"keys you could promote to it, one value in every profile:\n  language", "kept by each machine: 1 (model)",
		"secret taken out: settings.json env A_TOKEN, set by its launcher as A_TOKEN", `.claude-x, its launcher "claude-x"`,
		"To settle before these declarations can be published:\n  .claude-x: settings.json permissions.deny"} {
		if !strings.Contains(out, want) {
			t.Errorf("adopt --preview lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "do-not-show") || strings.Contains(out, "Ab3dEf9hIjKlMn") {
		t.Error("a secret value was said")
	}
	if _, errs, code := m.cli(t, "config", "adopt", "--preview", "--out", filepath.Join(m.home, ".claude-x", "proposal")); code != 2 || !strings.Contains(errs, "which Claude Code reads") {
		t.Errorf("--out into a profile: %d %s", code, errs)
	}
	if after := snapshot(t, m.home); after != before {
		t.Errorf("adopt --preview changed the home:\n%s\n%s", before, after)
	}
	proposal := filepath.Join(t.TempDir(), "proposal")
	if _, errs, code := m.cli(t, "config", "adopt", "--preview", "--out", proposal); code != 0 {
		t.Fatalf("--out: %d %s", code, errs)
	}
	data, err := os.ReadFile(filepath.Join(proposal, "profiles", ".claude", "secrets.json"))
	if err != nil || !strings.Contains(string(data), "A_TOKEN") || strings.Contains(string(data), "do-not-show") {
		t.Errorf("secrets.json: %s, %v", data, err)
	}
	out, _, code = m.cli(t, "config", "adopt", "--preview", "--json")
	var d struct {
		Profiles []struct {
			Name string `json:"name"`
		} `json:"profiles"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &d) != nil || len(d.Profiles) != 2 || strings.Contains(out, "do-not-show") {
		t.Errorf("adopt --preview --json: %d\n%s", code, out)
	}
}
