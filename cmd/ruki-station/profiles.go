package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/launchers"
	"github.com/Danielrp551/ruki-station/internal/profiles"
	"github.com/Danielrp551/ruki-station/internal/station"
)

const profilesUsage = "usage: ruki-station config profiles --preview [--json]\n" +
	"       ruki-station config profiles --create <id> [--like <id>] [--preview]\n" +
	"       ruki-station config profiles --join [--preview] | --apart <id>\n"

// profilesRun says how the profiles the config group declares this machine
// enables stand on it (design 33, "The profile layout read"), changing
// nothing; with --join it makes the folders that they share one. With --create it
// makes a new profile (design 35, E17).
func profilesRun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config profiles", flag.ContinueOnError)
	fs.SetOutput(stderr)
	preview := fs.Bool("preview", false, "say how the profiles stand, or what --create would do, changing nothing")
	asJSON := fs.Bool("json", false, "say it as JSON")
	create := fs.String("create", "", "make a new profile with this id")
	like := fs.String("like", "", "with --create, take this declared profile's settings layer")
	joins := fs.Bool("join", false, "make each profile's history folders one with those that the others share")
	apart := fs.String("apart", "", "put the folders of this profile that were joined back as they were")
	err := fs.Parse(args)
	if err == nil && fs.NArg() == 0 && (*joins || *apart != "") {
		if *create != "" || *like != "" || *asJSON || *apart != "" && (*joins || *preview) {
			fmt.Fprint(stderr, profilesUsage)
			return 2
		}
		st, err := newStation()
		if err != nil {
			return fail(stderr, err)
		}
		if *apart != "" {
			return foldersApart(st, *apart, stdout, stderr)
		}
		return foldersJoin(st, *preview, stdout, stderr)
	}
	if err != nil || fs.NArg() != 0 || *create == "" && (*like != "" || !*preview) || *create != "" && *asJSON {
		fmt.Fprint(stderr, profilesUsage)
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	if *create != "" {
		return profilesCreate(st, station.CreateOptions{ID: *create, Like: *like, Preview: *preview}, stdout, stderr)
	}
	root, machine, err := st.ConfigDeclarations()
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	declared, err := profiles.Declared(root, machine)
	if err != nil {
		return fail(stderr, err)
	}
	l, err := profiles.Read(st.UserHome, declared)
	if err != nil {
		return fail(stderr, err)
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(l); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	sayLayout(stdout, l)
	return 0
}

// profilesCreate makes the profile o names, or says what it would make.
func profilesCreate(st station.Station, o station.CreateOptions, stdout, stderr io.Writer) int {
	st.Waiting = waitingSaid(configCmd, stdout)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	r, err := st.CreateProfile(ctx, o)
	if err != nil {
		code := workspaceFail(configCmd, stderr, err)
		if r.Unapproved {
			approvalTakenSaid(stderr, true)
		}
		return code
	}
	// The owner seldom runs a command by hand: what comes next is said as
	// the commands themselves, which Claude runs for him.
	would := func(done, preview string) string {
		if o.Preview {
			return preview
		}
		return done
	}
	fmt.Fprintf(stdout, "%s %s, the profile %s, with a link to this machine's store of each folder the profiles share:\n",
		would("Made", "Would make (nothing is changed now)"), r.Folder, o.ID)
	if r.Resumed {
		fmt.Fprintln(stdout, "  The folder is what a create stopped midway left, only links to this machine's stores: taken as made.")
	}
	for _, name := range slices.Sorted(maps.Keys(r.Links)) {
		fmt.Fprintf(stdout, "    %s -> %s\n", name, r.Links[name])
	}
	if len(r.Left) > 0 {
		fmt.Fprintf(stdout, "  No link for %s: no profile here has one; Claude Code makes the profile's own at its first start.\n", strings.Join(r.Left, ", "))
	}
	fmt.Fprintln(stdout, "  No settings file, .claude.json or launcher is made in it.")
	switch {
	case r.Declared:
		fmt.Fprintf(stdout, "The config group declares the profile %s already, with its settings: it %s enabled on this machine.\n", o.ID, would("is", "would be"))
		if len(r.Undeclared) > 0 {
			fmt.Fprintf(stdout, "  Linked here, though its declaration does not list them as shared: %s.\n", strings.Join(r.Undeclared, ", "))
		}
		if len(r.Unlinked) > 0 {
			fmt.Fprintf(stdout, "  Declared shared, with no store here: %s.\n", strings.Join(r.Unlinked, ", "))
		}
	case o.Like != "":
		fmt.Fprintf(stdout, "Its settings are the profile %s's settings layer, as declared; not its machine layers, MCP servers, launch env or local.json.\n", o.Like)
	default:
		fmt.Fprintln(stdout, "Its settings layer is empty.")
	}
	if len(r.Wrote) > 0 {
		fmt.Fprintf(stdout, "%s in the config root: %s.\n", would("Wrote", "It would write"), strings.Join(r.Wrote, ", "))
	}
	if len(r.Same) > 0 {
		fmt.Fprintf(stdout, "There already as --create writes them: %s.\n", strings.Join(r.Same, ", "))
	}
	if o.Preview {
		if len(r.Wrote) > 0 {
			fmt.Fprintln(stdout, "It would take back this machine's approval of the config group: no cycle sends the new declarations before a preview of them is approved.")
		}
		like := ""
		if o.Like != "" {
			like = " --like " + o.Like
		}
		fmt.Fprintf(stdout, "To make it:\n  ruki-station config profiles --create %s%s\n", o.ID, like)
		return 0
	}
	fmt.Fprintln(stdout, "Next, in this order:")
	if r.Unapproved || len(r.Wrote) > 0 {
		approvalTakenSaid(stdout, false)
	}
	fmt.Fprintf(stdout, "  ruki-station config launchers --preview, then --apply: its launcher, %s\n", r.Launcher)
	fmt.Fprintln(stdout, "Claude Code asks to log in at the profile's first start.")
	return 0
}

// approvalTakenSaid says that this machine's approval of the config group
// was taken back, and the commands that give a new one: said on a failure
// too, which leaves it taken back (found by the independent review of step
// 14e's first commit: the person was told only the error, and every cycle
// was refused from then on).
func approvalTakenSaid(w io.Writer, failed bool) {
	if failed {
		fmt.Fprintln(w, "This machine's approval of the config group was taken back before that: no config cycle runs here, the scheduled task's neither, until a preview is approved:")
	} else {
		fmt.Fprintln(w, "  This machine's approval of the config group was taken back: no config cycle runs here, the scheduled task's neither, until a preview of what was written is approved:")
	}
	fmt.Fprintln(w, "  ruki-station config preview\n  ruki-station config sync --approve <code>")
}

// sayLayout says a layout for a person.
func sayLayout(w io.Writer, l profiles.Layout) {
	fmt.Fprintf(w, "The profiles the config group declares this machine enables, against what is in %s; nothing is changed.\n", l.Home)
	fmt.Fprintln(w, "\nThis machine's stores, the folder most profiles use for each (the default's on a tie):")
	for _, s := range l.Stores {
		fmt.Fprintf(w, "  %-16s %s\n", s.Name, orWord(s.Folder, "none: no profile has it"))
	}
	for _, p := range l.Profiles {
		fmt.Fprintf(w, "\n%s (%s)\n", p.ID, orWord(p.Folder, "no folder declared"))
		if p.Problem != "" {
			fmt.Fprintf(w, "  its declaration: %s\n", p.Problem)
		}
		if p.Folder != "" && !p.Exists {
			fmt.Fprintf(w, "  its folder %s is not there\n", p.Path)
			continue
		}
		for _, s := range p.Shared {
			kind := s.Kind
			switch s.Kind {
			case profiles.Linked:
				if s.Via != "" {
					kind += " through " + s.Via + ", another link: replacing that one would break this one"
				}
			case profiles.Elsewhere:
				kind += ", " + s.Real
			case profiles.Unreadable:
				kind += ": " + s.Err
			case profiles.Own:
				files := "files"
				if s.Files == 1 {
					files = "file"
				}
				kind += fmt.Sprintf(", %d %s, %s: config profiles --join makes it a link, and keeps it apart", s.Files, files, sayBytes(s.Bytes))
			}
			m41 := "M4-1: as it should be"
			if s.Kind != profiles.Linked && s.Kind != profiles.TheStore {
				m41 = "M4-1: config profiles --join"
			}
			declared := "declared not shared"
			if s.Declared {
				declared = "declared shared"
			}
			fmt.Fprintf(w, "  %-16s %s (%s; %s)\n", s.Name, kind, declared, m41)
		}
		for _, k := range p.Links {
			switch k.Kind {
			case profiles.AsDeclared:
				fmt.Fprintf(w, "  link %-11s %s, %s\n", k.Name, k.Kind, k.Have)
			case profiles.Other:
				fmt.Fprintf(w, "  link %-11s %s: %s, declared %s\n", k.Name, k.Kind, k.Have, k.Want)
			case profiles.InConflict:
				fmt.Fprintf(w, "  link %-11s %s: config resolve settles it\n", k.Name, k.Kind)
			case profiles.Unreadable:
				fmt.Fprintf(w, "  link %-11s %s: %s, declared %s\n", k.Name, k.Kind, k.Err, k.Want)
			default:
				fmt.Fprintf(w, "  link %-11s %s, declared %s\n", k.Name, k.Kind, k.Want)
			}
		}
		for _, b := range p.Broken {
			fmt.Fprintf(w, "  a link to a folder that is gone: %s\n", b)
		}
	}
	if len(l.Nested) > 0 {
		fmt.Fprintln(w, "\nLinks one level inside the projects folders (<key>\\memory), never touched:")
		for _, n := range l.Nested {
			gone := ""
			if n.Gone {
				gone = " (a folder that is gone)"
			}
			fmt.Fprintf(w, "  %s -> %s%s\n", n.Path, n.Target, gone)
		}
	}
	switch {
	case l.Running < 0:
		fmt.Fprintln(w, "\nWhether Claude Code runs now is not known here. config profiles --join waits until none runs.")
	default:
		fmt.Fprintf(w, "\nClaude Code programs running now (claude.exe, a launcher and what it started counted once; one run through Node is not seen): %d.\n"+
			"config profiles --join waits until none runs.\n", l.Running)
	}
}

// sayBytes says a size for a person.
func sayBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

func orWord(s, word string) string {
	if s == "" {
		return word
	}
	return s
}

// inspectLaunchers adds the launchers in Ruki's folder to r, each to the
// profile it starts, and says what is not as config launchers --apply makes
// it (design 33, L11; finding 18): config inspect read only C:\Scripts.
func inspectLaunchers(r *aiconfig.Report) {
	dir, err := launcherDir()
	if err != nil {
		return
	}
	source, err := launchSource()
	if err != nil {
		return
	}
	found, compared, err := launchers.Installed(dir, source)
	if err != nil {
		r.Notes = append(r.Notes, fmt.Sprintf("the launchers' folder %s does not read: %v", dir, err))
		return
	}
	if len(found) > 0 && !compared {
		// A development build, or one installed without its launcher: the
		// launchers are said, not judged against it (found by the
		// independent review of step 14d's third commit).
		r.Notes = append(r.Notes, fmt.Sprintf("%s is no installed launcher program: the launchers in %s are not compared with one", source, dir))
	}
	for _, f := range found {
		if f.Launch == "" || f.Err != "" {
			why := "it has no .launch"
			if f.Err != "" {
				why = "its .launch does not read: " + f.Err
			}
			r.Notes = append(r.Notes, fmt.Sprintf("the launcher %s in %s starts nothing: %s (config launchers --preview says it)", f.Name, dir, why))
			continue
		}
		i := slices.IndexFunc(r.Profiles, func(p aiconfig.Profile) bool {
			if f.File.ConfigDir == "" {
				return p.Default
			}
			return strings.EqualFold(filepath.Clean(p.ConfigDir), filepath.Clean(f.File.ConfigDir))
		})
		if i < 0 {
			r.Notes = append(r.Notes, fmt.Sprintf("the launcher %s in %s starts %s", f.Name, dir, noProfile(r.Home, f.File.ConfigDir)))
			continue
		}
		p := &r.Profiles[i]
		switch {
		case f.Foreign != "":
			p.Launchers = append(p.Launchers, f.Launch)
			p.Warnings = append(p.Warnings, f.Foreign+" is beside "+f.Launch+", and is no launcher of Ruki's: config launchers --apply refuses while it is there")
		case f.Exe == "":
			p.Launchers = append(p.Launchers, f.Launch)
			p.Warnings = append(p.Warnings, f.Launch+" has no program beside it: config launchers --apply makes it")
		default:
			p.Launchers = append(p.Launchers, f.Exe)
			if compared && !f.Current {
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s is not the installed launcher program, %s: config launchers --apply puts that in its place", f.Exe, source))
			}
		}
		if p.Default && f.File.ConfigDir != "" {
			// As sayLaunchers says of a script that names it (R12).
			p.Warnings = append(p.Warnings, f.Launch+" names the default folder: Claude Code then keeps its state in "+
				filepath.Join(p.ConfigDir, ".claude.json")+", not "+filepath.Join(r.Home, ".claude.json"))
		}
		slices.Sort(p.Launchers)
	}
}

// noProfile says the folder a launcher starts, which config inspect found
// no profile in.
func noProfile(home, dir string) string {
	if dir == "" {
		return "the default profile, " + filepath.Join(home, ".claude") + ", which is not here"
	}
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		return dir + ", a folder Claude Code has not used yet (it holds no settings.json or .claude.json)"
	}
	return dir + ", which is not here"
}
