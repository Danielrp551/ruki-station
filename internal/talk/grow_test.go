package talk

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// at is a time Claude Code would write on a line, minutes after a morning.
func at(minute int) time.Time { return time.Date(2026, 12, 20, 10, minute, 0, 0, time.UTC) }

// age makes the file at p untouched for two minutes, as one closed a while.
func age(t *testing.T, p string) {
	t.Helper()
	then := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(p, then, then); err != nil {
		t.Fatal(err)
	}
}

// behind sets up one conversation that b has as a had it, and that a went on
// with: b's file is behind, closed, and nobody wrote it for two minutes.
func behind(t *testing.T) (a, b *machine, rel string, base []byte) {
	t.Helper()
	root := t.TempDir()
	a, b = newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel = project + "/" + conv + ".jsonl"
	base = slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
	write(t, a.path(rel), base)
	a.cut(t)
	write(t, b.path(rel), base)
	age(t, b.path(rel))
	b.cut(t)
	appendTo(t, a.path(rel), slices.Concat(stamped("user", "u2", "a1", at(2)), stamped("assistant", "a2", "u2", at(3))))
	a.cut(t)
	return a, b, rel, base
}

// What another machine said is added at the end of the file here, closed,
// with the bytes it has there; it is not sent back; and what this machine
// says next goes to the other the same way.
func TestWhatCameIsAddedAtTheEnd(t *testing.T) {
	a, b, rel, base := behind(t)
	r := b.runPlace(t)
	if r.Added != 1 || r.AddedBytes != int64(len(read(t, a.path(rel)))-len(base)) || len(r.NotAdded) != 0 || r.Behind != 0 || r.Alike != 1 {
		t.Fatalf("%+v", r)
	}
	if got := read(t, b.path(rel)); !bytes.Equal(got, read(t, a.path(rel))) {
		t.Fatalf("the file here is %q", got)
	}
	if info, err := os.Stat(b.path(rel)); err != nil || !info.ModTime().Equal(at(3)) {
		t.Fatalf("its time is not its last line's: %v %v", info.ModTime(), err)
	}
	if _, err := os.Stat(filepath.Join(b.home, "writing.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the notes stay after the writing: %v", err)
	}
	if cr := b.cut(t); cr.Pieces != 0 {
		t.Fatalf("what was added was sent back: %+v", cr)
	}
	if r := b.runPlace(t); r.Alike != 1 || r.Added != 0 {
		t.Fatalf("the next turn: %+v", r)
	}
	// This machine goes on from what came; the other adds it, and checks it.
	appendTo(t, b.path(rel), stamped("user", "u3", "a2", at(4)))
	age(t, b.path(rel))
	if cr := b.cut(t); cr.Pieces != 1 {
		t.Fatalf("%+v", cr)
	}
	age(t, a.path(rel))
	a.cut(t)
	if r := a.runPlace(t); r.Added != 1 || r.ChainChecks != 1 || len(r.ChainFails) != 0 {
		t.Fatalf("back on the first machine: %+v", r)
	}
	if !bytes.Equal(read(t, a.path(rel)), read(t, b.path(rel))) {
		t.Fatal("the two machines' files are not alike")
	}
}

// Placing off, nothing is added.
func TestNothingIsAddedWithPlacingOff(t *testing.T) {
	_, b, rel, base := behind(t)
	if r := b.runShadow(t); r.Added != 0 || r.Behind != 1 {
		t.Fatalf("%+v", r)
	}
	if got := read(t, b.path(rel)); !bytes.Equal(got, base) {
		t.Fatal("added with placing off")
	}
}

// Each condition alone keeps the file as it is (research 73, conditions 1
// to 5), and says why.
func TestEachConditionAloneRefusesTheWrite(t *testing.T) {
	cases := []struct {
		name string
		// set breaks one condition; it returns the shadow to run.
		set func(t *testing.T, a, b *machine, rel string) Shadow
		why string
	}{
		{"open here", func(t *testing.T, a, b *machine, rel string) Shadow { return b.placer(conv) }, whyOpen},
		{"open in the last two minutes", func(t *testing.T, a, b *machine, rel string) Shadow {
			if _, err := b.placer(conv).Run(); err != nil {
				t.Fatal(err)
			}
			return b.placer()
		}, whyLately},
		{"open two looks before, in the last two minutes", func(t *testing.T, a, b *machine, rel string) Shadow {
			for _, open := range [][]string{{conv}, nil} {
				if _, err := b.placer(open...).Run(); err != nil {
					t.Fatal(err)
				}
			}
			return b.placer()
		}, whyLately},
		{"opened right before the file is opened", func(t *testing.T, a, b *machine, rel string) Shadow {
			s := b.placer()
			looks := 0
			s.Open = func() (map[string]bool, error) {
				looks++
				if looks > 1 {
					return map[string]bool{conv: true}, nil
				}
				return map[string]bool{}, nil
			}
			return s
		}, whyOpen},
		{"in doubt", func(t *testing.T, a, b *machine, rel string) Shadow {
			s := b.placer()
			s.Open = func() (map[string]bool, error) { return nil, errors.New("a registration does not read") }
			return s
		}, whyDoubt},
		{"in doubt at the turn before", func(t *testing.T, a, b *machine, rel string) Shadow {
			s := b.placer()
			s.Open = func() (map[string]bool, error) { return nil, errors.New("a registration does not read") }
			if _, err := s.Run(); err != nil {
				t.Fatal(err)
			}
			return b.placer()
		}, whyDoubt},
		{"written in the last minute", func(t *testing.T, a, b *machine, rel string) Shadow {
			now := time.Now()
			if err := os.Chtimes(b.path(rel), now, now); err != nil {
				t.Fatal(err)
			}
			b.cut(t)
			return b.placer()
		}, whyTouched},
		{"two ends", func(t *testing.T, a, b *machine, rel string) Shadow {
			c := newMachine(t, "cccccccccccccccccccccccccccccccc", a.root)
			write(t, c.path(rel), slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)), stamped("user", "uc", "a1", at(5))))
			c.cut(t)
			return b.placer()
		}, whyEnds},
		{"its end in the middle of a line", func(t *testing.T, a, b *machine, rel string) Shadow {
			appendTo(t, a.path(rel), bytes.Repeat([]byte("z"), MaxPiece+10))
			a.cut(t)
			return b.placer()
		}, whyMidLine},
		{"a piece that fails the chain check, a message", func(t *testing.T, a, b *machine, rel string) Shadow {
			missed(t, a, b, rel, stamped("user", "m1", "a1", at(9)))
			return b.placer()
		}, whyChain},
		{"a piece that fails the chain check, a chain begun anew", func(t *testing.T, a, b *machine, rel string) Shadow {
			missed(t, a, b, rel, stamped("user", "m0", "", at(9)))
			return b.placer()
		}, whyChain},
		{"a piece that fails the chain check, a last prompt on another branch", func(t *testing.T, a, b *machine, rel string) Shadow {
			// Something said with it: alone, a silent tail that fails is set
			// aside on its machine (15b2a).
			missed(t, a, b, rel, slices.Concat(talkLine("leaf", "", "a2", ""), stamped("user", "n9", "uc", at(9))), rewound()...)
			return b.placer()
		}, whyChain},
		{"the disk at its floor", func(t *testing.T, a, b *machine, rel string) Shadow {
			s := b.placer()
			s.Free = func(string) (uint64, error) { return 1 << 30, nil }
			s.Floor = 1 << 30
			return s
		}, whyNoRoom},
		{"past the turn's eighth minute", func(t *testing.T, a, b *machine, rel string) Shadow {
			s := b.placer()
			s.WriteUntil = time.Now().Add(-time.Second)
			return s
		}, whyLate},
		{"a writing waits in it", func(t *testing.T, a, b *machine, rel string) Shadow {
			if err := (notes{Files: []note{{File: rel}}}).save(filepath.Join(b.home, "writing.json")); err != nil {
				t.Fatal(err)
			}
			return b.placer()
		}, whyNoted},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, b, rel, _ := behind(t)
			s := c.set(t, a, b, rel)
			before := read(t, b.path(rel))
			r, err := s.Run()
			if err != nil {
				t.Fatal(err)
			}
			if r.Added != 0 || r.NotAdded[c.why] != 1 {
				t.Fatalf("want %q: %+v", c.why, r)
			}
			if got := read(t, b.path(rel)); !bytes.Equal(got, before) {
				t.Fatalf("written into: %q", got)
			}
		})
	}
}

// missed makes the first machine miss what the second said: b takes what a
// said and goes on (ub, then more); what b said comes to a's file, and a's
// Claude Code, which had read it before, writes next.
func missed(t *testing.T, a, b *machine, rel string, next []byte, more ...[]byte) {
	t.Helper()
	if r := b.runPlace(t); r.Added != 1 {
		t.Fatalf("b did not take what a said: %+v", r)
	}
	appendTo(t, b.path(rel), slices.Concat(append([][]byte{stamped("user", "ub", "a2", at(6))}, more...)...))
	age(t, b.path(rel))
	b.cut(t)
	age(t, a.path(rel))
	a.cut(t)
	if r := a.runPlace(t); r.Added != 1 {
		t.Fatalf("a did not take what b said: %+v", r)
	}
	appendTo(t, a.path(rel), next)
	a.cut(t)
}

// rewound is what b says after ub when it goes back to a1 (a /rewind): u2,
// a2 and ub are then a branch apart from the end, uc.
func rewound() [][]byte {
	return [][]byte{stamped("user", "rw", "a1", at(7)), stamped("assistant", "uc", "rw", at(8))}
}

// A last prompt's line that names the end, a line before it on its chain, a
// line later in its own piece, a line no piece has, or that comes after the
// first message, hides nothing (the lab, x10 to x12): it is added.
func TestLastPromptsThatHideNothingAreAdded(t *testing.T) {
	for name, next := range map[string][]byte{
		"a line before the end":                   talkLine("leaf", "", "a1", ""),
		"the end":                                 talkLine("leaf", "", "uc", ""),
		"a line later in its piece":               slices.Concat(talkLine("leaf", "", "n9", ""), stamped("user", "n9", "uc", at(9))),
		"a line no piece has":                     talkLine("leaf", "", "nowhere", ""),
		"another branch, after its first message": slices.Concat(stamped("user", "n9", "uc", at(9)), talkLine("leaf", "", "a2", "")),
	} {
		t.Run(name, func(t *testing.T) {
			a, b, rel, _ := behind(t)
			missed(t, a, b, rel, next, rewound()...)
			r := b.runPlace(t)
			if r.Added != 1 || len(r.ChainFails) != 0 || r.ChainChecks == 0 {
				t.Fatalf("%+v", r)
			}
			if !bytes.Equal(read(t, a.path(rel)), read(t, b.path(rel))) {
				t.Fatal("not alike")
			}
		})
	}
}

// What a's Claude Code wrote naming an older end than what b said hides it:
// b never adds it, and says it with the conversation's title (73, the rule).
func TestAMissIsNotAddedAndIsSaidWithItsTitle(t *testing.T) {
	a, b, rel, _ := behind(t)
	appendTo(t, a.path(rel), talkLine("title", "Plans for the trip", "", ""))
	a.cut(t)
	missed(t, a, b, rel, stamped("user", "m1", "a2", at(9)))
	before := read(t, b.path(rel))
	r := b.runPlace(t)
	if r.NotAdded[whyChain] != 1 || len(r.ChainFails) != 1 || !strings.Contains(r.ChainFails[0], "Plans for the trip") {
		t.Fatalf("%+v", r)
	}
	if !bytes.Equal(read(t, b.path(rel)), before) {
		t.Fatal("added what hides this machine's words")
	}
	// Kept by its digests: said again, and nothing read for it.
	m := loadMemo(filepath.Join(b.home, "found.json"))
	if len(m.Chains) == 0 {
		t.Fatal("the chain check's answers are not kept")
	}
	if r := b.runPlace(t); len(r.ChainFails) != 1 {
		t.Fatalf("not said again: %+v", r)
	}
}

// At each step where somebody may write, the file is left as it is, or the
// writing is told and the cutter's state set so that the other machine never
// adds what hides its own words (73, the writing, step 4; 74, 3).
func TestAWriterBeforeTheHandleIsOpenedRefusesTheWrite(t *testing.T) {
	for _, change := range []string{"grew", "another file", "its last bytes", "its time"} {
		t.Run(change, func(t *testing.T) {
			_, b, rel, base := behind(t)
			s := b.placer()
			p := b.path(rel)
			s.testHook = func(step, path string) {
				if step != "open" {
					return
				}
				info, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				switch change {
				case "grew":
					appendTo(t, p, stamped("user", "x1", "a1", at(8)))
				case "another file":
					write(t, p+".new", base)
					if err := os.Rename(p+".new", p); err != nil {
						t.Fatal(err)
					}
				case "its last bytes":
					other := bytes.Replace(base, []byte("hello u1"), []byte("HELLO u1"), 1)
					f, err := os.OpenFile(p, os.O_WRONLY, 0)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := f.WriteAt(other, 0); err != nil {
						t.Fatal(err)
					}
					_ = f.Close()
				case "its time":
					info = nil
				}
				when := time.Now().Add(-time.Minute)
				if info != nil {
					when = info.ModTime()
				}
				if err := os.Chtimes(p, when, when); err != nil {
					t.Fatal(err)
				}
			}
			before := read(t, b.path(rel))
			r, err := s.Run()
			if err != nil {
				t.Fatal(err)
			}
			if r.Added != 0 || r.NotAdded[whyChanged] != 1 {
				t.Fatalf("%+v", r)
			}
			if change != "grew" && change != "its last bytes" && !bytes.Equal(read(t, p), before) {
				t.Fatal("written into")
			}
			if change == "grew" && bytes.Count(read(t, p), []byte("\n")) != 3 {
				t.Fatalf("written into: %q", read(t, p))
			}
		})
	}
}

// Somebody adds between the handle's checks and the write: the range written
// is not ours. The cutter's state stays; the next cut sends what is there, two
// ends, and the other machine keeps its own.
func TestAWriterBeforeTheWriteIsTold(t *testing.T) {
	a, b, rel, _ := behind(t)
	s := b.placer()
	s.testHook = func(step, path string) {
		if step == "checked" {
			appendTo(t, path, stamped("user", "c1", "a1", at(8)))
		}
	}
	r, err := s.Run()
	if err != nil || r.Added != 0 || len(r.MetAnother) != 1 || !strings.Contains(r.MetAnother[0], "two ends") {
		t.Fatalf("%+v %v", r, err)
	}
	cut, _ := LoadState(filepath.Join(b.home, "cut.json"))
	if cut.Files[rel].Size != int64(len(stamped("user", "u1", "", at(0)))+len(stamped("assistant", "a1", "u1", at(1)))) {
		t.Fatalf("the cutter's state moved: %+v", cut.Files[rel])
	}
	age(t, b.path(rel))
	if cr := b.cut(t); cr.Pieces != 1 {
		t.Fatalf("what is there is not sent: %+v", cr)
	}
	mine := read(t, a.path(rel))
	age(t, a.path(rel))
	a.cut(t)
	ar := a.runPlace(t)
	if ar.Added != 0 || !bytes.Equal(read(t, a.path(rel)), mine) {
		t.Fatalf("the other machine wrote into its own: %+v", ar)
	}
}

// Somebody adds right after the write, naming the old end (a Claude Code that
// read before): the cutter's state is set at the group's end anyway, so that
// only their line is cut, after the other machine's piece, where the chain
// check sees it; the other machine never adds it (74, 3).
func TestAWriterAfterTheWriteIsCutApartAndCaught(t *testing.T) {
	a, b, rel, _ := behind(t)
	s := b.placer()
	late := stamped("user", "c1", "a1", at(8))
	s.testHook = func(step, path string) {
		if step == "written" {
			appendTo(t, path, late)
		}
	}
	r, err := s.Run()
	if err != nil || r.Added != 1 || len(r.MetAnother) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	age(t, b.path(rel))
	cr := b.cut(t)
	if cr.Pieces != 1 || cr.Bytes != int64(len(late)) {
		t.Fatalf("not only their line was cut: %+v", cr)
	}
	mine := read(t, a.path(rel))
	age(t, a.path(rel))
	a.cut(t)
	ar := a.runPlace(t)
	if ar.Added != 0 || ar.NotAdded[whyChain] != 1 || len(ar.ChainFails) != 1 {
		t.Fatalf("%+v", ar)
	}
	if !bytes.Equal(read(t, a.path(rel)), mine) {
		t.Fatal("the other machine added what hides its own words")
	}
}

// A conversation found open right after it was written may have been read
// before (T17): it is said.
func TestOneOpenedAsItWasWrittenIsSaid(t *testing.T) {
	_, b, _, _ := behind(t)
	s := b.placer()
	opened := false
	s.Open = func() (map[string]bool, error) {
		if opened {
			return map[string]bool{strings.ToUpper(conv): true}, nil
		}
		return map[string]bool{}, nil
	}
	s.testHook = func(step, _ string) {
		if step == "written" {
			opened = true
		}
	}
	r, err := s.Run()
	if err != nil || r.Added != 1 || len(r.MayHaveBeenOpened) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
}

// stopTurn is a turn stopped hard.
type stopTurn struct{}

// cutAt runs s and stops it hard at step, as a turn killed there.
func cutAt(t *testing.T, s Shadow, step string) {
	t.Helper()
	s.testHook = func(at, _ string) {
		if at == step {
			panic(stopTurn{})
		}
	}
	defer func() {
		if v := recover(); v != nil {
			if _, ok := v.(stopTurn); !ok {
				panic(v)
			}
		}
	}()
	_, _ = s.Run()
	t.Fatalf("the turn was not stopped at %s", step)
}

func (m *machine) forward(t *testing.T) ForwardReport {
	t.Helper()
	r, err := m.placer().Forward()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range r.Problems {
		t.Errorf("forward on %s: %s", m.id[:1], p)
	}
	return r
}

// A turn stopped at each step of the writing, then the next turn: it goes
// forward, or leaves the file as it is; it cuts back only its own bytes or
// zeros; and the cutter never sends what was added as this machine's.
func TestATurnStoppedAtEachStepGoesForward(t *testing.T) {
	added := func(a *machine, rel string, base []byte) []byte { return read(t, a.path(rel))[len(base):] }

	t.Run("noted, nothing written", func(t *testing.T) {
		a, b, rel, base := behind(t)
		cutAt(t, b.placer(), "checked")
		// The cutter leaves a file with a note alone.
		appendTo(t, b.path(rel), stamped("user", "x1", "a1", at(8)))
		if cr := b.cut(t); cr.Pieces != 0 || len(cr.Noted) != 1 {
			t.Fatalf("%+v", cr)
		}
		write(t, b.path(rel), base)
		age(t, b.path(rel))
		if fr := b.forward(t); len(fr.Dropped) != 1 || !strings.Contains(fr.Dropped[0], "nothing was added") {
			t.Fatalf("%+v", fr)
		}
		b.cut(t)
		if r := b.runPlace(t); r.Added != 1 || !bytes.Equal(read(t, b.path(rel)), read(t, a.path(rel))) {
			t.Fatalf("%+v", r)
		}
	})
	for _, left := range []string{"half of it", "zeros", "half of it, then zeros"} {
		t.Run(left, func(t *testing.T) {
			a, b, rel, base := behind(t)
			cutAt(t, b.placer(), "checked")
			more := added(a, rel, base)
			switch left {
			case "half of it":
				appendTo(t, b.path(rel), more[:len(more)/2])
			case "zeros":
				appendTo(t, b.path(rel), make([]byte, len(more)))
			default:
				appendTo(t, b.path(rel), slices.Concat(more[:10], make([]byte, 20)))
			}
			// Written a moment ago: it waits.
			if fr := b.forward(t); len(fr.Waiting) != 1 || !strings.Contains(fr.Waiting[0], whyTouched) {
				t.Fatalf("%+v", fr)
			}
			age(t, b.path(rel))
			if fr := b.forward(t); len(fr.CutBack) != 1 {
				t.Fatalf("%+v", fr)
			}
			if !bytes.Equal(read(t, b.path(rel)), base) {
				t.Fatalf("not cut back to its old end: %q", read(t, b.path(rel)))
			}
			if cr := b.cut(t); cr.Pieces != 0 {
				t.Fatalf("this program's bytes were sent: %+v", cr)
			}
			age(t, b.path(rel))
			b.cut(t)
			if r := b.runPlace(t); r.Added != 1 || !bytes.Equal(read(t, b.path(rel)), read(t, a.path(rel))) {
				t.Fatalf("%+v", r)
			}
		})
	}
	t.Run("written, nothing remembered", func(t *testing.T) {
		a, b, rel, _ := behind(t)
		cutAt(t, b.placer(), "written")
		if fr := b.forward(t); len(fr.Finished) != 1 {
			t.Fatalf("%+v", fr)
		}
		if cr := b.cut(t); cr.Pieces != 0 {
			t.Fatalf("what was added was sent: %+v", cr)
		}
		if !bytes.Equal(read(t, b.path(rel)), read(t, a.path(rel))) {
			t.Fatal("not as the group's")
		}
		if info, err := os.Stat(b.path(rel)); err != nil || !info.ModTime().Equal(at(3)) {
			t.Fatalf("its time: %v %v", info.ModTime(), err)
		}
		if r := b.runPlace(t); r.Alike != 1 {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("remembered, the notes left", func(t *testing.T) {
		_, b, _, _ := behind(t)
		var kept []byte
		s := b.placer()
		s.testHook = func(step, _ string) {
			if step == "checked" {
				kept = read(t, filepath.Join(b.home, "writing.json"))
			}
		}
		if _, err := s.Run(); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(b.home, "writing.json"), kept)
		if fr := b.forward(t); len(fr.Kept) != 1 {
			t.Fatalf("%+v", fr)
		}
		if _, err := os.Stat(filepath.Join(b.home, "writing.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("the notes stay")
		}
	})
	t.Run("anything else", func(t *testing.T) {
		a, b, rel, base := behind(t)
		cutAt(t, b.placer(), "checked")
		more := added(a, rel, base)
		other := slices.Concat(more[:10], []byte("Claude Code's own\n"))
		appendTo(t, b.path(rel), other)
		age(t, b.path(rel))
		if fr := b.forward(t); len(fr.Dropped) != 1 || len(fr.CutBack) != 0 {
			t.Fatalf("%+v", fr)
		}
		if !bytes.Equal(read(t, b.path(rel)), slices.Concat(base, other)) {
			t.Fatal("cut back what is not its own")
		}
	})
	t.Run("longer than meant, of zeros", func(t *testing.T) {
		a, b, rel, base := behind(t)
		cutAt(t, b.placer(), "checked")
		appendTo(t, b.path(rel), make([]byte, len(added(a, rel, base))+5))
		age(t, b.path(rel))
		if fr := b.forward(t); len(fr.Dropped) != 1 || len(fr.CutBack) != 0 {
			t.Fatalf("%+v", fr)
		}
	})
	t.Run("open: it waits", func(t *testing.T) {
		a, b, rel, base := behind(t)
		cutAt(t, b.placer(), "checked")
		appendTo(t, b.path(rel), added(a, rel, base)[:7])
		age(t, b.path(rel))
		s := b.placer(conv)
		fr, err := s.Forward()
		if err != nil || len(fr.Waiting) != 1 || !strings.Contains(fr.Waiting[0], whyOpen) {
			t.Fatalf("%+v %v", fr, err)
		}
		if len(read(t, b.path(rel))) != len(base)+7 {
			t.Fatal("cut back while open")
		}
	})
}
