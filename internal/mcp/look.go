package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/mcpkey"
)

// servers are the user's in the profile's file.
type servers struct {
	entries map[string]json.RawMessage
	id      fileID
	there   bool
}

const maxFile = 64 << 20

// read reads them, whole: Claude Code writes the file at any moment, so one
// that does not read is read again.
func (t Turn) read() (servers, error) {
	for n := 0; ; n++ {
		data, err := atomicfile.ReadFileLimit(t.File, maxFile)
		if errors.Is(err, fs.ErrNotExist) {
			return servers{}, nil
		}
		if err != nil {
			return servers{}, fmt.Errorf("mcp: %w", err)
		}
		out := servers{there: true, entries: map[string]json.RawMessage{}}
		var all map[string]json.RawMessage
		err = json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &all)
		if err == nil && all["mcpServers"] != nil {
			err = json.Unmarshal(all["mcpServers"], &out.entries)
		}
		if err == nil && all != nil {
			_ = json.Unmarshal(all["firstStartTime"], &out.id.Started)
			_ = json.Unmarshal(all["machineID"], &out.id.Machine)
			return out, nil
		}
		if n == 4 {
			return servers{}, ErrFile
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// keys are those kept here.
type keys struct {
	byID  map[string]mcpkey.Key
	byKey map[mcpkey.Key][]string
	shut  []string
}

func (t Turn) keys() (keys, error) {
	out := keys{byID: map[string]mcpkey.Key{}, byKey: map[mcpkey.Key][]string{}}
	ids, err := t.Kept.IDs()
	if err != nil {
		return out, err
	}
	for _, id := range ids { // in order, so that of two alike the first is always one
		k, err := t.Kept.Load(id)
		if err != nil {
			out.shut = append(out.shut, id)
			continue
		}
		out.add(id, k)
	}
	return out, nil
}

func (k keys) add(id string, key mcpkey.Key) {
	k.byID[id] = key
	k.byKey[key] = append(k.byKey[key], id)
}

// ring finds the id that a key is kept under: of several, one that is named.
func (k keys) ring(named map[string]bool) Ring {
	return Ring{ID: func(key mcpkey.Key) (string, bool) {
		ids := k.byKey[key]
		if len(ids) == 0 {
			return "", false
		}
		if i := slices.IndexFunc(ids, func(id string) bool { return named[id] }); i >= 0 {
			return ids[i], true
		}
		return ids[0], true
	}, Field: func(id string) (string, bool) {
		key, ok := k.byID[id]
		return key.Field, ok
	}}
}

// of tells whether a key that f names is not here, and whether one is kept for
// another place than f's.
func (k keys) of(f *Form) (away, elsewhere bool) {
	if f == nil {
		return false, false
	}
	for _, id := range f.IDs() {
		switch key, ok := k.byID[id]; {
		case !ok:
			away = true
		case key.Place != f.Place:
			elsewhere = true
		}
	}
	return away, elsewhere
}

// view is a turn's look at both sides.
type view struct {
	file  servers
	keys  keys
	steps []Step
	// units are what the group declares, as it is written, and undecided those
	// in conflict: an edit is made of nothing else.
	units     map[string]string
	undecided map[string]bool
}

func (t Turn) list() string { return "profiles/" + t.ID + "/mcp.json" }

// look reads both sides and tells what is to be done. It is nil when the group
// has no list for the profile. What a turn that was cut left is ended in st.
func (t Turn) look(ctx context.Context, st state) (*view, error) {
	data, err := t.Declared(ctx)
	if err != nil || data == nil {
		return nil, err
	}
	layer, err := decl.Read(t.list(), data)
	if err != nil {
		return nil, fmt.Errorf("mcp: the profile's list does not read: %w", err)
	}
	v := &view{units: map[string]string{}, undecided: map[string]bool{}}
	if v.file, err = t.read(); err != nil {
		return nil, err
	}
	if v.keys, err = t.keys(); err != nil {
		return nil, err
	}
	if t.asks && st.Yes.IsZero() && t.Comes != nil {
		for _, id := range Named(data) {
			if _, here := v.keys.byID[id]; here {
				continue
			}
			if k, ok := t.Comes(id); ok {
				v.keys.add(id, k)
			}
		}
	}
	names := map[string]bool{}
	for ptr, unit := range layer.Units {
		if parts, err := decl.Tokens(ptr); err == nil && len(parts) == 1 {
			v.units[parts[0]], names[parts[0]] = unit, true
		}
	}
	for ptr := range layer.Undecided {
		if parts, err := decl.Tokens(ptr); err == nil && len(parts) == 1 {
			v.undecided[parts[0]], names[parts[0]] = true, true
		}
	}
	for name := range v.file.entries {
		names[name] = true
	}
	for name := range st.Base {
		names[name] = true
	}
	for name := range st.Began {
		names[name] = true
	}
	var looks []Look
	var own []Step
	for _, name := range slices.Sorted(maps.Keys(names)) {
		l, err := t.one(name, st, v)
		if err != nil {
			return nil, err
		}
		if st.Here[name] {
			own = append(own, l.own())
			continue
		}
		looks = append(looks, l)
	}
	again := st.File.another(v.file.id) || !v.file.there
	v.steps = append(Plan(looks, again), own...)
	for i := range v.steps {
		t.holds(&v.steps[i], st)
	}
	return v, nil
}

// own is what is done of a server that is this machine's own: nothing of it goes
// or comes, and its key is kept apart all the same, and named in no list.
func (l Look) own() Step {
	s := Step{Look: l, What: Wait, Why: HereOnly}
	switch {
	case l.Live == nil && l.halfway != nil:
		s.What, s.Declared = Write, l.halfway // a write of it that was cut
	case l.Live == nil:
	case l.LiveElsewhere:
		s.Why = AnotherPlace
	case l.LiveAway:
		s.Why = NoKeyYet
	case l.Live.Open || l.Live.Foreign:
		s.What = Rewrite
	}
	s.Own = true
	return s
}

// holds makes a step that cannot be done now wait.
func (t Turn) holds(s *Step, st state) {
	switch {
	case s.What == Write && st.Refused[s.Name] == digest(s.Declared.Shape):
		s.What, s.Why = Wait, Refused
	case s.What == Write && (t.Finds != nil && !t.finds(*s.Declared) || st.Lacks[s.Name] == digest(s.Declared.Shape) && t.asks):
		s.What, s.Why = Wait, NoProgram
	case s.What == Rewrite && len(st.lately(s.Name, t.now())) >= rewriteMost:
		s.What, s.Why = Wait, TooOften
	}
}

// finds tells whether what f starts is on this machine: a remote server starts
// nothing.
func (t Turn) finds(f Form) bool {
	s, err := rendered(f.Shape, t.Machine)
	if err != nil {
		return false
	}
	command, starts := s["command"].(string)
	return !starts || t.Finds(command)
}

// one is the look at the server name.
func (t Turn) one(name string, st state, v *view) (Look, error) {
	l := Look{Name: name, Conflict: v.undecided[name], Asked: st.Asked[name]}
	entry, here := v.file.entries[name]
	if unit, ok := v.units[name]; ok {
		d, err := Declared(name, unit, t.Machine)
		if why, ok := errors.AsType[Left](err); ok {
			l.DeclaredLeft = why.Why
		} else if err != nil {
			return l, err
		} else {
			l.Declared = &d
		}
	}
	if here {
		named := idsIn(v.units[name])
		maps.Copy(named, idsIn(st.Base[name].Declared))
		f, err := Live(name, entry, t.Machine, v.keys.ring(named))
		if why, ok := errors.AsType[Left](err); ok {
			l.LiveLeft = why.Why
		} else if err != nil {
			return l, err
		} else {
			l.Live = &f
		}
	}
	// With a write that was cut in the middle the file has none of it, which
	// nobody meant: it is written, if the group has it still.
	halfway := st.resume(name, here, l.Live)
	if halfway && st.Here[name] {
		f, err := Declared(name, st.Began[name].Shape, t.Machine)
		if err != nil {
			return l, err
		}
		l.halfway = &f
	} else if halfway && v.units[name] == "" && !l.Conflict {
		st.forget(name)
	} else if b, ok := st.Base[name]; ok && !halfway {
		l.Base = &b
	}
	if l.Declared != nil && l.Live != nil {
		d, err := l.Declared.Meeting(*l.Live)
		if err != nil {
			return l, err
		}
		l.Declared = &d
	}
	l.LiveAway, l.LiveElsewhere = v.keys.of(l.Live)
	l.KeyAway, l.DeclaredElsewhere = v.keys.of(l.Declared)
	if l.Live != nil {
		group := map[string]bool{}
		if l.Declared != nil {
			for _, id := range l.Declared.IDs() {
				group[id] = true
			}
		}
		l.Replaced = slices.ContainsFunc(l.Live.IDs(), func(id string) bool { _, was := st.Replaced[id]; return was && !group[id] })
		l.Seen = slices.Contains(st.Earlier[name], digest(l.Live.Shape))
	}
	return l, nil
}
