package talk

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// What the cutter remembers is written only when it changed (research 73, the
// quiet fixes: 3.5 MB each turn, with nothing cut).
func TestTheCuttersStateIsWrittenOnlyWhenItChanged(t *testing.T) {
	a := newMachine(t, machineA, t.TempDir())
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), stamped("user", "u1", "", at(0)))
	a.cut(t)
	state := filepath.Join(a.home, "cut.json")
	then := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(state, then, then); err != nil {
		t.Fatal(err)
	}
	a.cut(t)
	if info, err := os.Stat(state); err != nil || !info.ModTime().Equal(then) {
		t.Fatalf("written with nothing changed: %v %v", info.ModTime(), err)
	}
	appendTo(t, a.path(rel), stamped("assistant", "a1", "u1", at(1)))
	a.cut(t)
	if info, err := os.Stat(state); err != nil || info.ModTime().Equal(then) {
		t.Fatalf("not written when it changed: %v", err)
	}
}

// The cutter says which projects it did not carry.
func TestTheCutterSaysTheProjectsItSkipped(t *testing.T) {
	a := newMachine(t, machineA, t.TempDir())
	temp := "C--Users-x-AppData-Local-Temp-y"
	write(t, a.path(temp+"/"+conv+".jsonl"), stamped("user", "u1", "", at(0)))
	write(t, a.path(project+"/"+conv+".jsonl"), stamped("user", "u1", "", at(0)))
	c := a.cutter()
	c.Skip = TempSkip()
	r, err := c.Cut(t.Context())
	if err != nil || r.Files != 1 || !slices.Equal(r.Skipped, []string{temp}) {
		t.Fatalf("%+v %v", r, err)
	}
}

// The files of temporary folders' projects in the root are counted apart:
// this machine's own, and those another machine sent.
func TestTemporaryFoldersFilesAreCountedByWhose(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	write(t, a.path("C--Users-x-AppData-Local-Temp-y/"+conv+".jsonl"), stamped("user", "u1", "", at(0)))
	a.cut(t)
	if r := a.runShadow(t); r.TemporaryOwn != 1 || r.TemporaryOther != 0 {
		t.Fatalf("this machine's: %+v", r)
	}
	if r := b.runShadow(t); r.TemporaryOwn != 0 || r.TemporaryOther != 1 {
		t.Fatalf("another's: %+v", r)
	}
}

// Whether a content is held whole at the start of another is weighed once,
// and kept by both digests.
func TestAFoldIsWeighedOnce(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), base)
	a.cut(t)
	appendTo(t, a.path(rel), slices.Concat(talkLine("user", "u2", "a1", "t3"), talkLine("assistant", "a2", "u2", "t4")))
	a.cut(t)
	write(t, b.path(rel), slices.Concat(base, talkLine("user", "u2", "a1", "t3")))
	b.cut(t)
	if r := b.runShadow(t); r.Folded != 1 {
		t.Fatalf("%+v", r)
	}
	m := loadMemo(filepath.Join(b.home, "found.json"))
	if len(m.Folds) != 1 {
		t.Fatalf("%+v", m.Folds)
	}
	if r := b.runShadow(t); r.Folded != 1 {
		t.Fatalf("again: %+v", r)
	}
}

// When a piece was first found here is kept by this machine's clock; what was
// found with nothing kept before is not known.
func TestWhenAPieceWasFirstFoundIsKept(t *testing.T) {
	root := t.TempDir()
	a := newMachine(t, machineA, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), stamped("user", "u1", "", at(0)))
	a.cut(t)
	cache := filepath.Join(t.TempDir(), "ix.json")
	ix, err := LoadIndex(root, cache)
	if err != nil || len(ix.Pieces[rel]) != 1 || ix.Pieces[rel][0].Seen != 0 {
		t.Fatalf("found with nothing kept: %+v %v", ix.Pieces[rel], err)
	}
	appendTo(t, a.path(rel), stamped("assistant", "a1", "u1", at(1)))
	a.cut(t)
	ix, err = LoadIndex(root, cache)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ix.Pieces[rel] {
		if (p.After == "") != (p.Seen == 0) || p.Seen > time.Now().Unix() {
			t.Fatalf("%+v", p)
		}
	}
}
