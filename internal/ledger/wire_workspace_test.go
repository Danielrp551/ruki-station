package ledger

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// The workspace class's signed records and sealed bodies are pinned below,
// as step 8 wrote them, before any workspace group was made where nothing is
// ever deleted. Found by the independent review of step 8a: every purpose
// behind them could change with every test passing, and a group made before
// would be unreadable after. The files in testdata/workspace-wire were made
// once (RUKI_WRITE_TESTDATA set, the file missing).

func workspaceWire(t *testing.T, name string, got []byte, make bool) []byte {
	t.Helper()
	path := filepath.Join("testdata", "workspace-wire", name)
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
		t.Errorf("%s is not what the workspace wrote before:\n got %q\nwant %q", name, got, want)
	}
	return want
}

// Every kind of record the workspace writes is signed into the same bytes,
// and none opens as memory's.
func TestWorkspaceRecordsAreWrittenAsBefore(t *testing.T) {
	t.Parallel()
	pub := wireSigner.Public().(ed25519.PublicKey)
	group := `"group":"745958385d09acb9510754c2cbdedc9e01beffb87e0affcedef0a188473936b6"`
	for _, r := range []Record{
		{Machine: laptop, Seq: 1, Epoch: 1, Kind: Genesis, Body: []byte(`{"member":{},"wrap":"AAEC","members":{},` + group + `}`)},
		{Machine: laptop, Seq: 2, Prev: wirePrev, Epoch: 1, Kind: Enroll, Body: []byte(`{"member":{},"wrap":"AwQF","members":{},` + group + `}`)},
		{Machine: laptop, Seq: 3, Prev: wirePrev, Epoch: 1, Kind: Change, Body: append([]byte{0xfb, 0xef, 0xbe, 0xff}, "a sealed body stands here"...)},
		{Machine: laptop, Seq: 4, Prev: wirePrev, Epoch: 1, Kind: Leave, Body: []byte(`{"removed":["` + laptop + `"],` + group + `}`)},
	} {
		object, err := Workspace.Sign(r, wireSigner)
		if err != nil {
			t.Fatal(err)
		}
		workspaceWire(t, string(r.Kind)+"-record.json", object, false)
		digest := Digest(object)
		workspaceWire(t, string(r.Kind)+"-record.digest", []byte(hex.EncodeToString(digest[:])+"\n"), false)
		if got, err := Workspace.Open(object, laptop, r.Seq, pub); err != nil || got.Kind != r.Kind || !bytes.Equal(got.Body, r.Body) {
			t.Errorf("%s: Open = %+v, %v", r.Kind, got, err)
		}
		if _, err := Memory.Open(object, laptop, r.Seq, pub); err == nil {
			t.Errorf("a workspace %s record opens as memory's", r.Kind)
		}
	}
}

// A workspace change body sealed by this version still opens to what it
// held, bound to its record, and never as memory's.
func TestWorkspaceBodiesStillOpen(t *testing.T) {
	t.Parallel()
	plain := []byte(`{"format":1,"cycle":42,"versions":[{"path":"acme/notes.md","content":"0a","blob":"blobs/x/0a","size":6,"time":1}]}`)
	record := Record{Machine: laptop, Seq: 3, Prev: wirePrev, Epoch: 1, Kind: Change}
	record.Body = workspaceWire(t, "change-body.sealed", Workspace.SealBody(wireEpoch, record, plain), true)
	if got, err := Workspace.OpenBody(wireEpoch, record); err != nil || !bytes.Equal(got, plain) {
		t.Errorf("the sealed body opens to %q, %v", got, err)
	}
	if _, err := Memory.OpenBody(wireEpoch, record); err == nil {
		t.Error("a workspace body opens as memory's")
	}
	other := record
	other.Seq = 4
	if _, err := Workspace.OpenBody(wireEpoch, other); err == nil {
		t.Error("the sealed body opens for another record")
	}
}
