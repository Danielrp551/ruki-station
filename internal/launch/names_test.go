package launch

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// The names a .launch and the launcher's environment hold are pinned by
// digest: a text replace across the code, as a rename is, changes a name and
// any test that spells it together, never a digest, so a name changed by
// accident fails here (design 31, C4). The encoded sample pins the file's
// field names and their order.
func TestFormatNamesArePinned(t *testing.T) {
	t.Parallel()
	sample, err := Encode(File{Format: Format, Tool: "claude", Program: `C:\p\claude.exe`,
		ConfigDir: `C:\u\.claude-w`, Unset: []string{"X"}})
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ got, digest string }{
		"Ext":         {Ext, "a111fb5d1cddf02cc93d6ddd3c791b02b533cc91177fe86c7458ff2b91f78fd3"},
		"ExplainVar":  {ExplainVar, "f31d82e622fcebb35c68e0fff34ca23154696ae3a18fedfce0ba90187c42bad1"},
		"ParentVar":   {ParentVar, "8d85a1d3a0491b92e3092a37d519a02cfe9de3fc3cefb2aa8219731ac102b611"},
		"DepthVar":    {DepthVar, "ae084f10b065c21471c53ef14a9498010a7c54fff5392f404fe26f252cb38688"},
		"sealedField": {sealedField, "24adff450fced151444c81bdb81e7f905d2c3ec628a90baf00d36182577312cd"},
		"the file":    {string(sample), "9c90357d102dc5962940d5bff969d5926e8399fa8bca3c972b9873da1e2b82bf"},
	} {
		if sum := sha256.Sum256([]byte(tc.got)); hex.EncodeToString(sum[:]) != tc.digest {
			t.Errorf("%s is no longer the pinned name (its digest is now %x): launchers made before stop "+
				"working; change it only as a format change (design 31)", name, sum)
		}
	}
}
