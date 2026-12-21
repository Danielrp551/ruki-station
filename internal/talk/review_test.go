package talk

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Found by the independent review (69): a file renamed over it with the same
// length and its end kept, its middle changed, is not taken for the same.
func TestAFileRenamedOverItWithTheSameLengthIsToldWrittenAnew(t *testing.T) {
	root := t.TempDir()
	a := newMachine(t, machineA, root)
	rel := project + "/" + conv + ".jsonl"
	first := slices.Concat(talkLine("user", "u1", "", "t1"), bytes.Repeat(talkLine("assistant", "a1", "u1", "t2"), 3000))
	write(t, a.path(rel), first)
	a.cut(t)
	next := slices.Clone(first)
	next[20] ^= 1
	tmp := a.path(rel) + ".new"
	write(t, tmp, next)
	if err := os.Rename(tmp, a.path(rel)); err != nil {
		t.Fatal(err)
	}
	if r := a.cut(t); len(r.Anew) != 1 || r.Pieces == 0 {
		t.Fatalf("%+v", r)
	}
}

// One conversation on both machines, cut at other points on each, is one
// content behind the other, not two (69, 1 and 2).
func TestOneConversationCutAtOtherPointsIsBehindNotTwo(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	line1, line2 := talkLine("user", "u2", "a1", "t3"), talkLine("assistant", "a2", "u2", "t4")
	write(t, a.path(rel), base)
	a.cut(t)
	appendTo(t, a.path(rel), slices.Concat(line1, line2))
	a.cut(t)
	// B has the start and the first line, cut at once: a point A never cut at.
	write(t, b.path(rel), slices.Concat(base, line1))
	b.cut(t)
	r := b.runShadow(t)
	if len(r.Forks) != 0 || r.Folded != 1 || r.Behind != 1 || r.Apart != 0 {
		t.Fatalf("%+v", r)
	}
	if got := read(t, filepath.Join(b.home, "shadow", filepath.FromSlash(rel))); !bytes.Equal(got, read(t, a.path(rel))) {
		t.Fatal("the shadow is not the longer content")
	}
}

// A machine that lost what it remembered cuts its file again from other
// points: the same content, no second conversation (69, 2).
func TestACutAgainFromOtherPointsMakesNoFork(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	appendTo(t, a.path(rel), talkLine("assistant", "a1", "u1", "t2"))
	a.cut(t)
	if err := os.Remove(filepath.Join(a.home, "cut.json")); err != nil {
		t.Fatal(err)
	}
	// Its content the group has whole: taken as cut, nothing sent again.
	if r := a.cut(t); r.Pieces != 0 {
		t.Fatalf("cut again: %+v", r)
	}
	if r := b.runShadow(t); len(r.Forks) != 0 || r.Incomplete != 0 {
		t.Fatalf("%+v", r)
	}
}

// The content that keeps the name, and the other's name, stay as the other
// grows: no copy made again at each growth (69, 3).
func TestTheForksNamesStayAsTheyGrow(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), base)
	write(t, b.path(rel), base)
	a.cut(t)
	b.cut(t)
	// Both silent since they parted: neither said, a tie.
	appendTo(t, a.path(rel), talkLine("control", "", "", ""))
	appendTo(t, b.path(rel), talkLine("meta", "m1", "a1", "t3"))
	a.cut(t)
	b.cut(t)
	r := a.runShadow(t)
	if len(r.Forks) != 1 {
		t.Fatalf("%+v", r.Forks)
	}
	keeper := r.Forks[0].Keeper
	before, _ := filepath.Glob(filepath.Join(a.home, "shadow", project, conv+".jsonl.fork-*"))
	for i := range 3 {
		for _, m := range []*machine{a, b} {
			appendTo(t, m.path(rel), talkLine("control", "", "", ""))
			m.cut(t)
		}
		r := a.runShadow(t)
		after, _ := filepath.Glob(filepath.Join(a.home, "shadow", project, conv+".jsonl.fork-*"))
		if len(r.Forks) != 1 || r.Forks[0].Keeper != keeper || !slices.Equal(before, after) {
			t.Fatalf("growth %d: keeper %s, forks %v, files %v then %v", i, r.Forks[0].Keeper, r.Forks, before, after)
		}
	}
}

// Pieces that put together are not the digest they say are never kept (69,
// minor: a piece's Sum was never checked).
func TestPiecesThatDoNotMakeTheirDigestAreNotKept(t *testing.T) {
	root := t.TempDir()
	b := newMachine(t, machineB, root)
	content := []byte("one\n")
	h := Header{File: project + "/" + conv + ".jsonl", Kind: Grow, Size: 4, Own: sumOf(content), Sum: sumOf([]byte("two\n")), Machine: machineA, Time: 1}
	write(t, filepath.Join(root, filepath.FromSlash(h.Name())), forged(t, h, content))
	r := b.runShadow(t)
	if len(r.Wrong) != 1 || r.Written != 0 {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(filepath.Join(b.home, "shadow", project, conv+".jsonl")); err == nil {
		t.Fatal("it was kept")
	}
}

// A piece whole and where it says is to send; one damaged, misplaced or of
// another kind is not.
func TestOnlyAPieceWholeIsToSend(t *testing.T) {
	root := t.TempDir()
	a := newMachine(t, machineA, root)
	write(t, a.path(project+"/"+conv+".jsonl"), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	ix, _ := LoadIndex(root, filepath.Join(t.TempDir(), "ix.json"))
	p := ix.Pieces[project+"/"+conv+".jsonl"][0].Path
	if !Sendable(root, p) {
		t.Fatal("a good piece is not to send")
	}
	full := filepath.Join(root, filepath.FromSlash(p))
	b := read(t, full)
	moved := filepath.Join(filepath.Dir(full), "other"+Extension)
	write(t, moved, b)
	if Sendable(root, filepath.ToSlash(filepath.Join(filepath.Dir(p), "other"+Extension))) {
		t.Error("a piece not where its header says is to send")
	}
	b[len(b)-3] ^= 0xff
	write(t, full, b)
	if Sendable(root, p) {
		t.Error("a damaged piece is to send")
	}
	write(t, filepath.Join(root, "x.txt"), []byte("x"))
	if Sendable(root, "x.txt") {
		t.Error("a file that is no piece is to send")
	}
}

// A shadow past its time leaves the rest for the next turn, and says so.
func TestAShadowPastItsTimeLeavesTheRest(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	write(t, a.path(project+"/"+conv+".jsonl"), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	sh := b.shadow()
	sh.Until = b.clock.Add(-time.Second)
	sh.Now = func() time.Time { return b.clock }
	r, err := sh.Run()
	if err != nil || r.Left != 1 || r.Written != 0 {
		t.Fatalf("%+v %v", r, err)
	}
}

// What is added to a file of the shadow must end at the digest its last piece
// says, or it is taken back; the file stays as it was.
func TestAnAppendThatDoesNotMakeItsDigestIsTakenBack(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	b.runShadow(t)
	shadowFile := filepath.Join(b.home, "shadow", filepath.FromSlash(rel))
	before := read(t, shadowFile)
	ix, _ := LoadIndex(root, filepath.Join(t.TempDir(), "ix.json"))
	first := ix.Pieces[rel][0]
	content := []byte("two\n")
	h := Header{File: rel, Kind: Grow, After: first.Sum, Offset: first.Size, Size: 4, Own: sumOf(content), Sum: sumOf([]byte("lies")), Machine: machineA, Time: 2}
	write(t, filepath.Join(root, filepath.FromSlash(h.Name())), forged(t, h, content))
	r := b.runShadow(t)
	if len(r.Wrong) != 1 {
		t.Fatalf("%+v", r)
	}
	if got := read(t, shadowFile); !bytes.Equal(got, before) {
		t.Fatalf("the shadow's file is %q", got)
	}
}

// A file here whose bytes are not the group's, nor its start, is apart.
func TestAFileHereOfOtherBytesIsApart(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2")))
	a.cut(t)
	// What this machine has is cut before the shadow looks, as every turn
	// does; the other's first word is the older, and keeps the name.
	write(t, b.path(rel), talkLine("user", "other", "", "t9"))
	b.cut(t)
	if r := b.runShadow(t); r.Apart != 1 || len(r.ApartFiles) != 1 || r.Behind != 0 {
		t.Fatalf("%+v", r)
	}
}

// What was said and what was not is counted, piece by piece.
func TestWhatWasSaidIsCounted(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	appendTo(t, a.path(rel), talkLine("control", "", "", ""))
	a.cut(t)
	r := b.runShadow(t)
	if r.Said != 1 || r.Silent != 1 || r.Kinds["user"] != 1 {
		t.Fatalf("said %d, silent %d, kinds %v", r.Said, r.Silent, r.Kinds)
	}
}

// Two machines that cut the same content at other points, ending alike, make
// one content: nothing folded, nothing forked.
func TestTheSameContentCutAtOtherPointsEndsAsOne(t *testing.T) {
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
	appendTo(t, b.path(rel), l3)
	b.cut(t)
	r := b.runShadow(t)
	if len(r.Forks) != 0 || r.Folded != 0 || r.Incomplete != 0 || r.Alike != 1 {
		t.Fatalf("%+v", r)
	}
}

// A whole file that comes back to what it was is that again, not what it was
// between (69, minor).
func TestAWholeFileThatComesBackIsWhatItCameBackTo(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	write(t, a.path(project+"/"+conv+".jsonl"), talkLine("user", "u1", "", "t1"))
	p := a.path(project + "/" + conv + "/tool-results/toolu_1.txt")
	at := time.Now().Add(-time.Hour)
	for _, content := range []string{"first", "again", "first"} {
		write(t, p, []byte(content))
		at = at.Add(time.Minute)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		a.cut(t)
	}
	b.runShadow(t)
	if got := read(t, filepath.Join(b.home, "shadow", project, conv, "tool-results", "toolu_1.txt")); string(got) != "first" {
		t.Fatalf("got %q", got)
	}
}
