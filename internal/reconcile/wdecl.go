package reconcile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The config group's own part of the workspace engine (design 28): its
// declarations go only as the group publishes them, and its units in
// conflict are said every cycle.

// declared checks a declaration changed here before it goes, and says why
// it does not go this cycle, or "" when it goes:
//   - one that is no declaration is held, said every cycle (R3);
//   - one a person edited is made as the group publishes it (decl.Edited:
//     an edit of a conflicted unit a resolution, a generation taken away by
//     hand given back, its normal form), written so in its place, and goes
//     next cycle (R14).
//
// at is this machine's version of path, whose content is what the person
// edited; content and f are the file as the scan found it.
func (c *wrun) declared(ctx context.Context, path, at, content string, f workspace.File) string {
	s := c.s
	full := filepath.Join(c.p.Root, filepath.FromSlash(f.Path))
	data, err := readLimit(full, mergeLimit)
	if err != nil {
		return "it does not read as a declaration: " + err.Error()
	}
	if s.contentName(sha256.Sum256(data)) != content {
		return "it changed while it was read: it goes when it stands still"
	}
	var synced []byte
	if v, ok := s.graph.Version(at); ok && v.Content != "" {
		if synced, err = c.bytesOf(ctx, path, v.Content); err != nil {
			return "its version last synchronized does not read now: " + err.Error()
		}
	}
	out, err := decl.Edited(path, synced, data)
	if err != nil {
		return fmt.Sprintf("it is held: %v", err)
	}
	if bytes.Equal(out, data) {
		return ""
	}
	reformed := false
	if n, err := decl.Normal(path, data); err == nil && bytes.Equal(n, out) {
		reformed = true
	}
	// A preview writes nothing in the root: it runs beside a cycle, with no
	// lock, and would put back an older edit over what that cycle wrote
	// (found by the independent review of step 14c3). It says what a cycle
	// does.
	if c.preview {
		if reformed {
			return "not in the form the group publishes: a cycle writes it so, and it goes the cycle after"
		}
		return "an edit of a setting in conflict: a cycle writes it as its resolution, and it goes the cycle after"
	}
	// Written in its place only if it is still what was read, checked with
	// the replacement written and flushed beside it, so that only the
	// rename is left after the check: a person saving again meanwhile is not
	// written over (found by the same review: Replace flushed after the
	// check).
	pending, err := atomicfile.Prepare(full, out)
	if err != nil {
		return "it could not be written as the group publishes it: " + err.Error()
	}
	if again, err := readLimit(full, mergeLimit); err != nil || !bytes.Equal(again, data) {
		pending.Abort()
		return "it changed while it was read: it goes when it stands still"
	}
	if err := pending.Commit(); err != nil {
		return "it could not be written as the group publishes it: " + err.Error()
	}
	if reformed {
		return "written in the form the group publishes: it goes next cycle"
	}
	return "an edit of a setting in conflict, written as its resolution: it goes next cycle"
}

// keyConflicts names the declarations of the root that hold units in
// conflict, with how many, as the files this machine keeps say (design 28,
// R9): they are not applied anywhere until a person resolves them.
func (c *wrun) keyConflicts() []string {
	s := c.s
	var out []string
	for _, path := range slices.Sorted(maps.Keys(s.state.Local)) {
		if kindFor(s.m.Class, path) != kindDecl {
			continue
		}
		data, err := readLimit(filepath.Join(c.p.Root, filepath.FromSlash(path)), mergeLimit)
		if err != nil {
			continue
		}
		conflicts, err := decl.Conflicts(path, data)
		if err != nil || len(conflicts) == 0 {
			continue
		}
		out = append(out, fmt.Sprintf("%s (%d)", path, len(conflicts)))
	}
	return out
}
