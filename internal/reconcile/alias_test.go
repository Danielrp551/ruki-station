package reconcile

import (
	"os"
	"path/filepath"
	"testing"
)

// alias finds the other name a file is opened by, where the system has one,
// and never takes a file's own name, nor a missing file, for one.
func TestAliasFindsTheNameTheSystemOpens(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	own := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(own, []byte("- a note\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Other files, one listed before it: the alias is the very file opened.
	for _, other := range []string{"a-first.md", "other.md"} {
		if err := os.WriteFile(filepath.Join(dir, other), []byte("- other\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if name, ok := alias(own); ok {
		t.Errorf("a file's own name is taken for an alias of %s", name)
	}
	if name, ok := alias(filepath.Join(dir, "missing.md")); ok {
		t.Errorf("a missing file is taken for an alias of %s", name)
	}
	upper := filepath.Join(dir, "NOTES.md")
	_, err := os.Stat(upper)
	ignoresCase := err == nil
	name, ok := alias(upper)
	if ok != ignoresCase || (ok && name != "notes.md") {
		t.Errorf("alias(NOTES.md) = %q, %v, where the system ignores case: %v", name, ok, ignoresCase)
	}
}
