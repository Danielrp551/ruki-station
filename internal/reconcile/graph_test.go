package reconcile

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

const notes = "C--src-acme-billing/memory/notes.md"

// version makes a version of notes with content c and the given parents.
func version(c string, parents ...string) Version {
	slices.Sort(parents)
	v := Version{Path: notes, Parents: parents, Content: c}
	if c != "" {
		v.Blob = "blobs/m/" + c
	}
	return v
}

func add(t *testing.T, g *Graph, v Version) string {
	t.Helper()
	id, err := g.Add(v)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestEditsMakeOneHeadAndForksMakeTwo(t *testing.T) {
	t.Parallel()
	g := NewGraph()
	a := add(t, g, version("a"))
	b := add(t, g, version("b", a))
	if got := g.Heads(notes); !slices.Equal(got, []string{b}) {
		t.Fatalf("heads after a line of edits = %v, want [%s]", got, b)
	}
	// Two machines edit b apart.
	laptop := add(t, g, version("laptop", b))
	pc := add(t, g, version("pc", b))
	heads := g.Heads(notes)
	if want := []string{min(laptop, pc), max(laptop, pc)}; !slices.Equal(heads, want) {
		t.Fatalf("heads after a fork = %v, want %v", heads, want)
	}
	if base, ok := g.Ancestor(laptop, pc); !ok || base != b {
		t.Errorf("the ancestor of the fork is %s (%v), want %s", base, ok, b)
	}
	// Either machine merging them makes the same version.
	merged := add(t, g, version("merged", laptop, pc))
	if again := version("merged", pc, laptop).ID(); again != merged {
		t.Error("the same merge made with the parents named the other way round is another version")
	}
	if got := g.Heads(notes); !slices.Equal(got, []string{merged}) {
		t.Errorf("heads after the merge = %v", got)
	}
	if id := add(t, g, version("merged", laptop, pc)); id != merged || len(g.Heads(notes)) != 1 {
		t.Error("adding a known version again changed the graph")
	}
	// A file edited back to what it once held is a new version, not the old.
	reverted := add(t, g, version("a", merged))
	if reverted == a {
		t.Fatal("content edited back to an earlier one is the earlier version")
	}
	if got := g.Heads(notes); !slices.Equal(got, []string{reverted}) {
		t.Errorf("heads after a revert = %v, want [%s]", got, reverted)
	}
}

// Through a folder a file-sync tool copies, a record can arrive before the
// one holding its parent: the version waits, and is no head until then.
func TestAVersionWaitsForItsParents(t *testing.T) {
	t.Parallel()
	g := NewGraph()
	a := version("a")
	b := version("b", a.ID())
	c := version("c", b.ID())
	add(t, g, c)
	add(t, g, b)
	if heads := g.Heads(notes); len(heads) != 0 {
		t.Errorf("versions without their root are heads: %v", heads)
	}
	if w := g.Waiting(); len(w) != 2 {
		t.Errorf("waiting = %d versions, want 2", len(w))
	}
	add(t, g, a)
	if heads := g.Heads(notes); !slices.Equal(heads, []string{c.ID()}) || len(g.Waiting()) != 0 {
		t.Errorf("once the root arrived heads = %v and %d wait", heads, len(g.Waiting()))
	}
	if _, ok := g.Version(b.ID()); !ok {
		t.Error("a settled version is not in the graph")
	}
}

func TestAncestors(t *testing.T) {
	t.Parallel()
	g := NewGraph()
	base := add(t, g, version("base"))
	x := add(t, g, version("x", base))
	y := add(t, g, version("y", base))
	// Criss-cross: each machine merges the other's change on its own.
	m1 := add(t, g, version("m1", x, y))
	m2 := add(t, g, version("m2", x, y))
	got, ok := g.Ancestor(m1, m2)
	if want := min(x, y); !ok || got != want {
		t.Errorf("criss-cross ancestor = %s (%v), want the smaller of the two best, %s", got, ok, want)
	}
	if got2, _ := g.Ancestor(m2, m1); got2 != got {
		t.Error("the ancestor depends on the order it is asked in")
	}
	// After a long line of edits, only the last one before the fork is the
	// best ancestor; every earlier one is common too, and worse.
	tip := add(t, g, version("line-0"))
	for i := range 12 {
		tip = add(t, g, version(fmt.Sprintf("line-%d", i+1), tip))
	}
	left, right := add(t, g, version("left", tip)), add(t, g, version("right", tip))
	if got, ok := g.Ancestor(left, right); !ok || got != tip {
		t.Errorf("ancestor after a line of edits = %s (%v), want the last before the fork, %s", got, ok, tip)
	}
	// A version and its own descendant.
	if got, ok := g.Ancestor(base, m1); !ok || got != base {
		t.Errorf("ancestor of a version and its descendant = %s (%v), want the version", got, ok)
	}
	// Two machines that made the same file apart share nothing.
	lone := add(t, g, version("lone"))
	if got, ok := g.Ancestor(lone, x); ok {
		t.Errorf("unrelated versions share %s", got)
	}
}

func TestMalformedVersionsAreRefused(t *testing.T) {
	t.Parallel()
	g := NewGraph()
	a := add(t, g, version("a"))
	b := add(t, g, version("b", a))
	for name, v := range map[string]Version{
		"no path":             {Parents: []string{a}, Content: "c", Blob: "blobs/m/c"},
		"unsorted parents":    {Path: notes, Parents: []string{max(a, b), min(a, b)}, Content: "c", Blob: "blobs/m/c"},
		"repeated parent":     {Path: notes, Parents: []string{a, a}, Content: "c", Blob: "blobs/m/c"},
		"content and no blob": {Path: notes, Parents: []string{a}, Content: "c"},
		"deletion with blob":  {Path: notes, Parents: []string{a}, Blob: "blobs/m/c"},
	} {
		if _, err := g.Add(v); err == nil {
			t.Errorf("%s: Add succeeded", name)
		}
	}
	other := Version{Path: "C--src-acme-billing/memory/other.md", Parents: []string{a}, Content: "o", Blob: "blobs/m/o"}
	if _, err := g.Add(other); err == nil {
		t.Error("a version naming another file's version as parent was added")
	}
	if heads := g.Heads(other.Path); len(heads) != 0 || len(g.Waiting()) != 0 {
		t.Errorf("the refused version left heads %v and %d waiting", heads, len(g.Waiting()))
	}
	deleted := add(t, g, Version{Path: notes, Parents: []string{b}})
	if heads := g.Heads(notes); !slices.Equal(heads, []string{deleted}) {
		t.Errorf("a deletion is not the head: %v", heads)
	}
}

// The same versions added in any order, as they arrive from different logs,
// make the same graph.
func TestTheOrderVersionsArriveInDoesNotMatter(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(7, 11))
	for round := range 300 {
		// A random history: each version edits one or merges two earlier ones.
		var all []Version
		var ids []string
		for i := range 2 + rng.IntN(20) {
			var parents []string
			switch {
			case i == 0:
			case rng.IntN(4) == 0 && len(ids) > 1:
				p, q := rng.IntN(len(ids)), rng.IntN(len(ids))
				if p != q {
					parents = []string{ids[p], ids[q]}
				} else {
					parents = []string{ids[p]}
				}
			default:
				parents = []string{ids[rng.IntN(len(ids))]}
			}
			v := version(fmt.Sprintf("c%d-%d", round, i), parents...)
			all = append(all, v)
			ids = append(ids, v.ID())
		}
		inOrder := NewGraph()
		for _, v := range all {
			add(t, inOrder, v)
		}
		shuffled := NewGraph()
		for _, i := range rng.Perm(len(all)) {
			add(t, shuffled, all[i])
		}
		if a, b := inOrder.Heads(notes), shuffled.Heads(notes); !slices.Equal(a, b) {
			t.Fatalf("round %d: heads %v in order, %v shuffled", round, a, b)
		}
		if len(shuffled.Waiting()) != 0 {
			t.Fatalf("round %d: %d versions still wait after all arrived", round, len(shuffled.Waiting()))
		}
		h := inOrder.Heads(notes)
		if len(h) >= 2 {
			a1, ok1 := inOrder.Ancestor(h[0], h[1])
			a2, ok2 := shuffled.Ancestor(h[1], h[0])
			if a1 != a2 || ok1 != ok2 {
				t.Fatalf("round %d: ancestors differ: %s %v and %s %v", round, a1, ok1, a2, ok2)
			}
		}
	}
}

// Found by the independent review: loading one file's history and finding
// an ancestor in it grew with the square of its length, 4.3 and 21.6 seconds
// at 4,000 versions on the machine this was written on, every cycle. Both
// are linear now. The work is counted rather than timed: a bound on time
// failed under the race detector on a loaded machine, and the square of
// 4,000 is millions of steps where a few times 4,000 is enough.
func TestALongHistoryLoadsAndMergesInLinearWork(t *testing.T) {
	t.Parallel()
	const n = 4000
	g := NewGraph()
	prev := add(t, g, version("c0"))
	for i := 1; i < n; i++ {
		prev = add(t, g, version(fmt.Sprintf("c%d", i), prev))
	}
	// Saved sorted by id, which is no order of the history.
	saved := g.all()
	loaded := NewGraph()
	for _, v := range saved {
		add(t, loaded, v)
	}
	if loaded.steps > 3*n {
		t.Errorf("loading %d versions of one file took %d steps, want at most %d", n, loaded.steps, 3*n)
	}
	a, b := add(t, loaded, version("left", prev)), add(t, loaded, version("right", prev))
	before := loaded.steps
	got, ok := loaded.Ancestor(a, b)
	// Three searches of the history: each side's ancestors, and those of
	// the common ones' parents.
	if work := loaded.steps - before; work > 5*n {
		t.Errorf("an ancestor in %d versions took %d steps, want at most %d", n, work, 5*n)
	}
	if !ok || got != prev {
		t.Errorf("the ancestor is %s, want %s", got, prev)
	}
}
