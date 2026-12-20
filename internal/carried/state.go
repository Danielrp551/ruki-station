package carried

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Kind is what a piece of news is of.
type Kind string

// The news: one that came, was changed or went by another machine's doing, and
// one that goes from the others as it was deleted here. Runs is one that came, or
// was changed, and may have programs run.
const (
	Came    Kind = "came"
	Runs    Kind = "runs"
	Changed Kind = "changed"
	Went    Kind = "went"
	Gone    Kind = "gone"
)

// News is what a turn did, for the owner to be told once.
type News struct {
	At   time.Time `json:"at"`
	Kind Kind      `json:"kind"`
	Path string    `json:"path"`
}

const newsMost = 100

// entry is what is remembered of one file.
type entry struct {
	// Base is the digest of what both sides had. Sending is that of what this
	// machine put in the root, until the group has it, and Over of what the group
	// had then.
	Base    string `json:"base,omitempty"`
	Sending string `json:"sending,omitempty"`
	Over    string `json:"over,omitempty"`
	// Deleting are those of what this machine deletes of the group: noted before
	// it is done, as the group publishes no deletion that is not.
	Deleting []string `json:"deleting,omitempty"`
	// Gone is since when it is seen gone from here. Asked is why it waits with
	// others: it does until it is answered, whatever becomes of them.
	Gone  time.Time `json:"gone,omitzero"`
	Asked Why       `json:"asked,omitempty"`
	// Apart tells that each side keeps its own, at its owner's word, until another.
	Apart bool `json:"apart,omitempty"`
}

// state is what is remembered of a profile, by the folded path of each file in
// the config root. That there is one is its owner's yes.
type state struct {
	Format int       `json:"format"`
	Yes    time.Time `json:"yes"`
	// Ended is when a turn last ended whole.
	Ended time.Time         `json:"ended"`
	Files map[string]*entry `json:"files"`
	News  []News            `json:"news,omitempty"`
}

const format = 1

func load(path string) (state, error) {
	st := state{Format: format}
	data, err := atomicfile.ReadFileLimit(path, 16<<20)
	if err == nil {
		if err = json.Unmarshal(data, &st); err != nil || st.Format != format {
			return state{}, errors.Join(ErrState, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return state{}, fmt.Errorf("carried: %w", err)
	}
	if st.Files == nil {
		st.Files = map[string]*entry{}
	}
	for key, e := range st.Files {
		if e == nil {
			delete(st.Files, key)
		}
	}
	return st, nil
}

// of is what is remembered of the file at key, kept once something is.
func (st *state) of(key string) *entry {
	e := st.Files[key]
	if e == nil {
		e = &entry{}
		st.Files[key] = e
	}
	return e
}

func (t Turn) save(st state) error {
	kept := st
	kept.Files = map[string]*entry{}
	for key, e := range st.Files {
		if e.Base+e.Sending+string(e.Asked) != "" || e.Apart || len(e.Deleting) > 0 || !e.Gone.IsZero() {
			kept.Files[key] = e
		}
	}
	data, err := json.Marshal(kept)
	if err != nil {
		return fmt.Errorf("carried: %w", err)
	}
	if err := atomicfile.Replace(t.statePath(), data); err != nil {
		return fmt.Errorf("carried: %w", err)
	}
	return nil
}

// tell remembers the news of a step that was done.
func (st *state) tell(now time.Time, s Step) {
	kind := map[What]Kind{Drop: Gone, Remove: Went, Write: Came}[s.What]
	switch {
	case kind == "":
		return
	case s.What == Write && s.Runs:
		kind = Runs
	case s.What == Write && s.live != nil:
		kind = Changed
	}
	st.News = append(st.News, News{At: now, Kind: kind, Path: s.Path})
	st.News = st.News[max(0, len(st.News)-newsMost):]
}

// Told is what is remembered that a session is told of.
type Told struct {
	Yes, Ended time.Time
	News       []News
}

// Told reads it.
func (t Turn) Told() (Told, error) {
	st, err := load(t.statePath())
	return Told{Yes: st.Yes, Ended: st.Ended, News: st.News}, err
}

// Stop has the profile's files no more kept alike: what is remembered of them
// goes, and each side stays as it is.
func (t Turn) Stop() (was bool, err error) {
	l, err := t.lock()
	if err != nil {
		return false, err
	}
	defer func() { _ = l.Release() }()
	err = os.Remove(t.statePath())
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("carried: %w", err)
	}
	return true, nil
}

// StateFile and LockFile are the names, in a profile's folder of what is
// remembered, of this package's.
const (
	StateFile = "files.json"
	LockFile  = "files.lock"
)

func (t Turn) statePath() string { return filepath.Join(t.Dir, StateFile) }

// Global is the folder of the config root with the files of the default profile
// that every profile reads.
const Global = "global/files"

// Own is that of a profile's own.
func Own(id string) string { return "profiles/" + id + "/files" }

// profileOf tells the profile that answers for the file at p, a path of the
// config root; false when it is none of these files.
func profileOf(p string) (id string, ok bool) {
	if strings.HasPrefix(p, Global+"/") {
		return "default", true
	}
	parts := strings.SplitN(p, "/", 4)
	if len(parts) == 4 && parts[0] == "profiles" && parts[2] == "files" {
		return parts[1], true
	}
	return "", false
}

// Is tells whether p, a path of the config root, is of the files that a profile
// carries.
func Is(p string) bool { _, ok := profileOf(p); return ok }

// remembered gives what is remembered of the file at p, in the folder that dir
// gives of its profile: nil for nothing, and where it does not read.
func remembered(dir func(id string) string) func(p string) *entry {
	read := map[string]state{}
	return func(p string) *entry {
		id, _ := profileOf(p)
		st, done := read[id]
		if !done {
			st, _ = load(filepath.Join(dir(id), StateFile))
			read[id] = st
		}
		return st.Files[workspace.Fold(p)]
	}
}

// Deletes tells whether this machine deletes the file at path, by what is
// remembered in the folder that dir gives of each profile: the group's cycle asks
// it before it publishes a deletion (reconcile.WorkspacePolicy), holds telling
// whether the version that would be deleted is the one with a hash. What is none
// of these files is not its to say.
func Deletes(dir func(id string) string) func(path string, holds func(sum [sha256.Size]byte) bool) bool {
	of := remembered(dir)
	return func(p string, holds func(sum [sha256.Size]byte) bool) bool {
		if _, isCopy := workspace.CopyOf(p); isCopy || !Is(p) {
			return true
		}
		e := of(p)
		return e != nil && slices.ContainsFunc(e.Deleting, func(hash string) bool {
			sum, err := hex.DecodeString(hash)
			return err == nil && len(sum) == sha256.Size && holds([sha256.Size]byte(sum))
		})
	}
}

// Puts tells whether the file at p, a path below the group's root root, is what it
// should be to be published: a text, and no empty one but of this machine's own
// sending. One that was damaged there is not.
func Puts(root string, dir func(id string) string) func(p string) bool {
	of := remembered(dir)
	return func(p string) bool {
		if !Is(p) {
			return true
		}
		data, err := atomicfile.ReadFileLimit(filepath.Join(root, filepath.FromSlash(p)), MaxFile)
		if err != nil || !isText(data) {
			return false
		}
		e := of(p)
		return len(data) > 0 || e != nil && e.Sending == sumOf(data)
	}
}
