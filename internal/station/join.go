package station

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/join"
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

// joiner joins folders on this machine, with the conversations that stores has.
func (s Station) joiner(projects string) (join.Joiner, error) {
	talks, err := conversations(projects)
	if err != nil {
		return join.Joiner{}, err
	}
	return join.Joiner{Dir: s.joinDir(), None: noClaude, Talks: func(id string) bool { return talks[id] }}, nil
}

// conversations are the ids of the sessions whose conversation is in the
// projects folder still: each is a file of its project's, named by its id.
func conversations(projects string) (map[string]bool, error) {
	out := map[string]bool{}
	if projects == "" {
		return nil, errors.New("station: no profile here has a projects folder: which sessions have their conversation still cannot be told")
	}
	folders, err := os.ReadDir(projects)
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	for _, f := range folders {
		files, err := os.ReadDir(filepath.Join(projects, f.Name()))
		if err != nil {
			continue // a file, or a project that goes meanwhile
		}
		for _, e := range files {
			if id, is := strings.CutSuffix(e.Name(), ".jsonl"); is {
				out[id] = true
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
	projects     string
}

// ToJoin reads them, and changes nothing. A store that no profile has (the PC's
// tasks) is to be the default profile's own folder.
func (s Station) ToJoin() (FoldersToJoin, error) {
	var out FoldersToJoin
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
	out.projects = store["projects"]
	for _, p := range l.Profiles {
		if p.ID == "codex" || !p.Exists {
			continue // Codex's profile stays as it is (M4-8)
		}
		for _, sh := range p.Shared {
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
func (s Station) JoinYes() error {
	if err := os.MkdirAll(s.joinDir(), 0o700); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	data, err := json.Marshal(joinYes{At: time.Now()})
	if err != nil {
		return fmt.Errorf("station: %w", err)
	}
	if err := atomicfile.Replace(s.joinYesPath(), append(data, '\n')); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	return nil
}

// JoinWaits tells whether the owner said yes and something is still to be done.
func (s Station) JoinWaits() (since time.Time, waits bool, err error) {
	data, err := atomicfile.ReadFileLimit(s.joinYesPath(), maxDeclaration)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("station: %w", err)
	}
	var y joinYes
	if err := json.Unmarshal(data, &y); err != nil {
		return time.Time{}, false, fmt.Errorf("station: %s does not read: %w", s.joinYesPath(), err)
	}
	return y.At, true, nil
}

// JoinFolders does what the owner said yes to, as far as it can now: what a run
// before left under way first, then each folder. each is told of one as it ends.
// It returns join.ErrRunning when some wait for a moment with no Claude Code.
func (s Station) JoinFolders(ctx context.Context, each func(join.Outcome)) error {
	if _, waits, err := s.JoinWaits(); err != nil || !waits {
		return err
	}
	ctx, stop := context.WithTimeout(ctx, joinTime)
	defer stop()
	all, err := s.ToJoin()
	if err != nil {
		return err
	}
	// What a run before left under way goes first: nothing else begins over it.
	j, err := s.joiner(all.projects)
	if err != nil {
		return err
	}
	if o, err := j.Resume(ctx); err != nil {
		return err
	} else if o != nil {
		each(*o)
		if all, err = s.ToJoin(); err != nil { // as it is now
			return err
		}
	}
	var bad error
	waits := false
	for _, f := range slices.Concat(all.Missing, all.Own) {
		if ctx.Err() != nil {
			waits = true
			break
		}
		// The store that no profile had yet, as the default's own.
		if err := os.MkdirAll(f.Store, 0o700); err != nil {
			bad = errors.Join(bad, fmt.Errorf("station: %w", err))
			continue
		}
		switch o, err := j.Join(ctx, f); {
		case errors.Is(err, join.ErrRunning):
			waits = true
		case err != nil:
			bad = errors.Join(bad, fmt.Errorf("%s of %s: %w", f.Name, f.Profile, err))
		default:
			each(o)
		}
		if waits {
			break // the links come first, and need nothing to wait for
		}
	}
	bad = errors.Join(bad, s.declareJoined(ctx, j))
	switch {
	case waits:
		return errors.Join(bad, join.ErrRunning)
	case bad != nil:
		return bad // the next cycle tries what could not be done
	}
	if err := os.Remove(s.joinYesPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("station: %w", err)
	}
	return nil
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

// FoldersApart puts the folders of the profile id that were joined here back as
// they were, and gives them, also those before one that could not be. The
// declaration stays, as the profile shares them on the other machines.
func (s Station) FoldersApart(ctx context.Context, id string) (back []join.Joined, err error) {
	j := join.Joiner{Dir: s.joinDir(), None: noClaude}
	if _, err := j.Resume(ctx); err != nil {
		return nil, err
	}
	done, err := j.Done()
	if err != nil {
		return nil, err
	}
	for _, d := range done {
		if d.Profile != id {
			continue
		}
		if err := j.Back(ctx, id, d.Name); err != nil {
			return back, fmt.Errorf("station: %s: %w", d.Name, err)
		}
		back = append(back, d)
	}
	return back, nil
}
