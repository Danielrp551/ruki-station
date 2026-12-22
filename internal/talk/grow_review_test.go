package talk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Found by the independent review of 15b1, and by the lab of x10 to x12.

// gut takes the bodies away from the piece files of rel in root, keeping
// their headers: they are listed and their headers read, but their bytes do
// not read.
func gut(t *testing.T, root, rel string) {
	t.Helper()
	ix, err := LoadIndex(root, filepath.Join(t.TempDir(), "ix.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ix.Pieces[rel] {
		gutOne(t, filepath.Join(root, filepath.FromSlash(p.Path)))
	}
}

func gutOne(t *testing.T, path string) {
	t.Helper()
	b := read(t, path)
	i := bytes.IndexByte(b[len(Magic):], '\n')
	write(t, path, append(b[:len(Magic)+i+1:len(Magic)+i+1], "not zstd"...))
}

// putPiece puts into root a piece of file, of machine, after the content
// before, holding content, with what was said in it as the cutter reads it.
func putPiece(t *testing.T, root, file, machine string, before, content []byte) {
	t.Helper()
	rd := Read(content)
	h := Header{File: file, Kind: Grow, Offset: int64(len(before)), Size: int64(len(content)), Own: sumOf(content),
		Sum: sumOf(slices.Concat(before, content)), Machine: machine, Time: 1, Said: rd.Said, First: rd.First}
	if len(before) > 0 {
		h.After = sumOf(before)
	}
	if err := (Cutter{Root: root}).put(h, content); err != nil {
		t.Fatal(err)
	}
}

// Every write ends at a line's end: a piece that ends in the middle of a line
// is written with the rest of its line, and a line another program writes
// between two writes never lands inside one of them. Nor is it followed by
// the next: the writing stops there, as one that met another (research 77,
// 10), and the line written between stays the last.
func TestALineIsNeverSplitByAnotherWriter(t *testing.T) {
	for _, between := range []bool{false, true} {
		t.Run(fmt.Sprint("another writes between: ", between), func(t *testing.T) {
			root := t.TempDir()
			a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
			rel := project + "/" + conv + ".jsonl"
			base := slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
			write(t, a.path(rel), base)
			a.cut(t)
			write(t, b.path(rel), base)
			age(t, b.path(rel))
			b.cut(t)
			l1, l2, l3 := stamped("user", "u2", "a1", at(2)), stamped("assistant", "a2", "u2", at(3)), stamped("user", "u3", "a2", at(4))
			half := len(l2) / 2
			putPiece(t, root, rel, machineA, base, slices.Concat(l1, l2[:half]))
			putPiece(t, root, rel, machineA, slices.Concat(base, l1, l2[:half]), slices.Concat(l2[half:], l3))
			s := b.placer()
			other := stamped("user", "c1", "a1", at(5))
			writes := 0
			s.testHook = func(step, path string) {
				if step == "appended" {
					writes++
					if between && writes == 1 {
						appendTo(t, path, other)
					}
				}
			}
			r, err := s.Run()
			if err != nil {
				t.Fatal(err)
			}
			if want := map[bool]int{false: 2, true: 1}[between]; writes != want {
				t.Fatalf("%d writes, not %d", writes, want)
			}
			got := read(t, b.path(rel))
			for _, line := range bytes.Split(bytes.TrimSuffix(got, []byte("\n")), []byte("\n")) {
				if !json.Valid(line) {
					t.Fatalf("a line glued or split: %q", line)
				}
			}
			if !between && (r.Added != 1 || !bytes.Equal(got, slices.Concat(base, l1, l2, l3))) {
				t.Fatalf("%+v %q", r, got)
			}
			if between && (r.Added != 0 || len(r.MetAnother) != 1 || !bytes.Equal(got, slices.Concat(base, l1, other))) {
				t.Fatalf("%+v %q", r, got)
			}
			if between && !inSight(got)["c1"] {
				t.Fatal("the line written between is out of sight")
			}
		})
	}
}

// What is free on the disk that cannot be told writes nothing: not an
// adding, not a side file, not a placing.
func TestFreeSpaceThatCannotBeReadWritesNothing(t *testing.T) {
	// Plenty said free, and an error: the error alone must refuse.
	refused := func(string) (uint64, error) { return 1 << 50, errors.New("refused") }
	t.Run("adding", func(t *testing.T) {
		_, b, rel, base := behind(t)
		s := b.placer()
		s.Free = refused
		r, err := s.Run()
		if err != nil || r.Added != 0 || r.NotAdded[whyNoFree] != 1 || len(r.Problems) == 0 {
			t.Fatalf("%+v %v", r, err)
		}
		if !bytes.Equal(read(t, b.path(rel)), base) {
			t.Fatal("written into")
		}
	})
	t.Run("a side file", func(t *testing.T) {
		now := time.Now()
		a, b := sided(t, now.Add(-time.Hour))
		b.runPlace(t)
		a.clock = now.Add(-5 * time.Minute)
		version(t, a, "version 2", now.Add(-30*time.Minute))
		s := b.placer()
		s.Free = refused
		r, err := s.Run()
		if err != nil || r.SidePut != 0 || r.NotAdded[whyNoFree] != 1 {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("placing", func(t *testing.T) {
		root := t.TempDir()
		a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
		rel := project + "/" + conv + ".jsonl"
		write(t, a.path(rel), stamped("user", "u1", "", at(0)))
		a.cut(t)
		s := b.placer()
		s.Free = refused
		r, err := s.Run()
		if err != nil || r.Placed != 0 || len(r.Problems) == 0 {
			t.Fatalf("%+v %v", r, err)
		}
		if _, err := os.Stat(b.path(rel)); err == nil {
			t.Fatal("placed")
		}
	})
}

// A piece the chain check cannot read fails it: never added on the word of
// a check that was not made (the review: it was passed over, and added).
func TestAPieceTheCheckCannotReadFails(t *testing.T) {
	a, b, rel, _ := behind(t)
	if r := b.runPlace(t); r.Added != 1 {
		t.Fatalf("%+v", r)
	}
	appendTo(t, b.path(rel), stamped("user", "ub", "a2", at(6)))
	age(t, b.path(rel))
	b.cut(t)
	// What a sent, which the check of b's piece reads, does not read now.
	ix, err := LoadIndex(a.root, filepath.Join(t.TempDir(), "ix.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ix.Pieces[rel] {
		if p.Machine == machineA && p.After != "" {
			gutOne(t, filepath.Join(a.root, filepath.FromSlash(p.Path)))
		}
	}
	mine := read(t, a.path(rel))
	age(t, a.path(rel))
	a.cut(t)
	r, err := a.placer().Run()
	if err != nil || r.Added != 0 || r.NotAdded[whyChainUntold] != 1 || !slices.ContainsFunc(r.Problems, func(p string) bool { return strings.Contains(p, "the chain check") }) {
		t.Fatalf("%+v %v", r, err)
	}
	if !bytes.Equal(read(t, a.path(rel)), mine) {
		t.Fatal("added")
	}
	if m := loadMemo(filepath.Join(a.home, "found.json")); len(m.Chains) != 0 {
		t.Fatalf("a check not made was kept: %+v", m.Chains)
	}
}

// What the cutter remembers that could not be kept leaves the notes of what
// was written, for the next turn; no more is written this turn, and nothing
// is counted added. The next cut sends none of it as this machine's (the
// review: a second batch wrote its notes over the first's).
func TestACutterStateNotKeptLeavesTheNotes(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	const n = batchFiles + 1
	rels := make([]string, n)
	for i := range n {
		rels[i] = fmt.Sprintf("%s/0f40c9db-1111-4222-8333-%012d.jsonl", project, i)
		base := slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
		write(t, a.path(rels[i]), base)
		write(t, b.path(rels[i]), base)
		age(t, b.path(rels[i]))
	}
	a.cut(t)
	b.cut(t)
	for i := range n {
		appendTo(t, a.path(rels[i]), stamped("user", "u2", "a1", at(2+i%50)))
	}
	a.cut(t)
	state := filepath.Join(b.home, "cut.json")
	s := b.placer()
	s.testHook = func(step, _ string) {
		if step == "save" {
			// The cutter's state cannot be replaced: a folder is where it was.
			if err := os.Rename(state, state+".kept"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(state, 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	r, err := s.Run()
	if err != nil || r.Added != 0 || r.NotAdded[whyUnkept] != 1 || len(r.Problems) == 0 {
		t.Fatalf("%+v %v", r, err)
	}
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(state+".kept", state); err != nil {
		t.Fatal(err)
	}
	waiting, err := loadNotes(filepath.Join(b.home, "writing.json"))
	if err != nil || len(waiting.Files) != batchFiles {
		t.Fatalf("%d notes, %v", len(waiting.Files), err)
	}
	if cr := b.cut(t); cr.Pieces != 0 || len(cr.Noted) != batchFiles {
		t.Fatalf("what was added was sent: %+v", cr)
	}
	if fr := b.forward(t); len(fr.Finished) != batchFiles {
		t.Fatalf("%+v", fr)
	}
	if cr := b.cut(t); cr.Pieces != 0 {
		t.Fatalf("what was added was sent: %+v", cr)
	}
	if r := b.runPlace(t); r.Added != 1 || r.Alike != n {
		t.Fatalf("%+v", r)
	}
}

// A file this machine's cutter knows, grown by bytes the group has already
// (what this program added, its state lost), is taken as cut: nothing of it
// is sent again, and only what somebody added after it is cut.
func TestWhatTheGroupHasIsNotCutAgain(t *testing.T) {
	for _, more := range []bool{false, true} {
		t.Run(fmt.Sprint("somebody added after: ", more), func(t *testing.T) {
			a, b, rel, base := behind(t)
			came := read(t, a.path(rel))[len(base):]
			late := stamped("user", "c1", "a2", at(9))
			appendTo(t, b.path(rel), came)
			if more {
				appendTo(t, b.path(rel), late)
			}
			cr := b.cut(t)
			if !more && cr.Pieces != 0 {
				t.Fatalf("%+v", cr)
			}
			if more && (cr.Pieces != 1 || cr.Bytes != int64(len(late))) {
				t.Fatalf("%+v", cr)
			}
		})
	}
}

// Two machines that cut the same bytes: a piece whose content another machine
// cut too is that machine's words, whichever way the chain goes through them
// (the review: with the machine ids one way, a word naming the old end
// passed).
func TestAPieceBothMachinesCutIsTheOthersWords(t *testing.T) {
	low, high := "11111111111111111111111111111111", "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	for _, ids := range [][2]string{{low, high}, {high, low}} {
		t.Run(ids[0][:1], func(t *testing.T) {
			// y said base and came; x cut came too, then said m naming the
			// old end, as a Claude Code that had read base alone.
			x, y := ids[0], ids[1]
			root := t.TempDir()
			rel := project + "/" + conv + ".jsonl"
			base := slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
			came := slices.Concat(stamped("user", "u2", "a1", at(2)), stamped("assistant", "a2", "u2", at(3)))
			putPiece(t, root, rel, y, nil, base)
			putPiece(t, root, rel, y, base, came)
			putPiece(t, root, rel, x, base, came)
			putPiece(t, root, rel, x, slices.Concat(base, came), stamped("user", "m1", "a1", at(4)))
			c := newMachine(t, "cccccccccccccccccccccccccccccccc", root)
			if r := c.runShadow(t); len(r.ChainFails) != 1 {
				t.Fatalf("%+v", r)
			}
		})
	}
}

// A version changed on two machines is said once, and counted each turn; a
// version newer by both counts, and newer than it, is put in place, its time
// never later than now.
func TestTwoMachinesIsSaidOnceAndANewerVersionPasses(t *testing.T) {
	now := time.Now()
	a, b := sided(t, now.Add(-time.Hour))
	b.runPlace(t)
	// This machine writes its own; the other's comes after it, written
	// earlier by a clock behind: the counts disagree.
	b.clock = now.Add(-2 * time.Minute)
	version(t, b, "version 2, this one's", now.Add(-20*time.Minute))
	a.clock = now.Add(-5 * time.Minute)
	version(t, a, "version 2, the other's", now.Add(-30*time.Minute))
	if r := b.runPlace(t); len(r.TwoMachines) != 1 || r.TwoMachinesNow != 1 || r.SidePut != 0 {
		t.Fatalf("%+v", r)
	}
	if r := b.runPlace(t); len(r.TwoMachines) != 0 || r.TwoMachinesNow != 1 || r.SideAlike+r.SideOther != 1 || r.Alike != 1 {
		t.Fatalf("said again: %+v", r)
	}
	// The other machine writes again, after both and later by both clocks,
	// its writer's time later than now.
	a.clock = now.Add(-time.Minute)
	version(t, a, "version 3", now.Add(time.Hour))
	if r := b.runPlace(t); r.SidePut != 1 {
		t.Fatalf("%+v", r)
	}
	if got := read(t, b.path(sideRel)); string(got) != "version 3" {
		t.Fatalf("%q", got)
	}
	if info, err := os.Stat(b.path(sideRel)); err != nil || info.ModTime().After(time.Now()) {
		t.Fatalf("its time is later than now: %v %v", info.ModTime(), err)
	}
}

// A found.json that does not read held what was open lately: what is open is
// in doubt, this turn and for two minutes, and it is said.
func TestWhatWasFoundThatDoesNotReadIsADoubt(t *testing.T) {
	_, b, rel, base := behind(t)
	write(t, filepath.Join(b.home, "found.json"), []byte("{not json"))
	for i := range 3 {
		r, err := b.placer().Run()
		if err != nil || r.Added != 0 || r.NotAdded[whyDoubt] != 1 || r.Doubt == "" || (i == 0) != (len(r.Problems) > 0) {
			t.Fatalf("turn %d: %+v %v", i, r, err)
		}
	}
	if !bytes.Equal(read(t, b.path(rel)), base) {
		t.Fatal("written into")
	}
}

// Somebody adding as what came was added leaves the file counted as written
// into, not behind.
func TestAFileWrittenIntoByAnotherIsNotSaidBehind(t *testing.T) {
	_, b, rel, _ := behind(t)
	s := b.placer()
	s.testHook = func(step, path string) {
		if step == "checked" {
			appendTo(t, path, stamped("user", "c1", "a1", at(8)))
		}
	}
	r, err := s.Run()
	if err != nil || r.Behind != 0 || len(r.BehindFiles) != 0 || len(r.Unsettled) != 1 || !strings.HasPrefix(r.Unsettled[0], rel) {
		t.Fatalf("%+v %v", r, err)
	}
}

// What was found is kept: with the pieces' bytes gone, a turn reads none of
// them, and says the same (the review: the tests passed with the lookups
// taken out).
func TestWhatWasFoundIsNotReadAgain(t *testing.T) {
	t.Run("the chain check and the bytes to add", func(t *testing.T) {
		a, b, rel, _ := behind(t)
		missed(t, a, b, rel, stamped("user", "m1", "a2", at(9)))
		first, err := b.placer().Run()
		if err != nil || len(first.ChainFails) != 1 || len(first.Problems) != 0 {
			t.Fatalf("%+v %v", first, err)
		}
		gut(t, b.root, rel)
		again, err := b.placer().Run()
		if err != nil || len(again.ChainFails) != 1 || again.NotAdded[whyChain] != 1 || len(again.Problems) != 0 {
			t.Fatalf("read again: %+v %v", again, err)
		}
	})
	t.Run("a fold", func(t *testing.T) {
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
		gut(t, root, rel)
		if r := b.runShadow(t); r.Folded != 1 || len(r.Problems) != 0 {
			t.Fatalf("read again: %+v", r)
		}
	})
}

// What is free is asked of a folder that is there, as the system's reader
// needs: the shadow's folder, the first time, is made first.
func TestFreeSpaceIsAskedOfAFolderThatIsThere(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	write(t, a.path(project+"/"+conv+".jsonl"), stamped("user", "u1", "", at(0)))
	a.cut(t)
	s := b.placer()
	s.Free = func(p string) (uint64, error) {
		if _, err := os.Stat(p); err != nil {
			return 0, err
		}
		return 1 << 50, nil
	}
	r, err := s.Run()
	if err != nil || r.Placed != 1 || len(r.Problems) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
}

// Found by the second review of 15b1.

// A line longer than a piece, cut in two, is read by no piece: where it may
// be the end of what came, a word naming the line before it is not let
// through.
func TestALineLongerThanAPieceAtTheEndIsNotTold(t *testing.T) {
	root := t.TempDir()
	b := newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
	big := stamped("user", "L", "a1", at(2))
	half := len(big) / 2
	putPiece(t, root, rel, machineB, nil, base)
	putPiece(t, root, rel, machineB, base, big[:half])
	putPiece(t, root, rel, machineB, slices.Concat(base, big[:half]), big[half:])
	// a's Claude Code had read base alone: m1 names a1, and L is out of sight.
	m1 := stamped("user", "m1", "a1", at(3))
	putPiece(t, root, rel, machineA, slices.Concat(base, big), m1)
	write(t, b.path(rel), slices.Concat(base, big))
	age(t, b.path(rel))
	b.cut(t)
	r := b.runPlace(t)
	if r.Added != 0 || len(r.ChainFails) != 1 || !strings.Contains(r.ChainFails[0], "longer than a piece") {
		t.Fatalf("%+v", r)
	}
	if got := read(t, b.path(rel)); !bytes.Equal(got, slices.Concat(base, big)) {
		t.Fatalf("written: %q", got)
	}
}

// A piece whose first line is longer than it names what cannot be told.
func TestAFirstLineLongerThanAPieceIsNotTold(t *testing.T) {
	root := t.TempDir()
	b := newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
	big := stamped("user", "G", "a1", at(2))
	half := len(big) / 2
	putPiece(t, root, rel, machineB, nil, base)
	putPiece(t, root, rel, machineA, base, big[:half])
	putPiece(t, root, rel, machineA, slices.Concat(base, big[:half]), big[half:])
	write(t, b.path(rel), base)
	age(t, b.path(rel))
	b.cut(t)
	r := b.runPlace(t)
	if r.Added != 0 || len(r.ChainFails) != 1 || !strings.Contains(r.ChainFails[0], "longer than a piece") {
		t.Fatalf("%+v", r)
	}
}

// A field of another type than the one read hides no line of the chain.
func TestAFieldOfAnotherTypeHidesNoLine(t *testing.T) {
	r := readLinks([]byte(`{"type":"user","uuid":"u2","parentUuid":"a1","summary":{"not":"a string"}}`+"\n"), false)
	if !r.HasNode || r.Named != "a1" || r.Last != "u2" || r.Split {
		t.Fatalf("%+v", r)
	}
}

// What was found that does not read is said by the turn that reads it first.
func TestWhatWasFoundThatDoesNotReadIsSaidByForward(t *testing.T) {
	_, b, _, _ := behind(t)
	cutAt(t, b.placer(), "written")
	write(t, filepath.Join(b.home, "found.json"), []byte("{not json"))
	fr, err := b.placer().Forward()
	if err != nil || !slices.ContainsFunc(fr.Problems, func(p string) bool { return strings.Contains(p, "found.json") }) {
		t.Fatalf("%+v %v", fr, err)
	}
}

// A file written as what the cutter remembers was not kept is looked at again
// all the same: one opened as it was written is said.
func TestOneWrittenAsTheStateWasNotKeptIsLookedAtAgain(t *testing.T) {
	_, b, _, _ := behind(t)
	state := filepath.Join(b.home, "cut.json")
	s := b.placer()
	opened := false
	s.Open = func() (map[string]bool, error) {
		if opened {
			return map[string]bool{strings.ToUpper(conv): true}, nil
		}
		return map[string]bool{}, nil
	}
	s.testHook = func(step, _ string) {
		switch step {
		case "written":
			opened = true
		case "save":
			if err := os.Rename(state, state+".kept"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(state, 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	r, err := s.Run()
	if err != nil || r.Added != 0 || len(r.MayHaveBeenOpened) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
}

// A side file changed on two machines is remembered as said for as long as
// the bucket keeps the other version, whether a turn reached it or not.
func TestTwoMachinesIsRememberedWhileTheBucketKeepsTheOther(t *testing.T) {
	path := filepath.Join(t.TempDir(), "found.json")
	now := time.Unix(1_800_000_000, 0)
	m := loadMemo(path)
	m.Sides["s new other"] = now.Add(-24 * time.Hour).Unix()
	m.Sides["s old other"] = now.Add(-sidesKept - time.Hour).Unix()
	m.changed = true
	if err := m.keep(path, true, now); err != nil {
		t.Fatal(err)
	}
	if got := loadMemo(path); got.Sides["s new other"] == 0 || got.Sides["s old other"] != 0 {
		t.Fatalf("%v", got.Sides)
	}
}

// A file placed is never dated after now: a clock ahead would keep it written
// in the last minute here.
func TestAPlacedFileIsNeverDatedAfterNow(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	ahead := time.Now().Add(time.Hour)
	write(t, a.path(rel), slices.Concat(stamped("user", "u1", "", ahead.Add(-time.Minute)), stamped("assistant", "a1", "u1", ahead)))
	a.cut(t)
	if r := b.runPlace(t); r.Placed != 1 {
		t.Fatalf("%+v", r)
	}
	if info, err := os.Stat(b.path(rel)); err != nil || info.ModTime().After(time.Now()) {
		t.Fatalf("its time: %v %v", info.ModTime(), err)
	}
}

// Notes of a writing that do not read cut nothing: which files this program
// wrote into cannot be told.
func TestNotesThatDoNotReadCutNothing(t *testing.T) {
	a := newMachine(t, machineA, t.TempDir())
	write(t, a.path(project+"/"+conv+".jsonl"), stamped("user", "u1", "", at(0)))
	write(t, filepath.Join(a.home, "writing.json"), []byte("{not json"))
	if r, err := a.cutter().Cut(context.Background()); err == nil || r.Pieces != 0 {
		t.Fatalf("%+v %v", r, err)
	}
}

// A version newer than this machine's own by both counts, but not newer than
// one changed on two machines, is not put in place: this machine's stays.
func TestAVersionNotNewerThanOneChangedOnTwoMachinesIsNotPut(t *testing.T) {
	now := time.Now()
	a, b := sided(t, now.Add(-time.Hour))
	b.runPlace(t)
	b.clock = now.Add(-2 * time.Minute)
	version(t, b, "version 2, this one's", now.Add(-20*time.Minute))
	a.clock = now.Add(-5 * time.Minute)
	version(t, a, "version 2, the other's", now.Add(-30*time.Minute))
	// Cut on the other machine before its version 2 by its clock, though
	// written later than both.
	a.clock = now.Add(-6 * time.Minute)
	version(t, a, "version 3", now.Add(-10*time.Minute))
	if r := b.runPlace(t); r.SidePut != 0 || len(r.TwoMachines) != 1 {
		t.Fatalf("%+v", r)
	}
	if got := read(t, b.path(sideRel)); string(got) != "version 2, this one's" {
		t.Fatalf("%q", got)
	}
}
