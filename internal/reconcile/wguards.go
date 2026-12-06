package reconcile

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Guards on what one machine's mistake takes from the others (design, step
// 9, revision items 7 and 8): a folder gone here whole, every file at once,
// and a rename's removal whose arrival was not written.

// vanishedFiles is how many deletions below a folder gone here whole make
// them wait: a folder moved out of the root, or into a folder held here,
// cannot be told from one deleted (the scan does not list held folders).
const vanishedFiles = 100

// folderGroup is a folder whose deletions a cycle counts, as named, and how
// many there are below it.
type folderGroup struct {
	name string
	n    int
}

// guardDeletions returns, of deletions (those no arrival of their content
// pairs: renames are not counted), the ones to publish. Those below a
// folder gone here whole with vanishedFiles or more of them, or all of them
// when they would take away every one of the kept files this machine keeps
// (memory's rule), wait: every path the group knows below that folder is
// frozen, said once a cycle for the folder, until let go (LetGo).
//
// Only what an earlier cycle said is let go (found by the independent
// review of step 9a: LetIn let in what was never said), and what was let go
// goes on while it would wait, a cycle stopped midway or not; fewer than a
// hundred, it goes as any deletions do. A folder said
// waits while deletions remain below it, however few, back on disk empty
// or not. Found by the independent review of step 9b2: one thinned by
// another machine below a hundred, or made again empty, went unasked; one
// let go and stopped midway was said again; one named in two cases was
// counted twice; one replaced by a file of its name was not gone.
func (c *wrun) guardDeletions(deletions []Version, kept int) []Version {
	s := c.s
	absent := map[string]bool{} // a folder gone here, or a file in its place, asked once
	gone := func(dir string) bool {
		if v, ok := absent[dir]; ok {
			return v
		}
		info, err := os.Lstat(filepath.Join(c.p.Root, filepath.FromSlash(dir)))
		absent[dir] = errors.Is(err, fs.ErrNotExist) || err == nil && !info.IsDir()
		return absent[dir]
	}
	under := map[string]*folderGroup{} // by fold
	for _, d := range deletions {
		top, found := "", false
		for dir := parentOf(d.Path); dir != "" && gone(dir); dir = parentOf(dir) {
			top, found = dir, true
		}
		if !found {
			continue
		}
		key := workspace.Fold(top)
		if under[key] == nil {
			under[key] = &folderGroup{name: top}
		}
		under[key].n++
	}
	below := func(name string) int {
		if name == "" {
			return len(deletions)
		}
		folder, n := map[string]bool{workspace.Fold(name): true}, 0
		for _, d := range deletions {
			if within(d.Path, folder) {
				n++
			}
		}
		return n
	}
	byFold := func(m map[string]int) map[string]string {
		out := map[string]string{}
		for name := range m {
			out[workspace.Fold(name)] = name
		}
		return out
	}
	said, going := byFold(s.state.Vanished), byFold(s.state.Released)
	waiting := map[string]*folderGroup{}
	for key, g := range under {
		if g.n >= vanishedFiles {
			waiting[key] = g
		}
	}
	for key, name := range said {
		if _, ok := waiting[key]; !ok {
			if n := below(name); n > 0 {
				waiting[key] = &folderGroup{name: name, n: n}
			}
		}
	}
	// Every file going: the root waits alone. (The root said before waits as
	// any folder said does, above.)
	if kept > 0 && len(deletions) >= kept {
		waiting = map[string]*folderGroup{"": {n: len(deletions)}}
	}
	s.state.Vanished, s.state.Released = nil, nil
	var where string
	if len(c.newHolds) > 0 {
		where = "; they may have moved where this machine holds since this scan: " + strings.Join(sortedFirst(c.newHolds, 3), ", ")
	}
	known := c.knownPaths()
	for _, key := range slices.Sorted(maps.Keys(waiting)) {
		g := waiting[key]
		what := g.name + "/: gone here whole, with " + fmt.Sprint(g.n) + " files the group keeps"
		if g.name == "" {
			what = fmt.Sprintf("every one of the %d files this machine keeps would go", g.n)
		}
		_, wasSaid := said[key]
		_, wasGoing := going[key]
		if wasGoing || wasSaid && c.p.LetGo {
			s.state.Released = keep(s.state.Released, g)
			c.r.Notes = append(c.r.Notes, what+": let go, their deletions published")
			continue
		}
		s.state.Vanished = keep(s.state.Vanished, g)
		c.r.Vanished = append(c.r.Vanished, g.name)
		c.r.Notes = append(c.r.Notes, what+": their deletions wait, and nothing is written there, until let go"+where)
		folder := map[string]bool{key: true}
		for _, path := range known {
			if g.name == "" || within(path, folder) {
				c.freeze(path, "below "+g.name+"/, gone here whole")
				c.vanished[path] = g.name
			}
		}
	}
	slices.Sort(c.r.Vanished)
	var out []Version
	for _, d := range deletions {
		if _, wait := c.vanished[d.Path]; !wait {
			out = append(out, d)
		}
	}
	return out
}

// keep returns m with g in it, made if nil.
func keep(m map[string]int, g *folderGroup) map[string]int {
	if m == nil {
		m = map[string]int{}
	}
	m[g.name] = g.n
	return m
}

// arrivalKey names a content arriving from one sender's cycle.
func arrivalKey(content string, o origin) string {
	return content + "\x00" + o.Machine + "\x00" + fmt.Sprint(o.Cycle)
}

// awaitArrivals returns, of removals, those to do now that the arrivals
// are written. A removal whose content was to arrive at another path from
// the same sender's cycle (a rename, as that machine made it) waits for
// that arrival: it is frozen, said, when no write of the content succeeded
// this cycle and no file here that stays holds it (design, step 9, revision
// item 8). Found by the review of the design (finding 2): a rename whose new
// place was held here still removed the old file, and the content was
// nowhere here. Found by the independent review of step 9b2: an arrival
// onto a path of two heads was not counted, a file this cycle removes or
// writes over was counted as still holding the content, and a removal
// waited for good for any old head that held its content.
func (c *wrun) awaitArrivals(removals []wjob, arriving map[string][]string, staying map[string]int) []wjob {
	s := c.s
	var out []wjob
	for _, j := range removals {
		at, _ := s.graph.Version(s.state.Local[j.path])
		o, known := s.store.originOf(j.head)
		var elsewhere []string
		if known && at.Content != "" {
			elsewhere = slices.DeleteFunc(slices.Clone(arriving[arrivalKey(at.Content, o)]), func(p string) bool { return p == j.path })
		}
		if j.expect == workspace.Absent || len(elsewhere) == 0 || c.arrived[at.Content] || staying[at.Content] > 0 {
			out = append(out, j)
			continue
		}
		c.freeze(j.path, "its content was to arrive at "+elsewhere[0]+" here, which was not written: it stays until it is")
	}
	return out
}
