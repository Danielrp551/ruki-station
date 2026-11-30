package reconcile

import (
	"bytes"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/merge"
)

var memoryRules = merge.FrontmatterRules{
	Latest:  []string{"metadata.modified"},
	Follows: map[string]string{"metadata.originSessionId": "metadata.modified"},
}

func memoryDoc(description, modified, body string) []byte {
	return []byte("---\nname: notes\ndescription: " + description + "\nmetadata:\n  type: project\n  originSessionId: s-" +
		modified + "\n  modified: " + modified + "\n---\n" + body)
}

func side(content []byte) Side {
	return Side{ID: Version{Path: notes, Content: string(content)}.ID(), Content: content}
}

func TestMergingTwoHeadsKeepsBothEdits(t *testing.T) {
	t.Parallel()
	base := side(memoryDoc("notes", "2026-11-28T10:00:00Z", "One.\n\nTwo.\n\nThree.\n"))
	laptop := side(memoryDoc("notes", "2026-11-29T10:00:00Z", "One, from the laptop.\n\nTwo.\n\nThree.\n"))
	pc := side(memoryDoc("notes", "2026-11-29T09:00:00Z", "One.\n\nTwo.\n\nThree, from the PC.\n"))
	m, err := mergeHeads(&base, laptop, pc, memoryRules)
	if err != nil {
		t.Fatal(err)
	}
	want := memoryDoc("notes", "2026-11-29T10:00:00Z", "One, from the laptop.\n\nTwo.\n\nThree, from the PC.\n")
	if m.Conflicts != 0 || m.Deleted || !bytes.Equal(m.Content, want) {
		t.Errorf("got %d conflicts:\n%s\nwant:\n%s", m.Conflicts, m.Content, want)
	}
}

// Whoever merges, and whichever head is theirs to them, the bytes are the
// same, conflict markers included, so two machines that merge the same heads
// make the same version.
func TestAMergeIsTheSameOnEveryMachine(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(3, 5))
	lines := []string{"One.\n", "Two.\n", "Three.\n", "\n", "- a point\n", "Four.\n"}
	text := func() string {
		var b strings.Builder
		for range 1 + rng.IntN(8) {
			b.WriteString(lines[rng.IntN(len(lines))])
		}
		return b.String()
	}
	descriptions := []string{"notes", "laptop notes", "pc notes"}
	stamps := []string{"2026-11-28T10:00:00Z", "2026-11-29T09:00:00Z", "2026-11-29T10:00:00Z"}
	file := func() []byte {
		return memoryDoc(descriptions[rng.IntN(3)], stamps[rng.IntN(3)], text())
	}
	conflicted := 0
	for round := range 2000 {
		base, a, b := side(file()), side(file()), side(file())
		if rng.IntN(5) == 0 {
			a = Side{ID: a.ID, Deleted: true}
		}
		var basePtr *Side
		if rng.IntN(6) != 0 {
			basePtr = &base
		}
		one, err1 := mergeHeads(basePtr, a, b, memoryRules)
		other, err2 := mergeHeads(basePtr, b, a, memoryRules)
		if err1 != nil || err2 != nil {
			t.Fatalf("round %d: %v, %v", round, err1, err2)
		}
		if !bytes.Equal(one.Content, other.Content) || one.Deleted != other.Deleted || one.Conflicts != other.Conflicts || one.Note != other.Note {
			t.Fatalf("round %d: the merge depends on which head is whose:\n%q\n%q", round, one.Content, other.Content)
		}
		if one.Conflicts > 0 {
			conflicted++
		}
	}
	if conflicted == 0 {
		t.Error("no round conflicted, so the order of conflict markers was never checked")
	}
}

func TestDeletionsAgainstChanges(t *testing.T) {
	t.Parallel()
	base := side(memoryDoc("notes", "2026-11-28T10:00:00Z", "One.\n"))
	changed := side(memoryDoc("notes", "2026-11-29T10:00:00Z", "One, changed.\n"))
	deleted := Side{ID: Version{Path: notes, Parents: []string{base.ID}}.ID(), Deleted: true}
	for name, c := range map[string]struct {
		base        *Side
		a, b        Side
		wantDeleted bool
		wantContent []byte
	}{
		"deleted against unchanged": {&base, deleted, base, true, nil},
		"deleted against changed":   {&base, deleted, changed, false, changed.Content},
		"changed against deleted":   {&base, changed, deleted, false, changed.Content},
		"both deleted":              {&base, deleted, Side{ID: "other", Deleted: true}, true, nil},
		"deleted, no ancestor":      {nil, deleted, changed, false, changed.Content},
	} {
		m, err := mergeHeads(c.base, c.a, c.b, memoryRules)
		if err != nil {
			t.Fatal(err)
		}
		if m.Deleted != c.wantDeleted || !bytes.Equal(m.Content, c.wantContent) {
			t.Errorf("%s: deleted %v, content %q", name, m.Deleted, m.Content)
		}
		if !c.wantDeleted && m.Note == "" {
			t.Errorf("%s: a change kept over a deletion is not said", name)
		}
	}
}

// Conflict markers name the versions, so a person can find each.
func TestConflictMarkersNameTheVersions(t *testing.T) {
	t.Parallel()
	base := side(memoryDoc("notes", "2026-11-28T10:00:00Z", "One.\n"))
	a := side(memoryDoc("laptop notes", "2026-11-28T10:00:00Z", "One, laptop.\n"))
	b := side(memoryDoc("pc notes", "2026-11-28T10:00:00Z", "One, PC.\n"))
	m, err := mergeHeads(&base, a, b, memoryRules)
	if err != nil {
		t.Fatal(err)
	}
	first, second := min(a.ID, b.ID), max(a.ID, b.ID)
	for _, want := range []string{
		"<<<<<<< version " + first[:labelLength],
		"||||||| version " + base.ID[:labelLength],
		">>>>>>> version " + second[:labelLength],
	} {
		if !strings.Contains(string(m.Content), want) {
			t.Errorf("the merge does not hold %q:\n%s", want, m.Content)
		}
	}
	if m.Conflicts != 2 {
		t.Errorf("Conflicts = %d, want 2 (the body and the description)", m.Conflicts)
	}
	if _, err := mergeHeads(&base, side([]byte("caf\xe9\n")), b, memoryRules); err == nil || !strings.Contains(err.Error(), "merging versions") {
		t.Errorf("a binary head = %v, want an error naming the versions", err)
	}
}
