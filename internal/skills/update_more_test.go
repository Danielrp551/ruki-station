package skills

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/github"
)

// What the mutations of this code showed no test held.

// world1 is a laptop and a pc with x as the author's v1 has it, judged.
func world1(t *testing.T, v1 tree) (a *author, laptop, pc *box, u *Updater) {
	t.Helper()
	a = newAuthor(t)
	a.push(v1)
	gh := a.serve()
	laptop, pc = two(t)
	laptop.write(v1)
	settleAll(2, laptop, pc)
	u = laptop.updater(a, gh, map[string]Version{"x": {Source: repo, Path: "x", Tree: hashOfFolder(v1, "x")}})
	r := laptop.update(u)
	if r.Records["x"].Sum == "" {
		t.Fatalf("not judged: %+v", r)
	}
	u.Versions["x"] = r.Records["x"]
	return a, laptop, pc, u
}

// A repository is asked once a day, and --check brings nothing.
func TestOnceADayAndCheckBringsNothing(t *testing.T) {
	t.Parallel()
	a, laptop, _, u := world1(t, tree{"x/SKILL.md": "one"})
	a.push(tree{"x/SKILL.md": "two"})
	laptop.clock = laptop.clock.Add(checkEvery)
	laptop.update(u)
	left := a.left
	laptop.clock = laptop.clock.Add(time.Hour)
	if r := laptop.update(u); a.left != left || len(r.Looked) != 0 {
		t.Errorf("asked again within the day: %d, %+v", left-a.left, r)
	}
	laptop.clock = laptop.clock.Add(trustAfter)
	u.Check = true
	if r := laptop.update(u); len(r.Brought) != 0 || r.Newer["x"].Waits == "" {
		t.Errorf("--check brought: %+v", r)
	}
	laptop.want("as it was", tree{"x/SKILL.md": "one"})
	u.Check = false
	laptop.clock = laptop.clock.Add(checkEvery)
	if r := laptop.update(u); !slices.Equal(r.Brought, []string{"x"}) {
		t.Errorf("the next look: %+v", r)
	}
}

// What a new version holds that no machine may have, or that is not what its
// tree says, is not brought.
func TestWhatIsNotBrought(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		v2    tree
		mode  map[string]string
		lie   bool
		waits string
	}{
		"a link":       {tree{"x/SKILL.md": "two", "x/l": "target"}, map[string]string{"x/l": "120000"}, false, "link"},
		"one by fold":  {tree{"x/SKILL.md": "two", "x/A.md": "1", "x/a.md": "2"}, nil, false, "name"},
		"a lying file": {tree{"x/SKILL.md": "two"}, nil, true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, laptop, _, u := world1(t, tree{"x/SKILL.md": "one"})
			a.push(c.v2)
			maps.Copy(a.modes, c.mode)
			if c.lie {
				a.lies = map[string]string{"x/SKILL.md": "not what the tree says"} // raw serves another
			}
			u.Asked = []string{"x"}
			r := laptop.update(u)
			if len(r.Brought) != 0 || c.waits != "" && !strings.Contains(r.Newer["x"].Waits, c.waits) || c.lie && r.Failed == "" {
				t.Errorf("%+v", r)
			}
			laptop.want("as it was", tree{"x/SKILL.md": "one"})
		})
	}
}

// A file that this machine does not carry, or never had, is no change.
func TestWhatIsNotCarriedIsNoChange(t *testing.T) {
	t.Parallel()
	v1 := tree{"x/SKILL.md": "one", "x/.env": "KEY=1"}
	a := newAuthor(t)
	a.push(v1)
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "one"})
	settleAll(2, laptop, pc)
	u := laptop.updater(a, a.serve(), map[string]Version{"x": {Source: repo, Path: "x", Tree: hashOfFolder(v1, "x")}})
	if r := laptop.update(u); len(r.Changed) != 0 || r.Records["x"].Sum == "" {
		t.Errorf("a file not carried: %+v", r)
	}
	v1b := tree{"x/SKILL.md": "one", "x/never.md": "n"}
	a.push(v1b)
	u.Versions["x"] = Version{Source: repo, Path: "x", Tree: hashOfFolder(v1b, "x")}
	if r := laptop.update(u); len(r.Changed) != 0 {
		t.Errorf("a file never here: %+v", r)
	}
}

// A skill that is not settled in the turn is not judged nor brought.
func TestOnlyASettledSkillIsBrought(t *testing.T) {
	t.Parallel()
	a, laptop, _, u := world1(t, tree{"x/SKILL.md": "one"})
	laptop.write(tree{"x/SKILL.md": "mine, on its way"})
	laptop.clock = laptop.clock.Add(5 * time.Minute)
	if _, err := laptop.newTurn().Out(context.Background()); err != nil { // put in the root, not yet the group's
		t.Fatal(err)
	}
	a.push(tree{"x/SKILL.md": "two"})
	u.Asked = []string{"x"}
	if r := laptop.update(u); len(r.Brought)+len(r.Changed) != 0 {
		t.Errorf("%+v", r)
	}
	laptop.want("as it was", tree{"x/SKILL.md": "mine, on its way"})
}

// --update-all brings what is newer, but not what is held, which is to be named.
func TestUpdateAllLeavesWhatIsHeld(t *testing.T) {
	t.Parallel()
	a, laptop, _, u := world1(t, tree{"x/SKILL.md": "one"})
	a.push(tree{"x/SKILL.md": "one", "x/run.sh": "rm"})
	u.Asked = []string{"*"}
	if r := laptop.update(u); len(r.Brought) != 0 || len(r.Newer["x"].Held) == 0 {
		t.Errorf("all: %+v", r)
	}
	u.Asked = []string{"x"}
	if r := laptop.update(u); !slices.Equal(r.Brought, []string{"x"}) {
		t.Errorf("named: %+v", r)
	}
}

// A file of the owner's where the new version has a folder stops it, with
// nothing written; one of the old version goes first.
func TestWhatIsInTheWay(t *testing.T) {
	t.Parallel()
	for _, owners := range []bool{true, false} {
		v1 := tree{"x/SKILL.md": "one", "x/docs": "a file"}
		if owners {
			v1 = tree{"x/SKILL.md": "one"}
		}
		a, laptop, _, u := world1(t, v1)
		u.Asked = []string{"x"}
		if owners { // the skill's own output, which no version has
			laptop.write(tree{"x/docs": "the owner's"})
			settleAll(2, laptop)
		}
		a.push(tree{"x/SKILL.md": "two", "x/docs/a.md": "a"})
		r := laptop.update(u)
		if owners {
			if len(r.Brought) != 0 || !slices.Contains(r.Changed, "x") {
				t.Errorf("the owner's: %+v", r)
			}
			laptop.want("as it was", tree{"x/SKILL.md": "one", "x/docs": "the owner's"})
			if out, _ := laptop.run(); out.Waits["x"] == updatingNow {
				t.Error("its mark stays")
			}
			continue
		}
		if !slices.Equal(r.Brought, []string{"x"}) {
			t.Errorf("%+v", r)
		}
		laptop.want("brought", tree{"x/SKILL.md": "two", "x/docs/a.md": "a"})
	}
}

// The folders of a commit that is no more the newest are not kept.
func TestTheTreesKept(t *testing.T) {
	t.Parallel()
	a, laptop, _, u := world1(t, tree{"x/SKILL.md": "one"})
	dir := filepath.Join(filepath.Dir(u.State), "trees")
	count := func() int {
		found, _ := filepath.Glob(filepath.Join(dir, "*.folders.json"))
		return len(found)
	}
	for i := range 3 {
		a.push(tree{"x/SKILL.md": fmt.Sprint("v", i)})
		laptop.clock = laptop.clock.Add(checkEvery)
		laptop.update(u)
	}
	if n := count(); n != 1 {
		t.Errorf("%d commits kept", n)
	}
}

// A tree that does not come whole is asked for the skill's folder alone.
func TestATreeThatDoesNotComeWhole(t *testing.T) {
	t.Parallel()
	a, laptop, _, u := world1(t, tree{"x/SKILL.md": "one"})
	a.push(tree{"x/SKILL.md": "two"})
	a.truncated = true
	u.Asked = []string{"x"}
	if r := laptop.update(u); !slices.Equal(r.Brought, []string{"x"}) {
		t.Errorf("%+v", r)
	}
}

// Many brought at once are not many changed by somebody.
func TestManyBroughtAtOnceAreSent(t *testing.T) {
	t.Parallel()
	a := newAuthor(t)
	v1, v2, versions := tree{}, tree{}, map[string]Version{}
	for i := range manyChanged + 2 {
		v1[fmt.Sprintf("s%02d/SKILL.md", i)], v2[fmt.Sprintf("s%02d/SKILL.md", i)] = "one", "two"
	}
	a.push(v1)
	laptop, pc := two(t)
	laptop.write(v1)
	settleAll(2, laptop, pc)
	for i := range manyChanged + 2 {
		n := fmt.Sprintf("s%02d", i)
		versions[n] = Version{Source: repo, Path: n, Tree: hashOfFolder(v1, n)}
	}
	u := laptop.updater(a, a.serve(), versions)
	maps.Copy(u.Versions, laptop.update(u).Records)
	a.push(v2)
	u.Asked = []string{"*"}
	if r := laptop.update(u); len(r.Brought) != manyChanged+2 {
		t.Fatalf("%+v", r)
	}
	laptop.clock = laptop.clock.Add(time.Hour)
	if out, _ := laptop.run(); len(out.ManyChanged) != 0 || len(out.Sent) != manyChanged+2 {
		t.Errorf("%+v", out)
	}
}

// What a machine remembers of a version brought goes once the group's record
// says it, and not before.
func TestWhatIsRecordedIsForgotten(t *testing.T) {
	t.Parallel()
	_, laptop, _, _ := world1(t, tree{"x/SKILL.md": "one"})
	m, err := loadMemory(laptop.memory, laptop.folder)
	if err != nil {
		t.Fatal(err)
	}
	rec := Version{Source: repo, Path: "x", Tree: strings.Repeat("a", 40), Sum: "s"}
	m.Skills["x"].Brought = &rec
	if err := m.save(); err != nil {
		t.Fatal(err)
	}
	other := rec
	other.Sum = "another"
	if err := Recorded(laptop.memory, map[string]Version{"x": other}); err != nil {
		t.Fatal(err)
	}
	if m, _ := loadMemory(laptop.memory, laptop.folder); m.Skills["x"].Brought == nil {
		t.Error("forgotten for another record")
	}
	if err := Recorded(laptop.memory, map[string]Version{"x": rec}); err != nil {
		t.Fatal(err)
	}
	if m, _ := loadMemory(laptop.memory, laptop.folder); m.Skills["x"].Brought != nil {
		t.Error("not forgotten")
	}
}

// Where the CLI is at work, its copy is not written; and where its copy is not
// as the old version, it is left.
func TestTheCLIsCopyIsLeftAlone(t *testing.T) {
	for _, atWork := range []bool{true, false} {
		a, laptop, _, u := world1(t, tree{"x/SKILL.md": "one"})
		store := t.TempDir()
		want := "one"
		if !atWork {
			want = "the CLI's own"
		}
		tree{"x/SKILL.md": want}.in(t, store)
		lock := filepath.Join(t.TempDir(), "lock.json")
		old := `{"version":3,"skills":{"x":{"source":"acme/skills","sourceType":"github","skillPath":"x/SKILL.md","skillFolderHash":"` + strings.Repeat("e", 40) + `","updatedAt":"a"}}}`
		if err := os.WriteFile(lock, []byte(old), 0o600); err != nil {
			t.Fatal(err)
		}
		past := time.Now().Add(-time.Hour)
		_ = os.Chtimes(lock, past, past)
		u.Store, u.Lock = store, lock
		tmp := t.TempDir()
		t.Setenv("TMP", tmp)
		t.Setenv("TEMP", tmp)
		t.Setenv("TMPDIR", tmp)
		if atWork {
			if err := os.Mkdir(filepath.Join(tmp, "skills-123"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		a.push(tree{"x/SKILL.md": "two"})
		u.Asked = []string{"x"}
		if r := laptop.update(u); !slices.Equal(r.Brought, []string{"x"}) {
			t.Fatalf("%+v", r)
		}
		wantTree(t, "the CLI's copy", store, tree{"x/SKILL.md": want})
		if b, _ := os.ReadFile(lock); string(b) != old {
			t.Errorf("the lock: %s", b)
		}
	}
}

// A file whose bytes hold CRLF as its author has them is as it came.
func TestBytesAsTheAuthorHasThem(t *testing.T) {
	t.Parallel()
	_, laptop, _, u := world1(t, tree{"x/SKILL.md": "one", "x/logo.png": "\x89PNG\r\n\x1a\n"})
	u.Versions["x"] = Version{Source: repo, Path: "x", Tree: u.Versions["x"].Tree}
	if r := laptop.update(u); len(r.Changed) != 0 || r.Records["x"].Sum == "" {
		t.Errorf("%+v", r)
	}
}

// The CLI's lock is where the CLI says it is.
func TestWhereTheCLIsLockIs(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "")
	if got := CLILockPath("H"); got != filepath.Join("H", ".agents", ".skill-lock.json") {
		t.Error(got)
	}
	t.Setenv("XDG_STATE_HOME", "S")
	if got := CLILockPath("H"); got != filepath.Join("S", "skills", ".skill-lock.json") {
		t.Error(got)
	}
	_ = github.Reserve
}

// The CLI's lock is not written while the CLI is at work.
func TestTheCLIsLockWhileItIsAtWork(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	t.Setenv("TMPDIR", tmp)
	if err := os.Mkdir(filepath.Join(tmp, "skills-9"), 0o700); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(t.TempDir(), "lock.json")
	if err := os.WriteFile(lock, []byte(`{"version":3,"skills":{"x":{"skillFolderHash":"`+strings.Repeat("a", 40)+`","updatedAt":"a"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	_ = os.Chtimes(lock, past, past)
	if err := setCLILock(lock, "x", strings.Repeat("b", 40), time.Now()); err == nil {
		t.Error("written while the CLI is at work")
	}
}
