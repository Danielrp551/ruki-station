package workspace

import "testing"

// Tests of the independent review of step 10a, taken in: each showed a
// defect, fixed since, and its comment says the defect as it was.

// The defect, as the code was: CopyName puts a copy's suffix just before
// the extension, after any suffix the name holds already, but CopyOf takes
// out the first suffix it finds. The copy of notes.conflict-1a2b3c4d.md
// (itself a copy) holding content 5e6f7a8b... is
// notes.conflict-1a2b3c4d.conflict-5e6f7a8b.md, and CopyOf names
// notes.conflict-5e6f7a8b.md, another copy of notes.md, as the file it is a
// copy of; the revision's item 13 counts a copy by the file CopyOf names.
func TestACopyOfACopyNamesTheCopyItWasMadeFrom(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"notes.conflict-1a2b3c4d.md", "src/backup.conflict-1a2b3c4d.tar.gz", "cfg/.env.conflict-1a2b3c4d.example"} {
		cp := CopyName(p, "5e6f7a8b9c0d")
		if of, ok := CopyOf(cp); !ok || of != p {
			t.Errorf("CopyOf(%q) = %q, %v; it is the copy of %q", cp, of, ok, p)
		}
	}
}
