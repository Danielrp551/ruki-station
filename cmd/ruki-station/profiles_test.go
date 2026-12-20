package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/launch"
	"github.com/Danielrp551/ruki-station/internal/launchers"
	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/profiles"
)

// adoptedMachine is a machine in a config group of its own, its two
// profiles, the default and work, adopted: work links its projects and
// sessions to the default's. The launchers' folder and the launcher program
// are the test's.
func adoptedMachine(t *testing.T) (m machine, dir, source string) {
	t.Helper()
	m = newMachine(t)
	put := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(m.home, ".claude-work", "settings.json"), "{}")
	for _, name := range []string{"projects", "sessions"} {
		store := filepath.Join(m.home, ".claude", name)
		if err := os.MkdirAll(store, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := link.Dir(filepath.Join(m.home, ".claude-work", name), store); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(m.home, ".claude", "file-history", "one"), "12345")
	put(filepath.Join(m.home, ".claude-work", "file-history", "two"), "12")
	put(filepath.Join(m.home, ".local", "bin", "claude.exe"), "MZ the real one")
	base := t.TempDir()
	dir = filepath.Join(base, "launchers")
	source = filepath.Join(base, "station", "ruki-launch.exe")
	put(source, launchBuild(t))
	oldDir, oldSource, oldSearches, oldScripts := launcherDir, launchSource, launcherSearches, configLaunchers
	t.Cleanup(func() {
		launcherDir, launchSource, launcherSearches, configLaunchers = oldDir, oldSource, oldSearches, oldScripts
	})
	launcherDir = func() (string, error) { return dir, nil }
	launchSource = func() (string, error) { return source, nil }
	launcherSearches = func() []launchers.Search { return nil }
	// Never this machine's own scripts (found by the independent review of
	// step 14d's third commit: C:\Scripts was read).
	configLaunchers = func() []string { return nil }
	if _, errs, code := m.cli(t, "config", "init", "--remote", t.TempDir()); code != 0 {
		t.Fatal(errs)
	}
	if _, errs, code := m.cli(t, "config", "adopt"); code != 0 {
		t.Fatal(errs)
	}
	return m, dir, source
}

// config profiles --preview says how each declared profile stands, for a
// person and as JSON, and changes nothing.
func TestConfigProfilesThroughTheCommandLine(t *testing.T) {
	bare := newMachine(t)
	for _, args := range [][]string{{}, {"--json"}, {"--preview", "x"}} {
		if _, errs, code := bare.cli(t, append([]string{"config", "profiles"}, args...)...); code != 2 || !strings.Contains(errs, "usage: ruki-station config profiles") {
			t.Errorf("profiles %v: %d %s", args, code, errs)
		}
	}
	if _, errs, code := bare.cli(t, "config", "profiles", "--preview"); code != 1 || !strings.Contains(errs, "config group") {
		t.Errorf("outside a config group: %d %s", code, errs)
	}
	m, _, _ := adoptedMachine(t)
	before := snapshot(t, m.home)
	out, errs, code := m.cli(t, "config", "profiles", "--preview")
	if code != 0 {
		t.Fatalf("preview: %d %s", code, errs)
	}
	for _, want := range []string{"against what is in " + m.home + "; nothing is changed.",
		"\ndefault (.claude)\n", "\nwork (.claude-work)\n",
		"  sessions         the store (declared not shared; M4-1: as it should be)",
		"  projects         linked to the store (declared shared; M4-1: as it should be)",
		"  file-history     the store (declared not shared; M4-1: as it should be)",
		"  file-history     a folder of its own, 1 file, 2 bytes: config profiles --join makes it a link, and keeps it apart (declared not shared; M4-1: config profiles --join)",
		"  tasks            missing (declared not shared; M4-1: config profiles --join)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the preview lacks %q:\n%s", want, out)
		}
	}
	// macOS says no processes: then it is said not known (found by the
	// independent review of step 14d's third commit).
	if !strings.Contains(out, "Claude Code programs running now (claude.exe") && !strings.Contains(out, "Whether Claude Code runs now is not known here") {
		t.Errorf("the preview says nothing of Claude Code running:\n%s", out)
	}
	out, _, code = m.cli(t, "config", "profiles", "--preview", "--json")
	var l profiles.Layout
	if err := json.Unmarshal([]byte(out), &l); code != 0 || err != nil || len(l.Profiles) != 2 || l.Profiles[1].ID != "work" || len(l.Profiles[1].Shared) != 7 {
		t.Errorf("--json: %d %v %+v", code, err, l)
	}
	if after := snapshot(t, m.home); after != before {
		t.Error("the preview changed the home")
	}
}

// config inspect says the launchers in Ruki's folder with the profiles they
// start, and what is not as config launchers --apply makes it (design 33,
// L11; found by the design's review: it read C:\Scripts alone).
func TestConfigInspectReadsTheLaunchersFolder(t *testing.T) {
	m, dir, source := adoptedMachine(t)
	if _, errs, code := m.cli(t, "config", "launchers", "--apply"); code != 0 {
		t.Fatal(errs)
	}
	out, _, code := m.cli(t, "config", "inspect")
	def, work := profileBlock(out, ".claude (the default)"), profileBlock(out, ".claude-work")
	if code != 0 || def != "    started by "+filepath.Join(dir, "claude.exe")+"\n" || work != "    started by "+filepath.Join(dir, "claude-work.exe")+"\n" {
		t.Fatalf("inspect: %d\ndefault:\n%s\nwork:\n%s\n%s", code, def, work, out)
	}
	// Another release installed; a launcher for a profile that is gone; a
	// .launch that does not read; a .launch alone.
	b, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, append(b, 0), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"orphan.exe", "half.exe"} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gone := filepath.Join(m.home, ".claude-gone")
	data, err := launch.Encode(launch.File{Format: 1, Tool: "claude", Program: filepath.Join(m.home, ".local", "bin", "claude.exe"), ConfigDir: gone})
	if err != nil {
		t.Fatal(err)
	}
	// A .launch naming folder in place of the one data names.
	naming := func(folder string) string {
		return strings.Replace(string(data), strings.ReplaceAll(gone, `\`, `\\`), strings.ReplaceAll(folder, `\`, `\\`), 1)
	}
	for name, text := range map[string]string{
		"orphan.launch": string(data), "broken.launch": "{",
		"lone.launch":    naming(filepath.Join(m.home, ".claude-work")),
		"foreign.launch": naming(filepath.Join(m.home, ".claude-work")), "foreign.exe": "MZ a program of mine",
		"named.launch": naming(filepath.Join(m.home, ".claude")), "named.exe": string(b),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, _, _ = m.cli(t, "config", "inspect")
	def, work = profileBlock(out, ".claude (the default)"), profileBlock(out, ".claude-work")
	for _, want := range []string{
		"the launcher orphan in " + dir + " starts " + gone + ", which is not here",
		"the launcher broken in " + dir + " starts nothing: its .launch does not read",
		"the launcher half in " + dir + " starts nothing: it has no .launch",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("inspect lacks %q:\n%s", want, out)
		}
	}
	for block, wants := range map[string][]string{def: {
		"    started by " + filepath.Join(dir, "claude.exe") + "\n",
		filepath.Join(dir, "claude.exe") + " is not the installed launcher program, " + source + ": config launchers --apply puts that in its place",
		"    started by " + filepath.Join(dir, "named.exe") + "\n",
		filepath.Join(dir, "named.launch") + " names the default folder: Claude Code then keeps its state in " + filepath.Join(m.home, ".claude", ".claude.json"),
	}, work: {
		"    started by " + filepath.Join(dir, "lone.launch") + "\n",
		filepath.Join(dir, "lone.launch") + " has no program beside it: config launchers --apply makes it",
		filepath.Join(dir, "foreign.exe") + " is beside " + filepath.Join(dir, "foreign.launch") + ", and is no launcher of Ruki's: config launchers --apply refuses while it is there",
	}} {
		for _, want := range wants {
			if !strings.Contains(block, want) {
				t.Errorf("a profile's block lacks %q:\n%s", want, block)
			}
		}
	}
	out, _, code = m.cli(t, "config", "inspect", "--json")
	if code != 0 || !strings.Contains(out, strings.ReplaceAll(filepath.Join(dir, "claude-work.exe"), `\`, `\\`)) {
		t.Errorf("inspect --json: %d\n%s", code, out)
	}
	// No installed launcher program: the launchers are said, not judged.
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	out, _, _ = m.cli(t, "config", "inspect")
	if !strings.Contains(out, source+" is no installed launcher program: the launchers in "+dir+" are not compared with one") ||
		strings.Contains(out, "is not the installed launcher program") {
		t.Errorf("no installed program:\n%s", out)
	}
}

// profileBlock is what config inspect says under the profile named name.
func profileBlock(out, name string) string {
	var b strings.Builder
	in := false
	for _, line := range strings.SplitAfter(out, "\n") {
		switch {
		case strings.HasPrefix(line, "  "+name+": "):
			in = true
		case in && strings.HasPrefix(line, "    "):
			b.WriteString(line)
		case in:
			return b.String()
		}
	}
	return b.String()
}

// noProfile says a launcher's folder that no profile is in.
func TestNoProfile(t *testing.T) {
	home := t.TempDir()
	if got := noProfile(home, ""); got != "the default profile, "+filepath.Join(home, ".claude")+", which is not here" {
		t.Errorf("got %q", got)
	}
	if got := noProfile(home, home); got != home+", a folder Claude Code has not used yet (it holds no settings.json or .claude.json)" {
		t.Errorf("got %q", got)
	}
}

// Every line config profiles --preview says, from a layout made by hand.
func TestSayLayout(t *testing.T) {
	l := profiles.Layout{Home: "H", Running: -1,
		Stores: []profiles.Store{{Name: "projects", Folder: "S"}, {Name: "skills"}},
		Profiles: []profiles.State{
			{ID: "a", Folder: ".claude-a", Path: "H/.claude-a", Exists: true, Problem: "a problem",
				Shared: []profiles.Shared{
					{Name: "projects", Declared: true, Kind: profiles.Linked, Via: "V"},
					{Name: "sessions", Kind: profiles.Elsewhere, Real: "E"},
					{Name: "tasks", Kind: profiles.Unreadable, Err: "refused"},
					{Name: "skills", Kind: profiles.Own, Files: 2, Bytes: 3 << 20},
				},
				Links: []profiles.Link{{Name: "l1", Kind: profiles.AsDeclared, Have: "W"}, {Name: "l2", Kind: profiles.Other, Have: "X", Want: "Y"},
					{Name: "l3", Kind: profiles.InConflict}, {Name: "l4", Kind: profiles.Missing, Want: "Z"}, {Name: "l5", Kind: profiles.Unreadable, Err: "no", Want: "Q"}},
				Broken: []string{"B"}},
			{ID: "b", Folder: ".claude-b", Path: "H/.claude-b"},
		},
		Nested: []profiles.Nested{{Path: "P1", Target: "T1"}, {Path: "P2", Target: "T2", Gone: true}},
	}
	var b strings.Builder
	sayLayout(&b, l)
	out := b.String()
	for _, want := range []string{
		"  projects         S\n", "  skills           none: no profile has it\n",
		"\na (.claude-a)\n  its declaration: a problem\n",
		"  projects         linked to the store through V, another link: replacing that one would break this one (declared shared; M4-1: as it should be)\n",
		"  sessions         linked elsewhere, E (declared not shared; M4-1: config profiles --join)\n",
		"  tasks            does not read: refused (declared not shared; M4-1: config profiles --join)\n",
		"  skills           a folder of its own, 2 files, 3.0 MB: config profiles --join makes it a link",
		"  link l1          as declared, W\n", "  link l2          leads elsewhere: X, declared Y\n",
		"  link l3          in conflict in the declaration: config resolve settles it\n",
		"  link l4          missing, declared Z\n", "  link l5          does not read: no, declared Q\n",
		"  a link to a folder that is gone: B\n",
		"\nb (.claude-b)\n  its folder H/.claude-b is not there\n",
		"  P1 -> T1\n", "  P2 -> T2 (a folder that is gone)\n",
		"Whether Claude Code runs now is not known here.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	l.Running = 2
	b.Reset()
	sayLayout(&b, l)
	if !strings.Contains(b.String(), "one run through Node is not seen): 2.\n") {
		t.Errorf("running:\n%s", b.String())
	}
}

// config profiles --create through the command line: its usage, a preview
// that changes nothing, then the profile made, which config profiles and
// config launchers find by its declaration (design 35, E17).
func TestConfigProfilesCreate(t *testing.T) {
	m, _, _ := adoptedMachine(t)
	for _, args := range [][]string{{"--like", "work"}, {"--create", "test", "--json"}, {"--create", "test", "x"}} {
		if _, errs, code := m.cli(t, append([]string{"config", "profiles"}, args...)...); code != 2 || !strings.Contains(errs, "--create <id> [--like <id>]") {
			t.Errorf("profiles %v: %d %s", args, code, errs)
		}
	}
	approveConfig(t, m)
	before := snapshot(t, m.home)
	out, errs, code := m.cli(t, "config", "profiles", "--create", "test", "--like", "work", "--preview")
	if code != 0 {
		t.Fatalf("--create --preview: %d %s", code, errs)
	}
	folder := filepath.Join(m.home, ".claude-test")
	// The store is said by its real path, as aiconfig.Stores finds it: with
	// the temporary folder named by its 8.3 short name, as on the CI's
	// Windows runners, that is the long spelling of the home's path.
	store, err := claudestate.RealPath(filepath.Join(m.home, ".claude", "projects"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Would make (nothing is changed now) " + folder + ", the profile test",
		"    projects -> " + filepath.Clean(store),
		"the profile work's settings layer", "profiles/test/profile.json", "It would take back this machine's approval",
		"To make it:\n  ruki-station config profiles --create test --like work\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("the preview lacks %q:\n%s", want, out)
		}
	}
	if after := snapshot(t, m.home); after != before {
		t.Error("--create --preview changed the home")
	}
	out, errs, code = m.cli(t, "config", "profiles", "--create", "test", "--like", "work")
	if code != 0 {
		t.Fatalf("--create: %d %s", code, errs)
	}
	for _, want := range []string{"Made " + folder + ", the profile test", "Next, in this order:\n",
		"This machine's approval of the config group was taken back",
		"  ruki-station config preview\n  ruki-station config sync --approve <code>\n  ruki-station config launchers --preview, then --apply: its launcher, claude-test\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("--create lacks %q:\n%s", want, out)
		}
	}
	out, errs, code = m.cli(t, "config", "profiles", "--preview")
	_, test, found := strings.Cut(out, "\ntest (.claude-test)\n")
	if code != 0 || !found || !strings.Contains(test, "  projects         linked to the store (declared shared; M4-1: as it should be)") {
		t.Errorf("config profiles after --create: %d %s\n%s", code, errs, out)
	}
	out, errs, code = m.cli(t, "config", "launchers", "--preview")
	if code != 0 || !strings.Contains(out, "claude-test      test       program new     .launch new     CLAUDE_CONFIG_DIR="+folder) {
		t.Errorf("config launchers after --create: %d %s\n%s", code, errs, out)
	}
	// Before its first start it is what a stopped create leaves: run again
	// it finds it all made (work's layer here is empty, as the plain one).
	if out, errs, code := m.cli(t, "config", "profiles", "--create", "test"); code != 0 || !strings.Contains(out, "taken as made") {
		t.Errorf("--create again: %d %s\n%s", code, errs, out)
	}
}

// A failure after the approval was taken back says so, with the commands
// that give a new one (found by the independent review of step 14e's first
// commit); a create that wrote says them among its next steps.
func TestApprovalTakenSaid(t *testing.T) {
	var failed, done strings.Builder
	approvalTakenSaid(&failed, true)
	approvalTakenSaid(&done, false)
	for _, out := range []string{failed.String(), done.String()} {
		if !strings.Contains(out, "approval of the config group was taken back") ||
			!strings.HasSuffix(out, "  ruki-station config preview\n  ruki-station config sync --approve <code>\n") {
			t.Errorf("said:\n%s", out)
		}
	}
	if !strings.Contains(failed.String(), "before that") {
		t.Errorf("the failure's words:\n%s", failed.String())
	}
}
