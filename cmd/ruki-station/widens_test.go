package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/hometoken"
)

func TestWhatARuleRuns(t *testing.T) {
	for rule, want := range map[string]string{
		"Bash(git push *)":               "git open",
		"Bash(npm run test:*)":           "npm open",
		"Bash(git status)":               "git",
		"Bash":                           "Bash open",
		"Bash(*)":                        "* open",
		"Bash(* install)":                "* open",
		"Bash(git * main)":               "git open",
		"WebSearch":                      "WebSearch open",
		"WebFetch(domain:go.dev)":        "WebFetch",
		"WebFetch(domain:*.example.com)": "WebFetch open",
		"Edit(/src/**/*.ts)":             "Edit open",
		`Bash("C:/Program Files/nodejs/node.exe" x)`: "node",
		"Bash(C:/tools/ruff.exe check)":              "ruff",
		"Bash(A_B=1 python -c ' *)":                  "python open",
		"PowerShell(Get-ChildItem -Force)":           "get-childitem",
		"mcp__exa__search":                           "mcp__exa__search open",
		"not a rule (":                               "not a rule ( open",
		"Bash(cd x && rm -rf build)":                 "cd several",
		"Bash(cat x | sh)":                           "cat several",
		"Bash(echo $(whoami))":                       "echo several",
		"PowerShell($x = 1; Remove-Item y)":          "$x several",
	} {
		program, open, several := ruleSaid(rule)
		got := program + map[bool]string{true: " open"}[open] + map[bool]string{true: " several"}[several]
		if got != want {
			t.Errorf("%s: %s, want %s", rule, got, want)
		}
	}
}

// What a yes to a profile's settings is a yes to is read with its text, but what
// looks like a credential, and nothing is asked of the remote for it nor changed.
func TestWhatWidensAProfileIsRead(t *testing.T) {
	p := newProfileAt(t)
	here, none, sentinel := filepath.ToSlash(t.TempDir()), "/no/such/folder-of-ours", hometoken.PosixSentinel
	if runtime.GOOS == "windows" {
		none, sentinel = "C:"+none, filepath.ToSlash(hometoken.Sentinel)
	}
	const token = "ghp_0123456789abcdefghijklmnopqrstuvwxyz"
	home := filepath.Join(p.home, "notes")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	long := "Changes of the project x" + strings.Repeat(", and of its parts", 20) + ", its production too"
	p.declare(`{"language":"es","env":{"HTTPS_PROXY":"http://proxy.example:8080","ANTHROPIC_BASE_URL":"https://x.example/kEy9/v1","ANTHROPIC_AUTH_TOKEN":"` + token + `","EDITOR":"vim"},"apiKeyHelper":"echo kEy9","enabledPlugins":{"a@b":true},
		"permissions":{"allow":["Bash(git push *)","Bash(git status)","Bash(git diff)","Bash(node x.js)","Bash(cd a && rm -rf b)","Bash(* install)","Bash(echo \u001b]0;title\u0007 *)","Bash(curl -H ` + token + `)","WebSearch"],"deny":["Read(x)"],"defaultMode":"acceptEdits","additionalDirectories":["` + here + `","` + none + `","` + sentinel + `/notes","` + sentinel + `/none"]},
		"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"node","args":["tell.js","--now"]},{"type":"command","command":"C:/tools/other.exe"}]}]},
		"extraKnownMarketplaces":{"b":{"source":{"source":"github","repo":"o/b"},"autoUpdate":true}},
		"autoMode":{"allow":["$defaults","` + long + `"],"soft_deny":["y"]}}`)
	root := filepath.Join(p.ruki, "config", "root", "profiles", "test", "settings.json")
	before := readAll(t, root)
	out, errs, code := p.cli(t, "config", "apply", "--profile", "test", "--widens")
	if code != 0 {
		t.Fatalf("%d %s", code, errs)
	}
	slashed := filepath.ToSlash(p.home)
	has(t, "--widens", out, "permissions.allow, done with no question (9)", "Those with a wildcard, or of a whole tool, which take in more than they name (5):\n",
		"  Bash(git push *)\n", "  Bash(* install)\n", "  WebSearch\n", "  (not shown: it looks like a secret)\n", "  Bash(echo ?]0;title? *)\n",
		"Those of several commands in one, each as it is written (1):\n  Bash(cd a && rm -rf b)\n",
		"Those of one command exactly, by the program that it begins with (3; --json has each):\n  git 2, node 1\n",
		"autoMode.allow (2):", "  "+long+"\n", "autoMode.soft_deny (1):",
		"permissions.additionalDirectories (4):", "  "+none+"  (a folder that is not on this machine)\n", "  "+here+"\n",
		"  "+slashed+"/notes\n", "  "+slashed+"/none  (a folder that is not on this machine)\n",
		"env (3):\n  ANTHROPIC_AUTH_TOKEN (not shown: it looks like a secret)\n  ANTHROPIC_BASE_URL=https://x.example/... (whole with --json, in your own terminal)\n  HTTPS_PROXY=http://proxy.example:8080\n",
		"apiKeyHelper=(said with --json, in your own terminal)\n",
		"enabledPlugins (1):\n  a@b\n", "hooks (1):\n  SessionStart: node tell.js --now; C:/tools/other.exe\n",
		"permissions (1):\n  defaultMode=acceptEdits\n", "extraKnownMarketplaces (1):\n  b={", "o/b")
	if strings.Contains(out, "kEy9") || strings.Contains(out, "\x1b") || strings.Contains(out, "RUKI-HOME") {
		t.Errorf("says what it should not: %s", out)
	}
	if strings.Contains(out, token) || strings.Contains(out, "EDITOR") || strings.Contains(out, "Read(x)") {
		t.Errorf("says more than it should: %s", out)
	}
	out, _, code = p.cli(t, "config", "apply", "--profile", "test", "--widens", "--json")
	var all []widenSaid
	if err := json.Unmarshal([]byte(out), &all); err != nil || code != 0 || len(all) != 24 || strings.Contains(out, token) {
		t.Errorf("--json has %d: %v", len(all), err)
	}
	if readAll(t, root) != before {
		t.Error("what is declared changed")
	}
	if _, err := os.Stat(p.file); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a settings file was made: %v", err)
	}
	if _, _, code := p.cli(t, "config", "apply", "--profile", "test", "--widens", "--preview"); code != 2 {
		t.Errorf("with --preview it ends with %d", code)
	}
}
