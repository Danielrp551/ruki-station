package reconcile

import "github.com/Danielrp551/ruki-station/internal/identity"

// What the config group's adoption asks of the engine (design 28,
// "Publishing adoption"; found by the independent review of step 14c4:
// adoption judged the root's files alone, and a machine that had read
// nothing yet declared over what the group had published).

// Published lists the paths the versions this machine has read keep as
// files: those with a head that is no deletion. Read from the state without
// the lock, as status is.
func Published(id *identity.Identity, state string) ([]string, error) {
	s, err := readSession(id, state)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range s.graph.Paths() {
		for _, h := range s.graph.Heads(p) {
			if v, ok := s.graph.Version(h); ok && v.Content != "" {
				out = append(out, p)
				break
			}
		}
	}
	return out, nil
}

// Unapprove takes back this machine's approval, telling whether there was
// one: no cycle runs here, the scheduled task's neither, before a new
// preview is approved. An adoption calls it, so that what it wrote is seen
// in a preview before it goes (design 28, R4).
func Unapprove(m Machine) (bool, error) {
	s, err := open(m)
	if err != nil {
		return false, err
	}
	defer s.close()
	if s.state.Approved == "" {
		return false, nil
	}
	if err := s.store.keepApproved(nil); err != nil {
		return false, err
	}
	s.state.Approved, s.state.ApprovedAt = "", 0
	return true, s.save()
}
