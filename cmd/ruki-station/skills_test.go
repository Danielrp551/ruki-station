package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// skill writes the files of a skill of m, all of them an hour old, as one that
// nobody is writing.
func (m machine) skill(t *testing.T, name string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(m.home, ".claude", "skills", name)
	for p, s := range files {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(p)), s)
	}
	m.age(t)
}

// age makes all that the skills folder of m has an hour old.
func (m machine) age(t *testing.T) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	var all []string
	_ = filepath.WalkDir(filepath.Join(m.home, ".claude", "skills"), func(p string, _ fs.DirEntry, _ error) error { all = append(all, p); return nil })
	for _, p := range all {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
}

// ago makes what is remembered of the skills say that each was seen gone so long
// before.
func (m machine) ago(t *testing.T, by time.Duration) {
	t.Helper()
	path := filepath.Join(m.ruki, "config", "skills", "skills.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]any
	if err := json.Unmarshal(data, &all); err != nil {
		t.Fatal(err)
	}
	for _, s := range all["skills"].(map[string]any) {
		if gone, ok := s.(map[string]any)["gone"].(string); ok {
			at, err := time.Parse(time.RFC3339Nano, gone)
			if err != nil {
				t.Fatal(err)
			}
			s.(map[string]any)["gone"] = at.Add(-by).Format(time.RFC3339Nano)
		}
	}
	if data, err = json.Marshal(all); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (m machine) skillFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(m.home, ".claude", "skills", filepath.FromSlash(p)))
	if err != nil {
		return ""
	}
	return string(b)
}

// ok runs the program and wants it to end well, saying want and nothing of not.
func (m machine) ok(t *testing.T, want, not []string, args ...string) string {
	t.Helper()
	out, errs, code := m.cli(t, args...)
	if code != 0 {
		t.Fatalf("%v: %d %s\n%s", args, code, errs, out)
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("%v does not say %q:\n%s", args, w, out)
		}
	}
	for _, n := range not {
		if strings.Contains(out, n) {
			t.Errorf("%v says %q:\n%s", args, n, out)
		}
	}
	return out
}

// The skills through the command line, as Claude runs it at the owner's word:
// looked at first, turned on on each machine, deleted and brought back, changed
// on both and settled.
func TestTheSkillsThroughTheCommandLine(t *testing.T) {
	laptop, pc, _ := joinedPair(t, t.TempDir())
	confRemote := t.TempDir()
	out := laptop.ok(t, nil, nil, "config", "init", "--remote", confRemote)
	fp, group := field(t, out, `Fingerprint: (\S+)`), field(t, out, `Group code:  (\S+)`)
	out = pc.ok(t, nil, nil, "config", "request", "--remote", confRemote)
	laptop.ok(t, nil, nil, "config", "enroll", field(t, out, `Machine:     (\S+)`), "--fingerprint", field(t, out, `Fingerprint: (\S+)`))
	pc.ok(t, nil, nil, "config", "join", "--fingerprint", fp, "--group", group)
	laptop.putDecl(t, "shared/settings.json", "{}\n")

	laptop.skill(t, "x", map[string]string{"SKILL.md": "1", "a/b.md": "b", ".env": "KEY=1", "node_modules/j.js": "j"})
	laptop.skill(t, "y", map[string]string{"SKILL.md": "y"})
	pc.skill(t, "synced", map[string]string{"u/z/SKILL.md": "an account's"})
	laptop.ok(t, []string{"Nothing is changed now", "Would go to every machine: 2 skills, 3 files", "x, y", "x: .env: ", "not on here"}, []string{"node_modules", "synced"}, "config", "skills")
	laptop.ok(t, []string{"Would go to every machine: 2 skills"}, []string{"not on here"}, "config", "skills", "--on", "--preview")
	if _, errs, code := laptop.cli(t, "config", "skills", "--on"); code != 1 || !strings.Contains(errs, "nothing was turned on") {
		t.Errorf("with no approval: %d %s", code, errs)
	}
	approveConfig(t, laptop)
	approveConfig(t, pc)
	laptop.ok(t, []string{"kept alike", "sent x, 2 files", "sent y, 1 file"}, nil, "config", "skills", "--on")
	pc.ok(t, []string{"came from another machine: x", "came from another machine: y"}, nil, "config", "skills", "--on")
	pc.ok(t, nil, []string{"skill"}, "notices") // what came now was asked for
	if pc.skillFile(t, "x/a/b.md") != "b" || pc.skillFile(t, "x/.env") != "" || pc.skillFile(t, "synced/u/z/SKILL.md") == "" {
		t.Error("the pc does not have what it should")
	}
	pc.ok(t, []string{"2 are"}, []string{"Waits", "Stay on"}, "config", "skills")
	pc.age(t)

	// Deleted here: by a word it goes at once.
	if err := os.RemoveAll(filepath.Join(laptop.home, ".claude", "skills", "y")); err != nil {
		t.Fatal(err)
	}
	laptop.ok(t, []string{"waits, y: it is gone from here"}, nil, "config", "sync")
	laptop.ok(t, []string{"be deleted", "y"}, nil, "config", "skills")
	// The minute for which it is to be gone is nobody's to pass by.
	laptop.ok(t, []string{"waits, y: it is gone from here"}, nil, "config", "skills", "--let-go")
	laptop.ago(t, 2*time.Minute)
	laptop.ok(t, []string{"deleted for every machine, as it is gone from here: y"}, nil, "config", "sync")
	log := filepath.Join(t.TempDir(), "sync.log")
	pc.ok(t, []string{"Skills: deleted here, as it was on another machine"}, nil, "config", "sync", "--log", log)
	if got := readLog(t, log); !strings.Contains(got, "  skills\n  deleted here, as it was on another machine") {
		t.Errorf("the log:\n%s", got)
	}
	if pc.skillFile(t, "y/SKILL.md") != "" {
		t.Error("y is there still")
	}
	pc.ok(t, []string{"can be brought back", "y"}, nil, "config", "skills")
	pc.ok(t, []string{"y is brought back"}, nil, "config", "skills", "--restore", "y")
	laptop.ok(t, []string{"came from another machine: y"}, nil, "config", "sync")
	if pc.skillFile(t, "y/SKILL.md") != "y" || laptop.skillFile(t, "y/SKILL.md") != "y" {
		t.Error("y did not come back")
	}
	if _, errs, code := pc.cli(t, "config", "skills", "--restore", "none"); code != 1 || !strings.Contains(errs, "there is no skill none") {
		t.Errorf("one that never was: %d %s", code, errs)
	}

	// Changed on both.
	laptop.skill(t, "x", map[string]string{"SKILL.md": "laptop"})
	pc.skill(t, "x", map[string]string{"SKILL.md": "pc"})
	for range 2 {
		laptop.ok(t, nil, nil, "config", "sync")
		pc.ok(t, nil, nil, "config", "sync")
		laptop.age(t)
		pc.age(t)
	}
	if laptop.skillFile(t, "x/SKILL.md") != "laptop" || pc.skillFile(t, "x/SKILL.md") != "pc" {
		t.Error("one was written over with no word")
	}
	told, other := laptop, pc
	if out, _, _ := told.cli(t, "config", "skills"); !strings.Contains(out, "--keep x --here, or --group") {
		told, other = pc, laptop
	}
	told.ok(t, []string{"Waits: x: it was changed here and on another machine", "--keep x --here, or --group"}, nil, "config", "skills")
	mine := told.skillFile(t, "x/SKILL.md")
	told.ok(t, []string{"What is here of x is the one that stays"}, nil, "config", "skills", "--keep", "x", "--here")
	other.ok(t, nil, nil, "config", "sync")
	if got := other.skillFile(t, "x/SKILL.md"); got != mine {
		t.Errorf("the other has %q, want %q", got, mine)
	}

	var said struct {
		On     bool
		Skills []struct{ Name string }
	}
	if err := json.Unmarshal([]byte(told.ok(t, nil, nil, "config", "skills", "--json")), &said); err != nil || !said.On || len(said.Skills) != 2 || said.Skills[0].Name != "x" {
		t.Errorf("%+v, %v", said, err)
	}
	// The updates: off until a machine says that it brings them, and one only.
	told.ok(t, []string{"No machine brings the skills' updates"}, nil, "config", "skills")
	told.ok(t, []string{"This machine brings the skills' updates"}, nil, "config", "skills", "--updates", "on")
	told.ok(t, []string{"come by themselves from now on"}, nil, "config", "skills", "--trust", "acme/skills")
	if _, errs, code := told.cli(t, "config", "skills", "--trust", "../x"); code != 1 || !strings.Contains(errs, "no GitHub repository") {
		t.Errorf("a repository of dots: %d %s", code, errs)
	}
	told.ok(t, nil, nil, "config", "sync")
	other.ok(t, nil, nil, "config", "sync")
	if _, errs, code := other.cli(t, "config", "skills", "--updates", "on"); code != 1 || !strings.Contains(errs, "another machine brings") {
		t.Errorf("a second: %d %s", code, errs)
	}
	told.ok(t, []string{"come at the owner's word"}, nil, "config", "skills", "--trust", "acme/skills", "--off")
	if b, _ := os.ReadFile(filepath.Join(told.ruki, "config", "root", "skills", "updates.json")); strings.Contains(string(b), "acme/skills") {
		t.Errorf("trusted still: %s", b)
	}
	told.ok(t, []string{"No machine brings"}, nil, "config", "skills", "--updates", "off")
	told.ok(t, []string{"its own from now on"}, nil, "config", "skills", "--off")
	told.ok(t, []string{"not on here"}, nil, "config", "skills")
	if told.skillFile(t, "x/SKILL.md") != mine {
		t.Error("turned off, what was here went")
	}

	// Off, a skill deleted here and another deleted elsewhere: turned on again,
	// the preview says what would be deleted.
	if err := os.RemoveAll(filepath.Join(told.home, ".claude", "skills", "x")); err != nil {
		t.Fatal(err)
	}
	other.skill(t, "z", map[string]string{"SKILL.md": "z"})
	other.ok(t, nil, nil, "config", "sync")
	told.ok(t, nil, nil, "config", "sync")
	told.ok(t, nil, nil, "config", "skills", "--on")
	if err := os.RemoveAll(filepath.Join(other.home, ".claude", "skills", "z")); err != nil {
		t.Fatal(err)
	}
	other.ago(t, 2*time.Minute)
	other.ok(t, nil, nil, "config", "sync")
	other.ago(t, 2*time.Minute)
	other.ok(t, nil, nil, "config", "sync")
	told.ok(t, nil, nil, "config", "skills", "--off")
	told.ok(t, nil, nil, "config", "sync")
	told.ok(t, []string{"Would be DELETED on every machine", ": x.", "Would be DELETED here, as they were on another machine: z."}, nil, "config", "skills", "--on", "--preview")
}

func TestTheSkillsArguments(t *testing.T) {
	m := newMachine(t)
	for _, args := range []string{"--on --off", "--preview", "--off --preview", "--keep x", "--keep x --here --group", "--here", "--keep --here", "--restore", "--let-go --on", "--json --on", "x", "--on=false", "--restore x --json",
		"--updates", "--updates maybe", "--updates on --check", "--trust", "--update", "--update x --update-all", "--check --json", "--off --check", "--trust a/b --here", "--check=false", "--update-all=false"} {
		if _, errs, code := m.cli(t, append([]string{"config", "skills"}, strings.Fields(args)...)...); code != 2 || !strings.Contains(errs, "usage: ruki-station config skills") {
			t.Errorf("%s: %d %s", args, code, errs)
		}
	}
	if _, errs, code := m.cli(t, "config", "skills"); code != 1 || errs == "" {
		t.Errorf("with no group: %d %s", code, errs)
	}
}

func TestAReasonIsOneLine(t *testing.T) {
	if got := reasonSaid("a\n  b\t" + strings.Repeat("ñ", 300)); strings.ContainsAny(got, "\n\t") || len([]rune(got)) != 243 {
		t.Errorf("%d runes: %q", len([]rune(got)), got)
	}
}
