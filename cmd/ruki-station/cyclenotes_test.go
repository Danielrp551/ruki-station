package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// A workspace cycle's own notes come first in its log entry and are never
// cut; its notes on paths are sorted and cut at loggedNotes (design, step
// 13, R11: a note of the cycle sorted after a hundred notes on paths was
// left out).
func TestTheCyclesOwnNotesComeFirstAndWhole(t *testing.T) {
	t.Parallel()
	var paths []string
	for i := range 150 {
		paths = append(paths, fmt.Sprintf("a/%03d.md: it could not be written here", 149-i))
	}
	// The cycle's notes sort after the paths' ("the" after "a/"): sorted
	// with them, as before, they would come last and be cut.
	r := reconcile.WorkspaceReport{Notes: paths, CycleNotes: []string{
		"the remote left 8 objects in a row unanswered",
		"3 objects not taken or given now",
	}}
	e := loggedReport(r)
	if !slices.Equal(e.cycleNotes, r.CycleNotes) || len(e.Notes) != loggedNotes {
		t.Fatalf("logged: the cycle's %q, %d on paths", e.cycleNotes, len(e.Notes))
	}
	if e.Notes[0] != "a/000.md: it could not be written here" {
		t.Errorf("the notes on paths not sorted: %q", e.Notes[0])
	}
	if !strings.Contains(e.header, fmt.Sprintf("the first %d of 150 notes on paths", loggedNotes)) {
		t.Errorf("header %q", e.header)
	}
	path := filepath.Join(t.TempDir(), "sync.log")
	l := cycleLog{path: path, limit: logLimit}
	if err := l.recordEntry(time.Now(), e, nil); err != nil {
		t.Fatal(err)
	}
	log := readLog(t, path)
	first := strings.Index(log, "  note: the remote left 8 objects")
	path0 := strings.Index(log, "  note: a/000.md")
	if first < 0 || path0 < 0 || first > path0 {
		t.Errorf("the cycle's own note not first in the log:\n%s", tail(log, 600))
	}
}

// A cycle's own notes make a cycle worth saying, as its notes on paths do.
func TestACycleWithOnlyItsOwnNotesIsSaid(t *testing.T) {
	t.Parallel()
	if !worked(reconcile.WorkspaceReport{CycleNotes: []string{"a stop request is passed by"}}) {
		t.Error("a cycle with only its own notes was taken for one that did nothing")
	}
}
