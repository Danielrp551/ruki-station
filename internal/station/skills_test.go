package station

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/skills"
)

// skilled is a machine of a real config group, with its skills folder and a
// clock that goes on five minutes with each cycle.
type skilled struct {
	*testing.T
	Station
	folder string
	by     *time.Duration
}

// skillMachines are a laptop whose two profiles lead to one skills folder, by
// junctions, and a pc with the default profile alone, whose skills are a plain
// folder with Claude Code's own in it; both are on.
func skillMachines(t *testing.T) (laptop, pc skilled) {
	t.Helper()
	l, p := publishedPair(t)
	shared := filepath.Join(l.UserHome, ".claude-shared-skills")
	writeAt(t, filepath.Join(shared, "synced", "u", "SKILL.md"), "an account's")
	for _, profile := range []string{".claude", ".claude-work"} {
		folderLink(t, filepath.Join(l.UserHome, profile, "skills"), shared)
	}
	plain := filepath.Join(p.UserHome, ".claude", "skills")
	writeAt(t, filepath.Join(plain, "synced", "v", "SKILL.md"), "another account's")
	approvedIn(t, p.Config())
	wrap := func(s Station, folder string) skilled {
		by := time.Hour
		m := skilled{t, s, folder, &by}
		m.clock = func() time.Time { return time.Now().Add(by) }
		return m
	}
	laptop, pc = wrap(l, realPath(t, shared)), wrap(p, realPath(t, plain))
	for _, m := range []skilled{laptop, pc} {
		if on, err := m.SkillsOn(); err != nil || on {
			t.Fatalf("on before anybody said so: %v, %v", on, err)
		}
		if err := m.SetSkills(ctx, true); err != nil {
			t.Fatal(err)
		}
		if on, err := m.SkillsOn(); err != nil || !on {
			t.Fatalf("not on: %v, %v", on, err)
		}
	}
	return laptop, pc
}

// cycle runs a scheduled cycle of the config group.
func (m skilled) cycle() Skilled {
	m.Helper()
	*m.by += 5 * time.Minute
	_, did, err := m.ConfigSync(ctx, WorkspaceOptions{Unattended: true}, time.Now())
	if err != nil {
		m.Fatal(err)
	}
	if did.Err != nil {
		m.Fatalf("the skills: %v", did.Err)
	}
	return did
}

func (m skilled) put(files map[string]string) {
	m.Helper()
	for p, s := range files {
		writeAt(m.T, filepath.Join(m.folder, filepath.FromSlash(p)), s)
	}
}

// has is what the skills folder holds, but for an account's own.
func (m skilled) has() map[string]string {
	m.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(m.folder, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() && d.Name() == "synced" {
			return cmpErr(err, fs.SkipDir)
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(m.folder, p)
		if !d.Type().IsRegular() {
			out[filepath.ToSlash(rel)] = "a link"
			return nil
		}
		b, err := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		m.Fatal(err)
	}
	return out
}

func cmpErr(err, otherwise error) error {
	if err != nil {
		return err
	}
	return otherwise
}

func (m skilled) want(when string, want map[string]string) {
	m.Helper()
	if got := m.has(); !maps.Equal(got, want) {
		m.Errorf("%s: %v, want %v", when, got, want)
	}
}

func (m skilled) packs() []string {
	var out []string
	for p := range rootFiles(m.T, m.Station) {
		if strings.HasPrefix(p, skills.Folder+"/") {
			out = append(out, strings.TrimPrefix(p, skills.Folder+"/"))
		}
	}
	slices.Sort(out)
	return out
}

// Over the real group: a skill goes, is changed, crosses a deletion, is
// deleted and brought back, and nothing of an account's goes.
func TestSkillsOverARealGroup(t *testing.T) {
	t.Parallel()
	laptop, pc := skillMachines(t)
	files := map[string]string{"x/SKILL.md": "1", "x/references/secrets.md": "how to keep them", "y/SKILL.md": "y"}
	laptop.put(files)
	laptop.put(map[string]string{"x/node_modules/a.js": "a", "x/.env": "KEY=1"})
	if did := laptop.cycle(); !maps.Equal(did.Out.Sent, map[string]int{"x": 2, "y": 1}) || !did.InDone {
		t.Errorf("%+v", did)
	}
	if got := laptop.packs(); !slices.Equal(got, []string{"x.zip", "y.zip"}) {
		t.Errorf("the root has %v", got)
	}
	if did := pc.cycle(); len(did.In.News) != 2 {
		t.Errorf("%+v", did)
	}
	pc.want("it came", files)

	pc.put(map[string]string{"x/SKILL.md": "2"})
	pc.cycle()
	laptop.cycle()
	if got := laptop.has(); got["x/SKILL.md"] != "2" || got["x/.env"] != "KEY=1" {
		t.Errorf("the laptop has %v", got)
	}

	// Deleted here, changed there, each before it sees the other.
	if err := os.RemoveAll(filepath.Join(laptop.folder, "x")); err != nil {
		t.Fatal(err)
	}
	laptop.cycle()
	pc.put(map[string]string{"x/SKILL.md": "3"})
	pc.cycle()
	laptop.cycle()
	pc.cycle()
	laptop.cycle()
	files["x/SKILL.md"] = "3"
	laptop.want("it stays", files)
	pc.want("it stays", files)

	if err := os.RemoveAll(filepath.Join(pc.folder, "x")); err != nil {
		t.Fatal(err)
	}
	pc.cycle()
	if did := pc.cycle(); !slices.Equal(did.Out.Dropped, []string{"x"}) {
		t.Errorf("%+v", did)
	}
	if did := laptop.cycle(); len(did.In.News) != 1 || did.In.News[0].Kind != skills.Deleted {
		t.Errorf("%+v", did)
	}
	laptop.want("deleted", map[string]string{"y/SKILL.md": "y"})
	if err := laptop.RestoreSkill(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	laptop.cycle()
	pc.cycle()
	laptop.want("back", files)
	pc.want("back", files)
}

// With the real engine's copy of what lost: each keeps its own until a word.
func TestASkillChangedOnBothOverARealGroup(t *testing.T) {
	t.Parallel()
	laptop, pc := skillMachines(t)
	laptop.put(map[string]string{"x/SKILL.md": "1"})
	laptop.cycle()
	pc.cycle()
	laptop.put(map[string]string{"x/SKILL.md": "l"})
	pc.put(map[string]string{"x/SKILL.md": "p"})
	for range 2 {
		laptop.cycle()
		pc.cycle()
	}
	laptop.want("its own", map[string]string{"x/SKILL.md": "l"})
	pc.want("its own", map[string]string{"x/SKILL.md": "p"})
	if got := laptop.packs(); len(got) != 2 {
		t.Fatalf("the root has %v", got)
	}
	var told []skilled
	for _, m := range []skilled{laptop, pc} {
		all, _, err := m.Skills(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.IndexFunc(all, func(s skills.Status) bool { return s.Name == "x" && s.Word == skills.ToKeep && s.Waits != "" }); i >= 0 {
			told = append(told, m)
		}
	}
	if len(told) != 1 {
		t.Fatalf("%d are told", len(told))
	}
	kept, err := told[0].KeepSkill(ctx, "x", false)
	if err != nil {
		t.Fatal(err)
	}
	if des, err := os.ReadDir(kept); err != nil || len(des) != 1 {
		t.Errorf("kept %v, %v", des, err)
	}
	for range 2 {
		laptop.cycle()
		pc.cycle()
	}
	if l, p := laptop.has(), pc.has(); !maps.Equal(l, p) || len(laptop.packs()) != 1 {
		t.Errorf("%v, %v, and the root has %v", l, p, laptop.packs())
	}
}

// What the root loses, or has damaged, is no word of anybody's, on a machine
// whose skills are not on too (47, 38).
func TestZipsLostWhereTheSkillsAreOff(t *testing.T) {
	t.Parallel()
	laptop, pc := skillMachines(t)
	files := map[string]string{"a/SKILL.md": "a", "b/SKILL.md": "b", "c/SKILL.md": "c"}
	laptop.put(files)
	laptop.cycle()
	pc.cycle()
	if err := laptop.SetSkills(ctx, false); err != nil {
		t.Fatal(err)
	}
	root, err := laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) string { return filepath.Join(root, filepath.FromSlash(skills.Folder), name+".zip") }
	if err := os.Remove(at("a")); err != nil {
		t.Fatal(err)
	}
	writeAt(t, at("b"), strings.Repeat("\x00", 100))
	r, did, err := laptop.ConfigSync(ctx, WorkspaceOptions{Unattended: true}, time.Now())
	if err != nil || did.On || len(r.Lost) != 2 {
		t.Errorf("%+v, %+v, %v", r, did, err)
	}
	pc.cycle()
	pc.want("nothing of it", files)
	if err := laptop.SetSkills(ctx, true); err != nil {
		t.Fatal(err)
	}
	laptop.cycle()
	if got := laptop.packs(); !slices.Equal(got, []string{"a.zip", "b.zip", "c.zip"}) {
		t.Errorf("the root has %v", got)
	}
	laptop.put(map[string]string{"b/SKILL.md": "b2"})
	laptop.cycle()
	pc.cycle()
	files["b/SKILL.md"] = "b2"
	pc.want("after", files)
}

// After a cycle that failed there is no second half, and a deletion that went to
// the root, and a skill that did, are still this machine's the next time.
func TestACycleThatFails(t *testing.T) {
	t.Parallel()
	laptop, pc := skillMachines(t)
	laptop.put(map[string]string{"x/SKILL.md": "1", "y/SKILL.md": "y"})
	laptop.cycle()
	pc.cycle()
	if err := os.RemoveAll(filepath.Join(laptop.folder, "x")); err != nil {
		t.Fatal(err)
	}
	laptop.cycle()
	laptop.put(map[string]string{"y/SKILL.md": "y2"})
	st, err := laptop.Config().Status()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(st.Remote, st.Remote+"-offline"); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		*laptop.by += 5 * time.Minute
		_, did, err := laptop.ConfigSync(ctx, WorkspaceOptions{Unattended: true}, time.Now())
		if err == nil || did.InDone || did.Err != nil || (len(did.Out.Dropped) == 1) != (i == 0) || (did.Out.Sent["y"] == 1) != (i == 0) {
			t.Errorf("%+v, %v", did, err)
		}
	}
	if err := os.Rename(st.Remote+"-offline", st.Remote); err != nil {
		t.Fatal(err)
	}
	laptop.cycle()
	pc.cycle()
	pc.want("after", map[string]string{"y/SKILL.md": "y2"})
}

func TestWhereTheSkillsAre(t *testing.T) {
	t.Parallel()
	laptop, pc := skillMachines(t)
	if place, err := pc.SkillsPlace(); err != nil || place.Folder != pc.folder || len(place.Apart) != 0 {
		t.Errorf("the default one's: %+v, %v", place, err)
	}
	if place, err := laptop.SkillsPlace(); err != nil || place.Folder != laptop.folder || len(place.Apart) != 0 {
		t.Errorf("that of all: %+v, %v", place, err)
	}
	// A profile with none, and one with a folder of its own that has only an
	// account's, do not read it.
	work := filepath.Join(laptop.UserHome, ".claude-work", "skills")
	if err := os.Remove(work); err != nil {
		t.Fatal(err)
	}
	laptop.put(map[string]string{"x/SKILL.md": "1"})
	for _, files := range []string{"", "synced/a/SKILL.md"} {
		if files != "" {
			writeAt(t, filepath.Join(work, filepath.FromSlash(files)), "a")
		}
		if place, err := laptop.SkillsPlace(); err != nil || place.Folder != laptop.folder || !slices.Equal(place.Apart, []string{"work"}) {
			t.Errorf("with %q of its own: %+v, %v", files, place, err)
		}
	}
	// One with skills of its own stops everything, and says so.
	writeAt(t, filepath.Join(work, "mine", "SKILL.md"), "m")
	if _, err := laptop.SkillsPlace(); !errors.Is(err, ErrTwoFolders) {
		t.Errorf("two folders: %v", err)
	}
	_, did, err := laptop.ConfigSync(ctx, WorkspaceOptions{Unattended: true}, time.Now())
	if err != nil || !errors.Is(did.Err, ErrTwoFolders) || len(laptop.packs()) != 0 {
		t.Errorf("%+v, %v, the root has %v", did, err, laptop.packs())
	}
	if w := laptop.told(); !w.TwoFolders {
		t.Errorf("not told: %+v", w)
	}
}

// told is what a notice would say of the skills now, and makes it said.
func (m skilled) told() notices.Skills {
	m.Helper()
	add, remember, err := m.skillsWait()
	if err != nil {
		m.Fatal(err)
	}
	var w notices.Waiting
	if add != nil {
		add(&w)
	}
	if remember != nil {
		if err := remember(); err != nil {
			m.Fatal(err)
		}
	}
	return w.Skills
}

func TestWhatIsToldOfTheSkills(t *testing.T) {
	t.Parallel()
	laptop, pc := skillMachines(t)
	laptop.put(map[string]string{"a/SKILL.md": "1", "b/SKILL.md": "1", "h/SKILL.md": "1", "h/.claude-plugin/plugin.json": "{}", "h/hooks/hooks.json": "{}"})
	laptop.cycle()
	if w := laptop.told(); len(w.Came)+len(w.Runs) != 0 {
		t.Errorf("its own: %+v", w)
	}
	pc.cycle()
	if w := pc.told(); !slices.Equal(w.Came, []string{"a", "b"}) || !slices.Equal(w.Runs, []string{"h"}) {
		t.Errorf("%+v", w)
	}
	if w := pc.told(); len(w.Came)+len(w.Runs)+len(w.Deleted) != 0 {
		t.Errorf("said again: %+v", w)
	}
	laptop.put(map[string]string{"b/SKILL.md": "2"})
	if err := os.RemoveAll(filepath.Join(laptop.folder, "a")); err != nil {
		t.Fatal(err)
	}
	laptop.cycle()
	laptop.cycle()
	pc.cycle()
	if w := pc.told(); !slices.Equal(w.Deleted, []string{"a"}) || len(w.Came) != 0 {
		t.Errorf("%+v", w)
	}
	if err := pc.HoldConfig(ctx, "holdReceived", true); err != nil {
		t.Fatal(err)
	}
	laptop.put(map[string]string{"b/SKILL.md": "3"})
	laptop.cycle()
	pc.cycle()
	for range 2 { // what waits for a word is said until it is given
		if w := pc.told(); !slices.Equal(w.ToLetIn, []string{"b"}) {
			t.Errorf("%+v", w)
		}
	}
	if err := pc.SetSkills(ctx, false); err != nil {
		t.Fatal(err)
	}
	if w := pc.told(); len(w.ToLetIn) != 0 {
		t.Errorf("off: %+v", w)
	}
}

// While another command is at the skills the scheduled cycle runs without
// them, and says so.
func TestTheScheduledCycleDoesNotWaitForTheSkills(t *testing.T) {
	t.Parallel()
	laptop, _ := skillMachines(t)
	release, err := laptop.lockSkills(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	laptop.put(map[string]string{"x/SKILL.md": "1"})
	_, did, err := laptop.ConfigSync(ctx, WorkspaceOptions{Unattended: true}, time.Now())
	if err != nil || !did.On || !errors.Is(did.Err, lockfile.ErrHeld) || len(laptop.packs()) != 0 {
		t.Errorf("%+v, %v", did, err)
	}
}

// Past its task's end no skill is begun.
func TestTheSkillsHaveTheirTime(t *testing.T) {
	t.Parallel()
	laptop, _ := skillMachines(t)
	laptop.put(map[string]string{"x/SKILL.md": "1"})
	_, did, err := laptop.ConfigSync(ctx, WorkspaceOptions{Unattended: true}, time.Now().Add(-taskTime))
	if err != nil || !did.Out.Late || did.InDone || len(did.Out.Sent) != 0 {
		t.Errorf("%+v, %v", did, err)
	}
	if _, did, err := laptop.ConfigSync(ctx, WorkspaceOptions{}, time.Now().Add(-taskTime)); err != nil || did.Out.Late || len(did.Out.Sent) != 1 {
		t.Errorf("a person's: %+v, %v", did, err)
	}
}

// A skill behind a junction, with the real git.
func TestAClonedSkillBehindAJunction(t *testing.T) {
	t.Parallel()
	laptop, pc := skillMachines(t)
	store := filepath.Join(t.TempDir(), "v")
	for p, s := range map[string]string{"SKILL.md": "1", ".gitignore": "out/\n", "out/mine.mp4": "m"} {
		writeAt(t, filepath.Join(store, filepath.FromSlash(p)), s)
	}
	if _, code, err := runGit(ctx, store, nil, "init", "-q"); err != nil || code != 0 {
		t.Skipf("git: %d, %v", code, err)
	}
	if err := link.Dir(filepath.Join(laptop.folder, "v"), store); err != nil {
		t.Skip(err)
	}
	laptop.cycle()
	pc.cycle()
	pc.want("it came", map[string]string{"v/SKILL.md": "1", "v/.gitignore": "out/\n"})
	pc.put(map[string]string{"v/SKILL.md": "2", "v/out/theirs.mp4": "t"})
	pc.cycle()
	laptop.cycle()
	if b, err := os.ReadFile(filepath.Join(store, "SKILL.md")); err != nil || string(b) != "2" {
		t.Errorf("behind the junction: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(store, "out", "theirs.mp4")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a render went: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(pc.folder, "v")); err != nil {
		t.Fatal(err)
	}
	pc.cycle()
	pc.cycle()
	laptop.cycle()
	laptop.want("the junction went", map[string]string{})
	if _, err := os.Stat(filepath.Join(store, "SKILL.md")); err != nil {
		t.Errorf("what it led to: %v", err)
	}
}
