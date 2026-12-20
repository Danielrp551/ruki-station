// Package carried keeps the files that a Claude profile carries, as its CLAUDE.md
// and its agents, alike with those that the config group holds for it (design
// 61). What changed on one side goes to the other, what changed on both waits for
// the owner's word, and nothing is written over or taken away before a copy of it
// is kept. What the group has is asked of the group, and not of its root alone:
// what the root lost is put back there, and nobody's deletion.
package carried

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

const (
	// goneFor is how long a file is to be gone to be taken for deleted: an editor
	// replaces one by taking it away first.
	goneFor = time.Minute
	// manyGone is how many may go at once with no word, while others stay.
	manyGone = 2
)

var (
	// ErrNever reports a profile whose files no person said yes to.
	ErrNever = errors.New("carried: the files of this profile were never said to be kept alike here")
	// ErrBusy reports a profile that another turn is at.
	ErrBusy = errors.New("carried: another turn is at this profile")
	// ErrFolder reports a profile whose folder cannot be listed: nothing is taken
	// for gone.
	ErrFolder = errors.New("carried: the profile's folder cannot be listed")
	// ErrTake reports an answer for what does not wait, or not as it was shown.
	ErrTake = errors.New("carried: what waits is not what that answer was for: look at it again")
	// ErrNotMine reports "mine" for a file that the group would not take, or that
	// is not here to be given.
	ErrNotMine = errors.New("carried: this machine's cannot be given to the group: take the group's, or leave each its own")
	// ErrMarks reports "group" for a text that has both sides in it: it would be
	// read so in every session.
	ErrMarks = errors.New("carried: the group has both texts in one, with its marks: take this machine's, or the other's on that one")
	// ErrState reports what is remembered of a profile, when it does not read.
	ErrState = errors.New("carried: what is remembered of this profile does not read")

	errMoved = errors.New("carried: it changed meanwhile")
)

// Place is a folder of the config root with files of the profile: what is in it
// is below the profile's folder by the same path. Names are the only ones that
// are looked at in either, files or folders.
type Place struct {
	Root  string
	Names []string
}

// Group is the config group as a turn asks it.
type Group interface {
	// Stands says how the files below folder stand, disk being those in the root,
	// by their path below it, with the hash of each, and known what this machine
	// says of some.
	Stands(folder string, disk map[string]string, known map[string]reconcile.Known) (map[string]reconcile.Stand, error)
	// PutBack writes in the root again the last version of a path that is not
	// there.
	PutBack(ctx context.Context, path string) error
}

// Turn brings the files of one profile and the group's together.
type Turn struct {
	// Folder is the profile's, Root the config group's, and Dir where what is
	// remembered is kept, with what was written over or taken away.
	Folder, Root, Dir string
	Places            []Place
	Group             Group
	// Hold has what comes and may have programs run wait for a word.
	Hold bool
	// Holds tells why the group's own scan would hold a file at a path of the root,
	// "" when it would not, and Secret whether a text holds what looks like a
	// credential.
	Holds  func(path string, data []byte) (why string, err error)
	Secret func(text string) bool
	// Locked runs do with the config group's root for itself.
	Locked func(ctx context.Context, do func() error) error
	// Now is the clock, nil for the system's.
	Now func() time.Time
	// at is told each step as it is about to be done: a test stops there.
	at func(step string) error
}

// Answer is the owner's word for what waits: this machine's, the group's, or
// each its own.
type Answer int

// The answers.
const (
	TakeMine Answer = iota + 1
	TakeGroup
	TakeApart
)

// Step is what is to be done of one file, and what became of it.
type Step struct {
	// Path is where the config root has it, or would; Rel where the profile has.
	Path, Rel string
	What      What
	Why       Why
	// Runs tells that what comes may have programs run, and Secret that what is
	// here holds what looks like a credential. Beside are how many other versions
	// of it are beside it in the group.
	Runs, Secret bool
	Beside       int
	// Here and There tell which side has it.
	Here, There bool
	// Code names what waits, for the answer, and Detail says more of why.
	Code, Detail string
	// Did tells that it was done, Err why not, and Kept where what was written
	// over or taken away is.
	Did  bool
	Err  error
	Kept string

	live, group *file
	copies      []*file
	entry       *entry
	// answered tells that it is the owner's word, and unknown that the group has
	// no version of it to put back.
	answered, unknown bool
}

// Takes tells whether an answer can be given for it: for what waits, and to end
// what was answered before.
func (s Step) Takes() bool { return s.What == Wait || s.Why == KeptApart || s.Why == Copy }

// Result is what a turn found and did: every file that is not alike already.
type Result struct {
	Steps []Step
	// Alike are how many were alike, and known to be.
	Alike int
	// More tells that the time ended before the steps did.
	More bool
}

func (t Turn) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

func (t Turn) step(name string) error {
	if t.at == nil {
		return nil
	}
	return t.at(name)
}

func (t Turn) lock() (*lockfile.Lock, error) {
	if err := os.MkdirAll(t.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("carried: %w", err)
	}
	l, err := lockfile.Acquire(filepath.Join(t.Dir, LockFile))
	if errors.Is(err, lockfile.ErrHeld) {
		return nil, ErrBusy
	}
	if err != nil {
		return nil, fmt.Errorf("carried: %w", err)
	}
	return l, nil
}

// place is what one place holds on both sides, and how the group says that it
// stands, all by the folded path below it.
type place struct {
	Place
	live, group tree
	stands      map[string]reconcile.Stand
	// spelt are the paths as the group has them.
	spelt map[string]string
}

// read reads a place's side of the group: with the root for itself.
func (t Turn) read(st *state, p Place) (place, error) {
	out := place{Place: p, stands: map[string]reconcile.Stand{}, spelt: map[string]string{}}
	from := filepath.Join(t.Root, filepath.FromSlash(p.Root))
	out.group = readNames(from, p.Names, t.now())
	if err := out.group.readCopies(from, p.Names, t.now()); err != nil {
		return out, err
	}
	disk, known := map[string]string{}, map[string]reconcile.Known{}
	for key, f := range out.group.files {
		path := p.Root + "/" + f.rel
		disk[path], out.spelt[key] = f.sum, f.rel
	}
	tell := func(path string) {
		if e := st.Files[workspace.Fold(path)]; e != nil {
			alike := e.Base
			if e.Sending != "" {
				alike = e.Sending
			}
			known[path] = reconcile.Known{Alike: alike, Deleting: e.Deleting}
		}
	}
	for path := range disk {
		tell(path)
	}
	// Once to learn how the group spells those that the root has not.
	all, err := t.Group.Stands(p.Root, disk, nil)
	if err != nil {
		return out, err
	}
	// A folder of other capitals on this disk is the one that the group has.
	spelt := map[string]string{}
	for path, stand := range all {
		if _, there := disk[path]; !there && stand.Taken == reconcile.TakenFile {
			spelt[workspace.Fold(path)] = path
		}
	}
	for path, sum := range maps.Clone(disk) {
		if as := spelt[workspace.Fold(path)]; as != "" && all[path].Taken != reconcile.TakenFile {
			delete(disk, path)
			disk[as] = sum
		}
	}
	for path := range all {
		tell(path)
	}
	if all, err = t.Group.Stands(p.Root, disk, known); err != nil {
		return out, err
	}
	for _, path := range slices.Sorted(maps.Keys(all)) {
		rel, ok := strings.CutPrefix(path, p.Root+"/")
		if _, isCopy := workspace.CopyOf(path); !ok || isCopy || !p.named(rel) {
			continue
		}
		key, stand := workspace.Fold(rel), all[path]
		_, there := disk[path]
		// Of two names that are one here, the one that the group has a file by.
		if was, had := out.stands[key]; had && !there && (stand.Taken != reconcile.TakenFile || out.spelt[key] != "" && was.Taken == reconcile.TakenFile) {
			continue
		}
		out.stands[key], out.spelt[key] = stand, rel
	}
	return out, nil
}

// named tells whether rel is, or is below, one of the names of the place, and no
// litter.
func (p Place) named(rel string) bool {
	steps := strings.Split(rel, "/")
	first := steps[0]
	return !slices.ContainsFunc(steps, litter) && slices.ContainsFunc(p.Names, func(n string) bool { return workspace.Fold(n) == workspace.Fold(first) })
}

// look tells what is to be done of each file.
func (t Turn) look(ctx context.Context, st *state) (Result, error) {
	var out Result
	if _, err := os.ReadDir(t.Folder); err != nil {
		return out, errors.Join(ErrFolder, err)
	}
	places := make([]place, len(t.Places))
	if err := t.Locked(ctx, func() (err error) {
		for i, p := range t.Places {
			if places[i], err = t.read(st, p); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return out, err
	}
	known := 0
	for _, p := range places {
		p.live = readNames(t.Folder, p.Names, t.now())
		prefix := workspace.Fold(p.Root) + "/"
		for _, key := range p.keys(st, prefix) {
			s, err := t.judge(st, p, key)
			if err != nil {
				return out, err
			}
			if e := s.entry; e.Base+e.Sending != "" && len(e.Deleting) == 0 && !e.Apart {
				known++
			}
			if s.What == Nothing {
				if s.live != nil {
					out.Alike++
				}
				continue
			}
			s.Code = sumOf([]byte(s.Path + "\x00" + s.pair()))[:8]
			out.Steps = append(out.Steps, s)
		}
	}
	many(&out, known)
	return out, nil
}

// keys are the files that either side, the group or the memory has something of.
func (p place) keys(st *state, prefix string) []string {
	keys := map[string]bool{}
	for _, side := range []tree{p.live, p.group} {
		for key := range side.files {
			keys[key] = true
		}
		for key := range side.left {
			keys[key] = true
		}
	}
	for key := range p.group.copies {
		keys[key] = true
	}
	for key := range p.stands {
		keys[key] = true
	}
	for key := range st.Files {
		if rel, ok := strings.CutPrefix(key, prefix); ok {
			keys[rel] = true
		}
	}
	return slices.Sorted(maps.Keys(keys))
}

// judge says what becomes of one file, and takes in what the group says of what
// this machine sent it.
func (t Turn) judge(st *state, p place, key string) (Step, error) {
	s := Step{live: p.live.files[key], group: p.group.files[key], copies: p.group.copies[key], entry: st.of(workspace.Fold(p.Root) + "/" + key)}
	s.Rel = key
	switch {
	case p.spelt[key] != "": // the group's way to spell it, where it has one
		s.Rel = p.spelt[key]
	case s.live != nil:
		s.Rel = s.live.rel
	case len(s.copies) > 0:
		s.Rel, _ = copyOf(s.copies[0].rel)
	}
	s.Path = p.Root + "/" + s.Rel
	s.Here, s.There, s.Beside = s.live != nil, s.group != nil, len(s.copies)
	for _, side := range []tree{p.group, p.live} {
		if why := side.leftAt(key); why != "" {
			s.What, s.Why = Leave, why
		}
	}
	if s.What == Leave {
		return s, nil
	}
	stand, ok := p.stands[key]
	if !ok {
		stand.Settled = s.group == nil
	}
	s.unknown = stand.Taken != reconcile.TakenFile
	base, what, why := settle(s.entry, stand, s.live, s.group)
	if what != Nothing {
		s.What, s.Why = what, why
		return s, nil
	}
	s.What = decide(s.live.digest(), s.group.digest(), base)
	if s.What == Wait {
		s.Why = Both
	}
	if s.What == Nothing && len(s.copies) > 0 {
		s.What, s.Why = Leave, Copy
	}
	e := s.entry
	if s.live != nil {
		e.Gone = time.Time{}
	}
	if s.What != Drop && s.What != Remove {
		e.Asked = ""
	}
	if e.Apart {
		s.What, s.Why = Leave, KeptApart
		if s.live == nil && s.group == nil {
			s.What, s.Why = Forget, ""
		}
		return s, nil
	}
	err := t.guard(&s, stand.Overruled)
	return s, err
}

// settle tells what both sides had the last time, as the group stands now, or
// what else is to be done first.
func settle(e *entry, stand reconcile.Stand, live, group *file) (base string, what What, why Why) {
	switch {
	case stand.Settled:
		base = e.Base
		if e.Sending != "" && group.digest() != e.Over {
			// The group took it, as it was or joined with another's. Where it has what
			// it had before, it never did: the root lost it on its way.
			base = e.Sending
		}
		if stand.Taken == reconcile.TakenNever || len(e.Deleting) > 0 && stand.Taken == reconcile.TakenGone {
			// Another group's, or never sent; or deleted, as this machine did: a file
			// that is here again is another.
			base = ""
		}
		e.Base, e.Sending, e.Over, e.Deleting = base, "", "", nil
		return base, Nothing, ""
	case group != nil && group.sum == e.Sending:
		return e.Sending, Nothing, "" // this machine's, still to be sent
	case group == nil && stand.Deleting:
		if live == nil {
			return "", Later, OnItsWay
		}
		return "", Nothing, "" // made again
	case group == nil:
		return "", PutBack, Lost
	case !isText(group.data), len(group.data) == 0:
		return "", PutBack, Lost // damaged there, and so never published
	}
	return "", Later, Unsent // a person's change of the root
}

// guard holds what is not to be done now, or not with no word.
func (t Turn) guard(s *Step, overruled bool) error {
	wait := func(why Why) { s.What, s.Why = Wait, why }
	e := s.entry
	if s.live != nil && t.Secret != nil {
		s.Secret = t.Secret(string(s.live.data))
	}
	if s.group != nil {
		s.Runs = runs(s.Rel, s.group.data)
	}
	hollow := func(f, other *file) bool {
		return f != nil && (!isText(f.data) || len(f.data) == 0 && (other != nil && len(other.data) > 0 || e.Base != "" && e.Base != f.sum))
	}
	if s.What == Write && overruled && s.live != nil {
		// What is here went to the group, and another machine's change, made before
		// it saw this one, was kept over it.
		wait(Both)
	}
	switch s.What {
	case Publish, Write, Wait, Remember:
		switch {
		case hollow(s.live, s.group) || hollow(s.group, s.live):
			wait(Damaged)
			if e.Base == "" && (s.live == nil || s.group == nil) {
				s.What, s.Why = Leave, NoText // it was never one
			}
		case s.What == Wait && s.group != nil && inConflict(s.group.data), s.What == Write && inConflict(s.group.data):
			wait(InConflict)
		}
	case Remove:
		if e.Asked != "" {
			wait(e.Asked)
		}
	case Drop:
		if now := t.now(); e.Gone.IsZero() || e.Gone.After(now) {
			e.Gone = now
		}
		switch {
		case e.Asked != "":
			wait(e.Asked)
		case t.now().Sub(e.Gone) < goneFor:
			s.What, s.Why = Later, JustGone
		}
	default:
	}
	switch s.What {
	case Publish:
		refused, err := t.refuses(*s)
		switch {
		case err != nil:
			return err
		case refused != "":
			wait(Refused)
			s.Detail = refused
		case s.Secret:
			wait(Secret)
		}
	case Write:
		if t.Hold && s.Runs {
			wait(Arrived)
		}
	default:
	}
	if s.live != nil && s.live.young && (s.What == Publish || s.What == Write || s.What == Remove) {
		s.What, s.Why = Later, BeingWritten
	}
	return nil
}

func (t Turn) refuses(s Step) (why string, err error) {
	if t.Holds == nil {
		return "", nil
	}
	return t.Holds(s.Path, s.live.data)
}

// pair names what both sides have of a file.
func (s Step) pair() string { return s.live.digest() + " " + s.group.digest() }

// many holds back what is too much at once to be somebody's doing: known is how
// many were alike.
func many(r *Result, known int) {
	for what, why := range map[What]Why{Drop: ManyGone, Remove: ManyWent} {
		is := func(s Step) bool { return s.What == what || s.Why == why || what == Drop && s.Why == JustGone }
		n := 0
		for _, s := range r.Steps {
			if is(s) {
				n++
			}
		}
		if n <= manyGone && n < known {
			continue
		}
		for i := range r.Steps {
			if r.Steps[i].What == what {
				r.Steps[i].What, r.Steps[i].Why = Wait, why
			}
		}
	}
}

// Preview says what a turn would do, and changes nothing.
func (t Turn) Preview(ctx context.Context) (Result, error) {
	st, err := load(t.statePath())
	if err != nil {
		return Result{}, err
	}
	return t.look(ctx, &st)
}

// Options are what a turn is asked beside its own.
type Options struct {
	// Yes is a person's word that this profile's files are to be kept alike.
	Yes bool
	// Take are the answers, by the code of what each is for.
	Take map[string]Answer
}

// Run does what there is to do. An error of one file is said in its step, and the
// others go on.
func (t Turn) Run(ctx context.Context, o Options) (Result, error) {
	l, err := t.lock()
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = l.Release() }()
	st, err := load(t.statePath())
	if err != nil {
		return Result{}, err
	}
	if st.Yes.IsZero() {
		if !o.Yes {
			return Result{}, ErrNever
		}
		st.Yes = t.now()
	}
	out, err := t.look(ctx, &st)
	if err != nil {
		return out, err
	}
	if err := t.take(&out, o.Take); err != nil {
		return out, err
	}
	for _, s := range out.Steps {
		if s.Why == ManyGone || s.Why == ManyWent {
			s.entry.Asked = s.Why
		}
	}
	if err := t.save(st); err != nil {
		return out, err
	}
	for i := range out.Steps {
		if ctx.Err() != nil {
			out.More = true
			break
		}
		if err := t.do(ctx, &st, &out.Steps[i]); err != nil {
			return out, err
		}
	}
	if !out.More && !slices.ContainsFunc(out.Steps, func(s Step) bool { return s.Err != nil }) {
		st.Ended = t.now()
	}
	return out, t.save(st)
}

// take puts the answers in the place of what waits for them.
func (t Turn) take(r *Result, take map[string]Answer) error {
	for code, a := range take {
		i := slices.IndexFunc(r.Steps, func(s Step) bool { return s.Code == code && s.Takes() })
		if i < 0 {
			return ErrTake
		}
		s := &r.Steps[i]
		switch {
		case a == TakeApart:
			s.What, s.entry.Apart, s.entry.Asked, s.entry.Gone = Leave, true, "", time.Time{}
			s.Why = KeptApart
			continue
		case s.Why == Copy: // the file is alike: the other versions go
			s.What, s.Why, s.answered = Remember, "", true
			continue
		case a == TakeMine && s.live == nil:
			if s.Why != ManyGone {
				return ErrNotMine // it would delete it on every machine
			}
			s.What = Drop
		case a == TakeMine:
			refused, err := t.refuses(*s)
			if err != nil {
				return err
			}
			if refused != "" || !isText(s.live.data) {
				return ErrNotMine
			}
			s.What = Publish
		case s.group != nil && inConflict(s.group.data):
			return ErrMarks
		case s.group == nil:
			s.What = Remove
		default:
			s.What = Write
		}
		s.Why, s.answered = "", true
	}
	return nil
}

// do does one step, and remembers it: cut anywhere, the next turn finds both
// sides alike, or as they were.
func (t Turn) do(ctx context.Context, st *state, s *Step) error {
	e := s.entry
	if s.What != Remember && s.What != Forget {
		if err := t.step(s.Path); err != nil {
			return err
		}
	}
	switch s.What {
	case Remember, Forget:
	case Publish:
		full := filepath.Join(t.Root, filepath.FromSlash(s.Path))
		if s.group != nil {
			full = s.group.full
		}
		s.Err = t.Locked(ctx, func() error { return put(full, s.live.data, s.group) })
	case Drop:
		e.Deleting = []string{s.group.sum}
		if e.Over != "" {
			e.Deleting = append(e.Deleting, e.Over) // what the group has still
		}
		if err := t.save(*st); err != nil {
			return err
		}
		if err := t.step("noted " + s.Path); err != nil {
			return err
		}
		s.Err = t.Locked(ctx, func() error { return t.takeAway(s, s.group) })
	case Write:
		if s.Err = t.keep(s, s.live); s.Err == nil {
			s.Err = put(t.here(*s), s.group.data, s.live)
		}
	case Remove:
		s.Err = t.takeAway(s, s.live)
	case PutBack:
		if s.group != nil { // damaged there: the group's goes in its place
			s.Err = t.Locked(ctx, func() error { return t.takeAway(s, s.group) })
		}
		if s.Err == nil && !s.unknown {
			s.Err = t.Group.PutBack(ctx, s.Path)
		}
	default:
		return nil
	}
	if s.Did = s.Err == nil; !s.Did {
		return nil
	}
	if err := t.step("did " + s.Path); err != nil {
		return err
	}
	switch s.What {
	case Publish:
		if e.Sending == "" {
			e.Over = s.group.digest()
		}
		e.Sending, e.Deleting = s.live.sum, nil
	case Write, Remember:
		if has := s.group.digest(); has != "" && has != e.Sending {
			e.Base = has
		}
	case Remove, Forget:
		*e = entry{}
	default:
	}
	if s.What != PutBack {
		e.Asked, e.Apart = "", false
	}
	if s.What != Drop {
		e.Gone = time.Time{}
	}
	st.tell(t.now(), *s)
	if err := t.save(*st); err != nil {
		return err
	}
	if s.answered && len(s.copies) > 0 {
		// What was to be chosen between is chosen.
		s.Err = t.Locked(ctx, func() error {
			for _, c := range s.copies {
				if err := t.takeAway(s, c); err != nil {
					return err
				}
			}
			return nil
		})
	}
	return nil
}

// here is where the profile has the file of s, or will.
func (t Turn) here(s Step) string {
	if s.live != nil {
		return s.live.full
	}
	return filepath.Join(t.Folder, filepath.FromSlash(s.Rel))
}

// same tells, by an error, that the file at full is not was any more.
func same(full string, was *file) error {
	info, err := os.Lstat(full)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if was != nil {
			return errMoved
		}
		return nil
	case err != nil:
		return fmt.Errorf("carried: %w", err)
	case was == nil || !info.Mode().IsRegular():
		return errMoved
	}
	data, err := atomicfile.ReadFileLimit(full, MaxFile)
	if err != nil {
		return fmt.Errorf("carried: %w", err)
	}
	if sumOf(data) != was.sum {
		return errMoved
	}
	return nil
}

// put writes data at full, where was is now.
func put(full string, data []byte, was *file) error {
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return fmt.Errorf("carried: %w", err)
	}
	p, err := atomicfile.Prepare(full, data)
	if err != nil {
		return fmt.Errorf("carried: %w", err)
	}
	return p.CommitIf(func() error { return same(full, was) })
}

// takeAway keeps a copy of was, and deletes it from where it is.
func (t Turn) takeAway(s *Step, was *file) error {
	if err := t.keep(s, was); err != nil {
		return err
	}
	if err := same(was.full, was); err != nil {
		return err
	}
	if err := os.Remove(was.full); err != nil {
		return fmt.Errorf("carried: %w", err)
	}
	return nil
}

// keep puts a copy of f where nothing is deleted by itself, nil for none.
func (t Turn) keep(s *Step, f *file) error {
	if f == nil {
		return nil
	}
	full := filepath.Join(t.Dir, "files-aside", t.now().UTC().Format("20060102T150405.000000000Z"), filepath.FromSlash(f.rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return fmt.Errorf("carried: %w", err)
	}
	if err := atomicfile.CreateNew(full, f.data); errors.Is(err, fs.ErrExist) {
		if err := same(full, f); err != nil {
			return err
		}
	} else if err != nil {
		return fmt.Errorf("carried: %w", err)
	}
	s.Kept = full
	return nil
}

// Mend puts back in the root, of the files that a profile carries, those of lost
// that it has not, or has as no text, though the group has them: on any machine,
// with a yes to their profile or not. A person's change of one there stays.
func (t Turn) Mend(ctx context.Context, lost []string) error {
	var bad error
	for _, p := range lost {
		if !Is(p) {
			continue
		}
		f := &file{rel: p, full: filepath.Join(t.Root, filepath.FromSlash(p))}
		disk := map[string]string{}
		data, err := atomicfile.ReadFileLimit(f.full, MaxFile)
		switch {
		case err == nil:
			f.data, f.sum = data, sumOf(data)
			disk[p] = f.sum
		case !errors.Is(err, fs.ErrNotExist):
			bad = errors.Join(bad, fmt.Errorf("carried: %w", err))
			continue
		}
		stands, err := t.Group.Stands(path.Dir(p), disk, nil)
		if err != nil {
			return errors.Join(bad, err)
		}
		if stand := stands[p]; stand.Settled || stand.Taken != reconcile.TakenFile || len(data) > 0 && isText(data) {
			continue
		}
		if len(disk) > 0 {
			if err := t.Locked(ctx, func() error { return t.takeAway(&Step{Path: p}, f) }); err != nil {
				bad = errors.Join(bad, err)
				continue
			}
		}
		bad = errors.Join(bad, t.Group.PutBack(ctx, p))
	}
	return bad
}
