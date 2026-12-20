package station

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/join"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/profiles"
)

// Each Claude profile's history folders made one with those that the machine's
// other profiles share (design 58, B6), at one yes of their owner's: at once when
// no Claude Code runs, or else by the first scheduled cycle that finds none.

// joinTime is how long a run goes on with the folders: the next one goes on.
const joinTime = 5 * time.Minute

// joinYes is what is remembered of the owner's yes: when it was given, and the
// folders that nothing was done of yet. It ends with the last one.
type joinYes struct {
	At time.Time `json:"at"`
	// Running tells that what was not done yet waits for no Claude Code to run,
	// and for nothing else.
	Running bool `json:"running"`
}

// ErrJoining reports that another command, or the cycle, is at the folders.
var ErrJoining = errors.New("station: another command is at the profiles' folders")

// lockJoin keeps two runs apart: one would take the other's mark away, or move
// aside the link that the other made.
func (s Station) lockJoin() (release func(), err error) {
	if err := os.MkdirAll(s.joinDir(), 0o700); err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	l, err := lockfile.Acquire(filepath.Join(s.joinDir(), "lock"))
	if errors.Is(err, lockfile.ErrHeld) {
		return nil, ErrJoining
	}
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	return func() { _ = l.Release() }, nil
}

func (s Station) joinDir() string     { return filepath.Join(s.Config().syncDir(), "folders") }
func (s Station) joinYesPath() string { return filepath.Join(s.joinDir(), "yes.json") }

// noClaude tells whether no Claude Code runs; a test sets its own.
var noClaude = func() bool { return profiles.Running() == 0 }

// ClaudeRuns has what tells whether Claude Code runs be is, for a test of what
// goes by it, and gives what puts back what it was.
func ClaudeRuns(is func() bool) (back func()) {
	was := noClaude
	noClaude = func() bool { return !is() }
	return func() { noClaude = was }
}

// joiner joins folders on this machine, with the conversations that the projects
// folders have.
func (s Station) joiner(projects []string) (join.Joiner, error) {
	talks, err := conversations(projects)
	if err != nil {
		return join.Joiner{}, err
	}
	return join.Joiner{Dir: s.joinDir(), None: noClaude, Talks: func(id string) bool { return talks[id] }}, nil
}

// conversations are the ids of the sessions whose conversation is in one of the
// projects folders still: each is a file of its project's, named by its id.
func conversations(projects []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(projects) == 0 {
		return nil, errors.New("station: no profile here has a projects folder: which sessions have their conversation still cannot be told")
	}
	for _, folder := range projects {
		all, err := os.ReadDir(folder)
		if err != nil {
			return nil, fmt.Errorf("station: %w", err)
		}
		for _, p := range all {
			path := filepath.Join(folder, p.Name())
			files, err := os.ReadDir(path)
			if err != nil {
				if info, serr := os.Stat(path); errors.Is(serr, fs.ErrNotExist) || serr == nil && !info.IsDir() {
					continue // a project that goes meanwhile, or a file
				}
				// Its sessions would be taken for silent.
				return nil, fmt.Errorf("station: which sessions have their conversation still cannot be told: %w", err)
			}
			for _, e := range files {
				if id, is := strings.CutSuffix(e.Name(), ".jsonl"); is {
					out[id] = true
				}
			}
		}
	}
	return out, nil
}

// FoldersToJoin are the folders of this machine's Claude profiles that are not
// one with the machine's store, in the order they are joined: those that only
// lack the link last, as they need nothing to wait for. Odd are those that are
// left as they are, each with why.
type FoldersToJoin struct {
	Own, Missing []join.Folder
	Odd          []string
	projects     []string
}

// ToJoin reads them, and changes nothing. A store that no profile has (the PC's
// tasks) is to be the default profile's own folder.
func (s Station) ToJoin() (out FoldersToJoin, err error) {
	root, machine, err := s.ConfigDeclarations()
	if err != nil {
		return out, err
	}
	declared, err := profiles.Declared(root, machine)
	if err != nil {
		return out, err
	}
	l, err := profiles.Read(s.UserHome, declared)
	if err != nil {
		return out, err
	}
	store := map[string]string{}
	for _, st := range l.Stores {
		store[st.Name] = st.Folder
	}
	projects := map[string]bool{}
	if p := store["projects"]; p != "" {
		projects[p] = true
	}
	defer func() { out.projects = slices.Sorted(maps.Keys(projects)) }()
	for _, p := range l.Profiles {
		if p.ID == "codex" || !p.Exists {
			continue // Codex's profile stays as it is (M4-8)
		}
		for _, sh := range p.Shared {
			if sh.Name == "projects" && sh.Real != "" && sh.Kind != profiles.NotAFolder {
				projects[sh.Real] = true // its conversations are there, wherever it is
			}
			to := store[sh.Name]
			if to == "" {
				to = filepath.Join(s.UserHome, ".claude", sh.Name)
			}
			f := join.Folder{Profile: p.ID, Name: sh.Name, Path: filepath.Join(p.Path, sh.Name), Store: to}
			switch {
			case sh.Kind == profiles.TheStore, sh.Kind == profiles.Linked:
			case f.Path == f.Store && sh.Kind == profiles.Missing:
				// It is the store that is to be, made with the first link to it.
			case sh.Kind == profiles.Missing:
				out.Missing = append(out.Missing, f)
			case sh.Kind == profiles.Own && (sh.Name == "projects" || sh.Name == "sessions" || sh.Name == "skills"):
				// What a profile has of these is memory's, the sessions that run,
				// and the skills': each has an engine of its own.
				out.Odd = append(out.Odd, fmt.Sprintf("%s of %s is a folder of its own, and is joined by hand", sh.Name, p.ID))
			case sh.Kind == profiles.Own:
				out.Own = append(out.Own, f)
			default:
				out.Odd = append(out.Odd, fmt.Sprintf("%s of %s: %s", sh.Name, p.ID, sh.Kind))
			}
		}
	}
	return out, nil
}

// PreviewJoin tells what joining each folder would do, and does nothing.
func (s Station) PreviewJoin(ctx context.Context) ([]join.Outcome, FoldersToJoin, error) {
	all, err := s.ToJoin()
	if err != nil {
		return nil, all, err
	}
	var out []join.Outcome
	if len(all.Own) > 0 {
		j, err := s.joiner(all.projects)
		if err != nil {
			return nil, all, err
		}
		if out, err = j.Preview(ctx, all.Own); err != nil {
			return out, all, err
		}
	}
	return out, all, nil
}

// JoinYes remembers the owner's yes, so that what cannot be done now is done by
// the first cycle that can.
func (s Station) JoinYes() error { return s.keepJoinYes(joinYes{At: time.Now()}) }

func (s Station) keepJoinYes(y joinYes) error {
	if err := os.MkdirAll(s.joinDir(), 0o700); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	data, err := json.Marshal(y)
	if err != nil {
		return fmt.Errorf("station: %w", err)
	}
	if err := atomicfile.Replace(s.joinYesPath(), append(data, '\n')); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	return nil
}

func (s Station) joinSaidYes() (y joinYes, said bool, err error) {
	data, err := atomicfile.ReadFileLimit(s.joinYesPath(), maxDeclaration)
	if errors.Is(err, fs.ErrNotExist) {
		return y, false, nil
	}
	if err != nil {
		return y, false, fmt.Errorf("station: %w", err)
	}
	if err := json.Unmarshal(data, &y); err != nil {
		return y, false, fmt.Errorf("station: %s does not read: %w", s.joinYesPath(), err)
	}
	return y, true, nil
}

func (s Station) joinNoMore() error {
	if err := os.Remove(s.joinYesPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("station: %w", err)
	}
	return nil
}

// JoinWait is what is still to be done of the folders.
type JoinWait struct {
	// Yes tells that the owner said yes and something is still to be joined, since
	// Since, and Running that it waits for no Claude Code to run alone. Under
	// tells that a run was cut in the middle, of a joining or of a way back.
	Yes, Running, Under bool
	Since               time.Time
}

// Any tells whether there is anything for a cycle to do.
func (w JoinWait) Any() bool { return w.Yes || w.Under }

// JoinWaits tells what is still to be done of the folders.
func (s Station) JoinWaits() (JoinWait, error) {
	y, said, err := s.joinSaidYes()
	if err != nil {
		return JoinWait{}, err
	}
	under, err := join.Joiner{Dir: s.joinDir()}.Under()
	return JoinWait{Yes: said, Running: y.Running, Under: under, Since: y.At}, err
}

// JoinLeft is why some folders were left for a next run: Claude Code runs, the time
// of this one ended, or a person stopped it.
type JoinLeft struct{ Running, Time, Stopped bool }

// Any tells whether some were.
func (l JoinLeft) Any() bool { return l.Running || l.Time || l.Stopped }

// JoinFolders does what the owner said yes to, as far as it can now: what a run
// before left under way first, then each folder. began is when the cycle that it is
// a part of did, zero for none: both end by the time of its task. each is told of
// one as it ends.
func (s Station) JoinFolders(ctx context.Context, began time.Time, each func(join.Outcome)) (left JoinLeft, err error) {
	w, err := s.JoinWaits()
	if err != nil || !w.Any() {
		return left, err
	}
	release, err := s.lockJoin()
	if err != nil {
		return left, err
	}
	defer release()
	until := time.Now().Add(joinTime)
	if last := began.Add(taskTime); !began.IsZero() && last.Before(until) {
		until = last
	}
	whole := ctx
	ctx, stop := context.WithDeadline(ctx, until)
	defer stop()
	ended := func() bool {
		left.Stopped = whole.Err() != nil
		left.Time = !left.Stopped && ctx.Err() != nil
		return left.Stopped || left.Time
	}
	defer func() {
		if y, said, rerr := s.joinSaidYes(); rerr == nil && said {
			y.Running = left.Running && err == nil
			err = errors.Join(err, s.keepJoinYes(y))
		}
	}()
	all, err := s.ToJoin()
	if err != nil {
		return left, err
	}
	// What a run before left under way goes first: nothing else begins over it.
	j, err := s.joiner(all.projects)
	if err != nil {
		return left, err
	}
	// tell keeps apart why one was left from what went wrong.
	tell := func(err error) (bad error) {
		switch {
		case err == nil:
		case ended():
		case errors.Is(err, join.ErrRunning):
			left.Running = true
		default:
			return err
		}
		return nil
	}
	if o, err := j.Resume(ctx); err != nil {
		return left, tell(err)
	} else if o != nil {
		each(*o)
		if all, err = s.ToJoin(); err != nil { // as it is now
			return left, err
		}
	}
	// The yes as it is now: a way back took it away, and may have been waited for.
	if _, said, err := s.joinSaidYes(); err != nil || !said {
		return left, err
	}
	var bad error
	for _, f := range slices.Concat(all.Missing, all.Own) {
		if left.Running || ended() {
			break // the links come first, and need nothing to wait for
		}
		// The store that no profile had yet, as the default's own.
		if err := os.MkdirAll(f.Store, 0o700); err != nil {
			bad = errors.Join(bad, fmt.Errorf("station: %w", err))
			continue
		}
		o, err := j.Join(ctx, f)
		if err == nil {
			each(o)
		} else if err := tell(err); err != nil {
			bad = errors.Join(bad, fmt.Errorf("%s of %s: %w", f.Name, f.Profile, err))
		}
	}
	bad = errors.Join(bad, s.declareJoined(ctx, j))
	if bad != nil || left.Any() {
		return left, bad // the next cycle tries what could not be done
	}
	return left, s.joinNoMore()
}

// declareJoined says, in the declaration of each profile, that it shares each
// folder that was joined here, as it does now: what config profiles holds every
// machine against. It goes by what is remembered as joined, so that one that
// could not be said at the time is said by the next run.
func (s Station) declareJoined(ctx context.Context, j join.Joiner) error {
	done, err := j.Done()
	if err != nil || len(done) == 0 {
		return err
	}
	return s.ifFree(ctx, func() error {
		root, _, err := s.ConfigDeclarations()
		if err != nil {
			return err
		}
		var bad error
		for _, d := range done {
			if !slices.Contains(aiconfig.Shared, d.Name) {
				continue
			}
			rel := "profiles/" + d.Profile + "/profile.json"
			bad = errors.Join(bad, editLocked(root, rel, func(data []byte) ([]byte, error) {
				if data == nil {
					return nil, fmt.Errorf("station: %s is not in the config root", rel)
				}
				return decl.AddElement(rel, data, "/shared", d.Name)
			}))
		}
		return bad
	})
}

// FoldersApart puts the folders of the profile id that were joined here back with
// the files that they had, and gives them, also those before one that could not
// be: the first of Aside is what was put back, and the others stay beside, with
// what a session wrote there alone. The owner's yes goes first, told by stopped: a
// cycle would join them again.
// The declaration stays, as the profile shares them on the other machines.
func (s Station) FoldersApart(ctx context.Context, id string) (back []join.Joined, stopped bool, err error) {
	release, err := s.lockJoin()
	if err != nil {
		return nil, false, err
	}
	defer release()
	if _, stopped, err = s.joinSaidYes(); stopped || err != nil { // one that does not read, too
		if err := s.joinNoMore(); err != nil {
			return nil, false, err
		}
	}
	j := join.Joiner{Dir: s.joinDir(), None: noClaude}
	if under, err := j.Under(); err != nil {
		return nil, stopped, err
	} else if under {
		// A joining that was cut is ended by the same rule that it was begun with.
		all, err := s.ToJoin()
		if err != nil {
			return nil, stopped, err
		}
		if j, err = s.joiner(all.projects); err != nil {
			return nil, stopped, err
		}
		if _, err := j.Resume(ctx); err != nil {
			return nil, stopped, err
		}
	}
	done, err := j.Done()
	if err != nil {
		return nil, stopped, err
	}
	for _, d := range done {
		if d.Profile != id {
			continue
		}
		beside, err := j.Back(ctx, id, d.Name)
		if err != nil {
			return back, stopped, fmt.Errorf("station: %s: %w", d.Name, err)
		}
		if len(d.Aside) > 0 {
			d.Aside = slices.Concat(d.Aside[:1], beside)
		}
		back = append(back, d)
	}
	return back, stopped, nil
}
