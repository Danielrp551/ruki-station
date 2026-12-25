package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/station"
)

// The workspace group's preview and cycle (design, step 12, sub-step 12c).

const workspaceSyncUsage = "usage: ruki-station workspace sync [--approve <code>] [--every <duration>] [--log <file>] [--unattended] [--verbose] [--deep] [lets] [caps]\n"

const workspacePreviewUsage = "usage: ruki-station workspace preview [--root <folder>] [--verbose] [--deep] [caps]\n"

// capFlags adds the caps of a workspace cycle to fs, into o: zero is each
// policy's default, which the help says.
func capFlags(fs *flag.FlagSet, o *station.WorkspaceOptions) {
	fs.IntVar(&o.MaxRemoved, "max-removed", 0, "")
	fs.IntVar(&o.MaxOverwritten, "max-overwritten", 0, "")
	fs.IntVar(&o.MaxEdits, "max-edits", 0, "")
	fs.IntVar(&o.MaxRestored, "max-restored", 0, "")
	fs.IntVar(&o.MaxNewFiles, "max-new-files", 0, "")
	fs.IntVar(&o.MaxDeleted, "max-deleted", 0, "")
	fs.Int64Var(&o.MaxNewBytes, "max-new-bytes", 0, "")
	fs.Int64Var(&o.DayNewBytes, "day-new-bytes", 0, "")
	fs.IntVar(&o.DayVersions, "day-versions", 0, "")
	fs.IntVar(&o.MaxNewCopies, "max-new-copies", 0, "")
	fs.DurationVar(&o.RewriteWait, "rewrite-wait", 0, "")
}

// negativeCap tells whether a cap was given below nothing.
func negativeCap(o station.WorkspaceOptions) bool {
	return min(o.MaxRemoved, o.MaxOverwritten, o.MaxEdits, o.MaxRestored, o.MaxNewFiles, o.MaxDeleted, o.DayVersions, o.MaxNewCopies) < 0 ||
		min(o.MaxNewBytes, o.DayNewBytes) < 0 || o.RewriteWait < 0
}

// syncArgs are workspace sync's arguments, as read.
type syncArgs struct {
	o       station.WorkspaceOptions
	every   time.Duration
	logPath string
	verbose bool
}

// parseSync reads workspace sync's arguments, false when they are not its.
func parseSync(g rootedCmd, args []string, stderr io.Writer) (syncArgs, bool) {
	fs := flag.NewFlagSet(g.say("workspace sync"), flag.ContinueOnError)
	fs.SetOutput(stderr)
	var a syncArgs
	o := &a.o
	fs.StringVar(&o.Approve, "approve", "", "the code of the last preview, to approve before the cycle")
	fs.DurationVar(&a.every, "every", 0, "run a cycle at this interval until interrupted, as the scheduled task does")
	fs.StringVar(&a.logPath, "log", "", "append what each cycle did to this file")
	fs.BoolVar(&o.Unattended, "unattended", false, "the scheduled task's run")
	fs.BoolVar(&a.verbose, "verbose", false, "show every path and note")
	fs.BoolVar(&o.Deep, "deep", false, "ask every file its size and time")
	fs.BoolVar(&o.LetIn, "let-in", false, "")
	fs.BoolVar(&o.LetGo, "let-go", false, "")
	fs.BoolVar(&o.LetThrough, "let-through", false, "")
	fs.BoolVar(&o.LetSend, "let-send", false, "")
	fs.BoolVar(&o.LetCopies, "let-copies", false, "")
	capFlags(fs, o)
	lets := func() bool { return o.LetIn || o.LetGo || o.LetThrough || o.LetSend || o.LetCopies }
	// A let is for one cycle a person looks at: in a loop it would hold for
	// every cycle of it (design, step 12, R9). A loop is the task's.
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || a.every < 0 || negativeCap(*o) ||
		a.every > 0 && (lets() || o.Approve != "") || o.Unattended && (lets() || o.Approve != "") {
		return a, false
	}
	if a.every > 0 {
		o.Unattended = true
	}
	return a, true
}

func workspaceSync(g rootedCmd, args []string, stdout, stderr io.Writer) int {
	a, ok := parseSync(g, args, stderr)
	if !ok {
		fmt.Fprint(stderr, g.say(workspaceSyncUsage))
		return 2
	}
	o, every, logPath, verbose := a.o, &a.every, &a.logPath, &a.verbose
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	o.Waiting = waitingSaid(g, stdout)
	record := func(r reconcile.WorkspaceReport, err error) {
		if *logPath == "" {
			return
		}
		if logErr := (cycleLog{path: *logPath, limit: logLimit}).recordEntry(time.Now(), loggedReport(r), err); logErr != nil {
			fmt.Fprintln(stderr, "ruki-station: the log could not be kept:", logErr)
		}
	}
	// Interrupted, a person's command withdraws its request to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *every == 0 {
		began := time.Now()
		r, did, err := runCycle(ctx, g, st, o, began)
		if err == nil || worked(r) {
			renderWorkspaceReport(g, stdout, r, *verbose)
		}
		record(r, err)
		skillsLoop(did, *logPath, stdout, stderr)
		settingsLoop(ctx, g, st, o, began, r, err, *logPath, stdout, stderr)
		reposLoop(ctx, g, st, o, began, r, err, *logPath, stdout, stderr)
		if err != nil {
			code := workspaceFail(g, stderr, err)
			// An approval given stands, though its cycle failed.
			if o.Approve != "" && !errors.Is(err, reconcile.ErrApproval) {
				if s, serr := g.of(st).WorkspaceStatus(); serr == nil && s.Approved != "" && normal(s.Approved) == normal(o.Approve) {
					fmt.Fprintf(stderr, "The approval of %s stands: the next cycle sends what it named.\n", s.Approved)
				}
			}
			return code
		}
		return 0
	}
	for {
		began := time.Now()
		r, did, err := runCycle(ctx, g, st, o, began)
		fmt.Fprintf(stdout, "%s\n", time.Now().Format(time.DateTime))
		renderWorkspaceReport(g, stdout, r, *verbose)
		record(r, err)
		skillsLoop(did, *logPath, stdout, stderr)
		settingsLoop(ctx, g, st, o, began, r, err, *logPath, stdout, stderr)
		reposLoop(ctx, g, st, o, began, r, err, *logPath, stdout, stderr)
		switch {
		case errors.Is(err, reconcile.ErrTampered), errors.Is(err, reconcile.ErrCopied), errors.Is(err, reconcile.ErrLeft),
			errors.Is(err, station.ErrLeaving), errors.Is(err, reconcile.ErrRoot), errors.Is(err, reconcile.ErrNotApproved):
			fmt.Fprintln(stderr, "ruki-station: stopped, a person must look:")
			return workspaceFail(g, stderr, err)
		case err != nil && ctx.Err() == nil:
			fmt.Fprintln(stderr, "ruki-station:", err)
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(*every):
		}
	}
}

// waitingSaid says, once, that a person's command waits for a cycle.
func waitingSaid(g rootedCmd, w io.Writer) func() {
	return func() {
		fmt.Fprintln(w, g.say("A workspace cycle is running: it was asked to stop, and this waits for it (up to 11 minutes; Ctrl-C to give up)."))
	}
}

// worked tells whether a cycle did anything worth saying.
func worked(r reconcile.WorkspaceReport) bool {
	return r.Read > 0 || r.Published > 0 || len(r.Written)+len(r.Removed)+len(r.Merged)+len(r.Kept)+len(r.Notes)+len(r.CycleNotes) > 0
}

// normal is a code as typed, without dashes, in capitals.
func normal(code string) string { return strings.ToUpper(strings.ReplaceAll(code, "-", "")) }

// loggedNotes is how many of a workspace cycle's notes its log keeps: a
// first synchronization says thousands.
const loggedNotes = 100

// loggedReport is what a workspace cycle did, as memory's log keeps it:
// what changes from cycle to cycle on the entry's first line, the notes, the
// first of them, as notes.
func loggedReport(r reconcile.WorkspaceReport) logEntry {
	// The notes on paths sorted and cut; the cycle's own whole, said first:
	// sorted among a hundred notes on paths, they were left out (design,
	// step 13, R11).
	notes := slices.Sorted(slices.Values(r.Notes))
	var header []string
	if r.Approved > 0 {
		header = append(header, fmt.Sprintf("%d as approved", r.Approved))
	}
	if len(notes) > loggedNotes {
		header = append(header, fmt.Sprintf("the first %d of %d notes on paths", loggedNotes, len(notes)))
		notes = notes[:loggedNotes]
	}
	if r.Cut {
		header = append(header, "cut, the next goes on")
	}
	h := ""
	if len(header) > 0 {
		h = "; " + strings.Join(header, ", ")
	}
	return logEntry{Report: reconcile.Report{Read: r.Read, Published: r.Published, Written: r.Written, Removed: r.Removed,
		Merged: r.Merged, Conflicts: r.Conflicts, Notes: notes}, header: h, cycleNotes: r.CycleNotes,
		kept: r.Kept, copies: r.Copies, copiesLater: r.CopiesLater}
}

// renderWorkspaceReport says what a workspace cycle did.
func renderWorkspaceReport(g rootedCmd, w io.Writer, r reconcile.WorkspaceReport, verbose bool) {
	fmt.Fprintf(w, "Read %d records of other machines.\n", r.Read)
	fmt.Fprintf(w, "Versions published: %d", r.Published)
	if r.Approved > 0 {
		fmt.Fprintf(w, ", %d of them as approved", r.Approved)
	}
	fmt.Fprintln(w, ".")
	list := func(title string, paths []string, all bool) {
		if len(paths) == 0 {
			return
		}
		fmt.Fprintf(w, "%s (%d):\n", title, len(paths))
		for i, p := range paths {
			if i == listed && !all {
				fmt.Fprintf(w, "  and %d more (--verbose shows them)\n", len(paths)-listed)
				break
			}
			fmt.Fprintf(w, "  %s\n", p)
		}
	}
	list("Files written", r.Written, verbose)
	list("Files removed", r.Removed, verbose)
	list("Files merged", r.Merged, verbose)
	list("Files kept whole, the other versions beside them as conflict copies", r.Kept, verbose)
	list("Conflicts to resolve, between <<<<<<< and >>>>>>> in each file", r.Conflicts, true)
	list("Declarations holding settings in conflict, applied nowhere until resolved", r.KeyConflicts, true)
	list("Conflict copies made, beside their files", r.Copies, true)
	list("Conflict copies published, not yet written here (each waits until it can be; a note says why)", r.CopiesLater, true)
	list(g.say("Not sent, past this machine's caps (workspace sync --let-send sends them)"), r.NotSent, verbose)
	list("Waiting to settle, rewritten in each of the last cycles", r.Rewriting, verbose)
	list("Waiting to be let in (--let-in)", r.Waiting, verbose)
	list("Folders gone here whole, their deletions waiting (--let-go)", r.Vanished, true)
	list("Other machines' changes held back here past the caps (--let-through)", r.Capped, true)
	list("Of this cycle", r.CycleNotes, true)
	list("Notes", r.Notes, verbose)
	if r.Cut {
		fmt.Fprintln(w, "The cycle stopped at its deadline, or was asked to stop: the next goes on.")
	}
}

func workspacePreview(g rootedCmd, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(g.say("workspace preview"), flag.ContinueOnError)
	fs.SetOutput(stderr)
	var o station.WorkspaceOptions
	root := new(string)
	if !g.fixed {
		root = fs.String("root", "", g.say("a folder no workspace group has yet, to see what a first synchronization would send"))
	}
	verbose := fs.Bool("verbose", false, "show every path")
	fs.BoolVar(&o.Deep, "deep", false, "ask every file its size and time")
	capFlags(fs, &o)
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || negativeCap(o) {
		usage := g.say(workspacePreviewUsage)
		if g.fixed {
			usage = strings.Replace(usage, " [--root <folder>]", "", 1)
		}
		fmt.Fprint(stderr, usage)
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	ctx := context.Background()
	fmt.Fprintln(stdout, "Reading the root: a first read of every file takes minutes.")
	if *root != "" {
		abs, err := filepath.Abs(*root)
		if err != nil {
			return usageFail(stderr, err)
		}
		plan, err := g.of(st).PreviewRoot(ctx, abs)
		if err != nil {
			return workspaceFail(g, stderr, err)
		}
		_, text := g.of(st).PreviewPaths()
		text = filepath.Join(filepath.Dir(text), "preview-root.txt")
		var send []reconcile.PlannedVersion
		for _, f := range plan.Files {
			send = append(send, reconcile.PlannedVersion{Path: f.Path, Kind: "new", Size: f.Size, Zone: f.Zone})
		}
		whole := reconcile.WorkspacePlan{Send: send, KeptOut: plan.KeptOut, Unknown: plan.Unknown, Problems: plan.Problems}
		fmt.Fprintf(stdout, g.say("What a first synchronization of %s would send, before any workspace group: nothing was changed.\n"), plan.Root)
		printPlan(stdout, whole, *verbose)
		if err := keepPlanText(text, whole); err != nil {
			fmt.Fprintln(stderr, "ruki-station: the whole preview could not be kept:", err)
		} else {
			fmt.Fprintf(stdout, "\nEvery path, in full: %s\n", text)
		}
		fmt.Fprintln(stdout, g.say("Nothing can be approved before workspace init: once the group is made, run workspace preview again there."))
		return 0
	}
	plan, err := g.of(st).WorkspacePreview(ctx, o)
	if err != nil {
		return workspaceFail(g, stderr, err)
	}
	fmt.Fprintln(stdout, g.say("Preview of this machine's next workspace cycle, as it runs once approved: nothing was changed."))
	fmt.Fprintf(stdout, "Read %d records of other machines.\n", plan.Report.Read)
	printPlan(stdout, plan, *verbose)
	_, text := g.of(st).PreviewPaths()
	if err := keepPlanText(text, plan); err != nil {
		fmt.Fprintln(stderr, "ruki-station: the whole preview could not be kept:", err)
	} else {
		fmt.Fprintf(stdout, "\nEvery path, in full: %s\n", text)
	}
	if !plan.Manifest.Whole {
		fmt.Fprintln(stdout, "The preview stopped before it read the whole root: it cannot be approved. Run it again.")
		return 1
	}
	fmt.Fprintf(stdout, g.say("\nTo send exactly this, and let this machine's cycles run, within a day:\n  ruki-station workspace sync --approve %s\n"), plan.Manifest.Code())
	return 0
}

// sizeOf says a number of bytes as a person reads it.
func sizeOf(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d bytes", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// r2Price is R2's price for a GB stored a month, in US dollars.
const r2Price = 0.015

// tempNames are folder names a program writes passing files in.
var tempNames = map[string]bool{"temp": true, "tmp": true, ".tmp": true, "temporary": true, ".runtime": true, "temporal": true}

// rewrittenSuffixes are of files a program likely keeps rewriting.
var rewrittenSuffixes = []string{".db", ".sqlite", ".sqlite3", ".ldb", ".log", "-wal", "-shm", "-journal"}

// executableExts are of files that run.
var executableExts = map[string]bool{".exe": true, ".dll": true, ".msi": true, ".bat": true, ".cmd": true, ".ps1": true,
	".scr": true, ".com": true, ".vbs": true, ".jar": true, ".sh": true}

// printPlan says what plan sends, keeps out, writes and merges, summed, the
// first of each list, every secret, and what it costs to keep.
func printPlan(w io.Writer, plan reconcile.WorkspacePlan, verbose bool) {
	first := func(n int) int {
		if verbose {
			return n
		}
		return min(n, listed)
	}
	var bytes, objects int64
	kinds := map[string]int{}
	byFolder, byType := map[string]int64{}, map[string]int64{}
	temps := map[string]int64{}
	var rewritten, runs, marked []string
	for _, v := range plan.Send {
		kinds[v.Kind]++
		// What is stored: a content new to the group, once (found by the
		// independent review of step 12c: moves and contents held already
		// were counted).
		if !v.Stored && v.Kind != "deletion" && v.Kind != "moved away" {
			bytes += v.Size
			objects++
		}
		dir := path.Dir(v.Path)
		if parts := strings.SplitN(dir, "/", 3); len(parts) > 2 {
			dir = parts[0] + "/" + parts[1]
		}
		byFolder[dir] += v.Size
		ext := strings.ToLower(path.Ext(v.Path))
		byType[cmp.Or(ext, "(none)")] += v.Size
		for _, seg := range strings.Split(path.Dir(v.Path), "/") {
			if tempNames[strings.ToLower(seg)] {
				temps[path.Dir(v.Path)] += v.Size
				break
			}
		}
		if rewrittenName(v.Path) {
			rewritten = append(rewritten, v.Path)
		}
		if executableExts[ext] {
			runs = append(runs, v.Path)
		}
		if v.Zone > 0 {
			marked = append(marked, v.Path)
		}
	}
	fmt.Fprintf(w, "\nTo send: %d versions, %s of new contents in %d objects", len(plan.Send), sizeOf(bytes), objects)
	if len(kinds) > 0 {
		var parts []string
		for _, k := range slices.Sorted(mapsKeys(kinds)) {
			parts = append(parts, fmt.Sprintf("%d %s", kinds[k], k))
		}
		fmt.Fprintf(w, " (%s)", strings.Join(parts, ", "))
	}
	fmt.Fprintln(w, ".")
	top := func(title string, m map[string]int64) {
		keys := slices.SortedFunc(mapsKeys(m), func(a, b string) int { return cmp.Or(cmp.Compare(m[b], m[a]), strings.Compare(a, b)) })
		if len(keys) == 0 {
			return
		}
		fmt.Fprintf(w, "%s:\n", title)
		for _, k := range keys[:first(len(keys))] {
			fmt.Fprintf(w, "  %10s  %s\n", sizeOf(m[k]), k)
		}
	}
	top("By folder, largest first", byFolder)
	top("By type, largest first", byType)
	largest := slices.Clone(plan.Send)
	slices.SortFunc(largest, func(a, b reconcile.PlannedVersion) int { return cmp.Compare(b.Size, a.Size) })
	if len(largest) > 0 {
		fmt.Fprintln(w, "Largest files:")
		for _, v := range largest[:first(len(largest))] {
			fmt.Fprintf(w, "  %10s  %s\n", sizeOf(v.Size), v.Path)
		}
	}
	top("In folders a program writes passing files in (temp, tmp, .runtime): look before they go", temps)
	named := func(title string, paths []string) {
		if len(paths) == 0 {
			return
		}
		fmt.Fprintf(w, "%s (%d):\n", title, len(paths))
		for _, p := range paths[:first(len(paths))] {
			fmt.Fprintf(w, "  %s\n", p)
		}
		if n := len(paths) - first(len(paths)); n > 0 {
			fmt.Fprintf(w, "  and %d more\n", n)
		}
	}
	named("Files a program likely keeps rewriting (databases, logs): each change is a version kept for good", rewritten)
	named("Files that run (programs, scripts)", runs)
	named("Files downloaded from the internet (a Mark of the Web, kept on every machine)", marked)
	fmt.Fprintf(w, "Storing it costs about %.2f USD a month at R2's price (%.3f USD a GB).\n", float64(bytes)/1e9*r2Price, r2Price)

	reasons := map[string]int{}
	var secrets, folders []string
	for _, k := range plan.KeptOut {
		reasons[k.Why]++
		if strings.HasPrefix(k.Why, "a secret") {
			secrets = append(secrets, k.Path)
		} else if k.Folder {
			folders = append(folders, k.Path)
		}
	}
	if len(plan.KeptOut) > 0 {
		fmt.Fprintf(w, "\nKept out, never sent (%d):\n", len(plan.KeptOut))
		for _, why := range slices.Sorted(mapsKeys(reasons)) {
			fmt.Fprintf(w, "  %6d  %s\n", reasons[why], why)
		}
		if len(secrets) > 0 {
			fmt.Fprintf(w, "Every secret kept out (%d):\n", len(secrets))
			for _, p := range secrets {
				fmt.Fprintf(w, "  %s\n", p)
			}
		}
		if len(folders) > 0 {
			fmt.Fprintf(w, "Folders kept out whole (%d):\n", len(folders))
			for _, p := range folders[:first(len(folders))] {
				fmt.Fprintf(w, "  %s/\n", p)
			}
		}
	}
	// What cannot be taken as it is (links, junctions, names a machine
	// cannot hold) never goes; what could not be read now goes later
	// through the caps. A path said as one is not said as the other (found
	// by the independent review of step 12c: a junction was said three
	// times, as going later).
	problem := map[string]bool{}
	for _, p := range plan.Problems {
		problem[strings.SplitN(p, ": ", 2)[0]] = true
	}
	var unread []string
	for _, u := range plan.Unknown {
		if !problem[strings.TrimSuffix(u, "/")] {
			unread = append(unread, u)
		}
	}
	named("Not taken as they are, never sent", plan.Problems)
	named("Not read now: they go later, through the caps, not as approved", unread)
	var fresh, over int
	var written int64
	for _, x := range plan.Write {
		written += x.Size
		if x.Over {
			over++
		} else {
			fresh++
		}
	}
	if len(plan.Write)+len(plan.Remove) > 0 {
		fmt.Fprintf(w, "\nTo write here: %d new files and %d written over, %s; %d removed.\n", fresh, over, sizeOf(written), len(plan.Remove))
	}
	if len(plan.Apart) > 0 {
		fmt.Fprintf(w, "Changed on two machines apart (%d), merged, a conflict copy beside the file where they cannot be:\n", len(plan.Apart))
		for _, a := range plan.Apart[:first(len(plan.Apart))] {
			var sides []string
			for _, s := range a.Sides {
				what := sizeOf(s.Size)
				if s.Deleted {
					what = "deleted"
				}
				sides = append(sides, fmt.Sprintf("%s %s %s", short(s.Machine), what, s.Time.Format(time.DateTime)))
			}
			fmt.Fprintf(w, "  %s  (%s)\n", a.Path, strings.Join(sides, "; "))
		}
	}
	if n := len(plan.Report.Copies); n > 0 {
		fmt.Fprintf(w, "Conflict copies it would make: %d.\n", n)
	}
	// Which paths keep one content whole: their notes no longer say it
	// (found by the independent review of step 13d).
	if n := len(plan.Report.Kept); n > 0 {
		fmt.Fprintf(w, "Files it would keep whole, the other versions beside them as conflict copies (%d):\n", n)
		for _, p := range plan.Report.Kept[:first(n)] {
			fmt.Fprintf(w, "  %s\n", p)
		}
	}
	if n := len(plan.CapsHold); n > 0 {
		fmt.Fprintf(w, "Without an approval, this machine's caps would hold back %d of the versions to send.\n", n)
	}
	for _, n := range plan.Report.CycleNotes {
		fmt.Fprintf(w, "  note: %s\n", n)
	}
	for _, n := range plan.Report.Notes[:first(len(plan.Report.Notes))] {
		fmt.Fprintf(w, "  note: %s\n", n)
	}
}

// rewrittenName tells whether p names a file a program likely keeps
// rewriting.
func rewrittenName(p string) bool {
	lower := strings.ToLower(p)
	return slices.ContainsFunc(rewrittenSuffixes, func(s string) bool { return strings.HasSuffix(lower, s) })
}

// short is the start of a machine's id, as a person tells it apart.
func short(machine string) string { return machine[:min(8, len(machine))] }

// mapsKeys returns m's keys.
func mapsKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// keepPlanText writes every list of plan, whole, to path, its folder made
// if needed (found by the independent review of step 12c: a machine with no
// group had none).
func keepPlanText(file string, plan reconcile.WorkspacePlan) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	var b strings.Builder
	printPlan(&b, plan, true)
	section := func(title string, lines []string) {
		fmt.Fprintf(&b, "\n%s (%d):\n", title, len(lines))
		for _, l := range lines {
			fmt.Fprintf(&b, "  %s\n", l)
		}
	}
	var send, kept, write, runs, marked, rewritten []string
	for _, v := range plan.Send {
		line := fmt.Sprintf("%-11s %10d  %s", v.Kind, v.Size, v.Path)
		if v.Zone > 0 {
			line += fmt.Sprintf("  (from the internet, zone %d)", v.Zone)
		}
		send = append(send, line)
		if executableExts[strings.ToLower(path.Ext(v.Path))] {
			runs = append(runs, v.Path)
		}
		if v.Zone > 0 {
			marked = append(marked, v.Path)
		}
		if rewrittenName(v.Path) {
			rewritten = append(rewritten, v.Path)
		}
	}
	for _, k := range plan.KeptOut {
		name := k.Path
		if k.Folder {
			name += "/"
		}
		kept = append(kept, fmt.Sprintf("%s  (%s)", name, k.Why))
	}
	for _, x := range plan.Write {
		how := "new "
		if x.Over {
			how = "over"
		}
		write = append(write, fmt.Sprintf("%s %10d  %s", how, x.Size, x.Path))
	}
	section("Every version to send", send)
	section("Files that run", runs)
	section("Files from the internet (a Mark of the Web)", marked)
	section("Files a program likely keeps rewriting", rewritten)
	section("Every path kept out", kept)
	section("Every file to write here", write)
	section("Every file to remove here", plan.Remove)
	section("What the caps would hold without an approval", plan.CapsHold)
	section("Notes", slices.Concat(plan.Report.CycleNotes, plan.Report.Notes))
	return atomicfile.Replace(file, []byte(b.String()))
}
