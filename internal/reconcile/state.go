package reconcile

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/ledger"
)

// stateFormat is the version of the local state file. A state that records
// members that left is written in format 2, which a version of this program
// that knows nothing of leaving refuses by its format; any other is written
// in format 1, as it always was. A reader refuses any other format.
const (
	stateFormat     = 1
	stateFormatLeft = 2
)

// state is what one machine keeps about one remote, in its state folder. It
// is written whole, with a temporary file and a rename, only once a cycle
// has published everything it means to, so a cycle stopped at any point
// leaves the state of the last one that finished.
type state struct {
	Format  int    `json:"format"`
	Machine string `json:"machine"`
	Epoch   uint64 `json:"epoch"`
	// Wrap is the epoch key wrapped for this machine, as its enrollment
	// carried it. It is opened with the identity each run, never stored open.
	Wrap []byte `json:"wrap"`
	// Members are the machines whose logs this one trusts.
	Members map[string]memberKeys `json:"members"`
	// Logs is how far each member's log has been read.
	Logs map[string]position `json:"logs"`
	// Versions are every version learned of, waiting ones included.
	Versions []Version `json:"versions"`
	// Local is, for each path, the version this machine's disk holds.
	Local map[string]string `json:"local"`
	// Left are the members that left the remote for another, as their leave
	// records say.
	Left map[string]departure `json:"left,omitempty"`
	// Class is the class of files the remote is for, unset for memory, so
	// that memory's state is as it was. Found by the review of the class
	// binding: a machine given another class than its state's wrote a
	// record of that class into its group's log, where it stays, and every
	// other member stopped at it for good. A state of another class is
	// refused on loading. A workspace machine keeps its state in a store
	// (store.go), not in state.json, and an older version finds none.
	Class ledger.Class `json:"class,omitempty"`
	// Cycle counts the workspace's cycles, from 1, which the root's marker
	// carries (step 9). Unset for memory.
	Cycle uint64 `json:"cycle,omitempty"`
	// Settling is set on a workspace machine from its join until a cycle
	// first takes its root's files in: until then, a file at a path this
	// machine never had, whose content a version of that path held, is that
	// version, a stale one (design, step 10, revision item 5); after, a
	// person made it, and it is published (step 7).
	Settling bool `json:"settling,omitempty"`
	// Approved is the code of the last preview a person approved here, ""
	// for none: a workspace machine never approved runs no cycle; and
	// ApprovedAt when, in Unix nanoseconds (design, step 12, decision 5).
	Approved   string `json:"approved,omitempty"`
	ApprovedAt int64  `json:"approvedAt,omitempty"`
	// Looks counts the cycles that looked at the root's files here (local):
	// the wait for files rewritten often counts its streaks by it, so a
	// cycle cut before it looked breaks none (design, step 11b).
	Looks uint64 `json:"looks,omitempty"`
	// Markers says, of each content of a merge of a markers type this
	// machine holds, whether it holds conflict markers (design, step 10,
	// revision item 10): learned once, as a content never changes.
	Markers map[string]bool `json:"markers,omitempty"`
	// CopiesSaid are the paths whose merges the last cycle held back past
	// the cap per cycle on conflict copies; CopiesLet, those a person let
	// through, until their merges are published (design, step 10, revision
	// item 6).
	CopiesSaid []string `json:"copiesSaid,omitempty"`
	CopiesLet  []string `json:"copiesLet,omitempty"`
	// SendUsed is what the change under way admitted past the sender's
	// caps' count; SendDay, what each cycle admitted in the last day
	// (design, step 11, R2, R3). What was admitted and what waits are the
	// store's, by identity (store.going, store.said).
	SendUsed sendUsed  `json:"sendUsed,omitzero"`
	SendDay  []sendDay `json:"sendDay,omitempty"`
	// Vanished are the workspace's folders a cycle said had gone here
	// whole, "" for the root when every file was to go, each with how many
	// files: their deletions wait until let go, and only what was said is
	// let go (design, step 9, revision item 7). Unset for memory.
	Vanished map[string]int `json:"vanished,omitempty"`
	// Released are the folders of Vanished a person let go, until their
	// deletions are all published: a cycle stopped midway goes on with
	// them (found by the independent review of step 9b2).
	Released map[string]int `json:"released,omitempty"`
	// Capped are the other machines' cycles, "machine/cycle", a cycle said
	// had their removals or overwrites held back here past the caps, with
	// how many of each it said; Through, those a person let through, as
	// many as were said, while they would be held back (design, step 9,
	// revision item 9).
	Capped  map[string]capSaid `json:"capped,omitempty"`
	Through map[string]capSaid `json:"through,omitempty"`
	// Change is the number this machine's workspace change records carry,
	// a receiver's caps count by; Publishing is set while a change is not
	// all published. A cycle stopped or cut midway leaves it set, and the
	// next goes on under the same number: found by the independent review
	// of step 9b3, a change split across cycles went under the caps.
	Change     uint64 `json:"change,omitempty"`
	Publishing bool   `json:"publishing,omitempty"`
}

// capSaid is how many removals and overwrites of one sender cycle a cycle
// said were held back here past the caps, or a person let through.
type capSaid struct {
	Removed     int `json:"removed,omitempty"`
	Overwritten int `json:"overwritten,omitempty"`
}

// departure is what a member's leave record says: where in its log, the
// members it took away with it, and a note for people.
type departure struct {
	Seq     uint64   `json:"seq"`
	Removed []string `json:"removed,omitempty"`
	Note    string   `json:"note,omitempty"`
}

// memberKeys are a member's public keys.
type memberKeys struct {
	Machine   string `json:"machine"`
	Recipient string `json:"recipient"`
	Signing   []byte `json:"signing"`
}

// position is how far a log has been read: the last record read and its
// digest, which the next record must name and which must still be there.
type position struct {
	Seq    uint64 `json:"seq"`
	Digest string `json:"digest"`
	// Size and Tag are what the remote told of the record last read, as it
	// gave its bytes: the workspace's next reading asks what is there now,
	// and reads it again only when that differs. Unset for memory, whose
	// state is as it was.
	Size int64  `json:"size,omitempty"`
	Tag  string `json:"tag,omitempty"`
}

func (p position) digest() [32]byte {
	var d [32]byte
	b, err := hex.DecodeString(p.Digest)
	if err == nil && len(b) == len(d) {
		copy(d[:], b)
	}
	return d
}

func newPosition(seq uint64, digest [32]byte) position {
	return position{Seq: seq, Digest: hex.EncodeToString(digest[:])}
}

const (
	stateFile   = "state.json"
	lockFile    = "lock"
	machineForm = `^[0-9a-f]{32}$`
)

var machineName = regexp.MustCompile(machineForm)

// errNoState reports a state folder no machine has set up for a remote.
var errNoState = ErrNoState

// ErrNoState reports a machine that has no state for its remote: it has
// not made it nor joined it.
var ErrNoState = errors.New("reconcile: this machine has not joined the remote: run init or join first")

func loadState(dir, machine string) (*state, error) {
	data, err := atomicfile.ReadFile(filepath.Join(dir, stateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoState
	}
	if err != nil {
		return nil, fmt.Errorf("reconcile: %w", err)
	}
	var s state
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("reconcile: the state in %s does not read: %w", dir, err)
	}
	switch {
	case s.Format != stateFormat && s.Format != stateFormatLeft:
		return nil, fmt.Errorf("reconcile: the state in %s is in format %d, and this program knows %d and %d", dir, s.Format, stateFormat, stateFormatLeft)
	case s.Machine != machine:
		return nil, fmt.Errorf("reconcile: the state in %s belongs to machine %s, not to this machine's identity %s", dir, s.Machine, machine)
	}
	if s.Members == nil {
		s.Members = map[string]memberKeys{}
	}
	if s.Logs == nil {
		s.Logs = map[string]position{}
	}
	if s.Local == nil {
		s.Local = map[string]string{}
	}
	if s.Left == nil {
		s.Left = map[string]departure{}
	}
	return &s, nil
}

// save writes the state, unless the file already holds exactly it: a cycle
// that changed nothing, as most do once run every few minutes, writes
// nothing. The state is written the same way every time, its maps by key
// and its versions by id, so the same state is the same bytes.
func (s *state) save(dir string) error {
	s.Format = stateFormat
	if len(s.Left) > 0 {
		s.Format = stateFormatLeft
	}
	data, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	data = append(data, '\n')
	path := filepath.Join(dir, stateFile)
	if have, err := atomicfile.ReadFile(path); err == nil && bytes.Equal(have, data) {
		return nil
	}
	if err := atomicfile.Replace(path, data); err != nil {
		return fmt.Errorf("reconcile: saving the state: %w", err)
	}
	return nil
}

// stateExists tells whether dir holds a machine's state, of either class.
func stateExists(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, stateFile))
	return err == nil || storeExists(dir)
}
