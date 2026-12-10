package ledger

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// The config class's signed records and sealed bodies are pinned as the
// workspace's are, before any config group is made where nothing is ever
// deleted (design 28, the order against risk 1 of the code map). The files
// in testdata/config-wire were made once (RUKI_WRITE_TESTDATA set, the file
// missing).

func configWire(t *testing.T, name string, got []byte, make bool) []byte {
	t.Helper()
	path := filepath.Join("testdata", "config-wire", name)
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
		t.Errorf("%s is not what the config class wrote before:\n got %q\nwant %q", name, got, want)
	}
	return want
}

// Every kind of record the config class writes is signed into the same
// bytes, and none opens as memory's or the workspace's.
func TestConfigRecordsAreWrittenAsBefore(t *testing.T) {
	t.Parallel()
	pub := wireSigner.Public().(ed25519.PublicKey)
	group := `"group":"745958385d09acb9510754c2cbdedc9e01beffb87e0affcedef0a188473936b6"`
	for _, r := range []Record{
		{Machine: laptop, Seq: 1, Epoch: 1, Kind: Genesis, Body: []byte(`{"member":{},"wrap":"AAEC","members":{},` + group + `}`)},
		{Machine: laptop, Seq: 2, Prev: wirePrev, Epoch: 1, Kind: Enroll, Body: []byte(`{"member":{},"wrap":"AwQF","members":{},` + group + `}`)},
		{Machine: laptop, Seq: 3, Prev: wirePrev, Epoch: 1, Kind: Change, Body: append([]byte{0xfb, 0xef, 0xbe, 0xff}, "a sealed body stands here"...)},
		{Machine: laptop, Seq: 4, Prev: wirePrev, Epoch: 1, Kind: Leave, Body: []byte(`{"removed":["` + laptop + `"],` + group + `}`)},
	} {
		object, err := Config.Sign(r, wireSigner)
		if err != nil {
			t.Fatal(err)
		}
		configWire(t, string(r.Kind)+"-record.json", object, false)
		digest := Digest(object)
		configWire(t, string(r.Kind)+"-record.digest", []byte(hex.EncodeToString(digest[:])+"\n"), false)
		if got, err := Config.Open(object, laptop, r.Seq, pub); err != nil || got.Kind != r.Kind || !bytes.Equal(got.Body, r.Body) {
			t.Errorf("%s: Open = %+v, %v", r.Kind, got, err)
		}
		for _, other := range []Class{Memory, Workspace} {
			if _, err := other.Open(object, laptop, r.Seq, pub); err == nil {
				t.Errorf("a config %s record opens as the %s class's", r.Kind, other.Group())
			}
		}
	}
}

// A config change body sealed by this version still opens to what it held,
// bound to its record, and never as another class's.
func TestConfigBodiesStillOpen(t *testing.T) {
	t.Parallel()
	plain := []byte(`{"format":2,"cycle":42,"versions":[{"path":"profiles/work/settings.json","content":"0a","blob":"blobs/x/0a","size":6,"time":1}]}`)
	record := Record{Machine: laptop, Seq: 3, Prev: wirePrev, Epoch: 1, Kind: Change}
	record.Body = configWire(t, "change-body.sealed", Config.SealBody(wireEpoch, record, plain), true)
	if got, err := Config.OpenBody(wireEpoch, record); err != nil || !bytes.Equal(got, plain) {
		t.Errorf("the sealed body opens to %q, %v", got, err)
	}
	for _, other := range []Class{Memory, Workspace} {
		if _, err := other.OpenBody(wireEpoch, record); err == nil {
			t.Errorf("a config body opens as the %s class's", other.Group())
		}
	}
}
