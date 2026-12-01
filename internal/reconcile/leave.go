package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/ledger"
)

// A machine is taken away from a group by the machines that stay leaving
// its remote for a new one, which it is never let into: its access key
// deleted first, it can neither reach the new remote nor read what is
// written there, since the new remote has a key of its own. The same moves
// a group to another remote. Making keys again within one remote was
// designed and set aside: two independent reviews found that, with no
// order between the machines' logs, it could leave members apart.

// leaveBody is the body of a leave record.
type leaveBody struct {
	Removed []string `json:"removed,omitempty"`
	Note    string   `json:"note,omitempty"`
}

// ErrLeft reports a remote this machine synchronizes no more through: it
// left it, a member left it taking machines away, or every other member
// left it.
var ErrLeft = errors.New("reconcile: this remote was left")

// maxNote is the longest note a leave record carries.
const maxNote = 200

// Leave says, in this machine's log, that it leaves the remote for another,
// taking the members in removed away with it. A member that reads it stops
// synchronizing through the remote, when it took machines away or when it
// was the last other member, and is to move too. Leaving again changes
// nothing: it returns the machines the first leave took away.
func Leave(ctx context.Context, m Machine, removed []string, note string) ([]string, error) {
	me := m.Identity.Machine
	if len(note) > maxNote || strings.ContainsAny(note, "\r\n") {
		return nil, fmt.Errorf("reconcile: a note is one line of at most %d bytes", maxNote)
	}
	s, err := open(m)
	if err != nil {
		return nil, err
	}
	defer s.close()
	if err := s.readLogs(ctx); err != nil {
		return nil, err
	}
	if d, ok := s.state.Left[me]; ok {
		return d.Removed, s.save()
	}
	seen := map[string]bool{}
	for _, machine := range removed {
		_, member := s.state.Members[machine]
		switch {
		case machine == me:
			return nil, errors.New("reconcile: a machine does not take itself away; it leaves")
		case seen[machine]:
			return nil, fmt.Errorf("reconcile: machine %s is named twice", machine)
		case !member:
			return nil, fmt.Errorf("reconcile: machine %s is not a member of this remote", machine)
		}
		seen[machine] = true
	}
	taken := slices.Sorted(maps.Keys(seen))
	body, err := json.Marshal(leaveBody{Removed: taken, Note: note})
	if err != nil {
		return nil, fmt.Errorf("reconcile: %w", err)
	}
	if err := s.append(ctx, ledger.Leave, body); err != nil {
		return nil, err
	}
	s.state.Left[me] = departure{Seq: s.state.Logs[me].Seq, Removed: taken, Note: note}
	return taken, s.save()
}

// takenAway tells whether a member that left took machine away with it.
func (s *session) takenAway(machine string) bool {
	for _, d := range s.state.Left {
		if slices.Contains(d.Removed, machine) {
			return true
		}
	}
	return false
}

// abandoned says why this machine is to synchronize no more through the
// remote, or nil: it left it; a member left it taking machines away, which
// may still write here; or every other member left it, so nobody reads what
// this one publishes.
func (s *session) abandoned() error {
	me := s.m.Identity.Machine
	if _, ok := s.state.Left[me]; ok {
		return fmt.Errorf("%w: this machine left it; run leave again to finish leaving, then init or join the new remote", ErrLeft)
	}
	for _, machine := range slices.Sorted(maps.Keys(s.state.Left)) {
		d := s.state.Left[machine]
		switch {
		case slices.Contains(d.Removed, me):
			return fmt.Errorf("%w: machine %s left it%s and took this machine away", ErrLeft, machine, d.noted())
		case len(d.Removed) > 0:
			return fmt.Errorf("%w: machine %s left it%s, taking away %s, which may still write here; this machine synchronizes no more through it: move it too (ruki-station leave, then join the remote %s uses now)", ErrLeft, machine, d.noted(), strings.Join(d.Removed, ", "), machine)
		}
	}
	others, gone := 0, 0
	for machine := range s.state.Members {
		if machine == me {
			continue
		}
		others++
		if _, ok := s.state.Left[machine]; ok {
			gone++
		}
	}
	if others > 0 && gone == others {
		return fmt.Errorf("%w: every other machine left it, so nobody reads what this one publishes: move it too (ruki-station leave, then join the remote they use now)", ErrLeft)
	}
	return nil
}

// departures returns a note for each member that left without taking any
// machine away, while others still synchronize here.
func (s *session) departures() []string {
	var out []string
	for _, machine := range slices.Sorted(maps.Keys(s.state.Left)) {
		if d := s.state.Left[machine]; len(d.Removed) == 0 && machine != s.m.Identity.Machine {
			out = append(out, "machine "+machine+" left this remote for another"+d.noted()+"; move this machine too when it suits you: ruki-station leave, then join that remote")
		}
	}
	return out
}

// noted is the departure's note, as a clause.
func (d departure) noted() string {
	if d.Note == "" {
		return ""
	}
	return fmt.Sprintf(" (%q)", d.Note)
}
