package migrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// plansNothingIn fails the test for every file p would rewrite inside dir.
func plansNothingIn(t *testing.T, p *Plan, dir string) {
	t.Helper()
	for _, rs := range [][]Rewrite{p.Rewrites, p.InsideTree} {
		for _, r := range rs {
			if strings.EqualFold(filepath.Clean(r.Path), filepath.Clean(dir)) || within(r.Path, dir) {
				t.Errorf("%s (%s) is in this program's folder and would be rewritten", r.Path, r.Kind)
			}
		}
	}
}

// A migration never moves this program's folder, nor a folder into it: a
// program folder inside the folder moved, or one holding its new place, is
// refused before anything is planned, for a plan and for a sweep (found by
// the independent review of design 31, C3).
func TestAMoveOfThisProgramsFolderIsRefused(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	inside := filepath.Join(f.from, "station")
	write(t, filepath.Join(inside, "kept.md"), "a version that named "+f.from+"\n")
	for name, opts := range map[string]Options{
		"inside the folder moved": {Home: f.home, From: f.from, To: f.to, ProgramDirs: []string{inside}},
		"its journals inside it":  {Home: f.home, From: f.from, To: f.to, Journals: filepath.Join(inside, "migrations")},
		"holding the new place":   {Home: f.home, From: f.from, To: f.to, ProgramDirs: []string{filepath.Dir(f.to)}},
	} {
		if _, err := Build(opts); err == nil || !strings.Contains(err.Error(), "hold one another") {
			t.Errorf("%s: %v", name, err)
		}
	}

	mkdir(t, filepath.Dir(f.to))
	if err := os.Rename(f.from, f.to); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(f.to, "station")
	if _, err := BuildSweep(Options{Home: f.home, From: f.from, To: f.to, ProgramDirs: []string{moved}}); err == nil || !strings.Contains(err.Error(), "hold one another") {
		t.Errorf("a sweep of a folder that holds this program's: %v", err)
	}
	if _, err := Sweep(ApplyOptions{Options: Options{Home: f.home, From: f.from, To: f.to, ProgramDirs: []string{moved}}, StateDir: filepath.Join(moved, "migrations")}); err == nil {
		t.Error("sweep --yes went through a folder that holds this program's")
	}
	if got, err := os.ReadFile(filepath.Join(moved, "kept.md")); err != nil || !strings.Contains(string(got), f.from) {
		t.Errorf("this program's folder was rewritten: %q, %v", got, err)
	}
}

// A folder kept out that is not an absolute path is refused: a relative one
// would match no path a walk reaches (found by the independent review of
// C3).
func TestARelativeProgramFolderIsRefused(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	for name, opts := range map[string]Options{
		"this program's folder": {Home: f.home, From: f.from, To: f.to, ProgramDirs: []string{"station"}},
		"the journals":          {Home: f.home, From: f.from, To: f.to, Journals: "migrations"},
	} {
		if _, err := Build(opts); err == nil || !strings.Contains(err.Error(), "absolute path") {
			t.Errorf("%s relative: %v", name, err)
		}
	}
}

// --also may not name a path in this program's folder (found by the
// independent review of C3).
func TestAlsoInThisProgramsFolderIsRefused(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	program := filepath.Join(filepath.Dir(f.home), "station")
	kept := filepath.Join(program, "kept.md")
	write(t, kept, "a version that named "+f.from+"\n")
	if _, err := Build(Options{Home: f.home, From: f.from, To: f.to, ProgramDirs: []string{program}, Also: []string{kept}}); err == nil || !strings.Contains(err.Error(), "this program's own folder") {
		t.Errorf("--also in this program's folder: %v", err)
	}
}

// A walk that reaches this program's folder by another road never plans a
// file in it: an instruction folder that is a link into it, a project's
// memory that is a junction into it, and the folder itself named by a link
// while a workspace reaches it by its real path (found by the independent
// review of C3).
func TestThisProgramsFolderIsKeptOutWhateverTheRoad(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	root := filepath.Dir(f.home)
	program := filepath.Join(root, "src", "tools", "station")
	skills := filepath.Join(program, "config", "root", "files", "skills")
	write(t, filepath.Join(skills, "kept.md"), "run in "+f.from+"\n")
	write(t, filepath.Join(skills, "s", "kept.md"), "run in "+f.from+"\n")
	if err := link.Dir(filepath.Join(f.home, ".claude", "skills"), skills); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(program, "memory")
	write(t, filepath.Join(shared, "notes.md"), "see "+f.from+"\n")
	other := filepath.Join(f.projects, pathspell.ProjectKey(filepath.Join(root, "elsewhere")))
	mkdir(t, other)
	if err := link.Dir(filepath.Join(other, "memory"), shared); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Dir(program)
	transcript(t, filepath.Join(f.projects, pathspell.ProjectKey(ws), "w.jsonl"), ws)
	write(t, filepath.Join(ws, "notes.md"), "see "+f.from+"\n")
	named := filepath.Join(root, "station-link")
	if err := link.Dir(named, program); err != nil {
		t.Fatal(err)
	}

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to, ProgramDirs: []string{named}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	plansNothingIn(t, p, program)
	var notes bool
	for _, r := range p.Rewrites {
		notes = notes || strings.EqualFold(filepath.Clean(r.Path), filepath.Join(ws, "notes.md"))
	}
	if !notes {
		t.Error("the workspace's own notes are no longer planned")
	}
}
