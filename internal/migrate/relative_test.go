package migrate

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// The real case: Documents\Projects\companies, inside the home folder, moved
// to src\personal\ventures, outside it. Memory and documents that named it
// below the home folder are rewritten to the new absolute path; a script
// that does is listed for review; Claude Code's history is left alone and not
// listed.
func TestMentionsBelowTheHomeFolderAreRewrittenInProseAndReportedInCode(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	from := filepath.Join(home, "Documents", "Projects", "companies")
	to := filepath.Join(root, "src", "personal", "ventures")
	projects := filepath.Join(home, ".claude", "projects")
	write(t, filepath.Join(home, ".claude", "settings.json"), "{}")
	write(t, filepath.Join(home, ".claude.json"), `{"projects":{}}`)
	transcript(t, filepath.Join(projects, pathspell.ProjectKey(from), "v1.jsonl"), from)

	// Another workspace, with its memory, a document, a script and history.
	clinics := filepath.Join(root, "src", "acme", "clinics")
	key := pathspell.ProjectKey(clinics)
	transcript(t, filepath.Join(projects, key, "c1.jsonl"), clinics)
	history := filepath.Join(projects, key, "c2.jsonl")
	write(t, history, `{"message":"the vault is in Documents/Projects/companies/Lumen"}`+"\n")
	memory := filepath.Join(projects, key, "memory", "lumen.md")
	write(t, memory, "The key goes only to `Documents/Projects/companies/Lumen/secrets/`.\n")
	doc := filepath.Join(clinics, "ANALYSIS", "00_SOURCES.md")
	write(t, doc, "Source = `Documents\\Projects\\companies\\Lumen\\00-identity`\n")
	script := filepath.Join(clinics, "scripts", "key.py")
	write(t, script, "VAULT = HOME / 'Documents/Projects/companies/Lumen/secrets'\n")

	// Inside the moved folder: a note and a script.
	note := filepath.Join(from, "Lumen", "README.md")
	write(t, note, "See ~/Documents/Projects/companies/Lumen/70-technology.\n")
	inner := filepath.Join(from, "Lumen", "tools", "env.mjs")
	write(t, inner, "// reads %USERPROFILE%\\Documents\\Projects\\companies\\Lumen\\secrets\n")

	p, err := Build(Options{Home: home, From: from, To: to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	rel := map[string]int{}
	for _, r := range append(append([]Rewrite{}, p.Rewrites...), p.InsideTree...) {
		rel[strings.ToLower(r.Path)] = r.Relative
	}
	for _, want := range []string{memory, doc, note} {
		if rel[strings.ToLower(want)] != 1 {
			t.Errorf("%s planned with %d mentions below the home folder, want 1", want, rel[strings.ToLower(want)])
		}
	}
	reported := map[string]bool{}
	for _, m := range p.RelativeMentions {
		reported[strings.ToLower(m.Path)] = true
	}
	for _, want := range []string{script, inner} {
		if !reported[strings.ToLower(want)] {
			t.Errorf("RelativeMentions = %v, want %s listed for review", p.RelativeMentions, want)
		}
	}
	if reported[strings.ToLower(history)] {
		t.Errorf("Claude Code history listed for review: %s", history)
	}

	res, err := Apply(ApplyOptions{Options: Options{Home: home, From: from, To: to}, StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	newNote := filepath.Join(to, "Lumen", "README.md")
	for path, want := range map[string]string{
		memory:  "`" + filepath.ToSlash(to) + "/Lumen/secrets/`",
		doc:     "`" + to + `\Lumen\00-identity` + "`",
		newNote: "See " + filepath.ToSlash(to) + "/Lumen/70-technology.",
	} {
		if got := read(t, path); !strings.Contains(got, want) {
			t.Errorf("%s after the move: %q, want it to hold %q", path, got, want)
		}
	}
	for _, path := range []string{script, history, filepath.Join(to, "Lumen", "tools", "env.mjs")} {
		if got := read(t, path); !strings.Contains(got, "Documents") {
			t.Errorf("%s was rewritten, but code and history are left for review: %q", path, got)
		}
	}
	if _, err := Undo(home, res.Journal); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if got := read(t, memory); !strings.Contains(got, "`Documents/Projects/companies/Lumen/secrets/`") {
		t.Errorf("memory after undo: %q", got)
	}
}
