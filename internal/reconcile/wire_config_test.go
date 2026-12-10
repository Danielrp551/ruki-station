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

// The config class's permanent bytes are pinned before any config group is
// made where nothing is ever deleted (design 28, the order against risk 1
// of the code map): the remote's mark, a request, and version ids. The
// files in testdata/config-wire were made once (RUKI_WRITE_TESTDATA set, the
// file missing).
func configGolden(t *testing.T, name string, got []byte) {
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
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is not what the config class wrote before:\n got %q\nwant %q", name, got, want)
	}
}

func TestConfigBytesAreWrittenAsBefore(t *testing.T) {
	t.Parallel()
	data, err := json.Marshal(markOf(ledger.Config))
	if err != nil {
		t.Fatal(err)
	}
	configGolden(t, "format.json", append(data, '\n'))
	if string(data) != `{"format":2,"class":"c1"}` {
		t.Errorf("the config remote's mark is %s", data)
	}
	signer := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x10}, ed25519.SeedSize))
	keys := memberKeys{Machine: wirePC, Recipient: "age1pq1pc", Signing: signer.Public().(ed25519.PublicKey)}
	object, err := requestOf(keys, signer, ledger.Config)
	if err != nil {
		t.Fatal(err)
	}
	configGolden(t, "request.json", append(object, '\n'))
	for _, other := range []ledger.Class{ledger.Memory, ledger.Workspace} {
		if o, err := requestOf(keys, signer, other); err != nil || bytes.Equal(o, object) {
			t.Errorf("the %s class's request is the config class's: %v", other.Group(), err)
		}
	}
	id := classID(ledger.Config)
	var ids strings.Builder
	for _, v := range wireWorkspaceVersions() {
		if id(v) == workspaceID(v) || id(v) == v.ID() {
			t.Errorf("a config version's id is another class's: %s", v.Path)
		}
		ids.WriteString(id(v) + "\n")
	}
	configGolden(t, "version-ids.txt", []byte(ids.String()))
}
