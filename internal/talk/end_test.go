package talk

import (
	"bytes"
	"path/filepath"
	"slices"
	"testing"
)

// The conversation's end (research 76; review 77, 1 and 2).

// said puts into root a piece of rel, of machine, cut at time, after the
// content before, holding content, with what was said in it as the cutter
// reads it.
func said(t *testing.T, root, rel, machine string, time int64, before, content []byte) {
	t.Helper()
	rd := Read(content)
	h := Header{File: rel, Kind: Grow, Offset: int64(len(before)), Size: int64(len(content)), Own: sumOf(content),
		Sum: sumOf(slices.Concat(before, content)), Machine: machine, Time: time, Said: rd.Said, First: rd.First}
	if len(before) > 0 {
		h.After = sumOf(before)
	}
	if err := (Cutter{Root: root}).put(h, content); err != nil {
		t.Fatal(err)
	}
}

// endOf is the end of rel as a machine of id finds it from the pieces of root.
func endOf(t *testing.T, root, rel, id string) ending {
	t.Helper()
	ix, err := LoadIndex(root, filepath.Join(t.TempDir(), "ix.json"))
	if err != nil {
		t.Fatal(err)
	}
	tr := TreeOf(rel, ix.Pieces[rel])
	heads, _ := tr.Heads()
	s := Shadow{Root: root, Machine: id, memo: loadMemo("")}
	var r ShadowReport
	heads, told := s.fold(heads, &r)
	return s.theEnd(tr, heads, told, &r)
}

const (
	machineC = "cccccccccccccccccccccccccccccccc"
	machineD = "dddddddddddddddddddddddddddddddd"
	machineE = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
)

// The pieces of 77's probe and the like: K said on a; T, a silent tail of a's
// after K; P said on b after K; N, a's /rename lines after P; P2 said on b
// after P; Q said on c after K.
type probe struct {
	root, rel         string
	k, t, p, n, p2, q []byte
	kt, kp, kpn, kpp2 []byte
	put               func(m string, time int64, before, content []byte)
	tb                *testing.T
}

func newProbe(t *testing.T) *probe {
	p := &probe{root: t.TempDir(), rel: project + "/" + conv + ".jsonl", tb: t}
	p.k = slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
	p.t = leaving()
	p.p = slices.Concat(stamped("user", "u2", "a1", at(2)), stamped("assistant", "a2", "u2", at(3)))
	p.n = renamed("After P", "a2")
	p.p2 = stamped("user", "u3", "a2", at(4))
	p.q = stamped("user", "q1", "a1", at(5))
	p.kt, p.kp = slices.Concat(p.k, p.t), slices.Concat(p.k, p.p)
	p.kpn, p.kpp2 = slices.Concat(p.kp, p.n), slices.Concat(p.kp, p.p2)
	p.put = func(m string, time int64, before, content []byte) { said(t, p.root, p.rel, m, time, before, content) }
	p.put(machineA, 1, nil, p.k)
	return p
}

func (p *probe) end(id string) ending { return endOf(p.tb, p.root, p.rel, id) }

// 77's probe: K + tail, K+P+N, K+P+P2. One conversation, its end K+P+P2; the
// other two set aside. Before 15b2 it was taken for two conversations.
func TestTheProbeIsOneConversation(t *testing.T) {
	p := newProbe(t)
	p.put(machineA, 2, p.k, p.t)
	p.put(machineB, 2, p.k, p.p)
	p.put(machineA, 3, p.kp, p.n)
	p.put(machineB, 4, p.kp, p.p2)
	for _, id := range []string{machineA, machineB, machineC} {
		e := p.end(id)
		if e.c == nil || e.c.End().Sum != sumOf(p.kpp2) || len(e.aside) != 2 || e.two || !e.said {
			t.Fatalf("on %s: %+v", id[:1], e)
		}
	}
	// The report says so on a third machine, which places it.
	c := newMachine(t, machineC, p.root)
	r := c.runPlace(t)
	if r.Placed != 1 || len(r.Forks) != 1 || r.Forks[0].Would != "silent end set aside" || r.Forks[0].Keeper != machineB || r.Forks[0].Heads != 3 {
		t.Fatalf("%+v", r)
	}
	if got := read(t, c.path(p.rel)); !bytes.Equal(got, p.kpp2) {
		t.Fatalf("placed %q", got)
	}
}

// Three heads, two silent: the one said is the end. Four, two of them said
// against each other: two conversations, no end, nothing written.
func TestThreeAndFourHeads(t *testing.T) {
	t.Run("two silent, one said", func(t *testing.T) {
		p := newProbe(t)
		p.put(machineA, 2, p.k, p.t)
		p.put(machineC, 2, p.k, labLine("cost-state", map[string]any{"on": "c"}))
		p.put(machineB, 2, p.k, p.p)
		if e := p.end(machineA); e.c == nil || e.c.End().Sum != sumOf(p.kp) || len(e.aside) != 2 || !e.said {
			t.Fatalf("%+v", e)
		}
	})
	t.Run("the probe and a word said apart", func(t *testing.T) {
		p := newProbe(t)
		p.put(machineA, 2, p.k, p.t)
		p.put(machineB, 2, p.k, p.p)
		p.put(machineA, 3, p.kp, p.n)
		p.put(machineB, 4, p.kp, p.p2)
		p.put(machineC, 5, p.k, p.q)
		if e := p.end(machineA); e.c != nil || !e.two || e.why != whyEnds || e.saidHeads != 3 {
			t.Fatalf("%+v", e)
		}
		c := newMachine(t, machineD, p.root)
		if r := c.runPlace(t); r.Placed != 0 || r.NotPlaced[whyEnds] != 1 || r.Forks[0].Would != "two conversations" {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("four silent", func(t *testing.T) {
		// The first by its own first piece, when it was cut; a tie by digest.
		p := newProbe(t)
		tails := map[string][]byte{}
		for i, m := range []string{machineA, machineB, machineC, machineD} {
			tails[m] = labLine("cost-state", map[string]any{"on": m})
			p.put(m, []int64{5, 3, 4, 3}[i], p.k, tails[m])
		}
		first := sumOf(slices.Concat(p.k, tails[machineB]))
		if other := sumOf(slices.Concat(p.k, tails[machineD])); other < first {
			first = other
		}
		for _, id := range []string{machineA, machineE} {
			if e := p.end(id); e.c == nil || e.c.End().Sum != first || len(e.aside) != 3 || e.said || e.two {
				t.Fatalf("on %s: %+v", id[:1], e)
			}
		}
	})
}

// Heads that come in steps, over turns: a head once set aside never comes
// back as the end, nor does what grows from it, whatever heads come after
// (review of 15b2a, 6; the probe 1). Among heads none said against another,
// which is first depends on the two heads alone, as paths through the tree.
func TestAHeadSetAsideNeverComesBack(t *testing.T) {
	p := newProbe(t)
	line := func(s string) []byte { return labLine("cost-state", map[string]any{"on": s}) }
	x, w, y, z := line("x"), line("w"), line("y"), line("z")
	kx, kw, kxy := slices.Concat(p.k, x), slices.Concat(p.k, w), slices.Concat(p.k, x, y)
	steps := []func(){
		func() { p.put(machineA, 10, p.k, x) },         // a's old window left: K+X
		func() { p.put(machineB, 20, p.k, w) },         // b's old window left: K+W, set aside
		func() { p.put(machineA, 30, kx, y) },          // a window opened on K+X, left: K+X+Y
		func() { p.put(machineB, 40, kx, z) },          // another, on K+X: K+X+Z, set aside
		func() { p.put(machineC, 5, kw, line("v")) },   // K+W grows, silent, cut early
		func() { p.put(machineC, 6, kxy, line("u")) },  // K+X+Y grows
		func() { p.put(machineD, 50, p.k, line("q")) }, // a late head from K
	}
	aside := map[string]bool{}
	for i, step := range steps {
		step()
		e := p.end(machineA)
		if e.c == nil {
			t.Fatalf("step %d: no end: %q", i, e.why)
		}
		if slices.ContainsFunc(e.c, func(q Piece) bool { return aside[q.Sum] }) {
			t.Fatalf("step %d: a head set aside came back as the end", i)
		}
		for _, h := range e.aside {
			aside[h.End().Sum] = true
		}
	}
	if e := p.end(machineA); e.c.End().Sum != sumOf(slices.Concat(kxy, line("u"))) || len(e.aside) != 3 {
		t.Fatalf("the end: %s, %d set aside", e.c.End().Sum[:8], len(e.aside))
	}
}

// A tail cut short that has nothing to do with the end is no silent end of
// it: two silent heads, the first kept, the other set aside.
func TestATailCutShortElsewhereIsNotSaid(t *testing.T) {
	p := newProbe(t)
	silent := labLine("cost-state", map[string]any{"on": "b"})
	p.put(machineB, 5, p.k, silent)
	// a's old window wrote after what b sent, naming no line of it: it fails,
	// and is cut short back to K + b's silent piece.
	p.put(machineA, 6, slices.Concat(p.k, silent), renamed("Old", "zz"))
	// c's silent piece, cut first: the end.
	q := labLine("cost-state", map[string]any{"on": "c"})
	p.put(machineC, 2, p.k, q)
	e := p.end(machineA)
	if e.c == nil || e.c.End().Sum != sumOf(slices.Concat(p.k, q)) || e.said || forkOf(TreeOf(p.rel, nil), nil, e).Would != "the first kept, the others set aside" {
		t.Fatalf("%+v", e)
	}
}

// Each pair is judged by its own branch point: a head silent since it parted
// from one, and said since it parted from another.
func TestEachPairIsJudgedByItsOwnBranchPoint(t *testing.T) {
	p := newProbe(t)
	// K+P+N is silent against K+P+P2 (they part after P), but said against
	// K+T (they part after K, and P was said): K+T is set aside by both.
	p.put(machineA, 2, p.k, p.t)
	p.put(machineB, 2, p.k, p.p)
	p.put(machineA, 3, p.kp, p.n)
	e := p.end(machineA)
	if e.c == nil || e.c.End().Sum != sumOf(p.kpn) || len(e.aside) != 1 || e.aside[0].End().Sum != sumOf(p.kt) {
		t.Fatalf("%+v", e)
	}
}

// A silent tail that failed the chain check is cut short back to the end of
// what came: the end is what came. One with something said is no end.
func TestATailThatFailedIsCutShort(t *testing.T) {
	p := newProbe(t)
	p.put(machineB, 2, p.k, p.p)
	// a's old window, opened on K, left after P was added there.
	p.put(machineA, 3, p.kp, renamed("Old", "a1"))
	e := p.end(machineA)
	if e.c == nil || e.c.End().Sum != sumOf(p.kp) || len(e.aside) != 1 || !e.said || len(e.quiet) != 1 {
		t.Fatalf("%+v", e)
	}
	p.put(machineA, 4, slices.Concat(p.kp, renamed("Old", "a1")), stamped("user", "w1", "lmOld", at(9)))
	if e := p.end(machineA); e.c != nil || e.why != whyChain {
		t.Fatalf("%+v", e)
	}
}

// What cannot be told decides nothing (77, 5): a piece the chain check cannot
// read, a fold that cannot be weighed.
func TestWhatCannotBeToldDecidesNothing(t *testing.T) {
	t.Run("the chain check", func(t *testing.T) {
		p := newProbe(t)
		p.put(machineA, 2, p.k, p.t)
		p.put(machineB, 2, p.k, p.p)
		gut(t, p.root, p.rel)
		if e := p.end(machineA); e.c != nil || e.why != whyChainUntold {
			t.Fatalf("%+v", e)
		}
	})
	t.Run("a fold", func(t *testing.T) {
		p := newProbe(t)
		// Another first piece, longer than K: whether it holds K cannot be
		// read.
		p.put(machineB, 2, nil, slices.Concat(p.k, p.p))
		ix, err := LoadIndex(p.root, filepath.Join(t.TempDir(), "ix.json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range ix.Pieces[p.rel] {
			if q.Machine == machineB {
				gutOne(t, filepath.Join(p.root, filepath.FromSlash(q.Path)))
			}
		}
		if e := p.end(machineA); e.c != nil || e.why != whyUntold {
			t.Fatalf("%+v", e)
		}
	})
}

// A head cut short (a silent tail that failed the chain check, back to the end
// of what came) is held whole at the start of a head that went on from there
// with something silent only (the other machine's name lines): that head is
// the end, and nothing of it is set aside.
func TestAHeadCutShortUnderAnotherIsNotTheEnd(t *testing.T) {
	p := newProbe(t)
	p.put(machineB, 2, p.k, p.p)
	// a's old window, opened on K, left after P was added there: it fails.
	p.put(machineA, 3, p.kp, renamed("Old", "a1"))
	// b went on after P with names alone.
	p.put(machineB, 4, p.kp, names("Carried"))
	e := p.end(machineA)
	kpn := slices.Concat(p.kp, names("Carried"))
	if e.c == nil || e.c.End().Sum != sumOf(kpn) || len(e.aside) != 1 || e.aside[0].End().Sum == sumOf(kpn) {
		t.Fatalf("%+v", e)
	}
}
