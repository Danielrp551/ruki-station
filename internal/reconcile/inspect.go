package reconcile

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/ledger"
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
func Inspect(id *identity.Identity, state string) (Status, error) {
	m := Machine{Remote: noRemote{}, Identity: id, State: state}
	if storeExists(state) {
		m.Class = ledger.Workspace
	} else if st, err := loadState(state, id.Machine); err == nil {
		m.Class = st.Class
	}
	s, err := open(m)
	if err != nil {
		return Status{}, err
	}
	defer s.close()
	st := Status{
		Machine:     m.Identity.Machine,
		Fingerprint: m.Identity.Public().Fingerprint(),
		Epoch:       s.state.Epoch,
		Waiting:     len(s.graph.Waiting()),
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
	return st, nil
}

// errNoRemote reports a use of the remote where none is to be used.
var errNoRemote = errors.New("reconcile: this reads only the machine's own state, never the remote")

// noRemote is a remote that refuses every use.
type noRemote struct{}

func (noRemote) Get(context.Context, string, int64) ([]byte, error)  { return nil, errNoRemote }
func (noRemote) Put(context.Context, string, []byte) error           { return errNoRemote }
func (noRemote) List(context.Context, string) ([]string, error)      { return nil, errNoRemote }
func (noRemote) Dirs(context.Context, string, int) ([]string, error) { return nil, errNoRemote }
