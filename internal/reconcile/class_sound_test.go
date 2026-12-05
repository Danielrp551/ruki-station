package reconcile

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// What the independent review of the class binding found sound, kept as
// tests so that it stays so.

// The same machine's memory genesis, served where its workspace genesis
// belongs, is not taken by a workspace Init that resumes, and its wrap (the
// memory epoch key) is not adopted.
func TestInitDoesNotResumeFromTheOtherClasssGenesis(t *testing.T) {
	t.Parallel()
	memRoot, wsRoot := t.TempDir(), t.TempDir()
	mem := machine(t, memRoot)
	if err := Init(ctx, mem); err != nil {
		t.Fatal(err)
	}
	genesis, err := os.ReadFile(filepath.Join(memRoot, "logs", mem.Identity.Machine, "000000000001"))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := remote.OpenFolder(wsRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Put(ctx, ledger.Name(mem.Identity.Machine, 1), genesis); err != nil {
		t.Fatal(err)
	}
	wsm := Machine{Remote: ws, Identity: mem.Identity, State: t.TempDir(), Class: ledger.Workspace}
	if err := Init(ctx, wsm); err == nil || stateExists(wsm.State) {
		t.Errorf("a workspace Init resumed from the machine's memory genesis: %v", err)
	}
}

// A leave record of memory, copied where the workspace log goes on, is not
// taken: the reader stops, and adopts no departure.
func TestALeaveOfTheOtherClassIsNotTaken(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, pc := workspaceMachine(t, root), workspaceMachine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	enroll(t, laptop, pc)
	s := openSession(t, laptop)
	me := laptop.Identity.Machine
	pos := s.state.Logs[me]
	body, _ := json.Marshal(leaveBody{Removed: []string{pc.Identity.Machine}})
	r := ledger.Record{Machine: me, Seq: pos.Seq + 1, Prev: pos.digest(), Epoch: s.state.Epoch, Kind: ledger.Leave, Body: body}
	object, err := ledger.Memory.Sign(r, laptop.Identity.Signing)
	if err != nil {
		t.Fatal(err)
	}
	if err := laptop.Remote.Put(ctx, ledger.Name(me, r.Seq), object); err != nil {
		t.Fatal(err)
	}
	ps := openSession(t, pc)
	err = ps.readLogs(ctx)
	if !errors.Is(err, ErrTampered) || len(ps.state.Left) != 0 {
		t.Errorf("a memory leave in a workspace log: %v, %d departures", err, len(ps.state.Left))
	}
}

// What this binary writes for memory, after edits, a merge and a deletion,
// is read by the strict decode of the binary in production, whose Version
// has no size, zone or time.
func TestMemorysStateReadsInTheOlderBinary(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-12-01", "first\n"))
	laptop.write(t, "C--src-acme-billing/memory/other.md", memoryText("2026-12-01", "other\n"))
	laptop.write(t, laterPath, "- stays\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, notesPath, memoryText("2026-12-01", "first\nlaptop\n"))
	pc.write(t, notesPath, memoryText("2026-12-01", "first\npc\n"))
	laptop.cycle(t)
	pc.cycle(t)
	laptop.cycle(t)
	pc.remove(t, notesPath)
	pc.cycle(t)
	laptop.cycle(t)
	for _, st := range []station{laptop, pc} {
		n, err := olderBinaryReads(st.State)
		if err != nil {
			t.Errorf("the older binary does not read memory's state: %v", err)
		}
		if n < 4 {
			t.Errorf("only %d versions", n)
		}
	}
}

// olderBinaryReads decodes the state in dir as the binary in production
// does: strictly, with a Version of four fields. It returns how many
// versions it read.
func olderBinaryReads(dir string) (int, error) {
	type oldVersion struct {
		Path    string   `json:"path"`
		Parents []string `json:"parents,omitempty"`
		Content string   `json:"content,omitempty"`
		Blob    string   `json:"blob,omitempty"`
	}
	type oldState struct {
		Format   int                   `json:"format"`
		Machine  string                `json:"machine"`
		Epoch    uint64                `json:"epoch"`
		Wrap     []byte                `json:"wrap"`
		Members  map[string]memberKeys `json:"members"`
		Logs     map[string]position   `json:"logs"`
		Versions []oldVersion          `json:"versions"`
		Local    map[string]string     `json:"local"`
		Left     map[string]departure  `json:"left,omitempty"`
	}
	data, err := os.ReadFile(filepath.Join(dir, stateFile))
	if err != nil {
		return 0, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var old oldState
	if err := dec.Decode(&old); err != nil {
		return 0, err
	}
	return len(old.Versions), nil
}
