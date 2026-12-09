package reconcile

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// contentNameOn returns the name m's group gives content.
func contentNameOn(t *testing.T, m Machine, content string) string {
	t.Helper()
	s, err := open(m)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	return s.contentName(sha256.Sum256([]byte(content)))
}

// keptFirst returns a and b, first the one a whole-file merge of the two
// keeps at the path in m's group: the content of the smaller name.
func keptFirst(t *testing.T, m Machine, a, b string) (string, string) {
	t.Helper()
	if contentNameOn(t, m, a) < contentNameOn(t, m, b) {
		return a, b
	}
	return b, a
}

// apart puts at path, on each machine, a content of its own, after both
// held base: two changes made apart, the laptop's published first.
func apart(t *testing.T, laptop, pc wstation, path, base, onLaptop, onPC string) {
	t.Helper()
	laptop.put(t, path, base)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, path, onLaptop)
	pc.put(t, path, onPC)
	laptop.cycle(t)
}

// Lines two machines changed apart, apart from each other, merge into one
// file holding both, which the merging machine writes in the same cycle:
// the next publishes nothing (a merge does not move Local until it is
// written), its file is dated when the merge was made, and nothing of it is
// left in the state's folder. The other machine writes it as any version.
func TestLinesChangedApartMergeIntoOneFile(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	apart(t, laptop, pc, "a.md", "1\n2\n3\n4\n5\n", "one\n2\n3\n4\n5\n", "1\n2\n3\n4\nfive\n")
	// What a cycle killed while it merged left.
	merges := filepath.Join(pc.State, "merges")
	if err := os.MkdirAll(merges, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(merges, "merge-left"), []byte("left\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-2 * time.Second)
	r := pc.cycle(t)
	if left, err := os.ReadDir(merges); len(left) != 0 {
		t.Errorf("left in the state: %v, %v", left, err)
	}
	if !slices.Equal(r.Merged, []string{"a.md"}) || len(r.Copies)+len(r.Conflicts)+len(r.Frozen) != 0 ||
		!slices.Equal(r.Written, []string{"a.md"}) || r.Published != 2 {
		t.Fatalf("the PC's merge: %+v", r)
	}
	if got := pc.files(t)["a.md"]; got != "one\n2\n3\n4\nfive\n" {
		t.Errorf("the PC holds %q", got)
	}
	if info, err := os.Stat(filepath.Join(pc.root, "a.md")); err != nil || info.ModTime().Before(before) {
		t.Errorf("the merge is dated %v, made after %v: %v", info.ModTime(), before, err)
	}
	if again := pc.cycle(t); again.Published+len(again.Written)+len(again.Merged) != 0 {
		t.Errorf("the PC's next cycle: %+v", again)
	}
	if got := laptop.cycle(t); !slices.Equal(got.Written, []string{"a.md"}) || len(got.Merged)+got.Published != 0 {
		t.Errorf("the laptop: %+v", got)
	}
	same(t, laptop, pc)
}

// One line changed apart in a file people read is left between markers,
// both sides kept, said as a conflict, the same on both machines.
func TestALineChangedApartOnBothIsLeftBetweenMarkers(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	apart(t, laptop, pc, "a.md", "1\n2\n3\n4\n5\n", "1\n2\nL\n4\n5\n", "1\n2\nP\n4\n5\n")
	r := pc.cycle(t)
	if !slices.Equal(r.Conflicts, []string{"a.md"}) || len(r.Copies) != 0 {
		t.Fatalf("the PC's merge: %+v", r)
	}
	laptop.cycle(t)
	same(t, laptop, pc)
	got := pc.files(t)["a.md"]
	for _, want := range []string{"1\n2\n<<<<<<< ", "\nL\n", "\nP\n", "\n=======\n", "\n>>>>>>> ", "\n4\n5\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("the merge %q lacks %q", got, want)
		}
	}
}

// A machine that first synchronizes a root holding an older version of a
// file takes it as that version, and the newer is written over it: no
// change made apart, no copy (design, step 10, revision item 5). A file
// whose path the group keeps only as deleted is made again, as a person
// makes it (step 7).
func TestAStaleFirstSynchronizationTakesTheNewerVersion(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "old\n")
	laptop.put(t, "gone.md", "was here\n")
	laptop.cycle(t)
	laptop.put(t, "a.md", "new\n")
	laptop.remove(t, "gone.md")
	laptop.cycle(t)
	pc.put(t, "a.md", "old\n")
	pc.put(t, "gone.md", "was here\n")
	r := pc.cycle(t)
	if len(r.Merged)+len(r.Copies)+len(r.Frozen)+len(r.Removed) != 0 || !slices.Equal(r.Written, []string{"a.md"}) || r.Published != 1 {
		t.Errorf("the PC's first cycle: %+v", r)
	}
	laptop.cycle(t)
	same(t, laptop, pc)
	if files := pc.files(t); len(files) != 2 || files["a.md"] != "new\n" || files["gone.md"] != "was here\n" {
		t.Errorf("the PC holds %v", files)
	}
	// After its first synchronization, a machine takes no file for an older
	// version: a person made it, and it is published.
	// (Not with the content the path first had: a version with no parents
	// is named by path and content alone, and that one is the first.)
	for _, text := range []string{"first\n", "second\n", "third\n"} {
		laptop.put(t, "b.md", text)
		laptop.cycle(t)
	}
	pc.put(t, "b.md", "second\n")
	if r := pc.cycle(t); !slices.Equal(r.Kept, []string{"b.md"}) || len(r.Merged) != 0 || len(r.Copies) != 1 {
		t.Errorf("a file made after the first synchronization: %+v", r)
	}
}

// A merge whose contents cannot be had now (blobs gone from the remote)
// leaves the path as it is, said, and merges nothing: a machine that can
// read them merges it.
func TestAMergeThatCannotReadItsContentsLeavesThePath(t *testing.T) {
	t.Parallel()
	l, p, root := workspacePair(t)
	laptop, pc := markedStation(t, l), markedStation(t, p)
	apart(t, laptop, pc, "a.md", "1\n2\n3\n4\n5\n", "one\n2\n3\n4\n5\n", "1\n2\n3\n4\nfive\n")
	if err := os.RemoveAll(filepath.Join(root, "blobs")); err != nil {
		t.Fatal(err)
	}
	r := pc.cycle(t)
	said := slices.ContainsFunc(r.Notes, func(n string) bool {
		return strings.HasPrefix(n, "a.md: its versions made apart cannot be read to merge now")
	})
	if len(r.Merged) != 0 || !slices.Contains(r.Frozen, "a.md") || !said {
		t.Errorf("the PC's cycle: %+v", r)
	}
	if got := pc.files(t)["a.md"]; got != "1\n2\n3\n4\nfive\n" {
		t.Errorf("the PC holds %q", got)
	}
}

// A conflict copy the rules would hold here (the copy of .env.example has
// a secret's name) is not made: the file is left as it is on both, said.
func TestACopyTheRulesWouldHoldIsNotMade(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	apart(t, laptop, pc, ".env.example", "A=1\n", "A=2\n", "A=3\n")
	r := pc.cycle(t)
	said := slices.ContainsFunc(r.Notes, func(n string) bool {
		return strings.HasPrefix(n, ".env.example: its conflict copy .env.conflict-") && strings.Contains(n, "would be held here as a secret")
	})
	if len(r.Merged)+len(r.Kept)+len(r.Copies)+len(r.CopiesLater) != 0 || !said {
		t.Errorf("the PC's cycle: %+v", r)
	}
	laptop.cycle(t)
	if a, b := laptop.files(t)[".env.example"], pc.files(t)[".env.example"]; a != "A=2\n" || b != "A=3\n" {
		t.Errorf("the laptop holds %q and the PC %q", a, b)
	}
}

// A copy's name that holds another content leaves the path as it is, said:
// a copy is never made over a file.
func TestACopyNameHoldingAnotherContentLeavesThePath(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.cycle(t)
	kept, other := keptFirst(t, laptop.Machine, "one side\n", "the other side\n")
	copyPath := workspace.CopyName("a.md", contentNameOn(t, laptop.Machine, other))
	laptop.put(t, copyPath, "a file of that name\n")
	apart(t, laptop, pc, "a.md", "base\n", other, kept)
	r := pc.cycle(t)
	said := slices.Contains(r.Notes, "a.md: its conflict copy's name "+copyPath+" holds another content: left as it is")
	if len(r.Merged)+len(r.Kept) != 0 || !said {
		t.Errorf("the PC's cycle: %+v", r)
	}
	laptop.cycle(t)
	if files := laptop.files(t); files["a.md"] != other || files[copyPath] != "a file of that name\n" {
		t.Errorf("the laptop holds %v", files)
	}
}

// A merge's overwrite held back by the caps holds back the copy that keeps
// the content it would write over: written alone, the copy would double
// the file. The merges are counted as the merging machine's change; let
// through, both go (design, step 10, revision item 7).
func TestACopyIsHeldWithItsMergesOverwrite(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	const n = 6
	for i := range n {
		laptop.put(t, fmt.Sprintf("f%d.md", i), "base\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	mine := map[string]string{}
	for i := range n {
		path := fmt.Sprintf("f%d.md", i)
		kept, other := keptFirst(t, pc.Machine, fmt.Sprintf("one side %d\n", i), fmt.Sprintf("the other side %d\n", i))
		pc.put(t, path, kept)
		laptop.put(t, path, other)
		mine[path] = other
	}
	laptop.cycle(t)
	r := pc.cycle(t)
	if len(r.Kept) != n || len(r.Merged) != 0 || len(r.Copies) != n || !slices.Equal(r.Written, r.Copies) {
		t.Fatalf("the PC's merges: %+v", r)
	}
	held := cappedCycle(t, laptop, false)
	if len(held.Written) != 0 || len(held.Capped) != 1 || !strings.HasPrefix(held.Capped[0], pc.Identity.Machine+"/") {
		t.Errorf("held back: %+v", held)
	}
	if files := laptop.files(t); len(files) != n || !mapsEqual(files, mine) {
		t.Errorf("held back, the laptop holds %v", files)
	}
	if let := cappedCycle(t, laptop, true); len(let.Written) != 2*n {
		t.Errorf("let through: %+v", let)
	}
	same(t, laptop, pc)
}

// A merge's overwrite waits for its copy: where the copy cannot be written
// here, the file it would write over stays as it is, said, so its content
// is never only in the remote (design, step 10, revision item 7).
func TestAMergesOverwriteWaitsForItsCopy(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.cycle(t)
	kept, other := keptFirst(t, laptop.Machine, "one side\n", "the other side\n")
	apart(t, laptop, pc, "a.md", "base\n", other, kept)
	pc.cycle(t)
	copyPath := workspace.CopyName("a.md", contentNameOn(t, laptop.Machine, other))
	if err := os.MkdirAll(filepath.Join(laptop.root, copyPath, "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := laptop.cycle(t)
	if got := laptop.files(t)["a.md"]; got != other {
		t.Errorf("the laptop's file became %q", got)
	}
	said := slices.Contains(r.Notes, "a.md: its content was to arrive at "+copyPath+" here, which was not written: it stays until it is")
	if !slices.Contains(r.Frozen, "a.md") || !said {
		t.Errorf("the laptop's cycle: %+v", r)
	}
}

// mapsEqual tells whether a and b hold the same.
func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// The base of heads after a criss-cross is the merge of their best common
// ancestors over theirs, as git's recursive strategy makes it: one content
// when they agree, none when they do not; a deletion is no base, nor a
// version two heads do not share (design, step 10, revision items 3, 4).
func TestTheBaseOfACrissCrossIsItsBasesMerged(t *testing.T) {
	t.Parallel()
	g := newGraph(ledger.Workspace)
	n := 0
	add := func(content string, parents ...string) string {
		t.Helper()
		n++
		v := Version{Path: "p.bin", Parents: slices.Sorted(slices.Values(parents)), Content: content}
		if content != "" {
			v.Blob = fmt.Sprintf("b%d", n)
		}
		id, err := g.Add(v)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	c := &wrun{s: &session{graph: g}}
	baseOf := func(heads ...string) string {
		t.Helper()
		base, err := c.baseOf("p.bin", kindOf("p.bin"), g.BestCommon(heads[:1], heads[1:]), nil)
		if err != nil {
			t.Fatal(err)
		}
		if base == nil {
			return "none"
		}
		return base.Content
	}
	r1, r2 := add("x"), add("y")
	a, b := add("base", r1), add("base", r2)
	if got := baseOf(add("m1", a, b), add("m2", a, b)); got != "base" {
		t.Errorf("bases that agree: %s", got)
	}
	c2 := add("another base", r2)
	if got := baseOf(add("m3", a, c2), add("m4", a, c2)); got != "none" {
		t.Errorf("bases that do not agree: %s", got)
	}
	d := add("", r1)
	if got := baseOf(add("h1", d), add("h2", d)); got != "none" {
		t.Errorf("a deletion: %s", got)
	}
	if got := baseOf(add("h3", a), add("h4", a), add("h5", a)); got != "base" {
		t.Errorf("one best: %s", got)
	}
	if got := baseOf(add("h6", r1), add("h7", r2)); got != "none" {
		t.Errorf("none shared: %s", got)
	}
}

// The best common ancestors of two sets of versions, each taken as one,
// are the versions some version of each descends from that no other such
// descends from: of the heads folded so far and the next.
func TestBestCommonOfTwoSets(t *testing.T) {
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
	c := add(Version{Path: "p", Parents: []string{a}, Content: "c", Blob: "bc"})
	d := add(Version{Path: "p", Parents: []string{a}, Content: "d", Blob: "bd"})
	if got := g.BestCommon([]string{a, b}, []string{c}); !slices.Equal(got, []string{a}) {
		t.Errorf("of a set holding c's parent = %v, want the parent", got)
	}
	if got := g.BestCommon([]string{c, d}, []string{b}); !slices.Equal(got, []string{root}) {
		t.Errorf("of a set and a version apart = %v, want the root", got)
	}
	if got := g.BestCommon([]string{c}, []string{d}); !slices.Equal(got, []string{a}) {
		t.Errorf("of two = %v, want their parent", got)
	}
	if got := g.BestCommon([]string{c}, []string{c}); !slices.Equal(got, []string{c}) {
		t.Errorf("of one with itself = %v", got)
	}
	if got, other := g.BestCommon([]string{c}, nil), g.BestCommon(nil, []string{c}); got != nil || other != nil {
		t.Errorf("with none = %v, %v", got, other)
	}
}

// refusingBlobs is a folder remote that takes no blob: every name holds
// another's content.
type refusingBlobs struct {
	*remote.Folder
}

func (r *refusingBlobs) PutFile(ctx context.Context, name string, body io.ReaderAt, size int64, sum [32]byte) error {
	if strings.HasPrefix(name, "blobs/") {
		return fmt.Errorf("refused %s: %w", name, remote.ErrConflict)
	}
	return r.Folder.PutFile(ctx, name, body, size, sum)
}

func (r *refusingBlobs) Put(ctx context.Context, name string, data []byte) error {
	if strings.HasPrefix(name, "blobs/") {
		return fmt.Errorf("refused %s: %w", name, remote.ErrConflict)
	}
	return r.Folder.Put(ctx, name, data)
}

// A merge whose content cannot be stored is not published, nor reported as
// made: its path stays as it is, said, and the next cycle merges it again
// (found by the independent review of step 10b: merges were reported
// before they were published).
func TestAMergeNotStoredIsNotReported(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	apart(t, laptop, pc, "a.md", "1\n2\n3\n4\n5\n", "one\n2\n3\n4\n5\n", "1\n2\n3\n4\nfive\n")
	stoppedAt(t, pc, "record") // the PC publishes its change, and stops before it merges
	f, ok := pc.Remote.(*remote.Folder)
	if !ok {
		t.Fatalf("the machine's remote is a %T", pc.Remote)
	}
	refusing := pc
	refusing.Remote = &refusingBlobs{f}
	r := refusing.cycle(t)
	if len(r.Merged)+len(r.Copies)+len(r.Conflicts) != 0 || !slices.Contains(r.Frozen, "a.md") {
		t.Errorf("a merge not stored: %+v", r)
	}
	if again := pc.cycle(t); !slices.Equal(again.Merged, []string{"a.md"}) {
		t.Errorf("the next cycle: %+v", again)
	}
}

// A path frozen here, below a folder gone here whole, is not merged here
// though two heads wait: what this machine leaves as it is, it does not
// merge either.
func TestAPathFrozenHereIsNotMerged(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "proj/docs", 100)
	laptop.put(t, "notes.md", "n\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, "proj/docs/f000.md", "the laptop's edit\n")
	laptop.cycle(t)
	pc.put(t, "proj/docs/f000.md", "the PC's edit\n")
	stoppedAt(t, pc, "record") // the PC publishes its edit, and stops before it merges
	if err := os.RemoveAll(filepath.Join(laptop.root, "proj")); err != nil {
		t.Fatal(err)
	}
	if r := laptop.cycle(t); !slices.Equal(r.Vanished, []string{"proj"}) || len(r.Merged) != 0 {
		t.Errorf("the laptop's cycle: vanished %v, merged %v", r.Vanished, r.Merged)
	}
}

// A cycle that stops merging at its deadline is cut, said, though every
// merge it made was its own file already and left nothing to write.
func TestACycleThatStopsMergingIsCut(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	const n = 12
	for i := range n {
		laptop.put(t, fmt.Sprintf("f%02d.md", i), "1\n2\n3\n4\n5\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	for i := range n {
		// The PC's edit is one the laptop made too: each merge is the
		// laptop's file.
		pc.put(t, fmt.Sprintf("f%02d.md", i), "one\n2\n3\n4\n5\n")
		laptop.put(t, fmt.Sprintf("f%02d.md", i), "one\n2\n3\n4\nfive\n")
	}
	pc.cycle(t)
	slow := slowly(t, laptop, 300*time.Millisecond)
	p := slow.policy()
	p.Deadline = 3 * time.Second
	r, err := WorkspaceCycle(ctx, slow.Machine, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Merged) == 0 || len(r.Merged) == n || len(r.Written) != 0 || !r.Cut {
		t.Errorf("merged %d of %d, wrote %v, cut %v", len(r.Merged), n, r.Written, r.Cut)
	}
}

// The root's marker is checked again before the merges are published: a
// root whose marker went while the cycle ran publishes no merge.
func TestNoMergeIsPublishedFromARootWhoseMarkerWent(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	apart(t, laptop, pc, "a.md", "1\n2\n3\n4\n5\n", "one\n2\n3\n4\n5\n", "1\n2\n3\n4\nfive\n")
	pc.put(t, "a.md", "1\n2\n3\n4\nfive\n")
	gone := false
	_, err := workspaceCycle(ctx, pc.Machine, pc.policy(), func(step string) error {
		if step == "record" && !gone {
			gone = true
			return os.Remove(filepath.Join(pc.root, workspace.RootMarker))
		}
		return nil
	})
	if !errors.Is(err, ErrRoot) || !gone {
		t.Fatalf("the PC's cycle: %v", err)
	}
	if r := laptop.cycle(t); !slices.Equal(r.Merged, []string{"a.md"}) {
		t.Errorf("the laptop merged %v: the PC published a merge", r.Merged)
	}
}

// The merging machine's own overwrite waits for its own copy: where the
// copy cannot be written there, its file stays as it is, its content on no
// other path there. Its merges carry its own change as their origin (design,
// step 10, revision item 7).
func TestTheMergingMachinesOverwriteWaitsForItsCopy(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.cycle(t)
	kept, mine := keptFirst(t, pc.Machine, "one side\n", "the other side\n")
	apart(t, laptop, pc, "a.md", "base\n", kept, mine)
	copyPath := workspace.CopyName("a.md", contentNameOn(t, pc.Machine, mine))
	if err := os.MkdirAll(filepath.Join(pc.root, copyPath, "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := pc.cycle(t)
	if got := pc.files(t)["a.md"]; got != mine || !slices.Equal(r.Kept, []string{"a.md"}) || len(r.Copies) != 0 || !slices.Equal(r.CopiesLater, []string{copyPath}) {
		t.Errorf("the PC's file became %q: %+v", got, r)
	}
}

// A merge reads each content once, the file here from the disk, and writes
// its merge here from what it made: of three heads made apart over one
// base, the merging machine fetches the base and the two others' heads,
// each once (each step needs the base), never its own nor its merge.
func TestAMergeFetchesEachContentOnceAndNothingItHolds(t *testing.T) {
	t.Parallel()
	laptop, pc, desk := threeStations(t)
	laptop.put(t, "a.md", "1\n2\n3\n4\n5\n6\n7\n")
	for _, w := range []wstation{laptop, pc, desk} {
		w.cycle(t)
	}
	laptop.put(t, "a.md", "one\n2\n3\n4\n5\n6\n7\n")
	stoppedAt(t, laptop, "record")
	pc.put(t, "a.md", "1\n2\n3\nfour\n5\n6\n7\n")
	stoppedAt(t, pc, "record")
	desk.put(t, "a.md", "1\n2\n3\n4\n5\n6\nseven\n")
	m, asked := askingOn(t, desk.Machine)
	counted := desk
	counted.Machine = m
	r := counted.cycle(t)
	if got := desk.files(t)["a.md"]; got != "one\n2\n3\nfour\n5\n6\nseven\n" || !slices.Equal(r.Merged, []string{"a.md"}) {
		t.Fatalf("the desk merged %q: %+v", got, r)
	}
	s, err := open(desk.Machine)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	own := s.contentName(sha256.Sum256([]byte("1\n2\n3\n4\n5\n6\nseven\n")))
	var held []string // the blobs of the desk's own head and of its merge
	for _, id := range s.graph.byPath["a.md"] {
		if v := s.graph.versions[id]; v.Content == own || len(v.Parents) == 3 {
			held = append(held, v.Blob)
		}
	}
	fetched := 0
	for name, n := range asked.gets {
		if !strings.HasPrefix(name, "blobs/") {
			continue
		}
		fetched++
		if n > 1 || slices.Contains(held, name) {
			t.Errorf("the desk fetched %s %d times (its own head or merge: %v)", name, n, slices.Contains(held, name))
		}
	}
	if fetched != 3 || len(held) != 2 {
		t.Errorf("the desk fetched %d blobs; its own head and merge are %v", fetched, held)
	}
}

// A conflict copy already there is not made again: a second conflict that
// puts the same content beside the file names that copy, publishes no
// version of it, and says no copy made.
func TestACopyAlreadyThereIsNotMadeAgain(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.cycle(t)
	// Contents in the order of their names: the laptop's last, so it loses
	// both conflicts.
	texts := make([]string, 8)
	for i := range texts {
		texts[i] = fmt.Sprintf("content %d\n", i)
	}
	slices.SortFunc(texts, func(a, b string) int {
		return strings.Compare(contentNameOn(t, laptop.Machine, a), contentNameOn(t, laptop.Machine, b))
	})
	first, second, mine := texts[0], texts[1], texts[7]
	apart(t, laptop, pc, "a.md", "base\n", mine, first)
	pc.cycle(t)
	laptop.cycle(t)
	copyPath := workspace.CopyName("a.md", contentNameOn(t, laptop.Machine, mine))
	laptop.put(t, "a.md", mine)
	laptop.cycle(t)
	pc.put(t, "a.md", second)
	r := pc.cycle(t)
	if files := pc.files(t); !slices.Equal(r.Kept, []string{"a.md"}) || len(r.Merged) != 0 || len(r.Copies) != 0 || files["a.md"] != second || files[copyPath] != mine {
		t.Errorf("the second conflict: %+v; the PC holds %v", r, files)
	}
	s, err := open(pc.Machine)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if n := len(s.graph.byPath[copyPath]); n != 1 {
		t.Errorf("the copy has %d versions", n)
	}
}

// Each step of a fold goes over the base of every head it folded with the
// next: here the desk's head, made over the older version, is folded first,
// and the laptop's line changed back is kept against the PC's, both made
// over the newer.
func TestAFoldStepGoesOverTheBaseOfAllItFolded(t *testing.T) {
	t.Parallel()
	laptop, pc, desk := threeStations(t)
	laptop.put(t, "a.md", "1\n2\n3\n4\n5\n6\n7\n8\n9\n")
	for _, w := range []wstation{laptop, pc, desk} {
		w.cycle(t)
	}
	laptop.put(t, "a.md", "1\n2\nX\n4\n5\n6\n7\n8\n9\n")
	laptop.cycle(t)
	pc.cycle(t)
	onLaptop, onPC := "1\n2\n3\n4\n5\n6\nseven\n8\n9\n", "1\n2\nX\n4\n5\n6\n7\n8\nnine\n"
	l, p := contentNameOn(t, laptop.Machine, onLaptop), contentNameOn(t, laptop.Machine, onPC)
	var first, onDesk string
	for i := 0; onDesk == ""; i++ {
		first = fmt.Sprintf("one %d", i)
		d := first + "\n2\n3\n4\n5\n6\n7\n8\n9\n"
		if n := contentNameOn(t, laptop.Machine, d); n < l && n < p {
			onDesk = d
		}
	}
	desk.put(t, "a.md", onDesk)
	stoppedAt(t, desk, "record")
	laptop.put(t, "a.md", onLaptop)
	stoppedAt(t, laptop, "record")
	pc.put(t, "a.md", onPC)
	stoppedAt(t, pc, "record")
	r := desk.cycle(t)
	if got, want := desk.files(t)["a.md"], first+"\n2\n3\n4\n5\n6\nseven\n8\nnine\n"; got != want {
		t.Errorf("the desk merged a.md into %q, want %q (%+v)", got, want, r)
	}
}

// Where every side of a whole decision is as its own base had it, none
// gives way: the path keeps one and the others go beside it; it is never
// deleted.
func TestAWholeDecisionWhereEverySideIsItsBaseKeepsThemAll(t *testing.T) {
	t.Parallel()
	sides := []wside{{Content: "a", Size: 1}, {Content: "b", Size: 1}, {Content: "c", Size: 1}}
	baseOf := func(set []wside, next wside) (*wside, error) {
		if len(set) == 2 { // a side's own, with the two others
			return &wside{Content: next.Content, Size: 1}, nil
		}
		return nil, nil // the first step's: none, a copy, the fold whole
	}
	m, err := foldOver("p.bin", kindOf("p.bin"), sides, baseOf, func(*wside) error { return nil })
	if err != nil || m.Delete || m.Keep.Content != "a" || len(m.Copies) != 2 {
		t.Errorf("the fold: %+v, %v", m, err)
	}
}

// A content fetched for a merge that is not the one its version names is
// not merged: the path stays as it is, said.
func TestAMergeOfAContentNotItsVersionsIsNotMade(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "1\n2\n3\n4\n5\n")
	laptop.cycle(t)
	pc.cycle(t)
	content := []byte("1\n2\n3\n4\nwhat the blob holds\n")
	path, sum := onDisk(t, content)
	s, err := open(laptop.Machine)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	blob, err := s.storeBlob(ctx, path, int64(len(content)), sum)
	if err != nil {
		t.Fatal(err)
	}
	lying := Version{Path: "a.md", Parents: []string{s.state.Local["a.md"]}, Blob: blob, Size: int64(len(content)), Time: 1e18,
		Content: s.contentName(sha256.Sum256([]byte("one\n2\n3\n4\n5\n")))}
	err = s.publish(ctx, [][]Version{{lying}}, s.state.Change+1, true)
	s.close()
	if err != nil {
		t.Fatal(err)
	}
	pc.put(t, "a.md", "1\n2\n3\n4\nfive\n")
	r := pc.cycle(t)
	said := slices.ContainsFunc(r.Notes, func(n string) bool {
		return strings.HasPrefix(n, "a.md: its versions made apart cannot be read to merge now")
	})
	if len(r.Merged) != 0 || !said {
		t.Errorf("the PC's cycle: %+v", r)
	}
}

// After its first synchronization, a file a stopped write left here, of a
// version the group deleted since, is that version (placed), and goes.
func TestAWriteLeftHereOfAPathDeletedSinceGoes(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	pc.cycle(t) // the PC's first synchronization, of nothing
	laptop.put(t, "n.md", "one\n")
	laptop.put(t, "stays.md", "stays\n") // not every file goes: that waits (wguards.go)
	laptop.cycle(t)
	src, err := os.Stat(filepath.Join(laptop.root, "n.md"))
	if err != nil {
		t.Fatal(err)
	}
	// What a PC cycle killed after it wrote n.md left: the file, with its
	// version's time, nothing kept of it.
	pc.put(t, "n.md", "one\n")
	if err := os.Chtimes(filepath.Join(pc.root, "n.md"), time.Time{}, src.ModTime()); err != nil {
		t.Fatal(err)
	}
	laptop.remove(t, "n.md")
	laptop.cycle(t)
	r := pc.cycle(t)
	laptop.cycle(t)
	if _, ok := pc.files(t)["n.md"]; ok || r.Published != 0 {
		t.Errorf("the PC kept n.md: %+v", r)
	}
	if _, ok := laptop.files(t)["n.md"]; ok {
		t.Error("n.md came back to the laptop")
	}
}

// The caps hold with a merge's overwrite only the files of that change: a
// file another change brings, of the content a held overwrite keeps here,
// is written.
func TestTheCapsHoldWithAnOverwriteOnlyItsOwnChange(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	const n = 6
	for i := range n {
		laptop.put(t, fmt.Sprintf("f%d.md", i), "base\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	kept, other := make([]string, n), make([]string, n)
	for i := range n {
		kept[i], other[i] = keptFirst(t, pc.Machine, fmt.Sprintf("one side %d\n", i), fmt.Sprintf("the other side %d\n", i))
	}
	// One change of the PC: a new file holding what the laptop's f0 will.
	pc.put(t, "new.md", other[0])
	pc.cycle(t)
	// The laptop publishes its edits, and stops before it writes new.md.
	for i := range n {
		laptop.put(t, fmt.Sprintf("f%d.md", i), other[i])
	}
	stoppedAt(t, laptop, "record")
	// Another change of the PC: its edits, merged, kept, the laptop's beside.
	for i := range n {
		pc.put(t, fmt.Sprintf("f%d.md", i), kept[i])
	}
	if r := pc.cycle(t); len(r.Kept) != n {
		t.Fatalf("the PC kept whole %v", r.Kept)
	}
	held := cappedCycle(t, laptop, false)
	if got := laptop.files(t)["new.md"]; got != other[0] || len(held.Capped) != 1 {
		t.Errorf("new.md holds %q; held back: %+v", got, held)
	}
}

// A path that is one of two names of one file to Windows or macOS is not
// merged, though two heads wait: it is left as it is until one name goes.
func TestAPathOfTwoNamesOfOneFileIsNotMerged(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	// Two heads of x.bin made apart (no parents), and X.bin.
	err := publishOn(t, pc.Machine, 1, []Version{file(pc.Machine, "x.bin", "one")}, []Version{file(pc.Machine, "x.bin", "two")},
		[]Version{file(pc.Machine, "X.bin", "three")})
	if err != nil {
		t.Fatal(err)
	}
	if r := laptop.cycle(t); len(r.Merged) != 0 || !slices.Contains(r.Frozen, "x.bin") {
		t.Errorf("the laptop's cycle: %+v", r)
	}
}

// A text merge is dated when it is made, not as its inputs were: tools that
// trust a file's time see it changed (design, step 10, revision item 11).
func TestATextMergeIsDatedWhenMade(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "1\n2\n3\n4\n5\n")
	laptop.cycle(t)
	pc.cycle(t)
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, w := range []wstation{laptop, pc} {
		text := "one\n2\n3\n4\n5\n"
		if w.root == pc.root {
			text = "1\n2\n3\n4\nfive\n"
		}
		w.put(t, "a.md", text)
		if err := os.Chtimes(filepath.Join(w.root, "a.md"), time.Time{}, old); err != nil {
			t.Fatal(err)
		}
		if w.root == laptop.root {
			laptop.cycle(t)
		}
	}
	before := time.Now().Add(-2 * time.Second)
	r := pc.cycle(t)
	info, err := os.Stat(filepath.Join(pc.root, "a.md"))
	if err != nil || !slices.Equal(r.Merged, []string{"a.md"}) || info.ModTime().Before(before) {
		t.Errorf("the merge %v is dated %v, made after %v: %v", r.Merged, info.ModTime(), before, err)
	}
}
