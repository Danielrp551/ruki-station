package migrate

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// outsideRefs adds, to a fixture, references to the folder being moved from
// outside the moved projects: another project's memory, the profile's own
// instructions, and a skill reached by two profiles through a link. It also
// adds an old backup of the projects folder, which is history and is left
// alone. It returns the three files that should be rewritten.
func outsideRefs(t *testing.T, f fixture, mention string) (otherMemory, instructions, skill string) {
	t.Helper()
	other := filepath.Join(filepath.Dir(f.from), "CLINICS")
	otherKey := pathspell.ProjectKey(other)
	transcript(t, filepath.Join(f.projects, otherKey, "c1.jsonl"), other)
	otherMemory = filepath.Join(f.projects, otherKey, "memory", "billing.md")
	write(t, otherMemory, "BILLING lives in "+mention+"\n")
	write(t, filepath.Join(f.projects, otherKey, "memory", "unrelated.md"), "nothing here\n")

	instructions = filepath.Join(f.home, ".claude", "CLAUDE.md")
	write(t, instructions, "Run python "+filepath.ToSlash(mention)+"/billing/query.py\n")
	skill = filepath.Join(f.home, ".claude", "skills", "db", "SKILL.md")
	write(t, skill, "The helper is at "+mention+`\billing`+"\n")
	write(t, filepath.Join(f.home, ".claude-work", "settings.json"), "{}")
	linkDir(t, filepath.Join(f.home, ".claude-work", "skills"), filepath.Join(f.home, ".claude", "skills"))

	write(t, filepath.Join(f.home, ".claude", "projects.pre-backup", otherKey, "memory", "billing.md"), "BILLING lives in "+mention+"\n")
	return otherMemory, instructions, skill
}

// A session in another project that reads "BILLING lives in <old folder>", or a
// global instruction to run a script there, goes looking in the wrong place.
// Those files are rewritten where they are, each once however many profiles
// reach it, and undo puts them back.
func TestApplyRewritesReferencesFromOutsideTheMovedProjects(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	otherMemory, instructions, skill := outsideRefs(t, f, f.from)
	want := map[string]string{
		filepath.Join(filepath.Base(filepath.Dir(filepath.Dir(otherMemory))), "memory", "billing.md"): KindOtherMemory,
		filepath.Join(".claude", "CLAUDE.md"):     KindInstructions,
		filepath.Join("skills", "db", "SKILL.md"): KindInstructions,
	}

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	for suffix, kind := range want {
		n := 0
		for _, r := range p.Rewrites {
			if strings.HasSuffix(strings.ToLower(r.Path), strings.ToLower(suffix)) {
				n++
				if r.Kind != kind {
					t.Errorf("%s planned as %s, want %s", r.Path, r.Kind, kind)
				}
			}
		}
		if n != 1 {
			t.Errorf("…%s planned %d times, want once", suffix, n)
		}
	}
	planned := map[string]string{}
	for _, r := range p.Rewrites {
		if strings.Contains(r.Path, "projects.pre-backup") {
			t.Errorf("an old backup would be rewritten: %s", r.Path)
		}
		k := strings.ToLower(r.Path)
		if kind, twice := planned[k]; twice {
			t.Errorf("%s planned twice, as %s and as %s", r.Path, kind, r.Kind)
		}
		planned[k] = r.Kind
	}

	originals := map[string]string{}
	for _, path := range []string{otherMemory, instructions, skill} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		originals[path] = string(b)
	}
	res, err := Apply(applyOpts(t, f))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	for path := range originals {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if pathspell.Count(string(b), f.from).Total() != 0 || pathspell.Count(string(b), f.to).Total() == 0 {
			t.Errorf("%s after the move: %q, want it to name %s", path, b, f.to)
		}
	}
	if _, err := Undo(f.home, res.Journal); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	for path, orig := range originals {
		if b, _ := os.ReadFile(path); string(b) != orig {
			t.Errorf("%s after undo: %q, want %q", path, b, orig)
		}
	}
}

// A sweep finishes the same work after a move that did not do it.
func TestSweepRewritesReferencesFromOutsideTheMovedProjects(t *testing.T) {
	t.Parallel()
	f, _ := movedWithLeftovers(t)
	otherMemory, instructions, skill := outsideRefs(t, f, f.from)

	if _, err := Sweep(sweepOpts(t, f)); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	for _, path := range []string{otherMemory, instructions, skill} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if pathspell.Count(string(b), f.from).Total() != 0 {
			t.Errorf("%s still names the old folder: %q", path, b)
		}
	}
}

// linkDir makes link point at target the way profiles share folders: a
// junction on Windows, which needs no privilege, a symbolic link elsewhere.
func linkDir(t *testing.T, link, target string) {
	t.Helper()
	mkdir(t, filepath.Dir(link))
	if runtime.GOOS == "windows" {
		if out, err := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J: %v: %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}
