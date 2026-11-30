package reconcile

import (
	"bytes"
	"fmt"

	"github.com/Danielrp551/ruki-station/internal/merge"
)

// Side is one version taken part in a merge: its id, and its content or
// that it deletes the file.
type Side struct {
	ID      string
	Content []byte
	Deleted bool
}

// Merged is what merging two heads gives.
type Merged struct {
	Content []byte
	Deleted bool
	// Conflicts counts the places where both heads changed the same thing
	// differently; each is in Content between conflict markers.
	Conflicts int
	// Note says what was decided that a person should know, such as a change
	// kept over a deletion; "" when nothing was.
	Note string
}

// labelLength is how much of a version's id names it in conflict markers:
// enough to find it, short enough to read.
const labelLength = 12

// mergeHeads merges heads a and b over their common ancestor base, nil when
// they have none. The heads are taken in the order of their ids, not as this
// machine's and another's, so every machine that merges the same two heads
// gets the same bytes, conflict markers included, and so the same version.
//
// A deletion against a change keeps the change: deleting a memory that the
// other machine just wrote to would lose what it wrote, while keeping it
// loses nothing. A deletion against a file left as it was deletes it.
func mergeHeads(base *Side, a, b Side, rules merge.FrontmatterRules) (Merged, error) {
	if b.ID < a.ID {
		a, b = b, a
	}
	var baseContent []byte
	baseExists := base != nil && !base.Deleted
	if baseExists {
		baseContent = base.Content
	}
	unchanged := func(s Side) bool { return baseExists && bytes.Equal(s.Content, baseContent) }
	switch {
	case a.Deleted && b.Deleted:
		return Merged{Deleted: true}, nil
	case a.Deleted, b.Deleted:
		kept := a
		if a.Deleted {
			kept = b
		}
		if unchanged(kept) {
			return Merged{Deleted: true}, nil
		}
		return Merged{Content: kept.Content, Note: "deleted on one machine and changed on another: the change is kept"}, nil
	}
	labels := merge.Labels{Ours: "version " + short(a.ID), Base: "base", Theirs: "version " + short(b.ID)}
	if base != nil {
		labels.Base = "version " + short(base.ID)
	}
	r, err := merge.Memory(baseContent, a.Content, b.Content, labels, rules)
	if err != nil {
		return Merged{}, fmt.Errorf("reconcile: merging versions %s and %s: %w", short(a.ID), short(b.ID), err)
	}
	return Merged{Content: r.Content, Conflicts: r.Conflicts}, nil
}

func short(id string) string {
	if len(id) > labelLength {
		return id[:labelLength]
	}
	return id
}
