package identity

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A kept secret reads back as it was kept, and is replaced by the next one
// kept at the same place.
func TestAKeptSecretReadsBack(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "remote-secret.json")
	for _, secret := range []string{"first-secret-value", "the second, longer secret value"} {
		if err := SaveSecret(path, "remote", []byte(secret)); err != nil {
			t.Fatal(err)
		}
		got, err := LoadSecret(path, "remote")
		if err != nil || string(got) != secret {
			t.Fatalf("LoadSecret = %q, %v; want %q", got, err, secret)
		}
	}
	if _, err := LoadSecret(filepath.Join(t.TempDir(), "none.json"), "remote"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("LoadSecret of nothing = %v, want fs.ErrNotExist", err)
	}
}

// On Windows the secret is sealed with DPAPI: the file does not hold it, and
// what it holds opens for its own purpose only, never as the identity or as
// a secret kept for another purpose.
func TestAKeptSecretIsSealedForItsPurpose(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "remote-secret.json")
	const secret = "a-secret-that-must-not-show"
	if err := SaveSecret(path, "remote", []byte(secret)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f secretFile
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	sealed, err := base64.StdEncoding.DecodeString(f.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if !bytes.Equal(sealed, []byte(secret)) {
			t.Error("off Windows the file keeps the secret itself, guarded by its permissions")
		}
		return
	}
	if bytes.Contains(data, []byte(secret)) || bytes.Contains(sealed, []byte(secret)) || strings.Contains(f.Secret, base64.StdEncoding.EncodeToString([]byte(secret))) {
		t.Error("the file holds the secret unsealed")
	}
	if _, err := unprotectFor("other", sealed); err == nil {
		t.Error("a secret kept for remote opened for another purpose")
	}
	if _, err := unprotect(sealed); err == nil {
		t.Error("a kept secret opened as the identity")
	}
	if got, err := unprotectFor("remote", sealed); err != nil || string(got) != secret {
		t.Errorf("unprotectFor(remote) = %q, %v", got, err)
	}
}

// A secret is read for the purpose it was kept for only, from a file that
// is exactly a kept secret.
func TestAKeptSecretIsReadOnlyAsItWasKept(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "remote-secret.json")
	if err := SaveSecret(path, "remote", []byte("value")); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSecret(path, "other"); err == nil {
		t.Error("a secret kept for remote was read for another purpose")
	}
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(map[string]any){
		"another format":     func(m map[string]any) { m["format"] = 2 },
		"another protection": func(m map[string]any) { m["protection"] = "elsewhere" },
		"another purpose":    func(m map[string]any) { m["purpose"] = "other" },
		"a field more":       func(m map[string]any) { m["extra"] = true },
		"not base64":         func(m map[string]any) { m["secret"] = "%%%" },
	} {
		var m map[string]any
		if err := json.Unmarshal(good, &m); err != nil {
			t.Fatal(err)
		}
		change(m)
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		bad := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		if err := os.WriteFile(bad, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadSecret(bad, "remote"); err == nil {
			t.Errorf("%s: LoadSecret read it", name)
		}
	}
}

func TestSaveSecretRefusesWhatIsNotKept(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "s.json")
	for _, purpose := range []string{"", "Remote", "a b", "../x", "-x", strings.Repeat("x", 33)} {
		if err := SaveSecret(path, purpose, []byte("value")); err == nil {
			t.Errorf("SaveSecret for purpose %q kept it", purpose)
		}
	}
	if err := SaveSecret(path, "remote", nil); err == nil {
		t.Error("SaveSecret kept an empty secret")
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused secret left a file: %v", err)
	}
}

// Off Windows the file's permissions keep the secret: one anybody else can
// read is refused, when read and when kept over.
func TestAKeptSecretOthersCanReadIsRefused(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("DPAPI, not the file's permissions, keeps the secret on Windows")
	}
	path := filepath.Join(t.TempDir(), "remote-secret.json")
	if err := SaveSecret(path, "remote", []byte("value")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("a new kept secret has mode %v, %v; want 0600", info.Mode().Perm(), err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSecret(path, "remote"); err == nil {
		t.Error("a secret others can read was read")
	}
	if err := SaveSecret(path, "remote", []byte("another")); err == nil {
		t.Error("a secret was kept in a file others can read")
	}
}
