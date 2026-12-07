package reconcile

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/seal"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Status is what a machine knows of its remote, from its own state alone.
type Status struct {
	Machine     string
	Fingerprint string
	Epoch       uint64
	// Members are the machines this one trusts, itself among them.
	Members []MemberStatus
	// Files counts the files this machine holds a version of.
	Files int
	// Versions and Waiting count the versions known, and those waiting for
	// a parent that has not arrived.
	Versions, Waiting int
	// Unmerged are the paths whose versions made apart are not merged yet.
	Unmerged []string
	// Group is the group's code, as a person reads it to join a machine to
	// a workspace group (group.go).
	Group string
	// Unread is, for a workspace state read without the lock, how many of
	// its bytes past the last whole entry could not be read: a cycle was
	// writing them, or they are damaged, which the next cycle says.
	Unread int64
	// Held are the paths the group keeps that the last scan held here, by
	// this machine's rules or markers: kept on every machine, not
	// synchronized here while so (design, step 9).
	Held []HeldPath
	// Copies are the workspace's conflict copies, and Marked the files
	// whose merge here holds conflict markers, that wait to be resolved
	// (design, step 10).
	Copies []CopyStatus
	Marked []string
	// NotSent are the workspace's paths whose changes here wait, unsent,
	// past this machine's caps, as the last cycle said (design, step 11);
	// Rewriting, those rewritten here in each of the last cycles, waiting to
	// settle (step 11b).
	NotSent, Rewriting []string
	// Approved is the code of the preview a person last approved here, ""
	// for none (no cycle runs before one); ApprovedAt, when; ApprovedLeft,
	// how many versions it named are still to be sent (design, step 12).
	Approved     string
	ApprovedAt   time.Time
	ApprovedLeft int
}

// HeldPath is a path held here, and why.
type HeldPath struct {
	Path, Why string
}

// MemberStatus is one member as this machine knows it.
type MemberStatus struct {
	Machine     string
	Fingerprint string
	// Read is how many records of its log this machine has read.
	Read uint64
	// Self marks this machine.
	Self bool
	// Left says the member left the remote for another; TakenAway, that a
	// member that left took it away.
	Left, TakenAway bool
}

// Inspect returns what the machine of id knows of its remote, from its state
// in the folder state alone, holding its lock for the moment it takes.
//
// Found by the independent review: status opened the remote first, so with
// the share out of reach, as on a laptop away from home, it failed instead
// of saying what the machine knows. Inspect is given no remote at all: one
// that refuses every use.
//
// The class is the state's own: found by the review of the class binding,
// a workspace machine's status was counted with memory's ids.
//
// A workspace machine's state is read without the lock (design, step 8,
// item 7): a workspace cycle holds it for minutes. What a cycle appends is
// read to its last whole entry.
func Inspect(id *identity.Identity, state string) (Status, error) {
	m := Machine{Remote: noRemote{}, Identity: id, State: state}
	if storeExists(state) {
		m.Class = ledger.Workspace
		return inspectStore(m)
	}
	if st, err := loadState(state, id.Machine); err == nil {
		m.Class = st.Class
	}
	s, err := open(m)
	if err != nil {
		return Status{}, err
	}
	defer s.close()
	return s.status(), nil
}

// inspectStore returns what a workspace machine knows, read from its store
// without the lock.
func inspectStore(m Machine) (Status, error) {
	store, st, err := readStore(m.State, m.Identity.Machine)
	if err != nil {
		return Status{}, err
	}
	key, err := seal.Unwrap(st.Wrap, m.Identity.Age)
	if err != nil {
		return Status{}, fmt.Errorf("reconcile: the epoch key in this machine's state does not open with its identity: %w", err)
	}
	g, err := store.graph()
	if err != nil {
		return Status{}, err
	}
	s := &session{m: m, state: st, key: key, graph: g, store: store}
	status := s.status()
	status.Copies, status.Marked = s.copies(), s.marked()
	status.NotSent = slices.Sorted(maps.Keys(store.said))
	status.Approved, status.ApprovedLeft = st.Approved, len(store.approved)
	if st.ApprovedAt != 0 {
		status.ApprovedAt = time.Unix(0, st.ApprovedAt)
	}
	for path, e := range store.rewrites {
		if e.Waited != "" {
			status.Rewriting = append(status.Rewriting, path)
		}
	}
	slices.Sort(status.Rewriting)
	status.Unread = max(store.onDisk-store.size, 0)
	// The holds the last scan saw, not those kept only for a file waiting to
	// be let in; over every path the group keeps, this machine's or not
	// (found by the independent review of step 9a).
	holds := map[string]string{}
	for p, h := range store.held {
		if !h.Waiting {
			holds[workspace.Fold(p)] = p
		}
	}
	paths := g.Paths()
	for path := range st.Local {
		if _, ok := g.byPath[path]; !ok {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	for _, path := range slices.Compact(paths) {
		if !s.keeps(path) {
			continue
		}
		if hold := coveringHold(path, holds); hold != "" {
			status.Held = append(status.Held, HeldPath{Path: path, Why: store.held[hold].Why.String()})
		}
	}
	return status, nil
}

// keeps tells whether the group keeps a content of path: this machine's
// version of it, or a head, holds one.
func (s *session) keeps(path string) bool {
	if v, ok := s.graph.Version(s.state.Local[path]); ok && v.Content != "" {
		return true
	}
	for _, h := range s.graph.Heads(path) {
		if v, _ := s.graph.Version(h); v.Content != "" {
			return true
		}
	}
	return false
}

// status is what the session's state says.
func (s *session) status() Status {
	m := s.m
	st := Status{
		Machine:     m.Identity.Machine,
		Fingerprint: m.Identity.Public().Fingerprint(),
		Epoch:       s.state.Epoch,
		Waiting:     len(s.graph.Waiting()),
		Group:       groupCode(s.key),
	}
	for _, id := range slices.Sorted(maps.Keys(s.state.Members)) {
		fp, _ := s.state.Members[id].fingerprint()
		_, left := s.state.Left[id]
		st.Members = append(st.Members, MemberStatus{Machine: id, Fingerprint: fp, Read: s.state.Logs[id].Seq, Self: id == m.Identity.Machine, Left: left, TakenAway: s.takenAway(id)})
	}
	for _, path := range s.graph.Paths() {
		st.Versions += len(s.graph.byPath[path])
		if len(s.graph.Heads(path)) > 1 {
			st.Unmerged = append(st.Unmerged, path)
		}
	}
	for _, id := range s.state.Local {
		if v, ok := s.graph.Version(id); ok && v.Content != "" {
			st.Files++
		}
	}
	return st
}

// errNoRemote reports a use of the remote where none is to be used.
var errNoRemote = errors.New("reconcile: this reads only the machine's own state, never the remote")

// noRemote is a remote that refuses every use.
type noRemote struct{}

func (noRemote) Get(context.Context, string, int64) ([]byte, error)  { return nil, errNoRemote }
func (noRemote) Put(context.Context, string, []byte) error           { return errNoRemote }
func (noRemote) List(context.Context, string) ([]string, error)      { return nil, errNoRemote }
func (noRemote) Dirs(context.Context, string, int) ([]string, error) { return nil, errNoRemote }
