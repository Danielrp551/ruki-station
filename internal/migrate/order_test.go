package migrate

import (
	"path/filepath"
	"strings"
	"testing"
)

// A later migration that moved a folder into this one's destination would be
// carried along by undoing this one first, breaking it. Undo goes in reverse
// order, and says which migration to undo first.
func TestUndoWaitsForLaterMigrationsInsideItsFolder(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	state := t.TempDir()
	first, err := Apply(ApplyOptions{Options: Options{Home: f.home, From: f.from, To: f.to}, StateDir: state})
	if err != nil {
		t.Fatalf("first Apply: %v", err)
	}
	extra := filepath.Join(filepath.Dir(f.home), "servicios")
	write(t, filepath.Join(extra, "README.md"), "plan\n")
	second, err := Apply(ApplyOptions{Options: Options{Home: f.home, From: extra, To: filepath.Join(f.to, "servicios")}, StateDir: state})
	if err != nil {
		t.Fatalf("second Apply: %v", err)
	}

	if _, err := Undo(f.home, first.Journal); err == nil || !strings.Contains(err.Error(), filepath.Base(second.Journal)) {
		t.Fatalf("Undo of the first = %v, want a refusal naming %s", err, filepath.Base(second.Journal))
	}
	if !exists(f.to) || exists(f.from) {
		t.Fatal("the refused undo moved something")
	}
	if _, err := Undo(f.home, second.Journal); err != nil {
		t.Fatalf("Undo of the second: %v", err)
	}
	if _, err := Undo(f.home, first.Journal); err != nil {
		t.Fatalf("Undo of the first, after the second: %v", err)
	}
	if !exists(filepath.Join(extra, "README.md")) || !exists(filepath.Join(f.from, "pipelines", "run.py")) || exists(f.to) {
		t.Error("undoing both in reverse order did not put both folders back")
	}
}
