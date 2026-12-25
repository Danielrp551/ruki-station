package station

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/render"
)

// staleAfter is how long a group may go with no good cycle before it is said
// (D14e-19).
const staleAfter = 24 * time.Hour

// Told is what waits for the owner, as it was read for one session.
type Told struct {
	notices.Waiting
	// Off is set when the notices of the session's profile are off.
	Off bool
	// remember are what makes what is said once said; reposRemember, what
	// makes said the lines of the repositories that were shown.
	remember      []func() error
	reposRemember func(notices.ReposShown) error
}

// Remember makes what widened, said once, said: for who has told it all.
func (t Told) Remember() error { return t.spend(true, notices.AllShown()) }

// RememberShown makes said what the lines shown at a session's start said:
// what is said once, when all of it was shown, and each line of the
// repositories that was (notices.ShownOf).
func (t Told) RememberShown(lines []notices.Line, all bool) error {
	return t.spend(all, notices.ShownOf(t.Waiting, lines))
}

func (t Told) spend(all bool, shown notices.ReposShown) error {
	var errs []error
	if all {
		for _, remember := range t.remember {
			if remember != nil {
				errs = append(errs, remember())
			}
		}
	}
	if t.reposRemember != nil {
		errs = append(errs, t.reposRemember(shown))
	}
	return errors.Join(errs...)
}

// WhatWaits reads what waits for the owner on this machine, for the session of
// the profile whose folder is dir. It takes no lock, reaches no remote and
// starts nothing; what it has not read when ctx ends is said as unread.
func (s Station) WhatWaits(ctx context.Context, dir string, now time.Time) Told {
	return s.WhatWaitsIn(ctx, dir, "", now)
}

// WhatWaitsIn is WhatWaits for a session opened in the folder cwd, "" for
// one not known: what is not pushed in a repository it holds is said there
// (design 83).
func (s Station) WhatWaitsIn(ctx context.Context, dir, cwd string, now time.Time) Told {
	var told Told
	told.Waiting = gather(ctx, []part{
		{"whether this is told here", func() (func(*notices.Waiting), error) {
			off := s.noticesOff(dir)
			return func(*notices.Waiting) { told.Off = off }, nil
		}},
		{"the config group", s.groupWaits},
		{"the profiles", func() (func(*notices.Waiting), error) { return s.profilesWait(dir) }},
		{"the last cycles", func() (func(*notices.Waiting), error) { return s.groupsStale(now) }},
		{"the folders to join", func() (func(*notices.Waiting), error) {
			j, err := s.JoinWaits()
			return func(w *notices.Waiting) {
				late := j.Yes && now.Sub(j.Since) >= staleAfter
				w.JoinWaits, w.JoinStuck = late && j.Running, late && !j.Running
			}, err
		}},
		{"what the profiles may do", func() (func(*notices.Waiting), error) {
			add, remember, err := s.widened()
			return func(w *notices.Waiting) {
				if add != nil {
					add(w)
				}
				told.remember = append(told.remember, remember)
			}, err
		}},
		{"the plugins", func() (func(*notices.Waiting), error) {
			add, remember, err := s.pluginsWait(dir, now)
			return func(w *notices.Waiting) {
				if add != nil {
					add(w)
				}
				told.remember = append(told.remember, remember)
			}, err
		}},
		{"the MCP servers", func() (func(*notices.Waiting), error) {
			add, remember, err := s.serversWait(ctx)
			return func(w *notices.Waiting) {
				if add != nil {
					add(w)
				}
				told.remember = append(told.remember, remember)
			}, err
		}},
		{"the profiles' files", func() (func(*notices.Waiting), error) {
			add, remember, err := s.filesWait(ctx)
			return func(w *notices.Waiting) {
				if add != nil {
					add(w)
				}
				told.remember = append(told.remember, remember)
			}, err
		}},
		{"the room for the conversations", func() (func(*notices.Waiting), error) {
			add, remember, err := s.talkRoomWait(now)
			return func(w *notices.Waiting) {
				if add != nil {
					add(w)
				}
				told.remember = append(told.remember, remember)
			}, err
		}},
		{"the conversations", func() (func(*notices.Waiting), error) {
			add, remember, err := s.talkWait()
			return func(w *notices.Waiting) {
				if add != nil {
					add(w)
				}
				told.remember = append(told.remember, remember)
			}, err
		}},
		{"the repositories", func() (func(*notices.Waiting), error) {
			add, remember, err := s.reposWait(cwd, now)
			return func(w *notices.Waiting) {
				if add != nil {
					add(w)
				}
				told.reposRemember = remember
			}, err
		}},
		{"the skills", func() (func(*notices.Waiting), error) {
			add, remember, err := s.skillsWait()
			return func(w *notices.Waiting) {
				if add != nil {
					add(w)
				}
				told.remember = append(told.remember, remember)
			}, err
		}},
	})
	// What is said already is why the cycle could not.
	said := func(id string) bool {
		return told.NoCheck || slices.ContainsFunc(told.Profiles, func(p notices.Profile) bool { return p.ID == id && (p.Damaged || p.Lost || p.Broken) })
	}
	told.Stopped = slices.DeleteFunc(told.Stopped, said)
	if told.Approval {
		told.Groups = slices.DeleteFunc(told.Groups, func(g notices.Group) bool { return g.Idle && g.Name == s.Config().groupName() })
	}
	return told
}

// part is one of the things read for what waits: read returns what adds it,
// and an error when that is not all of it.
type part struct {
	name string
	read func() (func(w *notices.Waiting), error)
}

// gather reads each part by itself, as one that does not read, or is slow, is
// no reason to say nothing of the others; it ends with ctx.
func gather(ctx context.Context, parts []part) notices.Waiting {
	type done struct {
		i   int
		add func(*notices.Waiting)
		err error
	}
	results := make(chan done, len(parts))
	left := map[int]bool{}
	for i, p := range parts {
		left[i] = true
		go func() {
			d := done{i: i}
			defer func() {
				if r := recover(); r != nil { // it would end the program, and a session would say so
					d.add, d.err = nil, fmt.Errorf("station: %v", r)
				}
				results <- d
			}()
			d.add, d.err = p.read()
		}()
	}
	var w notices.Waiting
	read := make([]func(*notices.Waiting), len(parts))
	for len(left) > 0 && ctx.Err() == nil {
		select {
		case d := <-results:
			delete(left, d.i)
			if read[d.i] = d.add; d.err != nil {
				w.Unread = append(w.Unread, parts[d.i].name)
			}
		case <-ctx.Done():
		}
	}
	for i := range left {
		w.Unread = append(w.Unread, parts[i].name)
	}
	for _, add := range read {
		if add != nil {
			add(&w)
		}
	}
	slices.Sort(w.Unread)
	return w
}

// groupWaits reads what the config group waits for; nothing when this
// machine is in none.
func (s Station) groupWaits() (func(*notices.Waiting), error) {
	st, err := s.Config().WorkspaceStatus()
	if errors.Is(err, ErrNotSetUp) {
		return nil, nil //nolint:nilnil // nothing to say, and nothing wrong
	}
	if err != nil {
		return nil, err
	}
	return func(w *notices.Waiting) {
		w.Approval = !st.Asked && st.Approved == ""
		for _, c := range st.KeyConflicts {
			w.Conflicts = append(w.Conflicts, notices.Conflict{Layer: layerName(c.File), Name: settingName(c.Pointer)})
		}
	}, nil
}

// layerName is a declaration as a person knows it: shared, the profile's id,
// or this or another machine.
func layerName(rel string) string {
	parts := strings.Split(rel, "/")
	switch {
	case len(parts) > 1 && parts[0] == "profiles":
		return parts[1]
	case len(parts) > 1 && parts[0] == "machines":
		return "a machine"
	}
	return parts[0]
}

// settingName is a setting by its first name, and of a map's entry by that
// too, as in "env FOO".
func settingName(pointer string) string {
	name := render.Name(pointer)
	if strings.Contains(name, "...") || strings.Contains(name, ", ") {
		return ""
	}
	return strings.ReplaceAll(strings.TrimPrefix(name, "/"), "/", " ")
}

// profilesWait reads how each profile applied here stands.
func (s Station) profilesWait(dir string) (func(*notices.Waiting), error) {
	ids, err := s.Applied()
	if err != nil {
		return nil, err
	}
	var out []notices.Profile
	here, noCheck := "", false
	for _, id := range ids {
		p := notices.Profile{ID: id}
		r, err := s.ProfileRun(id, s.ClaudeCode())
		if errors.Is(err, ErrNotApplied) {
			continue // not this machine's any more: nothing of it waits here
		}
		if err != nil {
			p.Broken = true
			out = append(out, p)
			continue
		}
		if sameFolder(filepath.Dir(r.File), dir) {
			here = id
		}
		if c, ok := r.Doctor.(apply.Claude); ok {
			noCheck = noCheck || c.Useless()
		}
		st, err := r.Stand()
		switch {
		case errors.Is(err, render.ErrDamaged), errors.Is(err, render.ErrUnreadable):
			p.Damaged = true
		case err != nil:
			p.Broken = true
		case st.Plan.Lost():
			p.Lost = true
		default:
			p.Held = map[string]int{}
			for _, h := range st.Plan.Held {
				if h.Why != render.NoFolder { // nobody's word brings a folder here
					p.Held[heldAs(h)]++
				}
			}
			p.NoRecords = st.NoRecords != nil
		}
		out = append(out, p)
	}
	missing := s.entriesGone()
	return func(w *notices.Waiting) { w.Profiles, w.Here, w.NoCheck, w.Missing = out, here, noCheck, missing }, nil
}

// heldAs is why a change waits, in the few words a notice has for it.
func heldAs(h render.Held) string {
	switch h.Why {
	case render.LooksSecret:
		return "that may be a secret"
	case render.WentBack, render.Beside, render.ManyGone, render.ManyOff, render.OnAgain, render.GoneAgain:
		return "that an old copy may have undone"
	case render.TakenOut:
		return "that the group took out before"
	case render.BothChanged, render.WasHere, render.WasOut:
		return "that the group has otherwise"
	case render.SinceAdopted:
		return "that changed here since the profile was adopted"
	case render.InConflict:
		return "in conflict in the group"
	case render.Widening, render.Arrived:
		return "that widens what it may do"
	case render.NotHere, render.Unchecked:
		return "that Claude Code does not take"
	case render.NewSource, render.NoMarket:
		return "about where a plugin comes from"
	}
	return "for another reason"
}

// groupsStale reads which groups had no good cycle for longer than they
// should, and which profiles the scheduled cycle has not brought together for
// as long, the config group's own being good. It may be this machine that was
// off, whose first cycle, if it ran yet, found no network: it is said once a
// session saw the same some time before.
func (s Station) groupsStale(now time.Time) (func(*notices.Waiting), error) {
	var out []notices.Group
	var stopped, servers, files []string
	var bad error
	saw := s.readSeen()
	for g := range groups {
		o := s
		o.group = group(g)
		last, found, err := reconcile.LastCycle(o.stateDir())
		if err != nil {
			bad = errors.Join(bad, err) // the others are said
			continue
		}
		if !found {
			continue
		}
		good := last.Good
		switch {
		case !good.IsZero():
		case last.Outcome != "failed":
			good = last.Ended // one a release before this one kept
		case !last.Since.IsZero():
			good = last.Since // never good: since it fails
		default:
			good = last.Began
		}
		if good.After(now) && last.Outcome == "failed" {
			good = last.Since // this machine's clock was ahead when it was good
		}
		if now.Sub(good) >= staleAfter && saw.before(o.groupName(), good, now) {
			out = append(out, notices.Group{Name: o.groupName(), For: now.Sub(good), Cause: last.Cause, Idle: now.Sub(last.Ended) >= staleAfter})
		} else if o.group == configGroup {
			stopped, servers, files = s.settingsStopped(saw, now), s.serversStopped(saw, now), s.filesStopped(saw, now)
		}
	}
	saw.keep()
	return func(w *notices.Waiting) {
		w.Groups, w.Stopped, w.ServersStopped, w.FilesStopped = out, stopped, servers, files
	}, bad
}

// serversStopped are the profiles whose owner said yes to their MCP servers and
// that no cycle brought together for longer than it should.
func (s Station) serversStopped(saw *seenFile, now time.Time) []string {
	if serversHelper() == "" {
		return nil
	}
	l, err := s.serversLook()
	if err != nil {
		return nil
	}
	var out []string
	for _, id := range l.ids {
		_, told, err := s.lookAt(l, id)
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
		if now.Sub(at) >= staleAfter && saw.before("servers of "+id, at, now) {
			out = append(out, id)
		}
	}
	return out
}

// settingsStopped are the profiles of the loop not brought together for longer
// than they should, or never as far as is remembered.
func (s Station) settingsStopped(saw *seenFile, now time.Time) []string {
	ids, err := s.Looping()
	if err != nil {
		return nil
	}
	var out []string
	for _, id := range ids {
		r, err := s.ProfileRun(id, s.ClaudeCode())
		if err != nil {
			continue
		}
		at, err := r.LastApplied()
		if at.After(now) {
			at = time.Time{} // this machine's clock was ahead then
		}
		if err == nil && now.Sub(at) >= staleAfter && saw.before("profile "+id, at, now) {
			out = append(out, id)
		}
	}
	return out
}

// seenAgain is how long after one session saw that nothing ended well another
// says it: a machine that comes back runs its tasks in minutes.
const seenAgain = time.Hour

// seenFile remembers, beside what was said, since when sessions see that
// nothing ended well: by what, the last time it did, and when that was first
// seen.
type seenFile struct {
	path    string
	was, is map[string]seenLast
}

type seenLast struct{ Last, Seen time.Time }

func (s Station) readSeen() *seenFile {
	f := &seenFile{path: filepath.Join(s.Config().syncDir(), "notices-seen.json"), is: map[string]seenLast{}}
	if data, err := atomicfile.ReadFileLimit(f.path, maxDeclaration); err == nil {
		_ = json.Unmarshal(data, &f.was) // one that does not read is seen anew
	}
	return f
}

// before tells whether a session saw, long enough ago, that nothing ended
// well of what since last.
func (f *seenFile) before(what string, last, now time.Time) bool {
	was, ok := f.was[what]
	if !ok || !was.Last.Equal(last) || was.Seen.After(now) {
		was = seenLast{Last: last.UTC(), Seen: now.UTC()}
	}
	f.is[what] = was
	return now.Sub(was.Seen) >= seenAgain
}

// keep writes it when it says something else. One that cannot be written is
// tried by the next session.
func (f *seenFile) keep() {
	if maps.Equal(f.was, f.is) {
		return
	}
	data, err := json.Marshal(f.is)
	if err != nil || os.MkdirAll(filepath.Dir(f.path), 0o700) != nil {
		return
	}
	_ = atomicfile.Replace(f.path, append(data, '\n'))
}

// wideSaid is what widens a profile, and what guards it, by digest, as they
// were when it was last said.
type wideSaid struct{ Wide, Guards []string }

// saidPath is where what was said once is remembered.
func (s Station) saidPath() string { return filepath.Join(s.Config().syncDir(), "notices-said.json") }

// widened reads what the group published, since it was last said, that widens a
// profile applied here, by kind and by count. remember makes it said. The
// first time nothing is said of a profile: what it has is not new. Of one that
// cannot be read now, which is said of it already (profilesWait), what was
// said is kept as it was.
func (s Station) widened() (add func(*notices.Waiting), remember func() error, err error) {
	ids, err := s.Applied()
	if err != nil {
		return nil, nil, err
	}
	was, unknown := map[string]wideSaid{}, false
	data, err := atomicfile.ReadFileLimit(s.saidPath(), maxDeclaration)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, nil, fmt.Errorf("station: %w", err)
	default:
		if json.Unmarshal(data, &was) != nil || was == nil {
			was, unknown = map[string]wideSaid{}, true
		}
	}
	var out []notices.Widened
	now := maps.Clone(was)
	for _, id := range ids {
		wide, err := s.wideNow(id)
		if err != nil {
			continue
		}
		before, known := was[id]
		kinds, is := map[string]int{}, wideSaid{Wide: []string{}, Guards: []string{}}
		for _, v := range wide {
			if v.Kind == "plugins" || v.Kind == "marketplaces" {
				continue // said by name (pluginsWait)
			}
			sum := sha256.Sum256([]byte(v.Pointer + "\x00" + v.Value))
			name := hex.EncodeToString(sum[:8])
			switch {
			case v.Guard:
				is.Guards = append(is.Guards, name)
			default:
				if is.Wide = append(is.Wide, name); known && !slices.Contains(before.Wide, name) {
					kinds[v.Kind]++
				}
			}
		}
		for _, name := range before.Guards {
			if !slices.Contains(is.Guards, name) {
				kinds["guards taken away"]++
			}
		}
		slices.Sort(is.Wide)
		slices.Sort(is.Guards)
		now[id] = is
		if len(kinds) > 0 {
			out = append(out, notices.Widened{Profile: id, Kinds: kinds})
		}
	}
	same := func(a, b wideSaid) bool { return slices.Equal(a.Wide, b.Wide) && slices.Equal(a.Guards, b.Guards) }
	return func(w *notices.Waiting) { w.Widened, w.WidenedUnknown = out, unknown }, func() error {
		if !unknown && maps.EqualFunc(now, was, same) {
			return nil
		}
		data, err := json.Marshal(now)
		if err != nil {
			return fmt.Errorf("station: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(s.saidPath()), 0o700); err != nil {
			return fmt.Errorf("station: %w", err)
		}
		if err := atomicfile.Replace(s.saidPath(), append(data, '\n')); err != nil {
			return fmt.Errorf("station: %w", err)
		}
		return nil
	}, nil
}

func (s Station) wideNow(id string) ([]render.Wide, error) {
	r, err := s.ProfileRun(id, s.ClaudeCode())
	if err != nil {
		return nil, err
	}
	return r.Widens()
}
