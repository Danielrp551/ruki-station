// Package aiconfig reads how the AI coding tools are set up on a machine
// (milestone 4): Claude Code's profiles, the folders they share, their
// settings, plugins and MCP servers, the launchers that start them, the
// skills, and configuration files that are damaged. It says what a person
// should know before anything is carried between machines.
//
// Everything here reads. Nothing writes. It never reads a credentials file,
// and of a setting or a server it says key names, never a value that may be
// a secret.
package aiconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/mcpkey"
	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// Shared are the folders every Claude Code profile shares with the others
// (design, milestone 4, decision M4-1): projects (memory and transcripts,
// which memory's synchronization reads), the sessions registry (through which
// sessions of different profiles find each other), skills, and the history a
// session resumed from another profile needs.
var Shared = []string{"projects", "sessions", "skills", "file-history", "session-env", "shell-snapshots", "tasks"}

// maxFile is the most bytes read of a settings or records file; maxState of
// a state file (.claude.json), which a long project history grows to
// megabytes; maxLauncher of a launcher script.
const (
	maxFile     = 8 << 20
	maxState    = 64 << 20
	maxLauncher = 64 << 10
)

// Report is what Inspect found.
type Report struct {
	// Home is the home folder read.
	Home string `json:"home"`
	// Profiles are Claude Code's profiles, the default first.
	Profiles []Profile `json:"profiles"`
	// Shares says, for each folder of Shared, which real folder each profile
	// uses.
	Shares []Share `json:"shares"`
	// ProjectsSplit is set when the profiles use more than one projects
	// folder: memory in both is not synchronized, and milestone 4's later
	// steps refuse such a layout (design, R1).
	ProjectsSplit bool `json:"projectsSplit"`
	// Skills is the skills store and the folder the profiles share.
	Skills Skills `json:"skills"`
	// Damaged are configuration files that do not read: all zeros, empty,
	// or not what their format says.
	Damaged []Damaged `json:"damaged"`
	// Notes are what a person should know.
	Notes []string `json:"notes"`
}

// Profile is one Claude Code profile as found.
type Profile struct {
	Name      string `json:"name"`
	ConfigDir string `json:"configDir"`
	// Default is the profile started with CLAUDE_CONFIG_DIR unset.
	Default bool `json:"default"`
	// Settings is its user settings.json.
	Settings Settings `json:"settings"`
	Plugins  Plugins  `json:"plugins"`
	// MCP are the names of its user-scope MCP servers; MCPSecrets how many
	// of their env and headers entries are named as secrets or are headers.
	MCP        []string `json:"mcp"`
	MCPSecrets int      `json:"mcpSecrets"`
	// Launchers are the files that start it; SyncScript is set when one of
	// them runs Sync-ClaudePlugins.ps1 first.
	Launchers  []string `json:"launchers"`
	SyncScript bool     `json:"syncScript"`
	// Warnings are what may not be as it looks: a launcher that starts
	// another profile, a server entry that does not read.
	Warnings []string `json:"warnings"`
}

// Settings is what a settings.json holds, as names and counts.
type Settings struct {
	// Found is set when the profile has a settings.json; Err says why it
	// does not read.
	Found bool   `json:"found"`
	Err   string `json:"err,omitempty"`
	Keys  int    `json:"keys"`
	// Home counts the references to the home folder, per spelling.
	Home map[string]int `json:"home"`
	// SecretEnv are the names of env variables named as secrets.
	SecretEnv []string `json:"secretEnv"`
}

// Plugins compares what a profile's settings enable with what it has
// installed.
type Plugins struct {
	Enabled      []string `json:"enabled"`
	Marketplaces []string `json:"marketplaces"`
	// Installed are the installed plugins by id, each install with its scope,
	// version and commit; UserScope how many ids are installed at user scope.
	Installed map[string][]Install `json:"installed"`
	UserScope int                  `json:"userScope"`
	// EnabledNotInstalled are enabled in settings and installed at no user
	// scope; InstalledNotEnabled the reverse; OtherScopes the installs at
	// project or local scope, tied to one project's path. They are compared
	// only when both the settings and the records read.
	EnabledNotInstalled []string `json:"enabledNotInstalled"`
	InstalledNotEnabled []string `json:"installedNotEnabled"`
	OtherScopes         []string `json:"otherScopes"`
	// NotBoolean are enabledPlugins entries whose value is not true or
	// false, taken as enabled.
	NotBoolean []string `json:"notBoolean"`
	// RecordsErr says why the install records were not read.
	RecordsErr string `json:"recordsErr,omitempty"`
}

// Install is one install of a plugin.
type Install struct {
	Scope   string `json:"scope"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

// Share is one shared folder across the profiles.
type Share struct {
	Name string `json:"name"`
	// Uses maps each real folder to the profiles that use it; Missing are
	// the profiles that have none; Broken the entries that are links to a
	// folder that is gone.
	Uses    map[string][]string `json:"uses"`
	Missing []string            `json:"missing"`
	Broken  []string            `json:"broken"`
}

// Skills is the skills store and the shared skills folder.
type Skills struct {
	// Store is ~/.agents/skills; StoreSkills how many skills it holds.
	Store       string `json:"store"`
	StoreSkills int    `json:"storeSkills"`
	// Locked is how many the skills CLI's lock records; LockErr why it was
	// not read.
	Locked  int    `json:"locked"`
	LockErr string `json:"lockErr,omitempty"`
	// Shared is the real folder the profiles' skills entry points to; Links
	// and Copies what it holds; Stale the copies of a skill the store holds
	// too, which a reinstall of the store leaves behind.
	Shared string   `json:"shared"`
	Links  int      `json:"links"`
	Copies int      `json:"copies"`
	Stale  []string `json:"stale"`
}

// Damaged is a configuration file that does not read.
type Damaged struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

// Inspect reads the AI tools' setup under home. launchers are the folders
// whose scripts may start Claude Code profiles, in the order they come on
// the PATH.
func Inspect(home string, launchers []string) (Report, error) {
	r := Report{Home: home}
	found, err := claudestate.Profiles(home)
	if err != nil {
		return r, err
	}
	// Profiles comes sorted by name, which puts the default first: ".claude"
	// is a prefix of every other profile's name.
	for _, p := range found {
		r.Profiles = append(r.Profiles, inspectProfile(home, p, &r))
	}
	sayLaunchers(home, launchers, r.Profiles)
	r.Shares = shares(r.Profiles)
	for _, s := range r.Shares {
		for _, b := range s.Broken {
			r.Damaged = append(r.Damaged, Damaged{Path: b, Why: "a link to a folder that is gone"})
		}
		without := len(s.Missing) + len(s.Broken)
		if len(s.Uses) > 1 || without > 0 && without < len(r.Profiles) {
			r.Notes = append(r.Notes, s.Name+" is not one folder for every profile")
		}
		if s.Name == "projects" && len(s.Uses) > 1 {
			r.ProjectsSplit = true
			r.Notes = append(r.Notes, "the profiles use more than one projects folder: memory in both is not synchronized")
		}
	}
	r.Skills = inspectSkills(home, r.Profiles, &r)
	codex := filepath.Join(home, ".codex", "config.toml")
	if why := damage(codex, maxFile, false); why != "" {
		r.Damaged = append(r.Damaged, Damaged{Path: codex, Why: why})
	}
	// OpenCode reads its configuration as JSON with comments: only checked
	// for zeros here.
	opencode := filepath.Join(home, ".config", "opencode", "opencode.json")
	if why := damage(opencode, maxFile, false); why != "" {
		r.Damaged = append(r.Damaged, Damaged{Path: opencode, Why: why})
	}
	return r, nil
}

// inspectProfile reads one profile.
func inspectProfile(home string, p claudestate.Profile, r *Report) Profile {
	out := Profile{Name: p.Name, ConfigDir: p.ConfigDir, Default: p.Name == ".claude"}
	settingsFile := filepath.Join(p.ConfigDir, "settings.json")
	settings, why := readJSON(settingsFile, maxFile)
	switch {
	case why == "missing":
	case why != "":
		out.Settings = Settings{Found: true, Err: why}
		r.Damaged = append(r.Damaged, Damaged{Path: settingsFile, Why: why})
	default:
		out.Settings = settingsOf(home, settings)
	}
	out.Plugins = pluginsOf(p.ConfigDir, settings, out.Settings.Err == "", r)
	state, why := readJSON(p.StateFile, maxState)
	switch {
	case why == "missing":
	case why != "":
		r.Damaged = append(r.Damaged, Damaged{Path: p.StateFile, Why: why})
	default:
		var warnings []string
		out.MCP, out.MCPSecrets, warnings = mcpOf(state)
		out.Warnings = append(out.Warnings, warnings...)
	}
	return out
}

// readJSON reads a JSON object; the reason it could not, "missing" for no file.
func readJSON(path string, limit int64) (map[string]json.RawMessage, string) {
	data, err := readLimited(path, limit)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "missing"
	}
	if err != nil {
		return nil, err.Error()
	}
	if why := zeros(data); why != "" {
		return nil, why
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, "it does not parse: " + err.Error()
	}
	return m, ""
}

// damage says why a configuration file that exists does not read, "" when
// it does or is not there. isJSON says whether it must parse as JSON; other
// formats are only checked for zeros.
func damage(path string, limit int64, isJSON bool) string {
	data, err := readLimited(path, limit)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		return err.Error()
	}
	if why := zeros(data); why != "" || !isJSON {
		return why
	}
	if _, why := readJSON(path, limit); why != "" {
		return why
	}
	return ""
}

// zeros says a file that is empty or all zero bytes: a write the machine
// stopping cut, as Codex's config.toml on Windows (design, milestone 4).
func zeros(data []byte) string {
	if len(data) == 0 {
		return "it is empty"
	}
	if len(bytes.Trim(data, "\x00")) == 0 {
		return fmt.Sprintf("it is %d bytes, all zero", len(data))
	}
	return ""
}

func readLimited(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("it holds %d bytes, more than the %d read of such a file", info.Size(), limit)
	}
	return os.ReadFile(path) //nolint:gosec // G304: a profile's own configuration file
}

// settingsOf says what a settings.json holds, without a value.
func settingsOf(home string, s map[string]json.RawMessage) Settings {
	out := Settings{Found: true, Keys: len(s), Home: map[string]int{}}
	// A home with no backslash (Linux, macOS) is spelled alike in four of
	// the spellings: it is counted once (found by the independent review of
	// 14a: one mention was four).
	windows := strings.Contains(home, `\`)
	for k, v := range s {
		for i, n := range pathspell.Count(string(v), home) {
			sp := pathspell.Spelling(i)
			if n > 0 && (windows || sp == pathspell.ForwardSlash || sp == pathspell.ClaudeKey) {
				out.Home[sp.String()] += n
			}
		}
		if k != "env" {
			continue
		}
		var env map[string]json.RawMessage
		if json.Unmarshal(v, &env) == nil {
			for name := range env {
				if secretKey(name) {
					out.SecretEnv = append(out.SecretEnv, name)
				}
			}
		}
	}
	slices.Sort(out.SecretEnv)
	return out
}

// installRecords is the shape of plugins/installed_plugins.json, version 2,
// as far as it is read: undocumented, so its version is checked first.
type installRecords struct {
	Version int                          `json:"version"`
	Plugins map[string][]json.RawMessage `json:"plugins"`
}

type installRecord struct {
	Scope        string `json:"scope"`
	Version      string `json:"version"`
	GitCommitSha string `json:"gitCommitSha"`
}

// pluginsOf compares the settings' plugins with the profile's records;
// compare says whether the settings read, without which nothing is compared
// (found by the independent review of 14a: settings that did not read made
// every plugin "not enabled").
func pluginsOf(dir string, settings map[string]json.RawMessage, compare bool, r *Report) Plugins {
	out := Plugins{Installed: map[string][]Install{}}
	enabled := map[string]bool{}
	if v, ok := settings["enabledPlugins"]; ok {
		var raw map[string]json.RawMessage
		_ = json.Unmarshal(v, &raw)
		for id, value := range raw {
			switch strings.TrimSpace(string(value)) {
			case "true":
				enabled[id] = true
			case "false", "null":
			default:
				// More than a Boolean (Claude Code has taken a list of
				// versions here): not false, so taken as enabled, and said.
				enabled[id] = true
				out.NotBoolean = append(out.NotBoolean, id)
			}
		}
	}
	for id := range enabled {
		out.Enabled = append(out.Enabled, id)
	}
	slices.Sort(out.Enabled)
	slices.Sort(out.NotBoolean)
	if v, ok := settings["extraKnownMarketplaces"]; ok {
		var m map[string]json.RawMessage
		if json.Unmarshal(v, &m) == nil {
			for name := range m {
				out.Marketplaces = append(out.Marketplaces, name)
			}
			slices.Sort(out.Marketplaces)
		}
	}
	records := filepath.Join(dir, "plugins", "installed_plugins.json")
	data, err := readLimited(records, maxFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		out.RecordsErr = err.Error()
	case zeros(data) != "":
		out.RecordsErr = zeros(data)
		r.Damaged = append(r.Damaged, Damaged{Path: records, Why: out.RecordsErr})
	default:
		var rec installRecords
		switch err := json.Unmarshal(data, &rec); {
		case err != nil:
			out.RecordsErr = "they do not parse: " + err.Error()
			r.Damaged = append(r.Damaged, Damaged{Path: records, Why: out.RecordsErr})
		case rec.Version != 2:
			out.RecordsErr = fmt.Sprintf("their format version is %d, not the 2 this reads", rec.Version)
		default:
			for id, installs := range rec.Plugins {
				for _, raw := range installs {
					var i installRecord
					if json.Unmarshal(raw, &i) == nil {
						out.Installed[id] = append(out.Installed[id], Install{Scope: i.Scope, Version: i.Version, Commit: i.GitCommitSha})
					}
				}
			}
		}
	}
	userScope := map[string]bool{}
	others := map[string]bool{}
	for id, installs := range out.Installed {
		for _, i := range installs {
			switch i.Scope {
			case "user":
				userScope[id] = true
			case "":
				others[id+" (no scope)"] = true
			default:
				others[id+" ("+i.Scope+")"] = true
			}
		}
	}
	out.UserScope = len(userScope)
	for o := range others {
		out.OtherScopes = append(out.OtherScopes, o)
	}
	slices.Sort(out.OtherScopes)
	if !compare || out.RecordsErr != "" {
		return out
	}
	for _, id := range out.Enabled {
		if !userScope[id] {
			out.EnabledNotInstalled = append(out.EnabledNotInstalled, id)
		}
	}
	for id := range userScope {
		if !enabled[id] {
			out.InstalledNotEnabled = append(out.InstalledNotEnabled, id)
		}
	}
	slices.Sort(out.InstalledNotEnabled)
	return out
}

// mcpOf names a state file's user-scope MCP servers, and counts the entries
// of their env and headers that may hold a secret: a header always may. An
// entry that is not an object is named and said (found by the independent
// review of 14a: one such entry hid every name).
func mcpOf(state map[string]json.RawMessage) ([]string, int, []string) {
	var servers map[string]json.RawMessage
	if v, ok := state["mcpServers"]; !ok || json.Unmarshal(v, &servers) != nil {
		return nil, 0, nil
	}
	var names, warnings []string
	secrets := 0
	for name, raw := range servers {
		names = append(names, name)
		var s map[string]json.RawMessage
		if json.Unmarshal(raw, &s) != nil {
			warnings = append(warnings, "the MCP server "+name+" is not an object")
			continue
		}
		for _, field := range []string{"env", "headers"} {
			var m map[string]json.RawMessage
			if v, ok := s[field]; ok && json.Unmarshal(v, &m) == nil {
				for k, v := range m {
					var text string
					if json.Unmarshal(v, &text) == nil && mcpkey.StandsForAKey(text) {
						continue // kept apart, and given when Claude Code connects
					}
					if field == "headers" || secretKey(k) {
						secrets++
					}
				}
			}
		}
	}
	slices.Sort(names)
	slices.Sort(warnings)
	return names, secrets, warnings
}

// shares says which real folder each profile uses for each shared folder.
func shares(profiles []Profile) []Share {
	var out []Share
	for _, name := range Shared {
		s := Share{Name: name, Uses: map[string][]string{}}
		for _, p := range profiles {
			path := filepath.Join(p.ConfigDir, name)
			if _, err := os.Lstat(path); err != nil {
				s.Missing = append(s.Missing, p.Name)
				continue
			}
			real, err := claudestate.RealPath(path)
			if err != nil {
				// A link whose folder is gone: the profile has none, and it
				// is no folder of its own either (found by the independent
				// review of 14a: it was counted as a second folder).
				s.Broken = append(s.Broken, path)
				continue
			}
			// RealPath gives a folder's own spelling on Windows, so one
			// folder is one key; letters are not folded, as two folders on
			// Linux may differ only by case.
			real = filepath.Clean(real)
			s.Uses[real] = append(s.Uses[real], p.Name)
		}
		out = append(out, s)
	}
	return out
}

// launcherExts are the scripts read as launchers.
var launcherExts = map[string]bool{".cmd": true, ".bat": true, ".ps1": true, ".mjs": true, ".js": true}

var (
	// assignment matches CLAUDE_CONFIG_DIR given a value: cmd (set
	// "CLAUDE_CONFIG_DIR=..."), PowerShell ($env:CLAUDE_CONFIG_DIR = ... or
	// $null), a shell; the value ends at a quote, an ampersand or the line.
	assignment = regexp.MustCompile(`(?i)CLAUDE_CONFIG_DIR\s*=\s*(\$null|["']?([^"'&\r\n]*))`)
	// unsetting matches PowerShell's removal of the variable.
	unsetting = regexp.MustCompile(`(?i)Remove-Item\s+Env:\\?CLAUDE_CONFIG_DIR`)
	// byName matches a line that starts Claude Code by name, as PATH finds it.
	byName = regexp.MustCompile(`(?i)^\s*@?(call\s+)?claude(\.cmd|\.bat)?(\s|$)`)
	// profileName matches a profile folder's name in a script.
	profileName = regexp.MustCompile(`\.claude-[A-Za-z0-9_.-]*[A-Za-z0-9_]`)
)

// launcher is what one script does.
type launcher struct {
	path string
	// set is whether it gives the variable a value at all; value is the last
	// one it gives, "" for unset.
	set   bool
	value string
	// byName is set when it runs claude by name; sync when it runs
	// Sync-ClaudePlugins; mentions the profile folders it names.
	byName, sync bool
	mentions     []string
}

// comment tells whether a script's line is a comment in its language.
func comment(ext, line string) bool {
	lower := strings.ToLower(line)
	switch ext {
	case ".cmd", ".bat":
		return lower == "rem" || strings.HasPrefix(lower, "rem ") || strings.HasPrefix(lower, "@rem") || strings.HasPrefix(lower, "::")
	case ".ps1":
		return strings.HasPrefix(line, "#")
	}
	return strings.HasPrefix(line, "//")
}

// readLauncher reads a script line by line, comments left out: the last
// assignment of CLAUDE_CONFIG_DIR is the one that counts (found by the
// independent review of 14a: the first was taken, so a script that clears it
// then sets it was the default's). ok is false for a script that never names
// the variable.
func readLauncher(path string) (l launcher, ok bool) {
	l = launcher{path: path}
	data, err := readLimited(path, maxLauncher)
	if err != nil {
		return l, false
	}
	ext := strings.ToLower(filepath.Ext(path))
	named := false
	for _, line := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(line)
		if comment(ext, t) {
			continue
		}
		lower := strings.ToLower(t)
		named = named || strings.Contains(lower, "claude_config_dir")
		if unsetting.MatchString(t) {
			l.set, l.value = true, ""
		}
		for _, m := range assignment.FindAllStringSubmatch(t, -1) {
			l.set = true
			// $null matches no value: it unsets, as an empty one does.
			l.value = strings.TrimSpace(m[2])
		}
		l.byName = l.byName || byName.MatchString(t)
		l.sync = l.sync || strings.Contains(lower, "sync-claudeplugins")
		for _, n := range profileName.FindAllString(t, -1) {
			if n = strings.ToLower(n); !slices.Contains(l.mentions, n) {
				l.mentions = append(l.mentions, n)
			}
		}
	}
	return l, named
}

// plainLine are the lines a plain launcher script is made of, comments and
// blank lines apart (design 33, "Making the launchers"): turning echo off,
// setlocal and endlocal; giving CLAUDE_CONFIG_DIR a value or clearing it;
// clearing CLAUDE_CODE_PLUGIN_CACHE_DIR, which a launcher clears too; running
// Sync-ClaudePlugins.ps1 in PowerShell, and a warning echoed when it fails,
// which a launcher leaves out (D14d-1); keeping the exit code in a variable;
// exiting with it. The one start of Claude Code is startLine.
var plainLine = []*regexp.Regexp{
	regexp.MustCompile(`(?i)^@?echo\s+off$`),
	regexp.MustCompile(`(?i)^@?(setlocal|endlocal)$`),
	regexp.MustCompile(`(?i)^set\s+"CLAUDE_CONFIG_DIR=[^"&|<>]*"$`),
	regexp.MustCompile(`(?i)^set\s+CLAUDE_CONFIG_DIR=[^"&|<>]*$`),
	regexp.MustCompile(`(?i)^set\s+"?CLAUDE_CODE_PLUGIN_CACHE_DIR="?$`),
	regexp.MustCompile(`(?i)^"?([a-z]:\\[^"&|<>]*\\)?(powershell|pwsh)(\.exe)?"?(\s+-[a-z]+(\s+[a-z]+)?)*\s+-file\s+"?[^"&|<>]*\\sync-claudeplugins\.ps1"?(\s+-[a-z]+(\s+[a-z]+)?)*$`),
	regexp.MustCompile(`(?i)^if\s+errorlevel\s+[0-9]+\s+echo\s[^&|<>]*(\s1?>&2)?$`),
	regexp.MustCompile(`(?i)^set\s+"?[a-z_][a-z0-9_]*=%errorlevel%"?$`),
	regexp.MustCompile(`(?i)^(endlocal\s*&\s*)?exit(\s+/b)?(\s+(%[a-z_][a-z0-9_]*%|[0-9]+))?$`),
}

// startLine starts Claude Code with the script's arguments and nothing else:
// claude or claude.exe by name, or claude.exe by its path.
var startLine = regexp.MustCompile(`(?i)^(call\s+)?("[^"&|<>]*\\claude\.exe"|[a-z]:\\[^\s"&|<>]*\\claude\.exe|claude(\.exe)?)\s+%\*$`)

// ScriptProfile reads the script at path as config launchers judges one a
// launcher of Ruki's may take the place of (design 33, "Making the
// launchers"): plain is set when it is a cmd script (.cmd, .bat) whose every
// line, comments and blank lines apart, is one of plainLine's but one, which
// starts Claude Code with its arguments alone (startLine), and which gives
// CLAUDE_CONFIG_DIR a value written out, the home named in any of its
// spellings, or clears it; folder is that value, "" when it clears it.
// Anything more, as a variable of another name, another argument, another
// program, or a folder computed, is not plain: a launcher would lose it.
func ScriptProfile(path, home string) (folder string, plain bool) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat":
	default:
		return "", false
	}
	l, ok := readLauncher(path)
	if !ok || !l.set || !plainScript(path) {
		return "", false
	}
	if l.value == "" {
		return "", true
	}
	value := expandHome(l.value, home)
	if strings.ContainsAny(value, "%$`(") {
		return "", false
	}
	// Scripts write paths with either slash, as sayLaunchers reads them.
	return filepath.Clean(filepath.FromSlash(strings.ReplaceAll(value, `\`, "/"))), true
}

// plainScript tells whether every line of the cmd script at path, comments
// and blank lines apart, is a plain launcher's, with one start of Claude
// Code.
func plainScript(path string) bool {
	data, err := readLimited(path, maxLauncher)
	if err != nil {
		return false
	}
	starts := 0
	for _, line := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(line)
		if t == "" || comment(".cmd", t) {
			continue
		}
		if startLine.MatchString(t) {
			starts++
			continue
		}
		if !slices.ContainsFunc(plainLine, func(r *regexp.Regexp) bool { return r.MatchString(t) }) {
			return false
		}
	}
	return starts == 1
}

// sayLaunchers finds which scripts start which profile: the value they give
// CLAUDE_CONFIG_DIR (none for the default), or, when they compute it (a Node
// launcher), the one profile folder they name. dirs are in PATH order.
func sayLaunchers(home string, dirs []string, profiles []Profile) {
	var all []launcher
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !launcherExts[strings.ToLower(filepath.Ext(e.Name()))] {
				continue
			}
			if l, ok := readLauncher(filepath.Join(dir, e.Name())); ok {
				all = append(all, l)
			}
		}
	}
	// The script PATH finds first for "claude", if one of these: when it
	// clears the variable, a script that runs claude by name starts the
	// default profile, whatever it set (found by the independent review of
	// 14a, on the laptop's own mini launcher).
	var first *launcher
	for _, dir := range dirs {
		for _, name := range []string{"claude.cmd", "claude.bat"} {
			for i := range all {
				if first == nil && strings.EqualFold(all[i].path, filepath.Join(dir, name)) {
					first = &all[i]
				}
			}
		}
	}
	defaultDir := filepath.Join(home, ".claude")
	for _, l := range all {
		// Scripts write paths with either slash: compared in this system's
		// own (found on Linux, where a backslash is no separator).
		value := filepath.FromSlash(strings.ReplaceAll(expandHome(l.value, home), `\`, "/"))
		for i := range profiles {
			p := &profiles[i]
			var mine bool
			switch {
			case l.set && value == "":
				mine = p.Default
			case l.set && strings.EqualFold(filepath.Clean(value), filepath.Clean(defaultDir)):
				mine = p.Default
				if mine {
					p.Warnings = append(p.Warnings, l.path+" names the default folder: Claude Code then keeps its state in "+
						filepath.Join(defaultDir, ".claude.json")+", not "+filepath.Join(home, ".claude.json"))
				}
			case l.set && value != "" && !strings.ContainsAny(value, "%$`("):
				mine = strings.EqualFold(filepath.Clean(value), filepath.Clean(p.ConfigDir))
			default:
				// Computed, as a Node launcher does: the one profile it names
				// (other names, as a plugin's .claude-plugin folder, are not
				// profiles).
				named := slices.DeleteFunc(slices.Clone(l.mentions), func(n string) bool {
					return !slices.ContainsFunc(profiles, func(q Profile) bool { return strings.EqualFold(q.Name, n) })
				})
				mine = len(named) == 1 && strings.EqualFold(named[0], p.Name)
			}
			if !mine {
				continue
			}
			p.Launchers = append(p.Launchers, l.path)
			p.SyncScript = p.SyncScript || l.sync
			if l.byName && !p.Default && first != nil && first.path != l.path && first.set && first.value == "" {
				p.Warnings = append(p.Warnings, l.path+" runs claude by name, which is "+first.path+
					" first: that clears CLAUDE_CONFIG_DIR, so it starts the default profile")
			}
		}
	}
	for i := range profiles {
		slices.Sort(profiles[i].Launchers)
		slices.Sort(profiles[i].Warnings)
	}
}

// expandHome replaces the ways a launcher names the home folder.
func expandHome(v, home string) string {
	for _, h := range []string{"%USERPROFILE%", "$env:USERPROFILE", "${env:USERPROFILE}", "$HOME", "${HOME}", "~"} {
		if len(v) >= len(h) && strings.EqualFold(v[:len(h)], h) {
			return home + v[len(h):]
		}
	}
	return v
}

// skillLock is the skills CLI's global lock, as far as it is read.
type skillLock struct {
	Version int                        `json:"version"`
	Skills  map[string]json.RawMessage `json:"skills"`
}

// inspectSkills reads the skills store and the folder the profiles share.
func inspectSkills(home string, profiles []Profile, r *Report) Skills {
	out := Skills{Store: filepath.Join(home, ".agents", "skills")}
	store := map[string]bool{}
	if entries, err := os.ReadDir(out.Store); err == nil {
		for _, e := range entries {
			store[strings.ToLower(e.Name())] = true
		}
		out.StoreSkills = len(entries)
	}
	lockFile := filepath.Join(home, ".agents", ".skill-lock.json")
	data, err := readLimited(lockFile, maxFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		out.LockErr = err.Error()
	case zeros(data) != "":
		out.LockErr = zeros(data)
		r.Damaged = append(r.Damaged, Damaged{Path: lockFile, Why: out.LockErr})
	default:
		var lock skillLock
		if err := json.Unmarshal(data, &lock); err != nil {
			out.LockErr = "it does not parse: " + err.Error()
			r.Damaged = append(r.Damaged, Damaged{Path: lockFile, Why: out.LockErr})
		} else {
			out.Locked = len(lock.Skills)
		}
	}
	for _, p := range profiles {
		if !p.Default {
			continue
		}
		dir := filepath.Join(p.ConfigDir, "skills")
		real, err := claudestate.RealPath(dir)
		if err != nil {
			return out
		}
		out.Shared = real
		entries, err := os.ReadDir(real)
		if err != nil {
			return out
		}
		for _, e := range entries {
			if _, linked := link.Target(filepath.Join(real, e.Name())); linked {
				out.Links++
				continue
			}
			if !e.IsDir() {
				continue
			}
			out.Copies++
			if store[strings.ToLower(e.Name())] {
				out.Stale = append(out.Stale, e.Name())
			}
		}
	}
	slices.Sort(out.Stale)
	return out
}
