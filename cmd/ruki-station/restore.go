package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// workspace versions and workspace restore (design, step 11, sub-step 11c).

const versionsUsage = `usage: ruki-station workspace versions <path>

Lists the versions of a file of the workspace this machine knows, each
before those it came from: its id (what restore takes), what it is, when its
file was dated, the machine that sent it, its size and content, and marks:
here (this machine's), head (none came after it). The path is below the root,
as the group names it, or a file below the root as this system names it.
For a folder, lists the files below it the group deleted.
`

const restoreUsage = `usage:
  ruki-station workspace restore <path> <id> [--to <file>]
  ruki-station workspace restore --held [<folder>]
  ruki-station workspace restore --deleted <folder>

Brings back what the remote keeps, every version of every file:

  <path> <id>        writes that version of the file (ids from workspace
                     versions) in its place: only where this machine's version
                     is the file's last and the file holds it or is gone, never
                     over a change not sent. The next cycle sends it as any
                     change. --to writes it to another file instead, which
                     must not exist.
  --held [<folder>]  puts back this machine's versions over every file the caps
                     held below the folder (the whole root by default), a move
                     whole: what those changes held was never sent, and is
                     gone. A new file held is left as it is.
  --deleted <folder> brings back every file below the folder the group deleted,
                     as it last was; not conflict copies (deleting one resolves
                     it), nor a file moved (what it held lives on elsewhere),
                     nor one whose deletion this machine has not taken in (run
                     a cycle first). A folder, not the whole root.

A folder as it was at a time is not brought back: deletions keep no time.
`

func workspaceVersions(g rootedCmd, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(g.say("workspace versions"), flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, g.say(versionsUsage)) }
	if err := fs.Parse(args); err != nil {
		return 2
	}
	args = fs.Args()
	if len(args) != 1 {
		fmt.Fprint(stderr, g.say(versionsUsage))
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	v, err := g.of(st).WorkspaceVersions(args[0])
	if err != nil {
		return workspaceFail(g, stderr, err)
	}
	printVersions(stdout, v)
	return 0
}

// printVersions says a path's versions, its copies and what was deleted
// below it.
func printVersions(w io.Writer, v reconcile.PathVersions) {
	if len(v.Versions) == 0 && len(v.Deleted) == 0 {
		fmt.Fprintf(w, "This machine knows no version of %s.\n", v.Path)
		return
	}
	if len(v.Versions) > 0 {
		fmt.Fprintf(w, "Versions of %s, each before those it came from:\n", v.Path)
	}
	for _, x := range v.Versions {
		var marks []string
		if x.Here {
			marks = append(marks, "here")
		}
		if x.Head {
			marks = append(marks, "head")
		}
		if !x.Restorable && x.Kind != "deletion" {
			marks = append(marks, "not restorable here")
		}
		from := "from an unknown machine"
		if x.Machine != "" {
			from = fmt.Sprintf("from %s, change %d", x.Machine, x.Change)
		}
		when := "-"
		if x.Time != 0 {
			when = time.Unix(0, x.Time).Format(time.DateTime)
		}
		line := fmt.Sprintf("  %s  %-13s  %s  %s", x.ID, x.Kind, when, from)
		if x.Kind != "deletion" {
			line += fmt.Sprintf("  %d bytes, content %s", x.Size, x.Content)
		}
		if len(x.Parents) > 0 {
			line += "  after " + strings.Join(x.Parents, ", ")
		}
		if len(marks) > 0 {
			line += "  (" + strings.Join(marks, ", ") + ")"
		}
		fmt.Fprintln(w, line)
	}
	if len(v.Copies) > 0 {
		fmt.Fprintf(w, "Its conflict copies (%d):\n", len(v.Copies))
		for _, c := range v.Copies {
			fmt.Fprintf(w, "  %s  (%s)\n", c.Path, copyOrigin(c))
		}
	}
	if len(v.Deleted) > 0 {
		fmt.Fprintf(w, "Deleted below it (%d), what restore --deleted brings back:\n", len(v.Deleted))
		for i, p := range v.Deleted {
			if i == listed {
				fmt.Fprintf(w, "  and %d more\n", len(v.Deleted)-listed)
				break
			}
			fmt.Fprintf(w, "  %s\n", p)
		}
	}
}

func workspaceRestore(g rootedCmd, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(g.say("workspace restore"), flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, g.say(restoreUsage)) }
	to := fs.String("to", "", "write the version to this file, which must not exist")
	held := fs.Bool("held", false, "put back this machine's versions over the files the caps held")
	deleted := fs.Bool("deleted", false, "bring back the files below the folder the group deleted")
	if err := fs.Parse(reorder(args)); err != nil {
		return 2
	}
	rest := fs.Args()
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	st.Waiting = waitingSaid(g, stdout)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var r reconcile.RestoreReport
	switch {
	case *held && !*deleted && *to == "" && len(rest) <= 1:
		folder := ""
		if len(rest) == 1 {
			folder = rest[0]
		}
		r, err = g.of(st).RestoreHeldWorkspace(ctx, folder)
	case *deleted && !*held && *to == "" && len(rest) == 1:
		r, err = g.of(st).RestoreDeletedWorkspace(ctx, rest[0])
	case !*held && !*deleted && len(rest) == 2:
		r, err = g.of(st).RestoreWorkspace(ctx, rest[0], rest[1], *to)
	default:
		fmt.Fprint(stderr, g.say(restoreUsage))
		return 2
	}
	if err != nil {
		return workspaceFail(g, stderr, err)
	}
	printRestored(stdout, r)
	return restoreCode(r)
}

// restoreCode is how a restore ends: files it could not do are a failure,
// said (found by the independent review of step 11c: they ended in 0).
func restoreCode(r reconcile.RestoreReport) int {
	if len(r.Failed) > 0 {
		return 1
	}
	return 0
}

// printRestored says what a restore did.
func printRestored(w io.Writer, r reconcile.RestoreReport) {
	if len(r.Wrote)+len(r.Removed)+len(r.Failed) == 0 {
		fmt.Fprintln(w, "Nothing to bring back.")
	}
	for _, p := range r.Wrote {
		fmt.Fprintf(w, "Written: %s\n", p)
	}
	for _, p := range r.Removed {
		fmt.Fprintf(w, "Removed: %s\n", p)
	}
	for _, n := range r.Notes {
		fmt.Fprintln(w, n)
	}
}

// reorder puts the flags of args before the rest, so flags may follow the
// path, as people type them.
func reorder(args []string) []string {
	var flags, rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--to" || a == "-to":
			flags = append(flags, a)
			if i+1 < len(args) {
				flags = append(flags, args[i+1])
				i++
			}
		case strings.HasPrefix(a, "-"):
			flags = append(flags, a)
		default:
			rest = append(rest, a)
		}
	}
	return append(flags, rest...)
}
