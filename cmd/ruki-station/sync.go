package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/station"
)

// syncUsage is the help for synchronization; its defaults are the policy's,
// read from where they are set, so the two cannot drift apart.
var syncUsage = func() string {
	p := station.DefaultPolicy()
	return fmt.Sprintf(syncHelp, p.MaxChanged, p.ChangedFloor, p.BlobLimit, p.MaxShrink, p.ShrinkFloor)
}()

const syncHelp = `
Synchronization keeps Claude Code's memory the same on every machine,
through a remote: a folder every machine can reach, such as a network share,
or a bucket of a service that speaks the S3 protocol, such as Cloudflare R2.
What is stored there is encrypted; a machine is let in only by a person
comparing fingerprints on both screens.

  ruki-station init    --remote <remote>     on the first machine
  ruki-station request --remote <remote>     on each other machine: shows its fingerprint
  ruki-station enroll                        on a machine already in: lists the machines asking
  ruki-station enroll <machine> --fingerprint <fingerprint read on that machine's screen>
  ruki-station join --fingerprint <fingerprint read on the enrolling machine's screen>
  ruki-station sync [--dry-run | --every <duration>] [--log <file>] [--verbose] [policy flags]
  ruki-station status
  ruki-station leave [--remove <machine>]... [--note <text>] [--offline]

leave leaves this machine's remote, so it can init a new one or request
another's: to take a machine away (lost, stolen, retired), delete its access
to the remote first, then leave with --remove <its id>, and start a new
remote without it; the machines that stay stop where they are and move too:
leave, then request the new remote. The same, without --remove, moves every
machine to another remote. The remote's record and this machine's state for
it are kept under sync/left; the memory files are left as they are.

A remote is --remote <folder>, or --remote s3://<bucket>[/<prefix>/] with
--endpoint <https://...> and --key-id <id>, the id of this machine's own
access key; its secret is asked for and not shown, or read from the first
line of the input when that is not a terminal, and is kept on this machine
alone, sealed. Another of this machine's groups on a bucket of the same
endpoint, region and key id gives the secret it keeps, once the bucket takes
it; --ask-secret asks for it all the same.

sync --dry-run shows what a cycle would do and changes nothing. sync --log
appends to the file what each cycle did, when it did anything, failed, or
said other notes than the cycle before; a cycle that did nothing new writes
nothing there. Policy flags,
with their defaults: --max-changed %v stops a cycle that would delete more
than that share of the files here (a move is no deletion), and with
--changed-floor %d one that would overwrite and delete more than that share
and at least that many; a share of 1 lets any change through; --blob-limit
%d is the largest file synchronized, in bytes; --max-shrink
%v and --shrink-floor %d refuse to publish a file of that many bytes or more
that lost more than that share of itself.
`

func newStation() (station.Station, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return station.Station{}, err
	}
	ruki := os.Getenv("RUKI_STATION_HOME")
	if ruki == "" {
		ruki = filepath.Join(home, ".ruki-station")
	}
	return station.Station{Home: ruki, UserHome: home, Release: version}, nil
}

func syncInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ra := addRemoteFlags(fs)
	if err := fs.Parse(args); err != nil || *ra.remote == "" || fs.NArg() != 0 {
		fmt.Fprint(stderr, "usage: ruki-station init "+remoteUsage+"\n")
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	w, err := ra.where(context.Background(), stderr, &st)
	if err != nil {
		return usageFail(stderr, err)
	}
	fp, err := st.Init(context.Background(), w)
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "This machine is the first member of the remote %s.\n", w)
	fmt.Fprintf(stdout, "Fingerprint: %s\n\n", fp)
	fmt.Fprintf(stdout, "To let another machine in, run on it:\n  ruki-station request %s\n", requestArgs(w))
	return 0
}

// requestArgs are the flags another machine names w with; for a bucket,
// with a place for that machine's own key id: each machine has its own
// access key, so that one can be taken away alone.
func requestArgs(w station.Where) string {
	if w.S3 == nil {
		return "--remote " + w.Folder
	}
	args := fmt.Sprintf("--remote s3://%s/%s --endpoint %s", w.S3.Bucket, w.S3.Prefix, w.S3.Endpoint)
	if w.S3.Region != "" {
		args += " --region " + w.S3.Region
	}
	return args + " --key-id <that machine's own key id>"
}

func syncRequest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("request", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ra := addRemoteFlags(fs)
	if err := fs.Parse(args); err != nil || *ra.remote == "" || fs.NArg() != 0 {
		fmt.Fprint(stderr, "usage: ruki-station request "+remoteUsage+"\n")
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	w, err := ra.where(context.Background(), stderr, &st)
	if err != nil {
		return usageFail(stderr, err)
	}
	id, fp, err := st.Request(context.Background(), w)
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "This machine asks to join the remote %s.\n", w)
	fmt.Fprintf(stdout, "Machine:     %s\nFingerprint: %s\n\n", id, fp)
	fmt.Fprintf(stdout, "On a machine already in, type the fingerprint read on this screen:\n  ruki-station enroll %s --fingerprint %s\n", id, fp)
	return 0
}

func syncEnroll(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("enroll", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fingerprint := fs.String("fingerprint", "", "the fingerprint shown on the machine asking to join")
	machine := ""
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		machine, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || (machine == "") != (*fingerprint == "") {
		fmt.Fprint(stderr, "usage: ruki-station enroll [<machine> --fingerprint <fingerprint>]\n")
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	ctx := context.Background()
	if machine == "" {
		asking, err := st.Requests(ctx)
		if err != nil {
			return fail(stderr, err)
		}
		if len(asking) == 0 {
			fmt.Fprintln(stdout, "No machine is asking to join.")
			return 0
		}
		fmt.Fprintln(stdout, "Machines asking to join:")
		for _, id := range asking {
			fmt.Fprintf(stdout, "  %s\n", id)
		}
		fmt.Fprintln(stdout, "\nEnroll one with the fingerprint shown on its own screen, never one read from here:\n  ruki-station enroll <machine> --fingerprint <fingerprint>")
		return 0
	}
	fp, err := st.Enroll(ctx, machine, *fingerprint)
	if errors.Is(err, reconcile.ErrFingerprint) {
		fmt.Fprintf(stderr, "ruki-station: %v\n%s", err, fingerprintHint("machine "+machine, "the keys the remote holds for it are"))
		return 1
	}
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "Machine %s is enrolled.\nFingerprint of this machine: %s\n\n", machine, fp)
	fmt.Fprintf(stdout, "On machine %s, type the fingerprint read on this screen:\n  ruki-station join --fingerprint %s\n", machine, fp)
	return 0
}

func syncJoin(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("join", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fingerprint := fs.String("fingerprint", "", "the fingerprint shown on the machine that enrolled this one")
	if err := fs.Parse(args); err != nil || *fingerprint == "" || fs.NArg() != 0 {
		fmt.Fprint(stderr, "usage: ruki-station join --fingerprint <fingerprint>\n")
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	err = st.Join(context.Background(), *fingerprint)
	if errors.Is(err, reconcile.ErrFingerprint) {
		fmt.Fprintf(stderr, "ruki-station: %v\n%s", err, fingerprintHint("the machine that enrolled this one", "the enrollment the remote holds is"))
		return 1
	}
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintln(stdout, "This machine has joined.\nSee what the first synchronization would do, changing nothing:\n  ruki-station sync --dry-run")
	return 0
}

func syncRun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	p := station.DefaultPolicy()
	dry := fs.Bool("dry-run", false, "show what a cycle would do, and change nothing")
	every := fs.Duration("every", 0, "run a cycle at this interval until interrupted")
	verbose := fs.Bool("verbose", false, "show every path and note")
	logPath := fs.String("log", "", "append what each cycle did to this file")
	fs.Float64Var(&p.MaxChanged, "max-changed", p.MaxChanged, "")
	fs.IntVar(&p.ChangedFloor, "changed-floor", p.ChangedFloor, "")
	fs.Int64Var(&p.BlobLimit, "blob-limit", p.BlobLimit, "")
	fs.Float64Var(&p.MaxShrink, "max-shrink", p.MaxShrink, "")
	fs.IntVar(&p.ShrinkFloor, "shrink-floor", p.ShrinkFloor, "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *every < 0 || (*dry && *every > 0) || (*dry && *logPath != "") {
		fmt.Fprint(stderr, "usage: ruki-station sync [--dry-run | --every <duration>] [--log <file>] [--verbose] [policy flags]\n")
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	// A log that cannot be written is said, and never stops synchronizing.
	record := func(r reconcile.Report, err error) {
		if *logPath == "" {
			return
		}
		if logErr := (cycleLog{path: *logPath, limit: logLimit}).record(time.Now(), r, err); logErr != nil {
			fmt.Fprintln(stderr, "ruki-station: the log could not be kept:", logErr)
		}
	}
	if *every == 0 {
		r, err := st.Sync(context.Background(), p, *dry)
		renderReport(stdout, r, *verbose)
		record(r, err)
		if err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	for {
		r, err := st.Sync(ctx, p, false)
		fmt.Fprintf(stdout, "%s\n", time.Now().Format(time.DateTime))
		renderReport(stdout, r, *verbose)
		record(r, err)
		switch {
		case errors.Is(err, reconcile.ErrTooManyChanges), errors.Is(err, reconcile.ErrTampered), errors.Is(err, reconcile.ErrCopied),
			errors.Is(err, reconcile.ErrLeft), errors.Is(err, station.ErrLeaving):
			return fail(stderr, fmt.Errorf("%w; stopped, a person must look", err))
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

// fingerprintHint says what to do when a fingerprint typed does not match:
// read it again where it is shown, and never take one from anywhere else.
func fingerprintHint(machine, object string) string {
	return fmt.Sprintf("Read the fingerprint again on the screen of %s, and type it as shown there.\n"+
		"If it was typed as shown, %s not that machine's: do not go on, and find out who wrote them.\n", machine, object)
}

// listed is how many paths or notes a report shows without --verbose.
const listed = 10

func renderReport(w io.Writer, r reconcile.Report, verbose bool) {
	would := ""
	if r.Preview {
		would = "would be "
		fmt.Fprintln(w, "Dry run: nothing was changed.")
	}
	fmt.Fprintf(w, "Read %d records of other machines.\n", r.Read)
	fmt.Fprintf(w, "Versions %spublished: %d.\n", would, r.Published)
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
	list("Files "+would+"written", r.Written, verbose)
	list("Files "+would+"removed", r.Removed, verbose)
	list("Files "+would+"merged", r.Merged, verbose)
	// Conflicts are always shown whole: each one waits for a person.
	list("Conflicts to resolve, between <<<<<<< and >>>>>>> in each file", r.Conflicts, true)
	list("Notes", r.Notes, verbose)
}

// memberLine is a member as status shows it.
func memberLine(m reconcile.MemberStatus) string {
	mark := ""
	switch {
	case m.TakenAway:
		mark = "  (taken away)"
	case m.Left:
		mark = "  (left for another remote)"
	}
	// This machine's own log holds what it published; the others' what it
	// read of them. Found in the first real test, where one column counting
	// both read as if this machine had read its own records.
	if m.Self {
		return fmt.Sprintf("  %s  %s  %d records published  (this machine)%s", m.Machine, m.Fingerprint, m.Read, mark)
	}
	return fmt.Sprintf("  %s  %s  %d records read%s", m.Machine, m.Fingerprint, m.Read, mark)
}

// machinesFlag collects a flag given once per machine.
type machinesFlag []string

func (m *machinesFlag) String() string { return strings.Join(*m, ",") }

func (m *machinesFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func syncLeave(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("leave", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var removed machinesFlag
	fs.Var(&removed, "remove", "a machine to take away, by its id (once for each)")
	note := fs.String("note", "", "one line for the machines that stay, as why")
	offline := fs.Bool("offline", false, "leave a remote out of reach for good, telling nobody")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, "usage: ruki-station leave [--remove <machine>]... [--note <text>] [--offline]\n")
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	name := st.RemoteName()
	taken, kept, err := st.Leave(context.Background(), removed, *note, *offline)
	if err != nil {
		return fail(stderr, err)
	}
	if name == "" {
		name = "it was set up for"
	}
	fmt.Fprintf(stdout, "This machine left the remote %s: it reads and writes nothing more there.\n", name)
	fmt.Fprintf(stdout, "The remote's record and this machine's state for it are kept in %s.\n", kept)
	fmt.Fprint(stdout, takenAway(removed, taken))
	fmt.Fprint(stdout, alsoInOthers(st, nil, taken))
	fmt.Fprint(stdout, "\nStart a new remote here:\n  ruki-station init --remote <new remote>\nor join one another machine started:\n  ruki-station request --remote <that remote>\n")
	switch {
	case len(taken) > 0:
		fmt.Fprint(stdout, "Each machine that stays stops synchronizing where this one left, and says why; on each: ruki-station leave, then request the new remote.\n")
	case !*offline:
		fmt.Fprint(stdout, "The other machines go on synchronizing there with each other, told this one left; the last of them stops. Move each when it suits you: ruki-station leave, then request the new remote.\n")
	}
	return 0
}

// takenAway says which machines a leave took away, given those named: a
// machine that had left already names what its first leave did.
func takenAway(named, taken []string) string {
	if want := slices.Sorted(slices.Values(named)); len(want) > 0 && !slices.Equal(want, taken) {
		was := "none"
		if len(taken) > 0 {
			was = strings.Join(taken, ", ")
		}
		return fmt.Sprintf("It had left already, taking away %s; the machines named now were not taken away.\n", was)
	}
	if len(taken) > 0 {
		return fmt.Sprintf("Taken away: %s. Until its access to the remote is deleted, a machine taken away can still reach it.\n", strings.Join(taken, ", "))
	}
	return ""
}

func syncStatus(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprint(stderr, "usage: ruki-station status\n")
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	// Tried a few times: a memory cycle holds the lock a moment (step 13, 13e).
	s, err := st.StatusNow()
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "Machine:     %s\nFingerprint: %s\nRemote:      %s\nEpoch:       %d\n", s.Machine, s.Fingerprint, s.Remote, s.Epoch)
	fmt.Fprintln(stdout, "Members:")
	for _, m := range s.Members {
		// This machine's own log holds what it published; the others' what
		// it read of them. Found in the first real test, where one column
		// counting both read as if this machine had read its own records.
		fmt.Fprintln(stdout, memberLine(m))
	}
	fmt.Fprintf(stdout, "Files: %d. Versions: %d, %d waiting for a parent.\n", s.Files, s.Versions, s.Waiting)
	if len(s.Unmerged) > 0 {
		fmt.Fprintf(stdout, "Not merged yet (%d):\n", len(s.Unmerged))
		for _, p := range s.Unmerged {
			fmt.Fprintf(stdout, "  %s\n", p)
		}
	}
	sayOtherGroups(stdout, st, nil)
	return 0
}
