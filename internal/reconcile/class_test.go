package reconcile

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// workspaceMachine makes a machine of the workspace class on the remote
// kept in root.
func workspaceMachine(t *testing.T, root string) Machine {
	t.Helper()
	m := machine(t, root)
	m.Class = ledger.Workspace
	return m
}

// A workspace group is made and joined as memory's is, its records signed
// for its class: its genesis opens as the workspace's and not as memory's.
func TestAWorkspaceGroupIsMadeAndJoined(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, pc := workspaceMachine(t, root), workspaceMachine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	enroll(t, laptop, pc)
	object, err := laptop.Remote.Get(ctx, ledger.Name(laptop.Identity.Machine, 1), ledger.MaxRecord)
	if err != nil {
		t.Fatal(err)
	}
	pub := laptop.Identity.Public().Signing
	if _, err := ledger.Workspace.Open(object, laptop.Identity.Machine, 1, pub); err != nil {
		t.Errorf("the workspace's genesis does not open as the workspace's: %v", err)
	}
	if _, err := ledger.Memory.Open(object, laptop.Identity.Machine, 1, pub); !errors.Is(err, ledger.ErrSignature) {
		t.Errorf("the workspace's genesis opens as memory's: %v", err)
	}
	s := openSession(t, pc)
	if s.graph.ID(Version{Path: "a", Content: "c"}) != workspaceID(Version{Path: "a", Content: "c"}) {
		t.Error("the workspace machine's graph names versions as memory does")
	}
}

// A machine of one class cannot join a group of the other: its request is
// signed for its own class and not taken, and an enrollment found for it is
// signed for the other class.
func TestAMachineJoinsOnlyAGroupOfItsClass(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name          string
		group, joiner ledger.Class
	}{
		{"memory into the workspace's", ledger.Workspace, ledger.Memory},
		{"the workspace into memory's", ledger.Memory, ledger.Workspace},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			member, joiner := machine(t, root), machine(t, root)
			member.Class, joiner.Class = c.group, c.joiner
			if err := Init(ctx, member); err != nil {
				t.Fatal(err)
			}
			// Refused at the request: found by the independent review of step
			// 8's design, a request at another class's remote stayed there for
			// good, and kept the machine's own request from being stored.
			if _, err := Request(ctx, joiner); !errors.Is(err, ErrOtherClass) {
				t.Errorf("a request at a remote of another class: %v", err)
			}
			if _, err := os.Stat(filepath.Join(root, "requests", joiner.Identity.Machine)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a request refused was stored: %v", err)
			}
			// One planted there all the same, as a binary from before the
			// classes' marks would leave it, enrolls nobody.
			object, err := requestObject(joiner)
			if err != nil {
				t.Fatal(err)
			}
			if err := remote.Store(ctx, member.Remote, requestName(joiner.Identity.Machine), object); err != nil {
				t.Fatal(err)
			}
			fp := fingerprintOf(joiner)
			if err := Enroll(ctx, member, joiner.Identity.Machine, fp); err == nil || !strings.Contains(err.Error(), "not signed by its own key") {
				t.Errorf("a request of another class enrolled: %v", err)
			}
			if err := joinFrom(t, joiner, member); err == nil {
				t.Error("a machine joined a group of another class")
			}
			if stateExists(joiner.State) {
				t.Error("a machine kept a state of a group of another class")
			}
		})
	}
}

// A record the remote plants in a workspace log, signed by the log's own
// machine but for memory, as a remote holding both groups could copy from
// one to the other, stops the reader: the same key signs both classes, the
// purpose tells them apart. The same record signed for the workspace is
// taken in, so what stops the reader is the class and nothing else.
func TestALogOfAnotherClassIsNotTakenIn(t *testing.T) {
	t.Parallel()
	for _, signed := range []ledger.Class{ledger.Memory, ledger.Workspace} {
		t.Run(map[ledger.Class]string{ledger.Memory: "signed for memory", ledger.Workspace: "signed for the workspace"}[signed], func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			laptop, pc, desk := workspaceMachine(t, root), workspaceMachine(t, root), workspaceMachine(t, root)
			if err := Init(ctx, laptop); err != nil {
				t.Fatal(err)
			}
			enroll(t, laptop, pc)
			s, err := open(laptop)
			if err != nil {
				t.Fatal(err)
			}
			me := laptop.Identity.Machine
			pos, epoch, key := s.state.Logs[me], s.state.Epoch, s.key
			s.close()
			body, err := json.Marshal(workspaceBody{Format: workspaceBodyFormat, Cycle: 1, Versions: []Version{{Path: "planted", Content: "c", Blob: "blobs/" + me + "/c"}}})
			if err != nil {
				t.Fatal(err)
			}
			r := ledger.Record{Machine: me, Seq: pos.Seq + 1, Prev: pos.digest(), Epoch: epoch, Kind: ledger.Change}
			r.Body = signed.SealBody(key, r, body)
			object, err := signed.Sign(r, laptop.Identity.Signing)
			if err != nil {
				t.Fatal(err)
			}
			if err := laptop.Remote.Put(ctx, ledger.Name(me, r.Seq), object); err != nil {
				t.Fatal(err)
			}
			fp, err := Request(ctx, desk)
			if err != nil {
				t.Fatal(err)
			}
			err = Enroll(ctx, pc, desk.Identity.Machine, fp)
			taken := len(openSession(t, pc).graph.byPath["planted"])
			switch {
			case signed == ledger.Memory && (!errors.Is(err, ErrTampered) || taken != 0):
				t.Errorf("a record of memory's class in a workspace log: Enroll = %v, %d versions taken in; want ErrTampered, none", err, taken)
			case signed == ledger.Workspace && (err != nil || taken != 1):
				t.Errorf("a record of the workspace's class: Enroll = %v, %d versions taken in; want it taken", err, taken)
			}
		})
	}
}

// Memory's cycle refuses a machine of the workspace class, one that has
// made its group and could run it: the cycle holds whole contents and names
// them as memory does.
func TestMemorysCycleRefusesTheWorkspace(t *testing.T) {
	t.Parallel()
	m := workspaceMachine(t, t.TempDir())
	if err := Init(ctx, m); err != nil {
		t.Fatal(err)
	}
	_, err := Cycle(ctx, m, tree{t.TempDir()}, policy())
	if err == nil || !strings.Contains(err.Error(), "synchronizes memory") {
		t.Errorf("memory's cycle for the workspace class = %v", err)
	}
}

// A workspace Init stopped after its genesis was stored, before its state
// was, goes on from the genesis it finds: the genesis is read as the
// workspace's.
func TestAWorkspaceInitStoppedAfterItsGenesisGoesOn(t *testing.T) {
	t.Parallel()
	m := workspaceMachine(t, t.TempDir())
	if err := Init(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(m.State, storeFile)); err != nil {
		t.Fatal(err)
	}
	if err := Init(ctx, m); err != nil {
		t.Errorf("Init again after its genesis = %v", err)
	}
	if !stateExists(m.State) {
		t.Error("no state after Init went on")
	}
}

// A change one workspace machine appends is read by the other: sealed and
// signed for the class, its versions taken into a graph that names them by
// the class's ids.
func TestAWorkspaceChangeIsReadByTheOtherMachine(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, pc := workspaceMachine(t, root), workspaceMachine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	enroll(t, laptop, pc)
	me := laptop.Identity.Machine
	v := Version{Path: "src/notes.txt", Content: "c1", Blob: "blobs/" + me + "/c1", Size: 12, Zone: 3, Time: 1764800000000000000}
	ls := openSession(t, laptop)
	if err := ls.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(workspaceBody{Format: workspaceBodyFormat, Cycle: 1, Versions: []Version{v}})
	if err != nil {
		t.Fatal(err)
	}
	if err := ls.append(ctx, ledger.Change, body); err != nil {
		t.Fatal(err)
	}
	ps := openSession(t, pc)
	if err := ps.readLogs(ctx); err != nil {
		t.Fatalf("the PC reading the laptop's change: %v", err)
	}
	got, ok := ps.graph.Version(workspaceID(v))
	if !ok || !reflect.DeepEqual(got, v) {
		t.Errorf("the PC holds %+v (%v) under the workspace's id, want %+v", got, ok, v)
	}
}

// A workspace version's id is its own class's, and its size, zone and time
// are not in it; memory's id is as before.
func TestAWorkspaceVersionsIDLeavesOutItsMetadata(t *testing.T) {
	t.Parallel()
	v := Version{Path: "src/a.txt", Content: "c1", Blob: "blobs/m/c1", Parents: []string{"p"}}
	with := v
	with.Size, with.Zone, with.Time = 10, 3, 1764800000000000000
	if workspaceID(v) != workspaceID(with) {
		t.Error("the size, zone or time changed a workspace version's id")
	}
	if workspaceID(v) == v.ID() {
		t.Error("a workspace version has memory's id")
	}
	if with.ID() != v.ID() {
		t.Error("the workspace's fields changed memory's id")
	}
	moved := v
	moved.Content = "c2"
	if workspaceID(moved) == workspaceID(v) {
		t.Error("another content kept the id")
	}
}

// One version published by two machines with different size, zone and time
// is held alike whatever order its copies come in, settled or still waiting
// for its parent: the highest of each.
func TestOneVersionConvergesWhateverTheOrder(t *testing.T) {
	t.Parallel()
	parent := Version{Path: "a.txt", Content: "c0", Blob: "blobs/m/c0"}
	a := Version{Path: "a.txt", Content: "c1", Blob: "blobs/m/c1", Parents: []string{workspaceID(parent)}, Size: 10, Zone: 3, Time: 100}
	b := a
	b.Blob, b.Size, b.Zone, b.Time = "blobs/n/c1", 12, 0, 200
	want := a
	want.Size, want.Zone, want.Time = 12, 3, 200
	for _, waiting := range []bool{false, true} {
		for _, order := range [][2]Version{{a, b}, {b, a}} {
			g := newGraph(ledger.Workspace)
			if !waiting {
				if _, err := g.Add(parent); err != nil {
					t.Fatal(err)
				}
			}
			for _, v := range order {
				if _, err := g.Add(v); err != nil {
					t.Fatal(err)
				}
			}
			if waiting {
				if _, err := g.Add(parent); err != nil {
					t.Fatal(err)
				}
			}
			got, ok := g.Version(workspaceID(a))
			got.Blob = want.Blob // either blob serves: the first seen is kept
			if !ok || !reflect.DeepEqual(got, want) {
				t.Errorf("waiting %v, %d first: holds %+v (%v), want %+v", waiting, order[0].Size, got, ok, want)
			}
		}
	}
}
