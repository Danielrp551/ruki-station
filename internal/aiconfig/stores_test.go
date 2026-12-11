package aiconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/link"
)

// The store of a shared folder is the folder most profiles use, the
// default's on a tie; each profile's own is said, none for a folder it lacks
// or a link to a folder that is gone.
func TestStoresAreWhatMostProfilesUse(t *testing.T) {
	home := t.TempDir()
	mk := func(rel string) string {
		t.Helper()
		p := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	put := func(rel string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, filepath.FromSlash(rel)), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mk(".claude")
	put(".claude/settings.json")
	for _, p := range []string{".claude-a", ".claude-b", ".claude-c"} {
		mk(p)
		put(p + "/settings.json")
	}
	// projects: the shared folder, which three profiles use, beats the
	// default's own.
	shared := mk(".claude-shared/projects")
	mk(".claude/projects")
	for _, p := range []string{".claude-a", ".claude-b", ".claude-c"} {
		if err := link.Dir(filepath.Join(home, p, "projects"), shared); err != nil {
			t.Fatal(err)
		}
	}
	// sessions: a tie of one each, the default's; b has none; c's is gone.
	sessions := mk(".claude/sessions")
	mk(".claude-a/sessions")
	gone := mk("gone")
	if err := link.Dir(filepath.Join(home, ".claude-c", "sessions"), gone); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	stores, err := Stores(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(stores) != len(Shared) {
		t.Fatalf("%d stores", len(stores))
	}
	real := func(p string) string {
		t.Helper()
		r, err := claudestate.RealPath(p)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Clean(r)
	}
	byName := map[string]Store{}
	for _, s := range stores {
		byName[s.Name] = s
	}
	p := byName["projects"]
	if p.Folder != real(shared) || p.Real[".claude"] != real(filepath.Join(home, ".claude", "projects")) || p.Real[".claude-b"] != real(shared) {
		t.Errorf("projects: %+v", p)
	}
	s := byName["sessions"]
	if s.Folder != real(sessions) || s.Real[".claude-a"] != real(filepath.Join(home, ".claude-a", "sessions")) || s.Real[".claude-b"] != "" || s.Real[".claude-c"] != "" {
		t.Errorf("sessions: %+v", s)
	}
	if k := byName["skills"]; k.Folder != "" || len(k.Real) != 4 || k.Real[".claude"] != "" {
		t.Errorf("skills, which no profile has: %+v", k)
	}
	if _, err := Stores(filepath.Join(home, "absent")); err == nil {
		t.Error("an absent home read")
	}
}

// laptopScript is the shape of the laptop's launcher scripts (2026-12-11).
const laptopScript = "@echo off\nsetlocal\nset \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\nset \"CLAUDE_CODE_PLUGIN_CACHE_DIR=\"\n\n" +
	"\"C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe\" -NoProfile -ExecutionPolicy Bypass -File \"C:\\Scripts\\Sync-ClaudePlugins.ps1\" -Action Sync\n" +
	"if errorlevel 1 echo [plugin-sync] ADVERTENCIA: Claude Work se abrira, pero la sincronizacion no termino correctamente. 1>&2\n\n" +
	"\"C:\\Users\\me\\.local\\bin\\claude.exe\" %*\nset \"CLAUDE_EXIT=%ERRORLEVEL%\"\nendlocal & exit /b %CLAUDE_EXIT%\n"

// A script is plain, one a launcher takes the place of, when it is a cmd
// script that only gives CLAUDE_CONFIG_DIR a value written out, or clears
// it, and starts Claude Code with its arguments alone; what the laptop's
// scripts do besides (Sync-ClaudePlugins, D14d-1) is allowed. Anything more
// is not plain (found by the independent review of the second commit).
func TestScriptProfile(t *testing.T) {
	home := t.TempDir()
	work := filepath.Join(home, ".claude-work")
	for _, c := range []struct {
		name, file, text, folder string
		plain                    bool
	}{
		{"the laptop's shape", "claude-work.bat", laptopScript, work, true},
		{"the laptop's shape, CRLF", "claude-work.bat", strings.ReplaceAll(laptopScript, "\n", "\r\n"), work, true},
		{"cleared, by path", "claude.cmd", "@echo off\r\nset \"CLAUDE_CONFIG_DIR=\"\r\n\"%USERPROFILE%\\.local\\bin\\claude.exe\" %*\r\n", "", true},
		{"set, by an unquoted path", "claude-work.bat", "@echo off\r\nset \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\nC:\\x\\claude.exe %*\r\n", work, true},
		{"set, by name, forward slashes", "claude-work.bat", "set CLAUDE_CONFIG_DIR=%USERPROFILE%/.claude-work\r\nclaude %*\r\n", work, true},
		{"set twice, the last counts", "claude-work.bat", "set CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-x\r\nset \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\nclaude.exe %*\r\n", work, true},
		{"a comment", "claude-work.bat", "rem the work profile\r\n:: by hand\r\nset \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\ncall claude %*\r\n", work, true},
		{"PowerShell, never plain", "claude-work.ps1", "$env:CLAUDE_CONFIG_DIR = \"$HOME\\.claude-work\"\r\n& claude.exe @args\r\n", "", false},
		{"PowerShell removing it, never plain", "claude.ps1", "Remove-Item Env:CLAUDE_CONFIG_DIR\r\n& \"$HOME\\.local\\bin\\claude.exe\" @args\r\n", "", false},
		{"a variable more", "claude-work.bat", "set \"ANTHROPIC_BASE_URL=https://proxy.example\"\r\nset \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\nclaude.exe %*\r\n", "", false},
		{"arguments more", "claude-work.bat", "set \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\n\"C:\\x\\claude.exe\" --model opus %*\r\n", "", false},
		{"the cache set, not cleared", "claude-work.bat", "set \"CLAUDE_CODE_PLUGIN_CACHE_DIR=C:\\cache\"\r\nset \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\nclaude.exe %*\r\n", "", false},
		{"claude.exe named, Node started", "claude-work.bat", "set \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\nif not exist \"C:\\x\\claude.exe\" echo missing\r\nnode C:\\tools\\wrapper.mjs %*\r\n", "", false},
		{"started twice", "claude-work.bat", "set \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\nclaude.exe %*\r\nclaude.exe %*\r\n", "", false},
		{"never started", "claude-work.bat", "set \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\n", "", false},
		{"a pipe after the warning", "claude-work.bat", "set \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\nif errorlevel 1 echo x | clip\r\nclaude.exe %*\r\n", "", false},
		{"another program after Sync", "claude-work.bat", "set \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\npowershell -File C:\\Scripts\\Sync-ClaudePlugins.ps1 & calc\r\nclaude.exe %*\r\n", "", false},
		{"computed", "claude-work.cmd", "set \"CLAUDE_CONFIG_DIR=%BASE%\\.claude-work\"\r\nclaude.exe %*\r\n", "", false},
		{"never named", "claude-codex.cmd", "@goto #_undefined_# 2>NUL || \"C:\\Program Files\\nodejs\\node.exe\" \"C:\\Scripts\\l.mjs\" %*\r\n", "", false},
		{"named, never given", "claude-x.cmd", "echo %CLAUDE_CONFIG_DIR%\r\nclaude.exe %*\r\n", "", false},
		{"another program", "claude-work.bat", "set \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\nopencode %*\r\n", "", false},
		{"commented out", "claude-work.bat", "rem set CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\r\nclaude.exe %*\r\n", "", false},
		{"another extension", "claude-work.txt", "set \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\nclaude.exe %*\r\n", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), c.file)
			if err := os.WriteFile(path, []byte(c.text), 0o600); err != nil {
				t.Fatal(err)
			}
			folder, plain := ScriptProfile(path, home)
			if folder != c.folder || plain != c.plain {
				t.Errorf("got %q %v, want %q %v", folder, plain, c.folder, c.plain)
			}
		})
	}
	if _, plain := ScriptProfile(filepath.Join(home, "absent.cmd"), home); plain {
		t.Error("an absent script is plain")
	}
}
