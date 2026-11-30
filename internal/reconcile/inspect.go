package reconcile

import (
	"maps"
	"slices"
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
}

// Inspect returns what m knows of its remote. It reads only this machine's
// state, holding its lock for the moment it takes.
func Inspect(m Machine) (Status, error) {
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
		st.Members = append(st.Members, MemberStatus{Machine: id, Fingerprint: fp, Read: s.state.Logs[id].Seq, Self: id == m.Identity.Machine})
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
