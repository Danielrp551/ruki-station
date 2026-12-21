package talk

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

// forged returns a piece file of header h over content, as another machine
// might send it: nothing checked.
func forged(t *testing.T, h Header, content []byte) []byte {
	t.Helper()
	head, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	b.WriteString(Magic)
	b.Write(head)
	b.WriteByte('\n')
	w, _ := zstd.NewWriter(&b)
	_, _ = w.Write(content)
	_ = w.Close()
	return b.Bytes()
}

func sumOf(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestAForgedPieceIsRefused(t *testing.T) {
	content := []byte("a line\n")
	good := Header{File: project + "/" + conv + ".jsonl", Kind: Grow, Size: int64(len(content)), Own: sumOf(content), Sum: sumOf(content), Machine: machineA, Time: 1}
	if _, _, err := Decode(bytes.NewReader(forged(t, good, content))); err != nil {
		t.Fatalf("a good piece: %v", err)
	}
	lies := good
	lies.Own = sumOf([]byte("other\n"))
	if _, _, err := Decode(bytes.NewReader(forged(t, lies, content))); err == nil {
		t.Error("a piece whose bytes are not its own was read")
	}
	for name, h := range map[string]Header{
		"follows nothing, not at the start": func() Header { h := good; h.Offset = 7; return h }(),
		"follows something, at the start":   func() Header { h := good; h.After = good.Sum; return h }(),
		"of no machine":                     func() Header { h := good; h.Machine = "x"; return h }(),
		"too large":                         func() Header { h := good; h.Size = MaxPiece + 1; return h }(),
		"a whole file with no time":         func() Header { h := good; h.Kind = Whole; return h }(),
		"of an unknown kind":                func() Header { h := good; h.Kind = "other"; return h }(),
		"out of its folder":                 func() Header { h := good; h.File = "../" + conv + ".jsonl"; return h }(),
	} {
		if _, err := ReadHeader(bytes.NewReader(forged(t, h, content))); err == nil {
			t.Errorf("a header %s was read", name)
		}
	}
	// A field it does not know is not taken.
	raw := bytes.Replace(forged(t, good, content), []byte(`"file":`), []byte(`"extra":1,"file":`), 1)
	if _, err := ReadHeader(bytes.NewReader(raw)); err == nil {
		t.Error("a header with an unknown field was read")
	}
}

// A file that is another one now (renamed over it) is read whole: kept bytes
// and the same end are not enough when its middle changed.
func TestAFileRenamedOverItIsReadWhole(t *testing.T) {
	root := t.TempDir()
	a := newMachine(t, machineA, root)
	rel := project + "/" + conv + ".jsonl"
	first := slices.Concat(talkLine("user", "u1", "", "t1"), bytes.Repeat(talkLine("assistant", "a1", "u1", "t2"), 3000))
	write(t, a.path(rel), first)
	a.cut(t)
	// The same length, the same last 64 KB, one byte other near the start,
	// by a rename: as migrate rewrites a path.
	next := slices.Clone(first)
	next[20] ^= 1
	next = append(next, talkLine("user", "u2", "a1", "t3")...)
	tmp := a.path(rel) + ".new"
	write(t, tmp, next)
	if err := os.Rename(tmp, a.path(rel)); err != nil {
		t.Fatal(err)
	}
	if r := a.cut(t); len(r.Anew) != 1 {
		t.Fatalf("a middle rewritten under a rename was not told: %+v", r)
	}
	// The same bytes, and more, under a rename: it only grew.
	same := slices.Concat(next, talkLine("assistant", "a2", "u2", "t4"))
	write(t, tmp, same)
	if err := os.Rename(tmp, a.path(rel)); err != nil {
		t.Fatal(err)
	}
	if r := a.cut(t); len(r.Anew) != 0 || r.Pieces != 1 {
		t.Fatalf("the same bytes under a rename were taken for others: %+v", r)
	}
}

// Its middle changed in place, its end and identity kept: told within a day.
func TestAMiddleChangedInPlaceIsToldWithinADay(t *testing.T) {
	root := t.TempDir()
	a := newMachine(t, machineA, root)
	rel := project + "/" + conv + ".jsonl"
	first := slices.Concat(talkLine("user", "u1", "", "t1"), bytes.Repeat(talkLine("assistant", "a1", "u1", "t2"), 3000))
	write(t, a.path(rel), first)
	a.cut(t)
	f, err := os.OpenFile(a.path(rel), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{'X'}, 20); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	appendTo(t, a.path(rel), talkLine("user", "u2", "a1", "t3"))
	if r := a.cut(t); len(r.Anew) != 0 {
		t.Fatalf("read whole before a day: %+v", r)
	}
	a.clock = a.clock.Add(25 * time.Hour)
	appendTo(t, a.path(rel), talkLine("user", "u3", "u2", "t4"))
	if r := a.cut(t); len(r.Anew) != 1 {
		t.Fatalf("a middle changed was not told after a day: %+v", r)
	}
}

// A whole file written again to the same length, with another time, is cut
// again.
func TestAWholeFileOfTheSameLengthWrittenAgainIsCutAgain(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	write(t, a.path(project+"/"+conv+".jsonl"), talkLine("user", "u1", "", "t1"))
	p := a.path(project + "/" + conv + "/tool-results/toolu_1.txt")
	write(t, p, []byte("first"))
	a.cut(t)
	write(t, p, []byte("again"))
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	if r := a.cut(t); r.Pieces != 1 {
		t.Fatalf("%+v", r)
	}
	b.runShadow(t)
	if got := read(t, filepath.Join(b.home, "shadow", project, conv, "tool-results", "toolu_1.txt")); string(got) != "again" {
		t.Fatalf("got %q", got)
	}
}

// A piece whose place is not where what it follows ends leaves its content
// waiting, as one missing does.
func TestAPieceOutOfPlaceLeavesItsContentWaiting(t *testing.T) {
	first := []byte("one\n")
	second := []byte("two\n")
	h1 := Header{File: project + "/" + conv + ".jsonl", Kind: Grow, Size: 4, Own: sumOf(first), Sum: sumOf(first), Machine: machineA}
	whole := sumOf(slices.Concat(first, second))
	h2 := Header{File: h1.File, Kind: Grow, After: h1.Sum, Offset: 9, Size: 4, Own: sumOf(second), Sum: whole, Machine: machineA}
	heads, incomplete := TreeOf(h1.File, []Piece{{Header: h1}, {Header: h2}}).Heads()
	if len(heads) != 0 || incomplete != 1 {
		t.Fatalf("heads %d, incomplete %d", len(heads), incomplete)
	}
	h2.Offset = 4
	if heads, _ := TreeOf(h1.File, []Piece{{Header: h1}, {Header: h2}}).Heads(); len(heads) != 1 || heads[0].Size() != 8 {
		t.Fatalf("in place: %v", heads)
	}
}

func TestNothingIsPutTogetherThatWouldFillTheDisk(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	sh := b.shadow()
	sh.Free = func(string) (uint64, error) { return 1 << 30, nil }
	sh.Floor = 1 << 30
	r, err := sh.Run()
	if err != nil {
		t.Fatal(err)
	}
	if len(r.NoRoom) != 1 || r.Written != 0 {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(filepath.Join(b.home, "shadow", filepath.FromSlash(rel))); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("it was written")
	}
	sh.Free = func(string) (uint64, error) { return 1<<30 + 1<<20, nil }
	if r, _ := sh.Run(); r.Written != 1 {
		t.Fatalf("with room: %+v", r)
	}
}

// What the shadow holds that is not where it was left is made again whole.
func TestAShadowFileThatChangedIsMadeAgain(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	b.runShadow(t)
	shadowFile := filepath.Join(b.home, "shadow", filepath.FromSlash(rel))
	appendTo(t, shadowFile, bytes.Repeat([]byte("something else\n"), 100))
	appendTo(t, a.path(rel), talkLine("assistant", "a1", "u1", "t2"))
	a.cut(t)
	b.runShadow(t)
	if got := read(t, shadowFile); !bytes.Equal(got, read(t, a.path(rel))) {
		t.Fatalf("the shadow holds %q", got)
	}
}

// Pieces of this machine that do not end where its file was cut are told; and
// one machine's pieces after one another are no chain to check.
func TestThisMachinesOwnPiecesAreCheckedAgainstItsCut(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	appendTo(t, a.path(rel), talkLine("assistant", "a1", "u1", "t2"))
	a.cut(t)
	if r := b.runShadow(t); r.ChainChecks != 0 {
		t.Fatalf("one machine's pieces were checked as a chain: %d", r.ChainChecks)
	}
	ix, _ := LoadIndex(root, filepath.Join(t.TempDir(), "ix.json"))
	for _, p := range ix.Pieces[rel] {
		if p.After != "" {
			if err := os.Remove(filepath.Join(root, filepath.FromSlash(p.Path))); err != nil {
				t.Fatal(err)
			}
		}
	}
	if r := a.runShadow(t); r.OwnOff != 1 || r.OwnAlike != 0 {
		t.Fatalf("%+v", r)
	}
}
