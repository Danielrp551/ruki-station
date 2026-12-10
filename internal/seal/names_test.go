package seal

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
		"labelPrefix":  {labelPrefix, "56b2bca144e02193f3784b278b8b00ff0ef95a89eafb19a07e314df7181f41a0"},
		"streamStanza": {streamStanza, "189a7ed342af63b8ea3bc981d8cdd14c5161e9a2c4d7034662c3cc2db6ac36dc"},
	} {
		if sum := sha256.Sum256([]byte(tc.got)); hex.EncodeToString(sum[:]) != tc.digest {
			t.Errorf("%s is no longer the pinned name (its digest is now %x): data or peers using the old name "+
				"stop working; change it only as a format change (design 31)", name, sum)
		}
	}
}
