package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// Tests of the independent review of step 12c, taken in: each showed a
// defect, fixed since, and its comment says it as it was.

// Review of 12c: a preview of a folder before any group, on a machine that
// has never had a workspace group (the owner's first look at C:\src), keeps
// its whole list in a file as it says it does.
func TestAPreviewOfAFolderKeepsItsWholeListOnAFreshMachine(t *testing.T) {
	m := newMachine(t)
	root := m.root(t)
	if err := os.WriteFile(filepath.Join(root, "a.md"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code := m.cli(t, "workspace", "preview", "--root", root)
	if code != 0 {
		t.Fatalf("preview --root: %d %s", code, errs)
	}
	if strings.Contains(errs, "could not be kept") || !strings.Contains(out, "Every path, in full:") {
		t.Errorf("the whole list of a preview before any group was not kept:\nstdout:\n%s\nstderr:\n%s", out, errs)
	}
}

// Review of 12c: mark --force on a root in doubt takes this machine's
// approval back (MarkReport.Unapproved, design R14): every later cycle is
// refused until a new preview is approved. The command says the root is
// marked, and nothing of the approval it took.
func TestMarkWithForceSaysTheApprovalWasTakenBack(t *testing.T) {
	m := newMachine(t)
	root := m.root(t)
	for _, name := range []string{"a.md", "b.md", "c.md"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		back := time.Now().Add(-time.Minute)
		if err := os.Chtimes(filepath.Join(root, name), back, back); err != nil {
			t.Fatal(err)
		}
	}
	if _, errs, code := m.cli(t, "workspace", "init", "--remote", t.TempDir(), "--root", root); code != 0 {
		t.Fatalf("init: %d %s", code, errs)
	}
	out, errs, code := m.cli(t, "workspace", "preview")
	if code != 0 {
		t.Fatalf("preview: %d %s", code, errs)
	}
	if _, errs, code := m.cli(t, "workspace", "sync", "--approve", field(t, out, `workspace sync --approve (\S+)`)); code != 0 {
		t.Fatalf("sync --approve: %d %s", code, errs)
	}
	// The root emptied, as another folder or a backup would show.
	for _, name := range []string{"a.md", "b.md", "c.md"} {
		if err := os.Remove(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	out, errs, code = m.cli(t, "workspace", "mark", "--force")
	if code != 0 {
		t.Fatalf("mark --force: %d %s\n%s", code, errs, out)
	}
	if _, errs, _ := m.cli(t, "workspace", "sync"); !strings.Contains(errs, "approve a preview") {
		t.Fatalf("a cycle after mark --force was not refused: %s", errs)
	}
	if !strings.Contains(strings.ToLower(out), "approv") && !strings.Contains(out, "preview") {
		t.Errorf("mark --force took the approval back and did not say so:\n%s", out)
	}
}

// Review of 12c: the log says a note once (help: "saying a note or an error
// once"). Two cycles of a first synchronization whose engine notes are the
// same, but which sent a different number of approved versions, write every
// note again: the count is put among the notes, whose digest it changes.
func TestTheLogSaysTheSameNotesOnceThroughAFirstSynchronization(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "sync.log")
	l := cycleLog{path: logFile, limit: logLimit}
	notes := []string{"links/x: is a link or a junction, which is never followed"}
	now := time.Now()
	for i, approved := range []int{4000, 3500} {
		r := reconcile.WorkspaceReport{Published: approved, Approved: approved, Notes: notes, Cut: true}
		if err := l.recordEntry(now.Add(time.Duration(i)*5*time.Minute), loggedReport(r), nil); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "note: "+notes[0]); n != 1 {
		t.Errorf("the same engine note was written %d times by two cycles:\n%s", n, data)
	}
}
