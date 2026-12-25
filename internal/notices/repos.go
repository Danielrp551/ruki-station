package notices

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Repos is what is said of the repositories (design 83, "What is said"):
// each line at most once a day, those of what came, and of what is gone on
// the other machine, once. What is not said here is in ruki-station repos.
type Repos struct {
	// Came counts the repositories of another machine that the scheduled
	// turn cloned here since it was last said.
	Came int
	// Waiting are those that wait for the owner's yes, by owner, and Inside
	// those that wait for one of them, around them; Unread, those no account
	// here reads, by owner; SSO, those an account may read once authorized
	// for the organization's single sign-on.
	Waiting, Unread, SSO map[string]int
	Inside               int
	// NoRemote counts those with no remote, which stay on their machine.
	NoRemote int
	// GoneThere are those another machine had and has no more, which stay
	// here, by path; BelowGone, those of another machine below one gone here,
	// never cloned; Held, those inside a repository of an owner said never to.
	GoneThere, BelowGone []string
	Held                 int
	// Short is how many bytes more the disk should have free for what waits
	// for its room.
	Short uint64
	// Here is what this machine's own repositories in the session's folder
	// have that is on no remote; There, what the other machine's had, as
	// its record says (D16-5).
	Here, There []Unpushed
}

// Unpushed is a repository with work that is on no remote, as of a time.
type Unpushed struct {
	Path             string
	Commits, Stashes int
	Changed          bool
	At               time.Time
}

// repoPath is a path that may be said by name: its names are another
// machine's, and this text is read by Claude.
var repoPath = regexp.MustCompile(`^[A-Za-z0-9._@+/-]{1,120}$`)

func pathSaid(p string) string {
	if repoPath.MatchString(p) {
		return p
	}
	return "a repository whose name is not plain"
}

// owners says the owners of counts, by name where each is plain.
func owners(counts map[string]int) string {
	var out []string
	for _, o := range sortedOwners(counts) {
		if len(out) == 3 {
			out = append(out, fmt.Sprintf("and %d more owners", len(counts)-3))
			break
		}
		name := o
		if !plain.MatchString(o) {
			name = "an owner"
		}
		out = append(out, fmt.Sprintf("%s (%d)", name, counts[o]))
	}
	return strings.Join(out, ", ")
}

func sortedOwners(counts map[string]int) []string {
	out := make([]string, 0, len(counts))
	for o := range counts {
		out = append(out, o)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && (counts[out[j]] > counts[out[j-1]] || counts[out[j]] == counts[out[j-1]] && out[j] < out[j-1]); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func sum0(counts map[string]int) int {
	n := 0
	for _, c := range counts {
		n += c
	}
	return n
}

func repositories(n int) string {
	if n == 1 {
		return "a repository"
	}
	return fmt.Sprintf("%d repositories", n)
}

// unpushed says what a repository has on no remote.
func unpushed(u Unpushed) string {
	var parts []string
	switch {
	case u.Commits == 1:
		parts = append(parts, "a commit on no remote")
	case u.Commits > 1:
		parts = append(parts, fmt.Sprintf("%d commits on no remote", u.Commits))
	}
	switch {
	case u.Stashes == 1:
		parts = append(parts, "a stash")
	case u.Stashes > 1:
		parts = append(parts, fmt.Sprintf("%d stashes", u.Stashes))
	}
	if u.Changed {
		parts = append(parts, "changes not committed")
	}
	switch len(parts) {
	case 0:
		return "work not pushed"
	case 1:
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

// maxReposLines is the most lines of the repositories said at a session's
// start; the rest waits for the next, and ruki-station repos says it all.
const maxReposLines = 3

// reposLine is a line of the repositories, by what it says.
type reposLine struct {
	Line
	key string
}

// The keys of the lines of the repositories, as ReposShown gives them.
const (
	keyCame      = "came"
	keyWaiting   = "waiting"
	keyUnread    = "unread"
	keySSO       = "sso"
	keyShort     = "short"
	keyNoRemote  = "noRemote"
	keyGone      = "gone"
	keyBelowGone = "belowGone"
	keyHeld      = "held"
	keyHere      = "here:"
	keyThere     = "there:"
)

// reposLines are what is said of the repositories, the most pressing first,
// at most maxReposLines. Each names a command that only looks: repos clone
// clones, may open a sign-in, and wants the owner's own console, so it is
// said as what to run there, never given as the command to look with (found
// by the independent review of 16a, N2).
func reposLines(r Repos) []reposLine {
	const look, preview = "ruki-station repos", "ruki-station repos clone --preview"
	const there = "run ruki-station repos clone in your own console"
	var out []reposLine
	add := func(key, command, format string, args ...any) {
		if len(out) < maxReposLines {
			out = append(out, reposLine{Line{fmt.Sprintf(format, args...), command}, key})
		}
	}
	for _, u := range r.Here {
		add(keyHere+u.Path, look, "%s has %s, as of %s: push before you go to your other machine", pathSaid(u.Path), unpushed(u), u.At.Format("2006-01-02 15:04"))
	}
	for _, u := range r.There {
		add(keyThere+u.Path, look, "on your other machine, as of %s, %s had %s: push it there before you go on with it here", u.At.Format("2006-01-02 15:04"), pathSaid(u.Path), unpushed(u))
	}
	if n := sum0(r.Unread); n > 0 {
		add(keyUnread, preview, "%s could not be cloned, as no account here reads %s: %s; to sign in once, %s", repositories(n),
			map[bool]string{true: "it", false: "them"}[n == 1], owners(r.Unread), there)
	}
	if n := sum0(r.SSO); n > 0 {
		add(keySSO, preview, "%s could not be cloned, as %s organization wants the account authorized for single sign-on: %s", repositories(n),
			map[bool]string{true: "its", false: "their"}[n == 1], owners(r.SSO))
	}
	if r.Short > 0 {
		add(keyShort, look, "the disk is too full for the repositories of your other machine: free %s more on it for them to be cloned", bytesSaid(r.Short))
	}
	if r.Came > 0 {
		add(keyCame, look, "%s of your other machine came here by %s", repositories(r.Came), map[bool]string{true: "itself", false: "themselves"}[r.Came == 1])
	}
	if n := sum0(r.Waiting); n > 0 {
		inside := ""
		if r.Inside > 0 {
			inside = fmt.Sprintf(", and %s inside them", repositories(r.Inside))
		}
		add(keyWaiting, preview, "%s of your other machine %s for your yes to be cloned here: %s%s; to answer, %s", repositories(n), wait(n), owners(r.Waiting), inside, there)
	}
	if r.Held > 0 {
		add(keyHeld, look, "%s of your other machine %s inside a repository of an owner you said never to, and %s only once that one does", repositories(r.Held),
			map[bool]string{true: "is", false: "are"}[r.Held == 1], map[bool]string{true: "comes", false: "come"}[r.Held == 1])
	}
	if r.NoRemote > 0 {
		add(keyNoRemote, look, "%s of your other machine %s no remote on GitHub: %s there", repositories(r.NoRemote),
			map[bool]string{true: "has", false: "have"}[r.NoRemote == 1], map[bool]string{true: "it stays", false: "they stay"}[r.NoRemote == 1])
	}
	if n := len(r.GoneThere); n > 0 {
		add(keyGone, look, "%s%s %s gone on your other machine; %s here", pathSaid(r.GoneThere[0]), more(n),
			map[bool]string{true: "is", false: "are"}[n == 1], map[bool]string{true: "it stays", false: "they stay"}[n == 1])
	}
	if n := len(r.BelowGone); n > 0 {
		add(keyBelowGone, look, "%s%s of your other machine %s below a repository gone here, and %s not cloned", pathSaid(r.BelowGone[0]), more(n),
			map[bool]string{true: "is", false: "are"}[n == 1], map[bool]string{true: "is", false: "are"}[n == 1])
	}
	return out
}

func more(n int) string {
	if n > 1 {
		return fmt.Sprintf(" and %d more", n-1)
	}
	return ""
}

// bytesSaid is a size as a person reads it: megabytes below a gigabyte
// (found by the independent review of 16a, N10: "0.0 GB").
func bytesSaid(n uint64) string {
	if n < 1<<30 {
		return fmt.Sprintf("%d MB", max(n>>20, 1))
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
}

// ReposShown is what of the repositories was said, of lines that were
// shown: each kind of line, and the paths of work not pushed, by itself.
type ReposShown struct {
	Came, Waiting, Unread, SSO, Short, NoRemote, Gone, BelowGone, Held bool
	Here, There                                                        []string
	// All is every line, whatever was shown.
	All bool
}

// ShownOf is what of w's repositories the lines shown said.
func ShownOf(w Waiting, shown []Line) ReposShown {
	var out ReposShown
	for _, l := range reposLines(w.Repos) {
		if !slices.Contains(shown, l.Line) {
			continue
		}
		switch {
		case l.key == keyCame:
			out.Came = true
		case l.key == keyWaiting:
			out.Waiting = true
		case l.key == keyUnread:
			out.Unread = true
		case l.key == keySSO:
			out.SSO = true
		case l.key == keyShort:
			out.Short = true
		case l.key == keyNoRemote:
			out.NoRemote = true
		case l.key == keyGone:
			out.Gone = true
		case l.key == keyBelowGone:
			out.BelowGone = true
		case l.key == keyHeld:
			out.Held = true
		case strings.HasPrefix(l.key, keyHere):
			out.Here = append(out.Here, strings.TrimPrefix(l.key, keyHere))
		case strings.HasPrefix(l.key, keyThere):
			out.There = append(out.There, strings.TrimPrefix(l.key, keyThere))
		}
	}
	return out
}

// AllShown is every line of the repositories said: what a person who asked
// was told, or a caller that remembers all.
func AllShown() ReposShown { return ReposShown{All: true} }
