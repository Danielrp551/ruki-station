package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/migrate"
	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// This program's folder is computed in one place: RUKI_STATION_HOME, made
// absolute, or .ruki-station in the home folder; the station and the
// journals are in it, and a migration keeps out of it and of the default
// one (design 31, C3). Not parallel: it sets the environment and the
// working folder.
func TestThisProgramsFolderIsOne(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	cwd := t.TempDir()
	t.Chdir(cwd)
	def := filepath.Join(home, ".ruki-station")
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	for _, tc := range []struct{ set, want string }{
		{"", def},
		{elsewhere, elsewhere},
		{"relative", filepath.Join(cwd, "relative")},
	} {
		t.Setenv("RUKI_STATION_HOME", tc.set)
		dir, err := programDir()
		if err != nil || !strings.EqualFold(dir, tc.want) {
			t.Errorf("RUKI_STATION_HOME=%q: the folder is %q, %v; want %q", tc.set, dir, err, tc.want)
			continue
		}
		if st, err := newStation(); err != nil || st.Home != dir {
			t.Errorf("RUKI_STATION_HOME=%q: the station is at %q, %v", tc.set, st.Home, err)
		}
		if journals, err := stateDir(); err != nil || journals != filepath.Join(dir, "migrations") {
			t.Errorf("RUKI_STATION_HOME=%q: the journals are at %q, %v", tc.set, journals, err)
		}
		var opts migrate.Options
		if err := keepOut(&opts); err != nil {
			t.Fatal(err)
		}
		want := []string{dir}
		if tc.set != "" {
			want = append(want, def)
		}
		if !slices.Equal(opts.ProgramDirs, want) || opts.Journals != filepath.Join(dir, "migrations") {
			t.Errorf("RUKI_STATION_HOME=%q: a migration keeps out %v and %q; want %v", tc.set, opts.ProgramDirs, opts.Journals, want)
		}
	}
}

// writeTranscript writes a session transcript of Claude Code that worked in
// cwd.
func writeTranscript(t *testing.T, path, cwd string) {
	t.Helper()
	var b strings.Builder
	for _, l := range []map[string]any{
		{"type": "session-owner"},
		{"type": "user", "cwd": cwd, "message": map[string]any{"content": "work in " + cwd}},
	} {
		raw, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	writeFile(t, path, b.String())
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// planned returns the paths a plan's JSON would rewrite.
func planned(t *testing.T, out string) []string {
	t.Helper()
	var p struct {
		Rewrites, InsideTree []struct{ Path string }
	}
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatalf("the plan is not JSON: %v\n%s", err, out)
	}
	var paths []string
	for _, r := range append(p.Rewrites, p.InsideTree...) {
		paths = append(paths, r.Path)
	}
	return paths
}

// A migration never enters this program's folder in use, as
// RUKI_STATION_HOME names it, though a workspace Claude Code worked in holds
// it: not in a plan, not in apply's plan, not in a sweep, and a sweep run
// leaves it as it was (design 31, C3). Not parallel: each machine is its
// environment.
func TestAMigrationNeverEntersThisProgramsFolder(t *testing.T) {
	// Found by the independent review of C3: a temporary folder spelled by
	// its short name, or reached through a link as macOS's is, is not the
	// spelling a migration plans with.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := newMachine(t)
	projects := filepath.Join(m.home, ".claude", "projects")
	from, to := filepath.Join(root, "src", "proj"), filepath.Join(root, "src", "proj-moved")
	writeFile(t, filepath.Join(from, "README.md"), "a project\n")
	writeTranscript(t, filepath.Join(projects, pathspell.ProjectKey(from), "a.jsonl"), from)
	ws := filepath.Join(root, "src", "tools")
	writeTranscript(t, filepath.Join(projects, pathspell.ProjectKey(ws), "w.jsonl"), ws)
	m.ruki = filepath.Join(ws, "station")
	kept := filepath.Join(m.ruki, "workspace", "left", "x", "kept.md")
	writeFile(t, kept, "a version that named "+from+"\n")
	notes := filepath.Join(ws, "notes.md")
	writeFile(t, notes, "see "+from+"\n")

	check := func(what, out string) {
		t.Helper()
		paths := planned(t, out)
		for _, p := range paths {
			if rel, err := filepath.Rel(m.ruki, p); err == nil && !strings.HasPrefix(rel, "..") {
				t.Errorf("%s enters this program's folder: %s", what, p)
			}
		}
		if !slices.ContainsFunc(paths, func(p string) bool { return strings.EqualFold(p, notes) }) {
			t.Errorf("%s no longer plans the workspace's own notes: %v", what, paths)
		}
	}
	out, errs, code := m.cli(t, "migrate", "plan", "--from", from, "--to", to, "--json")
	if code != 0 {
		t.Fatalf("migrate plan: %d %s", code, errs)
	}
	check("migrate plan", out)
	// apply without --yes says the plan by counts: the notes alone, outside.
	out, errs, code = m.cli(t, "migrate", "apply", "--from", from, "--to", to)
	if code != 0 {
		t.Fatalf("migrate apply: %d %s", code, errs)
	}
	if !strings.Contains(out, "Files outside the folder that mention it, to rewrite: 1") {
		t.Errorf("migrate apply plans other than the workspace's own notes outside:\n%s", out)
	}
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	out, errs, code = m.cli(t, "migrate", "sweep", "--from", from, "--to", to, "--json")
	if code != 0 {
		t.Fatalf("migrate sweep: %d %s", code, errs)
	}
	check("migrate sweep", out)
	if _, errs, code := m.cli(t, "migrate", "sweep", "--from", from, "--to", to, "--yes"); code != 0 {
		t.Fatalf("migrate sweep --yes: %d %s", code, errs)
	}
	if got, err := os.ReadFile(kept); err != nil || !strings.Contains(string(got), from) {
		t.Errorf("this program's folder was changed: %q, %v", got, err)
	}
	if got, err := os.ReadFile(notes); err != nil || string(got) != "see "+to+"\n" {
		t.Errorf("the workspace's own notes were not swept: %q, %v", got, err)
	}
}
