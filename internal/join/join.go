// Package join makes a folder that a Claude Code profile has of its own one with
// the folder that the machine's other profiles share: what the shared one lacks
// is linked into it, the profile's is moved aside whole, and a link takes its
// place (design 58, B6). Nothing in the shared folder is ever written over, and
// nothing is deleted.
package join

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/link"
)

// Folder is a folder of one profile, and the machine's store of it.
type Folder struct {
	Profile string `json:"profile"`
	// Name is the folder's (file-history...), Path where the profile has it, and
	// Store the folder that the others share.
	Name  string `json:"name"`
	Path  string `json:"path"`
	Store string `json:"store"`
}

// Joined is a folder that was joined, as it is remembered: what goes back goes by
// it.
type Joined struct {
	Folder
	// Aside are where the profile's own was moved, the first one first: more than
	// one when a session made it again meanwhile.
	Aside []string  `json:"aside"`
	At    time.Time `json:"at,omitzero"`
	// Apart are the files of other content that stayed there, by session.
	Apart map[string]int `json:"apart,omitempty"`
	// Back is set in a mark of one that is being put back as it was.
	Back bool `json:"back,omitempty"`
}

// Outcome is what joining a folder did, or would do.
type Outcome struct {
	Folder
	// Linked are the files that the store lacked, and Met those that it had, the
	// same.
	Linked, Met int
	// Apart are the files of one name and other content, by the first folder
	// that they are in: they stay in the one moved aside.
	Apart map[string]int
	// Idle are the sessions with no conversation left, whose files stay aside
	// too, and Skipped the links and other things that are no files.
	Idle, Skipped int
	// Aside are where the profile's own is; of one put back, what stays beside.
	Aside []string
	// Back tells that it was put back, and not joined: a run before was cut at it.
	Back bool
}

// errors of a joining.
var (
	// ErrRunning reports that Claude Code runs, or that it cannot be told.
	ErrRunning = errors.New("join: Claude Code runs, or it is not known whether it does")
	// ErrUse reports a folder that something has open: Windows moves none.
	ErrUse = errors.New("join: something has the folder open")
	// ErrGone reports a folder that was moved aside, and is not there any more:
	// there is none to put back.
	ErrGone = errors.New("join: the folder that was moved aside is not there")
	// ErrMark reports a mark that does not read: what was under way is not known,
	// so nothing is begun.
	ErrMark = errors.New("join: what was under way does not read")
)

// Joiner joins folders on this machine.
type Joiner struct {
	// Dir is where what is under way, and what was joined, are kept: a folder of
	// this program's own.
	Dir string
	// None tells whether no Claude Code runs: not known is not none.
	None func() bool
	// Talks tells whether a session has its conversation still, by its id.
	Talks func(session string) bool
	// Now is the clock's, nil for the system's.
	Now func() time.Time
	// at is told each step as it is about to be done: a test stops there.
	at func(step string) error
}

const (
	markFile   = "joining.json"
	joinedFile = "joined.json"
	maxFile    = 1 << 20
	// passes are how many times a folder that a session goes on making again is
	// joined in one run.
	passes = 5
)

// bySession are the folders whose first level is a session's id: one that has no
// conversation left serves nobody.
var bySession = []string{"file-history", "session-env"}

func (j Joiner) now() time.Time {
	if j.Now != nil {
		return j.Now()
	}
	return time.Now()
}

func (j Joiner) step(name string) error {
	if j.at == nil {
		return nil
	}
	return j.at(name)
}

// Preview tells what joining the folders would do, one after the other, and does
// nothing: what an earlier one brings is in the store for the later ones.
func (j Joiner) Preview(ctx context.Context, folders []Folder) ([]Outcome, error) {
	var all []Outcome
	brought := map[string]string{}
	for _, f := range folders {
		out := Outcome{Folder: f, Apart: map[string]int{}}
		if err := j.bring(ctx, f, f.Path, &out, brought); err != nil {
			return all, err
		}
		all = append(all, out)
	}
	return all, nil
}

// Join makes f's folder one with the store. A stop at any step leaves a mark, and
// the next Resume ends it. ErrRunning and ErrUse leave the folder as it was, with
// what the store lacked linked into it: the same files, which harm nothing.
func (j Joiner) Join(ctx context.Context, f Folder) (Outcome, error) {
	if err := j.free(); err != nil {
		return Outcome{Folder: f}, err
	}
	return j.join(ctx, Joined{Folder: f})
}

// free tells that nothing is under way.
func (j Joiner) free() error {
	pending, err := j.pending()
	if err == nil && pending != nil {
		err = fmt.Errorf("join: %s of %s is under way still", pending.Name, pending.Profile)
	}
	return err
}

// Resume ends what a run before left under way, nil when there is nothing.
func (j Joiner) Resume(ctx context.Context) (*Outcome, error) {
	pending, err := j.pending()
	if err != nil || pending == nil {
		return nil, err
	}
	out := Outcome{Folder: pending.Folder, Back: pending.Back}
	if pending.Back {
		out.Aside, err = j.back(ctx, *pending)
	} else {
		out, err = j.join(ctx, *pending)
	}
	return &out, err
}

// Back puts a folder that was joined back as the profile had it: the link goes
// and the first one moved aside takes its place, with what the later ones have
// that it lacks. What was written since is in the store, and stays there. One
// that the profile lacked is left with none. left are the later ones, which stay
// beside, each with what it has of its own.
func (j Joiner) Back(ctx context.Context, profile, name string) (left []string, err error) {
	if err := j.free(); err != nil {
		return nil, err
	}
	all, err := j.Done()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(all, func(d Joined) bool { return d.Profile == profile && d.Name == name })
	if i < 0 {
		return nil, fmt.Errorf("join: %s of %s was not joined here", name, profile)
	}
	m := all[i]
	if len(m.Aside) > 0 {
		if _, err := os.Lstat(m.Aside[0]); err != nil {
			return nil, fmt.Errorf("%w: %s", ErrGone, m.Aside[0]) // the link stays
		}
	}
	// Before the mark, as all would wait for it: a link made again by hand.
	if _, is := link.Read(m.Path); is && !same(m.Path, m.Store) {
		return nil, fmt.Errorf("join: %s leads elsewhere than to %s", m.Path, m.Store)
	}
	if j.None == nil || !j.None() {
		return nil, ErrRunning
	}
	m.Back = true
	if err := j.keep(markFile, m); err != nil {
		return nil, err
	}
	return j.back(ctx, m)
}

// Under tells whether a run before left something under way.
func (j Joiner) Under() (bool, error) {
	pending, err := j.pending()
	return pending != nil, err
}

// back goes on from wherever a run before left it: each step looks at what there
// is.
func (j Joiner) back(ctx context.Context, m Joined) (left []string, err error) {
	if j.None == nil || !j.None() {
		return nil, ErrRunning
	}
	if err := j.step("unlink"); err != nil {
		return nil, err
	}
	if _, is := link.Read(m.Path); is {
		if !same(m.Path, m.Store) {
			return nil, fmt.Errorf("join: %s leads elsewhere than to %s", m.Path, m.Store)
		}
		// The link alone: what it leads to is never entered.
		if err := os.Remove(m.Path); err != nil {
			return nil, fmt.Errorf("join: %w", err)
		}
	}
	if err := j.step("put back"); err != nil {
		return nil, err
	}
	if len(m.Aside) > 0 {
		_, there := os.Lstat(m.Path)
		_, moved := os.Lstat(m.Aside[0])
		if moved == nil && there == nil {
			// A session made it again: it goes aside with the others, and what it
			// has that the first lacks is brought.
			again, err := j.name(m)
			if err != nil {
				return nil, err
			}
			m.Aside = append(m.Aside, again)
			if err := j.keep(markFile, m); err != nil {
				return nil, err
			}
			if err := os.Rename(m.Path, again); err != nil {
				return nil, errors.Join(fmt.Errorf("%w: %w", ErrUse, err), j.forgetName(&m, again))
			}
		}
		switch {
		case moved == nil:
			if err := os.Rename(m.Aside[0], m.Path); err != nil {
				// Nothing happened: the link again, and no mark, or all would wait
				// for this.
				return nil, errors.Join(fmt.Errorf("%w: %w", ErrUse, err), j.linkAgain(m))
			}
		case there != nil:
			// Taken away meanwhile: there is nothing to go on with.
			return nil, errors.Join(fmt.Errorf("%w: %s", ErrGone, m.Aside[0]), j.linkAgain(m))
		}
		for _, later := range m.Aside[1:] {
			if _, err := os.Lstat(later); errors.Is(err, fs.ErrNotExist) {
				continue // marked and never moved, or its owner's doing
			}
			left = append(left, later)
			whole := j
			whole.Talks = nil
			to := Folder{Profile: m.Profile, Name: m.Name, Path: later, Store: m.Path}
			if err := whole.bring(ctx, to, later, &Outcome{Apart: map[string]int{}}, nil); err != nil {
				return nil, err
			}
		}
	}
	if err := j.step("end back"); err != nil {
		return nil, err
	}
	all, err := j.Done()
	if err != nil {
		return nil, err
	}
	all = slices.DeleteFunc(all, func(d Joined) bool { return d.Profile == m.Profile && d.Name == m.Name })
	if err := j.keep(joinedFile, all); err != nil {
		return nil, err
	}
	return left, j.unmark()
}

// linkAgain leaves the profile with the link to the store, as before a way back,
// and nothing under way.
func (j Joiner) linkAgain(m Joined) error {
	if _, err := os.Lstat(m.Path); errors.Is(err, fs.ErrNotExist) {
		if err := link.Dir(m.Path, m.Store); err != nil {
			return fmt.Errorf("join: %w", err)
		}
	}
	// What was moved aside meanwhile is remembered with the others.
	m.Back = false
	return j.end(m, &Outcome{Apart: m.Apart})
}

// join goes on from m, which says what was moved already.
func (j Joiner) join(ctx context.Context, m Joined) (Outcome, error) {
	out := Outcome{Folder: m.Folder, Apart: map[string]int{}}
	// One that was marked and not moved yet is no more than a name.
	m.Aside = slices.DeleteFunc(m.Aside, func(aside string) bool {
		_, err := os.Lstat(aside)
		return errors.Is(err, fs.ErrNotExist)
	})
	// What was moved before, with what a session wrote in it between its linking
	// and its move.
	for _, aside := range m.Aside {
		if err := j.bring(ctx, m.Folder, aside, &out, nil); err != nil {
			return out, err
		}
	}
	for range passes {
		done, err := j.linked(m.Folder)
		if err != nil {
			return out, err
		}
		if done {
			err := j.end(m, &out)
			return out, err
		}
		if err := j.once(ctx, &m, &out); err != nil {
			return out, err
		}
	}
	return out, fmt.Errorf("%w: it was made again each time", ErrUse)
}

// linked tells whether the folder leads to the store, making the link where
// there is nothing.
func (j Joiner) linked(f Folder) (bool, error) {
	info, err := os.Lstat(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		if err := j.step("link"); err != nil {
			return false, err
		}
		if err := link.Dir(f.Path, f.Store); err != nil {
			if _, there := os.Lstat(f.Path); there == nil {
				return false, nil // a session made it meanwhile: once more
			}
			return false, fmt.Errorf("join: %w", err)
		}
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("join: %w", err)
	}
	if _, is := link.Read(f.Path); is {
		if !same(f.Path, f.Store) {
			return false, fmt.Errorf("join: %s leads elsewhere than to %s", f.Path, f.Store)
		}
		return true, nil
	}
	if !info.IsDir() {
		return false, fmt.Errorf("join: %s is no folder", f.Path)
	}
	if same(f.Path, f.Store) {
		return false, fmt.Errorf("join: %s is the store itself", f.Path)
	}
	return false, nil
}

// once brings what the folder at f.Path has to the store and moves it aside.
func (j Joiner) once(ctx context.Context, m *Joined, out *Outcome) error {
	if j.None == nil || !j.None() {
		return ErrRunning
	}
	if err := j.step("bring"); err != nil {
		return err
	}
	first := Outcome{Apart: map[string]int{}}
	if err := j.bring(ctx, m.Folder, m.Path, &first, nil); err != nil {
		return err
	}
	aside, err := j.name(*m)
	if err != nil {
		return err
	}
	// The mark first: a folder that is moved and known to nobody is lost.
	m.Aside = append(m.Aside, aside)
	if err := j.keep(markFile, m); err != nil {
		return err
	}
	// One may have begun while thousands of files were linked.
	if !j.None() {
		return j.forget(m, aside, ErrRunning)
	}
	if err := j.step("move"); err != nil {
		return err
	}
	// A link moved aside would be taken for the profile's own folder, and leads to
	// the store.
	if _, is := link.Read(m.Path); is {
		return j.forget(m, aside, fmt.Errorf("%w: it is a link now", ErrUse))
	}
	if err := os.Rename(m.Path, aside); err != nil {
		return j.forget(m, aside, fmt.Errorf("%w: %w", ErrUse, err))
	}
	if err := j.step("moved"); err != nil {
		return err
	}
	// Again, for what was written while the rest was linked: it says the whole,
	// with what was linked just now as met.
	before := out.Met
	if err := j.bring(ctx, m.Folder, aside, out, nil); err != nil {
		return err
	}
	out.Linked += first.Linked
	out.Met = max(before, out.Met-first.Linked)
	return nil
}

// forget takes back the mark of a move that was not done, for why.
func (j Joiner) forget(m *Joined, aside string, why error) error {
	return errors.Join(why, j.forgetName(m, aside))
}

func (j Joiner) forgetName(m *Joined, aside string) error {
	m.Aside = slices.DeleteFunc(m.Aside, func(a string) bool { return a == aside })
	if len(m.Aside) == 0 {
		return j.unmark()
	}
	return j.keep(markFile, m)
}

// name is where the folder goes: beside it, so that it is moved and never copied,
// under a name that nothing has.
func (j Joiner) name(m Joined) (string, error) {
	stamp := j.now().UTC().Format("20060102T150405Z")
	for n := 1; n < 100; n++ {
		to := fmt.Sprintf("%s.apart-%s", m.Path, stamp)
		if n > 1 {
			to += fmt.Sprintf("-%d", n)
		}
		if _, err := os.Lstat(to); errors.Is(err, fs.ErrNotExist) {
			return to, nil
		} else if err != nil {
			return "", fmt.Errorf("join: %w", err)
		}
	}
	return "", fmt.Errorf("join: no name is free beside %s", m.Path)
}

// end remembers m as joined and takes the mark away.
func (j Joiner) end(m Joined, out *Outcome) error {
	out.Aside = m.Aside
	if err := j.step("end"); err != nil {
		return err
	}
	all, err := j.Done()
	if err != nil {
		return err
	}
	m.At, m.Apart = j.now(), out.Apart
	all = slices.DeleteFunc(all, func(d Joined) bool { return d.Profile == m.Profile && d.Name == m.Name && len(d.Aside) == 0 })
	if i := slices.IndexFunc(all, func(d Joined) bool { return d.Profile == m.Profile && d.Name == m.Name }); i >= 0 {
		for _, a := range m.Aside {
			if !slices.Contains(all[i].Aside, a) {
				all[i].Aside = append(all[i].Aside, a)
			}
		}
		all[i].At, all[i].Apart = m.At, m.Apart
	} else {
		all = append(all, m)
	}
	if err := j.keep(joinedFile, all); err != nil {
		return err
	}
	return j.unmark()
}

// bring links into the store what it lacks of the folder at from. With would it
// only counts, and puts there what it would bring, by where it would be: would has
// what others before it would have brought.
func (j Joiner) bring(ctx context.Context, f Folder, from string, out *Outcome, would map[string]string) error {
	sessions := slices.Contains(bySession, f.Name) && j.Talks != nil
	idle := map[string]bool{}
	silent := func(session string) bool {
		is, known := idle[session]
		if !known {
			is = !j.Talks(session)
			idle[session] = is
		}
		return is
	}
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, err := filepath.Rel(from, path)
		if err != nil || rel == "." {
			return err
		}
		top, _, below := strings.Cut(filepath.ToSlash(rel), "/")
		switch {
		case sessions && (d.IsDir() || below) && silent(top):
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		case d.IsDir():
			// What the store has under the name of a folder, and is none, stays, and
			// the folder with all that it has stays aside: a link there is never
			// followed.
			if there, err := os.Lstat(filepath.Join(f.Store, rel)); err == nil && !there.IsDir() {
				out.Apart[top]++
				return fs.SkipDir
			}
			return nil
		case !d.Type().IsRegular():
			out.Skipped++
			return nil
		}
		to := filepath.Join(f.Store, rel)
		with := to
		if as, is := would[to]; is {
			with = as
		}
		met, other, err := compare(path, with)
		switch {
		case err != nil:
			return err
		case other:
			if !below {
				top = ""
			}
			out.Apart[top]++
			return nil
		case met:
			out.Met++
			return nil
		}
		if would != nil {
			would[to] = path
		} else if err := linkInto(path, to); errors.Is(err, fs.ErrExist) {
			return nil // another got there first: the next run compares them
		} else if err != nil {
			return err
		}
		out.Linked++
		return nil
	})
	if err != nil && !errors.Is(err, ctx.Err()) {
		err = fmt.Errorf("join: %w", err)
	}
	for _, is := range idle {
		if is {
			out.Idle++
		}
	}
	return err
}

// compare tells whether to has what path has, or another thing under its name.
func compare(path, to string) (met, other bool, err error) {
	there, err := os.Lstat(to)
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	here, err := os.Lstat(path)
	if err != nil {
		return false, false, err
	}
	if os.SameFile(here, there) {
		return true, false, nil
	}
	if !there.Mode().IsRegular() || here.Size() != there.Size() {
		return false, true, nil
	}
	a, err := digest(path)
	if err != nil {
		return false, false, err
	}
	b, err := digest(to)
	if err != nil {
		return false, false, err
	}
	return a == b, a != b, nil
}

func digest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return string(h.Sum(nil)), err
}

// linkInto gives path a second name at to, which must have none: a hard link
// refuses a name that is taken, and takes no more space. Where the volume has no
// hard links the file is copied, whole or not at all, with its time.
func linkInto(path, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	err := os.Link(path, to)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	info, serr := os.Stat(path)
	if serr != nil {
		return serr
	}
	f, oerr := os.Open(path)
	if oerr != nil {
		return oerr
	}
	defer func() { _ = f.Close() }()
	if err := atomicfile.CreateNewFrom(to, f, nil); err != nil {
		return err
	}
	return os.Chtimes(to, info.ModTime(), info.ModTime())
}

func same(a, b string) bool {
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	return err == nil && os.SameFile(sa, sb)
}

// pending is what is under way, nil for nothing.
func (j Joiner) pending() (*Joined, error) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(j.Dir, markFile), maxFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("join: %w", err)
	}
	var m Joined
	if err := json.Unmarshal(data, &m); err != nil || m.Path == "" || m.Store == "" || m.Name == "" {
		return nil, fmt.Errorf("%w: %s", ErrMark, filepath.Join(j.Dir, markFile))
	}
	return &m, nil
}

// Done are the folders joined on this machine.
func (j Joiner) Done() ([]Joined, error) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(j.Dir, joinedFile), maxFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("join: %w", err)
	}
	var out []Joined
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrMark, filepath.Join(j.Dir, joinedFile))
	}
	return out, nil
}

func (j Joiner) keep(name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("join: %w", err)
	}
	if err := os.MkdirAll(j.Dir, 0o700); err != nil {
		return fmt.Errorf("join: %w", err)
	}
	path := filepath.Join(j.Dir, name)
	if was, err := os.ReadFile(path); err == nil && bytes.Equal(was, append(data, '\n')) {
		return nil
	}
	if err := atomicfile.Replace(path, append(data, '\n')); err != nil {
		return fmt.Errorf("join: %w", err)
	}
	return nil
}

func (j Joiner) unmark() error {
	if err := os.Remove(filepath.Join(j.Dir, markFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("join: %w", err)
	}
	return nil
}
