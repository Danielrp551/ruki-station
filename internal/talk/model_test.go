package talk

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

// talker is a machine of the model, and the Claude Code that runs there.
type talker struct {
	m    *machine
	name string
	// open tells its Claude Code has the conversation open; leaf is the end
	// it read when it opened it, which what it says next names; stale tells
	// that the other machine said something since: an old window.
	open, stale bool
	leaf        string
	// said are the ids of what was said here; entered how many names were
	// given when its window was opened.
	said    []string
	entered int
}

// aName is a name given in the model: by a machine, whether in an old window,
// and whether it then yields to a name given on the other machine since that
// window was opened in a window that was not old, whose lines are on the end's
// side (D15b2-2: an old window's name is not carried over one given where the
// conversation went on).
type aName struct {
	name, by      string
	stale, yields bool
}

// inSight is what Claude Code shows of b: the chain of messages that ends at
// the line the last prompt names, when that line has no child (as the lab's
// x11 hid what came), else at its last message (design 67, the rule that
// matters most). A line whose parent is not in the file goes on with the
// message before it in the file (T36: the missing part skipped).
func inSight(b []byte) map[string]bool {
	parent := map[string]string{}
	before := map[string]string{}
	children := map[string]bool{}
	last, leaf := "", ""
	for _, raw := range bytes.Split(b, []byte("\n")) {
		var l chainLine
		if len(raw) == 0 || json.Unmarshal(raw, &l) != nil {
			continue
		}
		if l.UUID == "" || len(l.Parent) == 0 {
			if l.Leaf != "" {
				leaf = l.Leaf
			}
			continue
		}
		var p string
		if json.Unmarshal(l.Parent, &p) != nil || p == "" {
			p = l.Logical
		}
		parent[l.UUID] = p
		before[l.UUID] = last
		children[p] = true
		last = l.UUID
	}
	if _, ok := parent[leaf]; ok && !children[leaf] {
		last = leaf
	}
	seen := map[string]bool{}
	for id := last; id != "" && !seen[id]; {
		seen[id] = true
		p := parent[id]
		if _, ok := parent[p]; p != "" && !ok {
			p = before[id]
		}
		id = p
	}
	return seen
}

// The model of design 67, with two machines and their messages: a person
// says words on one machine at a time, opens and leaves, and goes to the
// other machine; each machine runs its turns. Some runs go to the other
// machine before a turn brought what was said (two ends), some force misses
// (a turn that does not see the conversation open, as one opened a moment
// before it registered, T17), and some leave the window open when they go,
// so that an old window there is left with nothing said once they come back
// (research 76: control lines, /clear, /rename, a prompt stopped by a hook).
// Always: a file is never written into while its machine knows it open; at
// rest, every word said is in sight on the machine where it was said; and
// with one end, both machines have the same bytes, and the name given last of
// those that do not yield: one given in an old window yields to one given on
// the other machine since that window was opened, in a window that was not
// old (the owner's D15b2-2).
func TestTheModelOfTwoMachinesAndTheirWords(t *testing.T) {
	for seed := range uint64(16) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			model(t, seed, seed&1 == 1, seed&2 == 2, seed&4 == 4)
		})
	}
}

func model(t *testing.T, seed uint64, misses, hasty, old bool) {
	rng := rand.New(rand.NewPCG(seed, 15))
	root := t.TempDir()
	rel := project + "/" + conv + ".jsonl"
	// A clock of its own, ahead of the files' times: the same run each time.
	clock := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	ks := []*talker{{m: newMachine(t, machineA, root), name: "a"}, {m: newMachine(t, machineB, root), name: "b"}}
	n := 0
	forced, added, setAside, carried := 0, 0, 0, 0
	var given []aName
	turn := func(k *talker, miss bool) ShadowReport {
		// Each machine cuts by the model's clock: a piece's time is when it
		// was cut.
		k.m.clock = clock
		k.m.cut(t)
		s := k.m.placer()
		s.Now = func() time.Time { return clock }
		seesOpen := k.open && !miss
		s.Open = func() (map[string]bool, error) {
			if seesOpen {
				return map[string]bool{conv: true}, nil
			}
			return map[string]bool{}, nil
		}
		var before []byte
		if seesOpen {
			before = read(t, k.m.path(rel))
		}
		if _, err := s.Forward(); err != nil {
			t.Fatal(err)
		}
		r, err := s.Run()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range r.Problems {
			t.Errorf("%s: %s", k.name, p)
		}
		if seesOpen && !bytes.Equal(before, read(t, k.m.path(rel))) {
			t.Fatalf("%s was written into while it was open", k.name)
		}
		added += r.Added
		setAside += r.SetAside
		carried += len(r.NamesCarried)
		if miss && r.Added+r.SetAside > 0 {
			forced++
		}
		clock = clock.Add(3 * time.Minute)
		return r
	}
	enter := func(k *talker) {
		if !k.open {
			k.open, k.stale, k.entered = true, false, len(given)
			k.leaf = readLinks(read(t, k.m.path(rel)), false).Last
		}
	}
	// leave leaves k's window with nothing said, in one of the ways the lab
	// found: its last prompt alone (T20), the control lines of /exit (T27),
	// /clear, a /rename (T29), a prompt stopped by a hook (T37). An old
	// window left, the person waits for the turns to bring what the other
	// machine said before opening it again (as 15c will say to do); but when
	// hasty.
	leave := func(k *talker) {
		if !k.open {
			return
		}
		stale := k.stale
		defer func() {
			if stale && !hasty {
				turn(k, false)
				turn(k, false)
			}
		}()
		n++
		id := fmt.Sprintf("%s%d", k.name, n)
		switch rng.IntN(5) {
		case 0:
			appendTo(t, k.m.path(rel), talkLine("leaf", "", k.leaf, ""))
		case 1:
			appendTo(t, k.m.path(rel), leaving())
		case 2:
			appendTo(t, k.m.path(rel), labLine("cost-state", nil))
		case 3:
			g := aName{name: "name " + id, by: k.name, stale: stale}
			for _, o := range given[k.entered:] {
				g.yields = g.yields || (stale && o.by != k.name && !o.stale)
			}
			given = append(given, g)
			appendTo(t, k.m.path(rel), renamed(g.name, k.leaf))
		default:
			appendTo(t, k.m.path(rel), stopped("si"+id, k.leaf))
		}
		k.open = false
	}
	say := func(k *talker) {
		if k.open && k.stale {
			// An old window: left with nothing said, and opened again.
			leave(k)
		}
		enter(k)
		n++
		id := fmt.Sprintf("%s%d", k.name, n)
		appendTo(t, k.m.path(rel), stamped("user", id, k.leaf, clock))
		k.leaf = id
		k.said = append(k.said, id)
		for _, o := range ks {
			if o != k && o.open {
				o.stale = true
			}
		}
	}
	// a begins it; b has it placed.
	write(t, ks[0].m.path(rel), nil)
	say(ks[0])
	leave(ks[0])
	turn(ks[0], false)
	turn(ks[1], false)
	at := 0
	for range 200 {
		k, other := ks[at], ks[1-at]
		switch x := rng.IntN(20); {
		case x < 9:
			say(k)
		case x < 11:
			leave(k)
		case x < 13:
			// The person goes to the other machine: what was said goes there
			// first, but when hasty. An old window may be left open here.
			if !old || rng.IntN(2) == 0 {
				leave(k)
			}
			if !hasty || rng.IntN(2) == 0 {
				turn(k, false)
				if misses && rng.IntN(2) == 0 {
					// It is opened as the turn writes into it, unseen.
					enter(other)
					turn(other, true)
				} else {
					turn(other, false)
				}
			}
			at = 1 - at
		default:
			turn(ks[rng.IntN(2)], false)
		}
	}
	for _, k := range ks {
		leave(k)
	}
	var last [2]ShadowReport
	for i := range 10 {
		last[i%2] = turn(ks[i%2], false)
	}
	for _, k := range ks {
		b := read(t, k.m.path(rel))
		sight := inSight(b)
		for _, id := range k.said {
			if !sight[id] {
				t.Fatalf("%s: %s, said there, is out of sight there (forced misses %d)", k.name, id, forced)
			}
		}
	}
	// Two conversations, or a word that names no end of what came: those
	// wait. A silent end set aside is one conversation.
	ends := len(last[0].ChainFails) + len(last[1].ChainFails)
	for i := range last {
		r := &last[i]
		for _, f := range r.Forks {
			if f.Would == "two conversations" || strings.HasPrefix(f.Would, "nothing written") {
				ends++
			}
		}
	}
	files := [][]byte{read(t, ks[0].m.path(rel)), read(t, ks[1].m.path(rel))}
	same := bytes.Equal(files[0], files[1])
	if ends == 0 && !same {
		t.Fatalf("one end, and the machines' files differ: %+v %+v", last[0], last[1])
	}
	if kept := slices.DeleteFunc(slices.Clone(given), func(g aName) bool { return g.yields }); ends == 0 && len(kept) > 0 {
		if title := readLinks(files[0], false).Title; title != kept[len(kept)-1].name {
			t.Fatalf("the name is %q, not %q, of %+v", title, kept[len(kept)-1].name, given)
		}
	}
	t.Logf("said %d and %d, added %d, set aside %d, names carried %d, forced misses %d, ends %d", len(ks[0].said), len(ks[1].said), added, setAside, carried, forced, ends)
	if !misses && !hasty && (ends != 0 || added == 0) {
		t.Fatalf("one machine at a time, and the conversation parted or nothing was added: ends %d, added %d", ends, added)
	}
	if old && !misses && !hasty && setAside == 0 {
		t.Fatal("old windows, and nothing was set aside")
	}
}
