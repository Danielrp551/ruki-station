package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/launch"
	"github.com/Danielrp551/ruki-station/internal/launchers"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/profiles"
)

const launchersUsage = "usage: ruki-station config launchers --preview | --apply [--claude <claude.exe>]\n" +
	"       ruki-station config launchers --renew\n"

// launcherDir is the launchers' folder (design 33, D14d-5), outside both
// install folders, so that installing a release never touches it; a test
// sets its own.
var launcherDir = func() (string, error) {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" || !filepath.IsAbs(local) {
		return "", errors.New("LOCALAPPDATA names no folder: launchers are made on Windows")
	}
	return filepath.Join(local, "Programs", "ruki-launchers"), nil
}

// launchSource is the ruki-launch.exe installed beside this program, which
// each launcher is a copy of; a test sets its own.
var launchSource = func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(exe), "ruki-launch.exe"), nil
}

// launcherSearches are the PATHs a launcher's name is looked up in: on
// Windows the one new terminals get, from the registry, and this shell's; a
// test sets its own.
var launcherSearches = searchesOS

// pathExts are the extensions cmd and PowerShell try, lower case.
func pathExts() []string {
	var out []string
	for _, e := range strings.Split(os.Getenv("PATHEXT"), ";") {
		if e = strings.ToLower(strings.TrimSpace(e)); strings.HasPrefix(e, ".") && !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		out = []string{".com", ".exe", ".bat", ".cmd"}
	}
	return out
}

// launchersRun shows (--preview) or makes (--apply) the launchers this
// machine's declarations call for (design 33, "Making the launchers").
func launchersRun(args []string, stdout, stderr io.Writer) int {
	set := flag.NewFlagSet("config launchers", flag.ContinueOnError)
	set.SetOutput(stderr)
	preview := set.Bool("preview", false, "show the launchers, changing nothing")
	apply := set.Bool("apply", false, "make them")
	renew := set.Bool("renew", false, "bring the programs of those that are there to this release, and nothing else")
	claude := set.String("claude", "", `the real Claude Code (default ~\.local\bin\claude.exe)`)
	ways := 0
	if err := set.Parse(args); err == nil && set.NArg() == 0 {
		for _, way := range []bool{*preview, *apply, *renew} {
			if way {
				ways++
			}
		}
	}
	if ways != 1 || *renew && *claude != "" {
		fmt.Fprint(stderr, launchersUsage)
		return 2
	}
	if *renew {
		return launchersRenew(stdout, stderr)
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	root, machine, err := st.ConfigDeclarations()
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	declared, err := profiles.Declared(root, machine)
	if err != nil {
		return fail(stderr, err)
	}
	dir, err := launcherDir()
	if err != nil {
		return fail(stderr, err)
	}
	source, err := launchSource()
	if err != nil {
		return fail(stderr, err)
	}
	program := filepath.Join(st.UserHome, ".local", "bin", "claude.exe")
	if *claude != "" {
		if program, err = filepath.Abs(*claude); err != nil {
			return fail(stderr, err)
		}
	}
	if *apply {
		// One apply at a time: the folder's files are read, then written.
		// The lock is in the folder it keeps (found by the independent
		// review of the second commit: two program folders took two locks).
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fail(stderr, err)
		}
		l, err := lockfile.Acquire(filepath.Join(dir, launchers.LockName))
		if errors.Is(err, lockfile.ErrHeld) {
			fmt.Fprintln(stderr, "ruki-station: another config launchers --apply is running: try again once it ends")
			return 1
		}
		if err != nil {
			return fail(stderr, err)
		}
		defer func() { _ = l.Release() }()
	}
	o := launchers.Options{Home: st.UserHome, Dir: dir, Source: source, Program: program,
		Searches: launcherSearches(), Exts: pathExts()}
	plan, err := launchers.Preview(declared, o)
	if err != nil {
		return fail(stderr, err)
	}
	sayPlan(stdout, plan, *apply)
	if !*apply {
		return 0
	}
	if len(plan.Problems) > 0 {
		fmt.Fprintln(stderr, "ruki-station: nothing was made: settle the problems above, then preview again")
		return 1
	}
	done, err := launchers.Apply(plan, time.Now())
	sayDone(stdout, plan, done)
	if err != nil {
		return fail(stderr, err)
	}
	return 0
}

// launchersRenew has the launchers that are there follow the release: it is the
// installer's last step, and needs nothing of the group.
func launchersRenew(stdout, stderr io.Writer) int {
	dir, err := launcherDir()
	if err != nil {
		return fail(stderr, err)
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintln(stdout, "There are no launchers of Ruki's here.")
		return 0
	}
	source, err := launchSource()
	if err != nil {
		return fail(stderr, err)
	}
	l, err := lockfile.Acquire(filepath.Join(dir, launchers.LockName))
	if errors.Is(err, lockfile.ErrHeld) {
		fmt.Fprintln(stderr, "ruki-station: config launchers is running: try again once it ends")
		return 1
	}
	if err != nil {
		return fail(stderr, err)
	}
	defer func() { _ = l.Release() }()
	r, err := launchers.Renew(dir, source, time.Now())
	switch {
	case len(r.Exes) > 0:
		fmt.Fprintf(stdout, "Launchers brought to this release: %s.\n", strings.Join(r.Exes, ", "))
	case r.There == 0 && err == nil:
		fmt.Fprintln(stdout, "There are no launchers of Ruki's here.")
	case len(r.Left) == 0 && err == nil:
		fmt.Fprintln(stdout, "The launchers are of this release already.")
	}
	for _, name := range slices.Sorted(maps.Keys(r.Left)) {
		fmt.Fprintf(stdout, "Left as it was, %s: %s.\n", name, oneLine(errors.New(r.Left[name])))
	}
	if err != nil {
		return fail(stderr, err)
	}
	return 0
}

// sayPlan says a plan for a person.
func sayPlan(w io.Writer, p launchers.Plan, apply bool) {
	if apply {
		fmt.Fprintf(w, "Launchers in %s, for the profiles the config group declares this machine enables:\n", p.Dir)
	} else {
		fmt.Fprintf(w, "Launchers in %s, for the profiles the config group declares this machine enables; nothing is changed.\n", p.Dir)
	}
	fmt.Fprintf(w, "Each starts %s and is a copy of %s", p.Program, p.Source)
	if p.SourceDigest != "" {
		fmt.Fprintf(w, " (SHA-256 %s)", p.SourceDigest[:16])
	}
	fmt.Fprintf(w, ".\n\n")
	for _, l := range p.Launchers {
		profile := "CLAUDE_CONFIG_DIR=" + l.File.ConfigDir
		if l.File.ConfigDir == "" {
			profile = "CLAUDE_CONFIG_DIR removed (the default profile)"
		}
		fmt.Fprintf(w, "  %-16s %-10s program %-7s .launch %-7s %s\n", l.Profile.Launcher, l.Profile.ID, l.Exe, l.Launch, profile)
	}
	if len(p.Launchers) > 0 {
		fmt.Fprintf(w, "  Each clears %s. Inside a Claude Code session, the default's keeps the session's CLAUDE_CONFIG_DIR.\n", strings.Join(launchers.Unset, ", "))
	}
	if len(p.Kept) > 0 {
		fmt.Fprintln(w, "\nNo launcher for:")
		for _, k := range p.Kept {
			fmt.Fprintf(w, "  %s: %s runs %s in %s, which is kept: %s\n", k.Profile.ID, k.Profile.Launcher, k.Command, k.Shell, k.Why)
		}
	}
	if len(p.Problems) > 0 {
		fmt.Fprintln(w, "\nProblems, which keep --apply from changing anything:")
		for _, s := range p.Problems {
			fmt.Fprintf(w, "  %s\n", s)
		}
	}
	sayList(w, "Files in the folder Ruki did not make, never touched:", p.Foreign)
	sayList(w, "Launchers in the folder no profile gets, left as they are (each still runs first for its name once the folder is first):", p.Extra)
	sayList(w, "Launchers moved aside and writes stopped midway, which --apply removes when nothing runs them:", p.Leftovers)
	if len(p.Names) > 0 {
		fmt.Fprintln(w, "\nWhat each name runs now:")
		for _, n := range p.Names {
			fmt.Fprintf(w, "  %s\n", n.Name)
			for _, r := range n.Runs {
				fmt.Fprintf(w, "    %s: %s\n", r.Search, sayRuns(r.Commands))
				for _, c := range r.Before {
					fmt.Fprintf(w, "      %s is in the machine PATH, which comes before the user PATH: it stays first\n", c)
				}
			}
		}
		fmt.Fprintln(w, "  (A PowerShell alias or function, and a doskey macro, come before any of these; they are not read.)")
	}
	sayPath(w, p)
}

// sayPath says where the launchers' folder stands in the user PATH, and the
// command that puts it first, keeping the value's kind: the user PATH may
// name variables (design 33, L12).
func sayPath(w io.Writer, p launchers.Plan) {
	if len(p.Launchers) == 0 {
		return
	}
	var shadows []string
	for _, l := range p.Launchers {
		shadows = append(shadows, l.Shadows...)
	}
	if p.UserAt == 0 {
		fmt.Fprintln(w, "\nThe folder is first in the user PATH.")
		return
	}
	if p.UserAt > 0 {
		fmt.Fprintf(w, "\nThe folder is in the user PATH, but not first (place %d).\n", p.UserAt+1)
	} else {
		fmt.Fprintln(w, "\nThe folder is not in the user PATH.")
	}
	fmt.Fprint(w, pathCommand(p.Dir))
	if len(shadows) > 0 {
		fmt.Fprintf(w, "Once it is first, the launchers come before: %s.\n", strings.Join(shadows, ", "))
	}
}

// pathCommand is what a person runs in PowerShell to put dir first in the
// user PATH: every entry that is dir however it is written (a variable in
// it, quotes, a trailing backslash) taken out, dir put first, the value
// kept as one that names variables, and the change told to Windows (found
// by the independent review of the second commit: an entry spelled with a
// variable was left in, beside the new one).
func pathCommand(dir string) string {
	return "To put it first, in PowerShell, once --apply has made the launchers:\n" +
		"  $k = 'HKCU:\\Environment'; $d = " + psQuote(dir) + "\n" +
		"  $p = @((Get-Item $k).GetValue('Path', '', 'DoNotExpandEnvironmentNames') -split ';' | " + pathFilter + ")\n" +
		"  Set-ItemProperty $k Path ((@($d) + $p) -join ';') -Type ExpandString\n" +
		"  [Environment]::SetEnvironmentVariable('RUKI_PATH_CHANGED', $null, 'User')\n" +
		"The last line removes a variable that is not there: it tells Windows the environment changed.\n" +
		"Then restart Warp and VS Code, and in a new terminal check where.exe claude, Get-Command claude -All,\n" +
		"and in Git Bash type -a claude.\n"
}

// pathFilter keeps the entries of the user PATH, split, that are not $d,
// the launchers' folder, however it is written.
const pathFilter = `Where-Object { $_ -and [Environment]::ExpandEnvironmentVariables($_).Trim('"').TrimEnd('\') -ne $d }`

// psQuote quotes s for PowerShell, in single quotes: each of the four
// characters PowerShell takes for a single quote is doubled (found by the
// independent review of the second commit: a typographic apostrophe in a
// home's name ended the string).
func psQuote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		if strings.ContainsRune("'\u2018\u2019\u201a\u201b", r) {
			b.WriteRune(r)
		}
		b.WriteRune(r)
	}
	b.WriteByte('\'')
	return b.String()
}

// sayRuns says what each shell runs, the shells that run one command
// together.
func sayRuns(commands []string) string {
	var parts []string
	done := map[int]bool{}
	for i, c := range commands {
		if done[i] {
			continue
		}
		var shells []string
		for j := i; j < len(commands); j++ {
			if commands[j] == c {
				shells = append(shells, launchers.Shells[j])
				done[j] = true
			}
		}
		parts = append(parts, strings.Join(shells, ", ")+" "+orNothing(c))
	}
	return strings.Join(parts, "; ")
}

// sayDone says what an apply did.
func sayDone(w io.Writer, p launchers.Plan, d launchers.Done) {
	fmt.Fprintln(w)
	switch {
	case len(d.Exes) == 0 && len(d.Launches) == 0:
		fmt.Fprintln(w, "Every launcher was already as it should be.")
	default:
		if len(d.Exes) > 0 {
			fmt.Fprintf(w, "Wrote the program of: %s.\n", strings.Join(d.Exes, ", "))
		}
		if len(d.Launches) > 0 {
			fmt.Fprintf(w, "Wrote the .launch of: %s.\n", strings.Join(d.Launches, ", "))
		}
	}
	sayList(w, "Removed:", d.Removed)
	sayList(w, "Still running, removed by the next --apply:", d.Running)
	if len(p.Launchers) > 0 {
		fmt.Fprintf(w, "\nTo check one without starting Claude Code, in PowerShell:\n"+
			"  $env:%s = '1'; & %s; Remove-Item Env:%s\n", launch.ExplainVar,
			psQuote(filepath.Join(p.Dir, p.Launchers[0].Profile.Launcher+".exe")), launch.ExplainVar)
	}
}

func sayList(w io.Writer, title string, items []string) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(w, "\n%s\n", title)
	for _, s := range items {
		fmt.Fprintf(w, "  %s\n", s)
	}
}

func orNothing(s string) string {
	if s == "" {
		return "nothing"
	}
	return s
}
