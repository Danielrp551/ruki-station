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
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The local files a workspace machine keeps, which an installed release
// reads strictly (DisallowUnknownFields), are pinned as the release before
// step 14c wrote them: a root's marker and the store's head. Found by the
// independent review of step 14c's design: the proof that generalizing to N
// groups changed no byte missed both, and a machine going back to its
// installed release would refuse its own state. Made once with that
// release's code (RUKI_WRITE_TESTDATA set, the files missing).
func TestTheLocalFilesAreWrittenAsBefore(t *testing.T) {
	root := t.TempDir()
	mark := rootMark{Format: 1, Group: "f3a9c2", Machine: "4b8e0d1c2a3f4e5d6c7b8a9f0e1d2c3b", Cycle: 42}
	if err := writeRootMark(root, mark); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, workspace.RootMarker))
	if err != nil {
		t.Fatal(err)
	}
	workspaceGolden(t, "root-mark.json", data)

	// Every field of the state set, read as a release reads it: a field
	// renamed or added would not decode, and one encoded otherwise would
	// not match.
	literal := `{"format": 1, "machine": "4b8e0d1c2a3f4e5d6c7b8a9f0e1d2c3b", "epoch": 3, "wrap": "d3JhcA==",
		"members": {"4b8e0d1c2a3f4e5d6c7b8a9f0e1d2c3b": {"machine": "4b8e0d1c2a3f4e5d6c7b8a9f0e1d2c3b", "recipient": "age1x", "signing": "c2ln"}},
		"logs": {"4b8e0d1c2a3f4e5d6c7b8a9f0e1d2c3b": {"seq": 9, "digest": "abc", "size": 120, "tag": "t"}},
		"versions": [], "local": {},
		"left": {"0a0b0c0d0e0f0a0b0c0d0e0f0a0b0c0d": {"seq": 2, "removed": ["x"], "note": "gone"}},
		"class": "w1", "cycle": 17, "settling": true, "approved": "ABCD1234", "approvedAt": 1764892800, "looks": 5,
		"markers": {"a.md": true}, "copiesSaid": ["b.md"], "copiesLet": ["c.md"],
		"sendUsed": {"change": 4, "edits": 1, "restored": 2, "newFiles": 3, "deleted": 4, "newBytes": 5},
		"sendDay": [{"at": 1764892800, "newBytes": 6, "versions": 7}],
		"vanished": {"d": 1}, "released": {"e": 2},
		"capped": {"f": {"removed": 3, "overwritten": 4}}, "through": {"g": {"removed": 5, "overwritten": 6}},
		"change": 8, "publishing": true}`
	dec := json.NewDecoder(bytes.NewReader([]byte(literal)))
	dec.DisallowUnknownFields()
	var st state
	if err := dec.Decode(&st); err != nil {
		t.Fatal(err)
	}
	head, err := headOf(&st)
	if err != nil {
		t.Fatal(err)
	}
	workspaceGolden(t, "store-head.json", head)
	// Every field the head keeps is in the pin: found by the independent
	// review of step 14c1, two left unset (omitempty) were pinned by nothing,
	// and so would be a field added later.
	ty := reflect.TypeOf(state{})
	for i := range ty.NumField() {
		name, _, _ := strings.Cut(ty.Field(i).Tag.Get("json"), ",")
		switch name {
		case "format", "versions", "local":
			continue
		}
		if !bytes.Contains(head, []byte(`"`+name+`":`)) {
			t.Errorf("the state's field %s is not set in the pinned head: set it in the literal above", name)
		}
	}

	// The store's binary entries, as one is made and then flushed with two
	// versions, a parent and its child, and this machine's file: its magic,
	// format, entry kinds and their encodings are read strictly too.
	dir := t.TempDir()
	st.Wrap, st.Members, st.Logs, st.Local = []byte("wrap"), map[string]memberKeys{}, map[string]position{}, map[string]string{}
	if err := createStore(dir, &st); err != nil {
		t.Fatal(err)
	}
	s, opened, err := openStore(dir, st.Machine, ledger.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	g := newGraph(ledger.Workspace)
	first := Version{Path: "acme/a.md", Content: "c1", Blob: "blobs/m/c1", Size: 3, Time: 1764892800}
	edit := Version{Path: "acme/a.md", Content: "c2", Blob: "blobs/m/c2", Size: 4, Time: 1764892801, Parents: []string{workspaceID(first)}}
	for _, v := range []Version{first, edit} {
		if _, err := g.Add(v); err != nil {
			t.Fatal(err)
		}
	}
	opened.Local = map[string]string{"acme/a.md": workspaceID(edit)}
	if err := s.flush(opened, g); err != nil {
		t.Fatal(err)
	}
	if err := s.commit(); err != nil {
		t.Fatal(err)
	}
	s.close()
	data, err = os.ReadFile(filepath.Join(dir, storeFile))
	if err != nil {
		t.Fatal(err)
	}
	workspaceGolden(t, "store.bin", data)
}
