//go:build windows

package identity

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
		// The bytes DPAPI is given, as they are used: no sealed blob can be
		// a golden, so these keep a machine opening its identity and its
		// secrets.
		"the identity's entropy":  {string(entropy), "bd02f365d031a240391316ff035b9cd623fcbe30e79fcd11e27b4cf677990271"},
		"a kept secret's entropy": {string(purposeEntropy("remote")), "bb804bc1970eab443204147f69d214051bbfcc40f210c790b17342254f84682d"},
	} {
		if sum := sha256.Sum256([]byte(tc.got)); hex.EncodeToString(sum[:]) != tc.digest {
			t.Errorf("%s is no longer the pinned name (its digest is now %x): data or peers using the old name "+
				"stop working; change it only as a format change (design 31)", name, sum)
		}
	}
}
