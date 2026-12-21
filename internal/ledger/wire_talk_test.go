package ledger

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// The conversations class's signed records and sealed bodies are pinned as
// the config class's are, before any group of them is made where nothing is
// deleted for 30 days (design 67). The files in testdata/talk-wire were made
// once (RUKI_WRITE_TESTDATA set, the file missing).

func talkWire(t *testing.T, name string, got []byte, make bool) []byte {
	t.Helper()
	path := filepath.Join("testdata", "talk-wire", name)
	want, err := os.ReadFile(path)
	if os.IsNotExist(err) && os.Getenv("RUKI_WRITE_TESTDATA") != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if err != nil {
		t.Fatal(err)
	}
	if !make && !bytes.Equal(got, want) {
		t.Errorf("%s is not what the conversations class wrote before:\n got %q\nwant %q", name, got, want)
	}
	return want
}

// Every kind of record the conversations class writes is signed into the same
// bytes, and none opens as memory's, the workspace's or the config group's.
func TestTalkRecordsAreWrittenAsBefore(t *testing.T) {
	t.Parallel()
	pub := wireSigner.Public().(ed25519.PublicKey)
	group := `"group":"745958385d09acb9510754c2cbdedc9e01beffb87e0affcedef0a188473936b6"`
	for _, r := range []Record{
		{Machine: laptop, Seq: 1, Epoch: 1, Kind: Genesis, Body: []byte(`{"member":{},"wrap":"AAEC","members":{},` + group + `}`)},
		{Machine: laptop, Seq: 2, Prev: wirePrev, Epoch: 1, Kind: Enroll, Body: []byte(`{"member":{},"wrap":"AwQF","members":{},` + group + `}`)},
		{Machine: laptop, Seq: 3, Prev: wirePrev, Epoch: 1, Kind: Change, Body: append([]byte{0xfb, 0xef, 0xbe, 0xff}, "a sealed body stands here"...)},
		{Machine: laptop, Seq: 4, Prev: wirePrev, Epoch: 1, Kind: Leave, Body: []byte(`{"removed":["` + laptop + `"],` + group + `}`)},
	} {
		object, err := Talk.Sign(r, wireSigner)
		if err != nil {
			t.Fatal(err)
		}
		talkWire(t, string(r.Kind)+"-record.json", object, false)
		digest := Digest(object)
		talkWire(t, string(r.Kind)+"-record.digest", []byte(hex.EncodeToString(digest[:])+"\n"), false)
		if got, err := Talk.Open(object, laptop, r.Seq, pub); err != nil || got.Kind != r.Kind || !bytes.Equal(got.Body, r.Body) {
			t.Errorf("%s: Open = %+v, %v", r.Kind, got, err)
		}
		for _, other := range []Class{Memory, Workspace, Config} {
			if _, err := other.Open(object, laptop, r.Seq, pub); err == nil {
				t.Errorf("a conversations %s record opens as the %s class's", r.Kind, other.Group())
			}
		}
	}
}

// A conversations change body sealed by this version still opens to what it held,
// bound to its record, and never as another class's.
func TestTalkBodiesStillOpen(t *testing.T) {
	t.Parallel()
	plain := []byte(`{"format":2,"cycle":42,"versions":[{"path":"C--src-demo/0f40c9db-1111-4222-8333-944445555666.jsonl/0a-aaaaaaaa.piece","content":"0a","blob":"blobs/x/0a","size":6,"time":1}]}`)
	record := Record{Machine: laptop, Seq: 3, Prev: wirePrev, Epoch: 1, Kind: Change}
	record.Body = talkWire(t, "change-body.sealed", Talk.SealBody(wireEpoch, record, plain), true)
	if got, err := Talk.OpenBody(wireEpoch, record); err != nil || !bytes.Equal(got, plain) {
		t.Errorf("the sealed body opens to %q, %v", got, err)
	}
	for _, other := range []Class{Memory, Workspace, Config} {
		if _, err := other.OpenBody(wireEpoch, record); err == nil {
			t.Errorf("a conversations body opens as the %s class's", other.Group())
		}
	}
}
