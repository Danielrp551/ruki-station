package merge

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"
)

// bom is the UTF-8 byte order mark, which Go source cannot hold as a literal.
const bom = "\xEF\xBB\xBF"

func mustMerge(t *testing.T, base, ours, theirs string) Result {
	t.Helper()
	r, err := Merge([]byte(base), []byte(ours), []byte(theirs), Labels{})
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	return r
}

// The cases every three-way merge of memory files must get right: edits that
// meet, edits that do not, and the shapes of real files (line endings, final
// newlines, frontmatter fences, blank lines).
func TestMergeCases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, base, ours, theirs string
		want                     string // when clean
		conflicts                int
	}{
		{"edits apart", "a\nb\nc\nd\ne\n", "A\nb\nc\nd\ne\n", "a\nb\nc\nd\nE\n", "A\nb\nc\nd\nE\n", 0},
		{"one side only", "a\nb\n", "a\nb\nc\n", "a\nb\n", "a\nb\nc\n", 0},
		{"the same change on both sides", "a\nb\nc\n", "a\nB\nc\n", "a\nB\nc\n", "a\nB\nc\n", 0},
		{"the same append on both sides", "a\n", "a\nb\n", "a\nb\n", "a\nb\n", 0},
		{"different appends at the end", "a\n", "a\nb\n", "a\nc\n", "", 1},
		{"different inserts at one point", "a\nz\n", "a\nb\nz\n", "a\nc\nz\n", "", 1},
		{"edits on adjacent lines", "a\nb\n", "A\nb\n", "a\nB\n", "", 1},
		{"delete against modify", "a\nb\nc\n", "a\nc\n", "a\nB\nc\n", "", 1},
		{"delete on one side", "a\nb\nc\n", "a\nc\n", "a\nb\nc\n", "a\nc\n", 0},
		{"CRLF kept", "a\r\nb\r\nc\r\nd\r\n", "A\r\nb\r\nc\r\nd\r\n", "a\r\nb\r\nc\r\nD\r\n", "A\r\nb\r\nc\r\nD\r\n", 0},
		{"mixed endings kept", "a\nb\r\nc\nd\r\n", "a\nb\r\nc\nD\r\n", "A\nb\r\nc\nd\r\n", "A\nb\r\nc\nD\r\n", 0},
		{"every ending changed on one side", "a\nb\n", "a\r\nb\r\n", "a\nb\n", "a\r\nb\r\n", 0},
		{"every ending changed against an edit", "a\nb\n", "a\r\nb\r\n", "a\nB\n", "", 1},
		{"no final newline in base", "a\nb", "a\nb\nc\n", "a\nb", "a\nb\nc\n", 0},
		{"no final newline anywhere", "a\nb", "A\nb", "a\nb", "A\nb", 0},
		{"empty base, one side adds", "", "a\n", "", "a\n", 0},
		{"empty base, both add", "", "a\n", "b\n", "", 1},
		{"one side empties the file", "a\nb\n", "", "a\nb\n", "", 0},
		{"a BOM on one side", "a\nb\n", bom + "a\nb\n", "a\nb\n", bom + "a\nb\n", 0},
		{"frontmatter fences and blank lines", "---\nname: x\n---\n\nbody\n\nmore\n", "---\nname: x\n---\n\nbody\n\nmore\n\nnew\n", "---\nname: y\n---\n\nbody\n\nmore\n", "---\nname: y\n---\n\nbody\n\nmore\n\nnew\n", 0},
		{"markers already in the text", "<<<<<<< a\nx\n", "<<<<<<< a\nx\ny\n", "<<<<<<< a\nx\n", "<<<<<<< a\nx\ny\n", 0},
	}
	for _, tc := range cases {
		r := mustMerge(t, tc.base, tc.ours, tc.theirs)
		if r.Conflicts != tc.conflicts {
			t.Errorf("%s: %d conflicts, want %d; got %q", tc.name, r.Conflicts, tc.conflicts, r.Content)
			continue
		}
		if tc.conflicts == 0 && string(r.Content) != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, r.Content, tc.want)
		}
	}
}

// Cases the git oracle found, where one alignment of repeated lines made the
// edits miss each other and git's made them meet. A merge that depends on such
// a choice is a conflict.
func TestAmbiguousAlignmentsAreConflicts(t *testing.T) {
	t.Parallel()
	for _, tc := range [][3]string{
		// A deletion on one side, a blank line doubled on the other.
		{"---\n---\nb\n\na\nb\n", "a\n---\n---\n\na\nb\n", "---\n---\n\n\na\nB"},
		// An "a" inserted next to an "a", which slides across the line that
		// seemed to separate it from the other side's edit.
		{"a\nb\nname: y\na\n\n", "a\nb\nname: y\na\nA\na\n", "b\nname: y\na\na\n\n"},
		// A blank line inserted among blank lines, which slides across the
		// whole run of them to touch the other side's edit.
		{"b\nc\n\n\n- x\nc\na\n", "b\nc\n\n\na\n---\nc\na\n", "c\n\n\n\n- x\nc\na\n"},
		// A line moved past a line unique in all three, which a diff of equal
		// length leaves unmatched instead.
		{"\nb\n\nc\na\n---\n", "- y\nb\n\nc\n---\na\n---\n", "\nb\n\nc\n---\na\n"},
	} {
		if r := mustMerge(t, tc[0], tc[1], tc[2]); r.Conflicts == 0 {
			t.Errorf("merged %q and %q over %q into %q; git sees a conflict", tc[1], tc[2], tc[0], r.Content)
		}
	}
}

// A conflict keeps all three versions between markers that start their own
// lines, in the file's line ending.
func TestAConflictKeepsAllThreeVersions(t *testing.T) {
	t.Parallel()
	r, err := Merge([]byte("a\r\nend"), []byte("a\r\nours"), []byte("a\r\ntheirs"), Labels{Ours: "laptop", Base: "agreed", Theirs: "pc"})
	if err != nil {
		t.Fatal(err)
	}
	want := "a\r\n<<<<<<< laptop\r\nours\r\n||||||| agreed\r\nend\r\n=======\r\ntheirs\r\n>>>>>>> pc\r\n"
	if r.Conflicts != 1 || string(r.Content) != want {
		t.Errorf("got %d conflicts, %q\nwant 1, %q", r.Conflicts, r.Content, want)
	}
}

// Two versions with no history in common conflict only where they differ:
// the lines both hold stay out of the markers, once.
func TestVersionsWithNoBaseConflictOnlyWhereTheyDiffer(t *testing.T) {
	t.Parallel()
	ours := "title\nline one\nline two\nedited by ours\nline four\nline five\n"
	theirs := "title\nline one\nline two\nedited by theirs\nline four\nline five\nadded by theirs\n"
	want := "title\nline one\nline two\n" +
		"<<<<<<< ours\nedited by ours\n||||||| base\n=======\nedited by theirs\n>>>>>>> theirs\n" +
		"line four\nline five\n" +
		"<<<<<<< ours\n||||||| base\n=======\nadded by theirs\n>>>>>>> theirs\n"
	if r := mustMerge(t, "", ours, theirs); r.Conflicts != 2 || string(r.Content) != want {
		t.Errorf("got %d conflicts:\n%s\nwant 2:\n%s", r.Conflicts, r.Content, want)
	}
}

// Two sides inserting at one place conflict only over what they inserted
// differently.
func TestInsertsAtOnePlaceConflictOnlyWhereTheyDiffer(t *testing.T) {
	t.Parallel()
	r := mustMerge(t, "a\nz\n", "a\nb\nc\nz\n", "a\nb\nd\nz\n")
	want := "a\nb\n<<<<<<< ours\nc\n||||||| base\n=======\nd\n>>>>>>> theirs\nz\n"
	if r.Conflicts != 1 || string(r.Content) != want {
		t.Errorf("got %d conflicts:\n%s\nwant 1:\n%s", r.Conflicts, r.Content, want)
	}
}

// choose resolves every conflict of a merge made with the default labels by
// keeping one side.
func choose(t *testing.T, merged []byte, side string) []byte {
	t.Helper()
	var out bytes.Buffer
	in := ""
	for _, l := range splitLines(merged) {
		switch marker := strings.TrimRight(string(l), "\r\n"); {
		case marker == "<<<<<<< ours":
			in = "ours"
		case marker == "||||||| base" && in == "ours":
			in = "base"
		case marker == "=======" && in == "base":
			in = "theirs"
		case marker == ">>>>>>> theirs" && in == "theirs":
			in = ""
		case in == "" || in == side:
			out.Write(l)
		}
	}
	if in != "" {
		t.Fatalf("a conflict is not closed:\n%s", merged)
	}
	return out.Bytes()
}

// Choosing one side in every conflict of a merge with no base gives that
// side back, byte for byte: nothing either side holds is lost or doubled,
// but that a last line with no terminator, ending a conflict, gains the
// markers' one. (Where one side is empty, as the base is, the other side is
// taken whole, with no conflict.) Each side has either line ending, and a
// final newline or not.
func TestChoosingOneSideOfEveryConflictGivesItBack(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(7, 11))
	conflicted := 0
	for round := range 3000 {
		eol := func() string { return []string{"\n", "\r\n"}[rng.IntN(2)] }
		final := func() bool { return rng.IntN(4) > 0 }
		lines := randomText(rng)
		ours, theirs := render(edit(rng, lines), eol(), final()), render(edit(rng, lines), eol(), final())
		r, err := Merge(nil, ours, theirs, Labels{})
		if err != nil {
			t.Fatal(err)
		}
		if r.Conflicts == 0 {
			continue
		}
		conflicted++
		markers := markerEOL(splitLines(ours), splitLines(theirs))
		for side, want := range map[string][]byte{"ours": ours, "theirs": theirs} {
			got := choose(t, r.Content, side)
			cut := len(want) > 0 && !bytes.HasSuffix(want, []byte("\n"))
			if !bytes.Equal(got, want) && (!cut || !bytes.Equal(got, append(bytes.Clone(want), markers...))) {
				t.Fatalf("round %d: keeping %s gives %q, want %q\nmerged %q", round, side, got, want, r.Content)
			}
		}
	}
	if conflicted < 2000 {
		t.Errorf("only %d rounds of 3000 conflicted", conflicted)
	}
}

func TestBinaryInputIsRefused(t *testing.T) {
	t.Parallel()
	for i := range 3 {
		in := [][]byte{[]byte("a\n"), []byte("a\n"), []byte("b\n")}
		in[i] = []byte("caf\xe9\n")
		if _, err := Merge(in[0], in[1], in[2], Labels{}); !errors.Is(err, ErrBinary) {
			t.Errorf("Merge with input %d not UTF-8 = %v, want ErrBinary", i, err)
		}
	}
	// Frontmatter is merged by key, not by Merge, and is checked all the same.
	for i := range 3 {
		in := [][]byte{[]byte("---\nname: a\n---\nbody\n"), []byte("---\nname: a\n---\nbody\n"), []byte("---\nname: b\n---\nbody\n")}
		in[i] = []byte("---\nname: caf\xe9\n---\nbody\n")
		if _, err := Memory(in[0], in[1], in[2], Labels{}, FrontmatterRules{}); !errors.Is(err, ErrBinary) {
			t.Errorf("Memory with frontmatter %d not UTF-8 = %v, want ErrBinary", i, err)
		}
	}
}

// Text can quote a NUL byte: a real memory quotes the Exif signature. Its
// lines merge as any others, and edits on both sides meet.
func TestALineHoldingANulMerges(t *testing.T) {
	t.Parallel()
	base := "1. Exif\n\n2. Check `Exif\x00\x00`.\n\n3. Offsets.\n"
	ours := strings.Replace(base, "1. Exif", "1. Exif, in the sub-IFD", 1)
	theirs := strings.Replace(base, "3. Offsets.", "3. Offsets, not values.", 1)
	r := mustMerge(t, base, ours, theirs)
	want := "1. Exif, in the sub-IFD\n\n2. Check `Exif\x00\x00`.\n\n3. Offsets, not values.\n"
	if r.Conflicts != 0 || string(r.Content) != want {
		t.Errorf("got %d conflicts, %q\nwant 0, %q", r.Conflicts, r.Content, want)
	}
}

func TestVeryLongLinesMerge(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 200<<10)
	r := mustMerge(t, "a\n"+long+"\nb\n", "A\n"+long+"\nb\n", "a\n"+long+"\nB\n")
	if r.Conflicts != 0 || string(r.Content) != "A\n"+long+"\nB\n" {
		t.Errorf("a merge across a 200 KiB line: %d conflicts", r.Conflicts)
	}
}

// randomText draws a file from a small vocabulary of lines that real memory
// files repeat (fences, blank lines, bullets), with either line ending and
// sometimes no final newline.
func randomText(rng *rand.Rand) []string {
	vocab := []string{"a", "b", "c", "", "---", "- x", "name: y"}
	n := rng.IntN(8)
	long := rng.IntN(3) == 0 // longer files whose lines are mostly unique, as real ones are
	if long {
		n = rng.IntN(30)
	}
	lines := make([]string, n)
	for i := range lines {
		if long && rng.IntN(3) > 0 {
			lines[i] = "line " + string(rune('A'+i%26)) + string(rune('a'+rng.IntN(26)))
			continue
		}
		lines[i] = vocab[rng.IntN(len(vocab))]
	}
	return lines
}

func edit(rng *rand.Rand, lines []string) []string {
	out := append([]string(nil), lines...)
	for range 1 + rng.IntN(3) {
		switch op := rng.IntN(3); {
		case op == 0 && len(out) > 0:
			i := rng.IntN(len(out))
			out = append(out[:i], out[i+1:]...)
		case op == 1:
			i := rng.IntN(len(out) + 1)
			ins := []string{"a", "b", "n", "", "---"}[rng.IntN(5)]
			out = append(out[:i], append([]string{ins}, out[i:]...)...)
		case len(out) > 0:
			out[rng.IntN(len(out))] = []string{"A", "B", "z", "", "- y"}[rng.IntN(5)]
		}
	}
	return out
}

func render(lines []string, eol string, finalNewline bool) []byte {
	var b bytes.Buffer
	for i, l := range lines {
		b.WriteString(l)
		if i < len(lines)-1 || finalNewline {
			b.WriteString(eol)
		}
	}
	return b.Bytes()
}

// triple draws a base and two versions edited from it, each in either line
// ending and with or without a final newline, as real files differ.
func triple(rng *rand.Rand) (base, ours, theirs []byte) {
	lines := randomText(rng)
	eol := func() string { return []string{"\n", "\r\n"}[rng.IntN(5)/4] }
	final := func() bool { return rng.IntN(5) > 0 }
	return render(lines, eol(), final()), render(edit(rng, lines), eol(), final()), render(edit(rng, lines), eol(), final())
}

// Algebraic properties any three-way merge has: a change on one side wins
// over no change, the same change on both sides is taken as it is, and
// swapping the sides changes nothing but which side is which.
func TestMergeProperties(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(3, 5))
	for round := range 3000 {
		b, x, y := triple(rng)
		for _, c := range []struct {
			name           string
			base, o, th, w []byte
		}{{"merge(b,x,x)", b, x, x, x}, {"merge(b,b,x)", b, b, x, x}, {"merge(b,x,b)", b, x, b, x}} {
			r, err := Merge(c.base, c.o, c.th, Labels{})
			if err != nil || r.Conflicts != 0 || !bytes.Equal(r.Content, c.w) {
				t.Fatalf("round %d: %s = %q (%d conflicts), want %q", round, c.name, r.Content, r.Conflicts, c.w)
			}
		}
		xy, _ := Merge(b, x, y, Labels{})
		yx, _ := Merge(b, y, x, Labels{})
		if xy.Conflicts != yx.Conflicts || xy.Conflicts == 0 && !bytes.Equal(xy.Content, yx.Content) {
			t.Fatalf("round %d: swapping sides changed the merge of %q, %q over %q", round, x, y, b)
		}
	}
}

func TestSplitLinesKeepsEveryByte(t *testing.T) {
	t.Parallel()
	for _, in := range []string{"", "a", "a\n", "a\r\nb\nc", "\n\n", "a\r\n\r\n", "x\ry\n"} {
		lines := splitLines([]byte(in))
		if got := bytes.Join(lines, nil); string(got) != in {
			t.Errorf("splitLines(%q) joined back to %q", in, got)
		}
		for i, l := range lines {
			if i < len(lines)-1 && !bytes.HasSuffix(l, []byte("\n")) {
				t.Errorf("splitLines(%q): line %d %q has no terminator", in, i, l)
			}
		}
	}
}
