package mcp

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// side is a side of a look, made of a word: each letter is another server, "-"
// none, and what follows tells of its key.
func side(word string) *Form {
	if word == "-" {
		return nil
	}
	f := &Form{Shape: word, Keys: map[string]string{}}
	switch {
	case strings.HasSuffix(word, "+open"):
		f.Shape, f.Open = strings.TrimSuffix(word, "+open"), true
	case strings.HasSuffix(word, "+old"):
		f.Keys["env K"] = Old
	}
	return f
}

// Every combination of what was last alike and of the two sides, each with the
// one thing that is done.
func TestTheTable(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		base, live, declared string
		what                 What
		why                  Why
	}{
		{"-", "-", "-", Nothing, ""},
		{"-", "-", "a", Write, ""},
		{"-", "-", "a+old", Wait, NoKeyYet},
		{"-", "a", "-", Capture, ""},
		{"-", "a+open", "-", Capture, ""},
		{"-", "a", "a", Remember, ""},
		{"-", "a+open", "a", Rewrite, ""},
		{"-", "a", "b", Wait, TwoOfOneName},
		{"-", "a", "b+old", Wait, NoKeyYet},
		{"a", "-", "-", Forget, ""},
		{"a", "-", "a", CaptureGone, ""},
		{"a", "-", "b", Wait, BothChanged},
		{"a", "a", "-", Remove, ""},
		{"a", "b", "-", Wait, BothChanged},
		{"a", "a", "a", Nothing, ""},
		{"a", "a+open", "a", Rewrite, ""},
		{"a", "b", "b", Remember, ""},
		{"a", "b+open", "b", Rewrite, ""},
		{"a", "a", "b", Write, ""},
		{"a", "a", "b+old", Wait, NoKeyYet},
		{"a", "b", "a", Capture, ""},
		{"a", "b+open", "a", Capture, ""},
		{"a", "b", "c", Wait, BothChanged},
		{"a", "b", "c+old", Wait, NoKeyYet},
		// The second of the two that were alike is what this build had of the
		// first: d was declared, and its file never had but a.
		{"d/a", "a", "d", Nothing, ""},
		{"d/a", "a", "a", Remember, ""},
		{"d/a", "d", "d", Remember, ""},
		{"d/a", "a", "b", Write, ""},
		{"d/a", "b", "d", Capture, ""},
		{"d/a", "d", "a", Wait, BothChanged},
		{"d/a", "-", "d", CaptureGone, ""},
		{"d/a", "-", "a", Wait, BothChanged},
		{"d/a", "a", "-", Remove, ""},
		{"d/a", "d", "-", Wait, BothChanged},
	} {
		l := Look{Name: "s", Live: side(c.live), Declared: side(c.declared)}
		if c.base != "-" {
			d, v, two := strings.Cut(c.base, "/")
			if !two {
				v = d
			}
			l.Base = &Base{Declared: d, Live: v}
		}
		if what, why := l.Decide(); what != c.what || why != c.why {
			t.Errorf("%s, %s, %s: %d %q, want %d %q", c.base, c.live, c.declared, what, why, c.what, c.why)
		}
		// With a conflict in the group, or a side that is left, nothing is done
		// whatever the rest is.
		for _, x := range []struct {
			l   Look
			why Why
		}{
			{Look{Base: l.Base, Live: l.Live, Conflict: true}, InConflict},
			{Look{Base: l.Base, Declared: l.Declared, LiveLeft: "x"}, LeftAsItIs},
			{Look{Base: l.Base, Live: l.Live, DeclaredLeft: "x"}, LeftAsItIs},
		} {
			if what, why := x.l.Decide(); what != Wait || why != x.why {
				t.Errorf("%+v: %d %q, want to wait: %q", x.l, what, why, x.why)
			}
		}
	}
}

// What holds whatever the sides are, over every combination of them all.
func TestWhatTheTableNeverDoes(t *testing.T) {
	t.Parallel()
	sides := []string{"-", "a", "b", "c"}
	bases := []*Base{nil}
	for _, d := range sides[1:] {
		for _, v := range sides[1:] {
			bases = append(bases, &Base{Declared: d, Live: v})
		}
	}
	n := 0
	for _, b := range bases {
		for _, live := range sides {
			for _, dec := range sides {
				for bits := range 1 << 7 {
					is := func(i int) bool { return bits>>i&1 == 1 }
					l := Look{Name: "s", Base: b, Live: side(live), Declared: side(dec), KeyAway: is(0) && dec != "-", LiveElsewhere: is(1) && live != "-", DeclaredElsewhere: is(2) && dec != "-", Replaced: is(3), LiveAway: is(6) && live != "-"}
					if l.Live != nil {
						l.Live.Open = is(4)
					}
					if l.Declared != nil && is(5) {
						l.Declared.Keys = map[string]string{"env K": Old}
					}
					n++
					what, why := l.Decide()
					bad := func(rule string) { t.Errorf("%s: base %+v, %s, %s, %06b: %d %q", rule, b, live, dec, bits, what, why) }
					if (what == Wait) != (why != "") {
						bad("what waits has a reason, and nothing else has")
					}
					switch what {
					case Write:
						if l.Declared == nil || l.KeyAway || l.DeclaredElsewhere || l.Declared.Has(Old) {
							bad("written with no key, or to another place")
						}
						if l.Live != nil && (b == nil || live != b.Live) {
							bad("written over what nobody saw")
						}
					case Remove:
						if l.Declared != nil || b == nil || live != b.Live {
							bad("removed, and the group has it, or it is not what was alike")
						}
					case Capture:
						if l.Live == nil || l.LiveElsewhere || l.LiveAway || l.Replaced || l.Declared != nil && (b == nil || dec != b.Declared) {
							bad("captured over what the group has changed, or a key for another place")
						}
					case CaptureGone:
						if l.Live != nil || b == nil || dec != b.Declared {
							bad("captured as gone, and it is here, or the group changed it")
						}
					case Forget:
						if l.Live != nil || l.Declared != nil {
							bad("forgotten, and one side has it")
						}
					case Nothing, Remember, Rewrite:
						if l.Live != nil && (l.LiveElsewhere || l.LiveAway) {
							bad("alike, with a key that is for another place, or that is not here")
						}
						if live != dec && (b == nil || live != b.Live || dec != b.Declared) {
							bad("alike, and they are not")
						}
						if (what == Rewrite) != (l.Live != nil && l.Live.Open) {
							bad("a key in the open is written again, and nothing else is")
						}
					case Wait:
						if l.Live == nil && l.Declared == nil {
							bad("waits for nothing")
						}
					}
				}
			}
		}
	}
	if n != 10*4*4*128 {
		t.Errorf("%d combinations", n)
	}
}

func steps(what string, again bool, looks ...Look) string {
	var out []string
	for i := range looks {
		if looks[i].Name == "" {
			looks[i].Name = fmt.Sprintf("s%d", i)
		}
	}
	for _, s := range Plan(looks, again) {
		out = append(out, fmt.Sprintf("%s:%d:%s", s.Name, s.What, s.Why))
	}
	return what + " " + strings.Join(out, ", ")
}

// What comes in numbers, or from a file that was made again, is not taken for
// the owner's.
func TestTheGuards(t *testing.T) {
	t.Parallel()
	a := &Base{Declared: "a", Live: "a"}
	gone := Look{Base: a, Declared: side("a")}
	same := Look{Base: a, Live: side("a"), Declared: side("a")}
	changed := Look{Base: a, Live: side("b"), Declared: side("a")}
	back := changed
	back.Seen = true
	added := Look{Live: side("b")}
	write := Look{Declared: side("b")}
	left := Look{LiveLeft: "x"}
	asked := func(l Look, why Why) Look { l.Asked = why; return l }
	at := func(i int, w What, why Why) string { return fmt.Sprintf("s%d:%d:%s", i, w, why) }
	for _, c := range []struct {
		name  string
		again bool
		looks []Look
		want  []string
	}{
		{"one of several", false, []Look{gone, same}, []string{at(0, CaptureGone, ""), at(1, Nothing, "")}},
		{"two of several", false, []Look{gone, same, gone}, []string{at(0, Wait, Several), at(1, Nothing, ""), at(2, Wait, Several)}},
		{"one left of several", false, []Look{asked(gone, Several), same}, []string{at(0, Wait, Several), at(1, Nothing, "")}},
		{"one that is back", false, []Look{asked(same, Several), gone}, []string{at(0, Nothing, ""), at(1, CaptureGone, "")}},
		{"one left that went back", false, []Look{asked(back, WentBack), same}, []string{at(0, Wait, WentBack), at(1, Nothing, "")}},
		{"one that is another since", false, []Look{asked(changed, WentBack), asked(gone, WentBack)}, []string{at(0, Capture, ""), at(1, CaptureGone, "")}},
		{"the only one", false, []Look{gone}, []string{at(0, Wait, Several)}},
		{"the only one that is not left", false, []Look{gone, left}, []string{at(0, CaptureGone, ""), at(1, Wait, LeftAsItIs)}},
		{"two changed", false, []Look{changed, changed}, []string{at(0, Capture, ""), at(1, Capture, "")}},
		{"one that went back", false, []Look{back, changed}, []string{at(0, Capture, ""), at(1, Capture, "")}},
		{"two that went back", false, []Look{back, changed, back}, []string{at(0, Wait, WentBack), at(1, Capture, ""), at(2, Wait, WentBack)}},
		{"made again, with none", true, []Look{gone, gone}, []string{at(0, Wait, MadeAgain), at(1, Wait, MadeAgain)}},
		{"made again, with some", true, []Look{added, changed, same, gone, write}, []string{at(0, Wait, MadeAgain), at(1, Wait, MadeAgain), at(2, Nothing, ""), at(3, Wait, MadeAgain), at(4, Write, "")}},
	} {
		if got, want := steps(c.name, c.again, slices.Clone(c.looks)...), c.name+" "+strings.Join(c.want, ", "); got != want {
			t.Errorf("%s\nwant %s", got, want)
		}
	}
}

// An answer is for what was shown: the code changes with either side, with the
// reason, and with the profile.
func TestTheCodeOfWhatWaits(t *testing.T) {
	t.Parallel()
	s := Step{Look: Look{Name: "s", Live: side("a"), Declared: side("b")}, What: Wait, Why: TwoOfOneName}
	first := s.Code("work")
	if len(first) != 8 || s.Code("work") != first {
		t.Errorf("%q", first)
	}
	seen := map[string]string{first: "the first"}
	for name, c := range map[string]struct {
		s       Step
		profile string
	}{
		"another profile":       {s, "default"},
		"another name":          {Step{Look: Look{Name: "r", Live: s.Live, Declared: s.Declared}, Why: s.Why}, "work"},
		"another reason":        {Step{Look: s.Look, Why: BothChanged}, "work"},
		"another here":          {Step{Look: Look{Name: "s", Live: side("c"), Declared: s.Declared}, Why: s.Why}, "work"},
		"another declared":      {Step{Look: Look{Name: "s", Live: s.Live, Declared: side("c")}, Why: s.Why}, "work"},
		"the two the other way": {Step{Look: Look{Name: "s", Live: s.Declared, Declared: s.Live}, Why: s.Why}, "work"},
		"none declared":         {Step{Look: Look{Name: "s", Live: s.Live}, Why: s.Why}, "work"},
		"one that is left":      {Step{Look: Look{Name: "s", LiveLeft: "a", Declared: s.Declared}, Why: s.Why}, "work"},
	} {
		code := c.s.Code(c.profile)
		if other, ok := seen[code]; ok {
			t.Errorf("%s has the code of %s", name, other)
		}
		seen[code] = name
	}
}

// Which field has a key in the open is part of what is shown.
func TestTheCodeTellsWhichKeyIsOpen(t *testing.T) {
	t.Parallel()
	open := func(fields ...string) Step {
		f := Form{Shape: "a", values: map[string]*string{}}
		for _, name := range fields {
			f.values[name] = new(string)
		}
		return Step{Look: Look{Name: "s", Live: &f}, Why: TwoOfOneName}
	}
	none, one, two := open().Code("work"), open("env K").Code("work"), open("env K", "env L").Code("work")
	if none == one || one == two || one != open("env K").Code("work") {
		t.Errorf("%s, %s, %s", none, one, two)
	}
}
