package repos

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The tests of what the third round of the independent review of 16a found
// (research 87, F2 to F4).

// F2: no clone is made at a name a tool runs a program from in the folder
// that holds it.
func TestF2NamesToolsRunFrom(t *testing.T) {
	l := Looker{Root: t.TempDir()}
	for _, p := range []string{"work/venv", "work/env", "vendor", "x/virtualenv", "x/gradle", "x/CVS", "x/rcs", "x/SCCS", "x/Vendor/y"} {
		if seen := l.Look(context.Background(), p, Remote{Owner: "example-org", Name: "x"}); seen.Here != Fenced {
			t.Errorf("%s is %+v, not fenced", p, seen)
		}
	}
}

// F2: a clone whose own folder, as checked out, is one the rules keep out
// (a virtual environment by its pyvenv.cfg) is not put in place.
func TestF2TheClonesOwnFolderIsJudged(t *testing.T) {
	l := newLab(t)
	l.serve(t, "example-org", "py", map[string]string{"pyvenv.cfg": "home = x\n", "a.txt": "a\n"})
	m := labMachine(t, l, l.git(t, filepath.Join(t.TempDir(), "asked")))
	s := open(t, m)
	out := s.Clone(context.Background(), choiceOf("example-org", "py", "work/py"), false, time.Minute)
	if out.Done || out.Failure != FailPath || !strings.Contains(out.Why, "keeps out") {
		t.Fatalf("a clone that is a virtual environment did %+v", out)
	}
	for _, p := range []string{"work/py", "work/py" + StagingSuffix} {
		if _, err := os.Lstat(filepath.Join(m.Root, filepath.FromSlash(p))); !os.IsNotExist(err) {
			t.Errorf("%s is left: %v", p, err)
		}
	}
}

// F3: .github is a clone's name only where no repository holds it.
func TestF3GitHubOnlyOutsideARepository(t *testing.T) {
	root := t.TempDir()
	repoAt(t, root, "work/outer")
	write(t, root, map[string]string{"example-org/notes.md": "x"})
	l := Looker{Root: root, Git: scanGit(t)}
	want := Remote{Owner: "example-org", Name: ".github"}
	for p, here := range map[string]Here{"work/outer/.github": Fenced, "work/outer/sub/.github": Fenced, "example-org/.github": Free, ".github": Free} {
		if seen := l.Look(context.Background(), p, want); seen.Here != here {
			t.Errorf("%s is %+v, not %v", p, seen, here)
		}
	}
}

// F4: a repository of a name no clone may have, here and on the other
// machine, is here already in the turn and in repos alike; removed, it is
// gone as any other.
func TestF4ADotRepositoryAlike(t *testing.T) {
	root := t.TempDir()
	dir := repoAt(t, root, "home/.config/nvim")
	plainGit(t, dir, "remote", "add", "origin", "https://github.com/example-org/nvim")
	m := Machine{ID: machineB, Root: root, Dir: t.TempDir(), ConfigRoot: t.TempDir(), Git: scanGit(t)}
	s := open(t, m)
	if _, _, _, err := s.Scan(context.Background(), time.Time{}, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.State.known("home/.config/nvim"); !ok {
		t.Fatalf("the scan did not find it: %+v", s.State.Known)
	}
	rec := Record{Machine: machineA, At: 1, Repos: []Repo{{Path: "home/.config/nvim", URL: "https://github.com/example-org/nvim", By: ByOwner}}}
	turn := (Chooser{Looker: m.Looker(), State: s.State, Now: time.Now()}).Choose(context.Background(), []Record{rec})
	look := (Chooser{Looker: m.Looker(), State: s.State, Now: time.Now(), Disk: true}).Choose(context.Background(), []Record{rec})
	if turn[0].Kind != HereAlready || look[0].Kind != HereAlready {
		t.Errorf("the turn says %v, repos %v", turn[0].Kind, look[0].Kind)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.Scan(context.Background(), time.Time{}, true); err != nil {
		t.Fatal(err)
	}
	if !s.State.goneHere("home/.config/nvim") {
		t.Errorf("its removal is not gone: %+v", s.State.Gone)
	}
}
