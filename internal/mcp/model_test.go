package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
)

// world is two machines and an owner who does things on them at any moment:
// turns are cut, and what one did comes to the other sooner or later.
type world struct {
	t   *testing.T
	r   *rand.Rand
	g   *group
	m   []*pc
	log []string
	// given is the value that each server was last given, by name, and every
	// value there was.
	given  map[string]string
	values []string
}

func (w *world) say(format string, a ...any) { w.log = append(w.log, fmt.Sprintf(format, a...)) }

func (w *world) fail(format string, a ...any) {
	w.t.Helper()
	w.t.Fatalf("%s\nafter:\n  %s", fmt.Sprintf(format, a...), strings.Join(w.log, "\n  "))
}

// entry is a server for name, with a key of its own or with none.
func (w *world) entry(name string) (entry, key string) {
	n := w.r.IntN(3)
	if w.r.IntN(2) == 0 {
		key = fmt.Sprintf("%s-%d", value, len(w.values))
		w.values = append(w.values, key)
	}
	switch {
	case key == "" && n == 0:
		return fmt.Sprintf(`{"type":"http","url":"https://%s.example/v%d"}`, strings.ToLower(name), w.r.IntN(3)), ""
	case key == "":
		return fmt.Sprintf(`{"type":"stdio","command":"uvx","args":[%q,"%d"],"env":{}}`, name, w.r.IntN(3)), ""
	case n == 0:
		return fmt.Sprintf(`{"command":"npx","args":["-y","%s@^%d"],"env":{"A_KEY":%q,"PLAIN":"1"}}`, name, w.r.IntN(3), key), key
	}
	return fmt.Sprintf(`{"type":"http","url":"https://h%d.example/mcp","headers":{"x-api-key":%q}}`, w.r.IntN(2), key), key
}

// act is something that the owner does on p with the server name.
func (w *world) act(i int, name string) {
	p := w.m[i]
	_, there := p.servers()[name]
	if there && w.r.IntN(4) == 0 && len(p.servers()) > 2 {
		w.say("machine %d: remove %s", i, name)
		p.unset(name)
		delete(w.given, name)
		return
	}
	e, key := w.entry(name)
	w.say("machine %d: set %s to %s", i, name, e)
	p.set(name, e)
	w.given[name] = key
}

var cuts = []string{"keep", "publish", "remember", "remove", "add", "read again"}

func (w *world) turn(i int) {
	p := w.m[i]
	ctx, stop := context.WithCancel(w.t.Context())
	defer stop()
	how := "whole"
	switch w.r.IntN(6) {
	case 0, 1:
		p.stop = cuts[w.r.IntN(len(cuts))]
		how = "to be cut at " + p.stop
	case 2:
		how, p.turn.Claude = "with nothing to be added", noAdd{p}
	case 3:
		failed := false
		p.gave = true // what was there goes back as it was, its key with it
		how, p.turn.Claude = "with one not taken", refuses{p, func() bool { was := failed; failed = true; return !was }}
	case 4:
		how, p.turn.Claude = "to end once one is out", ends{p, stop}
	}
	_, err := p.turn.Run(ctx, Options{Yes: true})
	w.say("machine %d: a turn, %s: %v", i, how, err)
	p.stop, p.turn.Claude, p.gave = "", p, false
	if err != nil && !errors.Is(err, errStopped) {
		w.fail("a turn: %v", err)
	}
}

// settle brings it all to rest, the owner answering what asks on the machine
// where they see it. It tells whether anything did.
func (w *world) settle() (asked bool) {
	w.g.sync() // what one did is there for the other to see, or this is no rest
	for n := range 12 {
		rest := true
		for i, p := range w.m {
			r, err := p.run(nil)
			if err != nil {
				w.fail("machine %d: %v", i, err)
			}
			for _, d := range r.Steps {
				switch {
				case d.Err != nil:
					w.fail("machine %d, %s: %v", i, d.Name, d.Err)
				case d.What == Wait && (d.Why.Asks() || d.Why == InConflict):
					asked, rest = true, false
					a := TakeLive
					if d.Live == nil && d.Why == InConflict && d.LiveLeft == "" && i == 0 {
						continue // the other has it, or answers for it
					}
					r, err := p.turn.Preview(w.t.Context())
					if err != nil {
						w.fail("%v", err)
					}
					now := stepOf(w.t, r, d.Name)
					if now.What != Wait || !now.Why.Asks() && now.Why != InConflict {
						continue // the answer before settled it too
					}
					if now.Why == Refused {
						a = TakeDeclared // what is here is not what its owner last said
					}
					w.say("machine %d: %s waits: %q; answered %v", i, d.Name, now.Why, a)
					if _, err := p.run(map[string]Answer{now.Code("work"): a}); err != nil {
						w.fail("machine %d, the answer: %v", i, err)
					}
					w.g.sync()
				case d.What != Nothing:
					rest = false
				}
			}
			w.g.sync()
		}
		w.say("settling, %d", n)
		if rest {
			return asked
		}
	}
	w.fail("it does not come to rest")
	return asked
}

func (w *world) shapes(i int) map[string]string {
	out := map[string]string{}
	p := w.m[i]
	k, err := p.turn.keys()
	if err != nil {
		w.fail("%v", err)
	}
	for name, e := range p.servers() {
		data, err := json.Marshal(e)
		if err != nil {
			w.fail("%v", err)
		}
		f, err := Live(name, data, p.turn.Machine, k.ring(idsIn(string(p.list))))
		if err != nil {
			w.fail("machine %d, %s: %v: %s", i, name, err, data)
		}
		if f.Open {
			w.fail("machine %d, %s has its key in the open: %s", i, name, data)
		}
		out[name] = f.Shape
	}
	return out
}

// check is what holds at rest. exact tells that nothing was done on both
// machines at once, so that each server is as its owner last said.
func (w *world) check(exact bool) {
	a, b := w.shapes(0), w.shapes(1)
	if !maps.Equal(a, b) {
		w.fail("they are not alike:\n%v\n%v", a, b)
	}
	for i, p := range w.m {
		for name := range a {
			got := slices.Sorted(maps.Values(p.gives(name)))
			want := []string{}
			if v := w.given[name]; v != "" {
				want = append(want, v)
			}
			if exact && !slices.Equal(got, want) {
				w.fail("machine %d gives %s %v, and it was given %v", i, name, got, want)
			}
			for _, v := range got {
				if !slices.Contains(w.values, v) {
					w.fail("machine %d gives %s a key that nobody gave: %s", i, name, v)
				}
			}
		}
		for _, v := range w.values {
			p.nowhere(v)
		}
		if st, err := p.turn.load(); err != nil || len(st.Began) != 0 || len(st.Base) != len(a) {
			w.fail("machine %d remembers %+v, %v", i, st, err)
		}
	}
	if exact && len(a) != len(w.given) {
		w.fail("there are %v, and the owner has %v", slices.Sorted(maps.Keys(a)), slices.Sorted(maps.Keys(w.given)))
	}
	if w.t.Failed() {
		w.fail("a key is in the open")
	}
}

// With turns cut anywhere and two machines at it, both come to rest with the
// same servers, each given the key that its owner gave it, none of them in the
// open anywhere; and what was done on one machine alone asks nothing.
func TestTwoMachinesAndAnOwner(t *testing.T) {
	t.Parallel()
	from, to := 0, 20
	if v := os.Getenv("RUKI_MODEL_SEEDS"); v != "" {
		if _, err := fmt.Sscanf(v, "%d-%d", &from, &to); err != nil {
			t.Fatal(err)
		}
	}
	for seed := from; seed < to; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			w := &world{t: t, r: rand.New(rand.NewPCG(uint64(seed), 14)), given: map[string]string{}} //nolint:gosec // a seed
			w.g, w.m = newGroup(t, 2)
			names := []string{"a", "B-b", "c_c", "d", "e1"}
			for _, n := range names[:3] {
				w.act(0, n)
			}
			w.settle()
			w.check(true)
			for round := range 8 {
				w.log = w.log[max(0, len(w.log)-40):]
				apart := w.r.IntN(2) == 0
				w.say("round %d, both at once: %v", round, apart)
				one := w.r.IntN(2)
				for range 1 + w.r.IntN(5) {
					i := one
					if apart {
						i = w.r.IntN(2)
					}
					switch w.r.IntN(4) {
					case 0, 1:
						w.act(i, names[w.r.IntN(len(names))])
					case 2:
						w.turn(w.r.IntN(2))
					case 3:
						w.say("sync")
						w.g.sync()
					}
				}
				asked := w.settle()
				if asked && !apart {
					// Two or more taken out between two turns, the key of one put back, or
					// one that was not taken, is asked: nothing else is.
					if !slices.ContainsFunc(w.log, func(s string) bool {
						return strings.Contains(s, string(Several)) || strings.Contains(s, string(WentBack)) || strings.Contains(s, string(Refused))
					}) {
						w.fail("it asked for what one machine did alone")
					}
				}
				w.check(!apart)
				if apart {
					// What both sides came to is what is there from now on.
					w.given = map[string]string{}
					for name := range w.m[0].servers() {
						w.given[name] = ""
						for _, v := range w.m[0].gives(name) {
							w.given[name] = v
						}
					}
				}
			}
		})
	}
}
