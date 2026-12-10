package aiconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
)

// The names this package writes into formats or protocols are pinned by
// digest: a text replace across the code, as a rename is, changes a name and
// any test that spells it together, never a digest, so a name changed by
// accident fails here (design 31, C4).
func TestFormatNamesArePinned(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ got, digest string }{
		"Sentinel":      {Sentinel, "44039bc241bbb8bdab80712c3690bb96cdc7b1f345b067d2bf16d035835c6723"},
		"PosixSentinel": {PosixSentinel, "b27f0f1d7e967dcbe6ca977f27ad33ee11e5edfc557d7a2a73e7cbf8754faa05"},
		"mcpEnvPrefix":  {mcpEnvPrefix, "850553d152a7e5b54852c6c5a6e438a89eccd1d69100ede13414a2ec2aab2f40"},
	} {
		if sum := sha256.Sum256([]byte(tc.got)); hex.EncodeToString(sum[:]) != tc.digest {
			t.Errorf("%s is no longer the pinned name (its digest is now %x): data or peers using the old name "+
				"stop working; change it only as a format change (design 31)", name, sum)
		}
	}
}

// A value that already holds the sentinel's name, in any case, is warned
// of: rendering would read it as the home.
func TestAValueHoldingTheSentinelIsWarned(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".claude/settings.json", `{"env": {"NOTE": "see ruki-home/bin"}}`)
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(d.Warnings, func(w string) bool { return strings.Contains(w, "already holds "+sentinelName) }) {
		t.Errorf("a value holding the sentinel's name is not warned of: %v", d.Warnings)
	}
}
