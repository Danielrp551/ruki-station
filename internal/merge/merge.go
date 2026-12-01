package merge

import (
	"bytes"
	"errors"
	"unicode/utf8"
)

// ErrBinary means an input is not UTF-8: it is not text this package merges,
// and the caller keeps both versions instead.
//
// A NUL byte does not make an input binary here, as it does for git: text can
// quote one on purpose, and a line that holds one is merged as any other.
// Telling a damaged file from text is the caller's work, done before it
// publishes the file.
var ErrBinary = errors.New("merge: not text")

// text returns ErrBinary when one of the versions is not UTF-8.
func text(versions ...[]byte) error {
	for _, v := range versions {
		if !utf8.Valid(v) {
			return ErrBinary
		}
	}
	return nil
}

// Labels name the three versions in conflict markers.
type Labels struct {
	Ours, Base, Theirs string
}

// Result is a merge's output and how many places conflict.
type Result struct {
	// Content is the merged text. Where the versions conflict it holds both,
	// between markers, with the base in the middle as `git merge-file --diff3`
	// writes them.
	Content []byte
	// Conflicts counts the conflicting places; zero means a clean merge.
	Conflicts int
}

// Merge merges ours and theirs, two versions edited from base, line by line.
//
// The versions are cut at anchors: the base lines that every minimal diff
// keeps, unchanged, in both versions (see essential). Between two anchors each
// version either left the base's lines exactly as they were or changed them:
// a change on one side only is taken, the same change on both sides is taken
// once, and anything else is a conflict. A conflict over lines the base does
// not have is cut finer, at the lines both sides share (see refine).
//
// Only such lines anchor because only their place is beyond doubt. Two
// versions often line up with the base in more than one equally good way,
// when lines repeat or a block moves, and which way is chosen can decide
// whether two edits meet. Merges that rested on such a choice were found,
// against git, to merge what git reports as a conflict, in four different
// shapes: a blank line doubled, an inserted line next to its twin, a blank
// line among blank lines, and a line moved past a unique one. The lines every
// minimal diff keeps rest on no choice. The price is that two edits with no
// such line between them conflict even where one diff would have kept them
// apart.
//
// Lines are compared byte for byte, terminators included. Text that already
// holds conflict markers is merged as any other text.
func Merge(base, ours, theirs []byte, labels Labels) (Result, error) {
	if err := text(base, ours, theirs); err != nil {
		return Result{}, err
	}
	// A change on one side only, or the same change on both, needs no
	// anchors at all, and git takes it the same way.
	switch {
	case bytes.Equal(ours, theirs), bytes.Equal(theirs, base):
		return Result{Content: append([]byte(nil), ours...)}, nil
	case bytes.Equal(ours, base):
		return Result{Content: append([]byte(nil), theirs...)}, nil
	}
	bl, ol, tl := splitLines(base), splitLines(ours), splitLines(theirs)
	in := &interned{ids: map[string]int{}}
	bi, oi, ti := in.of(bl), in.of(ol), in.of(tl)
	w := &writer{eol: markerEOL(ol, bl, tl), labels: withDefaults(labels)}
	b, o, t := 0, 0, 0
	for _, a := range anchors(essential(bi, oi), essential(bi, ti)) {
		w.resolve(bl[b:a.b], ol[o:a.o], tl[t:a.t])
		w.lines(bl[a.b : a.b+1])
		b, o, t = a.b+1, a.o+1, a.t+1
	}
	w.resolve(bl[b:], ol[o:], tl[t:])
	return Result{Content: w.out.Bytes(), Conflicts: w.conflicts}, nil
}

// anchor is a base line kept in both versions, at these positions.
type anchor struct{ b, o, t int }

// anchors lists, in order, the base lines every minimal diff keeps in both
// versions. Each list of essential pairs increases on both sides, so their
// common base lines do too.
func anchors(toOurs, toTheirs []int) []anchor {
	var out []anchor
	for b := range toOurs {
		if toOurs[b] >= 0 && toTheirs[b] >= 0 {
			out = append(out, anchor{b, toOurs[b], toTheirs[b]})
		}
	}
	return out
}

func withDefaults(l Labels) Labels {
	if l.Ours == "" {
		l.Ours = "ours"
	}
	if l.Base == "" {
		l.Base = "base"
	}
	if l.Theirs == "" {
		l.Theirs = "theirs"
	}
	return l
}

// markerEOL is the line terminator conflict markers use: CRLF when the file's
// lines use it, as git does, LF otherwise.
func markerEOL(versions ...[][]byte) string {
	for _, lines := range versions {
		for _, l := range lines {
			if bytes.HasSuffix(l, []byte("\r\n")) {
				return "\r\n"
			}
			if bytes.HasSuffix(l, []byte("\n")) {
				return "\n"
			}
		}
	}
	return "\n"
}

type writer struct {
	out       bytes.Buffer
	eol       string
	labels    Labels
	conflicts int
}

func (w *writer) lines(ls [][]byte) {
	for _, l := range ls {
		w.out.Write(l)
	}
}

// resolve writes one stretch between anchors.
func (w *writer) resolve(base, ours, theirs [][]byte) {
	switch {
	case same(ours, base):
		w.lines(theirs)
	case same(theirs, base), same(ours, theirs):
		w.lines(ours)
	case len(base) == 0:
		w.refine(ours, theirs)
	default:
		w.conflict(base, ours, theirs)
	}
}

// refine writes a conflict over a stretch the base holds nothing of: both
// sides wrote lines where there were none, as two versions with no history
// in common do over the whole file. The lines both sides hold at places
// every minimal diff of the two matches are written once, as they are, and
// each stretch between them where the sides differ is a conflict of its own,
// with nothing in its base. Choosing one side in every conflict gives back
// that side's text whole, but that a last line with no terminator, ending a
// conflict, gains one, as in any conflict here and in git's.
//
// Without this, two versions of a memory file with no history in common,
// met when a machine moved to a new remote, conflicted over the whole file
// though they differed in a few lines. Measured with git 2.45: showing the
// base, as here (--diff3), git marks the whole stretch; with --zdiff3 it
// takes out only the lines the sides share at its start and at its end.
// The fences of a frontmatter being lines both share, its markers can now
// fall inside it; such a file is merged by lines from then on (see plain).
func (w *writer) refine(ours, theirs [][]byte) {
	in := &interned{ids: map[string]int{}}
	toTheirs := essential(in.of(ours), in.of(theirs))
	o, t := 0, 0
	for i, j := range toTheirs {
		if j < 0 {
			continue
		}
		w.pair(ours[o:i], theirs[t:j])
		w.lines(ours[i : i+1])
		o, t = i+1, j+1
	}
	w.pair(ours[o:], theirs[t:])
}

// pair writes a stretch of two sides with no base: as it is where they
// agree, a conflict where they do not.
func (w *writer) pair(ours, theirs [][]byte) {
	if same(ours, theirs) {
		w.lines(ours)
		return
	}
	w.conflict(nil, ours, theirs)
}

// conflict writes the three versions of a stretch between markers.
func (w *writer) conflict(base, ours, theirs [][]byte) {
	w.conflicts++
	w.marker("<<<<<<< " + w.labels.Ours)
	w.block(ours)
	w.marker("||||||| " + w.labels.Base)
	w.block(base)
	w.marker("=======")
	w.block(theirs)
	w.marker(">>>>>>> " + w.labels.Theirs)
}

// block writes the lines of one side of a conflict, ending the last with a
// terminator if it has none, so that the next marker starts its own line.
func (w *writer) block(ls [][]byte) {
	w.lines(ls)
	if len(ls) > 0 && !bytes.HasSuffix(ls[len(ls)-1], []byte("\n")) {
		w.out.WriteString(w.eol)
	}
}

func (w *writer) marker(s string) {
	w.out.WriteString(s)
	w.out.WriteString(w.eol)
}

func same(a, b [][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}
