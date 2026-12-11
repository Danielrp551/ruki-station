package reconcile

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Files rewritten often (design, step 11, sub-step 11b): a file a running
// program keeps rewriting (its state, a log, a database's journal) would
// make a version every cycle, for good, in a bucket that never deletes. A
// file changed here in each of the last cycles waits until a cycle finds it
// unchanged, or until RewriteWait has passed since its last version here: a
// person's edit after a quiet spell goes at once, and a program's file goes
// at most once a RewriteWait. By behavior, never by name: the measurement
// found one such file, claudio's relay store, among 89,229.

// DefaultRewriteWait is how long a file changed in each of the last cycles
// waits at most, from its last version here, when a policy sets none.
const DefaultRewriteWait = 30 * time.Minute

// rewriteInRow is how many cycles in a row a file changes here before the
// next change waits.
const rewriteInRow = 3

// rewrite is what the store keeps of a path changed here lately.
type rewrite struct {
	// At is this machine's time of the path's last version here, published
	// from this disk or written from another machine.
	At int64
	// Cycle is the last look (state.Looks) in which the path changed here;
	// Streak, how many looks in a row it did, to that one.
	Cycle  uint64
	Streak int
	// Here and There say the streak's changes came from this disk, and
	// from another machine's versions written here.
	Here, There bool
	// Seen is the content the path held here when it last changed ("" for
	// none: deleted): a version made again of the same, waiting to be
	// published, is no change.
	Seen string
	// Waited is the content the file held when it last waited: found
	// holding it again, the file has settled. "" when it does not wait.
	Waited string
}

func (p WorkspacePolicy) rewriteWait() time.Duration {
	if p.RewriteWait <= 0 {
		return DefaultRewriteWait
	}
	return p.RewriteWait
}

// changedHere returns e, ok the entry of a path, after a change of it here
// in look (one a look, however many): its streak grown when the look before
// had one, else begun.
func changedHere(e rewrite, ok bool, look uint64, here bool) rewrite {
	switch {
	case ok && e.Cycle == look:
	case ok && e.Cycle+1 == look:
		e.Streak++
	default:
		e = rewrite{At: e.At, Seen: e.Seen, Streak: 1}
	}
	e.Cycle = look
	if here {
		e.Here = true
	} else {
		e.There = true
	}
	return e
}

// waitRewrites holds back, of the groups local made, the files changed here
// in each of the last looks that have not settled, until RewriteWait has
// passed since their last version here; a rename whose arrival waits waits
// whole, its deletion said with it. It keeps, in c.rewrites, what changed
// this look, which the cycle keeps in the store with each batch it
// publishes and when it ends (keepRewritten).
//
// Found by the independent review of step 11b: the streak counted cycles a
// version waited to be published (held by the caps, an upload failed), not
// changes, and wrote an entry a held path every cycle; a cycle cut before
// it looked, or a file a cut scan did not read, broke the streak; a time
// ahead of this clock held a file as long as the clock had been ahead; a
// deletion was no change; what had stopped waiting was still said waiting.
func (c *wrun) waitRewrites() {
	s := c.s
	s.state.Looks++
	look := s.state.Looks
	wait := int64(c.p.rewriteWait())
	now := time.Now().UnixNano()
	// A time the wait or more ahead of the clock (the clock set back) is
	// none. One less ahead is waited out: a clock stepped back a moment, as
	// a virtual machine's is when it is set to its host's, let a file go
	// that should have waited. The bound is the wait, not a fixed time as a
	// stop request's minute or the day budget's hour (wsend.go): a file
	// waits at most the step and the wait, under twice the wait, which is
	// what a person chose to wait.
	gone := func(e rewrite) bool { return e.At-now >= wait || now-e.At >= wait }
	rw := maps.Clone(s.store.rewrites)
	for path, e := range rw {
		// A path this look could not see (frozen: its scan cut, say) neither
		// changed nor rested: its streak goes on.
		if _, frozen := c.frozen[path]; frozen {
			if e.Cycle+1 == look {
				e.Cycle = look
				rw[path] = e
			}
			continue
		}
		// One not changed in the look before, whose last version here is
		// past the wait, is forgotten.
		if e.Cycle+1 < look && gone(e) {
			delete(rw, path)
		}
	}
	var keep [][]Version
	var waiting, inTurn []string
	waits := map[string]bool{}
	for _, g := range c.groups {
		groupWaits := false
		for _, v := range g {
			// A path with no version here yet starts no streak: its first
			// version does (rewritten), so a change held never costs an
			// entry a cycle.
			e, ok := rw[v.Path]
			if !ok {
				continue
			}
			if e.Seen != v.Content {
				e = changedHere(e, ok, look, true)
				e.Seen = v.Content
			}
			e.Waited = ""
			if v.Content != "" && !c.p.NoWait && e.Streak >= rewriteInRow && s.store.rewrites[v.Path].Waited != v.Content && !gone(e) {
				e.Waited, groupWaits = v.Content, true
				if e.Here && e.There {
					inTurn = append(inTurn, v.Path)
				}
			}
			rw[v.Path] = e
		}
		if !groupWaits {
			keep = append(keep, g)
			continue
		}
		for _, v := range g {
			c.freeze(v.Path, "rewritten here in each of the last cycles: it waits to settle")
			c.rewriting[v.Path] = true
			waits[v.Path] = true
			waiting = append(waiting, v.Path)
		}
	}
	// What waits no longer, though no version of it was made (put back as
	// it was here, held by a rule), is not said waiting.
	for path, e := range rw {
		if _, frozen := c.frozen[path]; e.Waited != "" && !waits[path] && !frozen {
			e.Waited = ""
			rw[path] = e
		}
	}
	c.groups, c.rewrites = keep, rw
	if len(waiting) == 0 {
		return
	}
	slices.Sort(waiting)
	c.r.Rewriting = waiting
	note := fmt.Sprintf("%s rewritten here in each of the last cycles wait to settle (%s...): each goes once a cycle finds it unchanged, or %s after its last version here",
		plural(len(waiting), "file", "files"), strings.Join(waiting[:min(3, len(waiting))], ", "), durationSaid(c.p.rewriteWait()))
	if len(inTurn) > 0 {
		slices.Sort(inTurn)
		note += "; rewritten by this machine and another in turn: " + strings.Join(inTurn[:min(3, len(inTurn))], ", ")
	}
	c.r.Notes = append(c.r.Notes, note)
}

// rewritten keeps that path got a version here this look, holding content
// ("" for a deletion), from this disk (published) or from another machine
// (written), now.
func (c *wrun) rewritten(path, content string, here bool) {
	if c.rewrites == nil {
		return
	}
	e, ok := c.rewrites[path]
	e = changedHere(e, ok, c.s.state.Looks, here)
	e.Seen, e.At = content, time.Now().UnixNano()
	c.rewrites[path] = e
}

// keepRewritten keeps in the store what the cycle learned of the paths
// changed here lately.
func (c *wrun) keepRewritten() error {
	if c.rewrites == nil {
		return nil
	}
	return c.s.store.keepRewrites(c.rewrites)
}

// durationSaid says a duration as a person reads it.
func durationSaid(d time.Duration) string {
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return plural(int(d/time.Hour), "hour", "hours")
	case d >= time.Minute && d%time.Minute == 0:
		return plural(int(d/time.Minute), "minute", "minutes")
	}
	return d.String()
}
