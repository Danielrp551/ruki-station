package station

import (
	"errors"
	"slices"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// The move of the first two machines to a bucket, through the program, as it
// went: the laptop publishes an edit and leaves; the PC's scheduled cycle,
// now the last machine there, writes the edit and says the remote was left;
// the laptop starts a new remote and edits again; the PC moves. Its file is
// the version the new remote starts from, and it takes the laptop's next
// with no conflict. The PC's cycle used to stop before writing anything, and
// its first cycle on the new remote marked the whole file as a conflict.
func TestMovingAfterTheOthersLeftHasNoConflict(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := joined(t)
	note := func(said string) string { return "---\nname: notes\n---\nA note, " + said + ".\n" }
	writeMemory(t, laptop, "C--src-acme-billing", "notes.md", note("agreed"))
	for _, s := range []Station{laptop, pc} {
		if _, err := s.Sync(ctx, DefaultPolicy(), false); err != nil {
			t.Fatal(err)
		}
	}
	writeMemory(t, laptop, "C--src-acme-billing", "notes.md", note("edited a minute before leaving"))
	if _, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := laptop.Leave(ctx, nil, "moving", false); err != nil {
		t.Fatal(err)
	}
	r, err := pc.Sync(ctx, DefaultPolicy(), false)
	if !errors.Is(err, reconcile.ErrLeft) || !slices.Equal(r.Written, []string{"C--src-acme-billing/memory/notes.md"}) {
		t.Fatalf("the PC's last cycle there wrote %v: %v", r.Written, err)
	}

	fresh := t.TempDir()
	if _, err := laptop.Init(ctx, Folder(fresh)); err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Fatal(err)
	}
	last := note("edited on the new remote")
	writeMemory(t, laptop, "C--src-acme-billing", "notes.md", last)
	if _, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Fatal(err)
	}

	if _, _, err := pc.Leave(ctx, nil, "moving", false); err != nil {
		t.Fatal(err)
	}
	id, pcFP, err := pc.Request(ctx, Folder(fresh))
	if err != nil {
		t.Fatal(err)
	}
	laptopFP, err := laptop.Enroll(ctx, id, pcFP)
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.Join(ctx, laptopFP); err != nil {
		t.Fatal(err)
	}
	r, err = pc.Sync(ctx, DefaultPolicy(), false)
	if err != nil || len(r.Merged) != 0 || len(r.Conflicts) != 0 || r.Published != 0 {
		t.Fatalf("the PC's first cycle there: merged %v, conflicts %v, published %d, %v", r.Merged, r.Conflicts, r.Published, err)
	}
	if got, _ := readMemory(t, pc, "C--src-acme-billing", "notes.md"); got != last {
		t.Errorf("the PC holds %q", got)
	}
}
