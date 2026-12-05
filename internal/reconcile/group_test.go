package reconcile

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// workMachine is a workspace machine of identity id at the folder remote
// root, with a state of its own.
func workMachine(t *testing.T, root string, id *identity.Identity) Machine {
	t.Helper()
	f, err := remote.OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	return Machine{Remote: f, Identity: id, State: t.TempDir(), Class: ledger.Workspace}
}

func newIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	id, err := identity.New()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// serveLog makes the remote at to serve machine's log as the remote at
// from holds it, in place of its own.
func serveLog(t *testing.T, from, to, machine string) {
	t.Helper()
	dst := filepath.Join(to, "logs", machine)
	if err := os.RemoveAll(dst); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(from, "logs", machine)
	des, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range des {
		data, err := os.ReadFile(filepath.Join(src, d.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, d.Name()), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// Each class's remote is marked as its own: memory's as it always was, the
// workspace's in a format the binaries from before the workspace refuse.
// Found by the independent review of step 8's design.
func TestAWorkspaceRemoteIsMarkedForItsClass(t *testing.T) {
	t.Parallel()
	for class, want := range map[ledger.Class]string{ledger.Memory: `{"format":1}` + "\n", ledger.Workspace: `{"format":2,"class":"w1"}` + "\n"} {
		root := t.TempDir()
		m := machine(t, root)
		m.Class = class
		if err := Init(ctx, m); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(root, formatObject))
		if err != nil || string(got) != want {
			t.Errorf("the %s's mark is %q, %v; want %q", groupName(class), got, err, want)
		}
	}
	for mark, want := range map[string]string{
		`{"format":1}`:                          "",
		`{"format":2,"class":"w1"}`:             "it is the workspace group's remote",
		`{"format":1,"class":"w1"}`:             "not one this program writes",
		`{"format":2}`:                          "not one this program writes",
		`{"format":3,"class":"w1"}`:             "format 3",
		`{"format":1,"extra":true}`:             "does not read",
		`{"format":1}{"format":1}`:              "does not read",
		`{"format":2,"class":"something else"}`: "does not know",
	} {
		err := checkMark([]byte(mark), ledger.Memory)
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("memory reading the mark %s: %v; want %q", mark, err, want)
		}
	}
	if err := checkMark([]byte(`{"format":1}`), ledger.Workspace); !errors.Is(err, ErrOtherClass) {
		t.Errorf("the workspace reading memory's mark: %v", err)
	}
}

// Init, request and join at the other class's remote are refused as such,
// and nothing is written there.
func TestTheOtherClasssRemoteIsRefusedAsSuch(t *testing.T) {
	t.Parallel()
	for _, made := range []ledger.Class{ledger.Memory, ledger.Workspace} {
		root := t.TempDir()
		member, other := machine(t, root), machine(t, root)
		member.Class = made
		other.Class = ledger.Workspace
		if made == ledger.Workspace {
			other.Class = ledger.Memory
		}
		if err := Init(ctx, member); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadDir(filepath.Join(root, "logs"))
		if err != nil {
			t.Fatal(err)
		}
		if err := Init(ctx, other); !errors.Is(err, ErrOtherClass) {
			t.Errorf("an init of the %s at the %s's remote: %v", groupName(other.Class), groupName(made), err)
		}
		if _, err := Request(ctx, other); !errors.Is(err, ErrOtherClass) {
			t.Errorf("a request of the %s at the %s's remote: %v", groupName(other.Class), groupName(made), err)
		}
		if err := joinFrom(t, other, member); !errors.Is(err, ErrOtherClass) {
			t.Errorf("a join of the %s at the %s's remote: %v", groupName(other.Class), groupName(made), err)
		}
		after, err := os.ReadDir(filepath.Join(root, "logs"))
		if err != nil || len(after) != len(before) {
			t.Errorf("the refused operations wrote logs: %d before, %d after, %v", len(before), len(after), err)
		}
		if _, err := os.Stat(filepath.Join(root, "requests")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a refused request left requests: %v", err)
		}
	}
}

// twoGroups makes two workspace groups of the same machines a and b, as a
// test bucket's and the real one's: a made both and enrolled b in both,
// and in the test group a third machine, x. It returns the remotes, test
// first, and b's machine for each.
func twoGroups(t *testing.T) (testRoot, realRoot string, a, aReal, bTest, bReal, x Machine) {
	t.Helper()
	idA, idB := newIdentity(t), newIdentity(t)
	testRoot, realRoot = t.TempDir(), t.TempDir()
	a, bTest, x = workMachine(t, testRoot, idA), workMachine(t, testRoot, idB), workMachine(t, testRoot, newIdentity(t))
	if err := Init(ctx, a); err != nil {
		t.Fatal(err)
	}
	enroll(t, a, bTest)
	enroll(t, a, x)
	aReal, bReal = workMachine(t, realRoot, idA), workMachine(t, realRoot, idB)
	if err := Init(ctx, aReal); err != nil {
		t.Fatal(err)
	}
	if _, err := Request(ctx, bReal); err != nil {
		t.Fatal(err)
	}
	if err := Enroll(ctx, aReal, idB.Machine, fingerprintOf(bReal)); err != nil {
		t.Fatal(err)
	}
	return testRoot, realRoot, a, aReal, bTest, bReal, x
}

// A machine joins only the group whose code the person typed: the code of
// another group of the same machines is refused, and so is that group's
// enrollment, served in place of the real one; then the right code joins.
func TestAWorkspaceJoinTakesOnlyTheGroupItsCodeNames(t *testing.T) {
	t.Parallel()
	testRoot, realRoot, a, aReal, _, bReal, _ := twoGroups(t)
	real, test := codeOf(t, aReal), codeOf(t, a)
	if real == test {
		t.Fatal("two groups have one code")
	}
	if err := JoinWorkspace(ctx, bReal, fingerprintOf(aReal), test); !errors.Is(err, ErrGroup) {
		t.Errorf("a join with the test group's code: %v", err)
	}
	if stateExists(bReal.State) {
		t.Fatal("a join refused kept a state")
	}
	saved := t.TempDir()
	serveLog(t, realRoot, saved, a.Identity.Machine)
	serveLog(t, testRoot, realRoot, a.Identity.Machine)
	if err := JoinWorkspace(ctx, bReal, fingerprintOf(aReal), real); !errors.Is(err, ErrGroup) {
		t.Errorf("a join handed the test group's enrollment: %v", err)
	}
	if stateExists(bReal.State) {
		t.Fatal("a join refused kept a state")
	}
	serveLog(t, saved, realRoot, a.Identity.Machine)
	if err := JoinWorkspace(ctx, bReal, fingerprintOf(aReal), strings.ToLower(strings.ReplaceAll(real, "-", " "))); err != nil {
		t.Fatalf("a join with the group's code: %v", err)
	}
	if got := codeOf(t, bReal); got != real {
		t.Errorf("the joined machine's group is %s, want %s", got, real)
	}
	if err := Join(ctx, workMachine(t, realRoot, newIdentity(t)), fingerprintOf(aReal)); err == nil {
		t.Error("a workspace group was joined with no code")
	}
}

// After a join, another group's membership records, served in place of
// the group's own, are refused as tampering, and none is taken in: found by
// the independent review of step 8's design, the joined machine trusted a
// machine only the test group had enrolled, then stopped for good once the
// real log was served again.
func TestAnotherGroupsMembershipIsRefusedAfterJoin(t *testing.T) {
	t.Parallel()
	testRoot, realRoot, a, aReal, _, bReal, x := twoGroups(t)
	if err := JoinWorkspace(ctx, bReal, fingerprintOf(aReal), codeOf(t, aReal)); err != nil {
		t.Fatal(err)
	}
	saved := t.TempDir()
	serveLog(t, realRoot, saved, a.Identity.Machine)
	serveLog(t, testRoot, realRoot, a.Identity.Machine)
	s := openSession(t, bReal)
	if err := s.readLogs(ctx); !errors.Is(err, ErrTampered) {
		t.Errorf("reading another group's log of the enroller: %v", err)
	}
	if _, ok := s.state.Members[x.Identity.Machine]; ok {
		t.Errorf("a machine only the test group enrolled is trusted: %v", members(s))
	}
	s.close()
	serveLog(t, saved, realRoot, a.Identity.Machine)
	s = openSession(t, bReal)
	defer s.close()
	if err := s.readLogs(ctx); err != nil {
		t.Errorf("with the group's own log served again: %v", err)
	}
	if _, ok := s.state.Members[x.Identity.Machine]; ok {
		t.Errorf("a machine only the test group enrolled is trusted: %v", members(s))
	}
}

// Another group's leave, served as the first record of a member's log that
// a joined machine has not read yet, is refused as tampering: the joined
// machine neither believes the member left nor stops. A member of both
// groups that left the test group at once has a log there of one leave.
func TestAnotherGroupsLeaveIsRefused(t *testing.T) {
	t.Parallel()
	idA, idB, idC := newIdentity(t), newIdentity(t), newIdentity(t)
	testRoot, realRoot := t.TempDir(), t.TempDir()
	a, c := workMachine(t, testRoot, idA), workMachine(t, testRoot, idC)
	if err := Init(ctx, a); err != nil {
		t.Fatal(err)
	}
	enroll(t, a, c)
	if _, err := Leave(ctx, c, nil, "done with the test"); err != nil {
		t.Fatal(err)
	}
	aReal, bReal, cReal := workMachine(t, realRoot, idA), workMachine(t, realRoot, idB), workMachine(t, realRoot, idC)
	if err := Init(ctx, aReal); err != nil {
		t.Fatal(err)
	}
	enroll(t, aReal, cReal)
	enroll(t, aReal, bReal)
	serveLog(t, testRoot, realRoot, idC.Machine)
	s := openSession(t, bReal)
	defer s.close()
	if err := s.readLogs(ctx); !errors.Is(err, ErrTampered) {
		t.Errorf("reading another group's leave: %v", err)
	}
	if _, left := s.state.Left[idC.Machine]; left {
		t.Error("another group's leave was taken in")
	}
}

// A workspace membership record that names no group, or another, is
// refused, as one a reader could not tell from another group's; memory's
// name none, and are taken.
func TestAWorkspaceMembershipRecordMustNameItsGroup(t *testing.T) {
	t.Parallel()
	// None, another, and one a character from its own: compared whole.
	near := func(own string) string {
		last := byte('0')
		if own[len(own)-1] == '0' {
			last = '1'
		}
		return own[:len(own)-1] + string(last)
	}
	for _, named := range []func(own string) string{
		func(string) string { return "" },
		func(string) string { return strings.Repeat("ab", 32) },
		near,
	} {
		root := t.TempDir()
		laptop, pc, desk := workMachine(t, root, newIdentity(t)), workMachine(t, root, newIdentity(t)), workMachine(t, root, newIdentity(t))
		if err := Init(ctx, laptop); err != nil {
			t.Fatal(err)
		}
		enroll(t, laptop, pc)
		if _, err := Request(ctx, desk); err != nil {
			t.Fatal(err)
		}
		s := openSession(t, laptop)
		if err := s.readLogs(ctx); err != nil {
			t.Fatal(err)
		}
		group := named(groupDigest(s.key))
		keys := keysOf(desk.Identity)
		body, err := json.Marshal(enrollment{Member: keys, Wrap: []byte("wrap"), Members: map[string]memberKeys{keys.Machine: keys}, Group: group})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.append(ctx, ledger.Enroll, body); err != nil {
			t.Fatal(err)
		}
		if err := s.save(); err != nil {
			t.Fatal(err)
		}
		s.close()
		r := openSession(t, pc)
		if err := r.readLogs(ctx); !errors.Is(err, ErrTampered) {
			t.Errorf("an enrollment naming the group %q: %v", group, err)
		}
		if _, ok := r.state.Members[desk.Identity.Machine]; ok {
			t.Errorf("an enrollment naming the group %q was taken in", group)
		}
		r.close()
	}
}

// Status reads a workspace machine's state while a cycle holds its lock,
// and says when it could not read to the end.
func TestStatusReadsAWorkspaceStateWhileItsLockIsHeld(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, pc := workMachine(t, root, newIdentity(t)), workMachine(t, root, newIdentity(t))
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	enroll(t, laptop, pc)
	l, err := lockfile.Acquire(filepath.Join(pc.State, lockFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()
	st, err := Inspect(pc.Identity, pc.State)
	if err != nil {
		t.Fatalf("status with the lock held: %v", err)
	}
	if st.Group != codeOf(t, laptop) || len(st.Members) != 2 || st.Unread != 0 {
		t.Errorf("status = group %s, %d members, %d unread; want %s, 2, 0", st.Group, len(st.Members), st.Unread, codeOf(t, laptop))
	}
	f, err := os.OpenFile(filepath.Join(pc.State, storeFile), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("half an entry"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err := Inspect(pc.Identity, pc.State); err != nil || st.Unread != int64(len("half an entry")) {
		t.Errorf("status of a state written past its last entry: %d unread, %v", st.Unread, err)
	}
}

// Another group's genesis alone, served as the log of the machine that
// made both groups, is refused: anchored on it, the joined machine would
// stop for good once its own group's log was served again.
func TestAnotherGroupsGenesisIsRefused(t *testing.T) {
	t.Parallel()
	idA, idB := newIdentity(t), newIdentity(t)
	testRoot, realRoot := t.TempDir(), t.TempDir()
	if err := Init(ctx, workMachine(t, testRoot, idA)); err != nil {
		t.Fatal(err)
	}
	aReal, bReal := workMachine(t, realRoot, idA), workMachine(t, realRoot, idB)
	if err := Init(ctx, aReal); err != nil {
		t.Fatal(err)
	}
	enroll(t, aReal, bReal)
	saved := t.TempDir()
	serveLog(t, realRoot, saved, idA.Machine)
	serveLog(t, testRoot, realRoot, idA.Machine)
	s := openSession(t, bReal)
	if err := s.readLogs(ctx); !errors.Is(err, ErrTampered) {
		t.Errorf("reading another group's genesis: %v", err)
	}
	s.close()
	serveLog(t, saved, realRoot, idA.Machine)
	s = openSession(t, bReal)
	defer s.close()
	if err := s.readLogs(ctx); err != nil {
		t.Errorf("with the group's own log served again: %v", err)
	}
}

// A workspace enrollment that does not name the group of the key it wraps
// does not let a machine in, whatever code is typed.
func TestAWorkspaceJoinRefusesAnEnrollmentNamingNoGroup(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, desk := workMachine(t, root, newIdentity(t)), workMachine(t, root, newIdentity(t))
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	if _, err := Request(ctx, desk); err != nil {
		t.Fatal(err)
	}
	s := openSession(t, laptop)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	keys := keysOf(desk.Identity)
	wrap, err := seal.Wrap(s.key, desk.Identity.Age.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	members := map[string]memberKeys{keys.Machine: keys, laptop.Identity.Machine: keysOf(laptop.Identity)}
	body, err := json.Marshal(enrollment{Member: keys, Wrap: wrap, Members: members})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.append(ctx, ledger.Enroll, body); err != nil {
		t.Fatal(err)
	}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	code := groupCode(s.key)
	s.close()
	if err := JoinWorkspace(ctx, desk, fingerprintOf(laptop), code); !errors.Is(err, ErrTampered) {
		t.Errorf("a join by an enrollment naming no group: %v", err)
	}
	if stateExists(desk.State) {
		t.Error("a join refused kept a state")
	}
}

// An init finds, at a remote of its own, a workspace genesis this machine
// signed and this init did not make: here, one naming no group, as one
// written before groups were named. It is refused, and nothing written.
func TestAWorkspaceInitTakesOnlyTheGenesisItMade(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	m := workMachine(t, root, newIdentity(t))
	key := seal.NewEpochKey()
	wrap, err := seal.Wrap(key, m.Identity.Age.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	keys := keysOf(m.Identity)
	body, err := json.Marshal(enrollment{Member: keys, Wrap: wrap, Members: map[string]memberKeys{keys.Machine: keys}})
	if err != nil {
		t.Fatal(err)
	}
	object, err := ledger.Workspace.Sign(ledger.Record{Machine: keys.Machine, Seq: 1, Epoch: 1, Kind: ledger.Genesis, Body: body}, m.Identity.Signing)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Store(ctx, m.Remote, ledger.Name(keys.Machine, 1), object); err != nil {
		t.Fatal(err)
	}
	if err := Init(ctx, m); err == nil || !strings.Contains(err.Error(), "did not make here") {
		t.Errorf("an init over a genesis naming no group: %v", err)
	}
	if stateExists(m.State) {
		t.Error("the refused init kept a state")
	}
	// Refused before anything is written: a mark stays for good in a
	// bucket that never deletes (found by the independent review of 8a).
	if _, err := os.Stat(filepath.Join(root, formatObject)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the refused init stored the mark: %v", err)
	}
}
