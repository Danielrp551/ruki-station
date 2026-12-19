// Package mcp keeps the MCP servers of a profile and those the config group
// declares for it alike (design 54).
//
// A server is compared neither as Claude Code's file has it nor as it is
// declared, but in one form that both are brought to: with nothing empty, its
// type said, the home as a token, and the id of each key in the key's place.
// The values of keys are kept apart (mcpkey) and are in no form, error or
// text of this package.
package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/mcpkey"
)

// Form is a server in the form that is compared.
type Form struct {
	// Shape is the server as it is declared, canonical JSON: a key's place
	// holds its id, or Unkept for a value that none here is kept with.
	Shape string
	// Keys are the ids of its keys by field (mcpkey.HeaderField, EnvField);
	// Unkept, and Old in a declaration of an earlier release, which named a
	// variable and no id.
	Keys map[string]string
	// Place is where its keys go, "" for a server with none.
	Place mcpkey.Place
	// Open tells that a key is written in it as it is, and Wrapped that it has
	// this program's own form; Foreign, that the form names another machine's
	// program or folder, so that it gives no key here.
	Open, Wrapped, Foreign bool
	// values are those of the keys that are in the open. They are kept, and
	// said nowhere: behind a pointer, as what prints a form whole prints what
	// is in it, its own methods or not.
	values map[string]*string
}

// The two marks that stand for no id.
const (
	Unkept = "?"
	Old    = "old"
)

// Machine is what a form needs to know of the machine it is made on.
type Machine struct {
	// Home is the owner's, as settings spell it, and Folder its path.
	Home   aiconfig.Home
	Folder string
	// Exe is ruki-mcp, by its absolute path, and Ruki this program's folder.
	Exe, Ruki string
	// Windows tells how Claude Code's shell there reads a command.
	Windows bool
}

// Ring is the keys kept here, as a form needs them: by what each is, and which
// field each is for. A nil one knows none.
type Ring struct {
	ID    func(mcpkey.Key) (string, bool)
	Field func(id string) (string, bool)
}

// Left is why a server is left as it is, and neither captured nor written.
type Left struct{ Why string }

func (l Left) Error() string { return l.Why }

func left(format string, a ...any) error { return Left{Why: fmt.Sprintf(format, a...)} }

// path is the declaration every form is written as: its rules of what is empty
// and of the order of things are the group's.
const path = "profiles/x/mcp.json"

// nameForm is what Claude Code takes for a server's name.
var nameForm = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// reserved are the names that Claude Code keeps for itself.
var reserved = map[string]bool{"workspace": true}

// checkName tells why a server cannot have name, nil when it can.
func checkName(name string) error {
	if !nameForm.MatchString(name) || reserved[name] {
		return left("Claude Code takes no server of that name")
	}
	return nil
}

// Live is the form of a server as a profile's .claude.json has it, with the ids
// of the keys that kept has. Its error is a Left.
func Live(name string, entry json.RawMessage, m Machine, kept Ring) (Form, error) {
	if err := checkName(name); err != nil {
		return Form{}, err
	}
	s, err := object(entry)
	if err != nil {
		return Form{}, err
	}
	if aiconfig.HoldsSentinel(string(entry)) {
		return Form{}, left("it has in it what stands for the home in a declaration")
	}
	w, err := unwrap(s, kept.Field)
	if err != nil {
		return Form{}, err
	}
	f := Form{Keys: w.ids, Wrapped: w.is, Foreign: w.is && m.Exe != "" && (!m.same(w.exe, m.Exe) || !m.same(w.folder, m.Ruki)), values: map[string]*string{}}
	bare := clone(s)
	for field := range w.ids {
		drop(bare, field) // what stands there is no key
	}
	plain, err := encode(bare)
	if err != nil {
		return Form{}, err
	}
	headers, env, why := aiconfig.ServerKeys(plain)
	if why != "" {
		return Form{}, left("%s", why)
	}
	for _, h := range headers {
		f.values[mcpkey.HeaderField(h)] = textAt(s, "headers", h)
	}
	for _, v := range env {
		f.values[mcpkey.EnvField(v)] = textAt(s, "env", v)
	}
	for _, v := range f.values {
		if strings.Contains(*v, "${") {
			// Claude Code expands it, and what this program gives is given as it
			// is: the variable that it stands in for would be looked at no more.
			return Form{}, left("it has a key beside a ${...}, or as what one has by default")
		}
	}
	if err := knows(s, len(f.Keys)+len(f.values) > 0); err != nil {
		return Form{}, err
	}
	if len(f.Keys)+len(f.values) > 0 {
		if f.Place, err = placeOf(s, m.Folder); err != nil {
			return Form{}, err
		}
	}
	for _, field := range slices.Sorted(maps.Keys(f.values)) {
		if f.Keys == nil {
			f.Keys = map[string]string{}
		}
		f.Keys[field], f.Open = Unkept, true
		k, err := mcpkey.New(field, f.Place, *f.values[field])
		if err != nil {
			return Form{}, left("a key of it is none that can be kept")
		}
		if kept.ID == nil {
			continue
		}
		if id, ok := kept.ID(k); ok {
			f.Keys[field] = id
		}
	}
	return f.shaped(name, s, m.Home.Tokenize)
}

// Declared is the form of a server as a declaration has it: value is the unit's,
// as decl.Read gives it. The home stays a token.
func Declared(name, value string, m Machine) (Form, error) {
	if err := checkName(name); err != nil {
		return Form{}, err
	}
	s, err := object(json.RawMessage(value))
	if err != nil {
		return Form{}, err
	}
	f := Form{}
	for kind, field := range fields {
		in, _ := s[kind].(map[string]any)
		for k, v := range in {
			id, ok := idOf(v)
			if !ok {
				continue
			}
			if f.Keys == nil {
				f.Keys = map[string]string{}
			}
			f.Keys[field(k)] = id
		}
	}
	if f.Has(Unkept) {
		return Form{}, left("its key is declared in a way that this release does not know")
	}
	// A key that went out as it was, by an older release's rules, or a wrapped
	// entry of another machine, is nothing to write here.
	if w, err := unwrap(clone(s), nil); err != nil || w.is || len(w.ids) > 0 {
		return Form{}, left("it was declared in this program's own form, which is each machine's")
	}
	bare := clone(s)
	for field := range f.Keys {
		drop(bare, field)
	}
	plain, err := encode(bare)
	if err != nil {
		return Form{}, err
	}
	if h, e, why := aiconfig.ServerKeys(plain); why != "" || len(h)+len(e) > 0 {
		return Form{}, left("it was declared with what looks like a key in the open")
	}
	if err := knows(s, len(f.Keys) > 0); err != nil {
		return Form{}, err
	}
	here, err := rendered(string(plain), m)
	if err != nil {
		return Form{}, err
	}
	if len(f.Keys) > 0 {
		if f.Place, err = placeOf(here, m.Folder); err != nil {
			return Form{}, err
		}
	}
	return f.shaped(name, s, asItIs)
}

// rendered is a declared server with the home of m in it.
func rendered(text string, m Machine) (map[string]any, error) {
	text = m.Home.Render(text)
	if aiconfig.HoldsSentinel(text) {
		return nil, left("it names a folder of the home as another system writes it")
	}
	return object(json.RawMessage(text))
}

// With is f with the ids given for some of its fields.
func (f Form) With(ids map[string]string) (Form, error) {
	s, err := object(json.RawMessage(f.Shape))
	if err != nil {
		return Form{}, err
	}
	f.Keys = maps.Clone(f.Keys)
	for field, id := range ids {
		if _, ok := f.Keys[field]; ok {
			f.Keys[field] = id
		}
	}
	return f.shaped("x", s, asItIs)
}

// Meeting is a declared form as it is held against what is here: where an older
// release declared that there is a key, and no more, whatever key is here at
// that field is the one it meant.
func (f Form) Meeting(here Form) (Form, error) {
	ids := map[string]string{}
	for field, id := range f.Keys {
		if found, ok := here.Keys[field]; ok && id == Old {
			ids[field] = found
		}
	}
	if len(ids) == 0 {
		return f, nil
	}
	return f.With(ids)
}

// IDs are the ids that f names, sorted.
func (f Form) IDs() []string {
	var out []string
	for _, id := range f.Keys {
		if mcpkey.ValidID(id) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Has tells whether a key of f is marked so (Unkept, Old).
func (f Form) Has(mark string) bool {
	return slices.Contains(slices.Collect(maps.Values(f.Keys)), mark)
}

// NewKeys are the keys of f that are in the open and kept under no id.
func (f Form) NewKeys() (map[string]mcpkey.Key, error) {
	out := map[string]mcpkey.Key{}
	for field, v := range f.values {
		if f.Keys[field] != Unkept {
			continue
		}
		k, err := mcpkey.New(field, f.Place, *v)
		if err != nil {
			return nil, err
		}
		out[field] = k
	}
	return out, nil
}

func asItIs(text string) string { return text }

// shaped is f with the shape of s, its ids in the place of its keys, as the
// group writes a declaration.
func (f Form) shaped(name string, s map[string]any, home func(string) string) (Form, error) {
	for field, id := range f.Keys {
		put(s, field, map[string]any{own: map[string]any{secret: id}})
	}
	if _, said := s["type"]; !said && s["command"] != nil {
		s["type"] = "stdio"
	}
	data, err := encode(map[string]any{name: s})
	if err != nil {
		return Form{}, err
	}
	normal, err := decl.Normal(path, []byte(home(string(data))))
	if err != nil {
		return Form{}, left("it cannot be declared as it is")
	}
	l, err := decl.Read(path, normal)
	if err != nil {
		return Form{}, fmt.Errorf("mcp: %w", err)
	}
	f.Shape = l.Units[decl.Pointer(name)]
	return f, nil
}

// own and secret are the members that stand for a key in a declaration:
// {"$ruki": {"secret": "<id>"}}.
const (
	own    = "$ruki"
	secret = "secret"
)

// earlier is what an earlier release declared in a key's place.
var earlier = regexp.MustCompile(`^(?:(?i:bearer|basic|token) )?\$\{RUKI_MCP_[A-Z0-9_]+\}$`)

// idOf is the id, or the mark, that v declares, false when it is no key's.
func idOf(v any) (string, bool) {
	if text, ok := v.(string); ok {
		return Old, earlier.MatchString(text)
	}
	m, ok := v.(map[string]any)
	if !ok || len(m) != 1 {
		return "", false
	}
	in, ok := m[own].(map[string]any)
	if !ok {
		return "", false
	}
	id, _ := in[secret].(string)
	if len(in) != 1 || !mcpkey.ValidID(id) && id != Old && id != Unkept {
		return Unkept, true // a later release's, or damaged: there is a key, and none that this knows
	}
	return id, true
}

// fields are the members of an entry that hold keys, each with how its are
// named.
var fields = map[string]func(string) string{"headers": mcpkey.HeaderField, "env": mcpkey.EnvField}

// knows tells why a server is none that this can keep alike, nil when it is.
func knows(s map[string]any, hasKeys bool) error {
	_, command := s["command"].(string)
	address, remote := s["url"].(string)
	_, helper := s["headersHelper"]
	signIn, _ := s["oauth"].(map[string]any)
	_, client := signIn["clientId"]
	switch {
	case command == remote:
		return left("it is neither a program nor an address, or is both")
	case client:
		return left("it signs in as a client given beforehand, whose secret does not travel")
	case helper && hasKeys:
		return left("it has a command of its own for its headers, and a key beside it")
	case remote && s["type"] == nil:
		return left("it does not say what kind of server is at its address")
	case remote && hasKeys:
		if _, err := mcpkey.Origin(address); errors.Is(err, mcpkey.ErrReference) {
			return left("it has a key, and a ${...} in its address")
		}
	}
	return nil
}

// placeOf is where the keys of the server s go, s as a person writes it on the
// machine whose home is home.
func placeOf(s map[string]any, home string) (mcpkey.Place, error) {
	if address, ok := s["url"].(string); ok {
		p, err := mcpkey.Origin(address)
		if err != nil {
			return "", left("its address is none that a key can be bound to")
		}
		return p, nil
	}
	program, args, err := commandOf(s)
	if err != nil {
		return "", err
	}
	p, err := mcpkey.Command(program, args, home)
	if errors.Is(err, mcpkey.ErrReference) {
		return "", left("it has a key, and a ${...} in its command")
	} else if err != nil {
		return "", left("its command is none that a key can be bound to")
	}
	return p, nil
}

func commandOf(s map[string]any) (program string, args []string, err error) {
	program, _ = s["command"].(string)
	list, _ := s["args"].([]any)
	if _, there := s["args"]; there && list == nil {
		return "", nil, left("its arguments are no list")
	}
	for _, a := range list {
		text, ok := a.(string)
		if !ok {
			return "", nil, left("an argument of it is no text")
		}
		args = append(args, text)
	}
	return program, args, nil
}

// object is entry taken apart, its numbers as they are written.
func object(entry json.RawMessage) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(entry))
	dec.UseNumber()
	var s map[string]any
	if dec.Decode(&s) != nil || s == nil {
		return nil, left("it is no object")
	}
	return s, nil
}

func encode(v any) (json.RawMessage, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("mcp: %w", err)
	}
	return data, nil
}

func clone(s map[string]any) map[string]any {
	out := maps.Clone(s)
	for k := range fields {
		if in, ok := s[k].(map[string]any); ok {
			out[k] = maps.Clone(in)
		}
	}
	return out
}

func textAt(s map[string]any, kind, name string) *string {
	in, _ := s[kind].(map[string]any)
	text, _ := in[name].(string)
	return &text
}

// split is the member and the name of a field.
func split(field string) (kind, name string) {
	k := mcpkey.Key{Field: field}
	if h, ok := k.Header(); ok {
		return "headers", h
	}
	v, _ := k.Env()
	return "env", v
}

func put(s map[string]any, field string, v any) {
	kind, name := split(field)
	in, ok := s[kind].(map[string]any)
	if !ok {
		in = map[string]any{}
		s[kind] = in
	}
	in[name] = v
}

func drop(s map[string]any, field string) {
	kind, name := split(field)
	if in, ok := s[kind].(map[string]any); ok {
		delete(in, name)
	}
}
