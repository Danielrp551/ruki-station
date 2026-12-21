package talk

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Cut at other points on two machines, the file here is behind by its bytes,
// but no way of pieces leads from it to the group's end: not added (73,
// condition 2).
func TestBehindWithNoWayOfPiecesIsNotAdded(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
	line1, line2 := stamped("user", "u2", "a1", at(2)), stamped("assistant", "a2", "u2", at(3))
	write(t, a.path(rel), base)
	a.cut(t)
	appendTo(t, a.path(rel), slices.Concat(line1, line2))
	a.cut(t)
	write(t, b.path(rel), slices.Concat(base, line1))
	age(t, b.path(rel))
	b.cut(t)
	before := read(t, b.path(rel))
	r := b.runPlace(t)
	if r.Behind != 1 || r.Added != 0 || r.NotAdded[whyNoWay] != 1 {
		t.Fatalf("%+v", r)
	}
	if !bytes.Equal(read(t, b.path(rel)), before) {
		t.Fatal("written into")
	}
}

// The group's digests are another machine's data: a piece that says it ends
// at a content its bytes do not make is never written, checked before the
// file is opened (74, 8).
func TestADigestThatDoesNotFollowIsNotAdded(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
	write(t, a.path(rel), base)
	a.cut(t)
	write(t, b.path(rel), base)
	age(t, b.path(rel))
	b.cut(t)
	content := talkLine("control", "", "", "")
	h := Header{File: rel, Kind: Grow, After: sumOf(base), Offset: int64(len(base)), Size: int64(len(content)), Own: sumOf(content),
		Sum: sumOf([]byte("lies")), Machine: machineA, Time: 2}
	write(t, filepath.Join(root, filepath.FromSlash(h.Name())), forged(t, h, content))
	r := b.runPlace(t)
	if r.Added != 0 || r.NotAdded[whyNotGroups] != 1 {
		t.Fatalf("%+v", r)
	}
	if !bytes.Equal(read(t, b.path(rel)), base) {
		t.Fatal("written into")
	}
}

// Every field that names a line before is read: a message's parent, a
// compaction's logical parent; the last prompt's leaf before the first
// message; a file history names the line after it, and a conversation's side
// lines are of another chain.
func TestTheChainReadsEveryFieldThatNamesAParent(t *testing.T) {
	for name, c := range map[string]struct {
		lines  string
		side   bool
		node   bool
		named  string
		leaves []string
	}{
		"a message": {`{"type":"user","uuid":"u2","parentUuid":"u1"}`, false, true, "u1", nil},
		"a compaction": {`{"type":"system","subtype":"compact_boundary","uuid":"s1","parentUuid":null,"logicalParentUuid":"a9"}` + "\n" +
			`{"type":"user","uuid":"u3","parentUuid":"s1"}`, false, true, "a9", nil},
		"the last prompt alone": {`{"type":"mode","mode":"normal"}` + "\n" + `{"type":"last-prompt","lastPrompt":"x","leafUuid":"a7"}`, false, false, "", []string{"a7"}},
		"the last prompt before and after a message": {`{"type":"last-prompt","leafUuid":"a6"}` + "\n" + `{"type":"user","uuid":"u7","parentUuid":"a6"}` + "\n" +
			`{"type":"last-prompt","leafUuid":"x1"}`, false, true, "a6", []string{"a6"}},
		"a file history first": {`{"type":"file-history-snapshot","messageId":"u5"}` + "\n" +
			`{"type":"user","uuid":"u5","parentUuid":"a4"}`, false, true, "a4", nil},
		"a side line in a conversation": {`{"type":"user","uuid":"s1","parentUuid":"x0","isSidechain":true}` + "\n" +
			`{"type":"assistant","uuid":"a5","parentUuid":"u4"}`, false, true, "u4", nil},
		"a subagent's own lines": {`{"type":"user","uuid":"s2","parentUuid":"s1","isSidechain":true}`, true, true, "s1", nil},
		"a chain begun anew":     {`{"type":"user","uuid":"u1","parentUuid":null}`, false, true, "", nil},
	} {
		r := readLinks([]byte(c.lines+"\n"), c.side)
		if r.HasNode != c.node || r.Named != c.named || !slices.Equal(r.Leaves, c.leaves) {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if r := readLinks([]byte(`{"type":"mode"}`+"\n"+`{"type":"custom-title","customTitle":"A name"}`+"\n"), false); r.HasNode || len(r.Leaves) != 0 || r.Title != "A name" {
		t.Errorf("lines of a name alone: %+v", r)
	}
}

// A piece of a machine after its own piece is checked too where what it
// follows has another machine's end in it (73): control lines that name
// nothing, then a message that names an older end.
func TestAPieceAfterItsOwnMachinesIsCheckedAfterAnothersEnd(t *testing.T) {
	a, b, rel, _ := behind(t)
	if r := b.runPlace(t); r.Added != 1 {
		t.Fatalf("%+v", r)
	}
	appendTo(t, b.path(rel), talkLine("control", "", "", ""))
	b.cut(t)
	appendTo(t, b.path(rel), stamped("user", "m1", "a1", at(9)))
	b.cut(t)
	r := a.runShadow(t)
	if len(r.ChainFails) != 1 || !strings.Contains(r.ChainFails[0], "a piece of bbbbbbbb") {
		t.Fatalf("checks %d, fails %v", r.ChainChecks, r.ChainFails)
	}
}

// A piece that fails the chain check is not placed either, on a machine that
// has none of the conversation: added on no machine (73).
func TestAFileWithAPieceThatFailsIsNotPlaced(t *testing.T) {
	a, b, rel, _ := behind(t)
	missed(t, a, b, rel, stamped("user", "m1", "a1", at(9)))
	c := newMachine(t, "cccccccccccccccccccccccccccccccc", a.root)
	r := c.runPlace(t)
	if r.Placed != 0 || r.NotPlaced[whyChain] != 1 {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(c.path(rel)); err == nil {
		t.Fatal("placed")
	}
}
