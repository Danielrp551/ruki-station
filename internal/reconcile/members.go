package reconcile

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"filippo.io/age"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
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
	// Class is the class of files the remote is for: memory, the zero
	// value, or the workspace. Its records are signed for it, and a
	// remote's log of another class is not taken in.
	Class ledger.Class
}

// formatObject marks a folder as a remote and says its format.
const formatObject = "format"

// remoteFormat is the version of the remote's layout. A program refuses a
// remote of another.
const remoteFormat = 1

// workspaceFormat is the format of a workspace group's remote: one the
// binaries from before the workspace class refuse ("the remote is of format
// 2"), so that none of them takes it for memory's. Found by the independent
// review of step 8's design: with the class beside format 1, the installed
// binary took a workspace remote for memory's, and its request there kept
// the machine's own from ever being stored, in a bucket that never deletes.
const workspaceFormat = 2

type formatMark struct {
	Format int `json:"format"`
	// Class names the class of files the remote is for; memory's names
	// none, as it always wrote.
	Class ledger.Class `json:"class,omitempty"`
}

// markOf returns the format mark of a remote for class c.
func markOf(c ledger.Class) formatMark {
	if c.Stored() {
		return formatMark{Format: workspaceFormat, Class: c}
	}
	return formatMark{Format: remoteFormat}
}

// ErrNotARemote reports a folder that Init has not made a remote.
var ErrNotARemote = errors.New("reconcile: the folder is not a remote: run init there on the first machine, or check the path")

// ErrOtherClass reports a remote of another class of files than the one
// asked for: memory's for the workspace, or the reverse.
var ErrOtherClass = errors.New("reconcile: the remote is another group's")

// CheckRemote tells whether r is a remote Init made for class c, of a
// format this program knows: a request sent to any other folder would never
// be seen, and one sent to another class's remote would be litter there for
// good.
func CheckRemote(ctx context.Context, r remote.Remote, c ledger.Class) error {
	data, err := r.Get(ctx, formatObject, maxFormat)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNotARemote
	}
	// A bucket that refuses the access key says nothing of what it holds:
	// found in the first real run of the config group (14c5), a secret typed
	// wrong was said as a folder that is not a remote, to check the path of.
	if remote.KeyRefused(err) {
		return fmt.Errorf("reconcile: the remote refused the request: %w", err)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotARemote, err)
	}
	return checkMark(data, c)
}

// checkMark tells whether data is the format mark of a remote for class c,
// read strictly.
func checkMark(data []byte, c ledger.Class) error {
	var mark formatMark
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&mark); err != nil {
		return fmt.Errorf("%w: its format mark does not read", ErrNotARemote)
	}
	// Nothing after it: More stops at a closing bracket (found by the
	// independent review of step 8a).
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: its format mark does not read", ErrNotARemote)
	}
	known := (mark.Format == remoteFormat && mark.Class == ledger.Memory) || (mark.Format == workspaceFormat && mark.Class.Stored())
	switch {
	case !known && mark.Format > workspaceFormat:
		return fmt.Errorf("reconcile: the remote is of format %d, and this program knows only %d and %d", mark.Format, remoteFormat, workspaceFormat)
	case !known && mark.Format == workspaceFormat && mark.Class != ledger.Memory:
		return fmt.Errorf("reconcile: the remote is of a class of files this program does not know, %q: a newer version made it", mark.Class)
	case !known:
		return fmt.Errorf("%w: its format mark is not one this program writes", ErrNotARemote)
	case mark.Class != c:
		return fmt.Errorf("%w: it is the %s group's remote, not the %s's", ErrOtherClass, groupName(mark.Class), groupName(c))
	}
	return nil
}

// groupName names a class's group for a person.
func groupName(c ledger.Class) string { return c.Group() }

// CheckMade tells whether r is a remote Init finished for class c: its
// format mark, and a genesis. Found by the second independent review: Init
// stores the mark before the genesis, so a request sent between the two, to
// an Init stopped there, was taken, and kept that Init from ever finishing.
func CheckMade(ctx context.Context, r remote.Remote, c ledger.Class) error {
	if err := CheckRemote(ctx, r, c); err != nil {
		return err
	}
	machines, err := r.Dirs(ctx, "logs", maxLogs)
	if err != nil {
		return err
	}
	for _, machine := range machines {
		object, err := r.Get(ctx, ledger.Name(machine, 1), maxGenesis)
		if err != nil {
			continue
		}
		if rec, err := ledger.Peek(object); err == nil && rec.Kind == ledger.Genesis && rec.Machine == machine {
			return nil
		}
	}
	return fmt.Errorf("%w: its first machine has not finished init there; run init there again on that machine", ErrNotARemote)
}

// recordLimit is the most bytes a record of class c read from a remote may
// hold.
func recordLimit(c ledger.Class) int64 {
	if c.Stored() {
		return workspaceMaxRecord
	}
	return ledger.MaxRecord
}

// enrollmentLimit is the most bytes a record read while looking for an
// enrollment may hold: for the workspace, an enrollment's size, so that a
// machine joining does not read every change record in full. Found by the
// independent review of the workspace's logs. Memory reads as it always did.
func enrollmentLimit(c ledger.Class) int64 {
	if c.Stored() {
		return maxGenesis
	}
	return ledger.MaxRecord
}

// maxGenesis is the most bytes a genesis read from a remote may hold. A
// genesis holds one machine's public keys and the epoch key wrapped for it:
// the one measured held 11,873 bytes.
const maxGenesis = 1 << 20

// Joined tells whether a machine keeps a state in the folder state: it ran
// Init or Join there.
func Joined(state string) bool { return stateExists(state) }

// StateMatches tells whether the state m keeps is of the remote m reaches: a
// record it read before is there, as it read it.
func StateMatches(ctx context.Context, m Machine) error {
	s, err := open(m)
	if err != nil {
		return err
	}
	defer s.close()
	for _, machine := range slices.Sorted(maps.Keys(s.state.Logs)) {
		pos := s.state.Logs[machine]
		if pos.Seq == 0 {
			continue
		}
		object, err := m.Remote.Get(ctx, ledger.Name(machine, pos.Seq), ledger.MaxRecord)
		if err == nil && ledger.Digest(object) == pos.digest() {
			return nil
		}
	}
	return errors.New("reconcile: this machine's state is not of that remote: none of the records it read is there")
}

// maxFormat is the most bytes the format mark read from a remote may hold.
const maxFormat = 1 << 10

// enrollment is the body of a genesis or enroll record: the machine let in,
// the epoch key wrapped for it, and every member the writer trusted then, the
// new one included, which a joining machine adopts once it has checked the
// writer's fingerprint.
type enrollment struct {
	Member  memberKeys            `json:"member"`
	Wrap    []byte                `json:"wrap"`
	Members map[string]memberKeys `json:"members"`
	// Group is the digest of the group's epoch key, for the workspace
	// (group.go); memory's names none.
	Group string `json:"group,omitempty"`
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
	// maxRecord is the most bytes a record this machine appends may hold:
	// ledger.MaxRecord, or the workspace's workspaceMaxStored, lowered only
	// by tests; maxVersions, the most versions a workspace change record
	// holds.
	maxRecord, maxVersions int
	// release is the program's version a workspace cycle sends with its
	// changes (design, step 12, R12); "" is "dev".
	release string
	// dry is set on a preview's session: it puts nothing on the remote
	// (wpreview.go).
	dry bool
	// store is the workspace class's state on disk; nil for memory, whose
	// state is state.json.
	store *store
	// spooled, when set, runs between the workspace's two passes over the
	// logs: a test's way to change what was fetched before it is taken in.
	spooled func(*spool)
	// storeMu keeps the blob journal one writer's while the workspace's
	// puts run at once (storeBlob).
	storeMu sync.Mutex
}

func lockState(m Machine) (*lockfile.Lock, error) {
	if m.Remote == nil || m.Identity == nil || !filepath.IsAbs(m.State) {
		return nil, errors.New("reconcile: a machine needs a remote, an identity and an absolute state folder")
	}
	if !m.Class.Valid() {
		return nil, fmt.Errorf("reconcile: %q is not a class of files this program knows", m.Class)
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
	s := &session{m: m, lock: l, maxRecord: ledger.MaxRecord}
	if m.Class.Stored() {
		s.maxRecord, s.maxVersions = workspaceMaxStored, workspaceMaxVersions
	}
	if err := s.load(); err != nil {
		_ = l.Release()
		return nil, err
	}
	return s, nil
}

func (s *session) load() error {
	if s.m.Class.Stored() {
		return s.loadStore()
	}
	if storeExists(s.m.State) {
		// The store names its class: read only on this path, a memory
		// operation given a stored class's state by mistake.
		class := ledger.Workspace
		if _, st, err := readStore(s.m.State, s.m.Identity.Machine); err == nil {
			class = st.Class
		}
		return fmt.Errorf("reconcile: the state in %s is of the %s, not of the %s this operation was given", s.m.State, className(class), className(s.m.Class))
	}
	st, err := loadState(s.m.State, s.m.Identity.Machine)
	if err != nil {
		return err
	}
	if st.Class != s.m.Class {
		return fmt.Errorf("reconcile: the state in %s is of the %s, not of the %s this operation was given", s.m.State, className(st.Class), className(s.m.Class))
	}
	key, err := seal.Unwrap(st.Wrap, s.m.Identity.Age)
	if err != nil {
		return fmt.Errorf("reconcile: the epoch key in this machine's state does not open with its identity: %w", err)
	}
	g := newGraph(s.m.Class)
	for _, v := range st.Versions {
		if _, err := g.Add(v); err != nil {
			return fmt.Errorf("reconcile: the state holds a version that does not fit: %w", err)
		}
	}
	s.state, s.key, s.graph = st, key, g
	return s.replayJournal()
}

// loadStore loads a workspace machine's state from its store, which holds
// its journal too: what a stopped cycle appended is there.
func (s *session) loadStore() error {
	if stateExists(s.m.State) && !storeExists(s.m.State) {
		return fmt.Errorf("reconcile: the state in %s is of the %s, not of the %s this operation was given", s.m.State, className(ledger.Memory), className(s.m.Class))
	}
	store, st, err := openStore(s.m.State, s.m.Identity.Machine, s.m.Class)
	if err != nil {
		return err
	}
	key, err := seal.Unwrap(st.Wrap, s.m.Identity.Age)
	if err != nil {
		store.close()
		return fmt.Errorf("reconcile: the epoch key in this machine's state does not open with its identity: %w", err)
	}
	g, err := store.graph(st.Class)
	if err != nil {
		store.close()
		return err
	}
	s.state, s.key, s.graph, s.store = st, key, g, store
	return nil
}

func (s *session) close() {
	if s.store != nil {
		s.store.close()
	}
	_ = s.lock.Release()
}

func (s *session) save() error {
	if s.store != nil {
		if err := s.store.flush(s.state, s.graph); err != nil {
			return err
		}
		return s.store.commit()
	}
	s.state.Versions = append(s.graph.all(), s.graph.Waiting()...)
	if err := s.state.save(s.m.State); err != nil {
		return err
	}
	return s.clearJournal()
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
	// A remote of the other class is said as such, not as one to join.
	switch err := CheckRemote(ctx, m.Remote, m.Class); {
	case errors.Is(err, ErrOtherClass):
		return err
	case err != nil && !errors.Is(err, ErrNotARemote):
		return err
	}
	names, err := m.Remote.List(ctx, "")
	if err != nil {
		return err
	}
	for _, n := range names {
		if n != formatObject && n != genesisName {
			return fmt.Errorf("reconcile: the remote already holds %s; join it instead of making it again", n)
		}
	}
	object, err := m.Remote.Get(ctx, genesisName, ledger.MaxRecord)
	if err == nil && m.Class.Stored() {
		// Found by the independent review of step 8a: a genesis this
		// machine signed is not this init's for that alone; another
		// group's, served here, would make this group with that one's key.
		// A workspace init keeps its genesis before it stores it, and takes
		// one found only if it is that one, before it writes anything.
		kept, kerr := atomicfile.ReadFileLimit(filepath.Join(m.State, keptGenesis), ledger.MaxRecord)
		if kerr != nil || !bytes.Equal(kept, object) {
			return fmt.Errorf("reconcile: the remote holds a genesis of this machine that this init did not make here, as another group's: make the group at a remote of its own")
		}
	}
	mark, _ := json.Marshal(markOf(m.Class))
	if err := remote.Store(ctx, m.Remote, formatObject, append(mark, '\n')); err != nil {
		return err
	}

	st := &state{Format: stateFormat, Machine: me, Epoch: 1, Members: map[string]memberKeys{me: keysOf(m.Identity)},
		Logs: map[string]position{}, Local: map[string]string{}, Class: m.Class, Settling: m.Class.Stored()}
	switch {
	case err == nil:
		// A genesis this machine published before it stopped.
		r, err := m.Class.Open(object, me, 1, m.Identity.Signing.Public().(ed25519.PublicKey))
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
		e := enrollment{Member: keysOf(m.Identity), Wrap: wrap, Members: st.Members}
		if m.Class.Stored() {
			e.Group = groupDigest(key)
		}
		body, err := json.Marshal(e)
		if err != nil {
			return fmt.Errorf("reconcile: %w", err)
		}
		object, err = m.Class.Sign(ledger.Record{Machine: me, Seq: 1, Epoch: 1, Kind: ledger.Genesis, Body: body}, m.Identity.Signing)
		if err != nil {
			return err
		}
		if m.Class.Stored() {
			if err := atomicfile.Replace(filepath.Join(m.State, keptGenesis), object); err != nil {
				return err
			}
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
	return saveNew(m, st)
}

// keptGenesis is the file, in a workspace machine's state folder, where its
// Init keeps the genesis it makes before storing it, and leaves it: an Init
// stopped after storing it, or run again over a state lost, takes the one
// on the remote only if it is that one.
const keptGenesis = "genesis"

// saveNew saves the state of a machine that just made or joined a remote:
// a workspace machine's as a store.
func saveNew(m Machine, st *state) error {
	if m.Class.Stored() {
		return createStore(m.State, st)
	}
	return st.save(m.State)
}

// className says a class to a person.
func className(c ledger.Class) string {
	if c == ledger.Memory {
		return "memory class"
	}
	return fmt.Sprintf("%q class", c)
}

// requestPurpose is what a request's signature is made for, marked with
// the class for any but memory: found by the review of the class binding,
// a request one group's remote held, copied into the other's, enrolled its
// machine there.
const requestPurpose = "enrollment request"

type request struct {
	Keys      []byte `json:"keys"`
	Signature []byte `json:"signature"`
}

func requestName(machine string) string { return "requests/" + machine }

// maxRequest is the most bytes a request read from the remote may hold. A
// request holds a machine's public keys and a signature, a few kilobytes.
const maxRequest = 1 << 20

// Request asks to be let into a remote: it publishes this machine's public
// keys, signed with its own key, and returns its fingerprint for the person
// to read on this screen and type on a machine already in.
func Request(ctx context.Context, m Machine) (string, error) {
	// Only at a remote made for this class: a request at another's would be
	// litter there for good, and keep this machine's own request there from
	// being stored (found by the independent review of step 8's design).
	if err := CheckMade(ctx, m.Remote, m.Class); err != nil {
		return "", err
	}
	object, err := requestObject(m)
	if err != nil {
		return "", err
	}
	if err := remote.Store(ctx, m.Remote, requestName(m.Identity.Machine), object); err != nil {
		return "", err
	}
	return m.Identity.Public().Fingerprint(), nil
}

// requestObject returns m's request: its public keys, signed for its class.
func requestObject(m Machine) ([]byte, error) {
	return requestOf(keysOf(m.Identity), m.Identity.Signing, m.Class)
}

// requestOf returns the request of the machine whose public keys are keys,
// signed by signer for class c. A request is stored once, under the
// machine's name, in a remote that may never delete: its bytes are pinned
// (wire tests), as a change would keep a machine that asked before from
// asking again.
func requestOf(keys memberKeys, signer ed25519.PrivateKey, c ledger.Class) ([]byte, error) {
	data, err := json.Marshal(keys)
	if err != nil {
		return nil, fmt.Errorf("reconcile: %w", err)
	}
	object, err := json.Marshal(request{Keys: data, Signature: seal.Sign(signer, c.Purpose(requestPurpose), data)})
	if err != nil {
		return nil, fmt.Errorf("reconcile: %w", err)
	}
	return object, nil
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
//
// The error never says which fingerprint the keys have. Found by the
// independent review: it did, and those keys come from the remote, so a
// hostile remote that swapped them had the program hand its own fingerprint
// to the person, who typed it back and let a stranger in. A fingerprint is
// read on the machine's own screen, never from the remote.
var ErrFingerprint = errors.New("reconcile: the fingerprint does not match the keys; nothing was done")

// Enroll lets machine in. fingerprint is what the person read on that
// machine's screen; unless the request's keys have exactly that fingerprint,
// nothing is done. The epoch key is wrapped for the machine and an enroll
// record carrying it, with every member this machine trusts, is appended to
// this machine's log. A machine already a member is checked the same way:
// enrolling it again does nothing, and only with its own fingerprint.
func Enroll(ctx context.Context, m Machine, machine, fingerprint string) error {
	if !machineName.MatchString(machine) {
		return fmt.Errorf("reconcile: %q is not a machine id", machine)
	}
	s, err := open(m)
	if err != nil {
		return err
	}
	defer s.close()
	// What the logs say decides who is a member: an Enroll stopped after its
	// record was published left this machine's state without the new member.
	if err := s.readLogs(ctx); err != nil {
		return err
	}
	if err := s.abandoned(); err != nil {
		return fmt.Errorf("reconcile: nobody is let into a remote being left: %w", err)
	}
	if keys, member := s.state.Members[machine]; member {
		// Found by the independent review: a member was answered as enrolled
		// whatever fingerprint was typed, as if it had been checked.
		got, err := keys.fingerprint()
		if err != nil {
			return err
		}
		if !sameFingerprint(got, fingerprint) {
			return fmt.Errorf("%w: machine %s is a member, and its keys have another", ErrFingerprint, machine)
		}
		return s.save()
	}
	object, err := m.Remote.Get(ctx, requestName(machine), maxRequest)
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
	if !seal.Verify(keys.Signing, m.Class.Purpose(requestPurpose), req.Keys, req.Signature) {
		return fmt.Errorf("reconcile: the request of %s is not signed by its own key", machine)
	}
	got, err := keys.fingerprint()
	if err != nil {
		return err
	}
	if !sameFingerprint(got, fingerprint) {
		return fmt.Errorf("%w: the keys machine %s asked to join with have another", ErrFingerprint, machine)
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
	body, err := json.Marshal(enrollment{Member: keys, Wrap: wrap, Members: members, Group: s.ownGroup()})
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
// that enrolled this one. Nothing found on the remote is believed before it
// is checked: the enroll record must be stored where its own machine and
// place say, its writer must have exactly that fingerprint, and the writer's
// whole log up to it must open with the keys of that fingerprint and end in
// that very record. Only then are the members it lists trusted, its epoch
// taken and its wrap opened. A remote may hold forged enrollments beside the
// real one; each is tried, and none can stand in for it.
func Join(ctx context.Context, m Machine, enrollerFingerprint string) error {
	if m.Class.Stored() {
		return fmt.Errorf("reconcile: a %s group is joined with its group code (JoinWorkspace)", groupName(m.Class))
	}
	return join(ctx, m, enrollerFingerprint, "")
}

// JoinWorkspace finishes letting this machine into a workspace group, as
// Join does, once enrolled by the machine whose fingerprint is given, and
// only into the group whose code the person read on that machine's screen:
// the same machines may have enrolled it in another group of the class, as
// a test bucket's (design, step 8, item 6).
func JoinWorkspace(ctx context.Context, m Machine, enrollerFingerprint, group string) error {
	if !m.Class.Stored() {
		return fmt.Errorf("reconcile: JoinWorkspace joins a workspace group, not the %s's", className(m.Class))
	}
	if group == "" {
		return fmt.Errorf("reconcile: a %s group is joined with its group code, read on the enrolling machine's screen", groupName(m.Class))
	}
	return join(ctx, m, enrollerFingerprint, group)
}

func join(ctx context.Context, m Machine, enrollerFingerprint, group string) error {
	l, err := lockState(m)
	if err != nil {
		return err
	}
	defer func() { _ = l.Release() }()
	if stateExists(m.State) {
		return errors.New("reconcile: this machine already has a state for this remote")
	}
	if err := CheckRemote(ctx, m.Remote, m.Class); err != nil {
		return err
	}
	// Found by the third independent review: every enrollment found was held
	// before any was checked, up to a record's size each, so a remote that
	// planted many held them all at once. Each is checked as it is found,
	// and only why it was refused is kept.
	me := m.Identity.Machine
	var refused []error
	found := false
	err = eachEnrollment(ctx, m.Remote, me, enrollmentLimit(m.Class), func(c candidate) bool {
		found = true
		st, err := c.check(ctx, m, enrollerFingerprint, group)
		if err != nil {
			refused = append(refused, err)
			return true
		}
		refused = nil
		err = saveNew(m, st)
		if err != nil {
			refused = []error{err}
		}
		return false
	})
	switch {
	case err != nil:
		return err
	case !found:
		return errors.New("reconcile: no member has enrolled this machine yet: run enroll on a machine already in, with this machine's fingerprint")
	}
	return errors.Join(refused...)
}

// candidate is an enroll record for this machine found on the remote,
// before anything about it is believed.
type candidate struct {
	machine string
	seq     uint64
	object  []byte
	record  ledger.Record
	body    enrollment
}

// check returns the state that joining by c would give, or why c is not to
// be believed.
func (c candidate) check(ctx context.Context, m Machine, typed, group string) (*state, error) {
	enroller, ok := c.body.Members[c.machine]
	if !ok || enroller.Machine != c.machine {
		return nil, fmt.Errorf("reconcile: an enrollment in the log of %s does not list its own writer", c.machine)
	}
	got, err := enroller.fingerprint()
	if err != nil {
		return nil, err
	}
	if !sameFingerprint(got, typed) {
		return nil, fmt.Errorf("%w: machine %s, which enrolled this one, has another", ErrFingerprint, c.machine)
	}
	var prev [32]byte
	for seq := uint64(1); seq <= c.seq; seq++ {
		object, err := m.Remote.Get(ctx, ledger.Name(c.machine, seq), recordLimit(m.Class))
		if err != nil {
			return nil, err
		}
		rec, err := m.Class.Open(object, c.machine, seq, enroller.Signing)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrTampered, err)
		}
		if rec.Prev != prev {
			return nil, fmt.Errorf("%w: the log of %s is broken at %d", ErrTampered, c.machine, seq)
		}
		prev = ledger.Digest(object)
		if seq == c.seq && !bytes.Equal(object, c.object) {
			return nil, fmt.Errorf("%w: the enrollment found is not the record stored at %s", ErrTampered, ledger.Name(c.machine, seq))
		}
	}
	me := m.Identity.Machine
	mine := keysOf(m.Identity)
	if listed := c.body.Members[me]; c.body.Member.Machine != me || listed.Recipient != mine.Recipient || !bytes.Equal(listed.Signing, mine.Signing) {
		return nil, fmt.Errorf("reconcile: machine %s enrolled other keys under this machine's id", c.machine)
	}
	key, err := seal.Unwrap(c.body.Wrap, m.Identity.Age)
	if err != nil {
		return nil, fmt.Errorf("reconcile: the enrollment's wrap does not open with this machine's identity: %w", err)
	}
	if m.Class.Stored() {
		// The code is the key's, never the body's alone: a body may name
		// any group.
		if !sameFingerprint(groupCode(key), group) {
			return nil, fmt.Errorf("%w: machine %s enrolled this one in another group than the code typed", ErrGroup, c.machine)
		}
		if c.body.Group != groupDigest(key) {
			return nil, fmt.Errorf("%w: the enrollment by %s does not name its own group", ErrTampered, c.machine)
		}
	}
	return &state{Format: stateFormat, Machine: me, Epoch: c.record.Epoch, Wrap: c.body.Wrap, Members: c.body.Members,
		Logs: map[string]position{}, Local: map[string]string{}, Class: m.Class, Settling: m.Class.Stored()}, nil
}

// eachEnrollment calls try with each enroll record for machine on the remote
// that is stored at the name its own machine and place give, in the order of
// the names, until try returns false. None is checked further here, and
// none is held past its call.
func eachEnrollment(ctx context.Context, r remote.Remote, machine string, limit int64, try func(candidate) bool) error {
	names, err := r.List(ctx, "logs")
	if err != nil {
		return err
	}
	slices.Sort(names)
	for _, n := range names {
		object, err := r.Get(ctx, n, limit)
		if err != nil {
			continue
		}
		rec, err := ledger.Peek(object)
		if err != nil || rec.Kind != ledger.Enroll || ledger.Name(rec.Machine, rec.Seq) != n {
			continue
		}
		var e enrollment
		if json.Unmarshal(rec.Body, &e) == nil && e.Member.Machine == machine {
			if !try(candidate{machine: rec.Machine, seq: rec.Seq, object: object, record: rec, body: e}) {
				return nil
			}
		}
	}
	return nil
}

// workspaceRelease is the program's version the session's changes carry.
func (s *session) workspaceRelease() string {
	if s.release == "" {
		return "dev"
	}
	return s.release
}

// Founded tells whether this machine made m's group: its log's first record
// on the remote is its own genesis (design 28, R4: adoption is published
// only from the machine that made the config group). A remote that holds no
// such record says no; one that does not answer, an error.
func Founded(ctx context.Context, m Machine) (bool, error) {
	object, err := m.Remote.Get(ctx, ledger.Name(m.Identity.Machine, 1), maxGenesis)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("reconcile: whether this machine made the group cannot be told now: %w", err)
	}
	rec, err := ledger.Peek(object)
	return err == nil && rec.Kind == ledger.Genesis && rec.Machine == m.Identity.Machine, nil
}
