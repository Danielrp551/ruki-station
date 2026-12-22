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

// The name lines (research 76; the owner's D15b2-2): a name given in an old
// window whose end is set aside is carried by the machine where the
// conversation went on, once it is closed there, unless a name was given
// there since they parted.

// A name given in the old window is carried once by the other machine, as a
// piece of its own after its own; it passes the chain check there, and comes
// back to the first machine, which adds it as it adds anything.
func TestTheNameGivenIsCarriedOnceAndPassesTheChainCheck(t *testing.T) {
	for _, first := range []string{"set aside first", "carried first"} {
		t.Run(first, func(t *testing.T) {
			a, b, rel, _, p := oldWindow(t, renamed("Old window", "a1"))
			if first == "set aside first" {
				if r := a.runPlace(t); r.SetAside != 1 {
					t.Fatalf("%+v", r)
				}
			}
			r := b.runPlace(t)
			if len(r.NamesCarried) != 1 || !strings.Contains(r.NamesCarried[0], `"Old window"`) || r.Added != 0 {
				t.Fatalf("%+v", r)
			}
			if got := read(t, b.path(rel)); !bytes.HasSuffix(got, names("Old window")) || !bytes.Contains(got, p) {
				t.Fatalf("the names are not at its end: %q", got)
			}
			if _, err := os.Stat(filepath.Join(b.home, "writing.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("the note stays")
			}
			// Cut as this machine's own.
			age(t, b.path(rel))
			if cr := b.cut(t); cr.Pieces != 1 || cr.Bytes != int64(len(names("Old window"))) {
				t.Fatalf("%+v", cr)
			}
			if r := b.runPlace(t); len(r.NamesCarried) != 0 || r.Alike != 1 {
				t.Fatalf("carried again: %+v", r)
			}
			if first == "carried first" {
				if r := a.runPlace(t); r.SetAside != 1 {
					t.Fatalf("%+v", r)
				}
			} else if r := a.runPlace(t); r.Added != 1 || len(r.ChainFails) != 0 {
				t.Fatalf("%+v", r)
			}
			if !bytes.Equal(read(t, a.path(rel)), read(t, b.path(rel))) {
				t.Fatal("not alike")
			}
			for _, m := range []*machine{a, b} {
				if got := readLinks(read(t, m.path(rel)), false).Title; got != "Old window" {
					t.Fatalf("on %s the name is %q", m.id[:1], got)
				}
			}
			if r := a.runPlace(t); len(r.NamesCarried) != 0 || r.Alike != 1 || len(r.ChainFails) != 0 {
				t.Fatalf("%+v", r)
			}
		})
	}
}

// A name given where the conversation went on, since the two parted, is kept:
// the old window's is not carried over it.
func TestANameGivenSinceIsKept(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
	write(t, a.path(rel), base)
	a.cut(t)
	write(t, b.path(rel), base)
	age(t, b.path(rel))
	b.cut(t)
	appendTo(t, b.path(rel), slices.Concat(stamped("user", "u2", "a1", at(2)), names("Its own name")))
	age(t, b.path(rel))
	b.cut(t)
	appendTo(t, a.path(rel), renamed("Old window", "a1"))
	age(t, a.path(rel))
	a.cut(t)
	if r := b.runPlace(t); len(r.NamesCarried) != 0 {
		t.Fatalf("%+v", r)
	}
	if r := a.runPlace(t); r.SetAside != 1 || readLinks(read(t, a.path(rel)), false).Title != "Its own name" {
		t.Fatalf("%+v", r)
	}
}

// Of two ends set aside that gave a name, the name carried is the one given
// last: by the piece that holds it, not by what came after it.
func TestTheNameCarriedIsTheOneGivenLast(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(stamped("user", "u1", "", at(0)), stamped("assistant", "a1", "u1", at(1)))
	write(t, a.path(rel), base)
	a.cut(t)
	write(t, b.path(rel), base)
	age(t, b.path(rel))
	b.cut(t)
	appendTo(t, b.path(rel), stamped("user", "u2", "a1", at(2)))
	age(t, b.path(rel))
	b.cut(t)
	// Two old windows of a's: X named at 10, then left at 30; Y named at 20.
	said(t, root, rel, machineA, 10, base, names("X"))
	said(t, root, rel, machineA, 30, slices.Concat(base, names("X")), leaving())
	said(t, root, rel, machineA, 20, base, names("Y"))
	r := b.runPlace(t)
	if len(r.NamesCarried) != 1 || !strings.Contains(r.NamesCarried[0], `"Y"`) {
		t.Fatalf("%+v", r)
	}
}

// Each condition alone keeps the names from being carried now, and says why;
// the machine that did not go on never carries them.
func TestEachConditionAloneWaitsToCarryTheNames(t *testing.T) {
	cases := []struct {
		name string
		set  func(t *testing.T, b *machine, rel string) Shadow
		why  string
	}{
		{"open here", func(t *testing.T, b *machine, rel string) Shadow { return b.placer(conv) }, whyOpen},
		{"in doubt", func(t *testing.T, b *machine, rel string) Shadow {
			s := b.placer()
			s.Open = func() (map[string]bool, error) { return nil, errors.New("a registration does not read") }
			return s
		}, whyDoubt},
		{"opened right before it is opened", func(t *testing.T, b *machine, rel string) Shadow {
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
		{"written in the last minute", func(t *testing.T, b *machine, rel string) Shadow {
			now := time.Now()
			if err := os.Chtimes(b.path(rel), now, now); err != nil {
				t.Fatal(err)
			}
			b.cut(t)
			return b.placer()
		}, whyTouched},
		{"a writing waits in it", func(t *testing.T, b *machine, rel string) Shadow {
			if err := (notes{Files: []note{{File: rel}}}).save(filepath.Join(b.home, "writing.json")); err != nil {
				t.Fatal(err)
			}
			return b.placer()
		}, whyNoted},
		{"the disk at its floor", func(t *testing.T, b *machine, rel string) Shadow {
			s := b.placer()
			s.Free = func(string) (uint64, error) { return 1 << 30, nil }
			s.Floor = 1 << 30
			return s
		}, whyNoRoom},
		{"past the turn's eighth minute", func(t *testing.T, b *machine, rel string) Shadow {
			s := b.placer()
			s.WriteUntil = time.Now().Add(-time.Second)
			return s
		}, whyLate},
		{"somebody wrote as it was opened", func(t *testing.T, b *machine, rel string) Shadow {
			s := b.placer()
			s.testHook = func(step, path string) {
				if step == "names-open" {
					appendTo(t, path, labLine("cost-state", nil))
				}
			}
			return s
		}, whyChanged},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, b, rel, _, _ := oldWindow(t, renamed("Old window", "a1"))
			if r := a.runPlace(t); r.SetAside != 1 || len(r.NamesCarried) != 0 {
				t.Fatalf("the machine that did not go on: %+v", r)
			}
			before := read(t, b.path(rel))
			r, err := c.set(t, b, rel).Run()
			if err != nil {
				t.Fatal(err)
			}
			if len(r.NamesCarried) != 0 || r.NotAdded[c.why] != 1 {
				t.Fatalf("want %q: %+v", c.why, r)
			}
			if got := read(t, b.path(rel)); c.why != whyChanged && !bytes.Equal(got, before) {
				t.Fatalf("written into: %q", got)
			}
		})
	}
}

// A turn stopped as the names were carried: written whole, the note goes and
// the cutter cuts them as this machine's; nothing written, the note goes and
// the next turn carries them; the start of them, or zeros, are cut back.
func TestATurnStoppedAsTheNamesWereCarriedGoesForward(t *testing.T) {
	for _, left := range []string{"nothing", "all", "half", "zeros"} {
		t.Run(left, func(t *testing.T) {
			_, b, rel, _, _ := oldWindow(t, renamed("Old window", "a1"))
			step := "names-checked"
			if left == "all" {
				step = "names-written"
			}
			cutAt(t, b.placer(), step)
			lines := names("Old window")
			switch left {
			case "half":
				appendTo(t, b.path(rel), lines[:len(lines)/2])
			case "zeros":
				appendTo(t, b.path(rel), make([]byte, 9))
			}
			if cr := b.cut(t); cr.Pieces != 0 || len(cr.Noted) != 1 {
				t.Fatalf("%+v", cr)
			}
			if left == "half" || left == "zeros" {
				if fr := b.forward(t); len(fr.Waiting) != 1 {
					t.Fatalf("%+v", fr)
				}
				age(t, b.path(rel))
			}
			fr := b.forward(t)
			switch left {
			case "all":
				if len(fr.Finished) != 1 {
					t.Fatalf("%+v", fr)
				}
			case "nothing":
				if len(fr.Dropped) != 1 {
					t.Fatalf("%+v", fr)
				}
			default:
				if len(fr.CutBack) != 1 {
					t.Fatalf("%+v", fr)
				}
			}
			age(t, b.path(rel))
			b.cut(t)
			r := b.runPlace(t)
			if want := map[bool]int{true: 1}[left != "all"]; len(r.NamesCarried) != want {
				t.Fatalf("%+v", r)
			}
			if got := read(t, b.path(rel)); !bytes.HasSuffix(got, lines) || bytes.Count(got, lines) != 1 || bytes.IndexByte(got, 0) >= 0 {
				t.Fatalf("%q", got)
			}
		})
	}
}
