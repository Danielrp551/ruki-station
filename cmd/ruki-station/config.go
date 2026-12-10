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
The AI tools' configuration (milestone 4):
  ruki-station config inspect [--json]
  ruki-station config adopt --preview [--json] [--out <new folder>]

The config group keeps the declarations of that configuration the same on
every machine, in a group of its own beside memory's and the workspace's,
through a remote of its own: another folder, or another prefix of the
bucket. Its root is fixed, the root folder in this program's config folder,
and never named; its commands are the workspace's, after "config":

  ruki-station config init    --remote <remote>   on the first machine
  ruki-station config request --remote <remote>   on each other machine
  ruki-station config enroll  [<machine> --fingerprint <fingerprint>]
  ruki-station config join    --fingerprint <fingerprint> --group <group code>
  ruki-station config preview [--verbose] [--deep] [caps]
  ruki-station config sync    [--approve <code>] [--every <duration>] [--log <file>] [--unattended] [--verbose] [--deep] [lets] [caps]
  ruki-station config status
  ruki-station config mark    [--force]
  ruki-station config leave   [--remove <machine>]... [--note <text>] [--offline]
  ruki-station config versions <path>
  ruki-station config restore  <path> <id> [--to <file>] | --held [<folder>] | --deleted <folder>

The settings files of the root (each profile's and machine's settings.json
and local.json, the shared layer, profile.json, mcp.json and the skills'
lists) are declarations: two machines' changes to one merge setting by
setting, and a setting changed both ways is kept in the file as a conflict,
with every value, applied nowhere until a person resolves it; each cycle and
config status say which files hold one. A declaration edited by hand goes as
the group writes them: an edit of a setting in conflict is its resolution.
One that does not read as a declaration is held, said, until mended. Files
carried as files, under files/, travel as they are. leave moves the root
aside with the group's state. The workspace's help says the rest: approval,
caps, lets, marks.

config inspect says how Claude Code is set up on this machine: its profiles,
the folders they share, their settings, plugins and MCP servers (names, never
values that may be secrets), the launchers that start them (scripts in
C:\Scripts, on Windows), the skills, and configuration files that do not read.
It changes nothing.

config adopt --preview proposes the declarations milestone 4 would carry from
this machine's profiles: each profile's own settings, the keys each machine
keeps for itself (model, effort, theme...), its MCP servers, its files; the
home folder written as Z:\RUKI-HOME in each spelling it had; secrets taken
out and named, never shown; the shared layer empty, with the keys that could
be promoted to it; the skills to reinstall or carry. It changes nothing;
--out writes the proposal into a new folder, to read.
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
	if len(args) > 0 {
		switch args[0] {
		case "inspect":
			return configInspect(args[1:], stdout, stderr)
		case "adopt":
			return configAdopt(args[1:], stdout, stderr)
		}
		if code, ok := rootedRun(configCmd, args, stdout, stderr); ok {
			return code
		}
	}
	fmt.Fprint(stderr, configUsage)
	return 2
}

// configAdopt shows the declarations milestone 4 would take from this
// machine's profiles; publishing them is a later step (design, 14c), so
// only --preview is taken.
func configAdopt(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config adopt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	preview := fs.Bool("preview", false, "show the proposal, changing nothing")
	asJSON := fs.Bool("json", false, "say it as JSON")
	out := fs.String("out", "", "write the proposal into this new folder, to read")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || !*preview {
		fmt.Fprint(stderr, "usage: ruki-station config adopt --preview [--json] [--out <new folder>]\n(adopting for good comes in a later step; --preview changes nothing)\n")
		return 2
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fail(stderr, err)
	}
	if *out != "" {
		abs, err := filepath.Abs(*out)
		if err != nil {
			return fail(stderr, err)
		}
		// Never into a folder Claude Code reads, however the path reaches it.
		if err := aiconfig.Guarded(home, abs); err != nil {
			fmt.Fprintf(stderr, "ruki-station: %v; name a local folder of its own\n", err)
			return 2
		}
		*out = abs
	}
	d, err := aiconfig.Adopt(home)
	if err != nil {
		return fail(stderr, err)
	}
	if *out != "" {
		if err := aiconfig.WriteTree(d, *out); err != nil {
			return fail(stderr, err)
		}
	}
	if *asJSON {
		if err := aiconfig.Encode(stdout, d); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	sayAdopt(stdout, d, *out)
	return 0
}

// sayAdopt says a proposal for a person: names and counts, never a value.
func sayAdopt(w io.Writer, d aiconfig.Declarations, out string) {
	fmt.Fprintf(w, "Declarations proposed from this machine's %d Claude Code profiles; nothing is changed.\n", len(d.Profiles))
	if out != "" {
		fmt.Fprintf(w, "Written to %s, to read.\n", out)
	}
	fmt.Fprintf(w, "\nThe global layer, read by every profile: %s\n", filesSaid(d.Global))
	fmt.Fprintln(w, "The shared layer: empty; keys you could promote to it, one value in every profile:")
	if len(d.Candidates) == 0 {
		fmt.Fprintln(w, "  none")
	} else {
		fmt.Fprintf(w, "  %s\n", strings.Join(d.Candidates, ", "))
	}
	for _, p := range d.Profiles {
		name := p.Name
		if p.Default {
			name += " (the default)"
		}
		fmt.Fprintf(w, "\n%s, its launcher %q:\n", name, p.Launcher)
		fmt.Fprintf(w, "  its own settings: %s\n", keysSaid(p.Settings))
		fmt.Fprintf(w, "  kept by each machine: %s\n", keysSaid(p.Machine))
		if len(p.Local)+len(p.LocalMachine) > 0 {
			fmt.Fprintf(w, "  settings.local.json: %s; kept by each machine: %s\n", keysSaid(p.Local), keysSaid(p.LocalMachine))
		}
		if n := sum(p.Tokens); n > 0 {
			fmt.Fprintf(w, "  the home folder, %d references, written as %s (%s)\n", n, aiconfig.Sentinel, spellings(p.Tokens))
		}
		if len(p.MCP) > 0 {
			fmt.Fprintf(w, "  MCP servers: %s\n", keysSaid(p.MCP))
		}
		for _, s := range p.Secrets {
			fmt.Fprintf(w, "  secret taken out: %s, set by its launcher as %s\n", s.Where, s.Var)
		}
		fmt.Fprintf(w, "  linked to the shared folders: %s\n", listSaid(p.Shared))
		if len(p.NotShared) > 0 {
			fmt.Fprintf(w, "  not yet shared as decided (M4-1): %s\n", listSaid(p.NotShared))
		}
		for _, l := range slices.Sorted(maps.Keys(p.Links)) {
			fmt.Fprintf(w, "  also a link: %s to %s\n", l, p.Links[l])
		}
		fmt.Fprintf(w, "  files: %s\n", filesSaid(p.Files))
	}
	sk := d.Skills
	fmt.Fprintf(w, "\nSkills: %d to reinstall from the skills CLI's lock, %d git clones", len(sk.Locked), len(sk.Clones))
	for _, name := range slices.Sorted(maps.Keys(sk.Clones)) {
		fmt.Fprintf(w, "\n  %s, from %s", name, sk.Clones[name])
	}
	fmt.Fprintf(w, "\n  %d others carried as files: %s\n", len(sk.HandMade), filesSaid(sk.HandMade))
	if len(sk.Left) > 0 {
		fmt.Fprintf(w, "  left out: %s (the account's own)\n", strings.Join(sk.Left, ", "))
	}
	if len(d.Warnings) > 0 {
		fmt.Fprintln(w, "\nWarnings:")
		for _, warning := range d.Warnings {
			fmt.Fprintf(w, "  %s\n", warning)
		}
	}
	if len(d.Blocking) > 0 {
		fmt.Fprintln(w, "\nTo settle before these declarations can be published:")
		for _, b := range d.Blocking {
			fmt.Fprintf(w, "  %s\n", b)
		}
	}
}

func keysSaid[V any](m map[string]V) string {
	if len(m) == 0 {
		return "none"
	}
	return fmt.Sprintf("%d (%s)", len(m), strings.Join(slices.Sorted(maps.Keys(m)), ", "))
}

func listSaid(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}

// filesSaid says files by count and bytes, and names up to five.
func filesSaid(files []aiconfig.File) string {
	if len(files) == 0 {
		return "none"
	}
	var size int64
	var names []string
	for i, f := range files {
		size += f.Size
		if i < 5 {
			names = append(names, f.Path)
		}
	}
	more := ""
	if len(files) > 5 {
		more = fmt.Sprintf(" and %d more", len(files)-5)
	}
	return fmt.Sprintf("%d (%s), %s%s", len(files), sizeOf(size), strings.Join(names, ", "), more)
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

func configInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "say it as JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, "usage: ruki-station config inspect [--json]\n")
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
