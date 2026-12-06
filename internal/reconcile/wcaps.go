package reconcile

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The receiver's caps (design, step 9, revision item 9, after the review of
// the design, finding 6): one change of another machine removes, or writes
// over, at most so many files here; past that, what it would remove, or
// write over, is held back, said, until a person lets it through. A
// mistake on one machine (a folder emptied, a tool that rewrote every
// file) reaches the others only that far before someone looks.

// DefaultMaxRemoved and DefaultMaxOverwritten are the caps when a policy
// sets none: from the month measured, 1,500 edits in place in a month, 94%
// of changes new files.
const (
	DefaultMaxRemoved     = 500
	DefaultMaxOverwritten = 500
)

// countedFor is how many changes past its last a sender's change is
// counted: by then it is all published.
const countedFor = 10

// tally counts what one sender's change removes and writes over here.
type tally struct{ removed, overwritten int }

// senderKey names a sender's change, "" for versions of no known origin
// (read before origins were kept), counted together and never kept.
func senderKey(o origin, known bool) string {
	if !known {
		return ""
	}
	return o.Machine + "/" + strconv.FormatUint(o.Cycle, 10)
}

// capJobs returns, of arrivals and removals, those the caps let through
// this cycle, each counted one marked with its sender's change and what it
// does, for finish to keep with the write (store.wroteFor). A removal is a
// job that removes a file here, but a rename's: one per arrival of its
// content from the same change still to come here (arriving), one to one as
// the sender pairs them. An overwrite is a job that writes another content
// over a file here. What the change did here already counts too
// (store.done): a receiver may read a change in parts as its sender
// publishes them. A change past a cap has all its jobs of that kind held
// back, said once a cycle for it, until let through, and then only as many
// as were said; arrivals at paths with no file here always go.
//
// Found by the independent review of step 9b3: a move and a deletion of
// the moved files, read together, were counted for neither; one arrival
// excused any number of removals of its content; what was done was told
// from the parents of Local's versions, and a file deleted and made again
// was no overwrite; a file put back as it was here was one; LetThrough let
// through what was never said, and more than was said.
func (c *wrun) capJobs(arrivals, removals []wjob, arriving map[string][]string) ([]wjob, []wjob, error) {
	s := c.s
	maxRemoved, maxOverwritten := c.p.MaxRemoved, c.p.MaxOverwritten
	if maxRemoved <= 0 {
		maxRemoved = DefaultMaxRemoved
	}
	if maxOverwritten <= 0 {
		maxOverwritten = DefaultMaxOverwritten
	}
	renames := map[string]int{}
	for key, paths := range arriving {
		renames[key] = len(paths)
	}
	planned := map[string]*tally{}
	count := func(key string) *tally {
		if planned[key] == nil {
			planned[key] = &tally{}
		}
		return planned[key]
	}
	for i := range removals {
		j := &removals[i]
		if j.expect == workspace.Absent {
			continue
		}
		at, _ := s.graph.Version(s.state.Local[j.path])
		o, known := s.store.originOf(j.head)
		if k := arrivalKey(at.Content, o); known && renames[k] > 0 {
			renames[k]--
			continue
		}
		// The removal of a conflict copy is not counted: its content stays
		// in its file's history, and deleting copies is how a person
		// resolves them (design, step 10, revision item 13).
		if s.isCopy(j.path, at.Content) {
			continue
		}
		j.sender, j.counted = senderKey(o, known), tally{removed: 1}
		count(j.sender).removed++
	}
	for i := range arrivals {
		j := &arrivals[i]
		if j.expect == workspace.Absent {
			continue
		}
		if f := c.disk[j.path]; f.Hash != "" {
			if sum, err := hexSum(f.Hash); err == nil && s.contentName(sum) == j.v.Content {
				continue // the file here holds it already
			}
		}
		o, known := s.store.originOf(j.head)
		j.sender, j.counted = senderKey(o, known), tally{overwritten: 1}
		count(j.sender).overwritten++
	}
	if err := c.forgetChanges(planned); err != nil {
		return nil, nil, err
	}
	for key, t := range planned {
		if key != "" {
			done := s.store.done[key]
			t.removed += done.removed
			t.overwritten += done.overwritten
		}
	}
	through := s.state.Through
	s.state.Capped, s.state.Through = nil, nil
	stop := map[[2]string]bool{} // path and kind held back
	for _, key := range slices.Sorted(maps.Keys(planned)) {
		t := planned[key]
		who := "a change of another machine, of no known origin,"
		if key != "" {
			machine, change, _ := strings.Cut(key, "/")
			who = "machine " + machine + "'s change " + change
		}
		var held, let []string
		var said, kept capSaid
		var paths []string
		if t.removed > maxRemoved {
			what := fmt.Sprintf("remove %d files here, more than the %d one change may", t.removed, maxRemoved)
			if through[key].Removed >= t.removed {
				let, kept.Removed = append(let, what), through[key].Removed
			} else {
				held, said.Removed = append(held, what), t.removed
				for _, j := range removals {
					if j.sender == key && j.counted.removed > 0 {
						stop[[2]string{j.path, "removed"}] = true
						paths = append(paths, j.path)
					}
				}
			}
		}
		if t.overwritten > maxOverwritten {
			what := fmt.Sprintf("write over %d files here, more than the %d one change may", t.overwritten, maxOverwritten)
			if through[key].Overwritten >= t.overwritten {
				let, kept.Overwritten = append(let, what), through[key].Overwritten
			} else {
				held, said.Overwritten = append(held, what), t.overwritten
				held := map[string]bool{} // the contents the held overwrites keep here
				for _, j := range arrivals {
					if j.sender == key && j.counted.overwritten > 0 {
						stop[[2]string{j.path, "overwritten"}] = true
						paths = append(paths, j.path)
						at, _ := s.graph.Version(s.state.Local[j.path])
						held[at.Content] = true
					}
				}
				// A file new here of that change whose content a held
				// overwrite keeps (a merge's conflict copy) is held with
				// it: written alone, file and copy would hold the same, and
				// once let through the content would be on no file here
				// (design, step 10, revision item 7).
				for _, j := range arrivals {
					if o, known := s.store.originOf(j.head); j.expect == workspace.Absent && senderKey(o, known) == key && held[j.v.Content] {
						stop[[2]string{j.path, "overwritten"}] = true
						paths = append(paths, j.path)
					}
				}
			}
		}
		if len(let) > 0 {
			s.state.Through = putSaid(s.state.Through, key, kept)
			c.r.Notes = append(c.r.Notes, who+" would "+strings.Join(let, " and ")+": let through")
		}
		if len(held) == 0 {
			continue
		}
		s.state.Capped = putSaid(s.state.Capped, key, said)
		c.r.Capped = append(c.r.Capped, key)
		c.r.Notes = append(c.r.Notes, who+" would "+strings.Join(held, " and ")+": held back until let through ("+strings.Join(sortedFirst(paths, 3), ", ")+"...)")
		for _, p := range paths {
			c.freeze(p, "held back with the rest of "+who)
			c.capped[p] = key
		}
	}
	keepOut := func(jobs []wjob, kind string) []wjob {
		return slices.DeleteFunc(jobs, func(j wjob) bool { return stop[[2]string{j.path, kind}] })
	}
	return keepOut(arrivals, "overwritten"), keepOut(removals, "removed"), nil
}

// forgetChanges stops counting the changes of each machine more than
// countedFor behind the last of its counted or planned here: they are all
// published, and the store keeps no count for ever.
func (c *wrun) forgetChanges(planned map[string]*tally) error {
	last := map[string]uint64{}
	parse := func(key string) (string, uint64, bool) {
		machine, change, ok := strings.Cut(key, "/")
		n, err := strconv.ParseUint(change, 10, 64)
		return machine, n, ok && err == nil
	}
	for _, key := range slices.Concat(slices.Collect(maps.Keys(c.s.store.done)), slices.Collect(maps.Keys(planned))) {
		if machine, n, ok := parse(key); ok && n > last[machine] {
			last[machine] = n
		}
	}
	var forget []string
	for key := range c.s.store.done {
		if machine, n, ok := parse(key); !ok || n+countedFor < last[machine] {
			forget = append(forget, key)
		}
	}
	if len(forget) == 0 {
		return nil
	}
	slices.Sort(forget)
	return c.s.store.forget(forget)
}

// guarded is what the guards and the caps decided, as the state keeps it:
// a cycle saves it before it acts on it, and only when it changed.
func (s *session) guarded() string {
	return fmt.Sprint(s.state.Vanished, s.state.Released, s.state.Capped, s.state.Through, s.state.CopiesSaid, s.state.CopiesLet)
}

// putSaid returns m with key at said, made if nil.
func putSaid(m map[string]capSaid, key string, said capSaid) map[string]capSaid {
	if m == nil {
		m = map[string]capSaid{}
	}
	m[key] = said
	return m
}

// letThrough makes what earlier cycles said was held back past the caps
// let through, as many as each said: what a person lets through this
// cycle. Called before the cycle's first save, so a stop never loses it
// (found by the independent review of step 9b3: decided only where the
// writes begin, a stop while publishing lost it).
func (s *session) letThrough() {
	for key, said := range s.state.Capped {
		let := s.state.Through[key]
		let.Removed = max(let.Removed, said.Removed)
		let.Overwritten = max(let.Overwritten, said.Overwritten)
		s.state.Through = putSaid(s.state.Through, key, let)
	}
	s.state.Capped = nil
}
