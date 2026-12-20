package reconcile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/seal"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// What the steps beside a config group's cycle ask of it (design 46): what
// the group says of a path, which is not what the disk of the root holds; and
// that a path lost there is put back.

// Taken is what this machine last took in, or sent, of a path.
type Taken int

const (
	// TakenNever means that the path is none of this machine's: the group never had it,
	// or a version of it is still to arrive.
	TakenNever Taken = iota
	// TakenGone means that its last version here is a deletion.
	TakenGone
	// TakenFile means that its last version here is a content.
	TakenFile
)

// Stand is how a path stands between the group and the disk.
type Stand struct {
	Taken Taken
	// Settled tells that the disk is as Taken says: the file holds that
	// version, or there is none where none is to be. When it does not, the
	// difference is still to be sent, to arrive, or was made by nobody.
	Settled bool
	// Overruled tells that the version that this machine was last alike with
	// was kept beside the path as a conflict copy, or lost to another, made
	// apart, on the way to Taken.
	Overruled bool
	// Deleting tells that what was taken is what the machine says that it
	// deletes.
	Deleting bool
}

// Known is what the machine knows of a path by itself, each the SHA-256 of what
// the file held, in hex.
type Known struct {
	// Alike is what it was last alike with, "" for nothing.
	Alike string
	// Deleting are what it deletes.
	Deleting []string
}

// Stands returns how each path that the group knows below folder, or that disk
// names, stands on the machine of id, from its state alone: no remote is asked,
// and no lock taken. disk has the files there by their path, with the SHA-256
// of what each holds, in hex, and known what the machine says of some.
func Stands(id *identity.Identity, state, folder string, disk map[string]string, known map[string]Known) (map[string]Stand, error) {
	store, st, err := readStore(state, id.Machine)
	if err != nil {
		return nil, err
	}
	key, err := seal.Unwrap(st.Wrap, id.Age)
	if err != nil {
		return nil, fmt.Errorf("reconcile: the epoch key in this machine's state does not open with its identity: %w", err)
	}
	g, err := store.graph(st.Class)
	if err != nil {
		return nil, err
	}
	s := &session{state: st, key: key, graph: g, store: store}
	paths := g.Paths()
	for p := range st.Local {
		paths = append(paths, p)
	}
	out := map[string]Stand{}
	for _, p := range s.under(folder, paths) {
		if _, there := disk[p]; !there {
			v := s.taken(p)
			out[p] = Stand{Taken: v.kind, Settled: v.kind != TakenFile}
		}
	}
	for p, hash := range disk {
		v := s.taken(p)
		content, err := s.nameOfHash(hash)
		if err != nil {
			return nil, fmt.Errorf("%w of %s", err, p)
		}
		out[p] = Stand{Taken: v.kind, Settled: v.kind == TakenFile && content == v.content}
	}
	for p, k := range known {
		at, ok := out[p]
		if !ok || at.Taken != TakenFile {
			continue
		}
		if k.Alike != "" {
			content, err := s.nameOfHash(k.Alike)
			if err != nil {
				return nil, fmt.Errorf("%w of %s", err, p)
			}
			at.Overruled = s.overruled(p, content)
		}
		for _, hash := range k.Deleting {
			content, err := s.nameOfHash(hash)
			if err != nil {
				return nil, fmt.Errorf("%w of %s", err, p)
			}
			at.Deleting = at.Deleting || content == s.taken(p).content
		}
		out[p] = at
	}
	return out, nil
}

// nameOfHash returns the name of the content that hashes to hash, in hex.
func (s *session) nameOfHash(hash string) (string, error) {
	sum, err := hex.DecodeString(hash)
	if err != nil || len(sum) != sha256.Size {
		return "", fmt.Errorf("reconcile: %q is no SHA-256", hash)
	}
	return s.contentName([sha256.Size]byte(sum)), nil
}

// asBefore tells whether the version id, one of parents, holds what it and
// another of them come from held: it changed nothing, so nothing of it was lost.
func (s *session) asBefore(id string, parents []string) bool {
	v, _ := s.graph.Version(id)
	for _, o := range parents {
		if o == id {
			continue
		}
		for _, b := range s.graph.BestCommon([]string{id}, []string{o}) {
			if bv, ok := s.graph.Version(b); ok && bv.Content == v.Content {
				return true
			}
		}
	}
	return false
}

// overruled tells whether content, which path held here, lost to another made
// apart: going up from the version that this machine has, a merge that kept
// another content comes before any version that holds it, and this one was kept
// beside, whatever became of that copy since. Not so where that was no change: one
// made and undone, or a file deleted and brought back; nor where the merge joined
// the two, has both between its marks, or kept one that had the other's change: it
// lost nothing, and put nothing beside.
func (s *session) overruled(path, content string) bool {
	if len(s.graph.byPath[workspace.CopyName(path, content)]) == 0 {
		return false
	}
	seen, queue := map[string]bool{}, []string{s.state.Local[path]}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		v, ok := s.graph.Version(id)
		if !ok || seen[id] || v.Content == content {
			continue
		}
		seen[id] = true
		for _, p := range v.Parents {
			if pv, ok := s.graph.Version(p); ok && pv.Content == content && len(v.Parents) > 1 && !s.asBefore(p, v.Parents) {
				return true
			}
			queue = append(queue, p)
		}
	}
	return false
}

type takenVersion struct {
	kind    Taken
	content string
}

func (s *session) taken(path string) takenVersion {
	v, ok := s.graph.Version(s.state.Local[path])
	switch {
	case !ok:
		return takenVersion{}
	case v.Content == "":
		return takenVersion{kind: TakenGone}
	}
	return takenVersion{kind: TakenFile, content: v.Content}
}

// PutBack writes path in the root again, where there is no file: the version
// that this machine has of it, when the disk lost it, or else the last one
// before the deletion that this machine took in. It goes as a restore does.
func PutBack(ctx context.Context, m Machine, p RestorePolicy, path string) error {
	s, rules, err := openToRestore(m, p)
	if err != nil {
		return err
	}
	defer s.close()
	if why := rules.Path(path); why != workspace.Kept {
		return fmt.Errorf("%w: %s is held here as %s", ErrRestore, path, why)
	}
	if _, err := os.Lstat(filepath.Join(p.Root, filepath.FromSlash(path))); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s is there", ErrRestore, path)
	}
	v, ok := s.graph.Version(s.state.Local[path])
	if !ok || v.Content == "" {
		if v, ok = s.beforeDeletion(path); !ok {
			return fmt.Errorf("%w: the group has no version of %s with a content", ErrRestore, path)
		}
	}
	return s.putInPlace(ctx, p, rules, path, v, workspace.Absent)
}
