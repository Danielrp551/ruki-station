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
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/station"
)

const configUsage = `
The AI tools' configuration (milestone 4):
  ruki-station config inspect [--json]
  ruki-station config adopt --preview [--json] [--out <new folder>]
  ruki-station config adopt [--machine-only | --profile <id>]
  ruki-station config promote <key>...
  ruki-station config resolve <file> <pointer> --show | --take <digest>|absent
  ruki-station config launchers --preview | --apply [--claude <claude.exe>] | --renew
  ruki-station config profiles --preview [--json]
  ruki-station config profiles --create <id> [--like <id>] [--preview]
  ruki-station config profiles --join [--preview] | --apart <id>
  ruki-station config apply --profile <id> [--preview] [--json] [--take <name>=live|declared|keep]...
  ruki-station config apply --profile <id> --show <name> | --log | --widens | --undo <capture> | --repair
  ruki-station config apply --enable <id> | --disable <id>
  ruki-station config plugins [--json] | --share [--preview] | --trust <marketplace> [--off]
  ruki-station config plugins --update <plugin>@<marketplace> [--preview] | --install <plugin>@<marketplace> [--preview]
  ruki-station config plugins --remove <plugin>@<marketplace>
  ruki-station config skills [--json] | --on [--preview] | --off
  ruki-station config skills --keep <skill> --here|--group | --restore <skill> | --let-go
  ruki-station config files [--json] | --preview <id> | --apply <id> | --disable <id>
  ruki-station config files --take <code>=mine|group|apart
  ruki-station config mcp [--json] | --preview <id> | --apply <id> | --check <server>
  ruki-station config mcp --take <code>=live|declared|here | --allow <code> | --everywhere <code>
  ruki-station config mcp --key <server> [--profile <id>] | --forget <key id> | --give-back <id>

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
with every value, applied nowhere until a person resolves it; each cycle
says which files hold one, and config status each setting, with its values'
digests. config resolve --show says the values, and --take one of them, or
none: the next cycle publishes the choice, which every machine takes; its
<pointer> may go without the first slash, which Git Bash changes. A
declaration edited by hand goes as the group writes them: an edit of a
setting in conflict is its resolution.
One that does not read as a declaration is held, said, until mended. Files
carried as files, under files/, travel as they are. So does each machine's
record of its repositories, machines/<machine>/repos.json: the scheduled
cycle (--unattended), once it ended well and whole, writes it at most every
six hours, and clones what other machines have of owners said yes to
(ruki-station repos). leave moves the root aside with the group's state.
The workspace's help says the rest: approval, caps, lets, marks.

config inspect says how Claude Code is set up on this machine: its profiles,
the folders they share, their settings, plugins and MCP servers (names, never
values that may be secrets), the launchers that start them (scripts in
C:\Scripts, on Windows, and Ruki's own, with a word for one of another
release than the installed one), the skills, and configuration files that do
not read. It changes nothing.

config adopt --preview proposes the declarations milestone 4 would carry from
this machine's profiles: each profile's own settings, the keys each machine
keeps for itself (model, effort, theme...), its MCP servers, its files; the
home folder written as Z:\RUKI-HOME in each spelling it had; secrets taken
out and named, never shown; the shared layer empty, with the keys that could
be promoted to it; the skills to reinstall or carry. It changes nothing;
--out writes the proposal into a new folder, to read: the config root as
adoption would write it, and beside it, under proposal/, what is not
published.

config adopt, with no --preview, writes those declarations into the config
root, for the next cycle to publish behind its preview: the whole of them
only on the machine that made the group, before anything is published there
or a preview approved; then --profile <id> adds one profile the group does
not declare, and --machine-only this machine's own layers. It refuses while
anything is to settle, and a file in the root that is not what it would
write. config promote moves keys that are one value in every profile into
the shared layer.

config launchers --preview says the launchers this machine's profiles get,
as the config group declares the profiles it enables: for each, a copy of
ruki-launch.exe (installed beside this program) named as its launcher, with
a .launch beside it that names the real Claude Code (--claude, by default
~\.local\bin\claude.exe) and the profile's folder, in
%LOCALAPPDATA%\Programs\ruki-launchers. A profile gets one when what its
name runs today, in every shell (cmd, PowerShell, Git Bash, Node and
Python), is nothing, the real Claude Code, a launcher of Ruki's, or a cmd
script that only sets CLAUDE_CONFIG_DIR to its folder, or clears it, and
starts Claude Code with its arguments alone; one whose name runs anything
else (a Node launcher, a PowerShell script) keeps it, said. A profile whose
projects or sessions folder is not the one this machine's profiles share
gets none, and nothing is made until that is settled. It says what each name
runs now, and the command that puts the folder first in the user PATH, which
this program never changes. --apply makes them: each launcher's program,
then its .launch, each written whole; a launcher in use is moved aside, and
removed by a later --apply once it ends. It refuses a file in the folder that
is not Ruki's (a build of ruki-launch, or its .launch), and never touches one.

config profiles --preview says how the profiles the config group declares
this machine enables stand on it: this machine's store of each folder the
profiles share (projects, sessions, skills and the four history folders: the
folder most profiles use, the default's on a tie); for each profile, each of
those folders as the store, linked to it, linked elsewhere, a folder of its
own (with its files and size), missing or a link to a folder that is gone,
against its declaration and against milestone 4, which shares them all; its
declared links, as declared or not; its other links to folders that are
gone; the links one level inside the projects folders (<key>\memory), which
nothing touches; and how many Claude Code programs run now. It changes
nothing: making the profiles as milestone 4 wants them is a later step's.

config profiles --create <id> makes a new profile: the folder .claude-<id>
in the home, with a link to this machine's store of each folder the profiles
share (projects and sessions must have one); no settings file, .claude.json
or launcher in it. It declares the profile in the config root as a person's
edit, enabled on this machine, with an empty settings layer, or with --like
<id> that declared profile's (refused while it holds a conflict), and takes
back this machine's approval, so that the next cycle sends it only once a
preview of it is approved. A profile the group declares already, made on
another machine, is only made and enabled here. It refuses until this
machine has read the group; an id that is default or codex, no profile's, or
that names no folder every machine can hold or no launcher; and anything at
.claude-<id> in any case, but what a create stopped midway leaves (a folder
holding only links to this machine's stores), which it finishes. A failure
takes away the folder and links it made, and says when it leaves this
machine's approval taken back, with the commands that give a new one.
--preview says it all and changes nothing. Its output ends with the commands
that come next.

config profiles --join makes the history folders that each profile has of its own
one with those that the others share, so that a rewind finds its points from any
of them. Nothing of the shared ones is written over, and each profile's own is
kept beside, whole. It is done when no Claude Code runs: at once, or by the first
scheduled cycle that finds none. --preview says what it would do, and --apart <id>
puts a profile's back and takes that yes away.

config apply brings one profile's settings.json and what the config group
declares of it together. What the group changed goes into the file, keeping
every byte it does not change, once Claude Code has checked the result over a
copy; what was changed on this machine goes into the group's declarations,
for every machine, or into this machine's own layer for the model, the effort
and the like. It waits until the file has been still for ten seconds, and
never writes over what was written meanwhile. Some changes wait for a word
instead: what looks like a secret, which never leaves the machine unasked;
what went back to older values with others, or away with others, as a session
with an old copy writes; a setting changed here and in the group; one the
group holds in conflict. Each has a name: --show says what each side has,
never a secret, and --take answers it: live, as the file has it, for every
machine; declared, as the group does; keep, each as it is, not asked again.
--preview says it all and changes nothing.

A settings.json that does not read, is gone, or lost most of what it held is
neither written nor published. --repair makes it again as the last run left
it, from the copies kept on this machine, and says what none of them has.
--log lists what was published from this machine, and --undo takes one back,
for every machine, and where the file is kept as it was before any of this.
--widens says all that the group gives a profile that widens what it may do, with
its text. A profile that had a settings file before its first apply needs --meet:
what only the file has stays its own, or is published when this machine adopted
the profile, and what is not as it was adopted waits. --enable has this
machine's scheduled config cycle do it too, for a profile applied here before,
after each cycle that ends well: what waits still waits, and each change it
publishes is in the cycle's log. --disable has it not. --hold-widening on makes
what widens a profile's permissions, hooks or environment wait for a word when
it is changed on this machine, and --hold-received on when it arrives from the
group.

The plugins and the marketplaces of a profile go with its settings, beside
what Claude Code's own records say was done: one installed in a profile is
every Claude profile's, on every machine; one turned off, or uninstalled, is
so in that profile alone; and one that an old copy of the file brings back, or
writes away, is nobody's word, and is put back or waits. A session installs
what comes from a marketplace it has not met, as it starts; the scheduled cycle
installs the rest of what is on and not there, by Claude Code's own command
with settings made for that call, so that nothing else is turned on.

config plugins says how each plugin stands in this machine's Claude profiles,
and what waits, reaching no network. --share says once, for every Claude
profile, what each has in its own layer alike. --trust lets Claude Code bring
the plugins of a marketplace up to date by itself, in each profile that is
used, as it does those of Anthropic's own; --off takes it back, and a
marketplace that comes is not trusted. --update brings one, in every profile
here that has it, to what its author has now, by Claude Code's own commands,
which are not shown a login; --install installs one now in every profile here
where it is on and missing, its marketplace fetched again first; --remove takes
one out of every profile on every machine, and leaves its files. The last five
are the owner's to ask.

config files says how the files that each profile carries (CLAUDE.md, rules,
commands, agents, output-styles, workflows, themes, keybindings.json) stand with
the group's. With --apply <id>, a person's word, each config cycle keeps that
profile's alike, both ways. What two machines changed and cannot be joined, what
looks like a secret, and what is gone with others at once wait for --take: mine,
group, or apart for each to keep its own. What is written over or taken away is
kept first, and it is said where. --disable keeps them alike no more.

config skills says how each skill in the folder that this machine's Claude
profiles read stands with the group's. With --on, a person's word, each config
cycle keeps them alike: one made, changed or deleted here is so on every
machine, whole, and what another machine did of one comes here. What is
generated (node_modules, .venv), what a file says is a credential, what git
ignores in a skill that is a clone, and the skills of a claude.ai account stay
where they are. --preview says what would go and come. A skill changed on two
machines at once stays as it is on each until --keep says which goes on; what
it writes over is kept as a zip. One that is deleted can be brought back with
--restore, on every machine. When many are gone, or changed, at once, as when a
folder is lost, nothing goes until --let-go. A skill is instructions that
Claude follows, and may have programs: with config apply --hold-received on,
what comes waits for --keep <skill> --group. --off keeps what is here, and the
group's. All but the first are the owner's to ask.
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
		case "promote":
			return configPromote(args[1:], stdout, stderr)
		case "resolve":
			return configResolve(args[1:], stdout, stderr)
		case "apply":
			return applyRun(args[1:], stdout, stderr)
		case "launchers":
			return launchersRun(args[1:], stdout, stderr)
		case "profiles":
			return profilesRun(args[1:], stdout, stderr)
		case "plugins":
			return pluginsRun(args[1:], stdout, stderr)
		case "skills":
			return skillsRun(args[1:], stdout, stderr)
		case "mcp":
			return serversRun(args[1:], stdout, stderr)
		case "files":
			return filesRun(args[1:], stdout, stderr)
		}
		if code, ok := rootedRun(configCmd, args, stdout, stderr); ok {
			return code
		}
	}
	fmt.Fprint(stderr, configUsage)
	return 2
}

const adoptUsage = "usage: ruki-station config adopt --preview [--json] [--out <new folder>]\n" +
	"       ruki-station config adopt [--machine-only | --profile <id>]\n"

// configAdopt shows the declarations milestone 4 takes from this machine's
// profiles (--preview), or writes them into the config root, for the next
// cycle to publish behind its preview (design 28, "Publishing adoption").
func configAdopt(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config adopt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	preview := fs.Bool("preview", false, "show the proposal, changing nothing")
	asJSON := fs.Bool("json", false, "say it as JSON")
	out := fs.String("out", "", "write the proposal into this new folder, to read")
	machineOnly := fs.Bool("machine-only", false, "write this machine's layers alone, into a root that holds the others'")
	profile := fs.String("profile", "", "write one profile the config group does not declare, by its id")
	err := fs.Parse(args)
	named := false
	fs.Visit(func(f *flag.Flag) { named = named || f.Name == "profile" })
	if err != nil || fs.NArg() != 0 || (*preview && (*machineOnly || *profile != "")) ||
		(!*preview && (*asJSON || *out != "")) || (*machineOnly && *profile != "") || (named && *profile == "") {
		fmt.Fprint(stderr, adoptUsage)
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	if !*preview {
		return configPublish(st, station.AdoptOptions{MachineOnly: *machineOnly, Profile: *profile}, stdout, stderr)
	}
	home := st.UserHome
	if *out != "" {
		abs, err := filepath.Abs(*out)
		if err != nil {
			return fail(stderr, err)
		}
		// Never into a folder Claude Code reads, nor this program's (where
		// the config root is), however the path reaches it.
		if err := aiconfig.Guarded(home, abs, st.Home); err != nil {
			fmt.Fprintf(stderr, "ruki-station: %v; name a local folder of its own\n", err)
			return 2
		}
		*out = abs
	}
	d, err := st.Proposed()
	if err != nil {
		return fail(stderr, err)
	}
	// The layout's own judgement too, as adoption makes it: profile ids,
	// and what the config cycle would hold (found by the independent review
	// of step 14c4: the preview said less than what blocks).
	if _, err := aiconfig.Layout(&d, home, "this-machine", false, ""); err != nil {
		return fail(stderr, err)
	}
	if *out != "" {
		if err := aiconfig.WriteTree(d, home, "this-machine", *out); err != nil {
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
		id := aiconfig.ProfileID(p.Folder)
		if id == "" {
			id = "none"
		}
		fmt.Fprintf(w, "\n%s, its launcher %q, declared as profiles/%s:\n", name, p.Launcher, id)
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
	inspectLaunchers(&r)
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

// configPublish writes the adoption o names into the config root.
func configPublish(st station.Station, o station.AdoptOptions, stdout, stderr io.Writer) int {
	st.Waiting = waitingSaid(configCmd, stdout)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	r, err := st.AdoptConfig(ctx, o)
	if errors.Is(err, station.ErrBlocking) {
		fmt.Fprintf(stderr, "ruki-station: %v\nNothing was written. Settle each, then adopt again; config adopt --preview says all.\n", err)
		return 1
	}
	if err != nil {
		code := workspaceFail(configCmd, stderr, err)
		if r.Unapproved {
			approvalTakenSaid(stderr, true)
		}
		return code
	}
	root, _ := st.Config().Root()
	what := fmt.Sprintf("this machine's %d Claude Code profiles", len(r.Declarations.Profiles))
	switch {
	case o.Profile != "":
		what = "the profile " + o.Profile
	case o.MachineOnly:
		what = "this machine's own layers"
	}
	fmt.Fprintf(stdout, "Adopted %s into %s: %d files written", what, root, len(r.Wrote))
	if len(r.Same) > 0 {
		fmt.Fprintf(stdout, ", %d there already as adoption writes them", len(r.Same))
	}
	fmt.Fprintln(stdout, ".")
	// Every warning is said: one may name a file carried that holds what
	// looks like a secret (found by the independent review of step 14c4).
	for _, w := range r.Declarations.Warnings {
		fmt.Fprintf(stdout, "  warning: %s\n", w)
	}
	if len(r.Wrote) == 0 {
		fmt.Fprintln(stdout, "Nothing was to write: the config root holds it already.")
		return 0
	}
	if r.Unapproved {
		fmt.Fprintln(stdout, "This machine's approval was taken back: no cycle runs here, the scheduled task's neither, before a preview of what adoption wrote is approved.")
	}
	fmt.Fprintln(stdout, "Nothing is sent yet: see what the next config cycle would send, and approve it:\n  ruki-station config preview\n  ruki-station config sync --approve <code>")
	return 0
}

// configPromote moves keys into the shared layer (design 28, R5).
func configPromote(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprint(stderr, "usage: ruki-station config promote <key>...\n")
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	st.Waiting = waitingSaid(configCmd, stdout)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := st.PromoteConfig(ctx, args); err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	fmt.Fprintf(stdout, "Promoted to the shared layer, taken out of every profile's: %s. The next config cycle publishes it.\n", strings.Join(args, ", "))
	return 0
}

// configResolve shows, or settles, a setting in conflict (design 28, R12).
func configResolve(args []string, stdout, stderr io.Writer) int {
	const usage = "usage: ruki-station config resolve <file> <pointer> --show\n       ruki-station config resolve <file> <pointer> --take <digest>|absent\n"
	if len(args) < 2 || strings.HasPrefix(args[0], "-") || strings.HasPrefix(args[1], "-") {
		fmt.Fprint(stderr, usage)
		return 2
	}
	// The pointer is taken without its first slash too: Git Bash takes one
	// that has it for a path of its own, and hands over another.
	file, ptr := filepath.ToSlash(args[0]), "/"+strings.TrimPrefix(args[1], "/")
	fs := flag.NewFlagSet("config resolve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	show := fs.Bool("show", false, "say the competing values")
	take := fs.String("take", "", "the digest of the value to take, or absent for none")
	if err := fs.Parse(args[2:]); err != nil || fs.NArg() != 0 || *show == (*take != "") {
		fmt.Fprint(stderr, usage)
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	if *show {
		values, err := st.ConflictValues(file, ptr)
		if err != nil {
			return workspaceFail(configCmd, stderr, err)
		}
		fmt.Fprintf(stdout, "%s %s, in conflict between %d values:\n", file, ptr, len(values))
		for _, v := range values {
			if v.Absent {
				fmt.Fprintf(stdout, "  %s  (no value)\n", v.Digest)
			} else {
				fmt.Fprintf(stdout, "  %s  %s\n", v.Digest, v.JSON)
			}
		}
		fmt.Fprintf(stdout, "Take one: ruki-station config resolve %s %s --take <digest>, or --take absent for none.\n", file, ptr[1:])
		return 0
	}
	st.Waiting = waitingSaid(configCmd, stdout)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := st.ResolveConfig(ctx, file, ptr, *take); err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	fmt.Fprintf(stdout, "%s %s is resolved here. The next config cycle publishes it, and every machine takes it.\n", file, ptr)
	return 0
}
