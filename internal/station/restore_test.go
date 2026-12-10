package station

import (
	"errors"
	"path/filepath"
	"testing"
)

// A path asked for is the group's path below the root: one given relative
// is taken as written, with "/"; an absolute one must be the root or below
// it; nothing climbs out.
func TestAPathAskedForIsBelowTheRoot(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "src")
	for in, want := range map[string]string{
		"docs/a.md":                         "docs/a.md",
		filepath.Join("docs", "b.md"):       "docs/b.md",
		"./docs/../c.md":                    "c.md",
		filepath.Join(root, "docs", "d.md"): "docs/d.md",
		root:                                "",
		".":                                 "",
	} {
		if got, err := belowRoot("workspace", root, in); err != nil || got != want {
			t.Errorf("belowRoot(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"../out.md", filepath.Join(filepath.Dir(root), "other", "e.md"), ".."} {
		if got, err := belowRoot("workspace", root, in); !errors.Is(err, errNotBelowRoot) {
			t.Errorf("belowRoot(%q) = %q, %v; want refused", in, got, err)
		}
	}
}
