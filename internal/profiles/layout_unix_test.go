//go:build !windows

package profiles

import (
	"os"
	"path/filepath"
	"testing"
)

// Outside Windows: a symbolic link to a file is not a folder, a link written
// relative is read against its own folder, and an entry the system refuses
// to say anything of does not read, never "missing" (found by the
// independent review of step 14d's third commit).
func TestReadOutsideWindows(t *testing.T) {
	home := t.TempDir()
	work := filepath.Join(home, ".claude-work")
	write(t, filepath.Join(work, "settings.json"), "{}")
	write(t, filepath.Join(home, "a-file"), "x")
	if err := os.Symlink(filepath.Join(home, "a-file"), filepath.Join(work, "skills")); err != nil {
		t.Fatal(err)
	}
	mkdir(t, filepath.Join(home, "x"))
	if err := os.Symlink(filepath.Join("..", "x"), filepath.Join(work, "agents")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "nowhere"), filepath.Join(work, "old")); err != nil {
		t.Fatal(err)
	}
	locked := mkdir(t, filepath.Join(work, "tasks"))
	mkdir(t, filepath.Join(locked, "inside"))
	p := Profile{ID: "work", Folder: ".claude-work", Links: map[string]string{"agents": filepath.Join("..", "x")}}
	l, err := Read(home, []Profile{p})
	if err != nil {
		t.Fatal(err)
	}
	st := l.Profiles[0]
	kinds := map[string]Shared{}
	for _, sh := range st.Shared {
		kinds[sh.Name] = sh
	}
	if kinds["skills"].Kind != NotAFolder {
		t.Errorf("a link to a file: %+v", kinds["skills"])
	}
	if len(st.Links) != 1 || st.Links[0].Kind != AsDeclared {
		t.Errorf("a relative link: %+v", st.Links)
	}
	if len(st.Broken) != 1 || st.Broken[0] != filepath.Join(work, "old") {
		t.Errorf("a relative link to nothing: %v", st.Broken)
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	if err := os.Chmod(work, 0o200); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(work, 0o700) })
	if sh := shared(filepath.Join(work, "tasks"), ""); sh.Kind != Unreadable || sh.Err == "" {
		t.Errorf("a folder that does not read: %+v", sh)
	}
}
