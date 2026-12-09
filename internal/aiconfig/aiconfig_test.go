package aiconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/link"
)

// machine builds a home with Claude Code profiles as the laptop has them:
// the default one, two more linked to its shared folders, and one with its
// own projects folder.
type machine struct {
	t    *testing.T
	home string
}

func newMachine(t *testing.T) machine {
	t.Helper()
	return machine{t: t, home: t.TempDir()}
}

func (m machine) write(rel, text string) {
	m.t.Helper()
	path := filepath.Join(m.home, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		m.t.Fatal(err)
	}
}

func (m machine) dir(rel string) string {
	m.t.Helper()
	path := filepath.Join(m.home, filepath.FromSlash(rel))
	if err := os.MkdirAll(path, 0o700); err != nil {
		m.t.Fatal(err)
	}
	return path
}

func (m machine) link(rel, target string) {
	m.t.Helper()
	if err := link.Dir(filepath.Join(m.home, filepath.FromSlash(rel)), target); err != nil {
		m.t.Fatal(err)
	}
}

func (m machine) setUp() string {
	m.t.Helper()
	home := filepath.ToSlash(m.home)
	m.write(".claude/settings.json", `{"model": "opus", "env": {"MY_API_TOKEN": "x", "EDITOR": "code"},
		"statusLine": {"command": "`+home+`/bin/line.sh"},
		"enabledPlugins": {"a@market": true, "b@market": true, "off@market": false},
		"extraKnownMarketplaces": {"market": {"source": {"source": "github", "repo": "o/r"}}}}`)
	m.write(".claude/plugins/installed_plugins.json", `{"version": 2, "plugins": {
		"a@market": [{"scope": "user", "version": "1.0.0", "gitCommitSha": "aaaa"}],
		"c@market": [{"scope": "user", "version": "2.0.0"}],
		"d@market": [{"scope": "local", "version": "0.1.0", "projectPath": "C:/x"}]}}`)
	m.write(".claude.json", `{"userID": "u", "mcpServers": {
		"one": {"command": "x", "env": {"API_KEY": "s", "LEVEL": "1"}, "headers": {"Authorization": "b", "X-Workspace": "w"}},
		"two": {"type": "http", "url": "https://example.invalid"}}}`)
	shared := m.dir(".claude-shared-sessions/projects")
	m.link(".claude/projects", shared)
	m.dir(".claude/sessions")
	skills := m.dir(".claude-shared-skills")
	m.link(".claude/skills", skills)

	m.write(".claude-work/settings.json", `{"model": "sonnet"}`)
	m.write(".claude-work/plugins/installed_plugins.json", `{"version": 3, "plugins": {}}`)
	m.link(".claude-work/projects", shared)
	m.link(".claude-work/sessions", filepath.Join(m.home, ".claude", "sessions"))
	m.link(".claude-work/skills", skills)

	m.write(".claude-solo/settings.json", "{not json")
	m.dir(".claude-solo/projects")

	store := m.dir(".agents/skills/linked")
	m.dir(".agents/skills/copied")
	m.write(".agents/.skill-lock.json", `{"version": 3, "skills": {"linked": {"source": "o/r"}}}`)
	m.link(".claude-shared-skills/linked", store)
	m.dir(".claude-shared-skills/copied")
	m.dir(".claude-shared-skills/mine")

	m.write(".codex/config.toml", string(make([]byte, 64)))
	m.write("Scripts/claude.cmd", "@echo off\r\nset \"CLAUDE_CONFIG_DIR=\"\r\npowershell -File C:\\Scripts\\Sync-ClaudePlugins.ps1 -Action Sync\r\n")
	m.write("Scripts/claude-work.bat", "@echo off\r\nset \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\nclaude.exe %*\r\n")
	m.write("Scripts/notes.txt", "CLAUDE_CONFIG_DIR=elsewhere")
	return filepath.Join(m.home, "Scripts")
}

func profile(t *testing.T, r Report, name string) Profile {
	t.Helper()
	for _, p := range r.Profiles {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("no profile %s in %v", name, r.Profiles)
	return Profile{}
}

func TestInspectSaysWhatAMachineHolds(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	scripts := m.setUp()
	r, err := Inspect(m.home, []string{scripts})
	if err != nil {
		t.Fatal(err)
	}
	if names := []string{r.Profiles[0].Name, r.Profiles[1].Name, r.Profiles[2].Name}; !slices.Equal(names, []string{".claude", ".claude-solo", ".claude-work"}) || !r.Profiles[0].Default {
		t.Fatalf("profiles %v", names)
	}

	def := profile(t, r, ".claude")
	if !def.Settings.Found || def.Settings.Keys != 5 || !slices.Equal(def.Settings.SecretEnv, []string{"MY_API_TOKEN"}) {
		t.Errorf("the default's settings: %+v", def.Settings)
	}
	if def.Settings.Home["forward-slash"] != 1 {
		t.Errorf("home mentions %v", def.Settings.Home)
	}
	pl := def.Plugins
	if !slices.Equal(pl.Enabled, []string{"a@market", "b@market"}) || !slices.Equal(pl.Marketplaces, []string{"market"}) {
		t.Errorf("enabled %v, marketplaces %v", pl.Enabled, pl.Marketplaces)
	}
	if !slices.Equal(pl.EnabledNotInstalled, []string{"b@market"}) || !slices.Equal(pl.InstalledNotEnabled, []string{"c@market"}) ||
		!slices.Equal(pl.OtherScopes, []string{"d@market (local)"}) {
		t.Errorf("plugins compared: %+v", pl)
	}
	if got := pl.Installed["a@market"]; len(got) != 1 || got[0] != (Install{Scope: "user", Version: "1.0.0", Commit: "aaaa"}) {
		t.Errorf("installed a: %+v", got)
	}
	if !slices.Equal(def.MCP, []string{"one", "two"}) || def.MCPSecrets != 3 {
		t.Errorf("MCP %v, secrets %d", def.MCP, def.MCPSecrets)
	}
	if !slices.Equal(def.Launchers, []string{filepath.Join(scripts, "claude.cmd")}) || !def.SyncScript {
		t.Errorf("the default's launchers %v, sync %v", def.Launchers, def.SyncScript)
	}

	work := profile(t, r, ".claude-work")
	if !slices.Equal(work.Launchers, []string{filepath.Join(scripts, "claude-work.bat")}) || work.SyncScript {
		t.Errorf("work's launchers %v, sync %v", work.Launchers, work.SyncScript)
	}
	if !strings.Contains(work.Plugins.RecordsErr, "format version is 3") || len(work.Plugins.EnabledNotInstalled) != 0 {
		t.Errorf("work's records: %+v", work.Plugins)
	}

	solo := profile(t, r, ".claude-solo")
	if !solo.Settings.Found || !strings.HasPrefix(solo.Settings.Err, "it does not parse") || solo.Settings.Keys != 0 {
		t.Errorf("a settings file that does not parse: %+v", solo.Settings)
	}
	damaged := map[string]string{}
	for _, d := range r.Damaged {
		damaged[filepath.Base(filepath.Dir(d.Path))+"/"+filepath.Base(d.Path)] = d.Why
	}
	if !strings.HasPrefix(damaged[".claude-solo/settings.json"], "it does not parse") || damaged[".codex/config.toml"] != "it is 64 bytes, all zero" {
		t.Errorf("damaged %v", damaged)
	}

	projects := share(t, r, "projects")
	if len(projects.Uses) != 2 {
		t.Errorf("projects %+v", projects)
	}
	if !r.ProjectsSplit || !slices.Contains(r.Notes, "the profiles use more than one projects folder: memory in both is not synchronized") {
		t.Errorf("a split projects not said: %v, %v", r.ProjectsSplit, r.Notes)
	}
	sessions := share(t, r, "sessions")
	if len(sessions.Uses) != 1 || !slices.Equal(sessions.Missing, []string{".claude-solo"}) {
		t.Errorf("sessions %+v", sessions)
	}
	if !slices.Contains(r.Notes, "sessions is not one folder for every profile") {
		t.Errorf("a profile without the shared sessions not said: %v", r.Notes)
	}

	sk := r.Skills
	if sk.StoreSkills != 2 || sk.Locked != 1 || sk.Links != 1 || sk.Copies != 2 || !slices.Equal(sk.Stale, []string{"copied"}) {
		t.Errorf("skills %+v", sk)
	}
}

func share(t *testing.T, r Report, name string) Share {
	t.Helper()
	for _, s := range r.Shares {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no share %s", name)
	return Share{}
}

// A machine with every profile on one folder for each shared folder says no
// note, and a value is never read into the report.
func TestASharedMachineSaysNothingAndNoValue(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".claude/settings.json", `{"env": {"SECRET_VALUE_KEY": "sk-do-not-show"}}`)
	m.write(".claude.json", `{"mcpServers": {"s": {"headers": {"X-Api-Key": "hdr-do-not-show"}}}}`)
	for _, name := range Shared {
		m.dir(".claude/" + name)
	}
	m.write(".claude-two/settings.json", `{}`)
	for _, name := range Shared {
		m.link(".claude-two/"+name, filepath.Join(m.home, ".claude", name))
	}
	r, err := Inspect(m.home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Notes) != 0 {
		t.Errorf("notes %v", r.Notes)
	}
	for _, s := range r.Shares {
		if len(s.Uses) != 1 || len(s.Missing) != 0 {
			t.Errorf("%s: %+v", s.Name, s)
		}
	}
	var all strings.Builder
	for _, p := range r.Profiles {
		all.WriteString(strings.Join(p.Settings.SecretEnv, ","))
		all.WriteString(strings.Join(p.MCP, ","))
	}
	if strings.Contains(all.String(), "do-not-show") {
		t.Error("a value reached the report")
	}
}

func TestZerosAndEmptyAreDamage(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"": "it is empty", "\x00\x00\x00": "it is 3 bytes, all zero", "{}": "", "a\x00": ""} {
		if got := zeros([]byte(in)); got != want {
			t.Errorf("zeros(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExpandHome(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		`%USERPROFILE%\.claude-x`:  `H\.claude-x`,
		`%userprofile%\.claude-x`:  `H\.claude-x`,
		`$env:USERPROFILE\.claude`: `H\.claude`,
		`D:\elsewhere\.claude-x`:   `D:\elsewhere\.claude-x`,
		``:                         ``,
	} {
		if got := expandHome(in, "H"); got != want {
			t.Errorf("expandHome(%q) = %q, want %q", in, got, want)
		}
	}
}

// Found by the independent review of 14a, each failing against the code as
// it was reviewed.

// A shared entry that is a link to a folder that is gone is said as such,
// not as a second folder.
func TestABrokenLinkIsNoFolder(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".claude/settings.json", `{}`)
	shared := m.dir("shared/projects")
	m.link(".claude/projects", shared)
	m.write(".claude-work/settings.json", `{}`)
	gone := m.dir("gone/projects")
	m.link(".claude-work/projects", gone)
	if err := os.RemoveAll(filepath.Join(m.home, "gone")); err != nil {
		t.Fatal(err)
	}
	r, err := Inspect(m.home, nil)
	if err != nil {
		t.Fatal(err)
	}
	projects := share(t, r, "projects")
	if len(projects.Uses) != 1 || len(projects.Broken) != 1 || r.ProjectsSplit {
		t.Errorf("projects %+v, split %v", projects, r.ProjectsSplit)
	}
	if !slices.ContainsFunc(r.Damaged, func(d Damaged) bool { return d.Why == "a link to a folder that is gone" }) {
		t.Errorf("the broken link not said: %v", r.Damaged)
	}
}

// The last assignment of a launcher counts, comments left out; PowerShell's
// $null and Remove-Item unset it; a value ends at &&; a script that runs
// claude by name after a claude.cmd that clears the variable starts the
// default profile, and is said; a Node launcher is known by the one profile
// it names; naming the default folder is said.
func TestLaunchersAreReadAsTheyRun(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	for _, p := range []string{".claude", ".claude-a", ".claude-b", ".claude-c", ".claude-d", ".claude-e"} {
		m.write(p+"/settings.json", `{}`)
	}
	m.write("bin/claude.cmd", "@echo off\r\nset \"CLAUDE_CONFIG_DIR=\"\r\nclaude.exe %*\r\n")
	m.write("bin/a.cmd", "@echo off\r\nset \"CLAUDE_CONFIG_DIR=\"\r\nset \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-a\"\r\nclaude.exe %*\r\n")
	// The folder by its absolute path, ended by &&, then a comment that would
	// name another value if it were read.
	m.write("bin/b.cmd", "@echo off\r\nset CLAUDE_CONFIG_DIR="+filepath.Join(m.home, ".claude-b")+"&& claude.exe\r\nrem CLAUDE_CONFIG_DIR = nothing\r\n")
	m.write("bin/c.bat", "@echo off\r\nset CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-c\r\nclaude %*\r\n")
	m.write("bin/d.mjs", "const profile = path.join(home, '.claude-d');\nconst manifest = path.join(root, '.claude-plugin');\nspawn(exe, args, {env: {CLAUDE_CONFIG_DIR: profile}});\n")
	m.write("bin/e.ps1", "$env:CLAUDE_CONFIG_DIR = \"$env:USERPROFILE\\.claude-e\"\r\n$env:CLAUDE_CONFIG_DIR = $null\r\n& claude.exe @args\r\n")
	m.write("bin/home.cmd", "set \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude\"\r\nclaude.exe\r\n")
	bin := filepath.Join(m.home, "bin")
	r, err := Inspect(m.home, []string{bin})
	if err != nil {
		t.Fatal(err)
	}
	starts := map[string][]string{}
	warned := map[string][]string{}
	for _, p := range r.Profiles {
		for _, l := range p.Launchers {
			starts[p.Name] = append(starts[p.Name], filepath.Base(l))
		}
		warned[p.Name] = p.Warnings
	}
	want := map[string][]string{
		".claude":   {"claude.cmd", "e.ps1", "home.cmd"},
		".claude-a": {"a.cmd"},
		".claude-b": {"b.cmd"},
		".claude-c": {"c.bat"},
		".claude-d": {"d.mjs"},
	}
	for name, w := range want {
		if !slices.Equal(starts[name], w) {
			t.Errorf("%s started by %v, want %v", name, starts[name], w)
		}
	}
	if len(starts[".claude-e"]) != 0 {
		t.Errorf("a launcher that unsets the variable last credited to .claude-e: %v", starts[".claude-e"])
	}
	if !slices.ContainsFunc(warned[".claude-c"], func(w string) bool { return strings.Contains(w, "runs claude by name") }) {
		t.Errorf("c's launcher running claude by name not said: %v", warned[".claude-c"])
	}
	if !slices.ContainsFunc(warned[".claude"], func(w string) bool { return strings.Contains(w, "names the default folder") }) {
		t.Errorf("a launcher naming the default folder not said: %v", warned[".claude"])
	}
	if len(warned[".claude-a"]) != 0 {
		t.Errorf("a's launcher, which runs claude.exe, warned: %v", warned[".claude-a"])
	}
}

// Settings that do not read compare no plugin; an enabled plugin is not said
// missing when the records do not read; a value that is not a Boolean is
// taken as enabled and said; an MCP entry that is not an object does not
// hide the others.
func TestPluginsAndServersAreComparedOnlyWhenTheyRead(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".claude/settings.json", "{broken")
	m.write(".claude/plugins/installed_plugins.json", `{"version": 2, "plugins": {"a@m": [{"scope": "user"}], "b@m": [{"version": "1"}], "c@m": [{"scope": "local"}, {"scope": "local"}]}}`)
	m.write(".claude.json", `{"mcpServers": {"good": {"command": "x"}, "bad": "not an object"}}`)
	m.write(".claude-two/settings.json", `{"enabledPlugins": {"x@m": true, "v@m": ["1.0.0"], "n@m": null}}`)
	m.write(".claude-two/plugins/installed_plugins.json", string(make([]byte, 8)))
	r, err := Inspect(m.home, nil)
	if err != nil {
		t.Fatal(err)
	}
	def := profile(t, r, ".claude")
	if len(def.Plugins.InstalledNotEnabled)+len(def.Plugins.EnabledNotInstalled) != 0 || def.Plugins.UserScope != 1 {
		t.Errorf("plugins compared against settings that do not read: %+v", def.Plugins)
	}
	if !slices.Equal(def.Plugins.OtherScopes, []string{"b@m (no scope)", "c@m (local)"}) {
		t.Errorf("other scopes %v", def.Plugins.OtherScopes)
	}
	if !slices.Equal(def.MCP, []string{"bad", "good"}) || !slices.Contains(def.Warnings, "the MCP server bad is not an object") {
		t.Errorf("MCP %v, warnings %v", def.MCP, def.Warnings)
	}
	two := profile(t, r, ".claude-two")
	if !slices.Equal(two.Plugins.Enabled, []string{"v@m", "x@m"}) || !slices.Equal(two.Plugins.NotBoolean, []string{"v@m"}) {
		t.Errorf("enabled %v, not Boolean %v", two.Plugins.Enabled, two.Plugins.NotBoolean)
	}
	if two.Plugins.RecordsErr == "" || len(two.Plugins.EnabledNotInstalled) != 0 {
		t.Errorf("records of zeros: %+v", two.Plugins)
	}
	if !slices.ContainsFunc(r.Damaged, func(d Damaged) bool {
		return strings.HasSuffix(d.Path, "installed_plugins.json") && d.Why == "it is 8 bytes, all zero"
	}) {
		t.Errorf("zeroed records not among the damaged: %v", r.Damaged)
	}
}

// A home with no backslash is counted once per mention.
func TestAPosixHomeIsCountedOnce(t *testing.T) {
	t.Parallel()
	s := settingsOf("/home/me", map[string]json.RawMessage{"statusLine": json.RawMessage(`{"command": "/home/me/bin/line.sh"}`)})
	if total := sum(s.Home); total != 1 {
		t.Errorf("one mention counted %d times: %v", total, s.Home)
	}
}

// A state file of some megabytes is read; OpenCode's file with a comment is
// not damage; a skills lock of zeros is.
func TestLargeStateCommentsAndZeroedLock(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".claude/settings.json", `{}`)
	m.write(".claude.json", `{"mcpServers": {"s": {"command": "x"}}, "pad": "`+strings.Repeat("x", 9<<20)+`"}`)
	m.write(".config/opencode/opencode.json", "{\n  // a comment\n  \"model\": \"m\",\n}\n")
	m.write(".agents/.skill-lock.json", string(make([]byte, 5)))
	r, err := Inspect(m.home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if def := profile(t, r, ".claude"); !slices.Equal(def.MCP, []string{"s"}) {
		t.Errorf("a 9 MB state file not read: %v, damaged %v", def.MCP, r.Damaged)
	}
	for _, d := range r.Damaged {
		if strings.HasSuffix(d.Path, "opencode.json") {
			t.Errorf("OpenCode's file with a comment said damaged: %s", d.Why)
		}
	}
	if !slices.ContainsFunc(r.Damaged, func(d Damaged) bool { return strings.HasSuffix(d.Path, ".skill-lock.json") }) || r.Skills.LockErr == "" {
		t.Errorf("a zeroed lock not said: %v, %q", r.Damaged, r.Skills.LockErr)
	}
}

// No value of a setting, a server or a launcher reaches the report.
func TestNoValueReachesTheReport(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	scripts := m.setUp()
	m.write(".claude-work/settings.json", `{"env": {"WORK_SECRET": "sk-do-not-show-1"}, "model": "do-not-show-2"}`)
	m.write(".claude-work/.claude.json", `{"mcpServers": {"s": {"headers": {"Authorization": "Bearer do-not-show-3"}, "env": {"PASSWORD": "do-not-show-4"}}}}`)
	r, err := Inspect(m.home, []string{scripts})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "do-not-show") {
		t.Errorf("a value reached the report:\n%s", data)
	}
}

func sum(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}
