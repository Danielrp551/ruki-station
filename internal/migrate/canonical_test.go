package migrate

import (
	"path/filepath"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/link"
)

// A link named as the last element stays the thing named (a bridge, a
// junction to move); everything reached through one is resolved; a tail that
// does not exist yet is kept after the deepest folder that does.
func TestCanonicalResolvesWhatIsAboveAndKeepsALinkNamed(t *testing.T) {
	t.Parallel()
	root := tempDir(t)
	target := filepath.Join(root, "real")
	mkdir(t, filepath.Join(target, "child"))
	named := filepath.Join(root, "link")
	if err := link.Dir(named, target); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		named:                         named,
		filepath.Join(named, "child"): filepath.Join(target, "child"),
		filepath.Join(named, "child", "new", "to"): filepath.Join(target, "child", "new", "to"),
		filepath.Join(root, "missing", "x"):        filepath.Join(root, "missing", "x"),
	} {
		if got := canonical(in); got != want {
			t.Errorf("canonical(%s) = %s, want %s", in, got, want)
		}
	}
}
