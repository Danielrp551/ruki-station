//go:build !windows

package identity

import (
	"os"
	"strings"
	"testing"
)

// Where the file keeps the secret, only its owner may read or write it.
func TestAnIdentityOthersCanReachIsRefused(t *testing.T) {
	t.Parallel()
	path, _ := create(t)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("a new identity has permissions %v (%v), want 0600", info.Mode().Perm(), err)
	}
	for _, perm := range []os.FileMode{0o640, 0o604, 0o620, 0o644, 0o666} {
		if err := os.Chmod(path, perm); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "chmod 600") {
			t.Errorf("permissions %v: Load = %v, want a refusal that says chmod 600", perm, err)
		}
	}
	for _, perm := range []os.FileMode{0o600, 0o400} {
		if err := os.Chmod(path, perm); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err != nil {
			t.Errorf("permissions %v: Load = %v", perm, err)
		}
	}
}
