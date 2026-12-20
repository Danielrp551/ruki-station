package station

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/profiles"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/skills"
)

// The skills (design 46): the folder that this machine's Claude profiles read
// and the config group are kept alike by a turn in two halves, around the
// group's cycle.
const (
	// outTime and inTime are how long the scheduled cycle goes on beginning
	// skills in each half.
	outTime = 20 * time.Second
	inTime  = 60 * time.Second
	// gitTime is how long git may take to say what a clone has.
	gitTime = 30 * time.Second
)

// skillsSetting is what turns the skills on, in a machine's apply.json.
const skillsSetting = "/skills"

// ErrTwoFolders reports profiles that read their skills in different folders:
// nothing is done of any.
var ErrTwoFolders = errors.New("station: this machine's Claude profiles read their skills in different folders, so none is kept alike with the group")

// ErrFolderAway reports a profile whose skills folder is a link that leads
// nowhere now: which folder is this machine's cannot be told, and nothing is
// done of any until it can (48, 6).
var ErrFolderAway = errors.New("station: the skills folder of a Claude profile is a link that leads nowhere now")

// skillsDir is where what is remembered of the skills is.
func (s Station) skillsDir() string { return filepath.Join(s.Config().syncDir(), "skills") }

func (s Station) skillsMemory() string { return filepath.Join(s.skillsDir(), "skills.json") }

// SkillsOn tells whether this machine's skills are kept alike with the
// group's: one whose setting is in conflict is not, as nothing goes or comes
// before the owner says so.
func (s Station) SkillsOn() (bool, error) {
	root, machine, err := s.ConfigDeclarations()
	if err != nil {
		return false, err
	}
	says, err := applyDeclared(root, machine)
	if err != nil {
		return false, err
	}
	return says.Units[skillsSetting] == "true" && !says.Undecided[skillsSetting], nil
}

// SkillsPlace is the skills folder of a machine.
type SkillsPlace struct {
	// Folder is the real one that its Claude profiles lead to.
	Folder string
	// Apart are the profiles that do not read it, by id: they have no skills
	// folder, or one of their own with none in it.
	Apart []string
}

// SkillsPlace finds the skills folder: the one that the profiles declared here
// lead to or, with none declared, the default one's.
func (s Station) SkillsPlace() (SkillsPlace, error) {
	root, machine, err := s.ConfigDeclarations()
	if err != nil {
		return SkillsPlace{}, err
	}
	declared, err := profiles.Declared(root, machine)
	if errors.Is(err, profiles.ErrNoProfiles) {
		declared, err = []profiles.Profile{{ID: "default", Folder: ".claude"}}, nil
	}
	if err != nil {
		return SkillsPlace{}, fmt.Errorf("station: %w", err)
	}
	type at struct{ id, real string }
	var empty, held []at
	var out SkillsPlace
	for _, p := range declared {
		if p.Folder == "" { // its declaration does not say it, or not yet one
			out.Apart = append(out.Apart, p.ID)
			continue
		}
		path := filepath.Join(s.UserHome, p.Folder, "skills")
		real, err := claudestate.RealPath(path)
		if err != nil {
			_, is := os.Lstat(path)
			_, made := os.Stat(filepath.Dir(path))
			_, named := os.Lstat(filepath.Dir(path))
			if is == nil || made != nil && named == nil { // it, or the profile's own folder, is a link to nothing
				return SkillsPlace{}, fmt.Errorf("%w: %s", ErrFolderAway, p.ID)
			}
			if made == nil { // a profile that is not made yet is none
				out.Apart = append(out.Apart, p.ID)
			}
			continue
		}
		has, err := skills.Holds(real)
		switch {
		case err != nil:
			return SkillsPlace{}, fmt.Errorf("station: %w", err)
		case has:
			held = append(held, at{p.ID, real})
		default:
			empty = append(empty, at{p.ID, real})
		}
	}
	all := slices.Concat(held, empty)
	if len(all) == 0 {
		return out, fmt.Errorf("station: no Claude profile of this machine has a skills folder")
	}
	out.Folder = all[0].real
	for _, a := range held {
		if a.real != out.Folder {
			return SkillsPlace{}, fmt.Errorf("%w: %s reads %s, and %s reads %s", ErrTwoFolders, all[0].id, out.Folder, a.id, a.real)
		}
	}
	for _, a := range empty {
		if a.real != out.Folder {
			out.Apart = append(out.Apart, a.id)
		}
	}
	slices.Sort(out.Apart)
	return out, nil
}

// skillsGroup is the config group as a turn asks it.
type skillsGroup struct {
	s  Station
	id *identity.Identity
}

func (g skillsGroup) Stands(disk map[string]string, known map[string]reconcile.Known) (map[string]reconcile.Stand, error) {
	return reconcile.Stands(g.id, g.s.stateDir(), skills.Folder, disk, known)
}

func (g skillsGroup) PutBack(ctx context.Context, path string) error {
	m, policy, rel, err := g.s.restoring(path)
	if err != nil {
		return err
	}
	return reconcile.PutBack(ctx, m, policy, rel)
}

// skillsTurn is a turn over this machine's skills.
func (s Station) skillsTurn() (*skills.Turn, error) {
	place, err := s.SkillsPlace()
	if err != nil {
		return nil, err
	}
	t, err := s.zipsTurn()
	if err != nil {
		return nil, err
	}
	t.Folder = place.Folder
	return t, nil
}

// zipsTurn is a turn over the zips in the group's root alone.
func (s Station) zipsTurn() (*skills.Turn, error) {
	c := s.Config()
	id, err := c.identity(false)
	if err != nil {
		return nil, err
	}
	root, err := c.Root()
	if err != nil {
		return nil, err
	}
	says, err := applyDeclared(root, id.Machine)
	if err != nil {
		return nil, err
	}
	dir, now := s.skillsDir(), time.Now
	if s.clock != nil {
		now = s.clock
	}
	return &skills.Turn{Root: root, Memory: s.skillsMemory(), Group: skillsGroup{c, id}, Hold: says.on("/holdReceived"),
		Kept: filepath.Join(dir, "kept"), Reader: skills.Reader{Git: runGit, Empty: filepath.Join(dir, "empty.git"), Now: now}}, nil
}

// runGit runs the git of this machine (skills.Git), with what the environment
// says of another repository taken out.
func runGit(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, int, error) {
	ctx, stop := context.WithTimeout(ctx, gitTime)
	defer stop()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Stdin = dir, bytes.NewReader(stdin)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(strings.ToUpper(v), "GIT_") })
	// No object that is missing is fetched, by any protocol: a clone made to
	// harm would have git run its own command for it (48, 10).
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_TERMINAL_PROMPT=0")
	quietly(cmd)
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && ctx.Err() == nil {
		return out, exit.ExitCode(), nil
	}
	return out, 0, err
}

// Skilled is what a cycle did of the skills, around what it did of the group.
type Skilled struct {
	// On tells that the turn was this cycle's to do.
	On bool
	// Out and In are what each half did; InDone tells that the second was run
	// whole, as it is only after a cycle that ended well.
	Out, In skills.Report
	InDone  bool
	// Err is why a half was not done, or not all of it.
	Err error
	// Updates are what was found and brought of the skills' authors; UpdatesErr,
	// why that was not done (design 50).
	Updates    skills.UpdateReport
	UpdatesErr error
}

// lockSkills takes the lock that a turn and the owner's commands on the skills
// hold, which the scheduled cycle does not wait for. A person's asks the cycle
// that may have it to stop first.
func (s Station) lockSkills(ctx context.Context, unattended bool) (release func(), err error) {
	if err := os.MkdirAll(s.skillsDir(), 0o700); err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	var l *lockfile.Lock
	take := func() (err error) {
		l, err = lockfile.Acquire(filepath.Join(s.skillsDir(), "lock"))
		return err
	}
	if unattended {
		err = take()
	} else {
		err = s.Config().asPerson(ctx, nil, take)
	}
	if err != nil {
		return nil, fmt.Errorf("station: the skills are at work in another command: %w", err)
	}
	return func() { _ = l.Release() }, nil
}

// ConfigSync is WorkspaceSync of the config group with the skills' turn around
// it, where it is on: what changed here goes to the root before the cycle, and
// what the group has comes here after one that ended well and whole. What is in
// the way of the skills is no reason for the cycle not to run: it is said in
// Skilled. began is when the command began, which bounds the scheduled one.
func (s Station) ConfigSync(ctx context.Context, o WorkspaceOptions, began time.Time) (reconcile.WorkspaceReport, Skilled, error) {
	return s.configSync(ctx, o, began, skillsWords{})
}

func (s Station) configSync(ctx context.Context, o WorkspaceOptions, began time.Time, w skillsWords) (r reconcile.WorkspaceReport, did Skilled, err error) {
	c := s.Config()
	cycle := func() (reconcile.WorkspaceReport, error) {
		r, err := c.WorkspaceSync(ctx, o)
		if err == nil {
			s.mendFiles(ctx, r.Lost)
		}
		return r, err
	}
	on, err := s.SkillsOn()
	if err != nil || !on {
		// Not a member, or not on: the cycle says what is wrong, if anything is.
		if r, err = cycle(); err == nil && slices.ContainsFunc(r.Lost, func(p string) bool { return strings.HasPrefix(p, skills.Folder+"/") }) {
			s.mendZips(ctx) // what it could not do is lost still at the next
		}
		return r, did, err
	}
	did.On = true
	release, err := s.lockSkills(ctx, o.Unattended)
	if err != nil {
		did.Err = err
		r, err = cycle()
		return r, did, err
	}
	defer release()
	// Asked again: a person may have turned them off while it waited.
	if on, err = s.SkillsOn(); err != nil || !on {
		did.On = false
		r, err = cycle()
		return r, did, err
	}
	half := func(most time.Duration, do func(*skills.Turn) (skills.Report, error)) (skills.Report, error) {
		t, err := s.skillsTurn()
		if err != nil {
			s.mend(ctx) // the folder's case is not the root's
			return skills.Report{}, err
		}
		t.LetGo = w.letGo
		t.Late = s.skillsLate(ctx, o.Unattended, began, time.Now().Add(most))
		return do(t)
	}
	did.Updates, did.UpdatesErr = s.updates(ctx, w, o.Unattended, began)
	did.Out, did.Err = half(outTime, func(t *skills.Turn) (skills.Report, error) { return t.Out(ctx) })
	if root, machine, err := s.ConfigDeclarations(); err == nil {
		if err := s.note(root, nil, did.Out.Versions); err == nil {
			_ = s.flush(root, machine) // else it is written the next time
		}
	}
	if r, err = cycle(); err != nil || r.Cut || ctx.Err() != nil {
		return r, did, err
	}
	in, inErr := half(inTime, func(t *skills.Turn) (skills.Report, error) { return t.In(ctx) })
	did.In, did.InDone = in, inErr == nil && !in.Late
	if did.Err == nil {
		did.Err = inErr
	}
	return r, did, nil
}

// mendZips puts back in the root the zips that it lost, where no turn does it: the
// skills are not on, or their folder cannot be told.
func (s Station) mendZips(ctx context.Context) {
	release, err := s.lockSkills(ctx, true)
	if err != nil {
		return
	}
	defer release()
	s.mend(ctx)
}

// mend is mendZips with the lock held.
func (s Station) mend(ctx context.Context) {
	if t, err := s.zipsTurn(); err == nil {
		_ = t.Mend(ctx)
	}
}

// skillsLate tells a half when to begin no other skill: the scheduled cycle has
// its time, within its task's, and makes room for a person's command.
func (s Station) skillsLate(ctx context.Context, unattended bool, began, until time.Time) func() bool {
	if !unattended {
		return func() bool { return ctx.Err() != nil }
	}
	if end := began.Add(taskTime); end.Before(until) {
		until = end
	}
	return func() bool {
		asked, _ := reconcile.StopAsked(s.Config().stopPath(), time.Now())
		return asked || ctx.Err() != nil || time.Now().After(until)
	}
}

// Skills tells how every skill of this machine stands, and where they are. It
// writes nothing.
func (s Station) Skills(ctx context.Context) ([]skills.Status, SkillsPlace, error) {
	place, err := s.SkillsPlace()
	if err != nil {
		return nil, place, err
	}
	t, err := s.skillsTurn()
	if err != nil {
		return nil, place, err
	}
	out, err := t.Look(ctx)
	return out, place, err
}

// SetSkills says whether this machine's skills are kept alike with the group's.
func (s Station) SetSkills(ctx context.Context, on bool) error {
	_, machine, err := s.ConfigDeclarations()
	if err != nil {
		return err
	}
	var value json.RawMessage
	if on {
		value = json.RawMessage("true")
	}
	// A half that is at work ends first: once it is said that nothing comes,
	// nothing does.
	release, err := s.lockSkills(ctx, false)
	if err != nil {
		return err
	}
	defer release()
	return s.asPersonLocked(ctx, func(root string) error {
		rel := applyPath(machine)
		return editLocked(root, rel, func(data []byte) ([]byte, error) {
			if data == nil {
				data = []byte("{}")
			}
			return decl.Set(rel, data, skillsSetting, value)
		})
	})
}

// LetGoSkills runs a cycle that deletes on the other machines what is gone from
// here, and sends what changed, however many they are.
func (s Station) LetGoSkills(ctx context.Context) (reconcile.WorkspaceReport, Skilled, error) {
	return s.configSync(ctx, WorkspaceOptions{}, time.Now(), skillsWords{letGo: true})
}

// KeepSkill ends a skill that differs here and in the group, or that waits to
// be let in, by the owner's word: what is here goes to every machine, or what
// the group has comes here. What was here is kept first, as a zip in the folder
// returned.
func (s Station) KeepSkill(ctx context.Context, name string, here bool) (kept string, err error) {
	err = s.skillsWord(ctx, func(t *skills.Turn) error {
		kept = t.Kept
		_, err := t.Keep(ctx, name, here)
		return err
	})
	return kept, err
}

// RestoreSkill brings back a skill that was deleted.
func (s Station) RestoreSkill(ctx context.Context, name string) error {
	return s.skillsWord(ctx, func(t *skills.Turn) error {
		_, err := t.Restore(ctx, name)
		return err
	})
}

// skillsWord does what the owner asked of one skill.
func (s Station) skillsWord(ctx context.Context, do func(*skills.Turn) error) error {
	release, err := s.lockSkills(ctx, false)
	if err != nil {
		return err
	}
	defer release()
	t, err := s.skillsTurn()
	if err != nil {
		return err
	}
	return do(t)
}

// skillsSaid is what was last told of the skills in a notice.
type skillsSaid struct {
	// Until is the time of the last news told.
	Until time.Time `json:"until"`
}

func (s Station) skillsSaidPath() string {
	return filepath.Join(s.Config().syncDir(), "notices-skills.json")
}

// SkillsTold makes the news of the skills until now told.
func (s Station) SkillsTold(now time.Time) error {
	data, err := json.Marshal(skillsSaid{Until: now})
	if err != nil {
		return fmt.Errorf("station: %w", err)
	}
	if err := atomicfile.Replace(s.skillsSaidPath(), data); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	return nil
}

// skillsWait reads what is to be said of the skills: what came of other
// machines since it was last said, what waits for a word, and that the profiles
// read them in two folders.
func (s Station) skillsWait() (add func(*notices.Waiting), remember func() error, err error) {
	on, err := s.SkillsOn()
	if errors.Is(err, ErrNotSetUp) {
		return nil, nil, nil
	}
	if err != nil || !on {
		return nil, nil, err
	}
	var said skillsSaid
	if data, err := atomicfile.ReadFileLimit(s.skillsSaidPath(), maxDeclaration); err == nil {
		_ = json.Unmarshal(data, &said) // told again, at the worst
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("station: %w", err)
	}
	told, err := skills.ToTell(s.skillsMemory())
	if err != nil {
		return nil, nil, fmt.Errorf("station: %w", err)
	}
	_, placeErr := s.SkillsPlace()
	var out notices.Skills
	out.TwoFolders, out.FolderAway = errors.Is(placeErr, ErrTwoFolders), errors.Is(placeErr, ErrFolderAway)
	last := newsSaid(&out, told.News, said.Until)
	toldVersions, brought := s.updatesTold(&out, said.Until)
	if brought.After(last) {
		last = brought
	}
	out.ToKeep, out.ToDelete, out.ToSend, out.ToLetIn = told.Words[skills.ToKeep], told.Words[skills.ToDelete], told.Words[skills.ToSend], told.Words[skills.ToLetIn]
	remember = func() error {
		if err := toldVersions(); err != nil {
			return err
		}
		if !last.After(said.Until) {
			return nil
		}
		return s.SkillsTold(last)
	}
	return func(w *notices.Waiting) { w.Skills = out }, remember, nil
}

// newsSaid puts in out what is to be said of the news after until, and returns
// the time of the last.
func newsSaid(out *notices.Skills, news []skills.News, until time.Time) time.Time {
	last := until
	by := map[string]*[]string{}
	for _, n := range news {
		if !n.At.After(until) {
			continue
		}
		if n.At.After(last) {
			last = n.At
		}
		list := map[skills.Kind]*[]string{skills.Came: &out.Came, skills.Deleted: &out.Deleted, skills.Stays: &out.Back}[n.Kind]
		if n.Runs {
			list = &out.Runs
		}
		if list == nil {
			continue // a change is in the log, and takes the place of nothing
		}
		// One said already is said as it last was, but that one that runs by
		// itself goes on being said as that while it is there.
		if by[n.Name] == &out.Runs && n.Kind != skills.Deleted {
			continue
		}
		if was := by[n.Name]; was != nil {
			*was = slices.DeleteFunc(*was, func(name string) bool { return name == n.Name })
		}
		by[n.Name] = list
		*list = append(*list, n.Name)
	}
	return last
}
