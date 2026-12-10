package reconcile

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// The names this package writes into formats or protocols are pinned by
// digest: a text replace across the code, as a rename is, changes a name and
// any test that spells it together, never a digest, so a name changed by
// accident fails here (design 31, C4).
func TestFormatNamesArePinned(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ got, digest string }{
		"storeMagic": {storeMagic, "569bb833874ff8009d258fc2a56e812edcaeda52ab58f29ad69440e9d594bb9c"},
	} {
		if sum := sha256.Sum256([]byte(tc.got)); hex.EncodeToString(sum[:]) != tc.digest {
			t.Errorf("%s is no longer the pinned name (its digest is now %x): data or peers using the old name "+
				"stop working; change it only as a format change (design 31)", name, sum)
		}
	}
}
