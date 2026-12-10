package reconcile

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/merge"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Conflict copies and files with conflict markers, kept in sight until a
// person resolves them, and capped (design, step 10, sub-step 10c).

// maxCopies is the most conflict copies of one path the group keeps before
// that path is merged again by copy: past it, the path waits until a person
// resolves some (design, step 10, decision 8).
const maxCopies = 5

// DefaultMaxNewCopies is the most conflict copies one cycle makes when a
// policy sets none (design, step 10, revision item 6).
const DefaultMaxNewCopies = 100

// CopyStatus is a conflict copy the group keeps.
type CopyStatus struct {
	// Path is the copy's; Of, the path it is a copy of.
	Path, Of string
	// Machine first published the copy's content at Of, at Time (Unix
	// nanoseconds, the file's time that version gave it); Machine is ""
	// where this machine does not know.
	Machine string
	Time    int64
}

// copies returns every conflict copy the group keeps, by path: a path a head
// of which holds a content, that names itself a copy of another path
// (workspace.CopyOf), some version of which held that content (design,
// step 10, revision item 13). A file named so by chance is no copy.
func (s *session) copies() []CopyStatus {
	var out []CopyStatus
	for _, path := range s.graph.Paths() {
		of, ok := workspace.CopyOf(path)
		if !ok {
			continue
		}
		if c, ok := s.copyStatus(path, of); ok {
			out = append(out, c)
		}
	}
	return out
}

// copyStatus tells whether path is a conflict copy of of, and from whom.
func (s *session) copyStatus(path, of string) (CopyStatus, bool) {
	g := s.graph
	held := map[string][]string{} // a content of, the versions of it holding it
	for _, id := range g.byPath[of] {
		if c := g.versions[id].Content; c != "" {
			held[c] = append(held[c], id)
		}
	}
	for _, h := range g.Heads(path) {
		v, _ := g.Version(h)
		ids := held[v.Content]
		if v.Content == "" || len(ids) == 0 {
			continue
		}
		first := firstHolder(g, ids)
		c := CopyStatus{Path: path, Of: of, Time: g.versions[first].Time}
		if s.store != nil {
			if o, ok := s.store.originOf(first); ok {
				c.Machine = o.Machine
			}
		}
		return c, true
	}
	return CopyStatus{}, false
}

// firstHolder returns, of versions ids of one path holding one content,
// the one that first held it: of those none of whose ancestors holds it
// (where it was first published, not a merge that kept it since, whose time
// is the kept content's), the earliest, then the smallest id. Found by the
// independent review of step 10c: by time alone, a merge that kept the
// content tied with the version that first held it, and status named the
// merging machine about half the time.
func firstHolder(g *Graph, ids []string) string {
	var first []string
	for _, id := range ids {
		before := g.ancestors(g.versions[id].Parents...)
		if !slices.ContainsFunc(ids, func(o string) bool { return before[o] }) {
			first = append(first, id)
		}
	}
	return slices.MinFunc(first, func(a, b string) int {
		return cmp.Or(cmp.Compare(g.versions[a].Time, g.versions[b].Time), strings.Compare(a, b))
	})
}

// isCopy tells whether content at path is a conflict copy's: path names
// itself a copy of another, some version of which held content.
func (s *session) isCopy(path, content string) bool {
	of, ok := workspace.CopyOf(path)
	if !ok || content == "" {
		return false
	}
	for _, id := range s.graph.byPath[of] {
		if s.graph.versions[id].Content == content {
			return true
		}
	}
	return false
}

// marked returns, sorted, the paths whose version here is a merge (two
// parents or more) of a markers type whose content holds conflict markers,
// as the state learned it (learnMarkers): a version taken there after it,
// resolved or not, is no merge (design, step 10, revision item 10).
func (s *session) marked() []string {
	var out []string
	for path, id := range s.state.Local {
		if v, ok := s.graph.Version(id); ok && len(v.Parents) > 1 && s.state.Markers[v.Content] && kindFor(s.m.Class, path) == kindMarkers {
			out = append(out, path)
		}
	}
	slices.Sort(out)
	return out
}

// markedLimit is the most a merge by lines holds: each conflict holds both
// sides and the base's, each input at most mergeLimit, and its markers.
const markedLimit = 4 * mergeLimit

// learnMarkers learns, of each merge of a markers type this machine holds
// whose content it has not learned, whether the content holds conflict
// markers, from the file here once it holds it (read once: a content never
// changes); and forgets the contents no version here holds. A merge that
// kept one side whole made no markers, and is not read: found by the
// independent review of step 10c, a large one was read every cycle, and a
// merge by lines past mergeLimit, which its markers make, was never read.
func (c *wrun) learnMarkers() {
	s := c.s
	keep := map[string]bool{}
	for path, id := range s.state.Local {
		v, ok := s.graph.Version(id)
		if !ok || v.Content == "" || len(v.Parents) < 2 || kindFor(s.m.Class, path) != kindMarkers || keptWhole(s.graph, v) {
			continue
		}
		keep[v.Content] = true
		if _, known := s.state.Markers[v.Content]; known {
			continue
		}
		name := path
		if f, on := c.disk[path]; on {
			name = f.Path
		}
		data, err := readLimit(filepath.Join(c.p.Root, filepath.FromSlash(name)), markedLimit)
		if err != nil || s.contentName(sha256.Sum256(data)) != v.Content {
			continue // not here, or changed since: the next cycle sees
		}
		if s.state.Markers == nil {
			s.state.Markers = map[string]bool{}
		}
		s.state.Markers[v.Content] = merge.HasMarkers(data)
	}
	for content := range s.state.Markers {
		if !keep[content] {
			delete(s.state.Markers, content)
		}
	}
}

// keptWhole tells whether merge v kept one of its parents' contents whole.
func keptWhole(g *Graph, v Version) bool {
	for _, p := range v.Parents {
		if pv, _ := g.Version(p); pv.Content == v.Content {
			return true
		}
	}
	return false
}

// sayUnresolved counts, in the cycle's notes, the conflict copies and the
// files with conflict markers that wait to be resolved (design, step 10,
// decision 7): every cycle, until they are.
func (c *wrun) sayUnresolved() {
	copies, marked := len(c.s.copies()), len(c.s.marked())
	var what []string
	if copies > 0 {
		what = append(what, plural(copies, "conflict copy", "conflict copies"))
	}
	if marked > 0 {
		what = append(what, plural(marked, "file with conflict markers", "files with conflict markers"))
	}
	if len(what) == 0 {
		return
	}
	wait := "waits"
	if copies+marked > 1 {
		wait = "wait"
	}
	c.r.CycleNotes = append(c.r.CycleNotes, strings.Join(what, " and ")+" "+wait+" to be resolved: "+verb(c.s.m.Class, "status")+" lists them")
}

// plural says n of a thing, as one or many.
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// capCopies holds back, of a cycle's merges, every one that makes a copy
// when they would make more than the policy's most new copies (design, step
// 10, revision item 6): a fault that made every file conflict reaches no
// other folder before someone looks. The paths held are said, and kept
// (CopiesSaid) for a person to let through (LetCopies); a path let through
// (CopiesLet) is let until its merge is published or it needs none (tell,
// mergeAll). It returns the groups and what they tell that go.
//
// Found by the independent review of step 10c: kept as a count, what was let
// through let through any later wave as large, unsaid; a stop while the
// merges were published lost it, and a cycle cut at its deadline spent it on
// part of the wave.
//
// whole says the merge phase looked at every path to merge: one cut before
// it did keeps what an earlier cycle said, which it cannot have judged
// (found by the independent review of step 12a: a stop before the first
// merge said none, and the let a person ran let nothing).
func (c *wrun) capCopies(groups [][]Version, done []mergeDone, whole bool) ([][]Version, []mergeDone) {
	s := c.s
	most := c.p.MaxNewCopies
	if most <= 0 {
		most = DefaultMaxNewCopies
	}
	total, letting := 0, 0
	for _, d := range done {
		switch {
		case len(d.copies) == 0:
		case slices.Contains(s.state.CopiesLet, d.path):
			letting += len(d.copies)
		default:
			total += len(d.copies)
		}
	}
	if letting > 0 {
		c.r.CycleNotes = append(c.r.CycleNotes, plural(letting, "conflict copy", "conflict copies")+" held back before let through")
	}
	if total <= most {
		if whole {
			s.state.CopiesSaid = nil
		}
		return groups, done
	}
	var keptGroups [][]Version
	var kept []mergeDone
	var said, folders []string
	for i, d := range done {
		if len(d.copies) == 0 || slices.Contains(s.state.CopiesLet, d.path) {
			keptGroups, kept = append(keptGroups, groups[i]), append(kept, d)
			continue
		}
		said = append(said, d.path)
		c.freeze(d.path, fmt.Sprintf("held back with the %d conflict copies this cycle would make", total))
		c.copiesHeld[d.path] = true
		f := "the root"
		if dir := parentOf(d.path); dir != "" {
			f = dir + "/"
		}
		if !slices.Contains(folders, f) {
			folders = append(folders, f)
		}
	}
	slices.Sort(said)
	s.state.CopiesSaid = said
	slices.Sort(folders)
	c.r.CycleNotes = append(c.r.CycleNotes, fmt.Sprintf("this cycle would make %d conflict copies, more than the %d one cycle may: held back until let through (%s...)", total, most, strings.Join(folders[:min(3, len(folders))], ", ")))
	return keptGroups, kept
}

// letCopies lets through the merges an earlier cycle said it held back
// past the cap per cycle, by their paths.
func (s *session) letCopies() {
	s.state.CopiesLet = slices.Compact(slices.Sorted(slices.Values(slices.Concat(s.state.CopiesLet, s.state.CopiesSaid))))
	s.state.CopiesSaid = nil
}
