package migrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// Found in real migrations: a workspace's documents named another workspace's
// folder, and company notes named the folder of a workspace Claude Code was
// only ever opened in through a repository inside it. The plan finds them in
// every folder Claude Code has worked in, without searching the home folder
// or entering the folder being moved.
func TestPlanFindsReferencesInTheOtherWorkspaces(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	root := filepath.Dir(f.home)

	// A workspace with sessions of its own.
	clinics := filepath.Join(root, "OneDrive", "Documents", "CLINICS")
	transcript(t, filepath.Join(f.projects, pathspell.ProjectKey(clinics), "c1.jsonl"), clinics)
	doc := filepath.Join(clinics, "ANALYSIS", "00_SOURCES.md")
	write(t, doc, "clone `"+filepath.ToSlash(f.from)+"/mailer`\n")
	write(t, filepath.Join(clinics, "notes.md"), "nothing to see\n")
	history := filepath.Join(f.projects, pathspell.ProjectKey(clinics), "c2.jsonl")
	write(t, history, `{"type":"user","message":"look in `+jsonEsc(f.from)+`"}`+"\n")

	// A workspace known only by a projects entry, for a repository inside it.
	lumen := filepath.Join(root, "OneDrive", "ACME", "LUMEN", "REPOS")
	script := filepath.Join(lumen, "_tools", "env-local.mjs")
	write(t, script, "const BILLING = '"+filepath.ToSlash(f.from)+"';\n")
	mkdir(t, filepath.Join(lumen, "site-web"))

	// A folder holding the moved one, and the home folder, both opened once.
	parent := filepath.Dir(f.from)
	write(t, filepath.Join(parent, "INDEX.md"), "BILLING is in "+f.from+"\n")
	write(t, filepath.Join(f.home, "notes.txt"), "old: "+f.from+"\n")

	withEntries(t, f,
		[2]string{filepath.ToSlash(f.from), `{}`},
		[2]string{filepath.ToSlash(filepath.Join(lumen, "site-web")), `{}`},
		[2]string{filepath.ToSlash(parent), `{}`},
		[2]string{filepath.ToSlash(f.home), `{}`})

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	searched := strings.ToLower(strings.Join(p.Workspaces, "\n"))
	for _, want := range []string{clinics, filepath.Join(lumen, "site-web"), parent} {
		if !strings.Contains(searched, strings.ToLower(want)) {
			t.Errorf("Workspaces = %v, want %s searched", p.Workspaces, want)
		}
	}
	if strings.Contains(searched, strings.ToLower(f.home)+"\n") || strings.HasSuffix(searched, strings.ToLower(f.home)) {
		t.Errorf("Workspaces = %v, the home folder must not be searched", p.Workspaces)
	}

	kinds := map[string]string{}
	for _, r := range p.Rewrites {
		kinds[strings.ToLower(r.Path)] = r.Kind
		if within(r.Path, f.from) {
			t.Errorf("%s is inside the moved folder and would be rewritten twice", r.Path)
		}
	}
	for _, want := range []string{doc, filepath.Join(parent, "INDEX.md")} {
		if kinds[strings.ToLower(want)] != KindWorkspace {
			t.Errorf("%s planned as %q, want %q", want, kinds[strings.ToLower(want)], KindWorkspace)
		}
	}
	if kinds[strings.ToLower(filepath.Join(f.home, "notes.txt"))] != "" {
		t.Error("a file in the home folder was searched")
	}
	// The repository's workspace is only known by the repository, so the
	// script beside it is found with --also, which walks around the move.
	if kinds[strings.ToLower(script)] != "" {
		t.Errorf("%s was found without being in a known folder", script)
	}

	opts := applyOpts(t, f)
	opts.Also = []string{filepath.Dir(lumen), root}
	res, err := Apply(opts)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	for _, path := range []string{doc, script, filepath.Join(parent, "INDEX.md")} {
		got := read(t, path)
		if pathspell.Count(got, f.from).Total() != 0 || pathspell.Count(got, f.to).Total() == 0 {
			t.Errorf("%s after the move: %q, want it to name %s", path, got, f.to)
		}
	}
	if got := read(t, filepath.Join(f.to, "pipelines", "run.py")); pathspell.Count(got, f.to).Total() == 0 {
		t.Errorf("the moved tree's own file was not rewritten once at its new place: %q", got)
	}
	// --also over a folder that holds the home folder still leaves Claude
	// Code's state to the parts of the plan that know it: another project's
	// transcript that mentions the move is history and stays as it was.
	for _, r := range res.Plan.Rewrites {
		if r.Kind == KindAlso && within(r.Path, filepath.Join(f.home, ".claude")) {
			t.Errorf("%s is Claude Code state, walked as --also", r.Path)
		}
	}
	if got := read(t, history); pathspell.Count(got, f.from).Total() == 0 {
		t.Errorf("another project's transcript was rewritten: %q", got)
	}
	if _, err := Undo(f.home, res.Journal); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if got := read(t, doc); pathspell.Count(got, f.from).Total() == 0 {
		t.Errorf("%s after undo: %q, want the old path back", doc, got)
	}
	if _, err := os.Stat(f.from); err != nil {
		t.Errorf("after undo the folder is not back: %v", err)
	}
}
