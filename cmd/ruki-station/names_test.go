package main

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// The names this program's commands give its folder, its variable and a
// served remote's bucket are pinned by digest: a text replace across the
// code, as a rename is, changes a name and any test that spells it together,
// never a digest, so a name changed by accident fails here (design 31, C4).
func TestFormatNamesArePinned(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ got, digest string }{
		"programDirName": {programDirName, "17d9554d1f204a84ba1ad31713ecb7455438217694e0be32472620a005acdd26"},
		"programDirEnv":  {programDirEnv, "becd63f4db396795be04893214917b8cd5f8e3d7a4f55af7cb9ebd0b24f980bc"},
		"defaultBucket":  {defaultBucket, "9d782e97861397a062bac552f2f1538388c965ec90d421482d19fb51311cfd26"},
	} {
		if sum := sha256.Sum256([]byte(tc.got)); hex.EncodeToString(sum[:]) != tc.digest {
			t.Errorf("%s is no longer the pinned name (its digest is now %x): data or peers using the old name "+
				"stop working; change it only as a format change (design 31)", name, sum)
		}
	}
}
