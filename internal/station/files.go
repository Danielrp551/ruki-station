package station

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/carried"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/profiles"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// The files that a profile carries, as its CLAUDE.md and its agents, kept alike
// with the group's (design 61).

// filesTime is how long the scheduled cycle goes on with them.
const filesTime = 30 * time.Second

// filesGroup is the config group as a turn over the files asks it.
type filesGroup struct{ skillsGroup }

func (g filesGroup) Stands(folder string, disk map[string]string, known map[string]reconcile.Known) (map[string]reconcile.Stand, error) {
	return reconcile.Stands(g.id, g.s.stateDir(), folder, disk, known)
}

// filesOf are the places of the files of the profile id: the default's has those
// that every profile reads.
func filesOf(id string) []carried.Place {
	global, own := aiconfig.Carried(id == "default")
	places := []carried.Place{{Root: carried.Own(id), Names: own}}
	if len(global) > 0 {
		places = slices.Insert(places, 0, carried.Place{Root: carried.Global, Names: global})
	}
	return places
}

// heldByTheGroup tells why the group's own scan would hold data at path, in the
// root, "" when it would not.
func heldByTheGroup(path string, data []byte) (string, error) {
	why, err := aiconfig.Held(map[string][]byte{path: data})
	if err != nil || len(why) == 0 {
		return "", err
	}
	return strings.TrimPrefix(why[0], path+": "), nil
}

// mendFiles puts back, of what a cycle found lost in the root, the files that a
// profile carries: where nobody said yes to them too, as no turn does it there.
func (s Station) mendFiles(ctx context.Context, lost []string) {
	if !slices.ContainsFunc(lost, carried.Is) {
		return
	}
	c := s.Config()
	id, err := c.identity(false)
	if err != nil {
		return
	}
	root, err := c.Root()
	if err != nil {
		return
	}
	// What it could not do is lost still at the next.
	_ = carried.Turn{Root: root, Dir: c.appliedPath(), Group: filesGroup{skillsGroup{c, id}}, Locked: s.ifFree, Now: s.clock}.Mend(ctx, lost)
}

// filesTurns gives the turn of each profile of this machine that may have its
// files kept alike, by id. locked runs what reads or writes the group's root with
// nothing else at it.
func (s Station) filesTurns(locked func(ctx context.Context, do func() error) error) (ids []string, turns map[string]carried.Turn, err error) {
	root, machine, err := s.ConfigDeclarations()
	if err != nil {
		return nil, nil, err
	}
	declared, err := profiles.Declared(root, machine)
	if err != nil {
		return nil, nil, err
	}
	says, err := applyDeclared(root, machine)
	if err != nil {
		return nil, nil, err
	}
	c := s.Config()
	self, err := c.identity(false)
	if err != nil {
		return nil, nil, err
	}
	turns = map[string]carried.Turn{}
	for _, p := range declared {
		r, err := s.plainRun(p.ID, root, machine, declared)
		if err != nil {
			continue // Codex's, or one with no folder of its own
		}
		ids = append(ids, p.ID)
		turns[p.ID] = carried.Turn{
			Folder: filepath.Dir(r.File), Root: root, Dir: r.Dir, Places: filesOf(p.ID), Group: filesGroup{skillsGroup{c, self}},
			Hold: says.on("/holdReceived"), Holds: heldByTheGroup, Secret: aiconfig.LooksSecret, Locked: locked, Now: s.clock,
		}
	}
	return ids, turns, nil
}

// FilesNow is how the files of one profile stand.
type FilesNow struct {
	ID string
	carried.Told
	Result carried.Result
	Err    error
}

// FilesNow looks at the files of each profile, and changes nothing. It takes no
// lock.
func (s Station) FilesNow(ctx context.Context) ([]FilesNow, error) { return s.filesNow(ctx, false) }

// filesNow looks, with said, no further into a profile than to know that nobody
// said yes to its files.
func (s Station) filesNow(ctx context.Context, said bool) ([]FilesNow, error) {
	ids, turns, err := s.filesTurns(freely)
	if err != nil {
		return nil, err
	}
	out := make([]FilesNow, 0, len(ids))
	for _, id := range ids {
		n := FilesNow{ID: id}
		if n.Told, n.Err = turns[id].Told(); n.Err == nil && (!said || !n.Yes.IsZero()) {
			n.Result, n.Err = turns[id].Preview(ctx)
		}
		out = append(out, n)
	}
	return out, nil
}

// ErrNoProfile reports a name that is no profile whose files can be kept alike
// here.
var ErrNoProfile = errors.New("station: this machine has no such Claude Code profile")

// RunFiles is a person's turn over the files of the profile id: with yes, the
// first.
func (s Station) RunFiles(ctx context.Context, id string, o carried.Options) (carried.Result, error) {
	_, turns, err := s.filesTurns(s.AsPerson)
	if err != nil {
		return carried.Result{}, err
	}
	t, ok := turns[id]
	if !ok {
		return carried.Result{}, fmt.Errorf("%w: %s", ErrNoProfile, id)
	}
	return t.Run(ctx, o)
}

// AnswerFiles does what the owner says of what waits with each code, in the
// profile where it does. Nothing is done when one of the codes is of nothing that
// waits now.
func (s Station) AnswerFiles(ctx context.Context, take map[string]carried.Answer) (map[string]carried.Result, error) {
	now, err := s.FilesNow(ctx)
	if err != nil {
		return nil, err
	}
	of, found := map[string]map[string]carried.Answer{}, 0
	for _, n := range now {
		for _, step := range n.Result.Steps {
			if a, ok := take[step.Code]; ok && step.Takes() {
				if of[n.ID] == nil {
					of[n.ID] = map[string]carried.Answer{}
				}
				of[n.ID][step.Code] = a
				found++
			}
		}
	}
	if found != len(take) {
		return nil, ErrNoCode
	}
	out := map[string]carried.Result{}
	var bad error
	for _, id := range slices.Sorted(maps.Keys(of)) {
		r, err := s.RunFiles(ctx, id, carried.Options{Take: of[id]})
		if err != nil {
			bad = errors.Join(bad, fmt.Errorf("%s: %w", id, err))
		}
		out[id] = r
	}
	return out, bad
}

// StopFiles has the files of the profile id no more kept alike here: was tells
// whether they were.
func (s Station) StopFiles(id string) (was bool, err error) {
	_, turns, err := s.filesTurns(freely)
	if err != nil {
		return false, err
	}
	t, ok := turns[id]
	if !ok {
		return false, fmt.Errorf("%w: %s", ErrNoProfile, id)
	}
	return t.Stop()
}

// Files is what the scheduled cycle did of one profile's files.
type Files struct {
	ID     string
	Result carried.Result
	Err    error
}

// FilesLoop brings together the files of each profile whose owner said yes to
// them, in a cycle that began at began. each is told of one profile as it ends,
// but of one in use, which is the next cycle's.
func (s Station) FilesLoop(ctx context.Context, began time.Time, each func(Files)) error {
	ids, turns, err := s.filesTurns(s.ifFree)
	if errors.Is(err, profiles.ErrNoProfiles) {
		return nil
	}
	if err != nil {
		return err
	}
	until := time.Now().Add(filesTime)
	if last := began.Add(taskTime); last.Before(until) {
		until = last
	}
	ctx, stop := context.WithDeadline(ctx, until)
	defer stop()
	for _, id := range ids {
		if asked, _ := reconcile.StopAsked(s.Config().stopPath(), time.Now()); asked || ctx.Err() != nil {
			return nil //nolint:nilerr // the next cycle does it
		}
		out := Files{ID: id}
		out.Result, out.Err = turns[id].Run(ctx, carried.Options{})
		if errors.Is(out.Err, carried.ErrNever) || errors.Is(out.Err, carried.ErrBusy) || errors.Is(out.Err, apply.ErrBusy) {
			continue
		}
		each(out)
	}
	return nil
}

func (s Station) filesSaidPath() string {
	return filepath.Join(s.Config().syncDir(), "notices-files.json")
}

// filesWait reads what is to be said of the files: what waits for a word each
// time, and what came, changed or went by another machine's doing once.
func (s Station) filesWait(ctx context.Context) (add func(*notices.Waiting), remember func() error, err error) {
	now, err := s.filesNow(ctx, true)
	if errors.Is(err, ErrNotSetUp) || errors.Is(err, profiles.ErrNoProfiles) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	said := map[string]time.Time{}
	if data, err := atomicfile.ReadFileLimit(s.filesSaidPath(), maxDeclaration); err == nil {
		_ = json.Unmarshal(data, &said) // told again, at the worst
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("station: %w", err)
	}
	next := map[string]time.Time{}
	var out notices.Files
	var errs []error
	for _, n := range now {
		if at, ok := said[n.ID]; ok {
			next[n.ID] = at
		}
		if n.Err != nil {
			errs = append(errs, fmt.Errorf("the files of %s: %w", n.ID, n.Err))
			continue
		}
		for _, w := range n.News {
			if !w.At.After(said[n.ID]) {
				continue
			}
			next[n.ID] = w.At
			into := map[carried.Kind]*[]string{carried.Came: &out.Came, carried.Runs: &out.Runs, carried.Changed: &out.Changed, carried.Went: &out.Went, carried.Gone: &out.Gone}[w.Kind]
			if into != nil {
				*into = append(*into, path.Base(w.Path))
			}
		}
		for _, step := range n.Result.Steps {
			if step.What == carried.Wait {
				out.Asks = append(out.Asks, path.Base(step.Path))
			}
		}
	}
	for _, l := range []*[]string{&out.Asks, &out.Came, &out.Runs, &out.Changed, &out.Went, &out.Gone} {
		slices.Sort(*l)
		*l = slices.Compact(*l)
	}
	remember = func() error {
		if maps.EqualFunc(next, said, time.Time.Equal) {
			return nil
		}
		data, err := json.Marshal(next)
		if err != nil {
			return fmt.Errorf("station: %w", err)
		}
		return atomicfile.Replace(s.filesSaidPath(), data)
	}
	return func(w *notices.Waiting) { w.Files = out }, remember, errors.Join(errs...)
}

// filesStopped are the profiles whose owner said yes to their files and that no
// cycle brought together for longer than it should.
func (s Station) filesStopped(saw *seenFile, now time.Time) []string {
	ids, turns, err := s.filesTurns(freely)
	if err != nil {
		return nil
	}
	var out []string
	for _, id := range ids {
		told, err := turns[id].Told()
		if err != nil || told.Yes.IsZero() {
			continue
		}
		at := told.Ended
		if at.Before(told.Yes) {
			at = told.Yes
		}
		if at.After(now) {
			at = time.Time{} // this machine's clock was ahead then
		}
		if now.Sub(at) >= staleAfter && saw.before("files of "+id, at, now) {
			out = append(out, id)
		}
	}
	return out
}
