package station

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/remote/s3fake"
)

func fakeBucket(t *testing.T) (*s3fake.Server, remote.S3Config) {
	t.Helper()
	f := s3fake.New(t)
	f.Locked = true
	return f, remote.S3Config{Endpoint: f.URL, Bucket: s3fake.Bucket, KeyID: s3fake.KeyID}
}

// Two machines keep their memory the same through a bucket, as through a
// folder: init, request, enroll, join and sync, the secret given once, to
// the command that names the bucket.
func TestTwoMachinesKeepTheirMemoryTheSameThroughABucket(t *testing.T) {
	t.Parallel()
	_, c := fakeBucket(t)
	laptop, pc := machineAt(t), machineAt(t)
	laptopFP, err := laptop.Init(ctx, Bucket(c, s3fake.Secret))
	if err != nil {
		t.Fatal(err)
	}
	id, pcFP, err := pc.Request(ctx, Bucket(c, s3fake.Secret))
	if err != nil {
		t.Fatal(err)
	}
	if asking, err := laptop.Requests(ctx); err != nil || !slices.Equal(asking, []string{id}) {
		t.Fatalf("Requests = %v, %v", asking, err)
	}
	if fp, err := laptop.Enroll(ctx, id, pcFP); err != nil || fp != laptopFP {
		t.Fatalf("Enroll = %s, %v", fp, err)
	}
	if err := pc.Join(ctx, laptopFP); err != nil {
		t.Fatal(err)
	}
	writeMemory(t, laptop, "C--src-acme-billing", "notes.md", "---\nname: notes\n---\nA note.\n")
	if r, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil || r.Published != 1 {
		t.Fatalf("the laptop's sync published %d: %v", r.Published, err)
	}
	if r, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil || len(r.Written) != 1 {
		t.Fatalf("the PC's sync wrote %v: %v", r.Written, err)
	}
	if got, _ := readMemory(t, pc, "C--src-acme-billing", "notes.md"); got != "---\nname: notes\n---\nA note.\n" {
		t.Errorf("the PC holds %q", got)
	}
	st, err := pc.Status()
	if err != nil || st.Remote != c.String() || len(st.Members) != 2 {
		t.Errorf("status = %+v, %v; want the remote %s", st, err, c)
	}
}

// The bucket is recorded in remote.json in a format a version that knows
// folders only refuses; the secret never is: it is kept apart, sealed, and
// read from there by every later command. A folder is still recorded as it
// always was.
func TestABucketsSecretIsKeptApart(t *testing.T) {
	t.Parallel()
	_, c := fakeBucket(t)
	s := machineAt(t)
	if _, err := s.Init(ctx, Bucket(c, s3fake.Secret)); err != nil {
		t.Fatal(err)
	}
	record, err := os.ReadFile(s.configPath())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(record, []byte(s3fake.Secret)) {
		t.Errorf("remote.json holds the secret:\n%s", record)
	}
	var got struct {
		Format int    `json:"format"`
		Folder string `json:"folder"`
	}
	if err := json.Unmarshal(record, &got); err != nil || got.Format != 2 || got.Folder != "" {
		t.Errorf("remote.json = %s (%v); want format 2 and no folder", record, err)
	}
	if _, err := os.Stat(s.secretPath()); err != nil {
		t.Errorf("the secret is not kept: %v", err)
	}
	// A later command is given no secret, and needs none.
	writeMemory(t, s, "C--src-a", "a.md", "- note\n")
	if r, err := s.Sync(ctx, DefaultPolicy(), false); err != nil || r.Published != 1 {
		t.Errorf("a sync with the kept secret = %+v, %v", r, err)
	}

	f := machineAt(t)
	folder := t.TempDir()
	if _, err := f.Init(ctx, Folder(folder)); err != nil {
		t.Fatal(err)
	}
	record, err = os.ReadFile(f.configPath())
	if err != nil || !bytes.Contains(record, []byte(`"format": 1`)) || bytes.Contains(record, []byte(`"s3"`)) {
		t.Errorf("a folder is recorded as %s (%v)", record, err)
	}
	if _, err := os.Stat(f.secretPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a folder left a secret: %v", err)
	}
}

// A bucket named with no secret, or with a wrong one, is not kept, and
// nothing of it is left: the right one is taken after.
func TestABucketThatFailsIsNotKept(t *testing.T) {
	t.Parallel()
	_, c := fakeBucket(t)
	s := machineAt(t)
	if _, err := s.Init(ctx, Bucket(c, "")); err == nil || !strings.Contains(err.Error(), "secret of the bucket's access key is needed") {
		t.Errorf("init with no secret = %v", err)
	}
	if _, err := s.Init(ctx, Bucket(c, "a-wrong-secret")); err == nil {
		t.Error("init with a wrong secret succeeded")
	}
	for _, path := range []string{s.configPath(), s.secretPath()} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a failed init left %s: %v", filepath.Base(path), err)
		}
	}
	if _, err := s.Init(ctx, Bucket(c, s3fake.Secret)); err != nil {
		t.Errorf("init with the right secret after = %v", err)
	}
}

// A machine keeps one remote: a bucket is refused to a machine on a folder,
// another bucket to one on a bucket; the same bucket named again is the
// same remote, and its secret given again replaces the one kept.
func TestAMachineOnABucketKeepsIt(t *testing.T) {
	t.Parallel()
	_, c := fakeBucket(t)
	if _, err := machineAt(t).Init(ctx, Bucket(c, s3fake.Secret)); err != nil {
		t.Fatal(err)
	}
	s := machineAt(t)
	id1, _, err := s.Request(ctx, Bucket(c, s3fake.Secret))
	if err != nil {
		t.Fatal(err)
	}
	if id2, _, err := s.Request(ctx, Bucket(c, "")); err != nil || id2 != id1 {
		t.Errorf("the same bucket again, with the secret kept = %s, %v; want %s", id2, err, id1)
	}
	other := c
	other.Prefix = "elsewhere/"
	if _, _, err := s.Request(ctx, Bucket(other, s3fake.Secret)); err == nil || !strings.Contains(err.Error(), "already synchronizes") {
		t.Errorf("a request through another bucket = %v", err)
	}
	if _, _, err := s.Request(ctx, Folder(t.TempDir())); err == nil || !strings.Contains(err.Error(), "already synchronizes") {
		t.Errorf("a request through a folder = %v", err)
	}
	f := machineAt(t)
	if _, err := f.Init(ctx, Folder(t.TempDir())); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.Request(ctx, Bucket(c, s3fake.Secret)); err == nil || !strings.Contains(err.Error(), "already synchronizes") {
		t.Errorf("a machine on a folder requesting a bucket = %v", err)
	}
}

// A record of a remote this program does not know is refused, never read as
// some other remote.
func TestARecordOfAnUnknownRemoteIsRefused(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	if _, err := s.Init(ctx, Folder(t.TempDir())); err != nil {
		t.Fatal(err)
	}
	for name, record := range map[string]string{
		"another format":       `{"format": 3, "folder": "C:\\ruki"}`,
		"a bucket in format 1": `{"format": 1, "s3": {"endpoint": "https://a", "bucket": "ruki", "key_id": "id"}}`,
		"a folder in format 2": `{"format": 2, "folder": "C:\\ruki"}`,
		"both":                 `{"format": 2, "folder": "C:\\ruki", "s3": {"endpoint": "https://a", "bucket": "ruki", "key_id": "id"}}`,
		"neither":              `{"format": 1}`,
		"not JSON":             `format 1`,
	} {
		if err := os.WriteFile(s.configPath(), []byte(record), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Status(); err == nil || !strings.Contains(err.Error(), "not a remote this program knows") {
			t.Errorf("%s: Status = %v", name, err)
		}
	}
}

// Printing a Where never shows its secret.
func TestAWhereNeverShowsItsSecret(t *testing.T) {
	t.Parallel()
	const secret = "the-secret-in-a-where"
	w := Bucket(remote.S3Config{Endpoint: "https://a.r2.cloudflarestorage.com", Bucket: "ruki", KeyID: "id"}, secret)
	type holder struct{ where Where }
	for _, text := range []string{w.String(), fmt.Sprint(w), fmt.Sprintf("%+v", w), fmt.Sprintf("%#v", w), fmt.Sprintf("%+v", holder{w}), fmt.Sprintf("%#v", holder{w})} {
		if strings.Contains(text, secret) {
			t.Errorf("the secret was shown: %s", text)
		}
	}
}

// An init run again with a secret the bucket refuses says so, and leaves the
// kept secret as it was (found by the independent review of the 14c5 fixes:
// it replaced a good secret with the wrong one, and every cycle was refused).
func TestAnInitAgainWithARefusedSecretKeepsTheGoodOne(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	_, c := fakeBucket(t)
	if _, err := s.Init(ctx, Bucket(c, s3fake.Secret)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Init(ctx, Bucket(c, "not the secret")); err == nil || !strings.Contains(err.Error(), "SignatureDoesNotMatch") {
		t.Errorf("an init again with another secret: %v", err)
	}
	kept, err := identity.LoadSecret(s.secretPath(), secretPurpose)
	if err != nil || string(kept) != s3fake.Secret {
		t.Errorf("the kept secret was replaced: %v", err)
	}
	m, err := s.member()
	if err != nil {
		t.Fatal(err)
	}
	if err := reconcile.CheckRemote(ctx, m.Remote, m.Class); err != nil {
		t.Errorf("the machine no longer reads its remote: %v", err)
	}
}
