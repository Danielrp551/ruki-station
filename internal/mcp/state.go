package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/mcpkey"
)

// state is what a machine remembers of a profile's servers. It is of one group:
// it is kept where a leave moves it aside, or an empty list of a new group would
// be read as the removal of them all. No key is in it.
type state struct {
	Format int `json:"format"`
	// Yes is when a person said that the profile's servers are to be kept
	// alike: until then a turn does nothing.
	Yes time.Time `json:"yes,omitzero"`
	// Ended is when a turn last ended whole.
	Ended time.Time `json:"ended,omitzero"`
	// File tells the file apart from one made in its place.
	File fileID `json:"file"`
	// Base are the servers as both sides last had them.
	Base map[string]Base `json:"base"`
	// Here are those that are this machine's own.
	Here map[string]bool `json:"here,omitempty"`
	// Began are the writes that began and were not seen to end.
	Began map[string]mark `json:"began,omitempty"`
	// Earlier are digests of what each was in the file before, newest last.
	Earlier map[string][]string `json:"earlier,omitempty"`
	// Replaced are the ids that another took the place of, each with that one.
	Replaced map[string]string `json:"replaced,omitempty"`
	// Rewritten are when a key in the open was last written out of each.
	Rewritten map[string][]int64 `json:"rewritten,omitempty"`
	// Refused are the digests of what Claude Code did not take.
	Refused map[string]string `json:"refused,omitempty"`
	// Lacks are the digests of the servers whose program a turn did not find: what
	// looks with another PATH, as a session's, says what the cycle will do.
	Lacks map[string]string `json:"lacks,omitempty"`
	// Asked are why those that wait for their number do: several that are gone,
	// or that went back. One that was answered for leaves the rest waiting.
	Asked map[string]Why `json:"asked,omitempty"`
	// Out are the ids of the keys of each that left the file: one that something
	// puts back in it is taken out again, and is no news.
	Out map[string][]string `json:"out,omitempty"`
	// News are what turns did that the owner is told once, newest last.
	News []News `json:"news,omitempty"`
}

// mark is a write that began: what it writes, and whether it did. Between its
// two commands the file has no such server, and nobody took it out; once the
// second ended, one that is not there is one that its owner took out.
type mark struct {
	Shape string `json:"shape"`
	Added bool   `json:"added,omitempty"`
}

// fileID are two members that Claude Code writes once in a file of its own.
// One it lacks is added at any start, so from none to one is no sign.
type fileID struct {
	Started string `json:"started,omitempty"`
	Machine string `json:"machine,omitempty"`
}

func (a fileID) another(b fileID) bool {
	return a.Started != "" && b.Started != "" && a.Started != b.Started || a.Machine != "" && b.Machine != "" && a.Machine != b.Machine
}

// with is a, and what b has that it lacks.
func (a fileID) with(b fileID) fileID {
	if a.Started == "" {
		a.Started = b.Started
	}
	if a.Machine == "" {
		a.Machine = b.Machine
	}
	return a
}

const (
	stateFormat = 1
	stateFile   = "servers.json"
	maxState    = 8 << 20
	// earlierMost are the digests kept of each server, and rewriteMost the times
	// in a day that a key is written out of one with nothing said.
	earlierMost = 16
	rewriteMost = 3
)

// ErrState reports what is remembered that does not read. Nothing is done over
// it: taken for nothing, each server would be met again.
var ErrState = errors.New("mcp: what is remembered of this profile's servers does not read")

func (t Turn) statePath() string { return filepath.Join(t.Dir, stateFile) }

func (t Turn) load() (state, error) {
	s := state{Format: stateFormat}
	data, err := atomicfile.ReadFileLimit(t.statePath(), maxState)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return s, fmt.Errorf("mcp: %w", err)
	case json.Unmarshal(data, &s) != nil || s.Format != stateFormat:
		return s, ErrState
	}
	if s.Here == nil {
		s.Here = map[string]bool{}
	}
	if s.Replaced == nil {
		s.Replaced = map[string]string{}
	}
	if s.Base == nil {
		s.Base = map[string]Base{}
	}
	if s.Began == nil {
		s.Began = map[string]mark{}
	}
	if s.Earlier == nil {
		s.Earlier = map[string][]string{}
	}
	if s.Rewritten == nil {
		s.Rewritten = map[string][]int64{}
	}
	if s.Refused == nil {
		s.Refused = map[string]string{}
	}
	if s.Lacks == nil {
		s.Lacks = map[string]string{}
	}
	if s.Out == nil {
		s.Out = map[string][]string{}
	}
	return s, nil
}

func (t Turn) save(s state) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("mcp: %w", err)
	}
	if err := os.MkdirAll(t.Dir, 0o700); err != nil {
		return fmt.Errorf("mcp: %w", err)
	}
	if err := atomicfile.Replace(t.statePath(), append(data, '\n')); err != nil {
		return fmt.Errorf("mcp: %w", err)
	}
	return nil
}

// asks keeps which servers wait for their number, as each is judged with those
// that waited with it and not alone once they are answered for. It tells whether
// they are others than before.
func (s *state) asks(steps []Done) bool {
	was := s.Asked
	s.Asked = map[string]Why{}
	for _, d := range steps {
		if d.What == Wait && (d.Why == Several || d.Why == WentBack) {
			s.Asked[d.Name] = d.Why
		}
	}
	return !maps.Equal(was, s.Asked)
}

func digest(shape string) string {
	sum := sha256.Sum256([]byte(shape))
	return hex.EncodeToString(sum[:8])
}

// was takes what name had in the file as what it was before.
func (s state) was(name string) {
	b, had := s.Base[name]
	if !had {
		return
	}
	d := digest(b.Live)
	e := append(slices.DeleteFunc(s.Earlier[name], func(x string) bool { return x == d }), d)
	s.Earlier[name] = e[max(0, len(e)-earlierMost):]
}

// agree takes declared and live as what both sides have of name now.
func (s state) agree(name, declared, live string) {
	s.was(name)
	now := KeyFields(declared)
	for field, id := range KeyFields(s.Base[name].Declared) {
		if to := now[field]; to != id && mcpkey.ValidID(id) {
			s.Replaced[id] = to
		}
	}
	for _, id := range now {
		delete(s.Replaced, id)
	}
	s.Base[name] = Base{Declared: declared, Live: live}
	delete(s.Began, name)
	delete(s.Refused, name)
}

// resume ends what a write of name that was cut left, by what the file has now:
// live, nil for none, and here, whether it has any. It tells whether the file
// lacks it only for that.
func (s state) resume(name string, here bool, live *Form) (halfway bool) {
	m, ok := s.Began[name]
	switch {
	case !ok:
		return false
	case m.Added && live != nil && less(live.Shape, m.Shape):
		s.agree(name, m.Shape, live.Shape) // as this build of Claude Code has what was written
	case m.Added:
		s.agree(name, m.Shape, m.Shape) // what it is now is its owner's, or that it is gone
	case here:
		delete(s.Began, name)
	default:
		return true
	}
	return false
}

// less tells whether the server a is b, or b with some of its members gone.
func less(a, b string) bool {
	x, err1 := object(json.RawMessage(a))
	y, err2 := object(json.RawMessage(b))
	return err1 == nil && err2 == nil && within(x, y)
}

func within(a, b any) bool {
	x, ok1 := a.(map[string]any)
	y, ok2 := b.(map[string]any)
	if !ok1 || !ok2 {
		return reflect.DeepEqual(a, b)
	}
	for k, v := range x {
		if w, ok := y[k]; !ok || !within(v, w) {
			return false
		}
	}
	return true
}

// forget takes name as gone from both sides.
func (s state) forget(name string) {
	s.was(name)
	delete(s.Out, name)
	delete(s.Base, name)
	delete(s.Began, name)
	delete(s.Refused, name)
}

func idsIn(shape string) map[string]bool {
	out := map[string]bool{}
	for _, id := range Named([]byte(shape)) {
		out[id] = true
	}
	return out
}

// lately are the times of the last day that a key was written out of name.
func (s state) lately(name string, now time.Time) []int64 {
	return slices.DeleteFunc(slices.Clone(s.Rewritten[name]), func(at int64) bool { return now.Unix()-at > 24*60*60 })
}

// Named are the ids that a declaration names, whichever of two sides in
// conflict does, sorted: a key is not let go while any of them may be chosen.
func Named(data []byte) []string {
	ids := map[string]bool{}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if id, ok := idOf(x); ok && id != Unkept && id != Old {
				ids[id] = true
			}
			for _, in := range x {
				walk(in)
			}
		case []any:
			for _, in := range x {
				walk(in)
			}
		}
	}
	var v any
	if json.Unmarshal(data, &v) == nil {
		walk(v)
	}
	return slices.Sorted(maps.Keys(ids))
}
