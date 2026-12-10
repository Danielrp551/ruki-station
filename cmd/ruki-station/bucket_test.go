package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/remote/s3fake"
)

// typeSecret stands in for the person at the keyboard: the next secret read
// comes from the input, as when the input is not a terminal.
func typeSecret(t *testing.T, secret string) {
	t.Helper()
	input, terminal := secretInput, secretIsTerminal
	t.Cleanup(func() { secretInput, secretIsTerminal = input, terminal })
	secretInput = strings.NewReader(secret + "\n")
	secretIsTerminal = func() bool { return false }
}

// The whole of letting a machine in and keeping memory the same through a
// bucket, from the command line: the secret is read from the input, never
// shown, and every later command needs none. Not parallel: each machine is
// its environment, and the secret's input is the program's.
func TestTheCommandLineThroughABucket(t *testing.T) {
	f := s3fake.New(t)
	f.Locked = true
	bucket := []string{"--remote", "s3://" + s3fake.Bucket + "/team/", "--endpoint", f.URL, "--key-id", s3fake.KeyID}
	laptop, pc := newMachine(t), newMachine(t)

	typeSecret(t, s3fake.Secret)
	out, errOut, code := laptop.cli(t, append([]string{"init"}, bucket...)...)
	if code != 0 {
		t.Fatalf("init: %d %s", code, errOut)
	}
	laptopFP := field(t, out, `Fingerprint: (\S+)`)
	if !strings.Contains(out, "--key-id <that machine's own key id>") || !strings.Contains(out, "s3://"+s3fake.Bucket+"/team/ --endpoint "+f.URL) {
		t.Errorf("init does not say how another machine names the bucket:\n%s", out)
	}

	typeSecret(t, s3fake.Secret)
	out, errOut, code = pc.cli(t, append([]string{"request"}, bucket...)...)
	if code != 0 {
		t.Fatalf("request: %d %s", code, errOut)
	}
	pcID, pcFP := field(t, out, `Machine:\s+(\S+)`), field(t, out, `Fingerprint: (\S+)`)
	if _, errOut, code := laptop.cli(t, "enroll", pcID, "--fingerprint", pcFP); code != 0 {
		t.Fatalf("enroll: %d %s", code, errOut)
	}
	if _, errOut, code := pc.cli(t, "join", "--fingerprint", laptopFP); code != 0 {
		t.Fatalf("join: %d %s", code, errOut)
	}

	key := "C--src-acme-billing"
	if err := os.MkdirAll(strings.TrimSuffix(laptop.memory(key, "x"), "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(laptop.memory(key, "notes.md"), []byte("- a note\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var shown strings.Builder
	for _, step := range []struct {
		m    machine
		args []string
	}{{laptop, []string{"sync"}}, {pc, []string{"sync"}}, {pc, []string{"status"}}} {
		out, errOut, code := step.m.cli(t, step.args...)
		if code != 0 {
			t.Fatalf("%v: %d %s", step.args, code, errOut)
		}
		shown.WriteString(out + errOut)
	}
	if got, err := os.ReadFile(pc.memory(key, "notes.md")); err != nil || string(got) != "- a note\n" {
		t.Errorf("the PC holds %q, %v", got, err)
	}
	if !strings.Contains(shown.String(), "s3://"+s3fake.Bucket+"/team/") {
		t.Errorf("status does not name the bucket:\n%s", shown.String())
	}
	if strings.Contains(shown.String(), s3fake.Secret) {
		t.Errorf("the secret was shown:\n%s", shown.String())
	}
}

// A bucket is named as s3://<bucket>[/<prefix>/]; a prefix typed without
// its last slash is given one.
func TestABucketIsNamedWithItsPrefix(t *testing.T) {
	for remote, want := range map[string][2]string{
		"s3://ruki":        {"ruki", ""},
		"s3://ruki/":       {"ruki", ""},
		"s3://ruki/team":   {"ruki", "team/"},
		"s3://ruki/team/":  {"ruki", "team/"},
		"s3://ruki/team/a": {"ruki", "team/a/"},
	} {
		typeSecret(t, "secret")
		endpoint, keyID, region := "https://a.r2.cloudflarestorage.com", "id", ""
		w, err := remoteArgs{remote: &remote, endpoint: &endpoint, keyID: &keyID, region: &region}.where(context.Background(), &strings.Builder{}, nil)
		if err != nil || w.S3 == nil || w.S3.Bucket != want[0] || w.S3.Prefix != want[1] {
			t.Errorf("%s = %+v, %v; want bucket %q, prefix %q", remote, w.S3, err, want[0], want[1])
		}
	}
}

// A remote named wrongly is a usage error, and the secret is asked for only
// once the rest is right.
func TestARemoteNamedWronglyIsAUsageError(t *testing.T) {
	m := newMachine(t)
	for name, args := range map[string][]string{
		"a bucket with no endpoint": {"init", "--remote", "s3://ruki", "--key-id", "id"},
		"a bucket with no key id":   {"init", "--remote", "s3://ruki", "--endpoint", "https://a.r2.cloudflarestorage.com"},
		"a folder with a key id":    {"request", "--remote", t.TempDir(), "--key-id", "id"},
		"a folder with an endpoint": {"request", "--remote", t.TempDir(), "--endpoint", "https://a.r2.cloudflarestorage.com"},
	} {
		typeSecret(t, "unused")
		if _, errOut, code := m.cli(t, args...); code != 2 {
			t.Errorf("%s: exit %d, want 2: %s", name, code, errOut)
		}
		if secretInput.(*strings.Reader).Len() == 0 {
			t.Errorf("%s: the secret was asked for before the flags were checked", name)
		}
	}
	typeSecret(t, "   ")
	if _, errOut, code := m.cli(t, "init", "--remote", "s3://ruki", "--endpoint", "https://a.r2.cloudflarestorage.com", "--key-id", "id"); code != 2 || !strings.Contains(errOut, "no secret") {
		t.Errorf("an empty secret: exit %d: %s", code, errOut)
	}
}
