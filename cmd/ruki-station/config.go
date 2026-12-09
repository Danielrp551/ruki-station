package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
)

const configUsage = `
The AI tools' configuration (milestone 4; read only for now):
  ruki-station config status [--json]

config status says how Claude Code is set up on this machine: its profiles,
the folders they share, their settings, plugins and MCP servers (names, never
values that may be secrets), the launchers that start them (scripts in
C:\Scripts, on Windows), the skills, and configuration files that do not read.
It changes nothing.
`

// configLaunchers are the folders whose scripts may start Claude Code
// profiles, in PATH order; a test sets its own.
var configLaunchers = func() []string {
	if runtime.GOOS == "windows" {
		return []string{`C:\Scripts`}
	}
	return nil
}

func configRun(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "status" {
		return configStatus(args[1:], stdout, stderr)
	}
	fmt.Fprint(stderr, configUsage)
	return 2
}

// claudeExe is where the native install of Claude Code puts its binary: run
// by its absolute path, never by name (design, milestone 4, R12: a launcher
// earlier on the PATH clears CLAUDE_CONFIG_DIR).
func claudeExe(home string) string {
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(home, ".local", "bin", name)
}

// claudeVersion asks the binary its version, "" when it does not answer.
func claudeVersion(exe string) string {
	if _, err := os.Stat(exe); err != nil { //nolint:gosec // G703: Claude Code's own binary under this machine's home
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--version") //nolint:gosec // G204: Claude Code's own binary, by its absolute path
	// Not waited for past the timeout, whatever else holds its output open
	// (found by the independent review of 14a: a child doing so made it wait
	// for that child).
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return ""
	}
	return strings.TrimSuffix(strings.TrimSpace(string(out)), " (Claude Code)")
}

func configStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "say it as JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, "usage: ruki-station config status [--json]\n")
		return 2
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fail(stderr, err)
	}
	r, err := aiconfig.Inspect(home, configLaunchers())
	if err != nil {
		return fail(stderr, err)
	}
	exe := claudeExe(home)
	version := claudeVersion(exe)
	if *asJSON {
		out := struct {
			Claude    string `json:"claude"`
			ClaudeExe string `json:"claudeExe"`
			aiconfig.Report
		}{version, exe, r}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	sayConfig(stdout, r, version, exe)
	return 0
}

// sayConfig says a report for a person.
func sayConfig(w io.Writer, r aiconfig.Report, version, exe string) {
	switch version {
	case "":
		fmt.Fprintf(w, "Claude Code: not found at %s.\n", exe)
	default:
		fmt.Fprintf(w, "Claude Code %s (%s).\n", version, exe)
	}
	fmt.Fprintf(w, "\nProfiles (%d):\n", len(r.Profiles))
	for _, p := range r.Profiles {
		name := p.Name
		if p.Default {
			name += " (the default)"
		}
		var facts []string
		switch {
		case p.Settings.Err != "":
			facts = append(facts, "settings that do not read")
		case p.Settings.Found:
			facts = append(facts, fmt.Sprintf("settings %d keys", p.Settings.Keys))
		default:
			facts = append(facts, "no settings")
		}
		plugins := fmt.Sprintf("plugins %d enabled, %d installed at user scope", len(p.Plugins.Enabled), p.Plugins.UserScope)
		if n := len(p.Plugins.OtherScopes); n > 0 {
			plugins += fmt.Sprintf(" and %d at a project's or local scope", n)
		}
		facts = append(facts, plugins)
		if len(p.MCP) > 0 {
			facts = append(facts, fmt.Sprintf("MCP servers %d", len(p.MCP)))
		}
		fmt.Fprintf(w, "  %s: %s\n", name, strings.Join(facts, "; "))
		for _, l := range p.Launchers {
			fmt.Fprintf(w, "    started by %s\n", l)
		}
		if len(p.Launchers) == 0 {
			fmt.Fprintln(w, "    no launcher found that sets its folder")
		}
		if p.SyncScript {
			fmt.Fprintln(w, "    its launcher runs Sync-ClaudePlugins.ps1 before each start")
		}
		for _, warning := range p.Warnings {
			fmt.Fprintf(w, "    %s\n", warning)
		}
		if n := sum(p.Settings.Home); n > 0 {
			fmt.Fprintf(w, "    its settings name the home folder %d times (%s)\n", n, spellings(p.Settings.Home))
		}
		if len(p.Settings.SecretEnv) > 0 {
			fmt.Fprintf(w, "    env variables named as secrets in its settings: %s\n", strings.Join(p.Settings.SecretEnv, ", "))
		}
		if p.MCPSecrets > 0 {
			fmt.Fprintf(w, "    MCP env and headers entries that may hold secrets: %d\n", p.MCPSecrets)
		}
		if p.Plugins.RecordsErr != "" {
			fmt.Fprintf(w, "    its plugin records were not read: %s\n", p.Plugins.RecordsErr)
		}
		say := func(what string, ids []string) {
			if len(ids) > 0 {
				fmt.Fprintf(w, "    %s: %s\n", what, strings.Join(ids, ", "))
			}
		}
		say("enabled in its settings, installed at no user scope", p.Plugins.EnabledNotInstalled)
		say("installed at user scope, not enabled in its settings", p.Plugins.InstalledNotEnabled)
		say("installed at a project's or local scope", p.Plugins.OtherScopes)
		say("enabled with a value that is not true or false, taken as enabled", p.Plugins.NotBoolean)
	}
	fmt.Fprintf(w, "\nShared folders (%s):\n", strings.Join(aiconfig.Shared, ", "))
	for _, s := range r.Shares {
		folders := slices.Sorted(maps.Keys(s.Uses))
		switch {
		case len(folders) == 1 && len(s.Missing) == 0:
			fmt.Fprintf(w, "  %s: one folder for every profile, %s\n", s.Name, folders[0])
		default:
			fmt.Fprintf(w, "  %s:\n", s.Name)
			for _, f := range folders {
				fmt.Fprintf(w, "    %s: %s\n", f, strings.Join(s.Uses[f], ", "))
			}
			if len(s.Missing) > 0 {
				fmt.Fprintf(w, "    none: %s\n", strings.Join(s.Missing, ", "))
			}
			for _, b := range s.Broken {
				fmt.Fprintf(w, "    a link to a folder that is gone: %s\n", b)
			}
		}
	}
	sk := r.Skills
	fmt.Fprintf(w, "\nSkills: %d in %s, %d of them in the skills CLI's lock", sk.StoreSkills, sk.Store, sk.Locked)
	if sk.LockErr != "" {
		fmt.Fprintf(w, " (the lock was not read: %s)", sk.LockErr)
	}
	fmt.Fprintln(w, ".")
	if sk.Shared != "" {
		fmt.Fprintf(w, "  the profiles' skills folder, %s: %d links, %d folders", sk.Shared, sk.Links, sk.Copies)
		if len(sk.Stale) > 0 {
			fmt.Fprintf(w, ", %d of them copies of a skill the store holds too (a reinstall leaves them as they are)", len(sk.Stale))
		}
		fmt.Fprintln(w, ".")
	}
	if len(r.Damaged) > 0 {
		fmt.Fprintf(w, "\nConfiguration files that do not read (%d):\n", len(r.Damaged))
		for _, d := range r.Damaged {
			fmt.Fprintf(w, "  %s: %s\n", d.Path, d.Why)
		}
	}
	if len(r.Notes) > 0 {
		fmt.Fprintln(w, "\nNotes:")
		for _, n := range r.Notes {
			fmt.Fprintf(w, "  %s\n", n)
		}
	}
}

func sum(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

// spellings says counts by spelling, in a fixed order.
func spellings(m map[string]int) string {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	return strings.Join(parts, ", ")
}
