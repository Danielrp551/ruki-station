package reconcile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The workspace's rules (design, step 9, revision item 3). A path is held
// when the ignore file on disk, the version of it this machine last took, or
// any head of it not taken holds it: a rule that has not reached every rule
// this machine knows uploads nothing, and a hold only freezes. The head is
// written first, alone, when the file here is the version this machine last
// took, so disk and group agree as soon as they can. Found by the review of
// the milestone (finding 1) and of step 9's design (finding 1): a receiver
// that scanned with the old rules published what the new ones keep out, into
// a bucket that never deletes.

// maxIgnoreFile is the most bytes an ignore file may hold: it arrives from
// other machines, and holds at most a thousand rules.
const maxIgnoreFile = 1 << 20

// takeRules writes the ignore file's head first when it may, and returns
// the union of every version of the ignore file this machine knows: on
// disk, last taken, the heads not taken, and those the last kept scan was
// judged by. Found by the independent review of step 9a: a head written
// first made itself the version last taken before the union was read, and
// the old rules were gone before any scan was judged by the new ones; a
// cycle stopped between the two did the same. The texts this scan is judged
// by, but the carried ones, are kept with it for the next (ruleTexts), so a
// rule written over goes only once a scan judged without it is kept, and the
// version last taken is read from them, not fetched every cycle (a damaged
// blob stopped every cycle).
func (c *wrun) takeRules(ctx context.Context) (workspace.Rules, error) {
	s := c.s
	var rules workspace.Rules
	add := func(data []byte, from string) error {
		r, errs := workspace.ParseRules(data)
		if len(errs) > 0 {
			return fmt.Errorf("reconcile: %s, %s: %w; fix it before synchronizing", workspace.IgnoreFile, from, errors.Join(errs...))
		}
		rules = rules.Union(r)
		return nil
	}
	carried := s.store.lastRules()
	c.ruleTexts = map[string][]byte{}
	paths := c.ignorePaths()
	// Written first only when the group knows one name of it: two names of
	// one fold are one file to Windows, and the union holds by both.
	if len(paths) == 1 && !c.preview {
		if err := c.ignoreFirst(ctx, paths[0]); err != nil {
			return rules, err
		}
	}
	disk, err := c.ignoreOnDisk()
	if err != nil {
		return rules, err
	}
	for _, name := range slices.Sorted(maps.Keys(disk)) {
		data := disk[name]
		c.ruleTexts[s.contentName(sha256.Sum256(data))] = data
		if err := add(data, "here as "+name); err != nil {
			return rules, err
		}
	}
	// The version last taken and the heads not taken, of every name of it
	// (found by the same review: a second name, made in a race, was not).
	for _, path := range paths {
		versions := []string{s.state.Local[path]}
		for _, h := range s.graph.Heads(path) {
			if h != s.state.Local[path] {
				versions = append(versions, h)
			}
		}
		for _, id := range versions {
			v, ok := s.graph.Version(id)
			if !ok || v.Content == "" {
				continue
			}
			if _, done := c.ruleTexts[v.Content]; done {
				continue
			}
			data, ok := carried[v.Content]
			if !ok {
				if data, err = c.ignoreContent(ctx, v); err != nil {
					return rules, fmt.Errorf("reconcile: a version of %s cannot be read, so the rules it holds cannot be told; the next cycle tries again: %w", workspace.IgnoreFile, err)
				}
			}
			c.ruleTexts[v.Content] = data
			if err := add(data, "a version of it from the group"); err != nil {
				return rules, err
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(carried)) {
		if _, done := c.ruleTexts[name]; done {
			continue
		}
		if err := add(carried[name], "a version the last scan was judged by"); err != nil {
			return rules, err
		}
	}
	return rules, nil
}

// ignorePaths returns the paths the group knows the root's ignore file by,
// sorted: one, unless two names of its fold were made apart. A path only
// this machine's versions name, the graph holding none of them, has no
// version to read rules from.
func (c *wrun) ignorePaths() []string {
	var out []string
	for _, p := range c.paths {
		if workspace.IsIgnoreFile(p) {
			out = append(out, p)
		}
	}
	return out
}

// ignoreOnDisk returns the ignore files in the root, by name, each a plain
// file of at most maxIgnoreFile bytes (ReadFileLimit refuses a larger).
func (c *wrun) ignoreOnDisk() (map[string][]byte, error) {
	entries, err := os.ReadDir(c.p.Root)
	if err != nil {
		return nil, fmt.Errorf("reconcile: the root cannot be listed: %w", err)
	}
	out := map[string][]byte{}
	for _, e := range entries {
		if !workspace.IsIgnoreFile(e.Name()) {
			continue
		}
		full := filepath.Join(c.p.Root, e.Name())
		info, err := os.Lstat(full)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return nil, fmt.Errorf("reconcile: %w", err)
		case !info.Mode().IsRegular():
			return nil, fmt.Errorf("reconcile: %s is not a plain file", full)
		}
		data, err := atomicfile.ReadFileLimit(full, maxIgnoreFile)
		if err != nil {
			return nil, fmt.Errorf("reconcile: %w", err)
		}
		out[e.Name()] = data
	}
	return out, nil
}

// ignoreContent returns what version v of the ignore file holds, fetched.
func (c *wrun) ignoreContent(ctx context.Context, v Version) ([]byte, error) {
	rc, _, err := c.s.openBlob(ctx, v.Blob, maxIgnoreFile)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(rc, maxIgnoreFile+1))
	if cerr := rc.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	if len(data) > maxIgnoreFile || c.s.contentName(sha256.Sum256(data)) != v.Content {
		return nil, errNotItsContent
	}
	return data, nil
}

// ignoreFirst writes the ignore file's one head before the scan, when the
// file here is what this machine last took (or there is none, nothing being
// taken), and keeps what it wrote; the disk, read next, gives the rules it
// holds. Two heads, or a file changed here, leave it as it is: the union
// holds by all of them.
func (c *wrun) ignoreFirst(ctx context.Context, path string) error {
	s := c.s
	heads := s.graph.Heads(path)
	at := s.state.Local[path]
	if len(heads) != 1 || heads[0] == at {
		return nil
	}
	head, _ := s.graph.Version(heads[0])
	local, _ := s.graph.Version(at)
	full := filepath.Join(c.p.Root, filepath.FromSlash(path))
	expect := workspace.Absent
	data, err := atomicfile.ReadFileLimit(full, maxIgnoreFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if local.Content != "" {
			return nil // gone here, not yet said: the scan tells
		}
	case err != nil:
		return nil //nolint:nilerr // a file that cannot be read now is left: the union holds by every version
	default:
		sum := sha256.Sum256(data)
		if local.Content == "" || s.contentName(sum) != local.Content {
			return nil // changed here as well: left, said by the cycle
		}
		expect = hex.EncodeToString(sum[:])
	}
	w, err := workspace.NewWriter(c.p.Root, workspace.Rules{})
	if err != nil {
		return err
	}
	defer func() { _ = w.Close() }()
	// Said as any file written or removed, and that the rules changed:
	// found by the independent review of step 9a, it was said nowhere.
	c.r.Notes = append(c.r.Notes, path+": the rules changed elsewhere, taken here before the scan")
	if head.Content == "" {
		if expect != workspace.Absent {
			if err := w.Remove(path, expect); err != nil {
				return nil //nolint:nilerr // not removed now: the union still holds by it
			}
			c.r.Removed = append(c.r.Removed, path)
		}
		return c.wrote(path, heads[0], nil)
	}
	content, err := c.ignoreContent(ctx, head)
	if err != nil {
		return nil //nolint:nilerr // not arrived or unreadable: takeRules says it
	}
	f, err := w.Write(workspace.Put{Path: path, Data: bytes.NewReader(content), Zone: head.Zone, Expect: expect, Time: head.Time})
	if err != nil {
		return nil //nolint:nilerr // not written now: the union still holds by it
	}
	c.r.Written = append(c.r.Written, path)
	if f.Hash == "" {
		return c.wrote(path, heads[0], nil)
	}
	return c.wrote(path, heads[0], &f)
}

// coveringHold returns the hold of holds (by path as said) that path lies
// in, or "" for none: the nearest folder above it, or itself.
func coveringHold(path string, folds map[string]string) string {
	p := workspace.Fold(path)
	for i := len(p); i > 0; {
		if orig, ok := folds[p[:i]]; ok {
			return orig
		}
		j := bytes.LastIndexByte([]byte(p[:i]), '/')
		if j < 0 {
			break
		}
		i = j
	}
	return ""
}

// sortedFirst returns the first n of paths, sorted.
func sortedFirst(paths []string, n int) []string {
	out := slices.Sorted(slices.Values(paths))
	if len(out) > n {
		out = out[:n]
	}
	return out
}
