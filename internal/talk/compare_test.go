package talk

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// 15a1: a file here is compared by what the cutter knows of it, with no byte
// of it read, as the PC read 15 GB a minute comparing what it had placed.
func TestWhatTheCutterKnowsIsComparedWithNoByteRead(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), base)
	write(t, b.path(rel), base)
	a.cut(t)
	b.cut(t)
	appendTo(t, a.path(rel), talkLine("user", "u2", "a1", "t3"))
	a.cut(t)
	if r := b.runShadow(t); r.Behind != 1 || len(r.BehindFiles) != 1 || r.BehindFiles[0] != rel {
		t.Fatalf("%+v", r)
	}
	// Its bytes changed in their middle, its size and time kept, and what was
	// found forgotten: the tree still says it, from the cutter's digest.
	p := b.path(rel)
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	other := slices.Clone(base)
	other[10] ^= 1
	write(t, p, other)
	if err := os.Chtimes(p, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(b.home, "found.json")); err != nil {
		t.Fatal(err)
	}
	if r := b.runShadow(t); r.Behind != 1 {
		t.Fatalf("a byte of it was read: %+v", r)
	}
}

// A file that changed since it was cut is left for the next turn, and said
// once it is cut.
func TestAFileChangedSinceItWasCutIsComparedOnceCut(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), base)
	write(t, b.path(rel), base)
	a.cut(t)
	b.cut(t)
	appendTo(t, a.path(rel), talkLine("user", "u2", "a1", "t3"))
	a.cut(t)
	p := b.path(rel)
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	// Grown, its time kept: its size tells it.
	appendTo(t, p, talkLine("user", "x2", "a1", "t9"))
	if err := os.Chtimes(p, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if r := b.runShadow(t); r.Alike+r.Ahead+r.Behind+r.Apart != 0 {
		t.Fatalf("a file that grew since it was cut was compared: %+v", r)
	}
	// Its size kept, written since: its time tells it.
	write(t, p, slices.Concat(talkLine("user", "u1", "", "t8"), talkLine("assistant", "zz", "u1", "t2")))
	if err := os.Chtimes(p, info.ModTime().Add(time.Hour), info.ModTime().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if r := b.runShadow(t); r.Alike+r.Ahead+r.Behind+r.Apart != 0 {
		t.Fatalf("a file written since it was cut was compared: %+v", r)
	}
	appendTo(t, p, talkLine("user", "x2", "zz", "t9"))
	b.cut(t)
	if r := b.runShadow(t); r.Apart != 1 {
		t.Fatalf("once cut, it is not said apart: %+v", r)
	}
}

// What was found is said again while neither side changed, and found again
// when the group's end moves on.
func TestWhatWasFoundIsKeptUntilTheGroupMovesOn(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), base)
	write(t, b.path(rel), base)
	a.cut(t)
	b.cut(t)
	if r := b.runShadow(t); r.Alike != 1 {
		t.Fatalf("%+v", r)
	}
	if r := b.runShadow(t); r.Alike != 1 {
		t.Fatalf("said again: %+v", r)
	}
	appendTo(t, a.path(rel), talkLine("user", "u2", "a1", "t3"))
	a.cut(t)
	if r := b.runShadow(t); r.Alike != 0 || r.Behind != 1 {
		t.Fatalf("the group moved on and it is still said alike: %+v", r)
	}
	m := loadMemo(filepath.Join(b.home, "found.json"))
	if m.Compared[rel].Is != "behind" {
		t.Fatalf("what was found is not kept: %+v", m.Compared)
	}
}

// What was kept is what is said while nothing changed; what it does not know
// is weighed again.
func TestWhatWasKeptIsSaidAndWhatItDoesNotKnowIsWeighedAgain(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), base)
	write(t, b.path(rel), base)
	a.cut(t)
	b.cut(t)
	if r := b.runShadow(t); r.Alike != 1 {
		t.Fatalf("%+v", r)
	}
	found := filepath.Join(b.home, "found.json")
	set := func(is string) {
		m := loadMemo(found)
		c := m.Compared[rel]
		c.Is = is
		m.Compared[rel] = c
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		write(t, found, raw)
	}
	set("apart")
	if r := b.runShadow(t); r.Apart != 1 || r.Alike != 0 {
		t.Fatalf("what was kept is not what was said: %+v", r)
	}
	set("later")
	if r := b.runShadow(t); r.Alike != 1 || r.Behind != 0 {
		t.Fatalf("what is not known was not weighed again: %+v", r)
	}
	// Gone from here: forgotten after a turn that looked at every file.
	if err := os.Remove(b.path(rel)); err != nil {
		t.Fatal(err)
	}
	b.runShadow(t)
	if _, ok := loadMemo(found).Compared[rel]; ok {
		t.Fatal("what was found of a file gone is kept")
	}
}

// A file rewritten in its place, of the same size, is told by the cutter, and
// is apart (found by the independent review of 15a1).
func TestAFileRewrittenInItsPlaceIsApart(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), base)
	write(t, b.path(rel), base)
	a.cut(t)
	b.cut(t)
	// Its first word said later, the other keeps the name.
	other := bytes.Replace(bytes.Replace(base, []byte("hello u1"), []byte("HELLO u1"), 1), []byte(`"t1"`), []byte(`"t9"`), 1)
	f, err := os.OpenFile(b.path(rel), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(other, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(b.path(rel), future, future); err != nil {
		t.Fatal(err)
	}
	b.cut(t)
	if r := b.runShadow(t); r.Apart != 1 || r.Alike+r.Behind != 0 {
		t.Fatalf("%+v", r)
	}
}

// What is not compared is said, with why.
func TestWhatIsNotComparedIsSaid(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), base)
	a.cut(t)
	write(t, b.path(rel), base)
	if r := b.runShadow(t); len(r.Unsettled) != 1 || !strings.HasSuffix(r.Unsettled[0], ": not cut here") {
		t.Fatalf("%+v", r)
	}
	b.cut(t)
	appendTo(t, b.path(rel), []byte(`{"type":"user","half`))
	b.cut(t)
	if r := b.runShadow(t); len(r.Unsettled) != 1 || !strings.Contains(r.Unsettled[0], "not as it was cut") || r.Alike != 0 {
		t.Fatalf("%+v", r)
	}
}

// A temporary folder's file that is here already is left alone too.
func TestATemporaryFoldersFileHereIsLeftAlone(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := "C--Users-DANIEL-1-AppData-Local-Temp-x/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	write(t, b.path(rel), talkLine("user", "u1", "", "t1"))
	b.cut(t)
	if r := b.runPlace(t); r.TemporaryOther != 1 || r.Alike+r.Behind+r.Apart+r.Ahead+r.Placed != 0 {
		t.Fatalf("%+v", r)
	}
}

// The time of a conversation not placed is kept by its content: not read
// again while it does not change.
func TestTheTimeOfAContentIsKept(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), stamped("user", "u1", "", b.clock.Add(-100*24*time.Hour)))
	a.cut(t)
	s := b.placer()
	s.KeepDays = 30
	s.Now = func() time.Time { return b.clock }
	r, err := s.Run()
	if err != nil || r.NotPlaced["older than this machine keeps"] != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	m := loadMemo(filepath.Join(b.home, "found.json"))
	if len(m.Times) != 1 {
		t.Fatalf("%+v", m.Times)
	}
	// Kept: a time said younger is taken as it is.
	for k := range m.Times {
		m.Times[k] = b.clock.UnixNano()
	}
	raw, _ := json.Marshal(m)
	write(t, filepath.Join(b.home, "found.json"), raw)
	if r, err := s.Run(); err != nil || r.NotPlaced["older than this machine keeps"] != 0 || r.Placed != 1 {
		t.Fatalf("the time kept was not taken: %+v %v", r, err)
	}
}

// What was found is found again when the file here is another of the same
// length.
func TestWhatWasFoundIsFoundAgainWhenTheFileHereIsAnother(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), base)
	write(t, b.path(rel), base)
	a.cut(t)
	b.cut(t)
	if r := b.runShadow(t); r.Alike != 1 {
		t.Fatalf("%+v", r)
	}
	// Another file put in its place: the cutter tells it by its identity.
	write(t, b.path(rel)+".new", slices.Concat(talkLine("user", "u1", "", "t8"), talkLine("assistant", "a1", "u1", "t9")))
	if err := os.Rename(b.path(rel)+".new", b.path(rel)); err != nil {
		t.Fatal(err)
	}
	b.cut(t)
	if r := b.runShadow(t); r.Alike != 0 || r.Apart != 1 {
		t.Fatalf("another file of the same length is still said alike: %+v", r)
	}
}

// A file here longer than the group's content and not its continuation is
// apart, told by its bytes.
func TestALongerFileOfOtherBytesIsApart(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	write(t, b.path(rel), slices.Concat(talkLine("user", "other", "", "t8"), talkLine("assistant", "a9", "other", "t9")))
	b.cut(t)
	if r := b.runShadow(t); r.Apart != 1 || r.Ahead != 0 {
		t.Fatalf("%+v", r)
	}
}

// Where a way of pieces leads from one content to the other, no byte is
// read: neither of the pieces nor of the file here.
func TestTheTreeTellsBehindAndAheadWithNoByteRead(t *testing.T) {
	root := t.TempDir()
	a := newMachine(t, machineA, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	appendTo(t, a.path(rel), talkLine("assistant", "a1", "u1", "t2"))
	a.cut(t)
	ix, err := LoadIndex(root, filepath.Join(a.home, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	tr := TreeOf(rel, ix.Pieces[rel])
	heads, _ := tr.Heads()
	long := heads[0]
	short := tr.Chain(long[0].Sum)
	none := Shadow{Root: t.TempDir()}
	missing := filepath.Join(t.TempDir(), "none.jsonl")
	if is, err := none.weigh(missing, tr, long, cutState{Sum: short.End().Sum, Size: short.Size()}); err != nil || is != "behind" {
		t.Fatalf("behind: %q %v", is, err)
	}
	if is, err := none.weigh(missing, tr, short, cutState{Sum: long.End().Sum, Size: long.Size()}); err != nil || is != "ahead" {
		t.Fatalf("ahead: %q %v", is, err)
	}
}

// Two machines that cut the same bytes at other points: no way of pieces
// goes from one to the other, and the bytes tell behind and ahead.
func TestBehindAndAheadAreToldByBytesWhereNoWayLeads(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	l1, l2, l3 := talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"), talkLine("user", "u2", "a1", "t3")
	write(t, a.path(rel), l1)
	a.cut(t)
	appendTo(t, a.path(rel), slices.Concat(l2, l3))
	a.cut(t)
	write(t, b.path(rel), slices.Concat(l1, l2))
	b.cut(t)
	if r := b.runShadow(t); r.Behind != 1 {
		t.Fatalf("not behind: %+v", r)
	}
	// Ahead: weighed against a's first piece alone, which b's piece of
	// l1+l2 does not follow.
	ix, err := LoadIndex(root, filepath.Join(b.home, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	tr := TreeOf(rel, ix.Pieces[rel])
	cut, err := LoadState(filepath.Join(b.home, "cut.json"))
	if err != nil {
		t.Fatal(err)
	}
	var first Chain
	for _, p := range ix.Pieces[rel] {
		if p.Machine == machineA && p.After == "" {
			first = tr.Chain(p.Sum)
		}
	}
	if len(first) != 1 {
		t.Fatalf("a's first piece: %v", first)
	}
	is, err := b.shadow().weigh(b.path(rel), tr, first, cut.Files[rel])
	if err != nil || is != "ahead" {
		t.Fatalf("%q %v", is, err)
	}
}

func TestLeadsFollowsTheWayOfPieces(t *testing.T) {
	tr := TreeOf("f", []Piece{
		{Header: Header{File: "f", Kind: Grow, After: "", Sum: "s1", Size: 1}},
		{Header: Header{File: "f", Kind: Grow, After: "s1", Sum: "s2", Offset: 1, Size: 1}},
		{Header: Header{File: "f", Kind: Grow, After: "s2", Sum: "s3", Offset: 2, Size: 1}},
		{Header: Header{File: "f", Kind: Grow, After: "s1", Sum: "x2", Offset: 1, Size: 1}},
	})
	for _, c := range []struct {
		from, to string
		want     bool
	}{{"s1", "s3", true}, {"s2", "s3", true}, {"", "s3", true}, {"s3", "s1", false}, {"x2", "s3", false}, {"s1", "x2", true}, {"zz", "s3", false}} {
		if got := tr.Leads(c.from, c.to); got != c.want {
			t.Errorf("Leads(%s, %s) = %v", c.from, c.to, got)
		}
	}
}

// A machine names its temporary folder by a short name too: the projects of
// temporary folders are known by their look, on any machine.
func TestTemporaryFoldersAreKnownByTheirLook(t *testing.T) {
	for _, k := range []string{"C--Users-DANIEL-1-AppData-Local-Temp-claude-s-1-scratchpad", "C--Users-x-AppData-Local-Temp",
		"c--users-x-appdata-local-temp-y", "C--Windows-Temp-x", "C--Windows-SystemTemp", "-tmp", "-tmp-x", "-var-tmp-y",
		"-private-tmp-x", "-var-folders-ab-cd", "-private-var-folders-x"} {
		if !TempLike(k) || !TempSkip()(k) {
			t.Errorf("%s is not taken as temporary", k)
		}
	}
	for _, k := range []string{"C--src-demo", "C--src-Temporal", "-home-x-tmpfiles", "-tmpfoo", "-var-tmpdata", "-private-tmpx", "C--Users-x-Documents-Temp-notes", "-temple",
		"C--Users-x-AppData-Local-Templates", "-home-x-var-folders"} {
		if TempLike(k) {
			t.Errorf("%s is taken as temporary", k)
		}
	}
}

// What came of another machine's temporary folder is never placed nor kept.
func TestAnotherMachinesTemporaryFolderIsNotPlaced(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := "C--Users-DANIEL-1-AppData-Local-Temp-x/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	r := b.runPlace(t)
	if r.Placed != 0 || r.TemporaryOther != 1 || r.Held != 0 {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(b.path(rel)); !os.IsNotExist(err) {
		t.Fatalf("placed: %v", err)
	}
}
