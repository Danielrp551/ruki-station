package reconcile

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
)

// The conversations class's permanent bytes are pinned before any group of
// them is made (design 67): the remote's mark, a request, and version ids.
// The files in testdata/talk-wire were made once (RUKI_WRITE_TESTDATA set,
// the file missing).
func talkGolden(t *testing.T, name string, got []byte) {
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
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is not what the conversations class wrote before:\n got %q\nwant %q", name, got, want)
	}
}

func TestTalkBytesAreWrittenAsBefore(t *testing.T) {
	t.Parallel()
	data, err := json.Marshal(markOf(ledger.Talk))
	if err != nil {
		t.Fatal(err)
	}
	talkGolden(t, "format.json", append(data, '\n'))
	if string(data) != `{"format":2,"class":"t1"}` {
		t.Errorf("the conversations remote's mark is %s", data)
	}
	signer := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x10}, ed25519.SeedSize))
	keys := memberKeys{Machine: wirePC, Recipient: "age1pq1pc", Signing: signer.Public().(ed25519.PublicKey)}
	object, err := requestOf(keys, signer, ledger.Talk)
	if err != nil {
		t.Fatal(err)
	}
	talkGolden(t, "request.json", append(object, '\n'))
	for _, other := range []ledger.Class{ledger.Memory, ledger.Workspace, ledger.Config} {
		if o, err := requestOf(keys, signer, other); err != nil || bytes.Equal(o, object) {
			t.Errorf("the %s class's request is the conversations class's: %v", other.Group(), err)
		}
	}
	id := classID(ledger.Talk)
	var ids strings.Builder
	for _, v := range wireWorkspaceVersions() {
		if id(v) == workspaceID(v) || id(v) == v.ID() {
			t.Errorf("a conversations version's id is another class's: %s", v.Path)
		}
		ids.WriteString(id(v) + "\n")
	}
	talkGolden(t, "version-ids.txt", []byte(ids.String()))
}
