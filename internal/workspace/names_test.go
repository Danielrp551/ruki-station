package workspace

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
		"IgnoreFile": {IgnoreFile, "23075f18151045a5b597485592a1a9390305f42219bba92de0950342ca1be297"},
		"RootMarker": {RootMarker, "e3da900e99b856ef4668d6f295f38f57453727b20d63d03e56bf86f8ca5b2f7e"},
	} {
		if sum := sha256.Sum256([]byte(tc.got)); hex.EncodeToString(sum[:]) != tc.digest {
			t.Errorf("%s is no longer the pinned name (its digest is now %x): data or peers using the old name "+
				"stop working; change it only as a format change (design 31)", name, sum)
		}
	}
}
