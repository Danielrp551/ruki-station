package identity

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func create(t *testing.T) (string, *Identity) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "identity.json")
	id, err := Create(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, id
}

func same(a, b *Identity) bool {
	return a.Machine == b.Machine && a.Age.String() == b.Age.String() && bytes.Equal(a.Signing, b.Signing)
}

func TestAnIdentityLoadsAsItWasMade(t *testing.T) {
	t.Parallel()
	path, made := create(t)
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !same(made, loaded) {
		t.Error("the loaded identity is not the one made")
	}
	if made.Public().Fingerprint() != loaded.Public().Fingerprint() {
		t.Error("the fingerprint changed on loading")
	}
	if !machineID.MatchString(made.Machine) {
		t.Errorf("machine id %q", made.Machine)
	}
	other, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if other.Machine == made.Machine || other.Age.String() == made.Age.String() || bytes.Equal(other.Signing, made.Signing) {
		t.Error("two new identities share an id or a key")
	}
}

// A machine that lost its identity would be a new machine to every other,
// and its log on the remote would stop.
func TestAnIdentityIsNeverReplaced(t *testing.T) {
	t.Parallel()
	path, first := create(t)
	if _, err := Create(path); !errors.Is(err, fs.ErrExist) {
		t.Errorf("a second Create = %v, want an error matching fs.ErrExist", err)
	}
	loaded, err := Load(path)
	if err != nil || !same(first, loaded) {
		t.Errorf("after a refused Create the identity is not the first (%v)", err)
	}
	if _, err := Create(filepath.Join(t.TempDir(), "missing", "identity.json")); err == nil {
		t.Error("Create made the folder it was given")
	}
	if _, err := Load(filepath.Join(t.TempDir(), "none.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Load of a missing identity = %v, want an error matching fs.ErrNotExist", err)
	}
}

// rewrite changes the identity file at path as change says.
func rewrite(t *testing.T, path string, change func(m map[string]any)) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	change(m)
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAnAlteredIdentityFileIsRefused(t *testing.T) {
	t.Parallel()
	other, err := New()
	if err != nil {
		t.Fatal(err)
	}
	otherSigning := base64.StdEncoding.EncodeToString(other.Signing.Public().(ed25519.PublicKey))
	for name, c := range map[string]struct {
		change func(m map[string]any)
		want   string
	}{
		"newer format":       {func(m map[string]any) { m["format"] = 2 }, "newer version"},
		"unknown format":     {func(m map[string]any) { m["format"] = 0 }, "does not know"},
		"machine id":         {func(m map[string]any) { m["machine"] = "Laptop" }, "machine id"},
		"another recipient":  {func(m map[string]any) { m["recipient"] = other.Age.Recipient().String() }, "altered"},
		"another signing":    {func(m map[string]any) { m["signing"] = otherSigning }, "altered"},
		"another protection": {func(m map[string]any) { m["protection"] = "keychain" }, "never copied"},
		"secret not base64":  {func(m map[string]any) { m["secret"] = "%%%" }, "base64"},
		"secret replaced":    {func(m map[string]any) { m["secret"] = base64.StdEncoding.EncodeToString([]byte("junk")) }, ""},
		"unknown field":      {func(m map[string]any) { m["label"] = "x" }, "not an identity file"},
		"field missing":      {func(m map[string]any) { delete(m, "machine") }, "machine id"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path, _ := create(t)
			rewrite(t, path, c.change)
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Load = %v, want an error saying %q", err, c.want)
			}
		})
	}
	// A whole identity with anything after it is not an identity file.
	path, _ := create(t)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, `{"format":1}`...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("an identity followed by more JSON loads")
	}
	for name, data := range map[string]string{"empty": "", "truncated": `{"format":1,"mach`, "two objects": "{}{}", "not json": "AGE-SECRET-KEY"} {
		path := filepath.Join(t.TempDir(), "identity.json")
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Errorf("%s: Load succeeded", name)
		}
	}
}

// The secret keys, the fingerprint aside, must never show when an identity
// is printed.
func TestPrintingAnIdentityShowsNoSecret(t *testing.T) {
	t.Parallel()
	id, err := New()
	if err != nil {
		t.Fatal(err)
	}
	// Exactly these, so a secret cannot show in a form nobody thought to
	// search for.
	plain := "machine " + id.Machine
	goSyntax := "identity.Identity{Machine: " + id.Machine + "}"
	for verb, want := range map[string]string{"%v": plain, "%+v": plain, "%s": plain, "%#v": goSyntax} {
		for _, v := range []any{id, *id} {
			if out := fmt.Sprintf(verb, v); out != want {
				t.Errorf("%s of %T = %s, want %s", verb, v, out, want)
			}
		}
	}
}

// The vector was computed by internal/seal/testdata/reference.py.
func TestFingerprint(t *testing.T) {
	t.Parallel()
	signing := make([]byte, 32)
	for i := range signing {
		signing[i] = byte(i)
	}
	const machine, recipient = "0123456789abcdef0123456789abcdef", "age1pq1example"
	if got := fingerprint(machine, recipient, signing); got != "DTKF-FH2U-JNLA-PGZC" {
		t.Errorf("fingerprint = %s, want DTKF-FH2U-JNLA-PGZC", got)
	}
	changed := bytes.Clone(signing)
	changed[0] ^= 1
	base := fingerprint(machine, recipient, signing)
	for name, f := range map[string]string{
		"machine":   fingerprint("1123456789abcdef0123456789abcdef", recipient, signing),
		"recipient": fingerprint(machine, "age1pq1examplf", signing),
		"signing":   fingerprint(machine, recipient, changed),
	} {
		if f == base {
			t.Errorf("changing the %s leaves the fingerprint as it was", name)
		}
	}
	id, err := New()
	if err != nil {
		t.Fatal(err)
	}
	if fp := id.Public().Fingerprint(); !regexp.MustCompile(`^[A-Z2-7]{4}(-[A-Z2-7]{4}){3}$`).MatchString(fp) {
		t.Errorf("fingerprint %q is not four groups of four base32 characters", fp)
	}
}
