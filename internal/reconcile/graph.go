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
}

// ID returns the version's id: a digest of its path, parents and content.
// The same merge of the same parents made on two machines is therefore the
// same version, and the machines agree without trading it back and forth.
func (v Version) ID() string {
	parts := [][]byte{[]byte(v.Path), []byte(v.Content)}
	for _, p := range v.Parents {
		parts = append(parts, []byte(p))
	}
	d := seal.Digest("version", parts...)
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
}

// NewGraph returns an empty graph.
func NewGraph() *Graph {
	return &Graph{versions: map[string]Version{}, waiting: map[string]Version{}, children: map[string][]string{}}
}

// Add adds v, which may already be known, and returns its id.
func (g *Graph) Add(v Version) (string, error) {
	if err := v.check(); err != nil {
		return "", err
	}
	id := v.ID()
	if _, ok := g.versions[id]; ok {
		return id, nil
	}
	if _, ok := g.waiting[id]; ok {
		return id, nil
	}
	g.waiting[id] = v
	if err := g.settle(); err != nil {
		return "", err
	}
	return id, nil
}

// settle moves into the graph every waiting version whose parents are all
// in it, until none is left that can move. A version that names a parent of
// another file is dropped and reported; the others settle all the same.
func (g *Graph) settle() error {
	var errs []error
	for moved := true; moved; {
		moved = false
		for _, id := range slices.Sorted(maps.Keys(g.waiting)) {
			v := g.waiting[id]
			switch g.readiness(v) {
			case notYet:
				continue
			case wrongFile:
				errs = append(errs, fmt.Errorf("reconcile: a version of %s names a parent that is another file's", v.Path))
				delete(g.waiting, id)
				continue
			}
			delete(g.waiting, id)
			g.versions[id] = v
			for _, p := range v.Parents {
				g.children[p] = append(g.children[p], id)
			}
			moved = true
		}
	}
	return errors.Join(errs...)
}

type readiness int

const (
	ready readiness = iota
	notYet
	wrongFile
)

// readiness tells whether every parent of v is in the graph, and of v's file.
func (g *Graph) readiness(v Version) readiness {
	for _, p := range v.Parents {
		parent, ok := g.versions[p]
		switch {
		case !ok:
			return notYet
		case parent.Path != v.Path:
			return wrongFile
		}
	}
	return ready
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

// Paths returns, sorted, every path with a version in the graph.
func (g *Graph) Paths() []string {
	seen := map[string]bool{}
	for _, v := range g.versions {
		seen[v.Path] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

// Heads returns, sorted, the ids of the versions of path that no version in
// the graph descends from. One head means the machines agree on the file;
// more mean they changed it apart and the heads must be merged.
func (g *Graph) Heads(path string) []string {
	var heads []string
	for id, v := range g.versions {
		if v.Path == path && len(g.children[id]) == 0 {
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
	ofA, ofB := g.ancestors(a), g.ancestors(b)
	var common []string
	for id := range ofA {
		if ofB[id] {
			common = append(common, id)
		}
	}
	var best []string
	for _, c := range common {
		dominated := false
		for _, other := range common {
			if other != c && g.ancestors(other)[c] {
				dominated = true
				break
			}
		}
		if !dominated {
			best = append(best, c)
		}
	}
	if len(best) == 0 {
		return "", false
	}
	return slices.Min(best), true
}

// ancestors returns id and every version it descends from.
func (g *Graph) ancestors(id string) map[string]bool {
	seen := map[string]bool{}
	queue := []string{id}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		if seen[next] {
			continue
		}
		seen[next] = true
		queue = append(queue, g.versions[next].Parents...)
	}
	return seen
}
