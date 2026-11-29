package migrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// Some files that name the folder belong to no tool the plan knows, such as
// the manifest of the owner's own plugin sync script, which puts the old
// path back into every profile, or a launcher. The owner names them, a file
// or a folder, and they are rewritten with the same journal as the rest.
func TestFilesTheOwnerNamesAreRewrittenWithTheMove(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	manifest := filepath.Join(f.home, ".claude-shared-plugins", "manifest.json")
	write(t, manifest, `{"marketplaces":{"empresa-os":{"source":"directory","path":"`+jsonEsc(f.from)+`\\empresa-os"}}}`)
	scripts := filepath.Join(filepath.Dir(f.home), "Scripts")
	launcher := filepath.Join(scripts, "billing.cmd")
	write(t, launcher, "cd /d "+f.from+"\r\nclaude\r\n")
	write(t, filepath.Join(scripts, "other.cmd"), "echo nothing\r\n")
	instructions := filepath.Join(f.home, ".claude", "CLAUDE.md")
	write(t, instructions, "Code lives in "+f.from+"\n")

	opts := Options{Home: f.home, From: f.from, To: f.to, Also: []string{manifest, scripts, instructions}}
	p, err := Build(opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	seen := map[string]int{}
	for _, r := range p.Rewrites {
		seen[strings.ToLower(r.Path)]++
	}
	for path, kind := range map[string]string{manifest: KindAlso, launcher: KindAlso, instructions: KindInstructions} {
		n := 0
		for _, r := range p.Rewrites {
			if strings.EqualFold(r.Path, path) {
				n++
				if r.Kind != kind {
					t.Errorf("%s planned as %s, want %s", path, r.Kind, kind)
				}
			}
		}
		if n != 1 {
			t.Errorf("%s planned %d times, want once", path, n)
		}
	}

	res, err := Apply(ApplyOptions{Options: opts, StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	for _, path := range []string{manifest, launcher} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if pathspell.Count(string(b), f.from).Total() != 0 || pathspell.Count(string(b), f.to).Total() == 0 {
			t.Errorf("%s after the move: %q", path, b)
		}
	}
	if _, err := Undo(f.home, res.Journal); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if b, _ := os.ReadFile(launcher); !strings.Contains(string(b), f.from) {
		t.Errorf("undo did not restore %s: %q", launcher, b)
	}
}

// A name that does not exist is a typo, and one inside the folder is already
// covered; neither is accepted silently.
func TestAlsoRefusesPathsItCannotUse(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	for _, also := range []string{
		filepath.Join(f.home, "no-such-file.json"),
		filepath.Join(f.from, "pipelines", "run.py"),
		"relative/path.json",
	} {
		if _, err := Build(Options{Home: f.home, From: f.from, To: f.to, Also: []string{also}}); err == nil {
			t.Errorf("Build accepted --also %s", also)
		}
	}
}
