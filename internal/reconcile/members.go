package reconcile

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"filippo.io/age"

	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// Machine is where one machine meets a remote: the remote, the machine's
// identity, and the folder where it keeps its state for that remote.
type Machine struct {
	Remote   remote.Remote
	Identity *identity.Identity
	// State is the machine's folder for this remote, made if missing. One
	// operation at a time holds its lock.
	State string
}

// formatObject marks a folder as a remote and says its format.
const formatObject = "format"

// remoteFormat is the version of the remote's layout. A program refuses a
// remote of another.
const remoteFormat = 1

type formatMark struct {
	Format int `json:"format"`
}

// enrollment is the body of a genesis or enroll record: the machine let in,
// the epoch key wrapped for it, and every member the writer trusted then, the
// new one included, which a joining machine adopts once it has checked the
// writer's fingerprint.
type enrollment struct {
	Member  memberKeys            `json:"member"`
	Wrap    []byte                `json:"wrap"`
	Members map[string]memberKeys `json:"members"`
}

func keysOf(id *identity.Identity) memberKeys {
	pub := id.Public()
	return memberKeys{Machine: id.Machine, Recipient: pub.Recipient.String(), Signing: pub.Signing}
}

// fingerprint returns the fingerprint of a member's keys, as identity shows
// it on the member's own screen.
func (k memberKeys) fingerprint() (string, error) {
	r, err := age.ParseHybridRecipient(k.Recipient)
	if err != nil {
		return "", fmt.Errorf("reconcile: machine %s has no valid recipient: %w", k.Machine, err)
	}
	if len(k.Signing) != ed25519.PublicKeySize {
		return "", fmt.Errorf("reconcile: machine %s has no valid signing key", k.Machine)
	}
	return identity.Public{Machine: k.Machine, Recipient: r, Signing: ed25519.PublicKey(k.Signing)}.Fingerprint(), nil
}

func sameFingerprint(a, b string) bool {
	norm := func(s string) string {
		return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(s))
	}
	return norm(a) != "" && norm(a) == norm(b)
}

// session is one operation on a machine's state: the lock held, the state
// loaded, the epoch key opened.
type session struct {
	m     Machine
	lock  *lockfile.Lock
	state *state
	key   seal.EpochKey
	graph *Graph
	// read is whether this session has read the logs, which appending to
	// this machine's own log requires: a record a crash left published must
	// be learned of before the next one takes a place.
	read bool
}

func lockState(m Machine) (*lockfile.Lock, error) {
	if m.Remote == nil || m.Identity == nil || !filepath.IsAbs(m.State) {
		return nil, errors.New("reconcile: a machine needs a remote, an identity and an absolute state folder")
	}
	if err := os.MkdirAll(m.State, 0o700); err != nil {
		return nil, fmt.Errorf("reconcile: %w", err)
	}
	l, err := lockfile.Acquire(filepath.Join(m.State, lockFile))
	if errors.Is(err, lockfile.ErrHeld) {
		return nil, fmt.Errorf("reconcile: another operation on this machine's state is running: %w", err)
	}
	return l, err
}

func open(m Machine) (*session, error) {
	l, err := lockState(m)
	if err != nil {
		return nil, err
	}
	s := &session{m: m, lock: l}
	if err := s.load(); err != nil {
		_ = l.Release()
		return nil, err
	}
	return s, nil
}

func (s *session) load() error {
	st, err := loadState(s.m.State, s.m.Identity.Machine)
	if err != nil {
		return err
	}
	key, err := seal.Unwrap(st.Wrap, s.m.Identity.Age)
	if err != nil {
		return fmt.Errorf("reconcile: the epoch key in this machine's state does not open with its identity: %w", err)
	}
	g := NewGraph()
	for _, v := range st.Versions {
		if _, err := g.Add(v); err != nil {
			return fmt.Errorf("reconcile: the state holds a version that does not fit: %w", err)
		}
	}
	s.state, s.key, s.graph = st, key, g
	return nil
}

func (s *session) close() { _ = s.lock.Release() }

func (s *session) save() error {
	s.state.Versions = append(s.graph.all(), s.graph.Waiting()...)
	return s.state.save(s.m.State)
}

// Init makes an empty folder a remote, with this machine as its first member.
// A remote is never made twice: one that holds anything but what an Init of
// this machine left when it was stopped is refused, and Init stopped midway
// is finished by running it again.
func Init(ctx context.Context, m Machine) error {
	l, err := lockState(m)
	if err != nil {
		return err
	}
	defer func() { _ = l.Release() }()
	if stateExists(m.State) {
		return errors.New("reconcile: this machine already has a state for this remote")
	}
	me := m.Identity.Machine
	genesisName := ledger.Name(me, 1)
	names, err := m.Remote.List(ctx, "")
	if err != nil {
		return err
	}
	for _, n := range names {
		if n != formatObject && n != genesisName {
			return fmt.Errorf("reconcile: the remote already holds %s; join it instead of making it again", n)
		}
	}
	mark, _ := json.Marshal(formatMark{Format: remoteFormat})
	if err := remote.Store(ctx, m.Remote, formatObject, append(mark, '\n')); err != nil {
		return err
	}

	st := &state{Format: stateFormat, Machine: me, Epoch: 1, Members: map[string]memberKeys{me: keysOf(m.Identity)},
		Logs: map[string]position{}, Local: map[string]string{}}
	object, err := m.Remote.Get(ctx, genesisName)
	switch {
	case err == nil:
		// A genesis this machine published before it stopped.
		r, err := ledger.Open(object, me, 1, m.Identity.Signing.Public().(ed25519.PublicKey))
		if err != nil || r.Kind != ledger.Genesis {
			return fmt.Errorf("reconcile: %s is not this machine's genesis: %w", genesisName, err)
		}
		var e enrollment
		if err := json.Unmarshal(r.Body, &e); err != nil {
			return fmt.Errorf("reconcile: this machine's genesis does not read: %w", err)
		}
		st.Wrap = e.Wrap
	case errors.Is(err, fs.ErrNotExist):
		key := seal.NewEpochKey()
		wrap, err := seal.Wrap(key, m.Identity.Age.Recipient())
		if err != nil {
			return err
		}
		body, err := json.Marshal(enrollment{Member: keysOf(m.Identity), Wrap: wrap, Members: st.Members})
		if err != nil {
			return fmt.Errorf("reconcile: %w", err)
		}
		object, err = ledger.Sign(ledger.Record{Machine: me, Seq: 1, Epoch: 1, Kind: ledger.Genesis, Body: body}, m.Identity.Signing)
		if err != nil {
			return err
		}
		if err := remote.Store(ctx, m.Remote, genesisName, object); err != nil {
			return err
		}
		st.Wrap = wrap
	default:
		return err
	}
	if _, err := seal.Unwrap(st.Wrap, m.Identity.Age); err != nil {
		return fmt.Errorf("reconcile: the genesis's wrap does not open with this machine's identity: %w", err)
	}
	st.Logs[me] = newPosition(1, ledger.Digest(object))
	return st.save(m.State)
}

// requestPurpose is what a request's signature is made for.
const requestPurpose = "enrollment request"

type request struct {
	Keys      []byte `json:"keys"`
	Signature []byte `json:"signature"`
}

func requestName(machine string) string { return "requests/" + machine }

// Request asks to be let into a remote: it publishes this machine's public
// keys, signed with its own key, and returns its fingerprint for the person
// to read on this screen and type on a machine already in.
func Request(ctx context.Context, m Machine) (string, error) {
	keys, err := json.Marshal(keysOf(m.Identity))
	if err != nil {
		return "", fmt.Errorf("reconcile: %w", err)
	}
	object, err := json.Marshal(request{Keys: keys, Signature: seal.Sign(m.Identity.Signing, requestPurpose, keys)})
	if err != nil {
		return "", fmt.Errorf("reconcile: %w", err)
	}
	if err := remote.Store(ctx, m.Remote, requestName(m.Identity.Machine), object); err != nil {
		return "", err
	}
	return m.Identity.Public().Fingerprint(), nil
}

// Requests returns the machines asking to be let in that are not members.
func Requests(ctx context.Context, m Machine) ([]string, error) {
	s, err := open(m)
	if err != nil {
		return nil, err
	}
	defer s.close()
	names, err := m.Remote.List(ctx, "requests")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range names {
		machine := strings.TrimPrefix(n, "requests/")
		if _, member := s.state.Members[machine]; !member && machineName.MatchString(machine) {
			out = append(out, machine)
		}
	}
	return out, nil
}

// ErrFingerprint reports a fingerprint that is not the one the keys have:
// the keys are not the machine the person means, and nothing is done.
var ErrFingerprint = errors.New("reconcile: the fingerprint does not match the keys; nothing was done")

// Enroll lets machine in. fingerprint is what the person read on that
// machine's screen; unless the request's keys have exactly that fingerprint,
// nothing is done. The epoch key is wrapped for the machine and an enroll
// record carrying it, with every member this machine trusts, is appended to
// this machine's log.
func Enroll(ctx context.Context, m Machine, machine, fingerprint string) error {
	s, err := open(m)
	if err != nil {
		return err
	}
	defer s.close()
	if _, member := s.state.Members[machine]; member {
		return nil
	}
	object, err := m.Remote.Get(ctx, requestName(machine))
	if err != nil {
		return fmt.Errorf("reconcile: machine %s has not asked to join: %w", machine, err)
	}
	var req request
	if err := json.Unmarshal(object, &req); err != nil {
		return fmt.Errorf("reconcile: the request of %s does not read: %w", machine, err)
	}
	var keys memberKeys
	if err := json.Unmarshal(req.Keys, &keys); err != nil || keys.Machine != machine {
		return fmt.Errorf("reconcile: the request of %s does not hold its keys", machine)
	}
	if !seal.Verify(keys.Signing, requestPurpose, req.Keys, req.Signature) {
		return fmt.Errorf("reconcile: the request of %s is not signed by its own key", machine)
	}
	got, err := keys.fingerprint()
	if err != nil {
		return err
	}
	if !sameFingerprint(got, fingerprint) {
		return fmt.Errorf("%w: machine %s's keys have %s", ErrFingerprint, machine, got)
	}
	if err := s.readLogs(ctx); err != nil {
		return err
	}
	recipient, err := age.ParseHybridRecipient(keys.Recipient)
	if err != nil {
		return err
	}
	wrap, err := seal.Wrap(s.key, recipient)
	if err != nil {
		return err
	}
	members := map[string]memberKeys{machine: keys}
	for id, k := range s.state.Members {
		members[id] = k
	}
	body, err := json.Marshal(enrollment{Member: keys, Wrap: wrap, Members: members})
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	if err := s.append(ctx, ledger.Enroll, body); err != nil {
		return err
	}
	s.state.Members[machine] = keys
	return s.save()
}

// Join finishes letting this machine in, once a member has enrolled it.
// enrollerFingerprint is what the person read on the screen of the machine
// that enrolled this one; unless the enrollment was signed by keys with
// exactly that fingerprint, nothing is done. This machine then trusts the
// members the enroller listed, and reads their logs from the start.
func Join(ctx context.Context, m Machine, enrollerFingerprint string) error {
	l, err := lockState(m)
	if err != nil {
		return err
	}
	defer func() { _ = l.Release() }()
	if stateExists(m.State) {
		return errors.New("reconcile: this machine already has a state for this remote")
	}
	me := m.Identity.Machine
	r, e, err := findEnrollment(ctx, m.Remote, me)
	if err != nil {
		return err
	}
	enroller, ok := e.Members[r.Machine]
	if !ok {
		return fmt.Errorf("reconcile: the enrollment of this machine does not list its own writer, %s", r.Machine)
	}
	got, err := enroller.fingerprint()
	if err != nil {
		return err
	}
	if !sameFingerprint(got, enrollerFingerprint) {
		return fmt.Errorf("%w: machine %s, which enrolled this one, has %s", ErrFingerprint, r.Machine, got)
	}
	// The enroller's log, from its start to this enrollment, must be its own.
	var prev [32]byte
	for seq := uint64(1); seq <= r.Seq; seq++ {
		object, err := m.Remote.Get(ctx, ledger.Name(r.Machine, seq))
		if err != nil {
			return err
		}
		rec, err := ledger.Open(object, r.Machine, seq, enroller.Signing)
		if err != nil {
			return err
		}
		if rec.Prev != prev {
			return fmt.Errorf("reconcile: the log of %s is broken at %d", r.Machine, seq)
		}
		prev = ledger.Digest(object)
	}
	mine := keysOf(m.Identity)
	if listed := e.Members[me]; listed.Recipient != mine.Recipient || !bytes.Equal(listed.Signing, mine.Signing) || e.Member.Machine != me {
		return fmt.Errorf("reconcile: machine %s enrolled other keys under this machine's id", r.Machine)
	}
	if _, err := seal.Unwrap(e.Wrap, m.Identity.Age); err != nil {
		return fmt.Errorf("reconcile: the enrollment's wrap does not open with this machine's identity: %w", err)
	}
	st := &state{Format: stateFormat, Machine: me, Epoch: r.Epoch, Wrap: e.Wrap, Members: e.Members,
		Logs: map[string]position{}, Local: map[string]string{}}
	return st.save(m.State)
}

// findEnrollment looks through every log for the record that enrolls
// machine. Nothing it finds is trusted yet: Join checks it before acting.
func findEnrollment(ctx context.Context, r remote.Remote, machine string) (ledger.Record, enrollment, error) {
	names, err := r.List(ctx, "logs")
	if err != nil {
		return ledger.Record{}, enrollment{}, err
	}
	slices.Sort(names)
	for _, n := range names {
		object, err := r.Get(ctx, n)
		if err != nil {
			continue
		}
		rec, err := ledger.Peek(object)
		if err != nil || rec.Kind != ledger.Enroll {
			continue
		}
		var e enrollment
		if json.Unmarshal(rec.Body, &e) == nil && e.Member.Machine == machine {
			return rec, e, nil
		}
	}
	return ledger.Record{}, enrollment{}, fmt.Errorf("reconcile: no member has enrolled this machine yet: run enroll on a machine already in, with this machine's fingerprint")
}
