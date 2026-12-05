package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

var ctx = context.Background()

// machine makes a machine with a fresh identity on the remote kept in root.
func machine(t *testing.T, root string) Machine {
	t.Helper()
	id, err := identity.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := remote.OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	return Machine{Remote: f, Identity: id, State: t.TempDir()}
}

func fingerprintOf(m Machine) string { return m.Identity.Public().Fingerprint() }

// pair makes a remote with two members: the laptop, which made it, and the
// PC, which the laptop enrolled.
func pair(t *testing.T) (laptop, pc Machine, root string) {
	t.Helper()
	root = t.TempDir()
	laptop, pc = machine(t, root), machine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	enroll(t, laptop, pc)
	return laptop, pc, root
}

// enroll lets in joiner through member, the two fingerprints compared as a
// person would compare them on both screens.
func enroll(t *testing.T, member, joiner Machine) {
	t.Helper()
	fp, err := Request(ctx, joiner)
	if err != nil {
		t.Fatal(err)
	}
	if err := Enroll(ctx, member, joiner.Identity.Machine, fp); err != nil {
		t.Fatal(err)
	}
	if err := joinFrom(t, joiner, member); err != nil {
		t.Fatal(err)
	}
}

// joinFrom joins joiner as enrolled by member: a workspace group with the
// code a person reads on member's screen.
func joinFrom(t *testing.T, joiner, member Machine) error {
	t.Helper()
	if joiner.Class != ledger.Workspace {
		return Join(ctx, joiner, fingerprintOf(member))
	}
	return JoinWorkspace(ctx, joiner, fingerprintOf(member), codeOf(t, member))
}

// codeOf returns the group code of m's group, as m's status shows it.
func codeOf(t *testing.T, m Machine) string {
	t.Helper()
	s, err := open(m)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	return groupCode(s.key)
}

func openSession(t *testing.T, m Machine) *session {
	t.Helper()
	s, err := open(m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	return s
}

func members(s *session) []string {
	return slices.Sorted(func(yield func(string) bool) {
		for k := range s.state.Members {
			if !yield(k) {
				return
			}
		}
	})
}

func TestTwoMachinesShareOneEpochKey(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := pair(t)
	a, b := openSession(t, laptop), openSession(t, pc)
	if a.key != b.key {
		t.Fatal("the two machines do not hold the same epoch key")
	}
	want := slices.Sorted(slices.Values([]string{laptop.Identity.Machine, pc.Identity.Machine}))
	if !slices.Equal(members(b), want) {
		t.Errorf("the PC trusts %v, want %v", members(b), want)
	}
	if !slices.Equal(members(a), want) {
		t.Errorf("the laptop trusts %v, want %v", members(a), want)
	}
	a.close()
	b.close()
	if reqs, err := Requests(ctx, laptop); err != nil || len(reqs) != 0 {
		t.Errorf("after enrolling, requests = %v, %v", reqs, err)
	}
}

// A third machine enrolled by the second is trusted by the first, which
// reads it in the second's log, and trusts the first, which the second
// listed when it enrolled it.
func TestTrustReachesEveryMember(t *testing.T) {
	t.Parallel()
	laptop, pc, root := pair(t)
	third := machine(t, root)
	enroll(t, pc, third)
	s := openSession(t, laptop)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.state.Members[third.Identity.Machine]; !ok {
		t.Error("the laptop does not trust the machine the PC enrolled")
	}
	s.close()
	if _, ok := openSession(t, third).state.Members[laptop.Identity.Machine]; !ok {
		t.Error("the third machine does not trust the laptop")
	}
}

func TestAWrongFingerprintLetsNobodyIn(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, pc := machine(t, root), machine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	if _, err := Request(ctx, pc); err != nil {
		t.Fatal(err)
	}
	err := Enroll(ctx, laptop, pc.Identity.Machine, fingerprintOf(laptop))
	if !errors.Is(err, ErrFingerprint) {
		t.Fatalf("Enroll with another machine's fingerprint = %v, want ErrFingerprint", err)
	}
	if strings.Contains(err.Error(), fingerprintOf(pc)) {
		t.Errorf("Enroll's refusal shows the fingerprint the remote holds: %v", err)
	}
	if err := Join(ctx, pc, fingerprintOf(laptop)); err == nil {
		t.Error("the PC joined without being enrolled")
	}
	if err := Enroll(ctx, laptop, pc.Identity.Machine, fingerprintOf(pc)); err != nil {
		t.Fatal(err)
	}
	err = Join(ctx, pc, fingerprintOf(pc))
	if !errors.Is(err, ErrFingerprint) {
		t.Fatalf("Join checking the wrong enroller = %v, want ErrFingerprint", err)
	}
	if strings.Contains(err.Error(), fingerprintOf(laptop)) {
		t.Errorf("Join's refusal shows the fingerprint the remote holds: %v", err)
	}
	if stateExists(pc.State) {
		t.Error("a refused join left a state")
	}
	// Dashes and case do not matter when the person types it.
	fp := fingerprintOf(laptop)
	typed := []byte(fp)
	for i, c := range typed {
		if c >= 'A' && c <= 'Z' {
			typed[i] = c + 'a' - 'A'
		}
	}
	if err := Join(ctx, pc, string(typed)); err != nil {
		t.Errorf("Join with the fingerprint typed in lower case = %v", err)
	}
}

// Found by the independent review: a hostile remote swaps a machine's
// request for a stranger's keys under the machine's id. The person types the
// fingerprint read on the machine's own screen; the refusal must not show the
// stranger's, which the person would type back to let the stranger in.
func TestASwappedRequestIsRefusedWithoutShowingItsFingerprint(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, pc := machine(t, root), machine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	if _, err := Request(ctx, pc); err != nil {
		t.Fatal(err)
	}
	stranger := machine(t, root)
	stranger.Identity.Machine = pc.Identity.Machine
	if err := os.Remove(filepath.Join(root, "requests", pc.Identity.Machine)); err != nil {
		t.Fatal(err)
	}
	if _, err := Request(ctx, stranger); err != nil {
		t.Fatal(err)
	}
	err := Enroll(ctx, laptop, pc.Identity.Machine, fingerprintOf(pc))
	if !errors.Is(err, ErrFingerprint) {
		t.Fatalf("Enroll of a swapped request = %v, want ErrFingerprint", err)
	}
	if strings.Contains(err.Error(), fingerprintOf(stranger)) {
		t.Errorf("the refusal shows the stranger's fingerprint: %v", err)
	}
	if _, member := openSession(t, laptop).state.Members[pc.Identity.Machine]; member {
		t.Error("the swapped request was let in")
	}
}

// Found by the independent review: enrolling a machine already a member was
// answered as done whatever fingerprint was typed, as if it had been checked.
func TestEnrollingAMemberAgainChecksItsFingerprint(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := pair(t)
	if err := Enroll(ctx, laptop, pc.Identity.Machine, fingerprintOf(laptop)); !errors.Is(err, ErrFingerprint) {
		t.Errorf("Enroll of a member with another machine's fingerprint = %v, want ErrFingerprint", err)
	}
	if err := Enroll(ctx, laptop, pc.Identity.Machine, fingerprintOf(pc)); err != nil {
		t.Errorf("Enroll of a member with its own fingerprint = %v, want nil", err)
	}
}

func TestARequestMustBeSignedByItsMachine(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, pc, stranger := machine(t, root), machine(t, root), machine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	if _, err := Request(ctx, pc); err != nil {
		t.Fatal(err)
	}
	// Someone replaces the PC's request with the stranger's keys.
	if _, err := Request(ctx, stranger); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "requests", stranger.Identity.Machine))
	if err := os.WriteFile(filepath.Join(root, "requests", pc.Identity.Machine), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Enroll(ctx, laptop, pc.Identity.Machine, fingerprintOf(stranger)); err == nil {
		t.Error("a request holding another machine's keys was enrolled")
	}
	// The PC's own keys, signed by the stranger: right keys, right
	// fingerprint, wrong signature.
	keys, _ := json.Marshal(keysOf(pc.Identity))
	forged, _ := json.Marshal(request{Keys: keys, Signature: seal.Sign(stranger.Identity.Signing, requestPurpose, keys)})
	overwrite(t, root, requestName(pc.Identity.Machine), forged)
	if err := Enroll(ctx, laptop, pc.Identity.Machine, fingerprintOf(pc)); err == nil {
		t.Error("a request its machine did not sign was enrolled")
	}
}

// A stranger asks to join under the PC's id, and the person, reading the
// stranger's screen, enrolls it. The real PC must not take that enrollment as
// its own: neither with the stranger's keys, nor with the PC's own recipient,
// which is public, beside the stranger's signing key, whose wrap the PC can
// open and which would let the stranger write the PC's log.
func TestAJoinRefusesOtherKeysUnderItsID(t *testing.T) {
	t.Parallel()
	for name, mixed := range map[string]bool{"the stranger's keys": false, "the PC's recipient, the stranger's signing key": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			joinUnderAnotherID(t, mixed)
		})
	}
}

func joinUnderAnotherID(t *testing.T, mixed bool) {
	root := t.TempDir()
	laptop, pc, stranger := machine(t, root), machine(t, root), machine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	impostor := keysOf(stranger.Identity)
	impostor.Machine = pc.Identity.Machine
	if mixed {
		impostor.Recipient = keysOf(pc.Identity).Recipient
	}
	keys, _ := json.Marshal(impostor)
	req, _ := json.Marshal(request{Keys: keys, Signature: seal.Sign(stranger.Identity.Signing, requestPurpose, keys)})
	if err := stranger.Remote.Put(ctx, requestName(pc.Identity.Machine), req); err != nil {
		t.Fatal(err)
	}
	fp, err := impostor.fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	if err := Enroll(ctx, laptop, pc.Identity.Machine, fp); err != nil {
		t.Fatal(err)
	}
	if err := Join(ctx, pc, fingerprintOf(laptop)); err == nil {
		t.Error("the PC joined on an enrollment of other keys under its id")
	}
}

func TestARemoteIsMadeOnceAndInitResumes(t *testing.T) {
	t.Parallel()
	laptop, _, root := pair(t)
	if err := Init(ctx, laptop); err == nil {
		t.Error("Init ran twice on one machine")
	}
	other := machine(t, root)
	if err := Init(ctx, other); err == nil {
		t.Error("a second machine made the same remote again")
	}

	// Init stopped after publishing its genesis, before saving its state.
	fresh := machine(t, t.TempDir())
	if err := Init(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	s := openSession(t, fresh)
	key := s.key
	s.close()
	if err := os.Remove(filepath.Join(fresh.State, stateFile)); err != nil {
		t.Fatal(err)
	}
	if err := Init(ctx, fresh); err != nil {
		t.Fatalf("Init run again after stopping = %v", err)
	}
	if openSession(t, fresh).key != key {
		t.Error("the resumed Init made a new epoch key")
	}
}

// overwrite replaces an object in the remote folder behind the remote's back.
func overwrite(t *testing.T, root, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestALogThatIsNotItsWritersStopsTheReading(t *testing.T) {
	t.Parallel()
	for name, tamper := range map[string]func(t *testing.T, root string, laptop Machine){
		"altered": func(t *testing.T, root string, laptop Machine) {
			data, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(ledger.Name(laptop.Identity.Machine, 2))))
			data[len(data)/2] ^= 1
			overwrite(t, root, ledger.Name(laptop.Identity.Machine, 2), data)
		},
		"rolled back": func(t *testing.T, root string, laptop Machine) {
			if err := os.Remove(filepath.Join(root, filepath.FromSlash(ledger.Name(laptop.Identity.Machine, 2)))); err != nil {
				t.Fatal(err)
			}
		},
		"not following the one before": func(t *testing.T, root string, laptop Machine) {
			// A valid change record in every way but the digest it names.
			first, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(ledger.Name(laptop.Identity.Machine, 1))))
			s := openSession(t, laptop)
			key := s.key
			s.close()
			r := ledger.Record{Machine: laptop.Identity.Machine, Seq: 3, Prev: ledger.Digest(first), Epoch: 1, Kind: ledger.Change}
			r.Body = ledger.SealBody(key, r, []byte(`{"versions":[]}`))
			appendSigned(t, laptop, r)
		},
		"enrolling a member again with other keys": func(t *testing.T, root string, laptop Machine) {
			second, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(ledger.Name(laptop.Identity.Machine, 2))))
			var prior ledger.Record
			prior, _ = ledger.Peek(second)
			var e enrollment
			_ = json.Unmarshal(prior.Body, &e)
			other, _ := identity.New()
			e.Member.Recipient = other.Public().Recipient.String()
			body, _ := json.Marshal(e)
			appendSigned(t, laptop, ledger.Record{Machine: laptop.Identity.Machine, Seq: 3, Prev: ledger.Digest(second), Epoch: 1, Kind: ledger.Enroll, Body: body})
		},
		"forked by its own key": func(t *testing.T, root string, laptop Machine) {
			first, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(ledger.Name(laptop.Identity.Machine, 1))))
			other, err := ledger.Sign(ledger.Record{Machine: laptop.Identity.Machine, Seq: 2, Prev: ledger.Digest(first), Epoch: 1, Kind: ledger.Enroll, Body: []byte(`{}`)}, laptop.Identity.Signing)
			if err != nil {
				t.Fatal(err)
			}
			overwrite(t, root, ledger.Name(laptop.Identity.Machine, 2), other)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			laptop, pc, root := pair(t)
			s := openSession(t, pc)
			if err := s.readLogs(ctx); err != nil {
				t.Fatal(err)
			}
			if err := s.save(); err != nil {
				t.Fatal(err)
			}
			s.close()
			tamper(t, root, laptop)
			again := openSession(t, pc)
			if err := again.readLogs(ctx); !errors.Is(err, ErrTampered) {
				t.Errorf("reading after the log was %s = %v, want ErrTampered", name, err)
			}
		})
	}
}

// A remote that drops out of reach mid-cycle, as a share whose network goes
// for a moment, answers every name as not there, the record read before
// among them. That is not a log rolled back: the cycle stops without calling
// the remote tampered with, and goes on once the remote is back.
func TestARemoteOutOfReachIsNotTakenForTampered(t *testing.T) {
	t.Parallel()
	_, pc, _ := pair(t)
	s := openSession(t, pc)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	s.close()
	h := &hiding{Remote: pc.Remote}
	h.set(func(string) bool { return true })
	away := pc
	away.Remote = h
	again := openSession(t, away)
	err := again.readLogs(ctx)
	if err == nil || errors.Is(err, ErrTampered) || !strings.Contains(err.Error(), "cannot be read now") {
		t.Errorf("reading with the remote out of reach = %v, want an error that is not ErrTampered", err)
	}
	again.close()
	h.set(nil)
	if err := openSession(t, away).readLogs(ctx); err != nil {
		t.Errorf("reading with the remote back = %v", err)
	}
}

// A record of an epoch this program does not know yet stops the reading and
// says so: epochs change when a machine is removed, which comes later.
func TestARecordOfAnotherEpochStopsTheReading(t *testing.T) {
	t.Parallel()
	laptop, pc, root := pair(t)
	second, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(ledger.Name(laptop.Identity.Machine, 2))))
	appendSigned(t, laptop, ledger.Record{Machine: laptop.Identity.Machine, Seq: 3, Prev: ledger.Digest(second), Epoch: 2, Kind: ledger.Change, Body: []byte(`x`)})
	s := openSession(t, pc)
	if err := s.readLogs(ctx); err == nil || !strings.Contains(err.Error(), "epoch 2") {
		t.Errorf("reading a record of epoch 2 = %v, want an error naming it", err)
	}
}

// appendSigned puts a record signed by m's own key into its log, past what
// it wrote, as a buggy or hostile build of the program could.
func appendSigned(t *testing.T, m Machine, r ledger.Record) {
	t.Helper()
	object, err := ledger.Sign(r, m.Identity.Signing)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Remote.Put(ctx, ledger.Name(r.Machine, r.Seq), object); err != nil {
		t.Fatal(err)
	}
}

// Nobody reads the log of a machine no member enrolled.
func TestAStrangersLogIsIgnored(t *testing.T) {
	t.Parallel()
	_, pc, root := pair(t)
	stranger := machine(t, root)
	object, err := ledger.Sign(ledger.Record{Machine: stranger.Identity.Machine, Seq: 1, Epoch: 1, Kind: ledger.Enroll, Body: []byte(`{}`)}, stranger.Identity.Signing)
	if err != nil {
		t.Fatal(err)
	}
	if err := stranger.Remote.Put(ctx, ledger.Name(stranger.Identity.Machine, 1), object); err != nil {
		t.Fatal(err)
	}
	s := openSession(t, pc)
	if err := s.readLogs(ctx); err != nil {
		t.Fatalf("a stranger's log stopped the reading: %v", err)
	}
	if _, ok := s.state.Logs[stranger.Identity.Machine]; ok {
		t.Error("the stranger's log was read")
	}
}

// Two machines writing with one identity, each from where the other also
// read, are caught at the first place in the log they both take.
func TestACopiedIdentityIsCaught(t *testing.T) {
	t.Parallel()
	laptop, _, root := pair(t)
	clone := machine(t, root)
	clone.Identity = laptop.Identity
	data, err := os.ReadFile(filepath.Join(laptop.State, stateFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clone.State, stateFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	a, b := openSession(t, laptop), openSession(t, clone)
	for _, s := range []*session{a, b} {
		if err := s.readLogs(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.append(ctx, ledger.Change, []byte(`{"versions":[]}`)); err != nil {
		t.Fatal(err)
	}
	if err := b.append(ctx, ledger.Change, []byte(`{"versions":[]}`)); !errors.Is(err, ErrCopied) {
		t.Errorf("the clone's append = %v, want ErrCopied", err)
	}
}
