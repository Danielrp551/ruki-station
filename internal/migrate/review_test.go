package migrate

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// Each test here reproduces a finding of an independent review of the walks
// that look outside the moved folder.

// A scheduled task that runs a script kept in the home folder made the plan
// rewrite whatever else sat there, shell history and a backup of
// ~/.claude.json among it.
func TestATaskRunningFromTheHomeFolderDoesNotWalkIt(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	script := filepath.Join(f.home, "daily.ps1")
	write(t, script, "Get-ChildItem '"+f.from+"'\n")
	write(t, filepath.Join(f.home, ".bash_history"), "cd "+filepath.ToSlash(f.from)+"\n")
	inside := filepath.Join(f.from, "tools", "run.cmd")
	write(t, inside, "cd "+f.from+"\r\n")
	tasks := func() (map[string][]taskAction, error) {
		return map[string][]taskAction{
			`\Daily`:  {{Command: "powershell.exe", Arguments: `-File "` + script + `"`, WorkingDirectory: f.home}},
			`\Inside`: {{Command: inside}},
		}, nil
	}
	p, err := Build(Options{Home: f.home, From: f.from, To: f.to, tasks: tasks})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	for _, r := range p.Rewrites {
		if r.Kind == KindLauncher {
			t.Errorf("%s planned as a launcher, from a folder no task owns alone", r.Path)
		}
	}
	for _, r := range p.InsideTree {
		if strings.EqualFold(r.Path, inside) {
			return // rewritten once, as the tree
		}
	}
	t.Errorf("%s, inside the moved folder, is not planned as part of the tree", inside)
}

// Links in instruction folders were followed past every exclusion the other
// walks keep: into a folder holding the moved one, into a profile, into a
// virtual environment not named .venv.
func TestLinksFromInstructionsKeepTheOtherWalksExclusions(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	skills := filepath.Join(f.home, ".claude", "skills")
	mkdir(t, skills)
	linkDir(t, filepath.Join(skills, "up"), filepath.Dir(f.from))
	linkDir(t, filepath.Join(skills, "profile"), filepath.Join(f.home, ".claude"))

	env := filepath.Join(f.home, "tools", "skill-x", "env")
	write(t, filepath.Join(env, "pyvenv.cfg"), "home = C:\\Python312\n")
	write(t, filepath.Join(env, "Scripts", "activate.bat"), "rem "+f.from+"\n")
	write(t, filepath.Join(f.home, "tools", "skill-x", "SKILL.md"), "Run "+f.from+`\x.py`+"\n")
	linkDir(t, filepath.Join(skills, "skill-x"), filepath.Join(f.home, "tools", "skill-x"))

	other := filepath.Join(f.projects, pathspell.ProjectKey(filepath.Join(filepath.Dir(f.home), "elsewhere")))
	write(t, filepath.Join(other, "t.jsonl"), `{"cwd":"x","m":"`+jsonEsc(f.from)+`"}`+"\n")

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var skill bool
	for _, r := range p.Rewrites {
		switch {
		case within(r.Path, f.from):
			t.Errorf("%s is inside the moved folder, reached through a link", r.Path)
		case within(r.Path, env):
			t.Errorf("%s is inside a virtual environment, reached through a link", r.Path)
		case within(r.Path, other):
			t.Errorf("%s is another project's history, reached through a link", r.Path)
		case strings.EqualFold(filepath.Base(r.Path), "SKILL.md") && within(r.Path, filepath.Join(f.home, "tools")):
			skill = true
		}
	}
	if !skill {
		t.Error("the skill behind the link is no longer planned")
	}
}

// Journals hold the originals undo puts back. A workspace that holds them
// must not have them rewritten.
func TestTheJournalsAreNeverRewritten(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	root := filepath.Dir(f.home)
	ws := filepath.Join(root, "src", "tools")
	transcript(t, filepath.Join(f.projects, pathspell.ProjectKey(ws), "w.jsonl"), ws)
	journals := filepath.Join(ws, "state", "migrations")
	backup := filepath.Join(journals, "20260101T000000Z-aaaaaa", "backup", "1")
	write(t, backup, "an original that named "+f.from+"\n")
	write(t, filepath.Join(ws, "notes.md"), "see "+f.from+"\n")

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to, Journals: journals})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var notes bool
	for _, r := range p.Rewrites {
		if within(r.Path, journals) {
			t.Errorf("%s is in the journals and would be rewritten", r.Path)
		}
		notes = notes || strings.EqualFold(filepath.Base(r.Path), "notes.md")
	}
	if !notes {
		t.Error("the workspace's own notes are no longer planned")
	}
}

// In a project key every separator is '-', so a sibling named REPOS-old reads
// like a subfolder REPOS\old. The plan says so.
func TestASiblingWhoseKeyLooksLikeASubfolderIsWarnedAbout(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t) // the fixture has REPOS-old beside REPOS
	mkdir(t, filepath.Join(filepath.Dir(f.from), "REPOSITORIES"))
	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !anyContains(p.Warnings, "REPOS-old") {
		t.Errorf("Warnings = %v, want one about REPOS-old", p.Warnings)
	}
	if anyContains(p.Warnings, "REPOSITORIES") {
		t.Errorf("Warnings = %v; REPOSITORIES has another key and needs no warning", p.Warnings)
	}
}

// This program's folder holds every group's state and what each kept and
// left: a workspace that holds it must not have it rewritten. The folder is
// the one the caller names, wherever it is (design 31, C3).
func TestThisProgramsFolderIsNeverRewritten(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	root := filepath.Dir(f.home)
	ws := filepath.Join(root, "src", "tools")
	transcript(t, filepath.Join(f.projects, pathspell.ProjectKey(ws), "w.jsonl"), ws)
	program := filepath.Join(ws, "station")
	write(t, filepath.Join(program, "workspace", "left", "x", "kept.md"), "a version that named "+f.from+"\n")
	write(t, filepath.Join(ws, "notes.md"), "see "+f.from+"\n")

	for _, guarded := range []bool{true, false} {
		opts := Options{Home: f.home, From: f.from, To: f.to}
		if guarded {
			opts.ProgramDirs = []string{program}
		}
		p, err := Build(opts)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		var notes, inside bool
		for _, r := range p.Rewrites {
			inside = inside || within(r.Path, program)
			notes = notes || strings.EqualFold(filepath.Base(r.Path), "notes.md")
		}
		if inside == guarded {
			t.Errorf("named %v: this program's folder planned %v", guarded, inside)
		}
		if !notes {
			t.Error("the workspace's own notes are no longer planned")
		}
	}
}
