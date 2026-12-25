// Command ruki-station keeps an AI coding workstation portable across machines.
//
// This file stays thin: parse the arguments and hand over.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/migrate"
	"github.com/Danielrp551/ruki-station/internal/repos"
)

var version = "dev"

const usage = `ruki-station keeps an AI coding workstation portable across machines.

Usage:
  ruki-station migrate plan  --from <folder> --to <folder> [--claim <folder>] [--leave <key>] [--also <path>] [--keep-entry <key>] [--json]
  ruki-station migrate apply --from <folder> --to <folder> [--claim <folder>] [--leave <key>] [--also <path>] [--keep-entry <key>] [--bridge] --yes
  ruki-station migrate sweep --from <old folder> --to <new folder> [--also <path>] [--keep-entry <key>] [--json] [--yes]
  ruki-station migrate unbridge --from <old folder> --to <new folder> [--force]
  ruki-station migrate undo  <journal folder> [--interrupted]
  ruki-station version

migrate moves a workspace folder and rewrites every Claude Code reference to
it: project folders, transcripts, memory, settings and the projects' own
files, and what refers to it from outside: the other folders Claude Code has
worked in, terminals' saved layouts, and the scripts scheduled tasks run.
plan only reads. apply keeps a journal and undoes itself if any step
fails; undo reverses a finished migration while nothing has changed since.
sweep finishes a migration that already happened, rewriting references to
the old folder that are still there, such as those a running Claude Code
wrote back; without --yes it only shows what it would rewrite.
apply --bridge leaves the old path pointing to the new one, for sessions that
started before the move and still use it, such as a plugin hook's script;
unbridge removes it once no session from before the move is running.

A project key with no transcript does not record its folder, so the plan
will not guess and reports it. Settle it with --claim, naming the folder
inside --from it belongs to, or --leave, naming the key to keep in place.
Project entries in ~/.claude.json that the move would make name one folder
are reported the same way; keep one with --keep-entry, naming its exact key.

Environment:
  RUKI_STATION_HOME  where migration journals, this machine's identity and its
                     synchronization state are kept (default: ~/.ruki-station)
  RUKI_STATION_ASKPASS
                     set to 1, this program ends at once with a failure and
                     says nothing: it is so given to the git it runs, as its
                     askpass, so that nothing can ask; never set it otherwise
`

func main() {
	// Given to git as its askpass, it answers nothing, at once (design 83):
	// whatever asks through git gets no answer, and nothing shows.
	if os.Getenv(repos.AskpassEnv) == "1" {
		os.Exit(1)
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage+syncUsage+workspaceUsage+configUsage+talkUsage+reposUsage+noticesUsage+serveUsage)
		return 2
	}
	switch args[0] {
	case "version":
		fmt.Fprintln(stdout, version)
		return 0
	case "init":
		return syncInit(args[1:], stdout, stderr)
	case "request":
		return syncRequest(args[1:], stdout, stderr)
	case "enroll":
		return syncEnroll(args[1:], stdout, stderr)
	case "join":
		return syncJoin(args[1:], stdout, stderr)
	case "sync":
		return syncRun(args[1:], stdout, stderr)
	case "leave":
		return syncLeave(args[1:], stdout, stderr)
	case "status":
		return syncStatus(args[1:], stdout, stderr)
	case "serve":
		return serveRun(args[1:], stdout, stderr)
	case "workspace":
		return workspaceRun(args[1:], stdout, stderr)
	case "config":
		return configRun(args[1:], stdout, stderr)
	case "conversations":
		return conversationsRun(args[1:], stdout, stderr)
	case "notices":
		return noticesRun(args[1:], os.Stdin, stdout, stderr)
	case "repos":
		return reposRun(args[1:], os.Stdin, stdout, stderr)
	case "migrate":
		if len(args) > 1 {
			switch args[1] {
			case "plan":
				return migratePlan(args[2:], stdout, stderr)
			case "apply":
				return migrateApply(args[2:], stdout, stderr)
			case "sweep":
				return migrateSweep(args[2:], stdout, stderr)
			case "unbridge":
				return migrateUnbridge(args[2:], stdout, stderr)
			case "undo":
				return migrateUndo(args[2:], stdout, stderr)
			}
		}
	}
	fmt.Fprint(stderr, usage+syncUsage+workspaceUsage+configUsage+talkUsage+reposUsage+noticesUsage+serveUsage)
	return 2
}

func fail(stderr io.Writer, err error) int {
	fmt.Fprintln(stderr, "ruki-station:", err)
	return 1
}

// usageFail reports a command line that names something wrongly, as a usage
// error does: exit status 2.
func usageFail(stderr io.Writer, err error) int {
	fmt.Fprintln(stderr, "ruki-station:", err)
	return 2
}

// programDir returns this program's folder: RUKI_STATION_HOME, made
// absolute, or the default one in the home folder. The program's commands
// take it from here, so the folder a migration never enters is the one in
// use (design 31, C3).
func programDir() (string, error) {
	if dir := os.Getenv(programDirEnv); dir != "" {
		// Found by the independent review of C3: a relative one turned the
		// migration's guard off without a word.
		return filepath.Abs(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return defaultProgramDir(home), nil
}

// defaultProgramDir returns this program's folder when RUKI_STATION_HOME
// names none.
func defaultProgramDir(home string) string { return filepath.Join(home, programDirName) }

// programDirName and programDirEnv name this program's folder: the scheduled
// tasks' scripts and every machine's state use them.
const (
	programDirName = ".ruki-station"
	programDirEnv  = "RUKI_STATION_HOME"
)

// stateDir returns the folder of the migration journals, in this program's.
func stateDir() (string, error) {
	dir, err := programDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "migrations"), nil
}

// keepOut names to a migration the folders it never enters: this program's
// folder in use, the default one (the scheduled tasks may log there whatever
// RUKI_STATION_HOME says, and an older one may keep journals), and the
// journals.
func keepOut(opts *migrate.Options) error {
	dir, err := programDir()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	opts.ProgramDirs = []string{dir}
	if def := defaultProgramDir(home); !strings.EqualFold(filepath.Clean(def), filepath.Clean(dir)) {
		opts.ProgramDirs = append(opts.ProgramDirs, def)
	}
	opts.Journals = filepath.Join(dir, "migrations")
	return nil
}

func moveFlags(name string, stderr io.Writer) (*flag.FlagSet, *migrate.Options) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	opts := &migrate.Options{}
	fs.StringVar(&opts.From, "from", "", "the workspace folder to move")
	fs.StringVar(&opts.To, "to", "", "where it goes; must not exist")
	fs.Func("claim", "a folder inside --from whose project key has no transcript and belongs to it (repeatable)", func(s string) error {
		opts.Claim = append(opts.Claim, s)
		return nil
	})
	fs.Func("leave", "a project key without a transcript to leave where it is (repeatable)", func(s string) error {
		opts.Leave = append(opts.Leave, s)
		return nil
	})
	alsoFlag(fs, opts)
	keepFlag(fs, opts)
	return fs, opts
}

// keepFlag adds --keep-entry, for the project entry to keep where a move
// would make several in a Claude Code state file name one folder.
func keepFlag(fs *flag.FlagSet, opts *migrate.Options) {
	fs.Func("keep-entry", "the exact key of the project entry to keep in ~/.claude.json where the move would make several name one folder; the others are cut out (repeatable)", func(s string) error {
		opts.Keep = append(opts.Keep, s)
		return nil
	})
}

// alsoFlag adds --also, for files and folders outside the move that refer to
// it and that no known tool owns.
func alsoFlag(fs *flag.FlagSet, opts *migrate.Options) {
	fs.Func("also", "a file or folder outside the move that refers to it, such as a plugin sync manifest or a launcher, to rewrite too (repeatable)", func(s string) error {
		opts.Also = append(opts.Also, s)
		return nil
	})
}

func migratePlan(args []string, stdout, stderr io.Writer) int {
	fs, opts := moveFlags("migrate plan", stderr)
	asJSON := fs.Bool("json", false, "print the plan as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fail(stderr, err)
	}
	opts.Home = home
	if err := keepOut(opts); err != nil {
		return fail(stderr, err)
	}
	p, err := migrate.Build(*opts)
	if err != nil {
		return fail(stderr, err)
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(p); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	render(stdout, p, moveHeader(p))
	fmt.Fprintln(stdout, "\nNothing has been changed.")
	return 0
}

func moveHeader(p *migrate.Plan) string {
	return fmt.Sprintf("Plan: move %s\n            to %s", p.From, p.To)
}

func migrateApply(args []string, stdout, stderr io.Writer) int {
	fs, opts := moveFlags("migrate apply", stderr)
	yes := fs.Bool("yes", false, "confirm; without it apply only shows the plan")
	bridge := fs.Bool("bridge", false, "leave a link at the old path pointing to the new one, for sessions started before the move; remove it with migrate unbridge")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fail(stderr, err)
	}
	opts.Home = home
	if err := keepOut(opts); err != nil {
		return fail(stderr, err)
	}
	if !*yes {
		p, err := migrate.Build(*opts)
		if err != nil {
			return fail(stderr, err)
		}
		render(stdout, p, moveHeader(p))
		fmt.Fprintln(stdout, "\nNothing has been changed. Run again with --yes to apply this plan.")
		return 0
	}
	dir, err := stateDir()
	if err != nil {
		return fail(stderr, err)
	}
	res, err := migrate.Apply(migrate.ApplyOptions{
		Options:  *opts,
		StateDir: dir,
		Bridge:   *bridge,
	})
	if res != nil {
		for _, w := range res.Warnings {
			fmt.Fprintln(stdout, "warning:", w)
		}
	}
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "Moved %s\n   to %s\n", res.Plan.From, res.Plan.To)
	fmt.Fprintf(stdout, "Rewrote %d references in %d files; renamed %d project folders.\n",
		res.References, res.Rewritten, len(res.Plan.KeyRenames))
	if res.DroppedEntries > 0 {
		fmt.Fprintf(stdout, "Cut %d project entries that would have named the same folder as the one kept.\n", res.DroppedEntries)
	}
	for _, l := range res.Leftovers {
		fmt.Fprintf(stdout, "still mentions the old folder (a running Claude Code wrote it back): %s\n", l)
	}
	fmt.Fprintf(stdout, "\nJournal: %s\n", res.Journal)
	fmt.Fprintf(stdout, "The originals of the rewritten files take %.1f GB there until you delete it.\n", float64(res.BackupBytes)/1e9)
	fmt.Fprintf(stdout, "To undo while nothing has changed: ruki-station migrate undo \"%s\"\n", res.Journal)
	if res.Bridged {
		fmt.Fprintf(stdout, "\nLeft a bridge at %s pointing to the new folder, for sessions started before the move.\n", res.Plan.From)
		fmt.Fprintf(stdout, "Once they have restarted: ruki-station migrate unbridge --from \"%s\" --to \"%s\"\n", res.Plan.From, res.Plan.To)
	}
	return 0
}

func migrateUnbridge(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("migrate unbridge", flag.ContinueOnError)
	fs.SetOutput(stderr)
	from := fs.String("from", "", "the old path, where the bridge is")
	to := fs.String("to", "", "the folder it points to")
	force := fs.Bool("force", false, "remove it even while sessions from before the move may run")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fail(stderr, err)
	}
	if err := migrate.Unbridge(home, *from, *to, *force); err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "Removed the bridge at %s.\n", *from)
	return 0
}

func migrateSweep(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("migrate sweep", flag.ContinueOnError)
	fs.SetOutput(stderr)
	opts := migrate.Options{}
	fs.StringVar(&opts.From, "from", "", "where the folder was before it moved")
	fs.StringVar(&opts.To, "to", "", "where it is now")
	alsoFlag(fs, &opts)
	keepFlag(fs, &opts)
	asJSON := fs.Bool("json", false, "print what would be rewritten as JSON")
	yes := fs.Bool("yes", false, "rewrite; without it the sweep only shows what it would do")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fail(stderr, err)
	}
	opts.Home = home
	if err := keepOut(&opts); err != nil {
		return fail(stderr, err)
	}
	if !*yes {
		p, err := migrate.BuildSweep(opts)
		if err != nil {
			return fail(stderr, err)
		}
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			if err := enc.Encode(p); err != nil {
				return fail(stderr, err)
			}
			return 0
		}
		render(stdout, p, fmt.Sprintf("Sweep: references to %s\n       left after it moved to %s", p.From, p.To))
		fmt.Fprintln(stdout, "\nNothing has been changed. Run again with --yes to rewrite these.")
		return 0
	}
	dir, err := stateDir()
	if err != nil {
		return fail(stderr, err)
	}
	res, err := migrate.Sweep(migrate.ApplyOptions{Options: opts, StateDir: dir})
	if res != nil {
		for _, w := range res.Warnings {
			fmt.Fprintln(stdout, "warning:", w)
		}
	}
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "Rewrote %d references in %d files.\n", res.References, res.Rewritten)
	if res.DroppedEntries > 0 {
		fmt.Fprintf(stdout, "Cut %d project entries that would have named the same folder as the one kept.\n", res.DroppedEntries)
	}
	for _, l := range res.Leftovers {
		fmt.Fprintf(stdout, "still mentions the old folder (a running Claude Code wrote it back): %s\n", l)
	}
	fmt.Fprintf(stdout, "\nJournal: %s\n", res.Journal)
	fmt.Fprintf(stdout, "To undo while nothing has changed: ruki-station migrate undo \"%s\"\n", res.Journal)
	return 0
}

func migrateUndo(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("migrate undo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	interrupted := fs.Bool("interrupted", false, "undo a migration whose process was killed before it finished")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fail(stderr, err)
	}
	var warnings []string
	if *interrupted {
		warnings, err = migrate.UndoInterrupted(fs.Arg(0))
	} else {
		warnings, err = migrate.Undo(home, fs.Arg(0))
	}
	for _, w := range warnings {
		fmt.Fprintln(stdout, "warning:", w)
	}
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintln(stdout, "Undone.")
	return 0
}

// render prints a plan for a person to read before anything is applied.
func render(w io.Writer, p *migrate.Plan, header string) {
	fmt.Fprintf(w, "%s\n\n", header)
	fmt.Fprintf(w, "Claude Code profiles found: %d %v\n", len(p.Profiles), p.Profiles)

	if len(p.Live) > 0 {
		fmt.Fprintf(w, "\nClaude Code sessions running inside the folder, to close first: %d\n", len(p.Live))
		for _, s := range p.Live {
			fmt.Fprintf(w, "  pid %-6d %s\n", s.PID, s.Name)
		}
	}

	if len(p.Busy) > 0 {
		fmt.Fprintf(w, "\nOther processes working inside the folder, to close or move out of first: %d\n", len(p.Busy))
		for _, b := range p.Busy {
			fmt.Fprintf(w, "  pid %-6d %-20s in %s\n      %s\n", b.PID, b.Name, b.Cwd, b.Advice())
		}
	}

	fmt.Fprintf(w, "\nProject folders to rename: %d\n", len(p.KeyRenames))
	for _, r := range p.KeyRenames {
		fmt.Fprintf(w, "  %s\n    -> %s\n", r.OldKey, r.NewKey)
	}

	var state, outside []migrate.Rewrite
	for _, r := range p.Rewrites {
		if r.Kind == migrate.KindAlso || r.Kind == migrate.KindWorkspace || r.Kind == migrate.KindLauncher {
			outside = append(outside, r)
		} else {
			state = append(state, r)
		}
	}
	fmt.Fprintf(w, "\nClaude Code files to rewrite: %d\n", len(state))
	byKind(w, state)
	for _, d := range p.Drops {
		fmt.Fprintf(w, "  project entries to cut from %s, as --keep-entry chose another for their folder:\n", d.Path)
		for _, k := range d.Keys {
			fmt.Fprintf(w, "    %s\n", k)
		}
	}

	fmt.Fprintf(w, "\nProject files inside the folder to rewrite: %d", len(p.InsideTree))
	byRepo(w, p.InsideTree)

	fmt.Fprintf(w, "\nFiles outside the folder that mention it, to rewrite: %d", len(outside))
	byRepo(w, outside)
	if len(p.Workspaces) > 0 {
		fmt.Fprintf(w, "  Searched the %d other folders Claude Code has worked in:\n", len(p.Workspaces))
		for _, ws := range p.Workspaces {
			fmt.Fprintf(w, "    %s\n", ws)
		}
	}
	if len(p.Tasks) > 0 {
		fmt.Fprintf(w, "\nScheduled tasks the move affects: %d\n", len(p.Tasks))
		for _, t := range p.Tasks {
			fmt.Fprintf(w, "  %s\n", t.Name)
			if t.NamesFolder {
				fmt.Fprintln(w, "      its action names the folder: change it in Task Scheduler after the move")
			}
			for _, f := range t.Files {
				fmt.Fprintf(w, "      runs beside %s, rewritten with the rest\n", f)
			}
		}
	}
	if len(p.RelativeMentions) > 0 {
		fmt.Fprintf(w, "\nCode and configuration that name the folder below the home folder, left for review: %d\n", len(p.RelativeMentions))
		fmt.Fprintln(w, "  Memory and prose that do are rewritten to the new path. Code usually joins such")
		fmt.Fprintln(w, "  a path to the home folder when it runs, so each of these needs a person's eye:")
		for _, m := range p.RelativeMentions {
			fmt.Fprintf(w, "  %4d  %s\n", m.Count, m.Path)
		}
	}
	if len(p.Unscanned) > 0 {
		fmt.Fprintf(w, "\nText files too large to scan, left as they are: %d\n", len(p.Unscanned))
		for _, u := range p.Unscanned {
			fmt.Fprintf(w, "  %s\n", u)
		}
	}

	if len(p.VirtualEnvs) > 0 {
		fmt.Fprintf(w, "\nPython virtual environments the move affects, left as they are: %d\n", len(p.VirtualEnvs))
		fmt.Fprintln(w, "  Python cannot move one: activate and the launchers pip writes keep the old path,")
		fmt.Fprintln(w, "  and an editable install of a project inside the folder stops importing. After the")
		fmt.Fprintln(w, "  move, run each one's steps, in order:")
		for _, v := range p.VirtualEnvs {
			dir := v.Path
			if !v.Outside {
				dir = migrate.MapPath(v.Path, p.From, p.To)
			}
			fmt.Fprintf(w, "  %s\n", dir)
			for _, e := range v.Editable {
				fmt.Fprintf(w, "      editable install of %s from %s\n", e.Name, e.Location)
			}
			for i, s := range v.RebuildSteps(dir, p.From, p.To) {
				fmt.Fprintf(w, "      %d. %s\n", i+1, s)
			}
		}
	}

	fmt.Fprintf(w, "\nGit worktree links to repair: %d\n", len(p.Worktrees))
	for _, wt := range p.Worktrees {
		fmt.Fprintf(w, "  %s\n", wt.Linked)
	}

	if len(p.OtherTools) > 0 {
		fmt.Fprintf(w, "\nOther tools that mention the folder, NOT migrated (their state is in SQLite):\n")
		byKind(w, p.OtherTools)
	}
	for _, x := range p.Warnings {
		fmt.Fprintf(w, "\nwarning: %s\n", x)
	}
	fmt.Fprintf(w, "\nProblems the plan refused to decide: %d\n", len(p.Problems))
	for _, pr := range p.Problems {
		fmt.Fprintf(w, "  %s\n", pr)
	}
}

// byRepo ends a heading line with how many of the files git tracks, and lists
// the repositories where they will show as uncommitted changes.
func byRepo(w io.Writer, rs []migrate.Rewrite) {
	var tracked, untracked int
	repos := map[string]int{}
	for _, r := range rs {
		if r.Tracked {
			tracked++
			repos[r.Repo]++
		} else {
			untracked++
		}
	}
	fmt.Fprintf(w, " (%d not tracked by git, %d tracked)\n", untracked, tracked)
	if tracked == 0 {
		return
	}
	fmt.Fprintln(w, "  Tracked files will show as uncommitted changes, to review with git diff:")
	names := make([]string, 0, len(repos))
	for r := range repos {
		names = append(names, r)
	}
	sort.Strings(names)
	for _, r := range names {
		fmt.Fprintf(w, "  %5d  %s\n", repos[r], r)
	}
}

func byKind(w io.Writer, rs []migrate.Rewrite) {
	type agg struct {
		files, refs int
		bytes       int64
		approx      bool
	}
	kinds := map[string]*agg{}
	for _, r := range rs {
		a := kinds[r.Kind]
		if a == nil {
			a = &agg{}
			kinds[r.Kind] = a
		}
		a.files++
		a.refs += r.Counts.Total() + r.Relative
		a.bytes += r.Bytes
		a.approx = a.approx || r.Approx
	}
	names := make([]string, 0, len(kinds))
	for k := range kinds {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		a := kinds[k]
		about := ""
		if a.approx {
			about = "~"
		}
		fmt.Fprintf(w, "  %-12s %6d files %9s%d references %10.1f MB\n", k, a.files, about, a.refs, float64(a.bytes)/1e6)
	}
}
