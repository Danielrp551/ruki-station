//go:build windows

package identity

import (
	"bytes"
	"encoding/base64"
	"os"
	"testing"
)

// On Windows the identity file holds no secret in the clear: DPAPI sealed
// it, it opens only with this program's entropy, and an altered seal does
// not open.
func TestTheSecretIsSealedWithDPAPI(t *testing.T) {
	t.Parallel()
	path, id := create(t)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	seed := base64.StdEncoding.EncodeToString(id.Signing.Seed())
	if bytes.Contains(data, []byte("AGE-SECRET-KEY")) || bytes.Contains(data, []byte(seed)) {
		t.Fatal("the identity file holds a secret key in the clear")
	}

	secret := []byte(`{"age":"x","signing":"y"}`)
	sealed, err := protect(secret)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, secret) {
		t.Error("the sealed secret holds the secret")
	}
	if got, err := unprotect(sealed); err != nil || !bytes.Equal(got, secret) {
		t.Errorf("unprotect = %q, %v", got, err)
	}
	if _, err := unprotectWith(sealed, []byte("another program")); err == nil {
		t.Error("the secret opened without this program's entropy")
	}
	if _, err := unprotectWith(sealed, nil); err == nil {
		t.Error("the secret opened with no entropy")
	}
	altered := bytes.Clone(sealed)
	altered[len(altered)-5] ^= 1
	if _, err := unprotect(altered); err == nil {
		t.Error("an altered seal opened")
	}
}
