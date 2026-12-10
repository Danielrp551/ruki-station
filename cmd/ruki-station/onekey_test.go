package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/remote/s3fake"
)

// One access key is given once per machine, by every command that sets a
// group up: the laptop types it for the config group, and its memory group
// takes it; --ask-secret asks for it all the same, and says the other groups
// keep their own; the PC types it for its workspace request, and its memory
// and config requests take it (design 31, C2). Not parallel: the secret's
// input is the program's.
func TestOneAccessKeyIsGivenOncePerMachine(t *testing.T) {
	f := s3fake.New(t)
	bucket := func(prefix string) []string {
		return []string{"--remote", "s3://" + s3fake.Bucket + "/" + prefix + "/", "--endpoint", f.URL, "--key-id", s3fake.KeyID}
	}
	laptop, pc := newMachine(t), newMachine(t)
	var shown strings.Builder
	step := func(m machine, input string, wantAsked bool, args ...string) string {
		t.Helper()
		typeSecret(t, input)
		out, errs, code := m.cli(t, args...)
		if code != 0 {
			t.Fatalf("%v: %d %s", args, code, errs)
		}
		if asked := secretInput.(*strings.Reader).Len() == 0; asked != wantAsked {
			t.Errorf("%v: asked for the secret %v, want %v: %s", args, asked, wantAsked, errs)
		}
		shown.WriteString(out + errs)
		return errs
	}
	kept := "access key " + s3fake.KeyID + " that this machine keeps for its "

	step(laptop, s3fake.Secret, true, append([]string{"config", "init"}, bucket("c1")...)...)
	if errs := step(laptop, "", false, append([]string{"init"}, bucket("g1")...)...); !strings.Contains(errs, kept+"config group") {
		t.Errorf("init did not say whose secret it took: %s", errs)
	}
	args := append(append([]string{"workspace", "init"}, bucket("w1")...), "--ask-secret", "--root", laptop.root(t))
	if errs := step(laptop, s3fake.Secret, true, args...); !strings.Contains(errs, "memory and config groups also keep a secret for the access key "+s3fake.KeyID) {
		t.Errorf("workspace init --ask-secret did not name the other groups: %s", errs)
	}

	step(pc, s3fake.Secret, true, append(append([]string{"workspace", "request"}, bucket("w1")...), "--root", pc.root(t))...)
	if errs := step(pc, "", false, append([]string{"request"}, bucket("g1")...)...); !strings.Contains(errs, kept+"workspace group") {
		t.Errorf("request did not say whose secret it took: %s", errs)
	}
	// A kept secret the bucket refuses is said, and passed over.
	if err := identity.SaveSecret(filepath.Join(pc.ruki, "sync", "remote-secret.json"), "remote", []byte("not the secret")); err != nil {
		t.Fatal(err)
	}
	errs := step(pc, "", false, append([]string{"config", "request"}, bucket("c1")...)...)
	if !strings.Contains(errs, "The bucket refuses the secret of the "+kept+"memory group: it was rolled") || !strings.Contains(errs, kept+"workspace group") {
		t.Errorf("config request did not say whose secret was refused and whose it took: %s", errs)
	}
	if strings.Contains(shown.String(), s3fake.Secret) {
		t.Errorf("the secret was shown:\n%s", shown.String())
	}

	typeSecret(t, "unused")
	if _, errs, code := laptop.cli(t, "request", "--remote", t.TempDir(), "--ask-secret"); code != 2 || !strings.Contains(errs, "--ask-secret are for a bucket") {
		t.Errorf("--ask-secret with a folder: %d %s", code, errs)
	}
}
