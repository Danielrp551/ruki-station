package reconcile

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// The memory class's wire bytes and state are pinned below, as the version
// of 2026-12 wrote them, before the workspace class touched any file the two
// share: version ids, which both machines must compute alike or their heads
// split; the change body; the state file an older binary on the same
// machine reads; the bodies of membership. The files in
// testdata/memory-wire were made once by that version (RUKI_WRITE_TESTDATA
// set, the file missing).

func wireGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", "memory-wire", name)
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
		t.Errorf("%s is not what memory wrote before:\n got %q\nwant %q", name, got, want)
	}
}

const (
	wireLaptop = "0123456789abcdef0123456789abcdef"
	wirePC     = "fedcba9876543210fedcba9876543210"
)

var wireKey = seal.EpochKey([32]byte{0x40, 0x41, 0x42, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48, 0x49, 0x4a, 0x4b, 0x4c, 0x4d, 0x4e, 0x4f,
	0x50, 0x51, 0x52, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58, 0x59, 0x5a, 0x5b, 0x5c, 0x5d, 0x5e, 0x5f})

// wireVersions are a file's first version, an edit, the same file edited
// elsewhere, their merge, and a deletion.
func wireVersions() []Version {
	content := func(s string) (string, string) {
		return seal.Name(wireKey, []byte(s)), ledger.BlobName(wireLaptop, wireKey, []byte(s))
	}
	c1, b1 := content("first\n")
	first := Version{Path: "-C--src/memory/MEMORY.md", Content: c1, Blob: b1}
	c2, b2 := content("first\nedited here\n")
	edit := Version{Path: first.Path, Parents: []string{first.ID()}, Content: c2, Blob: b2}
	c3, b3 := content("first\nedited there\n")
	there := Version{Path: first.Path, Parents: []string{first.ID()}, Content: c3, Blob: b3}
	c4, b4 := content("first\nedited here\nedited there\n")
	parents := []string{edit.ID(), there.ID()}
	if parents[1] < parents[0] {
		parents[0], parents[1] = parents[1], parents[0]
	}
	merged := Version{Path: first.Path, Parents: parents, Content: c4, Blob: b4}
	gone := Version{Path: first.Path, Parents: []string{merged.ID()}}
	return []Version{first, edit, there, merged, gone}
}

func TestMemoryVersionsKeepTheirIDsAndBody(t *testing.T) {
	t.Parallel()
	var ids strings.Builder
	for _, v := range wireVersions() {
		if err := v.check(); err != nil {
			t.Fatal(err)
		}
		ids.WriteString(v.ID() + "\n")
	}
	wireGolden(t, "version-ids.txt", []byte(ids.String()))
	body, err := json.Marshal(changeBody{Versions: wireVersions()})
	if err != nil {
		t.Fatal(err)
	}
	wireGolden(t, "change-body.json", append(body, '\n'))
	var back changeBody
	if err := json.Unmarshal(body, &back); err != nil || !reflect.DeepEqual(back.Versions, wireVersions()) {
		t.Errorf("the body does not read back: %v", err)
	}
}

// wireState is a state as a cycle leaves it, with and without members who
// left.
func wireState(left bool) *state {
	vs := wireVersions()
	s := &state{
		Machine: wireLaptop,
		Epoch:   2,
		Wrap:    []byte("an epoch key wrapped for this machine"),
		Members: map[string]memberKeys{
			wireLaptop: {Machine: wireLaptop, Recipient: "age1pq1laptop", Signing: bytes.Repeat([]byte{1}, 32)},
			wirePC:     {Machine: wirePC, Recipient: "age1pq1pc", Signing: bytes.Repeat([]byte{2}, 32)},
		},
		Logs:     map[string]position{wireLaptop: newPosition(7, [32]byte{3}), wirePC: newPosition(5, [32]byte{4})},
		Versions: vs,
		Local:    map[string]string{vs[0].Path: vs[4].ID()},
	}
	if left {
		s.Left = map[string]departure{wirePC: {Seq: 6, Removed: []string{wirePC}, Note: "moved to another remote"}}
	}
	return s
}

func TestMemoryStateIsWrittenAsBefore(t *testing.T) {
	t.Parallel()
	for name, left := range map[string]bool{"state.json": false, "state-left.json": true} {
		dir := t.TempDir()
		if err := wireState(left).save(dir); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, stateFile))
		if err != nil {
			t.Fatal(err)
		}
		wireGolden(t, name, data)
		got, err := loadState(dir, wireLaptop)
		if err != nil {
			t.Fatal(err)
		}
		want := wireState(left)
		want.Format = got.Format
		if want.Left == nil {
			want.Left = map[string]departure{} // loading makes every map
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s does not read back as written", name)
		}
	}
}

// The bodies of membership: the format mark, an enrollment, a request.
func TestMemoryMembershipIsWrittenAsBefore(t *testing.T) {
	t.Parallel()
	s := wireState(false)
	for name, v := range map[string]any{
		"format.json":     formatMark{Format: remoteFormat},
		"enrollment.json": enrollment{Member: s.Members[wirePC], Wrap: s.Wrap, Members: s.Members},
		"request.json":    request{Keys: []byte(`{"machine":"` + wirePC + `"}`), Signature: bytes.Repeat([]byte{9}, 64)},
	} {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		wireGolden(t, name, append(data, '\n'))
	}
}
