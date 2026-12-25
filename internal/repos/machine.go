package repos

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Machine is this machine as its repositories are to it: where they are,
// where every machine's record is, and how git is reached.
type Machine struct {
	// ID is this machine's id in the config group.
	ID string
	// Root is the workspace root, and Rules its ignore file's.
	Root  string
	Rules workspace.Rules
	// Dir is this program's folder of the repositories: the state, the
	// lock, an empty folder of hooks.
	Dir string
	// ConfigRoot is the config group's root, where each machine's record is
	// (RecordFile), and Others the group's other machines.
	ConfigRoot string
	Others     []string
	// Git runs git; its hooks are this program's empty folder.
	Git Git
	// Floor is what must stay free on the root's disk, and Free says what
	// is (diskspace.Free).
	Floor uint64
	Free  func(path string) (uint64, error)
	// Write puts this machine's record in the config group's root, under
	// that group's lock: ErrBusy while one of its cycles has it.
	Write func(data []byte) error
	// Now is the clock ("" is time.Now).
	Now func() time.Time
	// base is a test's server, in GitHub's place.
	base string
}

func (m Machine) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// git is m's git, with no hook that can run.
func (m Machine) git() Git {
	g := m.Git
	g.Hooks = filepath.Join(m.Dir, hooksDir)
	return g
}

// noHooks makes the empty folder given as core.hooksPath, and empties it of
// what may have been put there. A link or a junction in its place is taken
// away, never followed (found by the independent review of 16a, A10).
func (m Machine) noHooks() error {
	dir := filepath.Join(m.Dir, hooksDir)
	if err := os.MkdirAll(m.Dir, 0o700); err != nil {
		return fmt.Errorf("repos: %w", err)
	}
	if info, err := os.Lstat(dir); err == nil && info.Mode().Type() != fs.ModeDir {
		if err := os.Remove(dir); err != nil {
			return fmt.Errorf("repos: the folder of no hooks is not a plain folder, and cannot be taken away: %w", err)
		}
	}
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("repos: %w", err)
	}
	holder, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("repos: %w", err)
	}
	defer func() { _ = holder.Close() }()
	des, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("repos: %w", err)
	}
	for _, d := range des {
		if err := holder.RemoveAll(d.Name()); err != nil {
			return fmt.Errorf("repos: the folder of no hooks holds %s, which cannot be taken away: %w", d.Name(), err)
		}
	}
	return nil
}

// Looker is m's look at its paths.
func (m Machine) Looker() Looker {
	return Looker{Root: m.Root, Rules: m.Rules, Git: m.git(), base: m.base}
}

// RecordSeen is one other machine's record, as it was read.
type RecordSeen struct {
	Machine string
	// Record is it, when it read; Err why it did not, nil for none there.
	Record *Record
	Err    error
}

// Records reads the other machines' records, as the config group brought
// them.
func (m Machine) Records() []RecordSeen {
	var out []RecordSeen
	for _, other := range m.Others {
		if other == m.ID {
			continue
		}
		seen := RecordSeen{Machine: other}
		data, err := atomicfile.ReadFileLimit(filepath.Join(m.ConfigRoot, filepath.FromSlash(RecordFile(other))), maxRecord)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			seen.Err = fmt.Errorf("repos: %w", err)
		default:
			r, err := DecodeRecord(other, data)
			if err != nil {
				seen.Err = err
			} else {
				seen.Record = &r
			}
		}
		out = append(out, seen)
	}
	return out
}

func readable(seen []RecordSeen) []Record {
	var out []Record
	for _, s := range seen {
		if s.Record != nil {
			out = append(out, *s.Record)
		}
	}
	return out
}

// Session is this machine's repositories held by one command: the scheduled
// turn, or the owner's repos clone. It holds the lock until Close.
type Session struct {
	M       Machine
	State   State
	release func()
}

// Open takes the lock of m's repositories and reads their state, and takes
// away what a clone stopped midway left (84, S5).
func Open(m Machine) (*Session, error) {
	release, err := Lock(m.Dir)
	if err != nil {
		return nil, err
	}
	st, err := LoadState(m.Dir)
	if err == nil {
		err = m.noHooks()
	}
	if err != nil {
		release()
		return nil, err
	}
	s := &Session{M: m, State: st, release: release}
	s.State.Machine, s.State.Members = m.ID, slices.Clone(m.Others)
	s.fromRecord()
	s.keepTombstones()
	if len(st.Staging) > 0 {
		placed, left := s.cloner().Clean(st.Staging)
		for _, p := range placed {
			path := strings.TrimSuffix(p.Path, StagingSuffix)
			if r, err := ParseURL(p.URL); err == nil && s.M.Looker().Look(context.Background(), path, r).Here == Same {
				s.State.cloned(Repo{Path: path, URL: p.URL})
			}
		}
		s.State.Staging = slices.DeleteFunc(s.State.Staging, func(st Staging) bool { return !slices.Contains(left, st.Path) })
		if err := s.State.Save(m.Dir); err != nil {
			s.Close()
			return nil, err
		}
	}
	return s, nil
}

// Close lets the lock go.
func (s *Session) Close() {
	if s.release != nil {
		s.release()
		s.release = nil
	}
}

func (s *Session) save() error { return s.State.Save(s.M.Dir) }

// cloner is the session's cloner: the staging folders it makes are named in
// the state first.
func (s *Session) cloner() Cloner {
	return Cloner{
		Looker: s.M.Looker(), Floor: s.M.Floor, Free: s.M.Free, base: s.M.base,
		Note: func(st Staging) error {
			s.State.Staging = append(s.State.Staging, st)
			return s.save()
		},
		Forget: func(st Staging) error {
			s.State.Staging = slices.DeleteFunc(s.State.Staging, func(o Staging) bool { return o.Token == st.Token })
			return s.save()
		},
	}
}

// Choose says what this machine does of each repository of the other
// machines' records; console is set for repos clone.
func (s *Session) Choose(ctx context.Context, console bool) ([]Choice, []RecordSeen) {
	seen := s.M.Records()
	c := Chooser{Looker: s.M.Looker(), State: s.State, Now: s.M.now(), Console: console}
	return c.Choose(ctx, readable(seen)), seen
}

// Approve lets the repositories of owner be cloned here, read by account,
// and remembers it at once.
func (s *Session) Approve(owner, account string) error {
	if !IsLogin(owner) || !IsLogin(account) {
		return fmt.Errorf("repos: %q and %q are not an owner and an account as GitHub names them", owner, account)
	}
	s.State.Approve(owner, account, s.M.now().Unix())
	return s.save()
}

// Decline says never to the repositories of owner here, and remembers it.
func (s *Session) Decline(owner string) error {
	if !IsLogin(owner) {
		return fmt.Errorf("repos: %q is not an owner as GitHub names them", owner)
	}
	s.State.Decline(owner, s.M.now().Unix())
	return s.save()
}

// Withdraw takes the yes of owner back.
func (s *Session) Withdraw(owner string) (bool, error) {
	if !s.State.Withdraw(owner) {
		return false, nil
	}
	return true, s.save()
}

// Clone clones what ch names, read by the account of its owner, and
// remembers how it went: in the owner's console (console set) the
// credential helper may ask.
func (s *Session) Clone(ctx context.Context, ch Choice, console bool, timeout time.Duration) Outcome {
	c := s.cloner()
	g := s.M.git()
	g.Console = console
	c.Git = g
	out := c.Clone(ctx, ch.Repo, ch.Remote, ch.Owner.Account, timeout)
	now := s.M.now().Unix()
	if out.Done && !out.Already {
		s.State.cloned(ch.Repo)
	} else if out.Failure != "" && out.Failure != FailStopped {
		if s.State.Tries == nil {
			s.State.Tries = map[string]Try{}
		}
		key := workspace.Fold(ch.Repo.Path)
		t := s.State.Tries[key]
		if t.Kind != out.Failure {
			t.Count = 0
		}
		s.State.Tries[key] = Try{Kind: out.Failure, Why: out.Why, At: now, Count: t.Count + 1, Owner: ch.Remote.Owner, Short: out.Short}
	}
	if err := s.save(); err != nil && out.Done {
		out.Why = "it is in place, and this machine's state could not be written: " + err.Error()
	}
	return out
}

// scanEvery is how often the repositories here are scanned, and the most
// often this machine's record is written (design 83: its versions are kept
// for good).
const scanEvery = 6 * time.Hour

// scanAgain is how long after a scan cut at its time the next is tried,
// and scanLeast the least time a scan is begun with: a scan begun late is
// cut before it reaches much (found by the independent review of 16a, B-F3).
const scanAgain = time.Hour

// scanLeast is a variable for a test's sake, which has no minutes to spend.
var scanLeast = 2 * time.Minute

// scanDue says whether a scan is due now, with until its bound.
func (s *Session) scanDue(now, until time.Time, force bool) bool {
	switch {
	case force:
		return true
	case !until.IsZero() && until.Sub(now) < scanLeast:
		return false
	case s.State.Cut != 0 && now.Sub(time.Unix(s.State.Cut, 0)) < scanAgain:
		return false
	}
	return s.State.Scanned == 0 || now.Sub(time.Unix(s.State.Scanned, 0)) >= scanEvery
}

// Scan scans the repositories here, if the last whole scan is older than
// scanEvery or force is set, and writes this machine's record into the
// config group's root when it changed and was not written in the last
// scanEvery. It says whether it scanned (cut, when the scan was cut at its
// time), and whether it wrote.
func (s *Session) Scan(ctx context.Context, until time.Time, force bool) (scanned, cut, wrote bool, err error) {
	now := s.M.now()
	if s.scanDue(now, until, force) {
		found, err := Scanner{Root: s.M.Root, Rules: s.M.Rules, Git: s.M.git(), Until: until, base: s.M.base}.Scan(ctx)
		if err != nil {
			return false, false, false, err
		}
		s.State.Took(found, now.Unix(), s.still(ctx))
		scanned, cut = true, !found.Complete
		s.keepTombstones()
		if !s.recordAsIs() {
			s.State.Due = true
		}
		if err := s.save(); err != nil {
			return scanned, cut, false, err
		}
	}
	if !s.State.Due || s.M.Write == nil {
		return scanned, cut, false, nil
	}
	if s.State.Recorded != 0 && now.Sub(time.Unix(s.State.Recorded, 0)) < scanEvery && !force {
		return scanned, cut, false, nil
	}
	s.keepTombstones()
	if s.recordAsIs() {
		s.State.Due = false
		return scanned, cut, false, s.save()
	}
	data, err := s.State.Record(s.M.ID, now.Unix()).Encode()
	if err != nil {
		return scanned, cut, false, err
	}
	switch err := s.M.Write(data); {
	case errors.Is(err, ErrBusy):
		return scanned, cut, false, nil // the next turn writes it
	case err != nil:
		return scanned, cut, false, err
	}
	s.State.Due, s.State.Recorded = false, now.Unix()
	return scanned, cut, true, s.save()
}

// still says what is at the path of a known repository a whole scan did not
// find: a .git still there, or a path the rules now leave out, is not gone.
func (s *Session) still(ctx context.Context) func(string) Presence {
	return func(p string) Presence {
		// By the rules alone: a repository of a name no clone may have goes
		// as any other does (found by the independent review of 16a, F4).
		if s.M.Looker().look(ctx, p, Remote{}).Here == Fenced {
			return LeftOut // below what the rules leave out now: never said gone
		}
		_, err := os.Lstat(filepath.Join(s.M.Root, filepath.FromSlash(p), ".git"))
		if err == nil || !errors.Is(err, fs.ErrNotExist) {
			return GitThere // there, or not to be told: kept
		}
		return Absent
	}
}

// ownRecord is this machine's record as the config group's root has it.
func (s *Session) ownRecord() (Record, bool) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(s.M.ConfigRoot, filepath.FromSlash(RecordFile(s.M.ID))), maxRecord)
	if err != nil {
		return Record{}, false
	}
	r, err := DecodeRecord(s.M.ID, data)
	return r, err == nil
}

// keepTombstones keeps every repository the record in the root says is gone
// here, unless this machine has it again: no record drops a tombstone that
// no scan found again (found by the independent review of 16a, B-F1: a
// state lost wrote "gone": [] over the record, and what the owner removed
// was cloned back).
func (s *Session) keepTombstones() {
	was, ok := s.ownRecord()
	if !ok {
		return
	}
	for _, g := range was.Gone {
		if s.State.goneHere(g.Path) {
			continue
		}
		if _, here := s.State.known(g.Path); here {
			continue
		}
		s.State.Gone = append(s.State.Gone, g)
	}
	s.State.trimGone()
}

// fromRecord gives a state that never scanned, and knows nothing here, what
// this machine's own record in the root says it had: with keepTombstones,
// a program folder made anew, or a state that did not read and was set
// aside, knows what the owner had and removed here (B-F1).
func (s *Session) fromRecord() {
	if s.State.Scanned != 0 || s.State.Cut != 0 || len(s.State.Known) > 0 {
		return
	}
	was, ok := s.ownRecord()
	if !ok {
		return
	}
	s.State.Known, s.State.Recorded = slices.Clone(was.Repos), was.At
}

// recordAsIs tells whether the record in the config group's root says what
// the state does.
func (s *Session) recordAsIs() bool {
	was, ok := s.ownRecord()
	return ok && was.Same(s.State.Record(s.M.ID, was.At))
}

// Peek reads m's repositories as they are, for a person to look at: it
// takes no lock, and changes nothing, not even what a clone stopped midway
// left. console chooses as repos clone does.
func Peek(ctx context.Context, m Machine, console bool) (State, []Choice, []RecordSeen, error) {
	st, err := LoadState(m.Dir)
	if err != nil {
		return st, nil, nil, err
	}
	// As Open would see it, with nothing written: what this machine's own
	// record says it had and lost (B-F1).
	look := &Session{M: m, State: st}
	look.fromRecord()
	look.keepTombstones()
	st = look.State
	seen := m.Records()
	c := Chooser{Looker: m.Looker(), State: st, Now: m.now(), Disk: true, Console: console}
	return st, c.Choose(ctx, readable(seen)), seen, nil
}

// Refresh looks at the other machines' records again, and keeps what it
// finds for the notices: after a person's clones, what they say is new
// (found by the independent review of 16a, C9).
func (s *Session) Refresh(ctx context.Context) error {
	choices, seen := s.Choose(ctx, false)
	s.State.Turn = summarize(choices, seen, s.M.now().Unix())
	return s.save()
}

// CloneAll clones, one at a time, what this machine is to clone of the other
// machines' records, each within each, chosen again after each clone: one
// inside another comes once the other is here. before and after are told of
// each. It stops at the disk's floor, and at ctx's end.
func (s *Session) CloneAll(ctx context.Context, console bool, each time.Duration, before func(Choice), after func(Choice, Outcome)) (cloned, failed int) {
	tried := map[string]bool{}
	for ctx.Err() == nil {
		choices, _ := s.Choose(ctx, console)
		i := slices.IndexFunc(choices, func(ch Choice) bool { return ch.Kind == ToClone && !tried[workspace.Fold(ch.Repo.Path)] })
		if i < 0 {
			break
		}
		ch := choices[i]
		tried[workspace.Fold(ch.Repo.Path)] = true
		if before != nil {
			before(ch)
		}
		out := s.Clone(ctx, ch, console, each)
		if after != nil {
			after(ch, out)
		}
		if out.Done {
			cloned++
		} else {
			failed++
		}
		if out.Failure == FailDisk {
			break
		}
	}
	return cloned, failed
}
