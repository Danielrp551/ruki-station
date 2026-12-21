package talk

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"
)

// talker is a machine of the model, and the Claude Code that runs there.
type talker struct {
	m    *machine
	name string
	// open tells its Claude Code has the conversation open; leaf is the end
	// it read when it opened it, which what it says next names.
	open bool
	leaf string
	// said are the ids of what was said here.
	said []string
}

// inSight is what Claude Code shows of b: the chain of messages that ends at
// the line the last prompt names, when that line has no child (as the lab's
// x11 hid what came), else at its last message (design 67, the rule that
// matters most).
func inSight(b []byte) map[string]bool {
	parent := map[string]string{}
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
		children[p] = true
		last = l.UUID
	}
	if _, ok := parent[leaf]; ok && !children[leaf] {
		last = leaf
	}
	seen := map[string]bool{}
	for id := last; id != "" && !seen[id]; id = parent[id] {
		seen[id] = true
	}
	return seen
}

// The model of design 67, with two machines and their messages: a person
// says words on one machine at a time, opens and leaves, and goes to the
// other machine; each machine runs its turns. Some runs go to the other
// machine before a turn brought what was said (two ends), and some force
// misses (a turn that does not see the conversation open, as one opened a
// moment before it registered, T17). Always: a file is never written into
// while its machine knows it open; at rest, every word said is in sight on
// the machine where it was said; and with one end, both machines have the
// same bytes.
func TestTheModelOfTwoMachinesAndTheirWords(t *testing.T) {
	for seed := range uint64(8) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			model(t, seed, seed&1 == 1, seed&2 == 2)
		})
	}
}

func model(t *testing.T, seed uint64, misses, hasty bool) {
	rng := rand.New(rand.NewPCG(seed, 15))
	root := t.TempDir()
	rel := project + "/" + conv + ".jsonl"
	clock := time.Now().Add(2 * time.Minute)
	ks := []*talker{{m: newMachine(t, machineA, root), name: "a"}, {m: newMachine(t, machineB, root), name: "b"}}
	n := 0
	enter := func(k *talker) {
		if !k.open {
			k.open = true
			k.leaf = readLinks(read(t, k.m.path(rel)), false).Last
		}
	}
	say := func(k *talker) {
		enter(k)
		n++
		id := fmt.Sprintf("%s%d", k.name, n)
		appendTo(t, k.m.path(rel), stamped("user", id, k.leaf, clock))
		k.leaf = id
		k.said = append(k.said, id)
	}
	leave := func(k *talker) {
		if k.open {
			// Its last control lines name the end it knows (T20).
			appendTo(t, k.m.path(rel), talkLine("leaf", "", k.leaf, ""))
			k.open = false
		}
	}
	forced, added := 0, 0
	turn := func(k *talker, miss bool) ShadowReport {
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
		if miss && r.Added > 0 {
			forced++
		}
		clock = clock.Add(3 * time.Minute)
		return r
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
			// first, but when hasty.
			leave(k)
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
	for i := range 6 {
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
	ends := len(last[0].Forks) + len(last[1].Forks) + len(last[0].ChainFails) + len(last[1].ChainFails)
	if same := bytes.Equal(read(t, ks[0].m.path(rel)), read(t, ks[1].m.path(rel))); ends == 0 && !same {
		t.Fatalf("one end, and the machines' files differ: %+v %+v", last[0], last[1])
	}
	t.Logf("said %d and %d, added %d, forced misses %d, ends %d", len(ks[0].said), len(ks[1].said), added, forced, ends)
	if !misses && !hasty && (ends != 0 || added == 0) {
		t.Fatalf("one machine at a time, and the conversation parted or nothing was added: ends %d, added %d", ends, added)
	}
}
