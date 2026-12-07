package reconcile

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/seal"
	"github.com/Danielrp551/ruki-station/internal/workspace"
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
	// Format 1, as step 8 wrote it, is read still; format 2 adds the time
	// and the release (design, step 12, R12).
	for _, c := range []struct {
		name string
		body workspaceBody
	}{
		{"change-body.json", workspaceBody{Format: 1, Cycle: 42, Versions: wireWorkspaceVersions()}},
		{"change-body-2.json", workspaceBody{Format: 2, Cycle: 42, Time: 1765065600, Release: "v0.12.0", Versions: wireWorkspaceVersions()}},
	} {
		body, err := json.Marshal(c.body)
		if err != nil {
			t.Fatal(err)
		}
		workspaceGolden(t, c.name, append(body, '\n'))
		back, err := decodeWorkspaceBody(body)
		if err != nil || back.Cycle != 42 || back.Time != c.body.Time || back.Release != c.body.Release || !reflect.DeepEqual(back.Versions, wireWorkspaceVersions()) {
			t.Errorf("%s does not read back: %v", c.name, err)
		}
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

// What two machines' merges make, and the names of the copies they put
// beside a file, are what every machine of a group must make alike: pinned
// before a group is made where nothing is deleted (design, step 12, R12).
func TestWorkspaceMergesAndCopyNamesAreMadeAsBefore(t *testing.T) {
	t.Parallel()
	named := func(s string) wside {
		sum := sha256.Sum256([]byte(s))
		return wside{Content: seal.NameOf(wireKey, contentNameUse, sum[:]), Size: int64(len(s)), Bytes: []byte(s), Time: 1765065600e9}
	}
	cases := []struct {
		path, base, a, b string
	}{
		{"notes/plan.md", "one\ntwo\nthree\n", "one\nTWO\nthree\n", "one\ntwo\nTHREE\n"},
		{"notes/plan.md", "one\ntwo\nthree\nfour\nfive\n", "one\nTWO\nthree\nfour\nfive\n", "one\ntwo\nthree\nFOUR\nfive\n"},
		{"notes/plan.md", "a\nb\nc\n", "a\nB here\nc\n", "a\nB there\nc\n"},
		{"tools/run.sh", "echo a\necho b\necho c\n", "echo a\necho B1\necho c\n", "echo a\necho B2\necho c\n"},
		{"app/settings.json", "{\n  \"a\": 1,\n  \"b\": 2,\n  \"c\": 3\n}\n", "{\n  \"a\": 10,\n  \"b\": 2,\n  \"c\": 3\n}\n", "{\n  \"a\": 1,\n  \"b\": 2,\n  \"c\": 30\n}\n"},
		{"data/rows.csv", "id,name\n1,a\n2,b\n3,c\n", "id,name\n1,A\n2,b\n3,c\n", "id,name\n1,a\n2,b\n3,C\n"},
		{"app/config.ini", "[s]\nk=1\nj=2\n", "[s]\nk=10\nj=2\n", "[s]\nk=11\nj=2\n"},
		{".rukiignore", "*.tmp\nbuild/\n", "*.tmp\nbuild/\n*.log\n", "*.tmp\nbuild/\ndist/\n"},
		{"images/logo.png", "\x89PNG base", "\x89PNG here", "\x89PNG there"},
		{"notes/new.md", "", "made here\n", "made there\n"},
	}
	var out strings.Builder
	for _, c := range cases {
		a, b := named(c.a), named(c.b)
		var base *wside
		if c.base != "" {
			bs := named(c.base)
			base = &bs
		}
		kind := kindOf(c.path)
		merged := func(a, b wside) wmerged {
			m, needBytes := mergeByContent(kind, base, a, b)
			if needBytes {
				m = mergeLines(c.path, kind, *base, a, b)
			}
			return m
		}
		// Whichever machine gives which side, the same (found by the
		// independent review of step 12a: the pins did not say it).
		m := merged(a, b)
		if back := merged(b, a); !reflect.DeepEqual(m, back) {
			t.Errorf("%s merges otherwise with its sides the other way round", c.path)
		}
		fmt.Fprintf(&out, "== %s\ndelete %v lines %v conflicts %d\n", c.path, m.Delete, m.Lines, m.Conflicts)
		if m.Lines {
			fmt.Fprintf(&out, "keep %q\n", m.Keep.Bytes)
		} else {
			fmt.Fprintf(&out, "keep %s\n", m.Keep.Content)
		}
		for _, cp := range m.Copies {
			fmt.Fprintf(&out, "copy %s %s\n", workspace.CopyName(c.path, cp.Content), cp.Content)
		}
	}
	workspaceGolden(t, "merges.txt", []byte(out.String()))
}
