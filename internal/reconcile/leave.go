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
	// Group is the digest of the group's epoch key, for the workspace
	// (group.go); memory's names none.
	Group string `json:"group,omitempty"`
}

// ErrLeft reports a remote this machine synchronizes no more through: it
// left it, a member left it taking machines away, or every other member
// left it.
var ErrLeft = errors.New("reconcile: this remote was left")

// ErrBadLeave reports a leave asked for wrongly: nothing was done.
var ErrBadLeave = errors.New("reconcile: no such leave")

// maxNote is the longest note a leave record carries.
const maxNote = 200

// Leave says, in this machine's log, that it leaves the remote for another,
// taking the members in removed away with it. A member that reads it stops
// synchronizing through the remote, when it took machines away or when it
// was the last other member, and is to move too. Leaving again changes
// nothing: it returns the machines the first leave took away. A machine
// taken away has nothing more to say there, as nobody reads its log.
func Leave(ctx context.Context, m Machine, removed []string, note string) ([]string, error) {
	me := m.Identity.Machine
	if len(note) > maxNote || strings.ContainsAny(note, "\r\n") {
		return nil, fmt.Errorf("%w: a note is one line of at most %d bytes", ErrBadLeave, maxNote)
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
	if by := s.takenBy(me); len(by) > 0 {
		return nil, fmt.Errorf("%w: machine %s took this machine away, and nobody reads what it writes there now; leave it with --offline", ErrLeft, strings.Join(by, ", "))
	}
	seen := map[string]bool{}
	for _, machine := range removed {
		_, member := s.state.Members[machine]
		switch {
		case machine == me:
			return nil, fmt.Errorf("%w: a machine does not take itself away; it leaves", ErrBadLeave)
		case seen[machine]:
			return nil, fmt.Errorf("%w: machine %s is named twice", ErrBadLeave, machine)
		case !member:
			return nil, fmt.Errorf("%w: machine %s is not a member of this remote", ErrBadLeave, machine)
		}
		seen[machine] = true
	}
	taken := slices.Sorted(maps.Keys(seen))
	body, err := json.Marshal(leaveBody{Removed: taken, Note: note, Group: s.ownGroup()})
	if err != nil {
		return nil, fmt.Errorf("reconcile: %w", err)
	}
	if err := s.append(ctx, ledger.Leave, body); err != nil {
		return nil, err
	}
	s.state.Left[me] = departure{Seq: s.state.Logs[me].Seq, Removed: taken, Note: note}
	return taken, s.save()
}

// depart takes in a leave record, which must take away only valid machines
// other than its writer. A machine's first leave stands.
func (s *session) depart(r ledger.Record) error {
	var b leaveBody
	if err := json.Unmarshal(r.Body, &b); err != nil {
		return fmt.Errorf("%w: leave record %d of %s does not read", ErrTampered, r.Seq, r.Machine)
	}
	for _, machine := range b.Removed {
		if !machineName.MatchString(machine) || machine == r.Machine {
			return fmt.Errorf("%w: leave record %d of %s takes away no valid machine", ErrTampered, r.Seq, r.Machine)
		}
	}
	if _, ok := s.state.Left[r.Machine]; !ok {
		s.state.Left[r.Machine] = departure{Seq: r.Seq, Removed: slices.Sorted(slices.Values(b.Removed)), Note: b.Note}
	}
	return nil
}

// takenAway tells whether a member that left took machine away with it.
func (s *session) takenAway(machine string) bool { return len(s.takenBy(machine)) > 0 }

// takenBy returns the members whose leave took machine away.
func (s *session) takenBy(machine string) []string {
	var by []string
	for _, writer := range slices.Sorted(maps.Keys(s.state.Left)) {
		if slices.Contains(s.state.Left[writer].Removed, machine) {
			by = append(by, writer)
		}
	}
	return by
}

// abandoned says why this machine is to synchronize no more through the
// remote, or nil: it left it; a member left it taking machines away, which
// may still write here; or every other member left it, so nobody reads what
// this one publishes. It never repeats a leave's note: a machine taken away
// may have written it.
func (s *session) abandoned() error {
	me := s.m.Identity.Machine
	if _, ok := s.state.Left[me]; ok {
		return fmt.Errorf("%w: this machine left it; run %s again to finish leaving, then %s a new remote or %s one", ErrLeft, verb(s.m.Class, "leave"), verb(s.m.Class, "init"), verb(s.m.Class, "request"))
	}
	if by := s.takenBy(me); len(by) > 0 {
		return fmt.Errorf("%w: machine %s left it and took this machine away", ErrLeft, strings.Join(by, ", "))
	}
	var taking []string
	for _, writer := range slices.Sorted(maps.Keys(s.state.Left)) {
		if d := s.state.Left[writer]; len(d.Removed) > 0 {
			taking = append(taking, fmt.Sprintf("machine %s left it taking away %s", writer, strings.Join(d.Removed, ", ")))
		}
	}
	if len(taking) > 0 {
		return fmt.Errorf("%w: %s; a machine taken away may still write here, so this machine synchronizes no more through it: move it too (ruki-station %s, then %s the remote the machines you trust use now)", ErrLeft, strings.Join(taking, "; "), verb(s.m.Class, "leave"), verb(s.m.Class, "request"))
	}
	if s.othersLeft() {
		return fmt.Errorf("%w: every other machine left it, so nobody reads what this one publishes: move it too (ruki-station %s, then %s the remote they use now)", ErrLeft, verb(s.m.Class, "leave"), verb(s.m.Class, "request"))
	}
	return nil
}

// othersLeft tells whether this machine is done with the remote only because
// every other member left it, taking nobody away. What they published before
// leaving is still theirs to have here: a cycle writes it, where this machine
// changed nothing, and publishes nothing.
//
// Found in the move of the first two machines to R2: the machine that stayed
// stopped before writing anything, so the edit the other published a minute
// before it left never reached its disk. On the new remote, whose history
// starts after that edit, the file it held had no ancestor, and the merge
// marked the whole file as a conflict.
func (s *session) othersLeft() bool {
	me := s.m.Identity.Machine
	if _, ok := s.state.Left[me]; ok {
		return false
	}
	for _, d := range s.state.Left {
		if len(d.Removed) > 0 {
			return false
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
	return others > 0 && gone == others
}

// verb names a command of class c's group as a person types it after
// ruki-station: memory's as they always were, the workspace's after
// "workspace". Found by the independent review of step 8b: a workspace
// machine was told to run memory's leave, which left memory's group.
func verb(c ledger.Class, v string) string {
	if c == ledger.Workspace {
		return "workspace " + v
	}
	return v
}

// departures returns a note for each member that left taking nobody away,
// while the others still synchronize here.
func (s *session) departures() []string {
	var out []string
	for _, machine := range slices.Sorted(maps.Keys(s.state.Left)) {
		if d := s.state.Left[machine]; len(d.Removed) == 0 && machine != s.m.Identity.Machine {
			out = append(out, "machine "+machine+" left this remote for another"+d.noted()+"; move this machine too when it suits you: ruki-station "+verb(s.m.Class, "leave")+", then "+verb(s.m.Class, "request")+" that remote")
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
