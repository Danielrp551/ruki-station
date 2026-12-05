package reconcile

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// The workspace class's permanent bytes are pinned below, as step 8 wrote
// them, before any workspace group was made where nothing is ever deleted
// (design, step 8, revision item 4; found by its independent review): the
// remote's mark, a request, the bodies of membership with their group,
// version ids and a change body. A later step that changed one would leave
// the groups made before it unreadable, or unable to take a machine in.
// The files in testdata/workspace-wire were made once (RUKI_WRITE_TESTDATA
// set, the file missing).

func workspaceGolden(t *testing.T, name string, got []byte) {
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
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is not what the workspace wrote before:\n got %q\nwant %q", name, got, want)
	}
}

// wireWorkspaceVersions are a file's first version, an edit, the same file
// edited elsewhere, their merge, a deletion, and a rename's arrival.
func wireWorkspaceVersions() []Version {
	at := int64(1764892800) * 1e9
	content := func(s string) (string, string) {
		sum := sha256.Sum256([]byte(s))
		return seal.NameOf(wireKey, contentNameUse, sum[:]), ledger.BlobNameV2(wireLaptop, wireKey, sum, "")
	}
	c1, b1 := content("first\n")
	first := Version{Path: "acme/notes.md", Content: c1, Blob: b1, Size: 6, Time: at}
	c2, b2 := content("first\nedited here\n")
	edit := Version{Path: first.Path, Parents: []string{workspaceID(first)}, Content: c2, Blob: b2, Size: 18, Time: at + 1}
	c3, b3 := content("first\nedited there\n")
	there := Version{Path: first.Path, Parents: []string{workspaceID(first)}, Content: c3, Blob: b3, Size: 19, Zone: 3, Time: at + 2}
	c4, b4 := content("first\nedited here\nedited there\n")
	parents := []string{workspaceID(edit), workspaceID(there)}
	if parents[1] < parents[0] {
		parents[0], parents[1] = parents[1], parents[0]
	}
	merged := Version{Path: first.Path, Parents: parents, Content: c4, Blob: b4, Size: 31, Time: at + 3}
	gone := Version{Path: first.Path, Parents: []string{workspaceID(merged)}}
	moved := Version{Path: "acme/old/notes.md", Content: c4, Blob: b4, Size: 31, Time: at + 3}
	return []Version{first, edit, there, merged, gone, moved}
}

func TestWorkspaceVersionsKeepTheirIDsAndBody(t *testing.T) {
	t.Parallel()
	var ids strings.Builder
	for _, v := range wireWorkspaceVersions() {
		if err := checkWorkspaceVersion(v); err != nil {
			t.Fatal(err)
		}
		ids.WriteString(workspaceID(v) + "\n")
	}
	workspaceGolden(t, "version-ids.txt", []byte(ids.String()))
	body, err := json.Marshal(workspaceBody{Format: workspaceBodyFormat, Cycle: 42, Versions: wireWorkspaceVersions()})
	if err != nil {
		t.Fatal(err)
	}
	workspaceGolden(t, "change-body.json", append(body, '\n'))
	back, err := decodeWorkspaceBody(body)
	if err != nil || back.Cycle != 42 || !reflect.DeepEqual(back.Versions, wireWorkspaceVersions()) {
		t.Errorf("the body does not read back: %v", err)
	}
}

// The bodies of membership, with their group: the remote's mark, an
// enrollment (a genesis's is one), a leave, a request.
func TestWorkspaceMembershipIsWrittenAsBefore(t *testing.T) {
	t.Parallel()
	s := wireState(false)
	group := groupDigest(wireKey)
	for name, v := range map[string]any{
		"format.json":     markOf(ledger.Workspace),
		"enrollment.json": enrollment{Member: s.Members[wirePC], Wrap: s.Wrap, Members: s.Members, Group: group},
		"leave.json":      leaveBody{Removed: []string{wirePC}, Note: "moved to another remote", Group: group},
	} {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		workspaceGolden(t, name, append(data, '\n'))
	}
	// A request, signed by a key of fixed seed: Ed25519 signs the same bytes
	// into the same signature, and a request is stored once for good. Found
	// by the independent review of step 8a: its signature was not pinned.
	signer := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x10}, ed25519.SeedSize))
	keys := memberKeys{Machine: wirePC, Recipient: "age1pq1pc", Signing: signer.Public().(ed25519.PublicKey)}
	object, err := requestOf(keys, signer, ledger.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	workspaceGolden(t, "request.json", append(object, '\n'))
	if memory, err := requestOf(keys, signer, ledger.Memory); err != nil || bytes.Equal(memory, object) {
		t.Errorf("memory's request is the workspace's: %v", err)
	}
	workspaceGolden(t, "group.txt", []byte(group+"\n"+groupCode(wireKey)+"\n"))
}
