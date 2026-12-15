// Package decl merges the declarations the config group carries (design,
// milestone 4, step 14c): small JSON files Ruki writes, merged three ways by
// unit, never by lines and never whole.
//
// A file is a JSON object. Its units are found by the file's path:
//   - in a settings layer (shared/settings.json, profiles/<id>/settings.json
//     and local.json, machines/<m>/<id>/settings.json and local.json),
//     permissions and autoMode are objects whose lists of rules are sets of
//     strings and whose other members are units; enabledPlugins,
//     extraKnownMarketplaces, modelSettings, env and hooks are maps, each
//     entry a unit; every other member is a unit;
//   - in profiles/<id>/profile.json, shared is a set and links a map;
//   - in machines/<m>/apply.json, loop and keeps are sets;
//   - in skills/updates.json, trusted is a set;
//   - in any other file, each member is a unit.
//
// A unit is agreed (a value, or none, and a generation) or in conflict (two
// values or more, and a generation). Merging two sides over their base: equal
// sides take it; a side equal to the base takes the other; otherwise the
// union of the sides' values, at the higher generation, agreed when one value
// is left. Only a resolution raises a generation, never a merge: Resolve and
// Set make one, and Edited makes one of a person's edit of a conflicted unit.
// A set merges by element: an element is kept when both sides keep it or one
// adds it, and goes when either removes it. The fold of any number of sides,
// in any order and grouping, gives one file (design 28, R1; checked against a
// reference written apart, testdata/reference.py).
//
// In the file, an agreed unit is its member (no member when it has no
// value); a conflicted unit has no member, and its values are under
// "$ruki"."conflicts" by JSON Pointer; a generation above zero is under
// "$ruki"."generations"; a layer's removal of what the layers below it give
// is its pointer in "$ruki"."removed", a set: a unit's, or a set element's,
// /<key>/<list>/<element>, the element whole as one reference token, never an
// index (design 35). A file is in normal form when it is encoded as Encode
// encodes it, with sets sorted and without duplicates. Numbers are compared
// as written: 1 and 1.0 are two values.
//
// An empty array or object is no value, and is dropped, but in a settings
// layer: there a unit's value is kept as it was written, its empty parts too,
// because one can say what its absence does not (a hook handler's "args": []
// runs its command with no shell, "allowedMcpServers": [] blocks every
// server), and no list of such places would be whole (design 35, S8). What
// holds units or rules is still nothing when it is empty: a map, an event
// with no hooks, a set; but for autoMode's lists, which take the place of the
// built-in rules.
package decl

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"path"
	"slices"
	"strings"
)

// Reserved is the member that holds what a file says of its units.
const Reserved = "$ruki"

// kind is how a file's members are taken apart.
type kind int

const (
	plain kind = iota
	settingsLayer
	profileFile
	applyFile
	updatesFile
)

// settingsSets are the members of a settings layer's objects that are sets.
var settingsSets = map[string]map[string]bool{
	"permissions": {"allow": true, "deny": true, "ask": true, "additionalDirectories": true},
	"autoMode":    {"allow": true, "soft_deny": true, "hard_deny": true, "environment": true},
}

// settingsMaps are the members of a settings layer that are maps of units.
var settingsMaps = map[string]bool{"enabledPlugins": true, "extraKnownMarketplaces": true, "modelSettings": true,
	"env": true, "hooks": true}

// kindOf finds a file's kind by its path in the root, with forward slashes.
// The table is fixed: a later step may add patterns for paths that do not
// exist yet, never change a path's units (design 28, R11).
func kindOf(p string) kind {
	parts := strings.Split(path.Clean(p), "/")
	switch {
	case len(parts) == 2 && parts[0] == "shared" && parts[1] == "settings.json":
		return settingsLayer
	case len(parts) == 3 && parts[0] == "profiles" && (parts[2] == "settings.json" || parts[2] == "local.json"):
		return settingsLayer
	case len(parts) == 4 && parts[0] == "machines" && (parts[3] == "settings.json" || parts[3] == "local.json"):
		return settingsLayer
	case len(parts) == 3 && parts[0] == "profiles" && parts[2] == "profile.json":
		return profileFile
	case len(parts) == 3 && parts[0] == "machines" && parts[2] == "apply.json":
		return applyFile
	case len(parts) == 2 && parts[0] == "skills" && parts[1] == "updates.json":
		return updatesFile
	}
	return plain
}

// isSet tells whether parts, a pointer's tokens, name a set of a file of
// kind k.
func (k kind) isSet(parts []string) bool {
	switch k {
	case settingsLayer:
		if len(parts) != 2 {
			return false
		}
		return settingsSets[parts[0]][parts[1]]
	case profileFile:
		return len(parts) == 1 && parts[0] == "shared"
	case applyFile:
		return len(parts) == 1 && (parts[0] == "loop" || parts[0] == "keeps")
	case updatesFile:
		return len(parts) == 1 && parts[0] == "trusted"
	}
	return false
}

// keepsEmpty tells whether the set at ptr, which only a settings layer has
// there, is kept when it holds no element: autoMode's lists, which take the place of the built-in rules, so an empty
// one may mean none of them where its absence means all (design 35, S8: the
// documentation says the first and not the second; kept, it says what the
// person wrote either way).
func keepsEmpty(ptr string) bool { return strings.HasPrefix(ptr, "/autoMode/") }

// absent is a unit's value when it has none: no JSON text is empty.
const absent = ""

// unit is a unit's state: agreed (value, or absent) or in conflict (values,
// each the canonical JSON of {"value": v} or {"absent": true}, sorted), at a
// generation.
type unit struct {
	conflict bool
	value    string
	values   []string
	gen      int64
}

func (u unit) equal(o unit) bool {
	return u.conflict == o.conflict && u.value == o.value && slices.Equal(u.values, o.values) && u.gen == o.gen
}

// none is a unit that has no value at generation zero: not written.
func (u unit) none() bool { return !u.conflict && u.value == absent && u.gen == 0 }

// entries returns the unit's values as conflict entries.
func (u unit) entries() []string {
	if u.conflict {
		return u.values
	}
	return []string{entryOf(u.value)}
}

func entryOf(value string) string {
	if value == absent {
		return `{"absent":true}`
	}
	return `{"value":` + value + `}`
}

// entryValue returns the value of an entry entryOf wrote.
func entryValue(entry string) string {
	if entry == entryOf(absent) {
		return absent
	}
	return strings.TrimSuffix(strings.TrimPrefix(entry, `{"value":`), "}")
}

// valueOf returns the value an entry of the unit at ptr holds, read from a
// file of kind k, absent for {"absent": true}. An entry is exactly one of
// those two objects, spelled so: found by the independent review of step
// 14c2, {"Value": 1} beside {"value": 1} counted one value twice.
func (k kind) valueOf(ptr string, entry []byte) (string, error) {
	m, err := object(entry)
	if err != nil {
		return "", err
	}
	if len(m) != 1 {
		return "", errors.New(`an entry is {"value": v} or {"absent": true}`)
	}
	if v, ok := m["value"]; ok {
		c, err := k.canonical(ptr, v)
		if err != nil {
			return "", err
		}
		if c == absent {
			return "", errors.New("an entry's value is not empty")
		}
		return c, nil
	}
	if a, ok := m["absent"]; ok && string(bytes.TrimSpace(a)) == "true" {
		return absent, nil
	}
	return "", errors.New(`an entry is {"value": v} or {"absent": true}`)
}

// mergeUnit merges two sides of a unit over its base (design 28, R1).
func mergeUnit(a, b, o unit) unit {
	switch {
	case a.equal(b):
		return a
	case a.equal(o):
		return b
	case b.equal(o):
		return a
	}
	set := map[string]bool{}
	for _, e := range a.entries() {
		set[e] = true
	}
	for _, e := range b.entries() {
		set[e] = true
	}
	values := slices.Sorted(maps.Keys(set))
	gen := max(a.gen, b.gen)
	if len(values) == 1 {
		return unit{value: entryValue(values[0]), gen: gen}
	}
	return unit{conflict: true, values: values, gen: gen}
}

// mergeElement merges an element's presence in a set: never a conflict.
func mergeElement(a, b, o bool) bool {
	if a == b || b == o {
		return a
	}
	return b
}

// file is a declaration taken apart.
type file struct {
	kind    kind
	units   map[string]unit
	sets    map[string]map[string]bool
	removed map[string]bool
}

func newFile(k kind) *file {
	return &file{kind: k, units: map[string]unit{}, sets: map[string]map[string]bool{}, removed: map[string]bool{}}
}

// emptied tells whether the file holds the set at ptr with no element, where
// that says something.
func (f *file) emptied(ptr string) bool {
	elements, ok := f.sets[ptr]
	return ok && len(elements) == 0 && keepsEmpty(ptr)
}

// ErrShape reports a declaration that is not one: it does not parse, or a
// member is not of the shape its path says.
var ErrShape = errors.New("decl: not a declaration")

func shapeErr(p, format string, args ...any) error {
	return fmt.Errorf("%w: %s: %s", ErrShape, p, fmt.Sprintf(format, args...))
}

// bom is what PowerShell 5.1 writes before UTF-8 text: taken as no byte of
// the declaration.
var bom = []byte("\xef\xbb\xbf")

// parse takes the declaration at path p apart; nil data is an empty file.
// handEdit takes a member written beside its own conflict as the person's
// choice (Edited); otherwise that is no declaration.
func parse(p string, data []byte, handEdit bool) (*file, error) {
	k := kindOf(p)
	f := newFile(k)
	if data == nil {
		return f, nil
	}
	data = bytes.TrimPrefix(data, bom)
	if err := noDuplicates(data); err != nil {
		return nil, shapeErr(p, "%v", err)
	}
	top, err := object(data)
	if err != nil {
		return nil, shapeErr(p, "%v", err)
	}
	for _, name := range slices.Sorted(maps.Keys(top)) {
		if name == Reserved {
			continue
		}
		v := top[name]
		ptr := "/" + escape(name)
		switch {
		case k == settingsLayer && settingsSets[name] != nil:
			members, err := object(v)
			if err != nil {
				return nil, shapeErr(p, "%s is not an object", name)
			}
			for _, m := range slices.Sorted(maps.Keys(members)) {
				sub := ptr + "/" + escape(m)
				if settingsSets[name][m] {
					if err := f.addSet(sub, members[m]); err != nil {
						return nil, shapeErr(p, "%s: %v", sub, err)
					}
					continue
				}
				if err := f.addUnit(sub, members[m]); err != nil {
					return nil, shapeErr(p, "%s: %v", sub, err)
				}
			}
		case k == settingsLayer && settingsMaps[name], k == profileFile && name == "links":
			entries, err := object(v)
			if err != nil {
				return nil, shapeErr(p, "%s is not an object", name)
			}
			for _, e := range slices.Sorted(maps.Keys(entries)) {
				if err := f.addUnit(ptr+"/"+escape(e), entries[e]); err != nil {
					return nil, shapeErr(p, "%s: %v", ptr, err)
				}
			}
		case k.isSet([]string{name}):
			if err := f.addSet(ptr, v); err != nil {
				return nil, shapeErr(p, "%s: %v", ptr, err)
			}
		default:
			if err := f.addUnit(ptr, v); err != nil {
				return nil, shapeErr(p, "%s: %v", ptr, err)
			}
		}
	}
	if raw, ok := top[Reserved]; ok {
		if err := f.addReserved(p, raw, handEdit); err != nil {
			return nil, err
		}
	}
	return f, nil
}

func (f *file) addUnit(ptr string, v json.RawMessage) error {
	c, err := f.kind.canonical(ptr, v)
	if err != nil {
		return err
	}
	if c != absent {
		f.units[ptr] = unit{value: c}
	}
	return nil
}

// addSet takes a set: a list of strings, never null (found by the
// independent review of step 14c2: "allow": null was taken for an empty set).
func (f *file) addSet(ptr string, v json.RawMessage) error {
	t := bytes.TrimSpace(v)
	var elements []string
	if len(t) == 0 || t[0] != '[' || json.Unmarshal(t, &elements) != nil {
		return errors.New("a set is a list of strings")
	}
	set := map[string]bool{}
	for _, e := range elements {
		set[e] = true
	}
	f.sets[ptr] = set
	return nil
}

// addReserved reads "$ruki", spelled exactly: its members, a conflict's and an
// entry's (found by the independent review of step 14c2: "Removed" beside
// "removed" dropped one, case being ignored).
func (f *file) addReserved(p string, raw json.RawMessage, handEdit bool) error {
	r, err := exactly(raw, "conflicts", "generations", "removed")
	if err != nil {
		return shapeErr(p, "%s: %v", Reserved, err)
	}
	if raw, ok := r["conflicts"]; ok {
		conflicts, err := object(raw)
		if err != nil {
			return shapeErr(p, "%s.conflicts: %v", Reserved, err)
		}
		for _, ptr := range slices.Sorted(maps.Keys(conflicts)) {
			if !unitPointer(p, ptr) {
				return shapeErr(p, "%s names no unit of this file", ptr)
			}
			c, err := exactly(conflicts[ptr], "generation", "values")
			if err != nil {
				return shapeErr(p, "%s: %v", ptr, err)
			}
			var gen int64
			if err := json.Unmarshal(c["generation"], &gen); err != nil || gen < 0 {
				return shapeErr(p, "%s: a conflict's generation is a whole number, zero or more", ptr)
			}
			var values []json.RawMessage
			if err := json.Unmarshal(c["values"], &values); err != nil {
				return shapeErr(p, "%s: a conflict's values are a list", ptr)
			}
			set := map[string]bool{}
			for _, raw := range values {
				v, err := f.kind.valueOf(ptr, raw)
				if err != nil {
					return shapeErr(p, "%s: %v", ptr, err)
				}
				set[entryOf(v)] = true
			}
			if len(set) < 2 {
				return shapeErr(p, "%s: a conflict holds two values or more", ptr)
			}
			if _, ok := f.units[ptr]; ok {
				if handEdit {
					continue // the member written is the person's choice
				}
				return shapeErr(p, "%s is in conflict and has a value", ptr)
			}
			f.units[ptr] = unit{conflict: true, values: slices.Sorted(maps.Keys(set)), gen: gen}
		}
	}
	if raw, ok := r["generations"]; ok {
		var gens map[string]int64
		if err := json.Unmarshal(raw, &gens); err != nil || gens == nil {
			return shapeErr(p, "%s.generations: a map of whole numbers", Reserved)
		}
		for _, ptr := range slices.Sorted(maps.Keys(gens)) {
			g := gens[ptr]
			if g < 1 || !unitPointer(p, ptr) {
				return shapeErr(p, "%s: a generation is above zero, of a unit of this file", ptr)
			}
			u := f.units[ptr]
			if u.conflict {
				return shapeErr(p, "%s: a conflict's generation is in the conflict", ptr)
			}
			u.gen = g
			f.units[ptr] = u
		}
	}
	if raw, ok := r["removed"]; ok {
		var removed []string
		if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] != '[' || json.Unmarshal(t, &removed) != nil {
			return shapeErr(p, "%s.removed: a list of pointers", Reserved)
		}
		for _, ptr := range removed {
			if _, err := tokens(ptr); err != nil {
				return shapeErr(p, "%s.removed: %v", Reserved, err)
			}
			f.removed[ptr] = true
		}
	}
	return nil
}

// exactly reads an object whose members are among names, spelled so.
func exactly(raw json.RawMessage, names ...string) (map[string]json.RawMessage, error) {
	m, err := object(raw)
	if err != nil {
		return nil, err
	}
	for k := range m {
		if !slices.Contains(names, k) {
			return nil, fmt.Errorf("%q is no member of it", k)
		}
	}
	return m, nil
}

// unitPointer tells whether ptr names a unit of a file at path p, written as
// this program writes it: found by the independent review of step 14c2, /a~2b
// and /a~02b named one member.
func unitPointer(p, ptr string) bool {
	parts, err := tokens(ptr)
	if err != nil {
		return false
	}
	k := kindOf(p)
	if k.isSet(parts) {
		return false
	}
	switch k {
	case settingsLayer:
		switch {
		case len(parts) == 1:
			return settingsSets[parts[0]] == nil && !settingsMaps[parts[0]] && parts[0] != Reserved
		case len(parts) == 2:
			return settingsSets[parts[0]] != nil || settingsMaps[parts[0]]
		}
		return false
	case profileFile:
		return len(parts) == 1 && parts[0] != "links" && parts[0] != Reserved || len(parts) == 2 && parts[0] == "links"
	}
	return len(parts) == 1 && parts[0] != Reserved
}

// Merge merges two versions of the declaration at path p, a and b, over
// their base; a nil base is no common ancestor, merged over an empty file.
// Both versions are present: a deleted file is the engine's to decide, by
// name. It returns the merge in normal form. A version that is not a
// declaration is an error matching ErrShape.
func Merge(p string, base, a, b []byte) ([]byte, error) {
	if a == nil || b == nil {
		return nil, errors.New("decl: a merge is of two versions present")
	}
	fo, err := parse(p, base, false)
	if err != nil {
		return nil, err
	}
	fa, err := parse(p, a, false)
	if err != nil {
		return nil, err
	}
	fb, err := parse(p, b, false)
	if err != nil {
		return nil, err
	}
	out := newFile(kindOf(p))
	for ptr := range union(fa.units, fb.units, fo.units) {
		if u := mergeUnit(fa.units[ptr], fb.units[ptr], fo.units[ptr]); !u.none() {
			out.units[ptr] = u
		}
	}
	for ptr := range union(fa.sets, fb.sets, fo.sets) {
		elements := map[string]bool{}
		for e := range union(fa.sets[ptr], fb.sets[ptr], fo.sets[ptr]) {
			if mergeElement(fa.sets[ptr][e], fb.sets[ptr][e], fo.sets[ptr][e]) {
				elements[e] = true
			}
		}
		// A set left with no element is kept as an empty one only when a
		// side wrote it so, merged as an element is. Two sides that each
		// removed the other's last element leave none, as they always did: a
		// merge of files with no empty set is the one every release makes, or
		// two machines of two releases would each publish its own.
		if len(elements) > 0 || mergeElement(fa.emptied(ptr), fb.emptied(ptr), fo.emptied(ptr)) {
			out.sets[ptr] = elements
		}
	}
	for ptr := range union(fa.removed, fb.removed, fo.removed) {
		if mergeElement(fa.removed[ptr], fb.removed[ptr], fo.removed[ptr]) {
			out.removed[ptr] = true
		}
	}
	return out.encode()
}

func union[V any](ms ...map[string]V) map[string]bool {
	out := map[string]bool{}
	for _, m := range ms {
		for k := range m {
			out[k] = true
		}
	}
	return out
}

// Declaration tells whether p, a path in the config root with forward
// slashes, is a declaration of the root's layout (design 28): a settings
// layer, a profile's profile.json, mcp.json or launch-env.json, a machine's
// profiles.json or apply.json, or the skills' locked.json, clones.json,
// versions.json and updates.json (design 50). Every other
// file, as one carried as a file under files/, is no declaration: it merges
// as any file does, and travels as it is (found by the independent review
// of step 14c3: a carried keybindings.json was rewritten, and a carried
// array held for good).
func Declaration(p string) bool {
	if p != path.Clean(p) {
		return false
	}
	parts := strings.Split(p, "/")
	switch {
	case kindOf(p) != plain:
		return true
	case len(parts) == 3 && parts[0] == "profiles" && (parts[2] == "mcp.json" || parts[2] == "launch-env.json"):
		return true
	case len(parts) == 3 && parts[0] == "machines" && parts[2] == "profiles.json":
		return true
	case len(parts) == 2 && parts[0] == "skills" && (parts[1] == "locked.json" || parts[1] == "clones.json" || parts[1] == "versions.json"):
		return true
	}
	return false
}

// Normal returns the declaration at path p in normal form, or an error
// matching ErrShape.
func Normal(p string, data []byte) ([]byte, error) {
	f, err := parse(p, data, false)
	if err != nil {
		return nil, err
	}
	return f.encode()
}

// IsNormal tells whether data is the declaration at path p in normal form:
// the only form the config group publishes (design 28, R3).
func IsNormal(p string, data []byte) bool {
	n, err := Normal(p, data)
	return err == nil && bytes.Equal(n, data)
}

// Edited returns a person's edit of the declaration at path p as the config
// group publishes it, given the version last synchronized (nil for a file
// new). Found by the independent review of step 14c2: a person resolves a
// conflict by writing the member and taking the conflict away, which left the
// unit at its generation, and the fold lost the edit or split. Here:
//   - a unit in conflict that the person changed (a member written, beside
//     the conflict or instead of it, or the conflict taken away) is a
//     resolution, at the next generation;
//   - a conflict's values are not edited, nor a conflict made, by hand;
//   - a generation taken away by hand is the synchronized one;
//   - a removal written by hand names what a layer below can give: a unit, or
//     a set's element (removable). One that came from the group is left as it
//     is, whatever it names: every release takes it;
//   - a byte order mark is dropped; the result is in normal form.
func Edited(p string, synced, edited []byte) ([]byte, error) {
	s, err := parse(p, synced, false)
	if err != nil {
		return nil, err
	}
	e, err := parse(p, edited, true)
	if err != nil {
		return nil, err
	}
	for ptr := range union(s.units, e.units) {
		was, now := s.units[ptr], e.units[ptr]
		switch {
		case was.conflict && now.conflict:
			if !slices.Equal(was.values, now.values) {
				return nil, shapeErr(p, "%s: a conflict's values are not edited by hand: resolve it, or leave it", ptr)
			}
			now = was
		case was.conflict:
			if was.gen == math.MaxInt64 {
				return nil, shapeErr(p, "%s: its generation is at its end", ptr)
			}
			now.gen = was.gen + 1
		case now.conflict:
			return nil, shapeErr(p, "%s: a conflict is made by a merge, not by hand", ptr)
		default:
			now.gen = max(now.gen, was.gen)
		}
		if now.none() {
			delete(e.units, ptr)
		} else {
			e.units[ptr] = now
		}
	}
	for _, ptr := range slices.Sorted(maps.Keys(e.removed)) {
		if !s.removed[ptr] {
			if err := removable(p, ptr); err != nil {
				return nil, err
			}
		}
	}
	return e.encode()
}

// removable tells whether ptr, in the layer at path p, names something the
// layers below it can give: a unit, or an element of a set. The lowest layers
// are shared/settings.json, and a profile's local.json, which has no shared
// one; the other declarations are no layers.
func removable(p, ptr string) error {
	k := kindOf(p)
	parts, err := tokens(ptr)
	clean := path.Clean(p)
	switch {
	case err != nil:
		return shapeErr(p, "%s.removed: %v", Reserved, err)
	case k != settingsLayer, strings.HasPrefix(clean, "shared/"), strings.HasPrefix(clean, "profiles/") && path.Base(clean) == "local.json":
		return shapeErr(p, "%s.removed: no layer is below this file, so it removes nothing", Reserved)
	case k.isSet(parts[:len(parts)-1]):
		return nil
	case !unitPointer(p, ptr):
		return shapeErr(p, "%s.removed: %s names no setting, nor a rule of a list as /permissions/allow/<the rule>", Reserved, ptr)
	}
	return nil
}

// encode writes the file back together, in normal form.
func (f *file) encode() ([]byte, error) {
	top := map[string]any{}
	set := func(parts []string, v any) {
		if len(parts) == 1 {
			top[parts[0]] = v
			return
		}
		m, ok := top[parts[0]].(map[string]any)
		if !ok {
			m = map[string]any{}
			top[parts[0]] = m
		}
		m[parts[1]] = v
	}
	r := map[string]any{}
	conflicts, generations := map[string]any{}, map[string]any{}
	for _, ptr := range slices.Sorted(maps.Keys(f.units)) {
		u := f.units[ptr]
		parts, err := tokens(ptr)
		if err != nil {
			return nil, err
		}
		if u.conflict {
			values := make([]any, len(u.values))
			for i, e := range u.values {
				values[i] = json.RawMessage(e)
			}
			conflicts[ptr] = map[string]any{"generation": u.gen, "values": values}
			continue
		}
		if u.gen > 0 {
			generations[ptr] = u.gen
		}
		if u.value != absent {
			set(parts, json.RawMessage(u.value))
		}
	}
	for _, ptr := range slices.Sorted(maps.Keys(f.sets)) {
		if len(f.sets[ptr]) == 0 && !f.emptied(ptr) {
			continue
		}
		parts, err := tokens(ptr)
		if err != nil {
			return nil, err
		}
		set(parts, append([]string{}, slices.Sorted(maps.Keys(f.sets[ptr]))...))
	}
	if len(conflicts) > 0 {
		r["conflicts"] = conflicts
	}
	if len(generations) > 0 {
		r["generations"] = generations
	}
	if len(f.removed) > 0 {
		r["removed"] = slices.Sorted(maps.Keys(f.removed))
	}
	if len(r) > 0 {
		top[Reserved] = r
	}
	// Nothing is left to drop: each unit's value is canonical, and a map or
	// an object is written only with a member.
	data, err := json.Marshal(top)
	if err != nil {
		return nil, err
	}
	x, err := decode(data)
	if err != nil {
		return nil, err
	}
	return Encode(x)
}

// prune drops every empty array and object in x; ok is false when x itself
// is left empty. A null is a value, kept.
func prune(x any) (any, bool) {
	switch t := x.(type) {
	case map[string]any:
		for k, v := range t {
			if kept, ok := prune(v); ok {
				t[k] = kept
			} else {
				delete(t, k)
			}
		}
		return t, len(t) > 0
	case []any:
		out := t[:0]
		for _, v := range t {
			if kept, ok := prune(v); ok {
				out = append(out, kept)
			}
		}
		return out, len(out) > 0
	}
	return x, true
}

// Encode writes v as a declaration is written: keys sorted, two spaces of
// indent, '<', '>' and '&' as they are, a final newline.
func Encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// canonical returns v, the value of the unit at ptr in a file of kind k, as
// canonical JSON: compact, keys sorted, numbers as written; absent when it is
// no value. Only a settings layer keeps what is empty in it.
func (k kind) canonical(ptr string, v json.RawMessage) (string, error) {
	x, err := decode(v)
	if err != nil {
		return "", err
	}
	if k == settingsLayer {
		if groups, ok := x.([]any); ok && len(groups) == 0 && strings.HasPrefix(ptr, "/hooks/") {
			return absent, nil
		}
	} else {
		var ok bool
		if x, ok = prune(x); !ok {
			return absent, nil
		}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(x); err != nil {
		return "", err
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

func decode(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var x any
	if err := dec.Decode(&x); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one value")
	}
	return x, nil
}

func object(data []byte) (map[string]json.RawMessage, error) {
	if _, err := decode(data); err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil || m == nil {
		return nil, errors.New("not an object")
	}
	return m, nil
}

// noDuplicates refuses an object anywhere in data that names a member twice:
// the last would win, and the file would say one thing and mean another.
func noDuplicates(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	type frame struct {
		obj  bool
		key  bool
		seen map[string]bool
	}
	var stack []frame
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{':
				stack = append(stack, frame{obj: true, key: true, seen: map[string]bool{}})
			case '[':
				stack = append(stack, frame{})
			default:
				stack = stack[:len(stack)-1]
				if n := len(stack); n > 0 && stack[n-1].obj {
					stack[n-1].key = true
				}
			}
			continue
		}
		n := len(stack)
		if n == 0 || !stack[n-1].obj {
			continue
		}
		top := &stack[n-1]
		if top.key {
			k, _ := tok.(string)
			if top.seen[k] {
				return fmt.Errorf("%q is a member twice", k)
			}
			top.seen[k] = true
			top.key = false
			continue
		}
		top.key = true
	}
}

// escape and tokens write and read a JSON Pointer's reference tokens (RFC
// 6901), refusing any spelling this program would not write.
func escape(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1") }

func tokens(ptr string) ([]string, error) {
	if !strings.HasPrefix(ptr, "/") {
		return nil, fmt.Errorf("%q is not a pointer", ptr)
	}
	parts := strings.Split(ptr[1:], "/")
	for i, p := range parts {
		t := strings.ReplaceAll(strings.ReplaceAll(p, "~1", "/"), "~0", "~")
		if escape(t) != p {
			return nil, fmt.Errorf("%q is not a pointer as this program writes it", ptr)
		}
		parts[i] = t
	}
	return parts, nil
}

// Value is one of a conflict's values.
type Value struct {
	// Absent is the value "no value".
	Absent bool
	// JSON is the value, canonical.
	JSON string
	// Digest is the first 8 hex of the SHA-256 of the entry's canonical
	// bytes ({"value":v} or {"absent":true}): what a person types to take it
	// (design 28, R12).
	Digest string
}

// Conflict is a unit in conflict.
type Conflict struct {
	Pointer    string
	Generation int64
	Values     []Value
}

// Conflicts lists the units of the declaration at path p in conflict.
func Conflicts(p string, data []byte) ([]Conflict, error) {
	f, err := parse(p, data, false)
	if err != nil {
		return nil, err
	}
	var out []Conflict
	for _, ptr := range slices.Sorted(maps.Keys(f.units)) {
		u := f.units[ptr]
		if !u.conflict {
			continue
		}
		c := Conflict{Pointer: ptr, Generation: u.gen}
		for _, e := range u.values {
			v := entryValue(e)
			sum := sha256.Sum256([]byte(e))
			c.Values = append(c.Values, Value{Absent: v == absent, JSON: v, Digest: hex.EncodeToString(sum[:4])})
		}
		out = append(out, c)
	}
	return out, nil
}

// ErrNoSuchValue reports a digest that names none of a conflict's values.
var ErrNoSuchValue = errors.New("decl: no value of the conflict has that digest")

// Resolve settles the unit at ptr of the declaration at path p: to the
// conflict's value whose digest starts take (4 hex or more, either case), or
// to no value when take is "absent"; the unit is agreed at the next
// generation (design 28, R1). A unit not in conflict is an error.
func Resolve(p string, data []byte, ptr, take string) ([]byte, error) {
	f, err := parse(p, data, false)
	if err != nil {
		return nil, err
	}
	u, ok := f.units[ptr]
	if !ok || !u.conflict {
		return nil, fmt.Errorf("decl: %s of %s is not in conflict", ptr, p)
	}
	take = strings.ToLower(take)
	chosen, found := "", false
	for _, e := range u.values {
		v := entryValue(e)
		sum := sha256.Sum256([]byte(e))
		if (take == "absent" && v == absent) || (take != "absent" && len(take) >= 4 && strings.HasPrefix(hex.EncodeToString(sum[:]), take)) {
			if found {
				return nil, fmt.Errorf("decl: %q names more than one value: give more of its digest", take)
			}
			chosen, found = v, true
		}
	}
	if !found {
		return nil, ErrNoSuchValue
	}
	if err := f.settle(ptr, chosen); err != nil {
		return nil, err
	}
	return f.encode()
}

// Set writes value (nil for no value) as the unit at ptr of the declaration
// at path p: a resolution, at the next generation, when the unit is in
// conflict (a capture of a value of the person's own, design 25 R3); an edit,
// at its generation, when it is agreed.
func Set(p string, data []byte, ptr string, value json.RawMessage) ([]byte, error) {
	return edit(p, data, func(e *Editor) error { return e.Set(ptr, value) })
}

func (f *file) set(p, ptr string, value json.RawMessage) error {
	if !unitPointer(p, ptr) {
		return fmt.Errorf("decl: %s names no unit of %s", ptr, p)
	}
	v := absent
	if value != nil {
		var err error
		if v, err = f.kind.canonical(ptr, value); err != nil {
			return err
		}
	}
	u := f.units[ptr]
	if u.conflict {
		return f.settle(ptr, v)
	}
	u.value = v
	if u.none() {
		delete(f.units, ptr)
	} else {
		f.units[ptr] = u
	}
	return nil
}

// settle makes the conflicted unit at ptr agreed on v at the next generation.
func (f *file) settle(ptr, v string) error {
	u := f.units[ptr]
	if u.gen == math.MaxInt64 {
		return fmt.Errorf("decl: %s: its generation is at its end", ptr)
	}
	f.units[ptr] = unit{value: v, gen: u.gen + 1}
	return nil
}

// Generation is a unit's generation, for tests and status.
func Generation(p string, data []byte, ptr string) (int64, error) {
	f, err := parse(p, data, false)
	if err != nil {
		return 0, err
	}
	return f.units[ptr].gen, nil
}
