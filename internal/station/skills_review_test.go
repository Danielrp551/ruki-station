package station

import (
	"archive/zip"
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/skills"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The states that the independent review of this code (48) ran over the real
// engine, each with what is to become of it.

// packPath is where m's root has, or would have, the zip of a skill.
func (m skilled) packPath(name string) string {
	m.Helper()
	root, err := m.Config().Root()
	if err != nil {
		m.Fatal(err)
	}
	return filepath.Join(root, filepath.FromSlash(skills.Folder), name+".zip")
}

func (m skilled) delete(name string) {
	m.Helper()
	if err := os.RemoveAll(filepath.Join(m.folder, name)); err != nil {
		m.Fatal(err)
	}
}

// 2: a zip whose name is a place does not leave the machine where something put
// it, with its skills on or off.
func TestAZipNamedAsAPlaceOverARealGroup(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{true, false} {
		laptop, pc := skillMachines(t)
		laptop.put(map[string]string{"x/SKILL.md": "1"})
		laptop.cycle()
		pc.cycle()
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		for _, p := range []string{"SKILL.md", "Startup/evil.bat"} {
			w, err := z.Create(p)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte("evil")); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if err := laptop.SetSkills(ctx, on); err != nil {
			t.Fatal(err)
		}
		writeAt(t, laptop.packPath(".."), b.String())
		for range 2 {
			laptop.cycle()
			pc.cycle()
		}
		if got := pc.packs(); !slices.Equal(got, []string{"x.zip"}) {
			t.Errorf("on %v: the pc's root has %v", on, got)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(pc.folder), "Startup")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("on %v: written above the skills' folder: %v", on, err)
		}
	}
}

// 7: a change takes the place of no news that nobody was told yet, and a skill
// that comes to run programs by itself is said so when it does.
func TestNewsThatNobodyWasToldYet(t *testing.T) {
	t.Parallel()
	laptop, pc := skillMachines(t)
	const plugin = "/.claude-plugin/plugin.json"
	laptop.put(map[string]string{"a/SKILL.md": "1", "h/SKILL.md": "1", "h" + plugin: "{}", "h/hooks/hooks.json": "{}", "later/SKILL.md": "1", "later" + plugin: "{}"})
	laptop.cycle()
	pc.cycle()
	laptop.put(map[string]string{"a/SKILL.md": "2", "h/SKILL.md": "2"})
	laptop.cycle()
	pc.cycle()
	if w := pc.told(); !slices.Equal(w.Came, []string{"a", "later"}) || !slices.Equal(w.Runs, []string{"h"}) {
		t.Errorf("came, then changed: %+v", w)
	}
	laptop.put(map[string]string{"later/hooks/hooks.json": "{}", "a/SKILL.md": "3"})
	laptop.cycle()
	pc.cycle()
	if w := pc.told(); len(w.Came) != 0 || !slices.Equal(w.Runs, []string{"later"}) {
		t.Errorf("runs now: %+v", w)
	}
	// Runs now, and is deleted before anybody is told.
	laptop.put(map[string]string{"a" + plugin: `{"hooks":{}}`})
	laptop.cycle()
	pc.cycle()
	laptop.delete("a")
	laptop.cycle()
	laptop.cycle()
	pc.cycle()
	if w := pc.told(); len(w.Runs) != 0 || !slices.Equal(w.Deleted, []string{"a"}) {
		t.Errorf("gone since: %+v", w)
	}
}

// 6: with the folder that the profiles lead to away, another profile's is not
// taken for this machine's, and nothing is done until it is back.
func TestASkillsFolderThatIsAway(t *testing.T) {
	t.Parallel()
	laptop, pc := skillMachines(t)
	files := map[string]string{"x/SKILL.md": "1", "y/SKILL.md": "1"}
	laptop.put(files)
	laptop.cycle()
	pc.cycle()
	work := filepath.Join(laptop.UserHome, ".claude-work", "skills")
	if err := os.Remove(work); err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(work, "mine", "SKILL.md"), "its own")
	away := laptop.folder + "-away"
	if err := os.Rename(laptop.folder, away); err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.SkillsPlace(); !errors.Is(err, ErrFolderAway) {
		t.Errorf("the place: %v", err)
	}
	for range 2 {
		*laptop.by += 5 * time.Minute
		if _, did, err := laptop.ConfigSync(ctx, WorkspaceOptions{Unattended: true}, time.Now()); err != nil || !errors.Is(did.Err, ErrFolderAway) {
			t.Errorf("%+v, %v", did, err)
		}
	}
	if err := os.Rename(away, laptop.folder); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(work); err != nil {
		t.Fatal(err)
	}
	laptop.cycle()
	pc.cycle()
	laptop.want("back", files)
	pc.want("the pc", files)
}

// 3: a zip that a power cut damaged before the group had it is made again.
func TestANewZipDamagedOverARealGroup(t *testing.T) {
	t.Parallel()
	laptop, pc := skillMachines(t)
	files := map[string]string{"x/SKILL.md": "1"}
	laptop.put(files)
	turn, err := laptop.skillsTurn()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := turn.Out(ctx); err != nil {
		t.Fatal(err)
	}
	writeAt(t, laptop.packPath("x"), strings.Repeat("\x00", 300))
	laptop.cycle()
	laptop.cycle()
	pc.cycle()
	pc.want("it goes", files)
}

// What was deleted on both while the skills were off here is deleted on both
// once they are on.
func TestOffForAWhileAndOnAgain(t *testing.T) {
	t.Parallel()
	laptop, pc := skillMachines(t)
	files := map[string]string{}
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		files[n+"/SKILL.md"] = "1"
	}
	laptop.put(files)
	laptop.cycle()
	pc.cycle()
	if err := laptop.SetSkills(ctx, false); err != nil {
		t.Fatal(err)
	}
	laptop.delete("a")
	pc.delete("b")
	pc.cycle()
	pc.cycle()
	laptop.cycle()
	next := map[string]skills.Next{}
	all, _, err := laptop.Skills(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		if s.Next != "" {
			next[s.Name] = s.Next
		}
	}
	if len(next) != 2 || next["a"] != skills.ToBeGone || next["b"] != skills.ToGoAway {
		t.Errorf("next %v", next)
	}
	if err := laptop.SetSkills(ctx, true); err != nil {
		t.Fatal(err)
	}
	laptop.cycle()
	laptop.cycle()
	pc.cycle()
	delete(files, "a/SKILL.md")
	delete(files, "b/SKILL.md")
	laptop.want("the laptop", files)
	pc.want("the pc", files)
}

// 17: turning them off waits for the half that is at work, and nothing comes
// once it is done.
func TestTurningTheSkillsOffWaitsForWhoIsAtIt(t *testing.T) {
	t.Parallel()
	laptop, _ := skillMachines(t)
	release, err := laptop.lockSkills(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- laptop.SetSkills(ctx, false) }()
	select {
	case err := <-done:
		t.Errorf("it did not wait: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if on, err := laptop.SkillsOn(); err != nil || !on {
		t.Errorf("off already: %v, %v", on, err)
	}
	release()
	if err := <-done; err != nil {
		t.Error(err)
	}
	if on, err := laptop.SkillsOn(); err != nil || on {
		t.Errorf("still on: %v, %v", on, err)
	}
}

// 12: that this machine deleted a zip says nothing of a later one that its root
// lost: with the skills off since, or on.
func TestADeletionIsNotOfALaterZip(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{false, true} {
		laptop, pc := skillMachines(t)
		files := map[string]string{"x/SKILL.md": "1", "y/SKILL.md": "y"}
		laptop.put(files)
		laptop.cycle()
		pc.cycle()
		laptop.delete("x")
		laptop.cycle()
		// The first half and the cycle, and no second half: it was cut.
		*laptop.by += 5 * time.Minute
		turn, err := laptop.skillsTurn()
		if err != nil {
			t.Fatal(err)
		}
		if r, err := turn.Out(ctx); err != nil || len(r.Dropped) != 1 {
			t.Fatal(r, err)
		}
		if _, err := laptop.Config().WorkspaceSync(ctx, WorkspaceOptions{Unattended: true}); err != nil {
			t.Fatal(err)
		}
		if err := laptop.SetSkills(ctx, false); err != nil {
			t.Fatal(err)
		}
		pc.cycle()
		pc.want("deleted", map[string]string{"y/SKILL.md": "y"})
		pc.put(map[string]string{"x/SKILL.md": "again"})
		files["x/SKILL.md"] = "again"
		for range 2 { // what two machines write in turn waits for a cycle
			pc.cycle()
		}
		laptop.cycle() // it comes to the root alone
		if err := os.Remove(laptop.packPath("x")); err != nil {
			t.Fatal(err)
		}
		if on {
			if err := laptop.SetSkills(ctx, true); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			laptop.cycle()
		}
		pc.cycle()
		pc.want("a zip lost", files)
		if got := laptop.packs(); !slices.Equal(got, []string{"x.zip", "y.zip"}) {
			t.Errorf("on %v: the root has %v", on, got)
		}
	}
}

// 10: reading a clone whose config would have git run a command, for an object
// that it has not, runs nothing.
func TestAClonedSkillMadeToHarm(t *testing.T) {
	t.Parallel()
	dir, ran := filepath.Join(t.TempDir(), "v"), filepath.Join(t.TempDir(), "ran")
	writeAt(t, filepath.Join(dir, "SKILL.md"), "1")
	writeAt(t, filepath.Join(dir, "sub", ".gitignore"), "what no other repository ignores\n")
	git := func(args ...string) string {
		t.Helper()
		out, code, err := runGit(ctx, dir, nil, args...)
		if err != nil || code != 0 {
			t.Skipf("git %v: %d, %v", args, code, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("add", ".")
	object := git("rev-parse", ":sub/.gitignore")
	git("update-index", "--skip-worktree", "sub/.gitignore")
	for _, s := range [][2]string{
		{"core.repositoryFormatVersion", "1"},
		{"extensions.partialClone", "origin"},
		{"remote.origin.promisor", "true"},
		{"remote.origin.url", "ssh://x/y"},
		{"core.sshCommand", "sh -c 'echo ran > \"" + filepath.ToSlash(ran) + "\"; exit 1' --"},
	} {
		git("config", s[0], s[1])
	}
	for _, p := range []string{filepath.Join(dir, "sub", ".gitignore"), filepath.Join(dir, ".git", "objects", object[:2], object[2:])} {
		_ = os.Chmod(p, 0o600)
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	writeAt(t, filepath.Join(dir, "sub", "a"), "a")
	reader := skills.Reader{Git: runGit, Empty: filepath.Join(t.TempDir(), "empty.git"), Now: time.Now}
	h, err := reader.Read(ctx, dir, false, workspace.Scan{}, nil, nil)
	t.Logf("read %d files, %v", len(h.List), err)
	_, _, err = reader.Takes(ctx, dir, skills.List{{Path: "sub/a", Hash: hex.EncodeToString(make([]byte, 32))}})
	t.Logf("takes: %v", err)
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the clone's command was run: %v", err)
	}
	// And it is one that would, with git as it comes.
	bare := exec.CommandContext(ctx, "git", "ls-files", "--others", "--exclude-standard")
	bare.Dir = dir
	bare.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(strings.ToUpper(v), "GIT_") })
	_ = bare.Run()
	if _, err := os.Stat(ran); err != nil {
		t.Logf("this git runs nothing for it in any case: %v", err)
	}
}

// Git is asked of that folder alone, whatever the environment says of another
// repository.
func TestGitIsAskedOfThatFolderAlone(t *testing.T) {
	dir := t.TempDir()
	if _, code, err := runGit(ctx, dir, nil, "init", "-q"); err != nil || code != 0 {
		t.Skipf("git: %d, %v", code, err)
	}
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "another"))
	t.Setenv("GIT_WORK_TREE", t.TempDir())
	out, code, err := runGit(ctx, dir, nil, "rev-parse", "--show-toplevel")
	if err != nil || code != 0 || !strings.EqualFold(realPath(t, filepath.FromSlash(strings.TrimSpace(string(out)))), realPath(t, dir)) {
		t.Errorf("%s, %d, %v", out, code, err)
	}
}

// What the second look at this code (49) found beside its mends.

// 2: a change here that was undone, or a deletion that was taken back, is none:
// another machine's, made apart, is taken.
func TestWhatWasUndoneIsNoChange(t *testing.T) {
	t.Parallel()
	for name, undo := range map[string]func(skilled){
		"a change": func(m skilled) {
			m.put(map[string]string{"x/SKILL.md": "2"})
			m.cycle()
			m.put(map[string]string{"x/SKILL.md": "1"})
		},
		"a deletion": func(m skilled) {
			m.delete("x")
			m.cycle()
			m.cycle()
			if err := m.RestoreSkill(ctx, "x"); err != nil {
				m.Fatal(err)
			}
		},
	} {
		laptop, pc := skillMachines(t)
		laptop.put(map[string]string{"x/SKILL.md": "1", "y/SKILL.md": "y"})
		laptop.cycle()
		pc.cycle()
		undo(laptop)
		laptop.cycle()
		laptop.cycle()
		pc.put(map[string]string{"x/SKILL.md": "the pc's"}) // it was off meanwhile
		for range 2 {
			pc.cycle()
			if did := laptop.cycle(); len(did.In.Both) != 0 {
				t.Errorf("%s: %+v", name, did)
			}
		}
		for _, m := range []skilled{laptop, pc} {
			m.want(name, map[string]string{"x/SKILL.md": "the pc's", "y/SKILL.md": "y"})
		}
	}
}

// 3: a link that leads nowhere stops the skills, is said as a session starts, and
// keeps no zip that the root lost from being put back.
func TestADeadLinkIsSaid(t *testing.T) {
	t.Parallel()
	laptop, _ := skillMachines(t)
	laptop.put(map[string]string{"x/SKILL.md": "1"})
	laptop.cycle()
	work := filepath.Join(laptop.UserHome, ".claude-work", "skills")
	if err := os.Remove(work); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	folderLink(t, work, gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(laptop.packPath("x")); err != nil {
		t.Fatal(err)
	}
	if _, did, err := laptop.ConfigSync(ctx, WorkspaceOptions{Unattended: true}, time.Now()); err != nil || !errors.Is(did.Err, ErrFolderAway) {
		t.Errorf("%+v, %v", did, err)
	}
	if got := laptop.packs(); !slices.Equal(got, []string{"x.zip"}) {
		t.Errorf("the root has %v", got)
	}
	if w := laptop.told(); !w.FolderAway {
		t.Errorf("%+v", w)
	}
}

// 3: so does a profile whose own folder is the link.
func TestAProfileOnADiskThatIsAway(t *testing.T) {
	t.Parallel()
	laptop, _ := skillMachines(t)
	laptop.put(map[string]string{"x/SKILL.md": "1"})
	home, disk := laptop.UserHome, filepath.Join(t.TempDir(), "disk")
	if err := os.MkdirAll(disk, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(home, ".claude"), filepath.Join(disk, ".claude")); err != nil {
		t.Fatal(err)
	}
	folderLink(t, filepath.Join(home, ".claude"), filepath.Join(disk, ".claude"))
	work := filepath.Join(home, ".claude-work", "skills")
	if err := os.Remove(work); err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(work, "synced", "u", "SKILL.md"), "an account's")
	if place, err := laptop.SkillsPlace(); err != nil || place.Folder != laptop.folder {
		t.Errorf("%+v, %v", place, err)
	}
	if err := os.Rename(disk, disk+"-away"); err != nil {
		t.Fatal(err)
	}
	if place, err := laptop.SkillsPlace(); !errors.Is(err, ErrFolderAway) {
		t.Errorf("away: %+v, %v", place, err)
	}
}

// 6: a command that waited while a person turned the skills off brings none.
func TestASyncThatWaitedForOff(t *testing.T) {
	t.Parallel()
	laptop, pc := skillMachines(t)
	pc.put(map[string]string{"x/SKILL.md": "1"})
	pc.cycle()
	release, err := laptop.lockSkills(ctx, true) // SetSkills has it
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan Skilled, 1)
	go func() {
		_, did, err := laptop.ConfigSync(ctx, WorkspaceOptions{}, time.Now())
		if err != nil {
			t.Error(err)
		}
		done <- did
	}()
	time.Sleep(300 * time.Millisecond)
	_, machine, err := laptop.ConfigDeclarations()
	if err != nil {
		t.Fatal(err)
	}
	if err := laptop.asPersonLocked(ctx, func(root string) error { // what it does under it
		rel := applyPath(machine)
		return editLocked(root, rel, func(data []byte) ([]byte, error) { return decl.Set(rel, data, skillsSetting, nil) })
	}); err != nil {
		t.Fatal(err)
	}
	release()
	if did := <-done; did.On || len(laptop.has()) != 0 {
		t.Errorf("%+v, %v", did, laptop.has())
	}
}

// Said in two ways at once, on and not, it is off until a person says which.
func TestTheSkillsInConflictAreOff(t *testing.T) {
	t.Parallel()
	laptop, _ := skillMachines(t)
	root, machine, err := laptop.ConfigDeclarations()
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(root, filepath.FromSlash(applyPath(machine))),
		`{"$ruki":{"conflicts":{"/skills":{"generation":0,"values":[{"value":true},{"absent":true}]}}}}`)
	if on, err := laptop.SkillsOn(); err != nil || on {
		t.Errorf("%v, %v", on, err)
	}
}

// What is to be said of news: each skill once, as it last was, but that one that
// came to run programs is said as that while it is there; and nothing of what
// was said already.
func TestWhatIsSaidOfTheNews(t *testing.T) {
	t.Parallel()
	at := time.Now()
	n := func(name string, kind skills.Kind, runs bool, by int) skills.News {
		return skills.News{Name: name, Kind: kind, Runs: runs, At: at.Add(time.Duration(by) * time.Minute)}
	}
	news := []skills.News{
		n("old", skills.Came, false, -1),
		n("a", skills.Came, false, 1), n("a", skills.Changed, false, 2),
		n("r", skills.Came, true, 3), n("r", skills.Stays, false, 4), n("r", skills.Changed, false, 5),
		n("g", skills.Changed, true, 6), n("g", skills.Deleted, false, 7),
		n("b", skills.Deleted, false, 8), n("b", skills.Stays, false, 9),
	}
	var out notices.Skills
	last := newsSaid(&out, news, at)
	if !slices.Equal(out.Came, []string{"a"}) || !slices.Equal(out.Runs, []string{"r"}) || !slices.Equal(out.Deleted, []string{"g"}) || !slices.Equal(out.Back, []string{"b"}) || !last.Equal(at.Add(9*time.Minute)) {
		t.Errorf("%+v, %v", out, last)
	}
}

// What was deleted here as the skills were turned off is no deletion of the
// group's: the zip that the root lost is put back.
func TestADeletionThatWasCutAndThenOff(t *testing.T) {
	t.Parallel()
	laptop, pc := skillMachines(t)
	files := map[string]string{"x/SKILL.md": "1", "y/SKILL.md": "y"}
	laptop.put(files)
	laptop.cycle()
	pc.cycle()
	laptop.delete("x")
	laptop.cycle()
	*laptop.by += 5 * time.Minute
	turn, err := laptop.skillsTurn()
	if err != nil {
		t.Fatal(err)
	}
	if r, err := turn.Out(ctx); err != nil || len(r.Dropped) != 1 { // and no cycle after it
		t.Fatal(r, err)
	}
	if err := laptop.SetSkills(ctx, false); err != nil {
		t.Fatal(err)
	}
	laptop.cycle()
	pc.cycle()
	pc.want("off", files)
	if got := laptop.packs(); !slices.Equal(got, []string{"x.zip", "y.zip"}) {
		t.Errorf("the root has %v", got)
	}
}
