package repos

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Kind is what this machine does of a repository another machine names
// (design 83, "What the other machine does").
type Kind int

const (
	// HereAlready is a repository of the same remote at its path: nothing.
	HereAlready Kind = iota
	// ToClone is one of an owner approved here: cloned.
	ToClone
	// Waiting is one of an owner not approved yet: it waits for repos clone.
	Waiting
	// Outer is one inside another repository that is not here yet: it waits
	// for it, whose checkout makes its folder (84, S2).
	Outer
	// NoURL is one with no remote on GitHub to clone from: it stays on its
	// machine.
	NoURL
	// Taken is one whose path has something else here: nothing, said.
	Taken
	// Barred is one whose path this machine never clones to: below what it
	// keeps out, or through a link.
	Barred
	// GoneHere is one this machine had and has no more: never cloned back
	// (84, B1).
	GoneHere
	// GoneThere is one the other machine had and has no more, and this one
	// still has: it stays here, said once.
	GoneThere
	// Tried is one whose clone failed in a way the scheduled turn does not
	// try again by itself, or not yet.
	Tried
	// Unknown is one of which nothing can be told now.
	Unknown
	// Declined is one of an owner the owner said never to clone here: not
	// asked again, nor said, until a yes (found by the independent review of
	// 16a, C2).
	Declined
	// BelowGone is one below a repository this machine had and has no more:
	// never cloned, nor its folder made again; said once (R1).
	BelowGone
)

// Choice is what this machine does of one repository of another's record.
type Choice struct {
	Kind Kind
	// Repo is as the other machine's record names it; From is that machine,
	// and At when its record was made.
	Repo   Repo
	Remote Remote
	From   string
	At     int64
	// Why says it, for Taken, Barred, Tried and Unknown.
	Why string
	// Owner is the approval, for ToClone.
	Owner Owner
	// Try is the last failed clone, for Tried, and for ToClone when there
	// was one.
	Try *Try
	// Held is set, for Outer, when the repository around it is of an owner
	// said never to: it waits for ever unless that changes.
	Held bool
}

// Chooser chooses, for each repository of the other machines' records.
type Chooser struct {
	Looker
	State State
	Now   time.Time
	// Console is set for repos clone: a clone that failed is tried again
	// there, where the owner can sign in.
	Console bool
	// Disk is set to look at the disk for every path. Unset, a path this
	// machine's last scan found a repository at, or this program cloned
	// one to since, is taken as the state knows it, with no git run: the
	// scheduled turn runs every few minutes, and the scan every six hours
	// tells what changed.
	Disk bool
}

// here is what is at p, by the state where it knows and Disk is unset,
// else by the disk.
func (c Chooser) here(ctx context.Context, p string, want Remote) Seen {
	if !c.Disk {
		if k, ok := c.State.known(p); ok {
			// As the disk would say it: a name that differs by case or form
			// is another name (found by the independent review of 16a).
			if k.Path != p {
				return Seen{Here: Else, Why: fmt.Sprintf("%s is there by another name, %s", p, k.Path)}
			}
			if r, err := ParseURL(k.URL); err == nil && r.Key() == want.Key() {
				return Seen{Here: Same}
			}
			return Seen{Here: Else, Why: "a repository of another remote is there, by the last scan"}
		}
	}
	return c.Look(ctx, p, want)
}

// Choose says what this machine does of each repository the records name,
// sorted by path, so that one around another comes first. A path two
// machines name for different remotes is taken by neither.
func (c Chooser) Choose(ctx context.Context, records []Record) []Choice {
	byPath := map[string]*named{}
	for _, r := range records {
		for _, e := range r.Repos {
			key := workspace.Fold(e.Path)
			var remote Remote
			if e.URL != "" {
				remote, _ = ParseURL(e.URL) // the record was checked as it was read
			}
			was, ok := byPath[key]
			switch {
			case !ok:
				byPath[key] = &named{repo: e, from: r.Machine, at: r.At, remote: remote}
			case was.remote.Key() != remote.Key():
				was.clash = true
			case r.At > was.at:
				*was = named{repo: e, from: r.Machine, at: r.At, remote: remote, clash: was.clash}
			}
		}
	}
	var out []Choice
	for _, key := range sortedKeys(byPath) {
		n := byPath[key]
		ch := Choice{Repo: n.repo, Remote: n.remote, From: n.from, At: n.at}
		switch {
		case n.clash:
			ch.Kind, ch.Why = Taken, "the other machines name different repositories at its path"
		case n.repo.URL == "":
			ch.Kind = NoURL
		case c.State.goneHere(n.repo.Path):
			ch.Kind = GoneHere
		case c.State.goneAbove(n.repo.Path) != "":
			ch.Kind, ch.Why = BelowGone, "it is below "+c.State.goneAbove(n.repo.Path)+", which is gone here"
		default:
			c.decide(ctx, &ch, byPath)
		}
		out = append(out, ch)
	}
	// What the other machines had and have no more, this one still has.
	for _, r := range records {
		for _, g := range r.Gone {
			if _, named := byPath[workspace.Fold(g.Path)]; named || g.URL == "" {
				continue
			}
			remote, err := ParseURL(g.URL)
			if err != nil {
				continue
			}
			if c.here(ctx, g.Path, remote).Here == Same {
				out = append(out, Choice{Kind: GoneThere, Repo: Repo{Path: g.Path, URL: g.URL}, Remote: remote, From: r.Machine, At: g.At})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Choice) int { return strings.Compare(a.Repo.Path, b.Repo.Path) })
	return out
}

// named is a repository a record names, by the newest record that does.
type named struct {
	repo   Repo
	from   string
	at     int64
	remote Remote
	clash  bool
}

// decide chooses for a repository with a remote that this machine did not
// lose, by what is at its path here.
func (c Chooser) decide(ctx context.Context, ch *Choice, byPath map[string]*named) {
	seen := c.here(ctx, ch.Repo.Path, ch.Remote)
	switch seen.Here {
	case Same:
		ch.Kind = HereAlready
		return
	case Else:
		ch.Kind, ch.Why = Taken, seen.Why
		return
	case Fenced:
		ch.Kind, ch.Why = Barred, seen.Why
		return
	case Unsure:
		ch.Kind, ch.Why = Unknown, seen.Why
		return
	}
	// One inside another that is to come waits for it: cloned first, the
	// inner one would make its folder, and the outer's path would never be
	// free again.
	for d := path.Dir(ch.Repo.Path); d != "."; d = path.Dir(d) {
		outer, ok := byPath[workspace.Fold(d)]
		if !ok || outer.repo.URL == "" || outer.clash || c.State.goneHere(outer.repo.Path) {
			continue
		}
		if c.here(ctx, outer.repo.Path, outer.remote).Here == Free {
			ch.Kind, ch.Why = Outer, "it is inside "+outer.repo.Path+", which is not here yet"
			if _, yes := c.State.Approved(outer.remote.Owner); !yes && c.State.Declines(outer.remote.Owner) {
				// It would wait for ever, unsaid (found by the independent
				// review of 16a, R7).
				ch.Held = true
				ch.Why = "it is inside " + outer.repo.Path + ", of an owner you said never to: it comes only once that one does"
			}
			return
		}
	}
	owner, ok := c.State.Approved(ch.Remote.Owner)
	switch {
	case !ok && c.State.Declines(ch.Remote.Owner):
		ch.Kind = Declined
		return
	case !ok:
		ch.Kind = Waiting
		return
	}
	ch.Owner = owner
	if t, ok := c.State.Tries[workspace.Fold(ch.Repo.Path)]; ok {
		ch.Try = &t
		if !c.Console && !t.again(c.Now) {
			ch.Kind, ch.Why = Tried, t.Kind.Said()
			return
		}
	}
	ch.Kind = ToClone
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
