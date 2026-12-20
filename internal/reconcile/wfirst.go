package reconcile

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Danielrp551/ruki-station/internal/identity"
)

// First is what one machine gave some paths in one change of its own, each the
// first that the group ever had of it: what it published together, before
// anybody changed any. A later change of them, its own or another's, is none of
// it.
type First struct {
	versions map[string]Version
	path     string
}

// FirstTogether tells what the machine of id gave the paths of must in one
// change, the first version of each, with those of also that are of that change
// too. It is false when one of must is not so: it was never published, another
// machine was first, two were, or they came at different times. It reads the
// state in the folder state without the lock, as status does, and nothing of the
// remote. What is judged are the changes, which every version keeps, and not
// their times, which are the files'.
func FirstTogether(id *identity.Identity, state string, must, also []string) (First, bool, error) {
	if len(must) == 0 {
		return First{}, false, errors.New("reconcile: the first versions of nothing")
	}
	s, err := readSession(id, state)
	if err != nil {
		return First{}, false, err
	}
	out := First{versions: map[string]Version{}, path: must[0]}
	var of origin
	for i, p := range must {
		v, o, ok := s.firstOf(p)
		if !ok || o.Machine != id.Machine || i > 0 && o != of {
			return First{}, false, nil
		}
		of, out.versions[p] = o, v
	}
	for _, p := range also {
		if v, o, ok := s.firstOf(p); ok && o == of {
			out.versions[p] = v
		}
	}
	return out, true, nil
}

// firstOf returns the version of p that descends from none, and where it came
// from; false when there is none, or more than one, or its origin is not known.
func (s *session) firstOf(p string) (v Version, o origin, ok bool) {
	for _, id := range s.graph.byPath[p] {
		if len(s.graph.versions[id].Parents) > 0 {
			continue
		}
		if ok {
			return Version{}, origin{}, false
		}
		if o, ok = s.store.originOf(id); !ok {
			return Version{}, origin{}, false
		}
		v = s.graph.versions[id]
	}
	return v, o, ok && v.Content != ""
}

// At is the time that the first of the paths asked for had.
func (f First) At() time.Time { return time.Unix(0, f.versions[f.path].Time) }

// Read returns what the paths held, from the remote of m, each of at most limit
// bytes.
func (f First) Read(ctx context.Context, m Machine, limit int64) (map[string][]byte, error) {
	s, err := readSession(m.Identity, m.State)
	if err != nil {
		return nil, err
	}
	s.m.Remote = m.Remote
	out := map[string][]byte{}
	for p, v := range f.versions {
		data, err := s.contentOf(ctx, v, limit)
		if err != nil {
			return nil, fmt.Errorf("reconcile: %s as it was first published: %w", p, err)
		}
		out[p] = data
	}
	return out, nil
}

// contentOf reads v's content whole, checked to be it.
func (s *session) contentOf(ctx context.Context, v Version, limit int64) ([]byte, error) {
	rc, _, err := s.openBlob(ctx, v.Blob, limit)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(rc)
	if cerr := rc.Close(); err == nil {
		err = cerr
	}
	if err == nil && s.contentName(sha256.Sum256(data)) != v.Content {
		err = errNotItsContent
	}
	return data, err
}
