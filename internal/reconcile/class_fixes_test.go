package reconcile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// Found by the independent review of the class binding: each test here
// failed before its fix, and states what was wrong.

// The class is not kept in the state, so a Machine whose Class is not
// its group's goes unnoticed while no new record arrives, and its first
// append puts into the group's write-once log a record no other member can
// ever read past.
func TestAMachineOfAnotherClassWritesNothingIntoItsGroup(t *testing.T) {
	t.Parallel()
	t.Run("the workspace class over memory's state: enroll", func(t *testing.T) {
		t.Parallel()
		laptop, pc, root := pair(t) // a memory group, as g1/ in production
		wrong := laptop
		wrong.Class = ledger.Workspace
		desk := machine(t, root)
		fp, err := Request(ctx, desk)
		if err != nil {
			t.Fatal(err)
		}
		errWrong := Enroll(ctx, wrong, desk.Identity.Machine, fp)
		errPC := openSession(t, pc).readLogs(ctx)
		if errWrong == nil {
			t.Error("a machine of the workspace class enrolled a machine into memory's group with memory's state")
		}
		if errPC != nil {
			t.Errorf("memory's other member can no longer read the group: %v", errPC)
			// The writer, back on its class, sees nothing wrong: it checks
			// the record it read last by digest alone.
			t.Logf("the laptop back on memory's class, reading again: err = %v", openSession(t, laptop).readLogs(ctx))
		}
	})
	t.Run("the workspace class over memory's state: leave", func(t *testing.T) {
		t.Parallel()
		laptop, pc, _ := pair(t)
		wrong := laptop
		wrong.Class = ledger.Workspace
		_, errWrong := Leave(ctx, wrong, nil, "")
		errPC := openSession(t, pc).readLogs(ctx)
		if errWrong == nil {
			t.Error("a machine of the workspace class left memory's group with memory's state")
		}
		if errPC != nil {
			t.Errorf("memory's other member can no longer read the group: %v", errPC)
		}
	})
	t.Run("memory's class over a workspace's state: cycle", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		laptop, pc := workspaceMachine(t, root), workspaceMachine(t, root)
		if err := Init(ctx, laptop); err != nil {
			t.Fatal(err)
		}
		enroll(t, laptop, pc)
		wrong := laptop
		wrong.Class = ledger.Memory // the zero value: a Machine built without its class
		st := station{wrong, tree{t.TempDir()}}
		st.write(t, notesPath, memoryText("2026-12-01", "a note\n"))
		_, errWrong := Cycle(ctx, wrong, st.tree, policy())
		errPC := openSession(t, pc).readLogs(ctx)
		if errWrong == nil {
			t.Error("memory's cycle ran over a workspace group's state and published into its log")
		}
		if errPC != nil {
			t.Errorf("the workspace's other member can no longer read the group: %v", errPC)
		}
	})
}

// Inspect builds its Machine without a class, so the status of a
// workspace machine is computed with memory's ids: every version with a
// parent waits forever and no file is counted.
func TestTheStatusOfAWorkspaceMachineIsItsClasss(t *testing.T) {
	t.Parallel()
	m := workspaceMachine(t, t.TempDir())
	if err := Init(ctx, m); err != nil {
		t.Fatal(err)
	}
	s, err := open(m)
	if err != nil {
		t.Fatal(err)
	}
	me := m.Identity.Machine
	first, err := s.graph.Add(Version{Path: "src/a.txt", Content: "c1", Blob: "blobs/" + me + "/c1", Size: 3})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.graph.Add(Version{Path: "src/a.txt", Parents: []string{first}, Content: "c2", Blob: "blobs/" + me + "/c2", Size: 4})
	if err != nil {
		t.Fatal(err)
	}
	s.state.Local["src/a.txt"] = second
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	s.close()
	st, err := Inspect(m.Identity, m.State)
	if err != nil {
		t.Fatal(err)
	}
	if st.Files != 1 || st.Versions != 2 || st.Waiting != 0 {
		t.Errorf("status of a workspace machine: %d files, %d versions, %d waiting; want 1, 2, 0", st.Files, st.Versions, st.Waiting)
	}
}

// Size, Zone and Time are not in the id and Add keeps the first version
// seen, so two machines that publish one version (the same new file, the
// same merge) with another zone or time each keep their own for good, and a
// third keeps whichever it read first. The zone is the Mark of the Web.
func TestMachinesThatPublishOneVersionAgreeOnItsZoneAndTime(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, pc := workspaceMachine(t, root), workspaceMachine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	enroll(t, laptop, pc)
	path := "tools/setup.exe"
	onLaptop := Version{Path: path, Content: "c1", Blob: "blobs/" + laptop.Identity.Machine + "/c1", Size: 5, Zone: 3, Time: 1764800000000000000}
	onPC := Version{Path: path, Content: "c1", Blob: "blobs/" + pc.Identity.Machine + "/c1", Size: 5, Zone: 0, Time: 1764800000000000099}
	// Each machine makes the version and publishes it before it reads the
	// other's, as two cycles running at once do.
	ls, ps := openSession(t, laptop), openSession(t, pc)
	for _, mv := range []struct {
		s *session
		v Version
	}{{ls, onLaptop}, {ps, onPC}} {
		if err := mv.s.readLogs(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, mv := range []struct {
		s *session
		v Version
	}{{ls, onLaptop}, {ps, onPC}} {
		if _, err := mv.s.graph.Add(mv.v); err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(workspaceBody{Format: 1, Cycle: 1, Versions: []Version{mv.v}})
		if err != nil {
			t.Fatal(err)
		}
		if err := mv.s.append(ctx, ledger.Change, body); err != nil {
			t.Fatal(err)
		}
	}
	// Then each reads the other's.
	for _, s := range []*session{ls, ps} {
		if err := s.readLogs(ctx); err != nil {
			t.Fatal(err)
		}
	}
	id := ls.graph.ID(onLaptop)
	if ps.graph.ID(onPC) != id {
		t.Fatal("the two versions do not share an id")
	}
	a, _ := ls.graph.Version(id)
	b, _ := ps.graph.Version(id)
	if a.Zone != b.Zone || a.Time != b.Time {
		t.Errorf("one version, two machines: the laptop holds zone %d time %d, the PC zone %d time %d", a.Zone, a.Time, b.Zone, b.Time)
	}
}

// A request is signed for no group: one machine's request is the same
// bytes in every group (one identity, deterministic Ed25519), so a remote
// that copies a machine's request for memory into the workspace's prefix has
// it enrolled there with the fingerprint the person reads on its screen,
// which is the same for both groups.
func TestARequestIsForTheGroupItWasMadeFor(t *testing.T) {
	t.Parallel()
	memRoot, wsRoot := t.TempDir(), t.TempDir()
	member := machine(t, memRoot)
	if err := Init(ctx, member); err != nil {
		t.Fatal(err)
	}
	ws, err := remote.OpenFolder(wsRoot)
	if err != nil {
		t.Fatal(err)
	}
	wsMember := Machine{Remote: ws, Identity: member.Identity, State: t.TempDir(), Class: ledger.Workspace}
	if err := Init(ctx, wsMember); err != nil {
		t.Fatal(err)
	}
	desk := machine(t, memRoot) // asks for memory only
	fp, err := Request(ctx, desk)
	if err != nil {
		t.Fatal(err)
	}
	object, err := os.ReadFile(filepath.Join(memRoot, "requests", desk.Identity.Machine))
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Put(ctx, requestName(desk.Identity.Machine), object); err != nil {
		t.Fatal(err)
	}
	if err := Enroll(ctx, wsMember, desk.Identity.Machine, fp); err == nil {
		t.Error("a request made for memory's group enrolled its machine into the workspace's")
	}
}

// A class that is neither memory nor the workspace is taken: it signs
// under a purpose of its own and names versions as memory does.
func TestAnUnknownClassIsRefused(t *testing.T) {
	t.Parallel()
	m := machine(t, t.TempDir())
	m.Class = ledger.Class("w2")
	err := Init(ctx, m)
	if err == nil {
		s := openSession(t, m)
		v := Version{Path: "a", Content: "c", Blob: "b"}
		t.Errorf("Init of class %q = nil; its graph names versions as memory does: %v", m.Class, s.graph.ID(v) == v.ID())
	}
}

// Memory takes the workspace's fields from a member's change and keeps
// them in its state, which the binary in production, on the same machine,
// then refuses to read: nothing keeps size, zone or time out of memory.
func TestMemoryKeepsNoWorkspaceFieldInItsState(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := pair(t)
	ls := openSession(t, laptop)
	if err := ls.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	me := laptop.Identity.Machine
	body, err := json.Marshal(workspaceBody{Format: 1, Cycle: 1, Versions: []Version{{Path: notesPath, Content: "c1", Blob: "blobs/" + me + "/c1", Size: 5}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := ls.append(ctx, ledger.Change, body); err != nil {
		t.Fatal(err)
	}
	ps := openSession(t, pc)
	errRead := ps.readLogs(ctx)
	if errRead == nil {
		if err := ps.save(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := olderBinaryReads(pc.State); errRead == nil && err != nil {
		t.Errorf("memory took a version with a size in and wrote a state the older binary refuses: %v", err)
	}
}

// The engine names a group's commands as a person types them: memory's
// bare, a stored class's after its group (found by the mutations of step
// 14c1, nothing held the workspace's words).
func TestTheEngineNamesEachGroupsCommands(t *testing.T) {
	if got := verb(ledger.Memory, "leave"); got != "leave" {
		t.Errorf("memory's leave: %q", got)
	}
	if got := verb(ledger.Workspace, "leave"); got != "workspace leave" {
		t.Errorf("the workspace's leave: %q", got)
	}
}
