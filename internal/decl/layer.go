package decl

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

// What a render and a capture need of a layer (design 35): its parts, and
// the edits of its sets and removals that Set does not make. Each edit is a
// person's, written in normal form, and published by the next cycle.

// Layer is a declaration taken apart for reading.
type Layer struct {
	// Units are the agreed units that have a value, by pointer, each its
	// canonical JSON. Undecided are the units in conflict, which have none.
	Units     map[string]string
	Undecided map[string]bool
	// Sets are the file's sets, by pointer, their elements sorted. One with
	// no element is there only where that says something (autoMode's lists).
	Sets map[string][]string
	// RemovedUnits and RemovedElements, the second by the set's pointer, are
	// what the layer takes away of what the layers below it give.
	// RemovedUnknown are removals that name neither, which take nothing away:
	// an older release takes any pointer.
	RemovedUnits    map[string]bool
	RemovedElements map[string][]string
	RemovedUnknown  []string
}

// Read takes the declaration at path p apart; nil data is an empty one. An
// error matches ErrShape.
func Read(p string, data []byte) (Layer, error) {
	f, err := parse(p, data, false)
	if err != nil {
		return Layer{}, err
	}
	l := Layer{Units: map[string]string{}, Undecided: map[string]bool{}, Sets: map[string][]string{},
		RemovedUnits: map[string]bool{}, RemovedElements: map[string][]string{}}
	for ptr, u := range f.units {
		switch {
		case u.conflict:
			l.Undecided[ptr] = true
		case u.value != absent:
			l.Units[ptr] = u.value
		}
	}
	for ptr, elements := range f.sets {
		if len(elements) > 0 || f.emptied(ptr) {
			l.Sets[ptr] = slices.Sorted(maps.Keys(elements))
		}
	}
	for _, ptr := range slices.Sorted(maps.Keys(f.removed)) {
		parts, err := tokens(ptr)
		switch {
		case err != nil || removable(p, ptr) != nil:
			l.RemovedUnknown = append(l.RemovedUnknown, ptr)
		case f.kind.isSet(parts[:len(parts)-1]):
			set := Pointer(parts[:len(parts)-1]...)
			l.RemovedElements[set] = append(l.RemovedElements[set], parts[len(parts)-1])
		default:
			l.RemovedUnits[ptr] = true
		}
	}
	return l, nil
}

// KeepsEmpty tells whether the set at pointer set says something when it
// holds no element: autoMode's lists.
func KeepsEmpty(set string) bool { return keepsEmpty(set) }

// Canonical returns v as a settings layer keeps and compares the value of
// the unit at ptr; "" for an event with no hooks, which is none.
func Canonical(ptr string, v []byte) (string, error) { return settingsLayer.canonical(ptr, v) }

// Pointer is the JSON Pointer of reference tokens, each escaped: a unit's,
// or a set element's, the element the last token.
func Pointer(parts ...string) string {
	var b strings.Builder
	for _, p := range parts {
		b.WriteString("/" + escape(p))
	}
	return b.String()
}

// Tokens are a pointer's reference tokens, as written before escaping; an
// error when this program would not write ptr so.
func Tokens(ptr string) ([]string, error) { return tokens(ptr) }

var (
	// errNoSet reports a pointer that names no set of its file.
	errNoSet = errors.New("names no set")
	// errNoText reports a rule that is not UTF-8, which JSON cannot hold: it
	// would be written as another.
	errNoText = errors.New("decl: a rule is text, in UTF-8")
)

// Editor makes several edits of one declaration, read and written once.
type Editor struct {
	path string
	f    *file
}

// Open returns an editor of the declaration at path p; nil data is an empty
// one. An error matches ErrShape.
func Open(p string, data []byte) (*Editor, error) {
	f, err := parse(p, data, false)
	if err != nil {
		return nil, err
	}
	return &Editor{path: p, f: f}, nil
}

// Bytes is the declaration as edited, in normal form.
func (e *Editor) Bytes() ([]byte, error) { return e.f.encode() }

// edit makes one edit of the declaration at path p.
func edit(p string, data []byte, op func(*Editor) error) ([]byte, error) {
	e, err := Open(p, data)
	if err != nil {
		return nil, err
	}
	if err := op(e); err != nil {
		return nil, err
	}
	return e.Bytes()
}

// set checks that ptr names a set of the declaration.
func (e *Editor) set(ptr string) error {
	parts, err := tokens(ptr)
	if err != nil {
		return fmt.Errorf("decl: %w", err)
	}
	if !e.f.kind.isSet(parts) {
		return fmt.Errorf("decl: %s %w of %s", ptr, errNoSet, e.path)
	}
	return nil
}

// Set is the function Set's.
func (e *Editor) Set(ptr string, value json.RawMessage) error { return e.f.set(e.path, ptr, value) }

// AddElement is the function AddElement's.
func (e *Editor) AddElement(set, element string) error {
	if err := e.set(set); err != nil {
		return err
	}
	if !utf8.ValidString(element) {
		return errNoText
	}
	if e.f.sets[set] == nil {
		e.f.sets[set] = map[string]bool{}
	}
	e.f.sets[set][element] = true
	return nil
}

// RemoveElement is the function RemoveElement's.
func (e *Editor) RemoveElement(set, element string) error {
	if err := e.set(set); err != nil {
		return err
	}
	delete(e.f.sets[set], element)
	return nil
}

// DeclareSet is the function DeclareSet's.
func (e *Editor) DeclareSet(set string) error {
	if err := e.set(set); err != nil {
		return err
	}
	if !keepsEmpty(set) {
		return fmt.Errorf("decl: %s of %s is not written when it is empty", set, e.path)
	}
	if e.f.sets[set] == nil {
		e.f.sets[set] = map[string]bool{}
	}
	return nil
}

// DropSet is the function DropSet's.
func (e *Editor) DropSet(set string) error {
	if err := e.set(set); err != nil {
		return err
	}
	delete(e.f.sets, set)
	return nil
}

// DropEmpty takes the set away when it is there with no element.
func (e *Editor) DropEmpty(set string) {
	if elements, ok := e.f.sets[set]; ok && len(elements) == 0 {
		delete(e.f.sets, set)
	}
}

// AddRemoval is the function AddRemoval's.
func (e *Editor) AddRemoval(ptr string) error {
	if err := removable(e.path, ptr); err != nil {
		return err
	}
	if !utf8.ValidString(ptr) {
		return errNoText
	}
	e.f.removed[ptr] = true
	return nil
}

// DropRemoval is the function DropRemoval's.
func (e *Editor) DropRemoval(ptr string) { delete(e.f.removed, ptr) }

// AddElement adds element to the set at pointer set of the declaration at
// path p; one there already is left.
func AddElement(p string, data []byte, set, element string) ([]byte, error) {
	return edit(p, data, func(e *Editor) error { return e.AddElement(set, element) })
}

// RemoveElement takes element out of the set; one not there is no error. A
// set whose emptiness says something is left there empty when its last
// element goes: DropSet takes it away whole.
func RemoveElement(p string, data []byte, set, element string) ([]byte, error) {
	return edit(p, data, func(e *Editor) error { return e.RemoveElement(set, element) })
}

// DeclareSet makes the set one the file holds even with no element, which
// only autoMode's lists can be; any other is an error, as its emptiness says
// nothing and is not written.
func DeclareSet(p string, data []byte, set string) ([]byte, error) {
	return edit(p, data, func(e *Editor) error { return e.DeclareSet(set) })
}

// DropSet takes the set away with every element it has.
func DropSet(p string, data []byte, set string) ([]byte, error) {
	return edit(p, data, func(e *Editor) error { return e.DropSet(set) })
}

// AddRemoval makes the layer at path p take away what the layers below give
// at ptr: a unit, or an element of a set. It does not touch the layer's own
// member there, which a render gives all the same. A pointer that names
// neither, or a file with no layer below, is an error matching ErrShape.
func AddRemoval(p string, data []byte, ptr string) ([]byte, error) {
	return edit(p, data, func(e *Editor) error { return e.AddRemoval(ptr) })
}

// DropRemoval takes a removal away, whatever it names; one not there is no
// error.
func DropRemoval(p string, data []byte, ptr string) ([]byte, error) {
	return edit(p, data, func(e *Editor) error { e.DropRemoval(ptr); return nil })
}
