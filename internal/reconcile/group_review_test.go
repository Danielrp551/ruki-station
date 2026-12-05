package reconcile

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/remote/s3fake"
)

// Tests of the independent review of step 8a, taken in.

// copyObject copies one object of the folder remote at from to the folder
// remote at to.
func copyObject(t *testing.T, from, to, name string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(from, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(to, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// An init that finds this machine's genesis of another group where its own
// is to go, as a remote serving the test group's would have it, makes
// nothing: found by the independent review of step 8a, it took that
// genesis as an init's stopped midway, and made the real group with the
// test group's key, every test machine a member through its own log.
func TestAnInitTakesNoGenesisOfAnotherGroup(t *testing.T) {
	t.Parallel()
	idA := newIdentity(t)
	testRoot, realRoot := t.TempDir(), t.TempDir()
	a, x := workMachine(t, testRoot, idA), workMachine(t, testRoot, newIdentity(t))
	if err := Init(ctx, a); err != nil {
		t.Fatal(err)
	}
	enroll(t, a, x)
	// The real remote holds the mark, and A's genesis as the test remote
	// holds it: what an Init stopped between the two would leave, but of
	// another group.
	copyObject(t, testRoot, realRoot, formatObject)
	copyObject(t, testRoot, realRoot, ledger.Name(idA.Machine, 1))
	aReal := workMachine(t, realRoot, idA)
	err := Init(ctx, aReal)
	if err == nil || stateExists(aReal.State) {
		t.Errorf("an init over another group's genesis: %v", err)
	}
	if err == nil && codeOf(t, aReal) == codeOf(t, a) {
		t.Errorf("Init took the test group's genesis: the real group has the test group's code %s", codeOf(t, aReal))
	}
	if err != nil {
		return
	}
	sx, sa := openSession(t, x), openSession(t, aReal)
	same := sx.key == sa.key
	sx.close()
	sa.close()
	if same {
		t.Error("the test machine x holds the real group's epoch key: it opens every change the real group publishes")
	}
	// The rest of A's test log, served after it, is taken in as the real
	// group's.
	serveLog(t, testRoot, realRoot, idA.Machine)
	s := openSession(t, aReal)
	defer s.close()
	if err := s.readLogs(ctx); err != nil {
		t.Logf("reading A's own log: %v", err)
	}
	if _, ok := s.state.Members[x.Identity.Machine]; ok {
		t.Errorf("the test group's machine x is a member of the real group: %v", members(s))
	}
}

// A mark is read strictly, one JSON value and nothing after it: found by
// the independent review of step 8a, the decoder's More stops at a closing
// bracket, so a mark followed by one was taken.
func TestAMarkFollowedByAnythingIsRefused(t *testing.T) {
	t.Parallel()
	for _, mark := range []string{`{"format":1}]`, `{"format":1}}`, `{"format":2,"class":"w1"}]`} {
		c := ledger.Memory
		if strings.Contains(mark, "w1") {
			c = ledger.Workspace
		}
		if err := checkMark([]byte(mark), c); err == nil {
			t.Errorf("the mark %s is taken", mark)
		}
	}
}

// Memory's membership bodies name no group, as read off the remote where
// Init, Enroll and Leave wrote them: memory's bytes do not change. Found by
// the independent review of step 8a: the pins marshal the structs
// themselves, and memory's leave body was pinned nowhere.
func TestMemoryMembershipNamesNoGroup(t *testing.T) {
	t.Parallel()
	laptop, pc, root := pair(t)
	if _, err := Leave(ctx, laptop, []string{pc.Identity.Machine}, "moved"); err != nil {
		t.Fatal(err)
	}
	for seq := uint64(1); seq <= 3; seq++ {
		object, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(ledger.Name(laptop.Identity.Machine, seq))))
		if err != nil {
			t.Fatal(err)
		}
		r, err := ledger.Memory.Open(object, laptop.Identity.Machine, seq, keysOf(laptop.Identity).Signing)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(r.Body, &fields); err != nil {
			t.Fatal(err)
		}
		if _, ok := fields["group"]; ok {
			t.Errorf("memory's %s record names a group: %s", r.Kind, r.Body)
		}
	}
}

// A workspace group made, requested, enrolled and joined on a bucket, its
// mark read back as written, and refused to memory there.
func TestAWorkspaceGroupOnABucket(t *testing.T) {
	t.Parallel()
	srv := s3fake.New(t)
	open := func() remote.Remote {
		r, err := remote.OpenS3(remote.S3Config{Endpoint: srv.URL, Bucket: s3fake.Bucket, KeyID: s3fake.KeyID, Prefix: "w1/"}, s3fake.Secret, srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a := Machine{Remote: open(), Identity: newIdentity(t), State: t.TempDir(), Class: ledger.Workspace}
	b := Machine{Remote: open(), Identity: newIdentity(t), State: t.TempDir(), Class: ledger.Workspace}
	if err := Init(ctx, a); err != nil {
		t.Fatal(err)
	}
	mark, err := a.Remote.Get(ctx, formatObject, maxFormat)
	if err != nil || !bytes.Equal(mark, []byte(`{"format":2,"class":"w1"}`+"\n")) {
		t.Fatalf("the bucket's mark is %q, %v", mark, err)
	}
	enroll(t, a, b) // and joins, with the code
	if codeOf(t, b) != codeOf(t, a) {
		t.Error("the joined machine has another group's code")
	}
	if err := CheckMade(ctx, b.Remote, ledger.Memory); !errors.Is(err, ErrOtherClass) {
		t.Errorf("memory checking the workspace's bucket: %v", err)
	}
}

// The enroller reading a member it just enrolled, whose log it has read
// nothing of: the member's log of the test group, served in its place,
// holding the member's enrollment of a test machine, is refused and the
// test machine not taken in.
func TestAnEnrollerRefusesANewMembersLogOfAnotherGroup(t *testing.T) {
	t.Parallel()
	idA, idC, idX := newIdentity(t), newIdentity(t), newIdentity(t)
	testRoot, realRoot := t.TempDir(), t.TempDir()
	aTest, cTest, xTest := workMachine(t, testRoot, idA), workMachine(t, testRoot, idC), workMachine(t, testRoot, idX)
	if err := Init(ctx, aTest); err != nil {
		t.Fatal(err)
	}
	enroll(t, aTest, cTest)
	enroll(t, cTest, xTest) // C's test log: an enrollment of X
	aReal, cReal := workMachine(t, realRoot, idA), workMachine(t, realRoot, idC)
	if err := Init(ctx, aReal); err != nil {
		t.Fatal(err)
	}
	enroll(t, aReal, cReal)
	serveLog(t, testRoot, realRoot, idC.Machine)
	s := openSession(t, aReal)
	defer s.close()
	if err := s.readLogs(ctx); !errors.Is(err, ErrTampered) {
		t.Errorf("the enroller reading the test group's log of a new member: %v", err)
	}
	if _, ok := s.state.Members[idX.Machine]; ok {
		t.Errorf("the test machine was taken in: %v", members(s))
	}
}
