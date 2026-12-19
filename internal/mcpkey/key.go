// Package mcpkey keeps the keys of MCP servers (design 54). A key is kept with
// the field it is given in and the one place it may go to, sealed in one piece,
// under an id of its own: it never changes, and another value, or another
// place, is another key. ruki-mcp gives it to the server at the moment of the
// connection, and no file, environment or command line of a profile has it.
//
// ruki-mcp is made of this package and little more: it is started at every
// connection, so what this one imports is kept small.
package mcpkey

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/identity"
)

// Key is a kept key.
type Key struct {
	// Format is the version of this form.
	Format int `json:"format"`
	// Field is where the server takes it: "header <name>" or "env <name>".
	Field string `json:"field"`
	// Place is the one place it may go to.
	Place Place `json:"place"`
	// Value is the key. It is said nowhere.
	Value string `json:"value"`
}

// format is the only version of a key this reads.
const format = 1

// purpose is what a kept key's file is sealed for.
const purpose = "mcp"

// The two kinds of field.
const (
	header = "header "
	env    = "env "
)

var (
	// ErrNotKept reports an id with no key here.
	ErrNotKept = errors.New("mcpkey: the key is not kept on this machine")
	// ErrKept reports an id that another key has.
	ErrKept = errors.New("mcpkey: another key has that id")
	// ErrKey reports what is no key.
	ErrKey = errors.New("mcpkey: that is no key of a server")
)

// NoKey stands in a field of an entry whose key ruki-mcp gives. When it gives
// none, the server is given this, and refuses it: a failure that is seen.
const NoKey = "ruki-gave-no-key"

// Bearer is put before NoKey where a server may look at the form alone.
const Bearer = "Bearer "

// StandsForAKey tells whether v is in the place of a key that ruki-mcp gives.
func StandsForAKey(v string) bool { return strings.TrimPrefix(v, Bearer) == NoKey }

// idForm is what an id looks like: it names a file, so it is nothing else.
var idForm = regexp.MustCompile(`^[0-9a-f]{16}$`)

// ValidID tells whether id can be a key's.
func ValidID(id string) bool { return idForm.MatchString(id) }

// NewID returns an id for a key, drawn at random: it tells nothing of it.
func NewID() string {
	var b [8]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// New returns the key value, for the field of a server that is at place.
func New(field string, place Place, value string) (Key, error) {
	k := Key{Format: format, Field: field, Place: place, Value: value}
	return k, k.check()
}

// HeaderField and EnvField name the field of a key.
func HeaderField(name string) string { return header + name }

// EnvField names the field of a key that a program has in its environment.
func EnvField(name string) string { return env + name }

// Header is the header k is given in, false when it is given in none.
func (k Key) Header() (string, bool) { return strings.CutPrefix(k.Field, header) }

// Env is the variable k is given in, false when it is given in none.
func (k Key) Env() (string, bool) { return strings.CutPrefix(k.Field, env) }

// String says k with no value, so that none is said by accident.
func (k Key) String() string { return "the key in " + k.Field }

// GoString says the same.
func (k Key) GoString() string { return k.String() }

// fieldName is what may name a header or a variable: no space, sign or line's
// end could be given as one.
var fieldName = regexp.MustCompile(`^[A-Za-z0-9_.!#$%&'*+^|~-]{1,256}$`)

func (k Key) check() error {
	name, isHeader := k.Header()
	if !isHeader {
		var isEnv bool
		if name, isEnv = k.Env(); !isEnv {
			return fmt.Errorf("%w: its field is neither a header nor a variable", ErrKey)
		}
	}
	switch {
	case k.Format != format:
		return fmt.Errorf("mcpkey: the key is in format %d, which this program does not know", k.Format)
	case !fieldName.MatchString(name):
		return fmt.Errorf("%w: its field has no name it could have", ErrKey)
	case k.Value == "" || strings.ContainsAny(k.Value, "\r\n\x00"):
		return fmt.Errorf("%w: it is empty, or has a line's end in it", ErrKey)
	case !k.Place.valid():
		return fmt.Errorf("%w: the place it is for is none this program knows", ErrKey)
	case isHeader != k.Place.remote():
		return fmt.Errorf("%w: a header is for an address, and a variable for a program", ErrKey)
	}
	return nil
}

// Encode is k as it is sealed, its value in it.
func (k Key) Encode() ([]byte, error) {
	if err := k.check(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(k)
	if err != nil {
		return nil, fmt.Errorf("mcpkey: %w", err)
	}
	return data, nil
}

// Decode reads what Encode wrote. Its errors have nothing of data in them.
func Decode(data []byte) (Key, error) {
	var k Key
	if json.Unmarshal(data, &k) != nil {
		return Key{}, fmt.Errorf("%w: it does not read", ErrKey)
	}
	if err := k.check(); err != nil {
		return Key{}, err
	}
	return k, nil
}

// Kept is the folder of the keys kept on this machine.
type Kept struct {
	dir string
	// seen are those that a look opened already, nil when each is read anew.
	seen map[string]opened
}

// Once is s for one look over several profiles: each key is opened one time. It
// is not for what saves any.
func (s Kept) Once() Kept {
	s.seen = map[string]opened{}
	return s
}

type opened struct {
	key Key
	err error
}

// KeptIn is the keys' folder of the program whose own folder is home.
func KeptIn(home string) Kept { return Kept{dir: filepath.Join(home, "config", "kept")} }

func (s Kept) path(id string) string { return filepath.Join(s.dir, id+".json") }

// Save keeps k under id. A key never changes: the same one again is nothing to
// do, and another is ErrKept.
func (s Kept) Save(id string, k Key) error {
	data, err := k.Encode()
	if err != nil {
		return err
	}
	switch had, err := s.Load(id); {
	case err == nil && had == k:
		return nil
	case err == nil:
		return ErrKept
	case !errors.Is(err, ErrNotKept):
		return err
	}
	return s.put(id, data)
}

func (s Kept) put(id string, data []byte) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("mcpkey: %w", err)
	}
	return identity.SaveSecret(s.path(id), purpose, data)
}

// Mend keeps k, the same key from its other copy, under an id whose file here
// does not open. One that opens is left to Save.
func (s Kept) Mend(id string, k Key) error {
	if _, err := s.Load(id); err == nil || errors.Is(err, ErrNotKept) || !ValidID(id) {
		return s.Save(id, k)
	}
	data, err := k.Encode()
	if err != nil {
		return err
	}
	return s.put(id, data)
}

// Load returns the key kept under id.
func (s Kept) Load(id string) (Key, error) {
	if s.seen == nil {
		return s.load(id)
	}
	o, ok := s.seen[id]
	if !ok {
		o.key, o.err = s.load(id)
		s.seen[id] = o
	}
	return o.key, o.err
}

func (s Kept) load(id string) (Key, error) {
	if !ValidID(id) {
		return Key{}, fmt.Errorf("%w: its id is not one", ErrKey)
	}
	data, err := identity.LoadSecret(s.path(id), purpose)
	if errors.Is(err, fs.ErrNotExist) {
		return Key{}, ErrNotKept
	}
	if err != nil {
		return Key{}, fmt.Errorf("mcpkey: the key does not open: %w", err)
	}
	return Decode(data)
}

// IDs are those of the keys kept, whether or not they open.
func (s Kept) IDs() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("mcpkey: %w", err)
	}
	var out []string
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok && ValidID(id) {
			out = append(out, id)
		}
	}
	return out, nil
}

// Forget takes away the key kept under id.
func (s Kept) Forget(id string) error {
	if !ValidID(id) {
		return fmt.Errorf("%w: its id is not one", ErrKey)
	}
	if err := os.Remove(s.path(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("mcpkey: %w", err)
	}
	return nil
}
