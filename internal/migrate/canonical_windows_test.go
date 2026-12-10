//go:build windows

package migrate

import (
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// The first CI run failed because GitHub's Windows runners name the temporary
// folder with a short name, C:\Users\RUNNER~1\...; a short name expands to
// the long one Claude Code and git report.
func TestCanonicalExpandsWindowsShortNames(t *testing.T) {
	t.Parallel()
	long := filepath.Join(tempDir(t), "A folder with a long name")
	mkdir(t, long)
	p, err := windows.UTF16PtrFromString(long)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(p, &buf[0], uint32(len(buf)))
	short := windows.UTF16ToString(buf[:n])
	if err != nil || strings.EqualFold(short, long) {
		t.Skip("this volume does not keep short names")
	}
	if got := canonical(short); got != long {
		t.Errorf("canonical(%s) = %s, want %s", short, got, long)
	}
	if got := canonical(filepath.Join(short, "not-yet")); got != filepath.Join(long, "not-yet") {
		t.Errorf("canonical of a missing tail under a short name = %s", got)
	}
}

// This program's folder named by its short name is still the folder a
// migration never enters, though the walk reaches it by its long name (found
// by mutation testing of design 31, C3).
func TestThisProgramsFolderIsKnownByItsShortName(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	ws := filepath.Join(filepath.Dir(f.home), "src", "tools")
	transcript(t, filepath.Join(f.projects, pathspell.ProjectKey(ws), "w.jsonl"), ws)
	program := filepath.Join(ws, "A program folder with a long name")
	write(t, filepath.Join(program, "kept.md"), "a version that named "+f.from+"\n")
	p, err := windows.UTF16PtrFromString(program)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(p, &buf[0], uint32(len(buf)))
	short := windows.UTF16ToString(buf[:n])
	if err != nil || strings.EqualFold(short, program) {
		t.Skip("this volume does not keep short names")
	}
	plan, err := Build(Options{Home: f.home, From: f.from, To: f.to, ProgramDirs: []string{short}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	for _, r := range plan.Rewrites {
		if within(r.Path, program) {
			t.Errorf("%s is in this program's folder, named by its short name, and would be rewritten", r.Path)
		}
	}
}
