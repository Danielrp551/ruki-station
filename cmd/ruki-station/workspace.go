package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/station"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// workspaceUsage is the help for the workspace group (design, steps 8 and
// 12); the caps' defaults are the engine's, read from where they are set.
var workspaceUsage = fmt.Sprintf(workspaceHelp, reconcile.DefaultMaxEdits, reconcile.DefaultMaxRestored, reconcile.DefaultMaxNewFiles,
	reconcile.DefaultMaxDeleted, reconcile.DefaultMaxNewBytes, reconcile.DefaultDayNewBytes, reconcile.DefaultDayVersions,
	reconcile.DefaultMaxRemoved, reconcile.DefaultMaxOverwritten, reconcile.DefaultMaxNewCopies, reconcile.DefaultRewriteWait)

const workspaceHelp = `
The workspace group keeps the files under a root folder, outside git, the
same on every machine, in a group of its own beside memory's, through a
remote of its own: another folder, or another prefix of the bucket. Its
commands are memory's, after "workspace", and a root is named where the
remote is:

  ruki-station workspace preview --root <folder>                     before any group: what a first synchronization would send
  ruki-station workspace init    --remote <remote> --root <folder>   on the first machine
  ruki-station workspace request --remote <remote> --root <folder>   on each other machine
  ruki-station workspace enroll  [<machine> --fingerprint <fingerprint>]
  ruki-station workspace join    --fingerprint <fingerprint> --group <group code>
  ruki-station workspace preview [--verbose] [--deep] [caps]
  ruki-station workspace sync    [--approve <code>] [--every <duration>] [--log <file>] [--unattended] [--verbose] [--deep] [lets] [caps]
  ruki-station workspace status
  ruki-station workspace mark    [--force]
  ruki-station workspace leave   [--remove <machine>]... [--note <text>] [--offline]
  ruki-station workspace versions <path>
  ruki-station workspace restore  <path> <id> [--to <file>] | --held [<folder>] | --deleted <folder>

What a cycle sends stays on the remote for good: a machine runs no cycle
before a person approves a preview of what it would send. preview shows what
the next cycle would send, what is kept out and why (every secret by name),
what it would write here and merge, and gives a code; sync --approve <code>
approves exactly that list, within a day, and runs the cycle. What was
approved goes out of the caps until sent or changed; anything else goes
through them. A later preview is approved the same way: a large change the
caps hold, previewed and sent as seen.

sync runs one cycle. A person's run asks a cycle that is running to stop,
waits for it (up to 11 minutes), and sends what changed at once; restore,
mark and leave wait the same way. --unattended is the scheduled task's run:
it gives way to a person's command, and files a program keeps rewriting
wait to settle. --every runs cycles at that interval, unattended. --log
appends what each cycle did to a file, saying a note or an error once.

The caps, past which what passes waits, said, until let through. Of one
change of this machine, or of a day: --max-edits %d, --max-restored %d,
--max-new-files %d, --max-deleted %d, --max-new-bytes %d, --day-new-bytes
%d, --day-versions %d. Of what another machine's change removes or writes
over here: --max-removed %d, --max-overwritten %d. Of the conflict copies a
cycle makes: --max-new-copies %d. A file rewritten in each of the last
cycles waits up to --rewrite-wait %v. The lets, each for one cycle a person
runs: --let-send (what this machine's caps held), --let-through (another
machine's change held here), --let-in (files a change of rules let in),
--let-go (the deletions of a folder gone here whole), --let-copies.

The group's formats are final: what its records and blobs hold is read by
every later version of this program.

A root is a plain folder, in no repository, holding neither this program's
folder, nor Claude Code's, nor a remote. join takes, beside the fingerprint
of the machine that enrolled this one, the group code that machine shows:
the same machines may have other groups, as a test one. A request stays on
the remote: enroll only the machines you mean to.

init and join mark the root as this machine's, in a file .ruki-root there;
a cycle stops at a root not marked so, or marked by another machine or
another group, or restored from a backup, before it writes or sends
anything. mark compares the root with what this machine last saw there and
marks it; --force marks a root that may not be this machine's as it was,
whose files then go to every machine once a new preview is approved.
`

func workspaceRun(args []string, stdout, stderr io.Writer) int {
	if code, ok := rootedRun(workspaceCmd, args, stdout, stderr); ok {
		return code
	}
	fmt.Fprint(stderr, workspaceUsage)
	return 2
}

// workspaceFail reports err, in the workspace group's words where the error
// is one the groups share: found by the independent review of step 8b, a
// workspace command told the person to run memory's leave, init or join.
func workspaceFail(g rootedCmd, stderr io.Writer, err error) int {
	switch {
	case errors.Is(err, station.ErrNotSetUp):
		fmt.Fprintln(stderr, g.say("ruki-station: this machine is not in a workspace group: run workspace init on the first machine, workspace request on any other"))
	case errors.Is(err, station.ErrLeaving):
		fmt.Fprintln(stderr, g.say("ruki-station: a workspace leave stopped midway; run ruki-station workspace leave again to finish it"))
	case errors.Is(err, reconcile.ErrNoState):
		fmt.Fprintln(stderr, g.say("ruki-station: this machine has not joined its workspace group: ruki-station workspace status says what it waits for"))
	case errors.Is(err, reconcile.ErrNotARemote):
		fmt.Fprintf(stderr, g.say("ruki-station: %v\n(for the workspace group: ruki-station workspace init there on the first machine)\n"), err)
	case errors.Is(err, reconcile.ErrNotApproved):
		fmt.Fprintf(stderr, g.say("ruki-station: %v\nSee what a cycle would send, changing nothing, and approve it by its code:\n  ruki-station workspace preview\n  ruki-station workspace sync --approve <code>\n"), err)
	default:
		return fail(stderr, err)
	}
	return 1
}

func workspaceInit(g rootedCmd, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(g.say("workspace init"), flag.ContinueOnError)
	fs.SetOutput(stderr)
	ra := addRemoteFlags(fs)
	root, rootUsage := new(string), ""
	if !g.fixed {
		root, rootUsage = fs.String("root", "", g.say("the workspace root, a folder whose files are synchronized")), " --root <folder>"
	}
	if err := fs.Parse(args); err != nil || *ra.remote == "" || (*root == "" && !g.fixed) || fs.NArg() != 0 {
		fmt.Fprint(stderr, g.say("usage: ruki-station workspace init ")+remoteUsage+rootUsage+"\n")
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	gs := g.of(st)
	w, err := ra.where(context.Background(), stderr, &gs)
	if err != nil {
		return usageFail(stderr, err)
	}
	fp, err := gs.InitWorkspace(context.Background(), w, *root)
	if err != nil && !errors.Is(err, reconcile.ErrMarkDoubt) {
		return workspaceFail(g, stderr, err)
	}
	unmarked := err
	s, err := g.of(st).WorkspaceStatus()
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, g.say("This machine is the first member of the workspace group at %s, for the files under %s.\n"), w, s.Root)
	fmt.Fprintf(stdout, "Fingerprint: %s\nGroup code:  %s\n\n", fp, s.Group)
	requestRoot := " --root <its workspace root>"
	if g.fixed {
		requestRoot = ""
	}
	fmt.Fprintf(stdout, g.say("To let another machine in, run on it:\n  ruki-station workspace request %s%s\n\n"), requestArgs(w), requestRoot)
	// What init wrote in the root is said (design, step 13d).
	if unmarked == nil {
		fmt.Fprintf(stdout, "The root is marked as this machine's, in a file %s there.\n", workspace.RootMarker)
	}
	fmt.Fprintln(stdout, g.say("Nothing is sent before a preview is approved. See what the first synchronization would send, changing nothing:\n  ruki-station workspace preview"))
	return markDoubt(g, stderr, unmarked)
}

// markDoubt says, when init or join left the root unmarked, why and what
// to run: the group stands.
func markDoubt(g rootedCmd, stderr io.Writer, err error) int {
	if err == nil {
		return 0
	}
	fmt.Fprintf(stderr, g.say("ruki-station: %v\nOnce sure the root is this machine's to synchronize as it is: ruki-station workspace mark --force\n"), err)
	return 1
}

// workspaceMark marks this machine's workspace root as its own (design,
// step 9).
func workspaceMark(g rootedCmd, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(g.say("workspace mark"), flag.ContinueOnError)
	fs.SetOutput(stderr)
	force := fs.Bool("force", false, "mark a root that may not be this machine's as it last left it")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, g.say("usage: ruki-station workspace mark [--force]\n"))
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	st.Waiting = waitingSaid(g, stdout)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	r, err := g.of(st).MarkWorkspace(ctx, *force)
	if r.Cached > 0 {
		fmt.Fprintf(stdout, "Of the %d files this machine last saw in its root, %d are as it saw them, %d missing, %d changed.\n", r.Cached, r.Here, r.Missing, r.Changed)
	}
	if err != nil {
		return workspaceFail(g, stderr, err)
	}
	for _, d := range r.Doubts {
		fmt.Fprintf(stdout, "Marked with force, though %s.\n", d)
	}
	fmt.Fprintln(stdout, g.say("The workspace root is marked as this machine's."))
	// Said: no cycle runs from now until a new preview is approved (found by
	// the independent review of step 12c: it was not).
	if r.Unapproved {
		fmt.Fprintln(stdout, g.say("Its approval was taken back: what the root holds now was never previewed. No cycle runs, the scheduled task's neither, before a new preview is approved:\n  ruki-station workspace preview\n  ruki-station workspace sync --approve <code>"))
	}
	return 0
}

func workspaceRequest(g rootedCmd, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(g.say("workspace request"), flag.ContinueOnError)
	fs.SetOutput(stderr)
	ra := addRemoteFlags(fs)
	root, rootUsage := new(string), ""
	if !g.fixed {
		root, rootUsage = fs.String("root", "", g.say("this machine's workspace root")), " --root <folder>"
	}
	if err := fs.Parse(args); err != nil || *ra.remote == "" || (*root == "" && !g.fixed) || fs.NArg() != 0 {
		fmt.Fprint(stderr, g.say("usage: ruki-station workspace request ")+remoteUsage+rootUsage+"\n")
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	gs := g.of(st)
	w, err := ra.where(context.Background(), stderr, &gs)
	if err != nil {
		return usageFail(stderr, err)
	}
	id, fp, err := gs.RequestWorkspace(context.Background(), w, *root)
	if err != nil {
		return workspaceFail(g, stderr, err)
	}
	if g.fixed {
		// Its own, fixed: the one recorded.
		if *root, err = g.of(st).Root(); err != nil {
			return fail(stderr, err)
		}
	}
	fmt.Fprintf(stdout, g.say("This machine asks to join the workspace group at %s, for the files under %s.\n"), w, *root)
	fmt.Fprintf(stdout, "Machine:     %s\nFingerprint: %s\n\n", id, fp)
	fmt.Fprintf(stdout, g.say("On a machine already in, type the fingerprint read on this screen:\n  ruki-station workspace enroll %s --fingerprint %s\n"), id, fp)
	return 0
}

func workspaceEnroll(g rootedCmd, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(g.say("workspace enroll"), flag.ContinueOnError)
	fs.SetOutput(stderr)
	fingerprint := fs.String("fingerprint", "", "the fingerprint shown on the machine asking to join")
	machine := ""
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		machine, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || (machine == "") != (*fingerprint == "") {
		fmt.Fprint(stderr, g.say("usage: ruki-station workspace enroll [<machine> --fingerprint <fingerprint>]\n"))
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	ws := g.of(st)
	ctx := context.Background()
	if machine == "" {
		asking, err := ws.Requests(ctx)
		if err != nil {
			return workspaceFail(g, stderr, err)
		}
		if len(asking) == 0 {
			fmt.Fprintln(stdout, g.say("No machine is asking to join the workspace group."))
			return 0
		}
		fmt.Fprintln(stdout, g.say("Machines asking to join the workspace group:"))
		for _, id := range asking {
			fmt.Fprintf(stdout, "  %s\n", id)
		}
		fmt.Fprintln(stdout, g.say("\nEnroll one with the fingerprint shown on its own screen, never one read from here:\n  ruki-station workspace enroll <machine> --fingerprint <fingerprint>"))
		fmt.Fprintln(stdout, "A request stays on the remote: one never enrolled is listed here for good.")
		return 0
	}
	fp, err := ws.Enroll(ctx, machine, *fingerprint)
	if errors.Is(err, reconcile.ErrFingerprint) {
		fmt.Fprintf(stderr, "ruki-station: %v\n%s", err, fingerprintHint("machine "+machine, "the keys the remote holds for it are"))
		return 1
	}
	if err != nil {
		return workspaceFail(g, stderr, err)
	}
	s, err := g.of(st).WorkspaceStatus()
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, g.say("Machine %s is enrolled in the workspace group.\n"), machine)
	fmt.Fprintf(stdout, "  Fingerprint of this machine: %s\n  Group code:                  %s\n\n", fp, s.Group)
	fmt.Fprintf(stdout, g.say("On machine %s, type both as read on this screen, each after its own flag:\n  ruki-station workspace join --fingerprint %s --group %s\n"), machine, fp, s.Group)
	return 0
}

func workspaceJoin(g rootedCmd, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(g.say("workspace join"), flag.ContinueOnError)
	fs.SetOutput(stderr)
	fingerprint := fs.String("fingerprint", "", "the fingerprint shown on the machine that enrolled this one")
	group := fs.String("group", "", "the group code shown on the machine that enrolled this one")
	if err := fs.Parse(args); err != nil || *fingerprint == "" || *group == "" || fs.NArg() != 0 {
		fmt.Fprint(stderr, g.say("usage: ruki-station workspace join --fingerprint <fingerprint> --group <group code>\n"))
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	err = g.of(st).JoinWorkspace(context.Background(), *fingerprint, *group)
	switch {
	case errors.Is(err, reconcile.ErrFingerprint):
		fmt.Fprintf(stderr, "ruki-station: %v\n%s", err, fingerprintHint("the machine that enrolled this one", "the enrollment the remote holds is"))
		return 1
	case errors.Is(err, reconcile.ErrGroup):
		fmt.Fprintf(stderr, "ruki-station: %v\n"+
			"Read the group code again on the screen of the machine that enrolled this one, and type it as shown there.\n"+
			"If it was typed as shown, the remote holds that machine's enrollment of this one in another group, as a test one: check the remote named at request.\n", err)
		return 1
	case err != nil && !errors.Is(err, reconcile.ErrMarkDoubt):
		return workspaceFail(g, stderr, err)
	}
	// What join wrote in the root is said: it said nothing was (design,
	// step 13d).
	fmt.Fprintln(stdout, g.say("This machine has joined the workspace group."))
	if err == nil {
		fmt.Fprintf(stdout, "The root is marked as this machine's, in a file %s there; nothing else is written there, and nothing sent, before a preview is approved.\n", workspace.RootMarker)
	} else {
		fmt.Fprintln(stdout, "Nothing is sent or written here before a preview is approved.")
	}
	fmt.Fprintln(stdout, g.say("See what the first synchronization would do, changing nothing:\n  ruki-station workspace preview"))
	return markDoubt(g, stderr, err)
}

func workspaceStatus(g rootedCmd, args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprint(stderr, g.say("usage: ruki-station workspace status\n"))
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	s, err := g.of(st).WorkspaceStatus()
	if err != nil {
		return workspaceFail(g, stderr, err)
	}
	fmt.Fprintf(stdout, "Machine:     %s\nFingerprint: %s\nRemote:      %s\nRoot:        %s\n", s.Machine, s.Fingerprint, s.Remote, s.Root)
	if s.Asked {
		fmt.Fprintln(stdout, g.say("\nThis machine has asked to join the workspace group: a member enrolls it, then it joins here with what that member shows."))
		sayOtherGroups(stdout, st, &g)
		return 0
	}
	fmt.Fprintf(stdout, "Group code:  %s\nEpoch:       %d\n", s.Group, s.Epoch)
	fmt.Fprintln(stdout, "Members:")
	for _, m := range s.Members {
		fmt.Fprintln(stdout, memberLine(m))
	}
	fmt.Fprintf(stdout, "Files: %d. Versions: %d, %d waiting for a parent.\n", s.Files, s.Versions, s.Waiting)
	if s.Approved == "" {
		fmt.Fprintln(stdout, g.say("Approval: none: no cycle runs before a preview is approved (ruki-station workspace preview)."))
	} else {
		fmt.Fprintf(stdout, "Approval: %s, %s; %d of the versions it named still to send.\n", s.Approved, s.ApprovedAt.Format(time.DateTime), s.ApprovedLeft)
	}
	sayLastCycle(stdout, s, "", time.Now())
	if g.name == talkCmd.name {
		sayTalk(stdout, st, false)
	}
	if len(s.Unmerged) > 0 {
		fmt.Fprintf(stdout, "Changed apart on two machines (%d):\n", len(s.Unmerged))
		for _, p := range s.Unmerged {
			fmt.Fprintf(stdout, "  %s\n", p)
		}
	}
	if len(s.Held) > 0 {
		fmt.Fprintf(stdout, "Held here by the rules or markers, kept on every machine, not synchronized here (%d):\n", len(s.Held))
		for i, h := range s.Held {
			if i == listed {
				fmt.Fprintf(stdout, "  and %d more\n", len(s.Held)-listed)
				break
			}
			fmt.Fprintf(stdout, "  %s  (%s)\n", h.Path, h.Why)
		}
	}
	printUnresolved(stdout, s.Copies, s.Marked)
	printKeyConflicts(stdout, s.KeyConflicts)
	printNotSent(stdout, s.NotSent)
	printRewriting(stdout, s.Rewriting)
	if g.name == configCmd.name {
		sayStandings(stdout, st)
	}
	if s.Unread > 0 {
		fmt.Fprintf(stdout, "The last %d bytes of this machine's state could not be read: a cycle was writing them, or they are damaged. Run status again.\n", s.Unread)
	}
	sayOtherGroups(stdout, st, &g)
	return 0
}

// printUnresolved lists every conflict copy and every file with conflict
// markers that waits to be resolved: each is a person's to do, so none is
// left out (design, step 10, 10c item 3).
func printUnresolved(w io.Writer, copies []reconcile.CopyStatus, marked []string) {
	if len(copies) > 0 {
		fmt.Fprintf(w, "Conflict copies to resolve (%d): keep what you need of each in its file, then delete the copy:\n", len(copies))
		for _, c := range copies {
			fmt.Fprintf(w, "  %s  (of %s, %s)\n", c.Path, c.Of, copyOrigin(c))
		}
	}
	if len(marked) > 0 {
		fmt.Fprintf(w, "Files with conflict markers to resolve (%d): keep what you need between the markers, then save:\n", len(marked))
		for _, p := range marked {
			fmt.Fprintf(w, "  %s\n", p)
		}
	}
}

// printRewriting lists the paths rewritten here in each of the last cycles
// that wait to settle (design, step 11b): the first of them, and how many
// more.
func printRewriting(w io.Writer, paths []string) {
	if len(paths) == 0 {
		return
	}
	fmt.Fprintf(w, "Rewritten here in each of the last cycles, waiting to settle: each goes once a cycle finds it unchanged, or once the wait has passed since its last version (%d):\n", len(paths))
	for i, p := range paths {
		if i == listed {
			fmt.Fprintf(w, "  and %d more\n", len(paths)-listed)
			break
		}
		fmt.Fprintf(w, "  %s\n", p)
	}
}

// printNotSent lists the paths whose changes here wait, unsent, past this
// machine's caps (design, step 11): the first of them, and how many more.
func printNotSent(w io.Writer, paths []string) {
	if len(paths) == 0 {
		return
	}
	fmt.Fprintf(w, "Changed here, not sent: held back past this machine's caps until let through, or kept out by a .rukiignore rule (%d):\n", len(paths))
	for i, p := range paths {
		if i == listed {
			fmt.Fprintf(w, "  and %d more\n", len(paths)-listed)
			break
		}
		fmt.Fprintf(w, "  %s\n", p)
	}
}

// copyOrigin says where a conflict copy's content came from: the machine
// that first published it, and that version's time.
func copyOrigin(c reconcile.CopyStatus) string {
	when := time.Unix(0, c.Time).Format(time.DateTime)
	if c.Machine == "" {
		return "of " + when
	}
	return "from machine " + c.Machine + ", of " + when
}

func workspaceLeave(g rootedCmd, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(g.say("workspace leave"), flag.ContinueOnError)
	fs.SetOutput(stderr)
	var removed machinesFlag
	fs.Var(&removed, "remove", "a machine to take away, by its id (once for each)")
	note := fs.String("note", "", "one line for the machines that stay, as why")
	offline := fs.Bool("offline", false, "leave a remote out of reach for good, telling nobody")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, g.say("usage: ruki-station workspace leave [--remove <machine>]... [--note <text>] [--offline]\n"))
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	// Set before the workspace's station is taken: it is a copy, and a leave
	// waiting for a cycle said nothing (found by the trial, step 12d).
	st.Waiting = waitingSaid(g, stdout)
	ws := g.of(st)
	name := ws.RemoteName()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var keyed []string
	if g.fixed && len(removed) > 0 {
		keyed, _ = st.KeyedServers() // the lists are moved aside with the root
	}
	taken, kept, err := ws.Leave(ctx, removed, *note, *offline)
	if err != nil {
		return workspaceFail(g, stderr, err)
	}
	if name == "" {
		name = "it was set up for"
	}
	fmt.Fprintf(stdout, g.say("This machine left the workspace group at %s: it reads and writes nothing more there.\n"), name)
	rootArg := " --root <folder>"
	if g.fixed {
		// Its root is its own, moved aside whole with its state.
		rootArg = ""
		fmt.Fprintf(stdout, g.say("The group's record, this machine's state for it and its root, whole, are kept in %s, with what is remembered of the profiles config apply was run over, copies of their settings files among it: in another group each is met again, with --meet.\n"), kept)
	} else {
		fmt.Fprintf(stdout, g.say("The group's record, this machine's state for it and its root are kept in %s; the workspace's files are left as they are.\n"), kept)
	}
	fmt.Fprint(stdout, takenAway(removed, taken))
	if len(taken) > 0 && len(keyed) > 0 {
		for i, name := range keyed {
			keyed[i] = serverName(name)
		}
		fmt.Fprintf(stdout, "A machine taken away keeps the keys that it had of these MCP servers; to leave it without them, make each anew at its service: %s\n", strings.Join(keyed, ", "))
	}
	fmt.Fprint(stdout, alsoInOthers(st, &g, taken))
	fmt.Fprint(stdout, g.say("If a scheduled task runs workspace sync here, remove it: each run now stops, logged.\n  Unregister-ScheduledTask -TaskName 'ruki-station workspace sync' -Confirm:$false\n"))
	fmt.Fprintf(stdout, g.say("\nStart a new workspace group here:\n  ruki-station workspace init --remote <new remote>%s\nor join one another machine started:\n  ruki-station workspace request --remote <that remote>%s\n"), rootArg, rootArg)
	switch {
	case len(taken) > 0:
		fmt.Fprint(stdout, g.say("Each machine that stays stops synchronizing where this one left, and says why; on each: ruki-station workspace leave, then request the new remote.\n"))
	case !*offline:
		fmt.Fprint(stdout, g.say("The other machines go on there with each other, told this one left; the last of them stops. Move each when it suits you: ruki-station workspace leave, then request the new remote.\n"))
	}
	return 0
}

// alsoIn says, of the machines a leave took away from one group, which the
// other group, other (memory's station or the workspace's), still lists,
// and how to take them away there too: both groups share each machine's
// identity (design, step 8, revision item 8).
//
// One leave takes them all away: found by the independent review of step
// 8b, a line for each left the group at the first, and the second was
// refused. A group whose state cannot be read now is said so, not taken for
// one without them.
func alsoIn(other station.Station, name, leave string, taken []string) string {
	var still, unknown []string
	var why error
	for _, m := range taken {
		switch has, err := other.Lists(m); {
		case err != nil:
			unknown, why = append(unknown, m), err
		case has:
			still = append(still, m)
		}
	}
	var b strings.Builder
	if len(still) > 0 {
		fmt.Fprintf(&b, "The %s group still has %s as a member: take it away there too, from a machine that stays:\n ", name, strings.Join(still, ", "))
		b.WriteString(" " + leave)
		for _, m := range still {
			b.WriteString(" --remove " + m)
		}
		b.WriteString("\n")
	}
	if len(unknown) > 0 {
		fmt.Fprintf(&b, "Whether the %s group still has %s could not be told now (%v): its status says.\n", name, strings.Join(unknown, ", "), why)
	}
	return b.String()
}

// alsoInOthers says alsoIn of every group but g (memory's when g is nil),
// and once, when any is said, that the bucket's access key cuts a machine
// from every group at once.
func alsoInOthers(st station.Station, g *rootedCmd, taken []string) string {
	var b strings.Builder
	if g != nil {
		b.WriteString(alsoIn(st, "memory", "ruki-station leave", taken))
	}
	for _, o := range rootedCmds {
		if g == nil || o.name != g.name {
			b.WriteString(alsoIn(o.of(st), o.name, "ruki-station "+o.name+" leave", taken))
		}
	}
	if b.Len() > 0 {
		b.WriteString("Deleting a machine's access key on the bucket cuts it from every group at once.\n")
	}
	return b.String()
}
