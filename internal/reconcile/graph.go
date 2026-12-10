// Package reconcile keeps every machine's files the same: the graph of
// their versions, the merges of versions made apart, and the cycle that
// reads what others published and publishes what changed here.
package reconcile

import (
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// Version is one version of one file, as git has commits: it names its
// parents, one for an edit, two for a merge, none for the first.
type Version struct {
	// Path is the file, relative to what is synchronized, with "/".
	Path string `json:"path"`
	// Parents are the ids of the versions this one came from, sorted.
	Parents []string `json:"parents,omitempty"`
	// Content is the keyed name of the file's content, or "" when this
	// version deletes the file.
	Content string `json:"content,omitempty"`
	// Blob is where the content is stored on the remote, "" for a deletion.
	// It is not part of the id: two machines that make the same version
	// store its content under their own names, and either serves.
	Blob string `json:"blob,omitempty"`
	// Size, Zone and Time are the workspace class's: the content's size, the
	// zone its file was marked with (internal/workspace), and its time of
	// last change, in nanoseconds since 1970, which the machine that writes
	// it gives its file. None is part of the id: a zone or a time changed
	// alone is not a new version. Memory leaves them unset, and its records
	// and state are as they were.
	Size int64 `json:"size,omitempty"`
	Zone int   `json:"zone,omitempty"`
	Time int64 `json:"time,omitempty"`
}

// ID returns the version's id as memory makes it: a digest of its path,
// parents and content. The same merge of the same parents made on two
// machines is therefore the same version, and the machines agree without
// trading it back and forth.
func (v Version) ID() string { return v.idFor("version") }

// classID returns the id a stored class gives a version: as memory's, under
// a purpose of its own, so no version of one class has an id of another's.
// The workspace's is ledger.Workspace.Purpose("version"), as it always was.
func classID(c ledger.Class) func(Version) string {
	purpose := c.Purpose("version")
	return func(v Version) string { return v.idFor(purpose) }
}

// workspaceID is the id the workspace class gives a version.
var workspaceID = classID(ledger.Workspace)

func (v Version) idFor(purpose string) string {
	parts := [][]byte{[]byte(v.Path), []byte(v.Content)}
	for _, p := range v.Parents {
		parts = append(parts, []byte(p))
	}
	d := seal.Digest(purpose, parts...)
	return hex.EncodeToString(d[:])
}

func (v Version) check() error {
	switch {
	case v.Path == "":
		return errors.New("reconcile: a version has no path")
	case !slices.IsSorted(v.Parents) || len(slices.Compact(slices.Clone(v.Parents))) != len(v.Parents):
		return fmt.Errorf("reconcile: the parents of a version of %s are not sorted and distinct", v.Path)
	case (v.Content == "") != (v.Blob == ""):
		return fmt.Errorf("reconcile: a version of %s has content without a blob, or a blob without content", v.Path)
	}
	return nil
}

// Graph holds the versions of every file a machine has learned of.
//
// A version whose parents are not all known yet waits, and is not a head
// until they arrive. Through a folder that a file-sync tool copies, one
// machine's record can arrive before the record of another machine that
// holds its parent.
type Graph struct {
	versions map[string]Version
	waiting  map[string]Version
	children map[string][]string
	// blocked maps a parent not yet known to the waiting versions that name
	// it, so a version that arrives wakes only those waiting on it.
	blocked map[string][]string
	// byPath holds the ids of each file's versions.
	byPath map[string][]string
	// steps counts the versions settling and searching have visited, so a
	// test can hold the work to the length of the history without a clock.
	steps int
	// id is how the graph's class names a version.
	id func(Version) string
	// fresh holds the ids of the versions added, or changed in their
	// workspace fields or blob, since the store last took them: the
	// workspace's, whose store writes only what changed (store.go). nil for
	// memory, whose state is written whole.
	fresh map[string]bool
}

// NewGraph returns an empty graph of memory's versions.
func NewGraph() *Graph { return newGraph(ledger.Memory) }

// newGraph returns an empty graph of class c's versions, a class every
// operation checks is valid before it comes here.
func newGraph(c ledger.Class) *Graph {
	var id func(Version) string
	switch {
	case c == ledger.Memory:
		id = Version.ID
	case c.Stored():
		id = classID(c)
	default:
		panic(fmt.Sprintf("reconcile: a graph of class %q, which this program does not know", c))
	}
	g := &Graph{
		versions: map[string]Version{}, waiting: map[string]Version{}, children: map[string][]string{},
		blocked: map[string][]string{}, byPath: map[string][]string{}, id: id,
	}
	if c.Stored() {
		g.fresh = map[string]bool{}
	}
	return g
}

// ID returns v's id as the graph's class makes it.
func (g *Graph) ID(v Version) string { return g.id(v) }

// Add adds v, which may already be known, and returns its id.
//
// Found by the independent review: settling every waiting version again on
// each addition, and finding ancestors pair by pair, made loading a file's
// history and merging it grow with the square of its length; on one file of
// 4,000 versions loading took 4.3 seconds and one ancestor 21.6. Each step is
// now linear in the history.
func (g *Graph) Add(v Version) (string, error) {
	id := g.id(v)
	if err := g.addAs(id, v); err != nil {
		return "", err
	}
	return id, nil
}

// addAs is Add for a version whose id, as the graph's class names it, is
// already known: a workspace state loaded names each version by its id.
func (g *Graph) addAs(id string, v Version) error {
	if err := v.check(); err != nil {
		return err
	}
	if known, ok := g.versions[id]; ok {
		g.versions[id] = g.converge(id, known, v)
		return nil
	}
	if known, ok := g.waiting[id]; ok {
		g.waiting[id] = g.converge(id, known, v)
		return nil
	}
	g.waiting[id] = v
	g.touch(id)
	return g.settle(id)
}

// touch notes that version id is new or changed, if the graph keeps such
// notes.
func (g *Graph) touch(id string) {
	if g.fresh != nil {
		g.fresh[id] = true
	}
}

// converge is converge for version id of the graph, noting it changed if
// it did.
func (g *Graph) converge(id string, known, v Version) Version {
	c := converge(known, v)
	if c.Size != known.Size || c.Zone != known.Zone || c.Time != known.Time {
		g.touch(id)
	}
	return c
}

// converge returns the version known with the workspace's fields of v
// taken in, so that every machine holds the same ones whatever order the
// records come in: the highest of each. Found by the review of the class
// binding: two machines that published one version, one with its file
// marked as downloaded and one not, each kept their own for good, and the
// remote chose, by the order it served them in, what a third machine kept.
// The highest zone keeps a mark rather than drop it. Memory's versions have
// none of these fields, and are kept as known.
func converge(known, v Version) Version {
	known.Size = max(known.Size, v.Size)
	known.Zone = max(known.Zone, v.Zone)
	known.Time = max(known.Time, v.Time)
	return known
}

// settle moves the waiting version start into the graph if its parents are
// all there, and then every version that was waiting on one moved in. A
// version still missing a parent waits on that one. A version that names a
// parent of another file is dropped and reported; the others settle all the
// same.
func (g *Graph) settle(start string) error {
	var errs []error
	queue := []string{start}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		g.steps++
		v, ok := g.waiting[id]
		if !ok {
			continue
		}
		r, missing := g.readiness(v)
		switch r {
		case notYet:
			g.blocked[missing] = append(g.blocked[missing], id)
			continue
		case wrongFile:
			errs = append(errs, fmt.Errorf("reconcile: a version of %s names a parent that is another file's", v.Path))
			delete(g.waiting, id)
			continue
		}
		delete(g.waiting, id)
		g.versions[id] = v
		g.byPath[v.Path] = append(g.byPath[v.Path], id)
		for _, p := range v.Parents {
			g.children[p] = append(g.children[p], id)
		}
		queue = append(queue, g.blocked[id]...)
		delete(g.blocked, id)
	}
	return errors.Join(errs...)
}

type readiness int

const (
	ready readiness = iota
	notYet
	wrongFile
)

// readiness tells whether every parent of v is in the graph, and of v's
// file, and names the first parent missing.
func (g *Graph) readiness(v Version) (readiness, string) {
	for _, p := range v.Parents {
		parent, ok := g.versions[p]
		switch {
		case !ok:
			return notYet, p
		case parent.Path != v.Path:
			return wrongFile, ""
		}
	}
	return ready, ""
}

// setBlob records where the content of version id is stored: a version this
// machine made, whose blob's own name was taken by other content. Such a
// version is never waiting: its parent is what this machine held.
func (g *Graph) setBlob(id, blob string) {
	if v, ok := g.versions[id]; ok && v.Blob != blob {
		v.Blob = blob
		g.versions[id] = v
		g.touch(id)
	}
}

// Version returns the version with id, if it is in the graph.
func (g *Graph) Version(id string) (Version, bool) {
	v, ok := g.versions[id]
	return v, ok
}

// Waiting returns, sorted by id, the versions still missing a parent.
func (g *Graph) Waiting() []Version {
	ids := slices.Sorted(maps.Keys(g.waiting))
	out := make([]Version, len(ids))
	for i, id := range ids {
		out[i] = g.waiting[id]
	}
	return out
}

// all returns every version in the graph, sorted by id.
func (g *Graph) all() []Version {
	out := make([]Version, 0, len(g.versions))
	for _, id := range slices.Sorted(maps.Keys(g.versions)) {
		out = append(out, g.versions[id])
	}
	return out
}

// lookup returns the version with id, waiting or not.
func (g *Graph) lookup(id string) (Version, bool) {
	if v, ok := g.versions[id]; ok {
		return v, true
	}
	v, ok := g.waiting[id]
	return v, ok
}

// Paths returns, sorted, every path with a version in the graph.
func (g *Graph) Paths() []string {
	return slices.Sorted(maps.Keys(g.byPath))
}

// Heads returns, sorted, the ids of the versions of path that no version in
// the graph descends from. One head means the machines agree on the file;
// more mean they changed it apart and the heads must be merged.
func (g *Graph) Heads(path string) []string {
	var heads []string
	for _, id := range g.byPath[path] {
		if len(g.children[id]) == 0 {
			heads = append(heads, id)
		}
	}
	slices.Sort(heads)
	return heads
}

// Ancestor returns the best common ancestor of versions a and b: one both
// descend from that is not itself an ancestor of another such. Where there
// are several, as after two machines each merged the other's change, it
// returns the smallest id, so every machine picks the same. It reports false
// when the two share no ancestor, as when two machines made the same file
// apart.
func (g *Graph) Ancestor(a, b string) (string, bool) {
	best := g.BestAncestors(a, b)
	if len(best) == 0 {
		return "", false
	}
	return best[0], true
}

// BestAncestors returns, sorted, every best common ancestor of versions a
// and b: one both descend from that is not itself an ancestor of another
// such. There are several after a criss-cross, as when two machines each
// merged one conflict from different views: the workspace's merge then
// merges them first, as git's recursive strategy does (design, step 10,
// revision item 3). None when the two share no ancestor.
func (g *Graph) BestAncestors(a, b string) []string {
	return g.BestCommon([]string{a}, []string{b})
}

// BestCommon returns, sorted, every best common ancestor of two sets of
// versions, each taken as one: a version some version of each set descends
// from, that is not itself an ancestor of another such. A fold of a path's
// heads merges those folded so far, as one, with the next over theirs
// (design, step 10, as revised after the independent review of step 10b).
// None when either set is empty or the two share no ancestor.
func (g *Graph) BestCommon(a, b []string) []string {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	ofB := g.ancestors(b...)
	var common []string
	for c := range g.ancestors(a...) {
		if ofB[c] {
			common = append(common, c)
		}
	}
	if len(common) == 0 {
		return nil
	}
	// A common ancestor is worse than another when the other descends from
	// it: those are exactly the ancestors of the common ancestors' parents.
	var parents []string
	for _, c := range common {
		parents = append(parents, g.versions[c].Parents...)
	}
	worse := g.ancestors(parents...)
	var best []string
	for _, c := range common {
		if !worse[c] {
			best = append(best, c)
		}
	}
	slices.Sort(best)
	return best
}

// ancestors returns the versions given and every version they descend from.
func (g *Graph) ancestors(ids ...string) map[string]bool {
	seen := map[string]bool{}
	queue := append([]string(nil), ids...)
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		g.steps++
		if seen[next] {
			continue
		}
		seen[next] = true
		queue = append(queue, g.versions[next].Parents...)
	}
	return seen
}
