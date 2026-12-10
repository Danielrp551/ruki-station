package remote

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
		"AtOnceHeader": {AtOnceHeader, "2a8598d6b2d1a4bf4d9801841be504edbbb61fb226611243e73f334d5d56988f"},
	} {
		if sum := sha256.Sum256([]byte(tc.got)); hex.EncodeToString(sum[:]) != tc.digest {
			t.Errorf("%s is no longer the pinned name (its digest is now %x): data or peers using the old name "+
				"stop working; change it only as a format change (design 31)", name, sum)
		}
	}
}
