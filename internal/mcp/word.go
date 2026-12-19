package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/mcpkey"
)

// News is something that a turn did and that the owner is told once.
type News struct {
	At   time.Time `json:"at"`
	Kind Kind      `json:"kind"`
	Name string    `json:"name"`
}

// Kind is what a piece of news is of.
type Kind string

// The kinds of news.
const (
	// Came is a remote server that came from another machine, and Starts one
	// that starts a program.
	Came   Kind = "came"
	Starts Kind = "starts"
	// Changed is one that another machine changed, and that starts another
	// program here for it.
	Changed Kind = "changed"
	// Went is one taken out here as it was on another machine, Sent one that
	// goes from here to the others, and Gone one taken out of them as it was
	// here.
	Went Kind = "went"
	Sent Kind = "sent"
	Gone Kind = "gone"
	// Sealed is one whose key left the file for this program's keeping.
	Sealed Kind = "sealed"
	// SignIn is one that its owner may have to sign in to again.
	SignIn Kind = "sign in"
	// Passed is one that came and was taken out again before its owner was told
	// either. It is made by Settled, and kept nowhere.
	Passed Kind = "passed"
)

// newsMost are the pieces of news kept.
const newsMost = 100

// Settled is news as its owner is told it. What one server went through since
// they were last told is one thing, on this machine and apart on the others, as
// each thing that happened says how it is now: said together, a server that was
// taken out would be said to be here, too.
func Settled(news []News) []News {
	type side struct {
		name string
		away bool
	}
	last := map[side]News{}
	for _, n := range news {
		at := side{n.Name, n.Kind == Sent || n.Kind == Gone}
		had := last[at].Kind
		switch n.Kind {
		case Sealed, SignIn:
			continue
		case Went:
			if had == Came || had == Starts {
				n.Kind = Passed
			}
		case Changed:
			if had == Came || had == Starts {
				n.Kind = Starts // it is told as it came, and what it starts is the later
			}
		default:
		}
		last[at] = n
	}
	var out []News
	said := map[side]bool{}
	for _, n := range news {
		switch n.Kind {
		case Sealed:
			out = append(out, n)
		case SignIn:
			if here := last[side{n.Name, false}].Kind; here != Went && here != Passed && last[side{n.Name, true}].Kind != Gone {
				out = append(out, n)
			}
		default:
			at := side{n.Name, n.Kind == Sent || n.Kind == Gone}
			if !said[at] {
				out = append(out, last[at])
			}
			said[at] = true
		}
	}
	return out
}

// tells keeps what a step that was done is told as.
func (s *state) tells(d Done, now time.Time) {
	add := func(k Kind) {
		s.News = append(s.News, News{At: now, Kind: k, Name: d.Name})
		s.News = s.News[max(0, len(s.News)-newsMost):]
	}
	if d.Sealed > 0 {
		add(Sealed)
	}
	if !d.Did {
		return
	}
	if d.SignIn {
		add(SignIn)
	}
	switch {
	case d.Own:
	case d.What == Remove:
		add(Went)
	case d.What == CaptureGone:
		add(Gone)
	case d.What == Capture && d.Base == nil:
		add(Sent)
	case d.What != Write:
	case d.Live == nil && d.Declared.starts() != "":
		add(Starts)
	case d.Live == nil:
		add(Came)
	case d.Declared.starts() != "" && d.Declared.starts() != d.Live.starts():
		add(Changed)
	}
}

// starts is what f runs on this machine, "" for nothing: a program with its
// arguments and its variables, which may have it run another, or a remote
// server's own command for its headers. A key is the same whichever it is.
func (f Form) starts() string {
	s, err := object(json.RawMessage(f.Shape))
	if err != nil {
		return f.Shape
	}
	if s["command"] == nil && s["headersHelper"] == nil {
		return ""
	}
	env, _ := s["env"].(map[string]any)
	for name, v := range env {
		if _, plain := v.(string); !plain {
			env[name] = true
		}
	}
	data, err := encode([]any{s["command"], s["args"], s["headersHelper"], env})
	if err != nil {
		return f.Shape
	}
	return string(data)
}

// Told is what is remembered of a profile that its owner may be told.
type Told struct {
	// Yes is when a person said that its servers are to be kept alike, zero for
	// never.
	Yes  time.Time
	News []News
	// Replaced are the keys that another took the place of, each with that one.
	Replaced map[string]string
}

// Told reads it. It takes no lock.
func (t Turn) Told() (Told, error) {
	s, err := t.load()
	return Told{Yes: s.Yes, News: s.News, Replaced: s.Replaced}, err
}

// Remembers tells whether the key id is named by what is remembered here, or by
// an entry of the file: one that is may not be forgotten.
func (t Turn) Remembers(id string) (bool, error) {
	s, err := t.load()
	if err != nil {
		return false, err
	}
	for _, b := range s.Base {
		if idsIn(b.Declared)[id] || idsIn(b.Live)[id] {
			return true, nil
		}
	}
	for _, m := range s.Began {
		if idsIn(m.Shape)[id] {
			return true, nil
		}
	}
	file, err := t.read()
	if err != nil {
		return false, err
	}
	for _, e := range file.entries {
		if s, err := object(e); err == nil {
			if w, err := unwrap(s, nil); err != nil || slices.Contains(slices.Collect(maps.Values(w.ids)), id) {
				return true, nil //nolint:nilerr // what does not read may name it
			}
		}
	}
	return false, nil
}

// Back is what became of the servers given back.
type Back struct {
	// Given have their keys in the file again, as they were before.
	Given []string
	// Left are those that could not be, each with why.
	Left map[string]string
}

// GiveBack puts the profile's servers back as a person writes them, keys and
// all, and keeps them alike no more. That comes first, so that nothing wraps
// them again if it is cut: run again, it goes on.
func (t Turn) GiveBack(ctx context.Context) (Back, error) {
	out := Back{Left: map[string]string{}}
	if err := os.MkdirAll(t.Dir, 0o700); err != nil {
		return out, fmt.Errorf("mcp: %w", err)
	}
	lock, err := lockfile.Acquire(filepath.Join(t.Dir, "servers.lock"))
	if errors.Is(err, lockfile.ErrHeld) {
		return out, ErrBusy
	}
	if err != nil {
		return out, fmt.Errorf("mcp: %w", err)
	}
	defer func() { _ = lock.Release() }()
	st, err := t.load()
	if err != nil {
		return out, err
	}
	began := st.Began
	st = state{Format: stateFormat, Began: began, News: st.News}
	if err := t.save(st); err != nil {
		return out, err
	}
	file, err := t.read()
	if err != nil {
		return out, err
	}
	names := map[string]bool{}
	for name := range file.entries {
		names[name] = true
	}
	for name := range began {
		names[name] = true // one whose write was cut: the file may have none of it
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		was, here := file.entries[name]
		entry, err := t.plain(was, here, began[name])
		switch {
		case err != nil:
			out.Left[name] = err.Error()
			continue
		case entry == nil:
			delete(st.Began, name)
			continue
		}
		if err := t.giveBack(ctx, &st, name, here, entry); err != nil {
			if errors.Is(err, errStopped) {
				return out, err
			}
			out.Left[name] = err.Error()
			continue
		}
		out.Given = append(out.Given, name)
	}
	return out, t.save(st)
}

func (t Turn) giveBack(ctx context.Context, st *state, name string, here bool, entry json.RawMessage) error {
	if here {
		shape, err := t.shapeNow(name)
		if err != nil {
			return err
		}
		if st.Began == nil {
			st.Began = map[string]mark{}
		}
		st.Began[name] = mark{Shape: shape}
		if err := t.save(*st); err != nil {
			return err
		}
		if err := t.step("remove " + name); err != nil {
			return err
		}
		if err := t.Claude.Remove(ctx, name); err != nil {
			return err
		}
	}
	if err := t.step("add " + name); err != nil {
		return err
	}
	if err := t.Claude.Add(ctx, name, entry); err != nil {
		return err
	}
	delete(st.Began, name)
	return t.save(*st)
}

// shapeNow is the server name as the file has it, with its keys by their ids.
func (t Turn) shapeNow(name string) (string, error) {
	file, err := t.read()
	if err != nil {
		return "", err
	}
	f, err := Live(name, file.entries[name], t.Machine, Ring{})
	return f.Shape, err
}

// plain is the entry of a server with its keys in it, nil for one that this
// program has no part in. With none in the file it is made of what a write that
// was cut was to write.
func (t Turn) plain(entry json.RawMessage, here bool, m mark) (json.RawMessage, error) {
	if !here {
		if m.Added {
			return nil, nil // it was there, and its owner took it out
		}
		f := Form{Shape: m.Shape, Keys: map[string]string{}}
		s, err := object(json.RawMessage(m.Shape))
		if err != nil {
			return nil, err
		}
		for kind, field := range fields {
			in, _ := s[kind].(map[string]any)
			for k, v := range in {
				if id, ok := idOf(v); ok {
					f.Keys[field(k)] = id
				}
			}
		}
		if f.Place, err = t.placeOfShape(f); err != nil {
			return nil, err
		}
		if entry, err = Entry(f, t.Machine); err != nil {
			return nil, err
		}
	}
	s, err := object(entry)
	if err != nil {
		return nil, nil //nolint:nilerr // none of this program's
	}
	w, err := unwrap(s, nil)
	if err != nil {
		return nil, err
	}
	if !w.is && here {
		return nil, nil
	}
	for field, id := range w.ids {
		k, err := t.Kept.Load(id)
		if err != nil {
			return nil, err
		}
		put(s, field, k.Value)
	}
	return encode(s)
}

// placeOfShape is where the keys of f go on this machine.
func (t Turn) placeOfShape(f Form) (mcpkey.Place, error) {
	if len(f.Keys) == 0 {
		return "", nil
	}
	s, err := rendered(f.Shape, t.Machine)
	if err != nil {
		return "", err
	}
	return placeOf(s, t.Machine.Folder)
}

// WithKey is the unit of a list, as the group writes it, with the key id in
// field, where it has one already; was is the id that it had.
func WithKey(unit, field, id string) (with, was string, err error) {
	s, err := object(json.RawMessage(unit))
	if err != nil {
		return "", "", err
	}
	kind, name := split(field)
	in, _ := s[kind].(map[string]any)
	was, ok := idOf(in[name])
	if !ok {
		return "", "", left("it has no key there")
	}
	put(s, field, map[string]any{own: map[string]any{secret: id}})
	data, err := encode(s)
	return string(data), was, err
}

// KeyFields are the fields of a unit that have a key, each with its id, or the
// mark of one that an earlier release declared.
func KeyFields(unit string) map[string]string {
	out := map[string]string{}
	s, err := object(json.RawMessage(unit))
	if err != nil {
		return out
	}
	for kind, field := range fields {
		in, _ := s[kind].(map[string]any)
		for k, v := range in {
			if id, ok := idOf(v); ok {
				out[field(k)] = id
			}
		}
	}
	return out
}
