package reconcile

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/merge"
)

// A path merges by its name: text a person reads with markers, what runs
// line by line or is read as keys and values as copies on conflict,
// structured formats checked, ignore files as a union, the rest whole.
func TestKindOf(t *testing.T) {
	t.Parallel()
	for p, want := range map[string]mergeKind{
		"notes.md":                         kindMarkers,
		"src/App.TSX":                      kindMarkers,
		"Makefile":                         kindMarkers,
		"deploy.sh":                        kindLines,
		"run.BAT":                          kindLines,
		"schema.sql":                       kindLines,
		"server.log":                       kindLines,
		"settings.ini":                     kindKeys,
		"app.properties":                   kindKeys,
		"pyproject.toml":                   kindKeys,
		"cfg/.env.example":                 kindKeys,
		"package.json":                     kindJSON,
		"data/sales.csv":                   kindCSV,
		"data/sales.TSV":                   kindCSV,
		".rukiignore":                      kindUnion,
		"web/.gitignore":                   kindUnion,
		"compose.yaml":                     kindWhole,
		"tsconfig.jsonc":                   kindWhole,
		"events.jsonl":                     kindWhole,
		"report.docx":                      kindWhole,
		"logo.png":                         kindWhole,
		"analysis.ipynb":                   kindWhole,
		"README":                           kindWhole,
		"ignore":                           kindWhole,
		"keep-to-ignore":                   kindWhole,
		"notes.conflict-1a2b3c4d.md":       kindMarkers,
		".gitignore.conflict-1a2b3c4d":     kindUnion,
		"data/sales.conflict-0011aabb.csv": kindCSV,
	} {
		if got := kindOf(p); got != want {
			t.Errorf("kindOf(%q) = %v, want %v", p, got, want)
		}
	}
}

// wsideOf is a content of a test merge: its name, its time and its bytes.
func wsideOf(name string, time int64, text string) wside {
	return wside{Content: name, Time: time, Size: int64(len(text)), Bytes: []byte(text)}
}

// What names, times and sizes tell, a merge decides without a byte: a
// deletion against a change keeps it, against a content left as it was
// deletes; equal contents are one; a side left as the base had it gives
// way; with no base, a kind never merged by lines, or past the size merged,
// the content of the smaller name keeps the path, the other a copy.
func TestMergeByContent(t *testing.T) {
	t.Parallel()
	base := wsideOf("b0", 1, "base\n")
	gone := wside{}
	for name, c := range map[string]struct {
		kind       mergeKind
		base       *wside
		a, b       wside
		delete     bool
		keep       string
		copies     []string
		needsBytes bool
	}{
		"two deletions":                     {kindMarkers, &base, gone, gone, true, "", nil, false},
		"a deletion against a change":       {kindMarkers, &base, gone, wsideOf("c1", 2, "x"), false, "c1", nil, false},
		"a deletion against what was there": {kindMarkers, &base, wsideOf("b0", 2, "base\n"), gone, true, "", nil, false},
		"a deletion with no base":           {kindMarkers, nil, gone, wsideOf("c1", 2, "x"), false, "c1", nil, false},
		"equal contents":                    {kindWhole, &base, wsideOf("c1", 2, "x"), wsideOf("c1", 5, "x"), false, "c1", nil, false},
		"one side as the base had it":       {kindWhole, &base, wsideOf("b0", 9, "base\n"), wsideOf("c2", 2, "y"), false, "c2", nil, false},
		"no base: the smaller name":         {kindMarkers, nil, wsideOf("c1", 7, "x"), wsideOf("c2", 3, "y"), false, "c1", []string{"c2"}, false},
		"a deletion as base is none":        {kindMarkers, &gone, wsideOf("c1", 3, "x"), wsideOf("c2", 7, "y"), false, "c1", []string{"c2"}, false},
		"whatever the times":                {kindWhole, &base, wsideOf("c2", 9, "y"), wsideOf("c1", 4, "x"), false, "c1", []string{"c2"}, false},
		"a kind never merged by lines":      {kindWhole, &base, wsideOf("c1", 2, "x"), wsideOf("c2", 3, "y"), false, "c1", []string{"c2"}, false},
		"text to merge":                     {kindMarkers, &base, wsideOf("c1", 2, "x"), wsideOf("c2", 3, "y"), false, "", nil, true},
	} {
		m, need := mergeByContent(c.kind, c.base, c.a, c.b)
		var copies []string
		for _, cp := range m.Copies {
			copies = append(copies, cp.Content)
		}
		if need != c.needsBytes || !need && (m.Delete != c.delete || m.Keep.Content != c.keep || !slices.Equal(copies, c.copies)) {
			t.Errorf("%s: %+v, needs bytes %v", name, m, need)
		}
	}
	big := wsideOf("c1", 2, "x")
	big.Size = mergeLimit + 1
	if m, need := mergeByContent(kindMarkers, &base, big, wsideOf("c2", 3, "y")); need || m.Keep.Content != "c1" || len(m.Copies) != 1 {
		t.Errorf("past the size merged: %+v, %v", m, need)
	}
	bigBase := base
	bigBase.Size = mergeLimit + 1
	if m, need := mergeByContent(kindMarkers, &bigBase, wsideOf("c1", 2, "x"), wsideOf("c2", 3, "y")); need || len(m.Copies) != 1 {
		t.Errorf("a base past the size merged: %+v, %v", m, need)
	}
	// Equal contents keep the later time and the higher zone of the two.
	a, b := wsideOf("c1", 2, "x"), wsideOf("c1", 9, "x")
	a.Zone = 3
	if m, _ := mergeByContent(kindWhole, &base, a, b); m.Keep.Time != 9 || m.Keep.Zone != 3 {
		t.Errorf("equal contents: %+v", m.Keep)
	}
}

// By lines, each kind as the design has it.
func TestMergeLines(t *testing.T) {
	t.Parallel()
	const base = "a\nb\nc\nd\ne\n"
	for name, c := range map[string]struct {
		path    string
		base    string
		a, b    string
		lines   bool
		want    string // the merge's bytes, when by lines ("" to skip)
		markers bool
	}{
		"text, clean":                   {"n.md", base, "A\nb\nc\nd\ne\n", "a\nb\nc\nd\nE\n", true, "A\nb\nc\nd\nE\n", false},
		"text, a conflict":              {"n.md", base, "a\nX\nc\nd\ne\n", "a\nY\nc\nd\ne\n", true, "", true},
		"text over markers, again":      {"n.md", "a\n<<<<<<< x\nb\n=======\nc\n>>>>>>> y\nz\n", "a\n<<<<<<< x\nB\n=======\nc\n>>>>>>> y\nz\n", "a\n<<<<<<< x\nb2\n=======\nc\n>>>>>>> y\nz\n", false, "", false},
		"text, all of it in conflict":   {"n.md", "a\n", "x\n", "y\n", false, "", false},
		"a script, a conflict":          {"run.sh", base, "a\nX\nc\nd\ne\n", "a\nY\nc\nd\ne\n", false, "", false},
		"a script, clean":               {"run.sh", base, "A\nb\nc\nd\ne\n", "a\nb\nc\nd\nE\n", true, "A\nb\nc\nd\nE\n", false},
		"keys, clean":                   {"a.ini", "[s]\nx=1\ny=2\nz=3\n", "[s]\nx=9\ny=2\nz=3\n", "[s]\nx=1\ny=2\nz=8\n", true, "[s]\nx=9\ny=2\nz=8\n", false},
		"keys named twice once merged":  {"a.properties", "a=1\nb=2\nc=3\nd=4\n", "t=30\na=1\nb=2\nc=3\nd=4\n", "a=1\nb=2\nc=3\nd=4\nt=60\n", false, "", false},
		"keys folded by case":           {"a.ini", "a=1\nb=2\nc=3\nd=4\n", "T=30\na=1\nb=2\nc=3\nd=4\n", "a=1\nb=2\nc=3\nd=4\nt=60\n", false, "", false},
		"JSON, clean":                   {"p.json", "{\n\"a\": 1,\n\"b\": 2,\n\"c\": 3\n}\n", "{\n\"a\": 9,\n\"b\": 2,\n\"c\": 3\n}\n", "{\n\"a\": 1,\n\"b\": 2,\n\"c\": 8\n}\n", true, "{\n\"a\": 9,\n\"b\": 2,\n\"c\": 8\n}\n", false},
		"JSON naming a member twice":    {"p.json", "{\n\"a\": 1,\n\"b\": 2,\n\"c\": 3\n}\n", "{\n\"t\": 1,\n\"a\": 1,\n\"b\": 2,\n\"c\": 3\n}\n", "{\n\"a\": 1,\n\"b\": 2,\n\"c\": 3,\n\"t\": 2\n}\n", false, "", false},
		"JSON an input fails":           {"p.json", "{\n\"a\": 1,\n\"a\": 2\n}\n", "{\n\"a\": 1,\n\"a\": 3\n}\n", "{\n\"a\": 1,\n\"a\": 2\n}\n", false, "", false},
		"CSV, clean":                    {"t.csv", "id,n\n1,a\n2,b\n3,c\n", "id,n\n1,A\n2,b\n3,c\n", "id,n\n1,a\n2,b\n3,C\n", true, "id,n\n1,A\n2,b\n3,C\n", false},
		"CSV, an input not parsing":     {"t.csv", "id,n\n1,a\n2,b\n3,c\n", "id,n\n1,a\n2,b\n3,\"c\n", "id,n\n1,a\n2,B\n3,c\n", false, "", false},
		"ignore files, a conflict":      {".gitignore", "a/\nb/\n", "a/\nX/\n", "a/\nY/\n", true, "a/\nX/\nY/\n", false},
		"JSON, a base that failed":      {"p.json", "{\n\"a\": 1,\n\"a\": 2,\n\"b\": 3,\n\"c\": 4\n}\n", "{\n\"a\": 2,\n\"b\": 3,\n\"c\": 4\n}\n", "{\n\"a\": 1,\n\"a\": 2,\n\"b\": 3,\n\"c\": 5\n}\n", false, "", false},
		"ignore files, clean":           {".gitignore", "a/\nb/\nc/\n", "a/\nc/\n", "a/\nb/\nc/\nd/\n", true, "a/\nc/\nd/\n", false},
		"not text":                      {"n.md", "a\n", "a\x00\n", "b\n", false, "", false},
		"a NUL early, clean":            {"n.md", "a\nb\nc\n", "a\x00\nb\nc\n", "a\nb\nC\n", false, "", false},
		"a BOM on one side, clean":      {"n.md", "a\nb\nc\n", "\xef\xbb\xbfa\nb\nc\n", "a\nb\nC\n", false, "", false},
		"keys, a base with a key twice": {"a.ini", "x=1\nx=2\ny=3\nz=4\n", "x=2\ny=3\nz=4\n", "x=1\nx=2\ny=3\nz=5\n", false, "", false},
	} {
		a, b := wsideOf("c1", 2, c.a), wsideOf("c2", 3, c.b)
		m := mergeLines(c.path, kindOf(c.path), wsideOf("b0", 1, c.base), a, b)
		if m.Lines != c.lines {
			t.Errorf("%s: by lines %v, want %v: %+v", name, m.Lines, c.lines, m)
			continue
		}
		if !m.Lines && (m.Keep.Content != "c1" || len(m.Copies) != 1 || m.Copies[0].Content != "c2") {
			t.Errorf("%s: whole, the smaller name should keep the path: %+v", name, m)
		}
		if c.want != "" && string(m.Keep.Bytes) != c.want {
			t.Errorf("%s: merged %q, want %q", name, m.Keep.Bytes, c.want)
		}
		if m.Lines && merge.HasMarkers(m.Keep.Bytes) != c.markers {
			t.Errorf("%s: markers %v in %q", name, !c.markers, m.Keep.Bytes)
		}
	}
}

// A merge by lines takes the highest zone of its sides.
func TestAMergeByLinesTakesTheHighestZone(t *testing.T) {
	t.Parallel()
	a, b := wsideOf("c1", 2, "A\nb\nc\n"), wsideOf("c2", 3, "a\nb\nC\n")
	a.Zone, b.Zone = 1, 3
	if m := mergeLines("n.md", kindMarkers, wsideOf("b0", 1, "a\nb\nc\n"), a, b); !m.Lines || m.Keep.Zone != 3 {
		t.Errorf("merged %+v", m.Keep)
	}
}

// A byte order mark all three share is taken off before the merge and put
// back first, so markers never push it inside the file.
func TestAByteOrderMarkStaysFirst(t *testing.T) {
	t.Parallel()
	bom := "\xef\xbb\xbf"
	m := mergeLines("n.md", kindMarkers, wsideOf("b0", 1, bom+"a\nb\nc\n"), wsideOf("c1", 2, bom+"X\nb\nc\n"), wsideOf("c2", 3, bom+"Y\nb\nc\n"))
	if !m.Lines || !strings.HasPrefix(string(m.Keep.Bytes), bom+"<<<<<<< ") || strings.Count(string(m.Keep.Bytes), bom) != 1 {
		t.Errorf("merged %q", m.Keep.Bytes)
	}
}

// Whichever machine gives which side, the merge is the same: bytes,
// conflicts and copies.
func TestAMergeIsTheSameWhicheverSideIsWhich(t *testing.T) {
	t.Parallel()
	base := wsideOf("b0", 1, "a\nb\nc\nd\n")
	for _, p := range []string{"n.md", "run.sh", "logo.png", ".gitignore"} {
		x, y := wsideOf("c1", 2, "a\nX\nc\nd\n"), wsideOf("c2", 2, "a\nY\nc\nd\n")
		m1 := mergeLines(p, kindOf(p), base, x, y)
		m2 := mergeLines(p, kindOf(p), base, y, x)
		if !bytes.Equal(m1.Keep.Bytes, m2.Keep.Bytes) || m1.Keep.Content != m2.Keep.Content || len(m1.Copies) != len(m2.Copies) || m1.Conflicts != m2.Conflicts {
			t.Errorf("%s: %+v and %+v", p, m1, m2)
		}
		w1, _ := mergeByContent(kindWhole, nil, x, y)
		w2, _ := mergeByContent(kindWhole, nil, y, x)
		if w1.Keep.Content != w2.Keep.Content || w1.Copies[0].Content != w2.Copies[0].Content {
			t.Errorf("%s whole: %+v and %+v", p, w1, w2)
		}
	}
}

// Found by the independent review of step 10's design: decided over
// versions, a fold of three heads gave one content twice (the file and a
// copy, or two copies) when machines saw different subsets of heads.
// Decided over contents, a fold in any order, over any subset merged again
// with the rest, keeps one content at the path and every other once beside
// it.
func TestWholeFilesFoldToOneFileAndEachOtherContentOnce(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 2))
	for trial := range 500 {
		n := 2 + r.IntN(4)
		var sides []wside
		for i := range n {
			s := wsideOf(fmt.Sprintf("c%02d", r.IntN(6)), int64(r.IntN(4)), "")
			if r.IntN(5) == 0 {
				s = wside{} // a deletion
			}
			_ = i
			sides = append(sides, s)
		}
		fold := func(order []wside) (string, bool, []string) {
			acc := order[0]
			deleted := acc.deleted()
			var copies []string
			for _, s := range order[1:] {
				m, need := mergeByContent(kindWhole, nil, acc, s)
				if need {
					t.Fatal("a whole kind asked for bytes")
				}
				for _, c := range m.Copies {
					copies = append(copies, c.Content)
				}
				deleted = m.Delete
				acc = m.Keep
				if m.Delete {
					acc = wside{}
				}
			}
			slices.Sort(copies)
			return acc.Content, deleted, slices.Compact(copies)
		}
		want, wantDeleted, wantCopies := fold(sides)
		for range 6 {
			shuffled := slices.Clone(sides)
			r.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
			got, deleted, copies := fold(shuffled)
			if got != want || deleted != wantDeleted || !slices.Equal(copies, wantCopies) {
				t.Fatalf("trial %d, %v: kept %q %v %v in one order, %q %v %v in another", trial, sides, want, wantDeleted, wantCopies, got, deleted, copies)
			}
			if slices.Contains(copies, got) {
				t.Fatalf("trial %d: the kept content %q is a copy too", trial, got)
			}
		}
	}
}

// Two sides fold as one merge of them: a conflict in a file of markers
// keeps its markers. Of more than two, a conflict makes the fold whole over
// their contents: a content left as the base had it gives way, the smallest
// name of the others keeps the path, every other is a copy.
func TestAFoldOfTwoKeepsMarkersAndOfMoreIsWhole(t *testing.T) {
	t.Parallel()
	none := func(*wside) error { return nil }
	base := wsideOf("a0", 1, "a\nb\nc\n")
	x, y := wsideOf("c1", 2, "a\nX\nc\n"), wsideOf("c2", 3, "a\nY\nc\n")
	m, err := foldSides("n.md", kindMarkers, &base, []wside{y, x}, none)
	if err != nil || !m.Lines || m.Conflicts != 1 || len(m.Copies) != 0 {
		t.Errorf("two sides in conflict: %+v, %v", m, err)
	}
	same := wsideOf("a0", 4, "a\nb\nc\n") // a side as the base had it
	m, err = foldSides("n.md", kindMarkers, &base, []wside{y, same, x}, none)
	if err != nil || m.Lines || m.Keep.Content != "c1" || len(m.Copies) != 1 || m.Copies[0].Content != "c2" {
		t.Errorf("three sides, one as the base had it: %+v, %v", m, err)
	}
}

// After a criss-cross (two machines each merged the other's change), the
// two merges have two best common ancestors; Ancestor still gives the
// smaller, as memory has it.
func TestBestAncestorsOfACrissCross(t *testing.T) {
	t.Parallel()
	g := newGraph(ledger.Workspace)
	add := func(v Version) string {
		t.Helper()
		id, err := g.Add(v)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	root := add(Version{Path: "p", Content: "r", Blob: "br"})
	a := add(Version{Path: "p", Parents: []string{root}, Content: "a", Blob: "ba"})
	b := add(Version{Path: "p", Parents: []string{root}, Content: "b", Blob: "bb"})
	m1 := add(Version{Path: "p", Parents: slices.Sorted(slices.Values([]string{a, b})), Content: "m1", Blob: "bm1"})
	m2 := add(Version{Path: "p", Parents: slices.Sorted(slices.Values([]string{a, b})), Content: "m2", Blob: "bm2"})
	want := slices.Sorted(slices.Values([]string{a, b}))
	if got := g.BestAncestors(m1, m2); !slices.Equal(got, want) {
		t.Errorf("BestAncestors = %v, want %v", got, want)
	}
	if got, ok := g.Ancestor(m1, m2); !ok || got != want[0] {
		t.Errorf("Ancestor = %v, %v", got, ok)
	}
	if got := g.BestAncestors(m1, root); !slices.Equal(got, []string{root}) {
		t.Errorf("BestAncestors of a version and its root = %v", got)
	}
	other := add(Version{Path: "p", Content: "never agreed", Blob: "bn"})
	if got := g.BestAncestors(m1, other); got != nil {
		t.Errorf("BestAncestors of versions made apart = %v", got)
	}
}

// A merge by lines is the same whichever side is which, whatever the bytes.
func FuzzMergeLinesIsTheSameWhicheverSideIsWhich(f *testing.F) {
	f.Add("n.md", "a\nb\nc\n", "a\nX\nc\n", "a\nY\nc\n")
	f.Add("p.json", "{\n\"a\": 1\n}\n", "{\n\"a\": 2\n}\n", "{\n\"b\": 1\n}\n")
	f.Add("t.csv", "id,n\n1,a\n", "id,n\n1,b\n", "id,n\n1,a\n2,c\n")
	f.Add(".gitignore", "a/\n", "b/\n", "c/\n")
	f.Fuzz(func(t *testing.T, p, base, x, y string) {
		kind := kindOf(p)
		bs, xs, ys := wsideOf("b0", 1, base), wsideOf("c1", 2, x), wsideOf("c2", 3, y)
		m1, m2 := mergeLines(p, kind, bs, xs, ys), mergeLines(p, kind, bs, ys, xs)
		if !bytes.Equal(m1.Keep.Bytes, m2.Keep.Bytes) || m1.Keep.Content != m2.Keep.Content || m1.Lines != m2.Lines || len(m1.Copies) != len(m2.Copies) {
			t.Errorf("%q: %+v and %+v", p, m1, m2)
		}
	})
}
