package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/repos"
	"github.com/Danielrp551/ruki-station/internal/station"
)

const reposUsage = `ruki-station repos [--verbose]
  Says, changing nothing, the repositories below the workspace root here and
  on the other machines (design 83): which are here already, which wait for
  your yes, which come by themselves, which could not come and why, which
  have no remote on GitHub and stay where they are, which are gone, and the
  work that is on no remote, here and there, as of each record's time. The
  workspace group leaves every repository's folder out, as git keeps it: each
  machine keeps a record of its own in the config group, written by its
  scheduled config cycle at most every six hours.
ruki-station repos clone [--preview] [--owner <owner> --account <account>]...
ruki-station repos clone --stop <owner>
  Clones here, in this console, the repositories of the other machines that
  are not here, owner by owner: it shows each owner's, their size and the
  disk that would be left, and asks for the GitHub account that reads them
  here. An empty answer leaves the owner for now, asked again next time; the
  answer never leaves it for good: it is not asked again here, nor said in
  the notices (repos still lists it), until --owner and --account say yes to
  it. The clone's URL names that account: Git Credential Manager picks that
  account's credential by it, and may ask you to sign in once; where git's
  helper is gh, only gh's active account is served. This program never sees
  a credential. A yes covers the owner's repositories that appear on another
  machine later: they come by themselves, by the scheduled config cycle, one
  at a time, never on battery nor on a metered connection, and are said.
  Only into a folder that is free, never over anything, and never in one
  whose name begins with a dot (but .github): such a repository is for a
  clone by hand. What is removed or moved on a machine is remembered as gone
  there, and never cloned back, nor anything below it. Each clone gets the
  settings that travel: pushing turned off where it was, the repository's
  own user name and e-mail. Nothing is ever pushed, pulled, fetched,
  switched, stashed or committed in a repository here. --owner and --account
  say yes to owners without a question, also to one with nothing waiting now
  or said yes to before (its account is then the one given); --preview only
  shows, and writes nothing; --stop takes the yes to an owner back, and
  touches nothing cloned. Ctrl-C, or an end of input at a question, stops it
  and keeps nothing of that run's answers.
`

// cloneTime bounds one clone in the owner's console: the largest measured
// (82) was 131 MB.
const cloneTime = time.Hour

func reposRun(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "clone" {
		return reposClone(args[1:], stdin, stdout, stderr)
	}
	fs := flag.NewFlagSet("repos", flag.ContinueOnError)
	fs.SetOutput(stderr)
	verbose := fs.Bool("verbose", false, "name every repository")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, reposUsage)
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	m, err := st.ReposMachine()
	if err != nil {
		return fail(stderr, err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	state, choices, seen, err := repos.Peek(ctx, m, false)
	if err != nil {
		return fail(stderr, err)
	}
	sayHere(stdout, state, *verbose)
	sayChoices(stdout, choices, seen, *verbose)
	return 0
}

// sayHere says this machine's own record.
func sayHere(w io.Writer, st repos.State, verbose bool) {
	switch {
	case st.Scanned == 0 && len(st.Known) == 0:
		fmt.Fprint(w, "Here: not scanned yet; the scheduled config cycle scans the repositories at its next turn.")
	case st.Scanned == 0:
		fmt.Fprintf(w, "Here: %d repositories, as this machine's record says; not scanned whole yet.", len(st.Known))
	default:
		fmt.Fprintf(w, "Here: %d repositories, scanned whole %s.", len(st.Known), atTime(st.Scanned))
	}
	if st.Cut != 0 {
		fmt.Fprintf(w, " A scan of %s was cut at its time: nothing was taken for gone by it, and a whole one is tried again within the hour.", atTime(st.Cut))
	}
	switch {
	case st.Recorded == 0:
		fmt.Fprintln(w, " The record for the other machines is not written yet.")
	case st.Due:
		fmt.Fprintf(w, " The record for the other machines was written %s; a newer one waits for its time.\n", atTime(st.Recorded))
	default:
		fmt.Fprintf(w, " The record for the other machines was written %s.\n", atTime(st.Recorded))
	}
	var unpushed []string
	for _, k := range st.Known {
		if k.Unpushed() {
			unpushed = append(unpushed, pathShown(k.Path)+": "+unpushedSaid(k))
		}
	}
	reposList(w, "With work on no remote, as of the scan", unpushed, verbose)
	var problems []string
	for _, p := range st.Problems {
		problems = append(problems, pathShown(p))
	}
	reposList(w, "What the scan could not read", problems, verbose)
	var owners []string
	for _, o := range st.Owners {
		owners = append(owners, fmt.Sprintf("%s, read by %s, since %s", o.Name, o.Account, atTime(o.At)))
	}
	slices.Sort(owners)
	reposList(w, "Owners whose repositories are cloned here", owners, true)
	var staging []string
	for _, s := range st.Staging {
		staging = append(staging, fmt.Sprintf("%s, since %s", pathShown(strings.TrimSuffix(s.Path, repos.StagingSuffix)), atTime(s.At)))
	}
	reposList(w, "A clone under way, or one stopped midway that the next turn or repos clone takes away", staging, true)
}

func atTime(unix int64) string { return time.Unix(unix, 0).Format("2006-01-02 15:04") }

func unpushedSaid(r repos.Repo) string {
	var parts []string
	if r.Commits > 0 {
		parts = append(parts, plural(r.Commits, "commit", "commits")+" on no remote")
	}
	if r.Stashes > 0 {
		parts = append(parts, plural(r.Stashes, "stash", "stashes"))
	}
	if r.Changed {
		parts = append(parts, "changes not committed")
	}
	return strings.Join(parts, ", ")
}

// sayChoices says what this machine does of the other machines' records.
func sayChoices(w io.Writer, choices []repos.Choice, seen []repos.RecordSeen, verbose bool) {
	if len(seen) == 0 {
		fmt.Fprintln(w, "No other machine's record has come yet: each writes its own at its scheduled config cycle.")
		return
	}
	for _, s := range seen {
		if s.Err != nil {
			fmt.Fprintf(w, "The record of machine %s does not read, and nothing of it is done: %v\n", machineSaid(s.Machine), s.Err)
			continue
		}
		fmt.Fprintf(w, "The record of machine %s, made %s: %d repositories, %d gone there.\n", machineSaid(s.Machine), atTime(s.Record.At), len(s.Record.Repos), len(s.Record.Gone))
	}
	by := map[repos.Kind][]string{}
	waiting := map[string]int{}
	var there []string
	for _, ch := range choices {
		line := pathShown(ch.Repo.Path)
		switch ch.Kind {
		case repos.Waiting:
			waiting[ch.Remote.Owner]++
			line += " (" + ch.Remote.Owner + ", " + sizeOf(ch.Repo.Git+ch.Repo.Tree) + ")"
		case repos.Taken, repos.Barred, repos.Tried, repos.Unknown, repos.Outer, repos.BelowGone:
			line += ": " + ch.Why
			if ch.Try != nil && ch.Try.Why != "" {
				line += " (" + ch.Try.Why + ")"
			}
		case repos.ToClone:
			if ch.Try != nil {
				line += fmt.Sprintf(" (tried %s: %s)", atTime(ch.Try.At), ch.Try.Kind.Said())
			}
		}
		by[ch.Kind] = append(by[ch.Kind], line)
		if ch.Kind != repos.GoneThere && ch.Repo.Unpushed() {
			there = append(there, fmt.Sprintf("%s: %s, as of %s", pathShown(ch.Repo.Path), unpushedSaid(ch.Repo), atTime(ch.At)))
		}
	}
	var counts []string
	for _, o := range repos.Owners(waiting) {
		counts = append(counts, fmt.Sprintf("%s (%d)", o, waiting[o]))
	}
	if len(counts) > 0 {
		fmt.Fprintf(w, "Waiting for your yes, of %s: ruki-station repos clone.\n", strings.Join(counts, ", "))
	}
	for _, k := range []struct {
		kind  repos.Kind
		title string
	}{
		{repos.HereAlready, "Here already"},
		{repos.ToClone, "To be cloned by the scheduled config cycle, or by repos clone"},
		{repos.Waiting, "Waiting for your yes"},
		{repos.Declined, "Never cloned here, as you said (repos clone --owner <owner> --account <account> says yes)"},
		{repos.Outer, "Waiting for the repository around them"},
		{repos.Tried, "Could not be cloned (repos clone tries them again)"},
		{repos.Taken, "Something else is at their path here: nothing is done"},
		{repos.Barred, "Never cloned here by this program (clone it by hand where you choose)"},
		{repos.BelowGone, "Below a repository gone here: never cloned, nor its folder made again"},
		{repos.NoURL, "With no remote on GitHub: they stay on their machine"},
		{repos.GoneHere, "Gone from here: never cloned back"},
		{repos.GoneThere, "Gone on the other machine: they stay here"},
		{repos.Unknown, "Not known now"},
	} {
		reposList(w, k.title, by[k.kind], verbose || k.kind == repos.Tried || k.kind == repos.GoneThere)
	}
	reposList(w, "With work on no remote on the other machine, as of its record", there, verbose)
}

func machineSaid(machine string) string { return machine[:min(8, len(machine))] }

// reposClone is the owner's first clone, and every later one by hand.
func reposClone(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("repos clone", flag.ContinueOnError)
	fs.SetOutput(stderr)
	preview := fs.Bool("preview", false, "only show what would be cloned")
	stopOwner := fs.String("stop", "", "take the yes to this owner back")
	var owners, accounts []string
	fs.Func("owner", "an owner to say yes to (with --account)", func(v string) error { owners = append(owners, v); return nil })
	fs.Func("account", "the account that reads the owner's repositories here", func(v string) error { accounts = append(accounts, v); return nil })
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || len(owners) != len(accounts) ||
		*stopOwner != "" && (*preview || len(owners) > 0) {
		fmt.Fprint(stderr, reposUsage)
		return 2
	}
	for i := range owners {
		if !repos.IsLogin(owners[i]) || !repos.IsLogin(accounts[i]) {
			return usageFail(stderr, fmt.Errorf("%q and %q are not an owner and an account as GitHub names them", owners[i], accounts[i]))
		}
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	m, err := st.ReposMachine()
	if err != nil {
		return fail(stderr, err)
	}
	if *stopOwner != "" {
		s, err := repos.Open(m)
		if err != nil {
			return fail(stderr, err)
		}
		defer s.Close()
		done, err := s.Withdraw(*stopOwner)
		switch {
		case err != nil:
			return fail(stderr, err)
		case !done:
			fmt.Fprintf(stdout, "No yes to %s is remembered here.\n", *stopOwner)
		default:
			fmt.Fprintf(stdout, "Nothing of %s is cloned here any more by itself; what was cloned stays as it is.\n", *stopOwner)
		}
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return cloneIn(ctx, m, *preview, owners, accounts, stdin, stdout, stderr)
}

// answer is what the owner said of an owner at the question.
type answer struct {
	owner, account string
	never          bool
}

// cloneIn is repos clone over m's repositories: the preview and the
// questions, with no lock held while a question waits, then the yeses and the
// clones under the lock. A preview writes nothing.
func cloneIn(ctx context.Context, m repos.Machine, preview bool, owners, accounts []string, stdin io.Reader, stdout, stderr io.Writer) int {
	before, choices, seen, err := repos.Peek(ctx, m, true)
	if err != nil {
		return fail(stderr, err)
	}
	for _, r := range seen {
		if r.Err != nil {
			fmt.Fprintf(stdout, "The record of machine %s does not read, and nothing of it is cloned: %v\n", machineSaid(r.Machine), r.Err)
		}
	}
	byOwner := map[string][]repos.Choice{}
	var order []string
	var all int64
	count := 0
	declined := map[string]int{}
	for _, ch := range choices {
		switch ch.Kind {
		case repos.Waiting, repos.ToClone:
		case repos.Declined:
			declined[ch.Remote.Owner]++
			continue
		default:
			continue
		}
		key := ch.Remote.OwnerKey()
		if _, ok := byOwner[key]; !ok {
			order = append(order, key)
		}
		byOwner[key] = append(byOwner[key], ch)
		all += ch.Repo.Git + ch.Repo.Tree
		count++
	}
	slices.Sort(order)
	given := map[string]string{}
	for i := range owners {
		given[strings.ToLower(owners[i])] = accounts[i]
	}
	var answers []answer
	// An owner given with nothing waiting now is a yes all the same (found
	// by the independent review of 16a, C4).
	for i := range owners {
		if _, waiting := byOwner[strings.ToLower(owners[i])]; waiting {
			continue
		}
		answers = append(answers, answer{owner: owners[i], account: accounts[i]})
		if n := declinedOf(declined, owners[i]); n > 0 {
			if preview {
				fmt.Fprintf(stdout, "A yes to %s, read by %s, would take back the never said before, and %s.\n", owners[i], accounts[i], theyCome(n, true))
			} else {
				fmt.Fprintf(stdout, "Yes to %s, read by %s: the never said before is taken back, and %s.\n", owners[i], accounts[i], theyCome(n, false))
			}
			continue
		}
		fmt.Fprintf(stdout, "%s has nothing that waits here now: %s.\n", owners[i], accountSaid(before, owners[i], accounts[i], preview))
	}
	for _, o := range repos.Owners(declined) {
		if _, given := given[strings.ToLower(o)]; given {
			continue
		}
		fmt.Fprintf(stdout, "%s: %s, never cloned here, as you said (repos clone --owner %s --account <account> says yes).\n",
			o, plural(declined[o], "repository", "repositories"), o)
	}
	if len(order) == 0 {
		if len(answers) == 0 {
			fmt.Fprintln(stdout, "Nothing of the other machines waits to be cloned here (ruki-station repos says it all).")
			return 0
		}
		return settle(ctx, m, answers, preview, stdout, stderr)
	}
	sayRoom(stdout, m, all, count, len(order))
	var lines *prompter
	asking := len(owners) == 0 && !preview
	if asking {
		lines = newPrompter(stdin)
	}
	for _, key := range order {
		list := byOwner[key]
		name := list[0].Remote.Owner
		var size int64
		for _, ch := range list {
			size += ch.Repo.Git + ch.Repo.Tree
		}
		fmt.Fprintf(stdout, "\n%s: %s, %s\n", name, plural(len(list), "repository", "repositories"), sizeOf(size))
		for _, ch := range list {
			fmt.Fprintf(stdout, "  %s (%s)%s\n", pathShown(ch.Repo.Path), sizeOf(ch.Repo.Git+ch.Repo.Tree), settingsSaid(ch.Repo))
		}
		if list[0].Kind == repos.ToClone {
			would := "they are cloned now"
			if preview {
				would = "they would be cloned"
			}
			// An account given for an owner said yes to before is the one
			// that reads it from now on (found by the independent review of
			// 16a, N5).
			if account := given[key]; account != "" && !strings.EqualFold(account, list[0].Owner.Account) {
				answers = append(answers, answer{owner: name, account: account})
				fmt.Fprintf(stdout, "%s: %s; %s.\n", name, accountSaid(before, name, account, preview), would)
				continue
			}
			fmt.Fprintf(stdout, "You said yes to %s, read by %s: %s.\n", name, list[0].Owner.Account, would)
			continue
		}
		if preview {
			continue
		}
		if account := given[key]; account != "" {
			answers = append(answers, answer{owner: name, account: account})
			fmt.Fprintf(stdout, "Yes to %s, read by %s.\n", name, account)
			continue
		}
		if !asking {
			fmt.Fprintf(stdout, "%s is left for now: nothing of it is cloned.\n", name)
			continue
		}
		a, err := ask(ctx, lines, stdout, name)
		if err != nil {
			fmt.Fprintln(stdout)
			if ctx.Err() == nil {
				fmt.Fprintln(stdout, "The input ended at a question.")
			}
			fmt.Fprintln(stdout, "Stopped: what you answered now is not remembered.")
			return stopped(stdout, before.ApprovedNames())
		}
		switch {
		case a.never:
			answers = append(answers, a)
			fmt.Fprintf(stdout, "Never %s here: it is remembered, not asked again, nor said, until repos clone --owner %s --account <account> says yes.\n", name, name)
		case a.account == "":
			fmt.Fprintf(stdout, "%s is left for now: nothing of it is cloned, and it is asked again at the next repos clone.\n", name)
		default:
			answers = append(answers, a)
			fmt.Fprintf(stdout, "Yes to %s, read by %s.\n", name, a.account)
		}
	}
	if preview {
		return 0
	}
	// Nothing answered and nothing said yes to before that waits: nothing to
	// remember nor to clone, and no lock to wait for (found by the
	// independent review of 16a, F6).
	if len(answers) == 0 && !slices.ContainsFunc(order, func(key string) bool { return byOwner[key][0].Kind == repos.ToClone }) {
		fmt.Fprintln(stdout, "\nNothing is cloned now.")
		return 0
	}
	return settle(ctx, m, answers, false, stdout, stderr)
}

// accountSaid says what a yes given to owner with account does, or would.
func accountSaid(before repos.State, owner, account string, preview bool) string {
	o, ok := before.Approved(owner)
	switch {
	case ok && strings.EqualFold(o.Account, account):
		return fmt.Sprintf("the yes to it stays, read by %s", account)
	case ok && preview:
		return fmt.Sprintf("it would be read by %s from now on, not by %s", account, o.Account)
	case ok:
		return fmt.Sprintf("it is read by %s from now on, not by %s", account, o.Account)
	case preview:
		return fmt.Sprintf("a yes would be remembered, read by %s", account)
	}
	return fmt.Sprintf("the yes is remembered, read by %s, and what of it appears later comes by itself", account)
}

// theyCome says that n repositories come, or would.
func theyCome(n int, would bool) string {
	switch {
	case n == 1 && would:
		return "its repository would come"
	case n == 1:
		return "its repository comes"
	case would:
		return fmt.Sprintf("its %d repositories would come", n)
	}
	return fmt.Sprintf("its %d repositories come", n)
}

// lockWait is how long the answers wait for the scheduled turn to let the
// repositories go: a turn ends by its tenth minute.
var lockWait = 11 * time.Minute

// settle remembers the answers, under the lock, then clones what the yeses
// let come, one at a time, and says what it did, and truly what is left. A
// stopped run remembers nothing (found by the independent review of 16a,
// N3), and the answers wait for a turn that holds the lock, or are said not
// kept (N8).
func settle(ctx context.Context, m repos.Machine, answers []answer, preview bool, stdout, stderr io.Writer) int {
	if preview {
		return 0
	}
	if ctx.Err() != nil {
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, "Stopped: what you answered now is not remembered.")
		return 1
	}
	s, err := openWaiting(ctx, m, stdout)
	if err != nil {
		if len(answers) > 0 {
			fmt.Fprintln(stdout, "What you answered now is not remembered.")
		}
		if ctx.Err() != nil {
			return 1
		}
		return fail(stderr, err)
	}
	defer s.Close()
	if ctx.Err() != nil {
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, "Stopped: what you answered now is not remembered.")
		return stopped(stdout, s.State.ApprovedNames())
	}
	for _, a := range answers {
		if a.never {
			err = s.Decline(a.owner)
		} else {
			err = s.Approve(a.owner, a.account)
		}
		if err != nil {
			return fail(stderr, err)
		}
	}
	if ctx.Err() != nil {
		fmt.Fprintln(stdout)
		return stopped(stdout, s.State.ApprovedNames())
	}
	stoppedAt := false
	cloned, failed := s.CloneAll(ctx, true, cloneTime, func(ch repos.Choice) {
		fmt.Fprintf(stdout, "Cloning %s (%s) as %s...", pathShown(ch.Repo.Path), sizeOf(ch.Repo.Git+ch.Repo.Tree), ch.Owner.Account)
	}, func(ch repos.Choice, out repos.Outcome) {
		switch {
		case out.Done:
			fmt.Fprintf(stdout, " done, in %s.\n", out.Took.Round(time.Second))
			if out.LFS {
				fmt.Fprintln(stdout, "  Its files kept by Git LFS are pointers here: git lfs pull in it brings them.")
			}
		case out.Failure == repos.FailStopped:
			fmt.Fprintln(stdout, " stopped.")
		default:
			fmt.Fprintf(stdout, " not cloned: %s.\n", whySaid(out))
			if hint := failureHint(out.Failure, ch); hint != "" {
				fmt.Fprintln(stdout, "  "+hint)
			}
		}
		if out.Failure == repos.FailDisk {
			stoppedAt = true
			fmt.Fprintf(stdout, "The rest waits: free %s more on this disk, then run repos clone again.\n", sizeOf(int64(min(out.Short, 1<<62)))) //nolint:gosec // bounded above
		}
	})
	if ctx.Err() != nil {
		fmt.Fprintln(stdout)
		return stopped(stdout, s.State.ApprovedNames())
	}
	if err := s.Refresh(ctx); err != nil {
		fmt.Fprintln(stderr, "ruki-station:", err)
	}
	fmt.Fprintf(stdout, "\nCloned: %d. Not cloned: %d.\n", cloned, failed)
	if failed > 0 || stoppedAt {
		return 1
	}
	return 0
}

// openWaiting opens m's repositories, waiting while the scheduled turn has
// them, saying so once.
func openWaiting(ctx context.Context, m repos.Machine, stdout io.Writer) (*repos.Session, error) {
	deadline := time.Now().Add(lockWait)
	said := false
	for {
		s, err := repos.Open(m)
		if !errors.Is(err, repos.ErrBusy) || time.Now().After(deadline) {
			return s, err
		}
		if !said {
			fmt.Fprintln(stdout, "Another command is at the repositories now, the scheduled turn or another repos clone: this waits for it to end (Ctrl-C gives up, and then what you answered is not remembered).")
			said = true
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// stopped says what a Ctrl-C leaves: the yeses said stay, and what of them
// is not here comes by the scheduled config cycle by itself (found by the
// independent review of 16a, C3).
func stopped(stdout io.Writer, yes []string) int {
	if len(yes) == 0 {
		fmt.Fprintln(stdout, "Stopped. Nothing more is cloned now, and no owner has a yes here.")
		return 1
	}
	slices.Sort(yes)
	fmt.Fprintf(stdout, "Stopped. The yes to %s stays: what of them is not here comes by itself, by the scheduled config cycle, or by repos clone again (--stop takes a yes back).\n",
		strings.Join(slices.Compact(yes), ", "))
	return 1
}

// sayRoom says what the clones take of the disk, and what would be left.
func sayRoom(stdout io.Writer, m repos.Machine, all int64, repositories, owners int) {
	fmt.Fprintf(stdout, "The other machines have %s that are not here, of %s: %s with what they check out.",
		plural(repositories, "repository", "repositories"), plural(owners, "owner", "owners"), sizeOf(all))
	if m.Free == nil {
		fmt.Fprintln(stdout)
		return
	}
	free, err := m.Free(m.Root)
	if err != nil {
		fmt.Fprintf(stdout, " The disk's free space could not be read here (%v): no clone starts until it can.\n", err)
		return
	}
	fmt.Fprintf(stdout, " The disk here has %s free, and keeps %s free", sizeOf(int64(min(free, 1<<62))), sizeOf(int64(min(m.Floor, 1<<62)))) //nolint:gosec // bounded above
	room := int64(0)
	if free > m.Floor {
		room = int64(min(free-m.Floor, 1<<62)) //nolint:gosec // bounded above
	}
	toFree := int64(min(m.Floor-min(free, m.Floor), 1<<62)) + all - room //nolint:gosec // bounded above
	switch {
	case all <= room:
		fmt.Fprintf(stdout, ": after all of them, %s would be left above that.\n", sizeOf(room-all))
	case room == 0:
		// Below the floor already: what to free is what takes the disk back
		// to it, and then all of them (found by the independent review of
		// 16a, N6).
		fmt.Fprintf(stdout, ": none of them fits now; free %s more for all of them.\n", sizeOf(toFree))
	default:
		fmt.Fprintf(stdout, ": only part of them fits, %s of %s; free %s more for all of them.\n", sizeOf(room), sizeOf(all), sizeOf(toFree))
	}
}

// prompter reads the console only while a question asks: never ahead, nor
// while git runs, whose own prompt must get every line typed (found by the
// independent review of 16a, N4).
type prompter struct {
	r       *bufio.Reader
	pending chan line
}

type line struct {
	text string
	err  error
}

func newPrompter(in io.Reader) *prompter { return &prompter{r: bufio.NewReader(in)} }

// next waits for the next line, or for ctx. A read begun is waited for by
// the next question when ctx ended this one: none is begun twice.
func (p *prompter) next(ctx context.Context) (string, error) {
	if p.pending == nil {
		p.pending = make(chan line, 1)
		go func(ch chan line) {
			t, err := p.r.ReadString('\n')
			ch <- line{t, err}
		}(p.pending)
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case l := <-p.pending:
		p.pending = nil
		if l.text == "" && l.err != nil {
			return "", l.err
		}
		return l.text, nil
	}
}

// ask asks for the account that reads an owner's repositories here: an
// account, never, or nothing for now. A Ctrl-C is an error, and so is an end
// of input: on Windows a Ctrl-C ends a console read with nothing before the
// program hears of it, and nothing is not a yes nor a no (found by the
// independent review of 16a, N3).
func ask(ctx context.Context, in *prompter, out io.Writer, owner string) (answer, error) {
	fmt.Fprintf(out, "A yes covers what of %s appears later on the other machines too: it is cloned here by itself.\n", owner)
	for range 3 {
		fmt.Fprintf(out, "Clone them? Type the GitHub account that reads them here (its user name), or never (for good), or nothing (for now): ")
		l, err := in.next(ctx)
		if err != nil {
			return answer{}, err
		}
		l = strings.TrimSpace(l)
		switch {
		case l == "":
			return answer{owner: owner}, nil
		case strings.EqualFold(l, "never"):
			return answer{owner: owner, never: true}, nil
		case repos.IsLogin(l):
			return answer{owner: owner, account: l}, nil
		}
		fmt.Fprintf(out, "%q is not an account's name as GitHub gives them.\n", l)
	}
	return answer{owner: owner}, nil
}

// declinedOf is how many repositories of owner wait, said never to.
func declinedOf(declined map[string]int, owner string) int {
	for o, n := range declined {
		if strings.EqualFold(o, owner) {
			return n
		}
	}
	return 0
}

// whySaid is why a clone was not made, in a few words and git's own.
func whySaid(out repos.Outcome) string {
	said := out.Failure.Said()
	if out.Why == "" || out.Why == said {
		return said
	}
	return said + " (" + out.Why + ")"
}

// pathShown is a path of another machine's record as it may be shown on a
// console: a character that would move or color the screen is not shown.
func pathShown(p string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, p)
}

// settingsSaid says the settings that travel with a repository.
func settingsSaid(r repos.Repo) string {
	var parts []string
	if r.NoPush {
		parts = append(parts, "pushing off")
	}
	if r.Name != "" || r.Email != "" {
		parts = append(parts, "its own user")
	}
	if r.LFS {
		parts = append(parts, "Git LFS files as pointers")
	}
	if len(parts) == 0 {
		return ""
	}
	return "; " + strings.Join(parts, ", ")
}

// failureHint says what to do of a clone that failed.
func failureHint(f repos.Failure, ch repos.Choice) string {
	switch f {
	case repos.FailAccess:
		return fmt.Sprintf("Sign in to GitHub as %s when the credential helper asks (Git Credential Manager does; where the helper is gh, only gh's active account is served), or say another account: ruki-station repos clone --stop %s, then repos clone again.", ch.Owner.Account, ch.Remote.Owner)
	case repos.FailSSO:
		return "Authorize the account's token for the organization's single sign-on on GitHub, then run repos clone again."
	case repos.FailPath:
		return "Move what is at its path, or leave it: nothing is cloned over anything."
	case repos.FailCheckout:
		return "A file of it has a name or a path this system refuses: clone it by hand where you choose."
	}
	return ""
}

// reposTurnDue tells whether the repositories' turn runs after a cycle: a
// scheduled one of the config group, that ended well and was not cut.
func reposTurnDue(ctx context.Context, g rootedCmd, o station.WorkspaceOptions, r reconcile.WorkspaceReport, cycleErr error) bool {
	return g.name == configCmd.name && o.Unattended && cycleErr == nil && !r.Cut && ctx.Err() == nil
}

// reposLoop is the repositories' turn after a scheduled config cycle that
// ended well and whole, as the settings' turns are (found by the
// independent review of 16a, C6: it ran after a stop that wants a person):
// the scan and the record at most every six hours, then the clones of
// approved owners that wait (D16-6). Said and logged as the settings' turns
// are.
func reposLoop(ctx context.Context, g rootedCmd, st station.Station, o station.WorkspaceOptions, began time.Time, r reconcile.WorkspaceReport, cycleErr error, logPath string, stdout, stderr io.Writer) {
	if !reposTurnDue(ctx, g, o, r, cycleErr) {
		return
	}
	t, err := st.ReposTurn(ctx, began)
	if errors.Is(err, station.ErrNoRepos) {
		return
	}
	var done, notes []string
	if t.Busy {
		notes = append(notes, "another command is at work on them: the next cycle goes on")
	}
	switch {
	case t.Scanned && t.Complete:
		done = append(done, fmt.Sprintf("scanned here: %d", t.Found))
	case t.Scanned:
		notes = append(notes, "the scan was cut at its time: nothing is taken for gone, and a whole scan is tried again within the hour")
	}
	if t.Recorded {
		done = append(done, "this machine's record written, for the other machines")
	}
	for _, p := range t.Cloned {
		done = append(done, "cloned "+pathShown(p))
	}
	for _, f := range t.Failed {
		notes = append(notes, "not cloned, "+pathShown(f))
	}
	if t.Held != "" {
		notes = append(notes, "the clones that wait are held: "+t.Held)
	}
	if err != nil {
		notes = append(notes, "not all could be done: "+oneLine(err))
	}
	for _, line := range slices.Concat(done, notes) {
		fmt.Fprintf(stdout, "Repositories: %s\n", line)
	}
	if logPath == "" {
		return
	}
	if err := (cycleLog{path: logPath, limit: logLimit}).recordSettings(time.Now(), "repositories", done, notes); err != nil {
		fmt.Fprintln(stderr, "ruki-station: the log could not be kept:", err)
	}
}

// reposList says items under a title, a few of them unless all.
func reposList(w io.Writer, title string, items []string, all bool) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(w, "  %s (%d):\n", title, len(items))
	for i, it := range items {
		if !all && i == 5 {
			fmt.Fprintf(w, "    and %d more (repos --verbose names them)\n", len(items)-i)
			break
		}
		fmt.Fprintf(w, "    %s\n", it)
	}
}
