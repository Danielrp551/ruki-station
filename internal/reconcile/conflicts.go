package reconcile

import (
	"bytes"
	"slices"
)

// conflictWritten reports path as a conflict to resolve when head, just
// written here with content, holds conflict markers. Found in the move to
// R2: the machine that merged reported the conflict, and the other, which
// wrote the merge a few minutes later, reported none, so a person looking at
// that machine was never told.
func (c *run) conflictWritten(path, head string, content []byte) {
	if c.conflicted(head, content) && !slices.Contains(c.r.Conflicts, path) {
		c.r.Conflicts = append(c.r.Conflicts, path)
	}
}

// openingMarker begins the line a merge opens each conflict with, followed
// by the name of a version.
const openingMarker = "<<<<<<< version "

// conflicted tells whether version id holds conflict markers to resolve: a
// line opening a conflict that names a version of its own history, as a
// merge writes it, and as it stays in an edit that did not resolve it. Text
// that only looks like one names no version of the file's history.
func (c *run) conflicted(id string, content []byte) bool {
	history := c.s.graph.ancestors(id)
	named := make(map[string]bool, len(history))
	for a := range history {
		named[short(a)] = true
	}
	for line := range bytes.Lines(content) {
		if rest, ok := bytes.CutPrefix(line, []byte(openingMarker)); ok && len(rest) >= labelLength && named[string(rest[:labelLength])] {
			return true
		}
	}
	return false
}
