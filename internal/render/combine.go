// Package render says what a profile's settings file must hold by the
// config group's declarations, and what of it goes to them (design 35). It
// is pure: it reads no file, no clock and no environment, and writes nothing.
//
// A profile's settings are three layers combined (Combine): the shared one,
// the profile's own, and what this machine keeps. They are compared with the
// file as it is and with what was last applied, setting by setting (Look):
// what the declarations changed is written into the file, keeping every byte
// it does not change (Patch), and what the app changed is captured into the
// profile's layer, or this machine's; what cannot be told, or must not leave
// the machine unread, is held.
package render

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/decl"
)

// Level is a layer's place, from the lowest to the highest.
type Level int

// The layers of a profile's settings.
const (
	Shared Level = iota
	Profile
	Machine
	levels int = iota
)

func (l Level) String() string { return [...]string{"shared", "profile", "machine"}[l] }

// Source is one layer's file: its path in the config root, and its bytes,
// nil when there is none.
type Source struct {
	Path string
	Data []byte
}

// Sources are a profile's three layers, by level.
type Sources [levels]Source

// ErrUndecided reports a layer that says nothing now: it is no declaration,
// or not in the form the group publishes, which the group's cycle holds. The
// whole file is left as it is (design 28, R3).
var ErrUndecided = errors.New("render: a layer of the profile does not read as the group publishes it")

// Given is a setting's value as the layers give it: canonical JSON, and the
// highest layer it comes from.
type Given struct {
	Value string
	From  Level
}

// Desired is what the layers say together.
type Desired struct {
	// Units are the settings the layers give, by pointer.
	Units map[string]Given
	// Undecided are the settings the layers give in conflict: neither written
	// nor taken away until a person settles them.
	Undecided map[string]bool
	// Sets are the lists the layers give, by pointer: each element with the
	// layers that give it, from the lowest. A list with no element is there
	// when one of the layers holds it so, and that says something.
	Sets map[string]map[string][]Level

	layers [levels]layer
}

// layer is one of them, as read.
type layer struct{ decl.Layer }

// Combine reads the layers and combines them, unit by unit, from the lowest
// to the highest (design 35, "Layers combined").
func Combine(s Sources) (Desired, error) {
	d := Desired{Units: map[string]Given{}, Undecided: map[string]bool{}, Sets: map[string]map[string][]Level{}}
	for i, src := range s {
		// Which, and not why: that names what is in it, which may be a rule,
		// or a credential.
		if src.Data != nil && !decl.IsNormal(src.Path, src.Data) {
			return Desired{}, fmt.Errorf("%w: %s", ErrUndecided, src.Path)
		}
		l, err := decl.Read(src.Path, src.Data)
		if err != nil {
			return Desired{}, fmt.Errorf("%w: %s", ErrUndecided, src.Path)
		}
		d.layers[i] = layer{l}
	}
	for i, l := range d.layers {
		level := Level(i)
		// What a layer takes away is what the ones below give: its own
		// members come after.
		for ptr := range l.RemovedUnits {
			delete(d.Units, ptr)
			delete(d.Undecided, ptr)
		}
		for set, elements := range l.RemovedElements {
			for _, e := range elements {
				delete(d.Sets[set], e)
			}
		}
		for ptr := range l.Undecided {
			d.Undecided[ptr] = true
			delete(d.Units, ptr)
		}
		for ptr, v := range l.Units {
			if !isHooks(ptr) {
				d.Units[ptr] = Given{Value: v, From: level}
				delete(d.Undecided, ptr)
				continue
			}
			// An event's hooks are every layer's: with one of them in
			// conflict, the list is not known.
			if d.Undecided[ptr] {
				continue
			}
			d.Units[ptr] = Given{Value: joinHooks(d.Units[ptr].Value, v), From: level}
		}
		for set, elements := range l.Sets {
			if d.Sets[set] == nil {
				d.Sets[set] = map[string][]Level{}
			}
			for _, e := range elements {
				d.Sets[set][e] = append(d.Sets[set][e], level)
			}
		}
	}
	for set, elements := range d.Sets {
		if len(elements) == 0 && !decl.KeepsEmpty(set) {
			delete(d.Sets, set)
		}
	}
	return d, nil
}

// isHooks tells whether a unit is an event's hooks.
func isHooks(ptr string) bool {
	parts, err := decl.Tokens(ptr)
	return err == nil && len(parts) == 2 && parts[0] == "hooks"
}

// joinHooks returns the matcher groups of two lists of an event's hooks,
// the lower layer's first, each group once. A value that is no list is the
// higher layer's alone.
func joinHooks(low, high string) string {
	var a, b []json.RawMessage
	if low == "" || json.Unmarshal([]byte(low), &a) != nil || json.Unmarshal([]byte(high), &b) != nil {
		return high
	}
	// Each group is a part of a canonical text, so it is canonical.
	var groups []string
	for _, g := range slices.Concat(a, b) {
		if !slices.Contains(groups, string(g)) {
			groups = append(groups, string(g))
		}
	}
	return "[" + strings.Join(groups, ",") + "]"
}
