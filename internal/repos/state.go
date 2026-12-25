package repos

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// stateFormat is the format of this machine's state of its repositories.
const stateFormat = 1

// maxState bounds what is read of it.
const maxState = 16 << 20

// State is what this machine keeps of its repositories, in its own folder:
// it never travels.
type State struct {
	Format int `json:"format"`
	// Machine is this machine's id, and Members the config group's machines,
	// as the last command that held the state knew them: the notices read
	// the records of those alone.
	Machine string   `json:"machine,omitempty"`
	Members []string `json:"members,omitempty"`
	// Owners are those whose repositories may be cloned here, by their name
	// in lower case, each with the account that reads them (D16-1, D16-2);
	// Declined, those the owner said never to (with no account).
	Owners   map[string]Owner `json:"owners,omitempty"`
	Declined map[string]Owner `json:"declined,omitempty"`
	// Known are the repositories found here by the last scan, and those
	// this program cloned since: one of them not found by a scan that
	// reached every folder is gone (84, B1).
	Known []Repo `json:"known,omitempty"`
	// Gone are the repositories this machine had and has no more.
	Gone []Gone `json:"gone,omitempty"`
	// Scanned is when the last whole scan ended, Complete whether the last
	// scan was whole; Recorded, when the record was last written into the config
	// group's root, and Due that one is to be written there.
	Scanned  int64 `json:"scanned,omitempty"`
	Complete bool  `json:"complete,omitempty"`
	// Cut is when the last scan was cut at its time, 0 when it was whole.
	Cut      int64 `json:"cut,omitempty"`
	Recorded int64 `json:"recorded,omitempty"`
	Due      bool  `json:"due,omitempty"`
	// Problems are what the last scan could not read.
	Problems []string `json:"problems,omitempty"`
	// Staging are the folders a clone is being made in, named before they
	// are made: only such a folder, holding its mark, is ever taken away.
	Staging []Staging `json:"staging,omitempty"`
	// Tries are the clones that could not be made, by the fold of their path
	// (workspace.Fold), as every other path here is told apart.
	Tries map[string]Try `json:"tries,omitempty"`
	// Came are the clones the scheduled turn made, for the notices to say.
	Came []Came `json:"came,omitempty"`
	// Turn is what the last look at the other machines' records found.
	Turn *Summary `json:"turn,omitempty"`
}

// Owner is an owner whose repositories may be cloned here.
type Owner struct {
	// Name is as the owner gave it, Account the account that reads them.
	Name    string `json:"name"`
	Account string `json:"account"`
	At      int64  `json:"at"`
}

// Staging is a folder a clone is made in, beside its place.
type Staging struct {
	Path  string `json:"path"`
	Token string `json:"token"`
	URL   string `json:"url"`
	At    int64  `json:"at"`
}

// Try is a clone that could not be made.
type Try struct {
	Kind  Failure `json:"kind"`
	Why   string  `json:"why,omitempty"`
	At    int64   `json:"at"`
	Count int     `json:"count"`
	// Owner is the repository's owner, for what is said.
	Owner string `json:"owner,omitempty"`
	// Short is, for the disk's floor, how many bytes more it wanted free.
	Short uint64 `json:"short,omitempty"`
}

// Came is a clone made by the scheduled turn.
type Came struct {
	Path string `json:"path"`
	At   int64  `json:"at"`
}

// stateFile and lockFile are in this machine's folder of repositories.
const (
	stateFile = "state.json"
	lockFile  = "lock"
	saidFile  = "said.json"
	hooksDir  = "no-hooks"
)

// LoadState reads this machine's state in dir; none is an empty one.
func LoadState(dir string) (State, error) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(dir, stateFile), maxState)
	if errors.Is(err, fs.ErrNotExist) {
		return State{Format: stateFormat}, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("repos: %w", err)
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return State{}, fmt.Errorf("repos: %s does not read: %w", filepath.Join(dir, stateFile), err)
	}
	if s.Format != stateFormat {
		return State{}, fmt.Errorf("repos: %s is of a format this program does not read", filepath.Join(dir, stateFile))
	}
	return s, nil
}

// Save writes the state in dir, whole or not at all.
func (s State) Save(dir string) error {
	s.Format = stateFormat
	data, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return fmt.Errorf("repos: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("repos: %w", err)
	}
	if err := atomicfile.Replace(filepath.Join(dir, stateFile), append(data, '\n')); err != nil {
		return fmt.Errorf("repos: %w", err)
	}
	return nil
}

// Lock takes this machine's lock of its repositories, which the scheduled
// turn and the owner's repos clone hold: ErrBusy while another has it.
func Lock(dir string) (release func(), err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("repos: %w", err)
	}
	l, err := lockfile.Acquire(filepath.Join(dir, lockFile))
	if errors.Is(err, lockfile.ErrHeld) {
		return nil, ErrBusy
	}
	if err != nil {
		return nil, fmt.Errorf("repos: %w", err)
	}
	return func() { _ = l.Release() }, nil
}

// ErrBusy reports the repositories at work in another command.
var ErrBusy = errors.New("repos: another command is at work on the repositories here: try again when it ends")

// Approved returns the owner of key, if its repositories may be cloned here.
func (s State) Approved(owner string) (Owner, bool) {
	o, ok := s.Owners[strings.ToLower(owner)]
	return o, ok && IsLogin(o.Account)
}

// Approve lets the repositories of owner be cloned here, read by account:
// a never said before is taken back.
func (s *State) Approve(owner, account string, at int64) {
	if s.Owners == nil {
		s.Owners = map[string]Owner{}
	}
	s.Owners[strings.ToLower(owner)] = Owner{Name: owner, Account: account, At: at}
	delete(s.Declined, strings.ToLower(owner))
}

// ApprovedNames are the owners whose repositories may be cloned here, as
// they were given.
func (s State) ApprovedNames() []string {
	var out []string
	for _, o := range s.Owners {
		out = append(out, o.Name)
	}
	slices.Sort(out)
	return out
}

// Decline says never to the repositories of owner here, until a yes.
func (s *State) Decline(owner string, at int64) {
	if s.Declined == nil {
		s.Declined = map[string]Owner{}
	}
	s.Declined[strings.ToLower(owner)] = Owner{Name: owner, At: at}
	delete(s.Owners, strings.ToLower(owner))
}

// Declines tells whether the owner said never to owner's repositories here.
func (s State) Declines(owner string) bool {
	_, ok := s.Declined[strings.ToLower(owner)]
	return ok
}

// Withdraw takes the yes of owner back: nothing of it is cloned here any
// more, and nothing cloned is touched.
func (s *State) Withdraw(owner string) bool {
	if _, ok := s.Owners[strings.ToLower(owner)]; !ok {
		return false
	}
	delete(s.Owners, strings.ToLower(owner))
	return true
}

// goneHere tells whether this machine had a repository at p and has it no
// more.
func (s State) goneHere(p string) bool {
	return slices.ContainsFunc(s.Gone, func(g Gone) bool { return workspace.Fold(g.Path) == workspace.Fold(p) })
}

// goneAbove returns the repository gone here that p is below, "" for none:
// below what the owner removed, nothing is made again (found by the
// independent review of 16a, R1: a new inner one was cloned, and the removed
// folder made again).
func (s State) goneAbove(p string) string {
	key := workspace.Fold(p)
	for _, g := range s.Gone {
		if strings.HasPrefix(key, workspace.Fold(g.Path)+"/") {
			return g.Path
		}
	}
	return ""
}

// known returns what this machine knows of its repository at p.
func (s State) known(p string) (Repo, bool) {
	i := slices.IndexFunc(s.Known, func(r Repo) bool { return workspace.Fold(r.Path) == workspace.Fold(p) })
	if i < 0 {
		return Repo{}, false
	}
	return s.Known[i], true
}

// cloned remembers a clone this program made here.
func (s *State) cloned(r Repo) {
	r.By = ByRuki
	r.Commits, r.Stashes, r.Changed = 0, 0, false
	s.Known = slices.DeleteFunc(s.Known, func(k Repo) bool { return workspace.Fold(k.Path) == workspace.Fold(r.Path) })
	s.Known = append(s.Known, r)
	slices.SortFunc(s.Known, func(a, b Repo) int { return strings.Compare(a.Path, b.Path) })
	s.Gone = slices.DeleteFunc(s.Gone, func(g Gone) bool { return workspace.Fold(g.Path) == workspace.Fold(r.Path) })
	delete(s.Tries, workspace.Fold(r.Path))
	s.Due = true
}

// trimGone keeps the latest maxGone of what is gone here, sorted by path: a
// record holds no more (found by the independent review of 16a, R3: 5,001
// froze it), and what the bound drops is the oldest, whatever brought it.
func (s *State) trimGone() {
	if len(s.Gone) > maxGone {
		slices.SortStableFunc(s.Gone, func(a, b Gone) int { return cmp.Or(cmp.Compare(b.At, a.At), strings.Compare(a.Path, b.Path)) })
		s.Gone = s.Gone[:maxGone]
	}
	slices.SortFunc(s.Gone, func(a, b Gone) int { return strings.Compare(a.Path, b.Path) })
}

// Record is this machine's record, as its state has it: an entry the
// record's own check would refuse is left out, so that one entry never keeps
// the record from being written (found by the independent review of 16a,
// B-F4).
func (s State) Record(machine string, at int64) Record {
	r := Record{Machine: machine, At: at}
	seen := map[string]bool{}
	for _, k := range s.Known {
		if len(r.Repos) == maxRepos {
			break
		}
		if key := workspace.Fold(k.Path); !seen[key] && (Record{Machine: machine, At: at, Repos: []Repo{k}}).check() == nil {
			seen[key] = true
			r.Repos = append(r.Repos, k)
		}
	}
	gone := map[string]bool{}
	latest := slices.Clone(s.Gone)
	slices.SortStableFunc(latest, func(a, b Gone) int { return cmp.Compare(b.At, a.At) })
	for _, g := range latest {
		if len(r.Gone) == maxGone {
			break
		}
		if key := workspace.Fold(g.Path); !gone[key] && (Record{Machine: machine, At: at, Gone: []Gone{g}}).check() == nil {
			gone[key] = true
			r.Gone = append(r.Gone, g)
		}
	}
	return r
}

// Presence is what is at a known repository's path that a whole scan did
// not find.
type Presence int

const (
	// Absent is nothing that was a repository: it is gone.
	Absent Presence = iota
	// GitThere is a .git still there, which the scan could not read (an
	// index of zeros a power cut left, an orphan branch with no commit yet):
	// kept as it was known, never taken for gone.
	GitThere
	// LeftOut is a path the rules now leave out (an ignore line, a virtual
	// environment's marker in a folder above): dropped, and not gone.
	LeftOut
)

// Took takes a scan into the state: what it found is known, made by the
// owner unless this program cloned it; what was known and was not found is
// gone when the scan was whole and reached it (84, S2), and still says it is
// Absent (found by the independent review of 16a, B-F2); kept as it was
// known otherwise. Only a whole scan counts as the scan of its six hours
// (B-F3): a cut one is tried again an hour later, from the start.
func (s *State) Took(found Scanned, at int64, still func(path string) Presence) {
	byPath := map[string]Repo{}
	for _, r := range s.Known {
		byPath[workspace.Fold(r.Path)] = r
	}
	next := make([]Repo, 0, len(found.Repos))
	seen := map[string]bool{}
	for _, r := range found.Repos {
		key := workspace.Fold(r.Path)
		seen[key] = true
		if was, ok := byPath[key]; ok && was.By == ByRuki && was.URL == r.URL {
			r.By = ByRuki
		}
		next = append(next, r)
	}
	below := func(p string) bool {
		return slices.ContainsFunc(found.Unreached, func(u string) bool {
			u = workspace.Fold(u)
			return p == u || strings.HasPrefix(p, u+"/")
		})
	}
	problems := slices.Clone(found.Problems)
	for _, key := range sortedKeys(byPath) {
		was := byPath[key]
		if seen[key] {
			continue
		}
		if !found.Complete || below(key) {
			next = append(next, was)
			continue
		}
		presence := Absent
		if still != nil {
			presence = still(was.Path)
		}
		switch presence {
		case GitThere:
			next = append(next, was)
			problems = append(problems, was.Path+": its .git is there and the scan could not take it: kept as it was known")
			continue
		case LeftOut:
			continue
		}
		s.Gone = slices.DeleteFunc(s.Gone, func(g Gone) bool { return workspace.Fold(g.Path) == key })
		s.Gone = append(s.Gone, Gone{Path: was.Path, URL: was.URL, At: at})
	}
	// One found again where it had gone is no longer gone: nothing else
	// takes a tombstone away (B-F1), but the bound.
	s.Gone = slices.DeleteFunc(s.Gone, func(g Gone) bool { return seen[workspace.Fold(g.Path)] })
	s.trimGone()
	slices.SortFunc(next, func(a, b Repo) int { return strings.Compare(a.Path, b.Path) })
	if len(next) > maxRepos {
		next = next[:maxRepos]
	}
	s.Known, s.Complete, s.Problems = next, found.Complete, problems
	if found.Complete {
		s.Scanned, s.Cut = at, 0
	} else {
		s.Cut = at
	}
}
