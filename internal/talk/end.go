package talk

import (
	"cmp"
	"slices"
)

// The conversation's end (research 76, second version, after the review 77):
// a pure function of the records and their bytes, so that every machine finds
// the same. For a conversation's own growing file, after fold:
//
//   - two heads h and g part at their branch point, the last content both hold;
//     h is said against g when one of its pieces after that point has
//     something said (the record's Said);
//   - a head is set aside when another head is said against it and it is not
//     said against that one;
//   - one head left is the end; several, none said against another: the first
//     as a path through the tree is the end (of two, the one whose first
//     piece after their own branch point was cut first, a tie by digest); two
//     said against each other are two conversations (15b2b): no end, and
//     nobody writes the file.
//
// A head whose piece fails the chain check, with nothing said from the end of
// what came on, is cut short there: its tail is set aside back to the end of
// what came. A chain check or a fold that cannot be told decides nothing: the
// file has no end, and waits.
//
// A head set aside never comes back: it grows only on the machine that has it,
// and that machine sets it aside (aside.go). Both rules are judged pair by
// pair, so a head that comes late changes nothing between two others: it
// cannot bring back one set aside by a head said against it, nor put one
// that came after another as paths before it. It can make two conversations
// of the rest, and then nothing more is written; or, among heads none said
// against another, be the first, when it parts from the end before the end's
// own first piece after their branch point was cut: then the end that was is
// set aside in its turn. Either way what was set aside said nothing, and its
// lines are kept.

// Why a file has no end.
const (
	whyUntold = "its end cannot be told"
)

// ending is what was found of a file's end.
type ending struct {
	// c is the end, nil when there is none; why says why then.
	c   Chain
	why string
	// aside are the heads that are not the end: set aside, when there is an
	// end. said tells that the end said something against one of them.
	aside []Chain
	said  bool
	// two tells two heads said against each other: two conversations.
	two bool
	// saidHeads counts the heads said against another.
	saidHeads int
	// ck is what the chain check found; quiet the pieces of tails set aside
	// that failed it, silent: they hide nothing once set aside, and are not
	// said as failing.
	ck    checks
	quiet map[string]bool
}

// branch is how many pieces h and g begin with alike: a content made whole is
// made by one way on every machine, so two chains that hold it hold the same
// pieces up to it.
func branch(h, g Chain) int {
	n := 0
	for n < len(h) && n < len(g) && h[n].Sum == g[n].Sum {
		n++
	}
	return n
}

// saidFrom tells whether a piece of h from i on has something said.
func saidFrom(h Chain, i int) bool {
	for _, p := range h[i:] {
		if len(p.Said) > 0 {
			return true
		}
	}
	return false
}

// theEnd finds the end of file t, whose heads nothing follows were folded
// (told: every one was weighed).
func (s Shadow) theEnd(t Tree, heads []Chain, told bool, r *ShadowReport) ending {
	var e ending
	if len(heads) == 0 {
		e.why = whyUntold
		return e
	}
	if t.Kind == Whole {
		// A side file's newest version is its content (research 73).
		e.c = heads[keeper(t, heads)]
		e.aside = others(heads, e.c)
		return e
	}
	e.ck = s.checkChains(t, heads, r)
	if _, _, side, ok := conversationOf(t.File); !ok || side {
		// A subagent's file with two ends is said, and nothing is written
		// (research 76, what it does not do).
		if len(heads) != 1 {
			e.why = whyEnds
			return e
		}
		e.c = heads[0]
		return e
	}
	switch {
	case len(e.ck.untold) > 0:
		e.why = whyChainUntold
		return e
	case !told:
		e.why = whyUntold
		return e
	}
	// Each head as far as it counts: cut short before a tail that failed the
	// chain check with nothing said from the end of what came on.
	var cut, shorts []Chain
	for _, h := range heads {
		c := h
		for i, p := range h {
			if !e.ck.failed[p.Path] {
				continue
			}
			j := cameBefore(t, h)[i]
			if j < 0 || saidFrom(h, j+1) {
				e.why = whyChain
				return e
			}
			c = h[:j+1]
			shorts = append(shorts, c)
			if e.quiet == nil {
				e.quiet = map[string]bool{}
			}
			for _, q := range h[j+1:] {
				e.quiet[q.Path] = true
			}
			break
		}
		cut = append(cut, c)
	}
	// Alike once cut short, or held whole at the start of another: one.
	var left []Chain
	for i, h := range cut {
		held := false
		for k, g := range cut {
			if i == k {
				continue
			}
			same := h.End().Sum == g.End().Sum
			if (same && k < i) || (!same && t.Leads(h.End().Sum, g.End().Sum)) {
				held = true
				break
			}
		}
		if !held {
			left = append(left, h)
		}
	}
	against := func(h, g Chain) bool { return saidFrom(h, branch(h, g)) }
	var kept []Chain
	for i, h := range left {
		setAside, said := false, false
		for k, g := range left {
			if i == k {
				continue
			}
			hg, gh := against(h, g), against(g, h)
			said = said || hg
			if gh && !hg {
				setAside = true
			}
		}
		if said {
			e.saidHeads++
		}
		if !setAside {
			kept = append(kept, h)
		}
	}
	for i, h := range kept {
		for _, g := range kept[i+1:] {
			if against(h, g) && against(g, h) {
				e.why, e.two = whyEnds, true
				return e
			}
		}
	}
	if len(kept) == 0 {
		// Every head set aside by another: never so, as a head said against
		// another is not set aside by it. Nothing is decided.
		e.why = whyUntold
		return e
	}
	// Several, none said against another: the first as a path.
	e.c = slices.MinFunc(kept, asPaths)
	e.aside = others(heads, e.c)
	for _, h := range e.aside {
		if against(e.c, h) {
			e.said = true
		}
	}
	// A tail cut short back to the end, or to what leads to it, hid what came:
	// a silent end too.
	for _, c := range shorts {
		if c.End().Sum == e.c.End().Sum || t.Leads(c.End().Sum, e.c.End().Sum) {
			e.said = true
		}
	}
	return e
}

// asPaths orders two heads as paths through the tree, from the first byte: by
// their first pieces after their own branch point, when each was cut, then by
// digest; one that holds the other whole, after it. It is a total order, and
// a third head never changes the order of two.
func asPaths(h, g Chain) int {
	k := branch(h, g)
	switch {
	case k == len(h) && k == len(g):
		return 0
	case k == len(h):
		return -1
	case k == len(g):
		return 1
	}
	if c := cmp.Compare(h[k].Time, g[k].Time); c != 0 {
		return c
	}
	return cmp.Compare(h[k].Sum, g[k].Sum)
}

// others are the heads that are not the content c.
func others(heads []Chain, c Chain) []Chain {
	var out []Chain
	for _, h := range heads {
		if h.End().Sum != c.End().Sum {
			out = append(out, h)
		}
	}
	return out
}

// whyChainUntold is a file whose chain check cannot be told: a piece that does
// not read, a line longer than a piece.
const whyChainUntold = "the chain check cannot be told"

// main is the content that keeps the file's name: its end, or, with none, the
// keeper of two conversations (D15-3).
func (e ending) main(t Tree, heads []Chain) Chain {
	if e.c != nil {
		return e.c
	}
	return heads[keeper(t, heads)]
}

// forkOf says what writing a file of several heads, or of a tail set aside,
// does.
func forkOf(t Tree, heads []Chain, e ending) Fork {
	main := e.main(t, heads)
	f := Fork{File: t.File, Heads: len(heads), Said: e.saidHeads, Keeper: main.End().Machine}
	switch {
	case t.Kind == Whole:
		f.Would = "the latest kept"
	case e.two:
		f.Would = "two conversations"
	case e.c == nil:
		f.Would = "nothing written: " + e.why
	case e.said:
		f.Would = "silent end set aside"
	default:
		f.Would = "the first kept, the others set aside"
	}
	return f
}

// ownStart is the first piece of h that no other of heads holds: what it went
// on with, which stays as it grows.
func ownStart(h Chain, heads []Chain) Piece {
	n := 0
	for _, g := range heads {
		if g.End().Sum != h.End().Sum {
			n = max(n, branch(h, g))
		}
	}
	return h[min(n, len(h)-1)]
}
