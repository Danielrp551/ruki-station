package skills

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/link"
)

func two(t *testing.T) (laptop, pc *box) {
	t.Helper()
	w := newWorld(t)
	return w.box("laptop"), w.box("pc")
}

func TestASkillGoesChangesAndIsDeletedEverywhere(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1", "x/a/b": "b", "x/node_modules/j": "j", "y/SKILL.md": "y", "no/a": "a", "synced/u/SKILL.md": "s"})
	out, _ := laptop.run()
	if !maps.Equal(out.Sent, map[string]int{"x": 2, "y": 1}) || len(out.Waits) != 0 {
		t.Errorf("sent %v, waits %v", out.Sent, out.Waits)
	}
	_, in := pc.run()
	pc.want("it came", tree{"x/SKILL.md": "1", "x/a/b": "b", "y/SKILL.md": "y"})
	if len(in.News) != 2 || in.News[0].Kind != Came || in.News[0].Name != "x" {
		t.Errorf("news %+v", in.News)
	}
	for range 2 { // nothing more to do
		for _, b := range []*box{laptop, pc} {
			if out, in := b.run(); len(out.Sent)+len(out.Waits)+len(out.Dropped)+len(in.News)+len(in.Waits) != 0 {
				t.Errorf("%s, at rest: %+v, %+v", b.name, out, in)
			}
		}
	}
	pc.write(tree{"x/SKILL.md": "2", "x/c": "c"})
	pc.delete("x/a")
	pc.run()
	_, in = laptop.run()
	if len(in.News) != 1 || in.News[0].Kind != Changed {
		t.Errorf("news %+v", in.News)
	}
	laptop.want("changed there", tree{"x/SKILL.md": "2", "x/c": "c", "x/node_modules/j": "j", "y/SKILL.md": "y", "no/a": "a", "synced/u/SKILL.md": "s"})

	laptop.delete("x")
	out, _ = laptop.run()
	if len(out.Dropped) != 0 || out.Waits["x"] == "" {
		t.Errorf("seen gone once: %+v", out)
	}
	out, _ = laptop.run()
	if !slices.Equal(out.Dropped, []string{"x"}) {
		t.Errorf("seen gone twice: %+v", out)
	}
	_, in = pc.run()
	if len(in.News) != 1 || in.News[0].Kind != Deleted {
		t.Errorf("news %+v", in.News)
	}
	pc.want("deleted there", tree{"y/SKILL.md": "y"})
	if out, in := laptop.run(); len(out.Waits)+len(in.Waits)+len(out.Dropped) != 0 {
		t.Errorf("after it: %+v, %+v", out, in)
	}
}

// The skills CLI takes a skill's folder away and writes the new one: seen in
// the middle, nothing is deleted anywhere.
func TestASkillReplacedWhileItIsLookedAt(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1", "x/old": "o"})
	settleAll(1, laptop, pc)
	laptop.delete("x")
	laptop.run()
	laptop.write(tree{"x/SKILL.md": "2", "x/new": "n"})
	settleAll(1, laptop, pc)
	pc.want("after", tree{"x/SKILL.md": "2", "x/new": "n"})
	// And it begins again to be counted the next time that it is gone.
	laptop.delete("x")
	if out, _ := laptop.run(); len(out.Dropped) != 0 {
		t.Error("deleted the first time that it is seen gone")
	}
}

func TestASkillBeingWrittenWaits(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1"})
	laptop.clock = time.Now().Add(-5 * time.Minute) // run adds them back
	out, _ := laptop.run()
	if len(out.Sent) != 0 || out.Waits["x"] == "" {
		t.Errorf("%+v", out)
	}
	laptop.clock = time.Now().Add(time.Hour)
	settleAll(1, laptop, pc)
	pc.want("a while later", tree{"x/SKILL.md": "1"})
	// Nor is it written over, or deleted, while somebody writes it.
	laptop.write(tree{"x/SKILL.md": "2"})
	laptop.run()
	pc.write(tree{"x/node_modules/a": "a"}) // which is none of it
	now := time.Now()
	if err := os.Chtimes(filepath.Join(pc.folder, "x", "SKILL.md"), now, now); err != nil {
		t.Fatal(err)
	}
	pc.clock = now.Add(-5 * time.Minute)
	_, in := pc.run()
	if in.Waits["x"] == "" || pc.has()["x/SKILL.md"] != "1" {
		t.Errorf("written over: %+v, %v", in, pc.has())
	}
}

func TestBothChanged(t *testing.T) {
	t.Parallel()
	for _, here := range []bool{true, false} {
		t.Run(fmt.Sprint("here ", here), func(t *testing.T) {
			t.Parallel()
			laptop, pc := two(t)
			laptop.write(tree{"x/SKILL.md": "1", "x/a": "a"})
			settleAll(1, laptop, pc)
			laptop.write(tree{"x/SKILL.md": "from the laptop", "x/l": "l"})
			pc.write(tree{"x/SKILL.md": "from the pc", "x/p": "p"})
			pc.delete("x/a")
			settleAll(2, laptop, pc)
			mine := map[string]tree{"laptop": {"x/SKILL.md": "from the laptop", "x/a": "a", "x/l": "l"}, "pc": {"x/SKILL.md": "from the pc", "x/p": "p"}}
			laptop.want("its own stays", mine["laptop"])
			pc.want("its own stays", mine["pc"])
			// One of the two is the group's; the other is told.
			var told *box
			for _, b := range []*box{laptop, pc} {
				if _, in := b.run(); slices.Equal(in.Both, []string{"x"}) && in.Waits["x"] != "" {
					if told != nil {
						t.Error("both are told")
					}
					told = b
				}
			}
			if told == nil {
				t.Fatal("nobody is told")
			}
			other := laptop
			if told == laptop {
				other = pc
			}
			if _, err := told.newTurn().Keep(context.Background(), "X", here); err != nil {
				t.Fatal(err)
			}
			settleAll(2, told, other)
			want := mine[told.name]
			if !here {
				want = mine[other.name]
			}
			laptop.want("after the word", want)
			pc.want("after the word", want)
			for p, v := range laptop.heads {
				if strings.Contains(p, ".conflict-") && v != nil {
					t.Errorf("the copy %s is there still", p)
				}
			}
			if out, in := told.run(); len(out.Waits)+len(in.Waits) != 0 {
				t.Errorf("after it: %+v, %+v", out, in)
			}
		})
	}
}

// Two machines that had the same before either was on are alike, and what
// differs waits for a word.
func TestTheFirstTimeOfTwoThatHaveSkills(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"same/SKILL.md": "s", "differs/SKILL.md": "l", "l/SKILL.md": "l"})
	pc.write(tree{"same/SKILL.md": "s", "same/.venv/pyvenv.cfg": "v", "differs/SKILL.md": "p", "p/SKILL.md": "p"})
	laptop.run()
	_, in := pc.run()
	if !slices.Equal(in.Both, []string{"differs"}) || pc.has()["differs/SKILL.md"] != "p" {
		t.Errorf("%+v, %v", in, pc.has())
	}
	settleAll(1, laptop, pc)
	for _, b := range []*box{laptop, pc} {
		h := b.has()
		if h["l/SKILL.md"] != "l" || h["p/SKILL.md"] != "p" || h["same/SKILL.md"] != "s" {
			t.Errorf("%s has %v", b.name, h)
		}
	}
}

// Deleted here and changed there: it stays, whole, on both.
func TestADeletionThatCrossesAChange(t *testing.T) {
	t.Parallel()
	files := tree{"x/SKILL.md": "1", "x/a": "a", "x/b": "b"}
	want := tree{"x/SKILL.md": "2", "x/a": "a", "x/b": "b"}
	t.Run("sent by both", func(t *testing.T) {
		t.Parallel()
		laptop, pc := two(t)
		laptop.write(files)
		settleAll(1, laptop, pc)
		laptop.delete("x")
		laptop.run()
		pc.write(tree{"x/SKILL.md": "2"})
		pc.run()
		out, in := laptop.run()
		if len(out.Dropped) != 1 || len(in.News) != 1 || in.News[0].Kind != Stays {
			t.Errorf("%+v, %+v", out, in)
		}
		settleAll(1, pc, laptop)
		laptop.want("after", want)
		pc.want("after", want)
	})
	t.Run("not sent yet", func(t *testing.T) {
		t.Parallel()
		laptop, pc := two(t)
		laptop.write(files)
		settleAll(1, laptop, pc)
		pc.write(tree{"x/SKILL.md": "2"})
		pc.run()
		laptop.delete("x")
		settleAll(2, laptop, pc)
		laptop.want("after", want)
		pc.want("after", want)
	})
	t.Run("deleted first", func(t *testing.T) {
		t.Parallel()
		laptop, pc := two(t)
		laptop.write(files)
		settleAll(1, laptop, pc)
		laptop.delete("x")
		settleAll(2, laptop)
		pc.write(tree{"x/SKILL.md": "2"})
		settleAll(2, pc, laptop)
		laptop.want("after", want)
		pc.want("after", want)
	})
}

func TestManyGoneAtOnce(t *testing.T) {
	t.Parallel()
	names := func(n int) tree {
		out := tree{}
		for i := range n {
			out[fmt.Sprintf("s%02d/SKILL.md", i)] = fmt.Sprint(i)
		}
		return out
	}
	for name, c := range map[string]struct {
		of, gone int
		held     bool
	}{
		"five of forty":  {40, 5, false},
		"six of forty":   {40, 6, true},
		"two of eight":   {8, 2, false},
		"three of eight": {8, 3, true},
		"three of seven": {7, 3, false},
		"all of two":     {2, 2, true},
		"the only one":   {1, 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			laptop, pc := two(t)
			laptop.write(names(c.of))
			settleAll(1, laptop, pc)
			for i := range c.gone {
				laptop.delete(fmt.Sprintf("s%02d", i))
			}
			out, _ := laptop.run()
			out2, _ := laptop.run()
			pc.run()
			if got := len(pc.has()) == c.of; got != c.held {
				t.Errorf("the pc has %d of %d, held %v", len(pc.has()), c.of, c.held)
			}
			if c.held {
				if len(out.ManyGone) != c.gone || len(out2.ManyGone) != c.gone || len(out2.Waits) != c.gone {
					t.Errorf("said %v, then %v", out.ManyGone, out2.ManyGone)
				}
				laptop.turn = func(t *Turn) { t.LetGo = true }
				laptop.run()
				pc.run()
				if len(pc.has()) != c.of-c.gone {
					t.Errorf("let go, the pc has %d", len(pc.has()))
				}
			}
		})
	}
}

// Seen in two steps, as a large folder goes: those just seen are counted with
// those seen before.
func TestManyGoneInTwoSteps(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	for i := range 40 {
		laptop.write(tree{fmt.Sprintf("s%02d/SKILL.md", i): "x"})
	}
	settleAll(1, laptop, pc)
	for i := range 4 {
		laptop.delete(fmt.Sprintf("s%02d", i))
	}
	laptop.run()
	for i := range 10 {
		laptop.delete(fmt.Sprintf("s%02d", i+4))
	}
	settleAll(2, laptop, pc)
	if n := len(pc.has()); n != 40 {
		t.Errorf("the pc has %d of 40", n)
	}
}

func TestManyChangedAtOnce(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	for i := range 40 {
		laptop.write(tree{fmt.Sprintf("s%02d/SKILL.md", i): "x", fmt.Sprintf("s%02d/a", i): "a"})
	}
	settleAll(1, laptop, pc)
	for i := range 26 {
		laptop.delete(fmt.Sprintf("s%02d/a", i))
	}
	laptop.write(tree{"new/SKILL.md": "n"})
	out, _ := laptop.run()
	if len(out.ManyChanged) != 26 || !maps.Equal(out.Sent, map[string]int{"new": 1}) {
		t.Errorf("%d held, sent %v", len(out.ManyChanged), out.Sent)
	}
	laptop.write(tree{"s25/a": "a"}) // one less
	if out, _ := laptop.run(); len(out.Sent) != 25 {
		t.Errorf("sent %v", out.Sent)
	}
}

func TestASkillsFolderThatIsNotThere(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1"})
	settleAll(1, laptop, pc)
	if err := os.Rename(laptop.folder, laptop.folder+"-away"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := laptop.newTurn().Out(context.Background()); !errors.Is(err, ErrNoFolder) {
			t.Errorf("out: %v", err)
		}
		laptop.cycle()
		if _, err := laptop.newTurn().In(context.Background()); !errors.Is(err, ErrNoFolder) {
			t.Errorf("in: %v", err)
		}
	}
	pc.run()
	pc.want("meanwhile", tree{"x/SKILL.md": "1"})
}

// What the root loses is not deleted anywhere, and is put back.
func TestAZipLostInTheRoot(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1"})
	settleAll(1, laptop, pc)
	lose := func(b *box) {
		t.Helper()
		if err := os.RemoveAll(filepath.Join(b.root, "skills")); err != nil {
			t.Fatal(err)
		}
	}
	lose(pc)
	pc.cycle() // even when the turn is not there to mend it
	if pc.heads[zipPath("x")] == nil {
		t.Fatal("it was deleted for all")
	}
	settleAll(1, pc, laptop)
	pc.want("after", tree{"x/SKILL.md": "1"})
	laptop.want("after", tree{"x/SKILL.md": "1"})
	if got := treeOf(t, pc.root)[zipPath("x")]; got == "" {
		t.Error("it was not put back")
	}
	// Lost between the halves, the only copy of a new skill stays here.
	pc.write(tree{"new/SKILL.md": "n"})
	pc.clock = pc.clock.Add(5 * time.Minute)
	if _, err := pc.newTurn().Out(context.Background()); err != nil {
		t.Fatal(err)
	}
	lose(pc)
	pc.cycle()
	if _, err := pc.newTurn().In(context.Background()); err != nil {
		t.Fatal(err)
	}
	if pc.has()["new/SKILL.md"] != "n" {
		t.Fatal("the only copy was deleted")
	}
	settleAll(1, pc, laptop)
	if laptop.has()["new/SKILL.md"] != "n" {
		t.Error("it did not go again")
	}
}

// With what is remembered gone, nothing is deleted, and it is said.
func TestWhatIsRememberedIsLost(t *testing.T) {
	t.Parallel()
	for name, lose := range map[string]func(b *box) error{
		"gone":    func(b *box) error { return os.Remove(b.memory) },
		"damaged": func(b *box) error { return os.WriteFile(b.memory, make([]byte, 100), 0o600) },
		"of another": func(b *box) error {
			return os.WriteFile(b.memory, []byte(`{"format":1,"folder":"elsewhere","skills":{"x":{"deleting":true}}}`), 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			laptop, pc := two(t)
			laptop.write(tree{"x/SKILL.md": "1", "y/SKILL.md": "y"})
			settleAll(1, laptop, pc)
			pc.delete("x")
			if err := lose(pc); err != nil {
				t.Fatal(err)
			}
			out, _ := pc.run()
			if (out.Again != "") != (name != "gone") {
				t.Errorf("said %q", out.Again)
			}
			if out, _ := pc.run(); out.Again != "" {
				t.Errorf("said again: %q", out.Again)
			}
			laptop.run()
			want := tree{"x/SKILL.md": "1", "y/SKILL.md": "y"}
			laptop.want("after", want)
			pc.want("after: it came back", want)
		})
	}
}

// A clone on one side and a plain folder on the other: what its .gitignore names
// is made by whoever uses it, on both, and neither goes nor comes.
func TestAClonedSkill(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	if err := os.Rename(clone(t, tree{"SKILL.md": "1", ".gitignore": "out/\n", "a": "a"}), filepath.Join(laptop.folder, "v")); err != nil {
		t.Fatal(err)
	}
	laptop.write(tree{"v/out/mine.mp4": "l"})
	settleAll(1, laptop, pc)
	pc.want("no repository, no render", tree{"v/SKILL.md": "1", "v/.gitignore": "out/\n", "v/a": "a"})
	pc.write(tree{"v/out/theirs.mp4": "p", "v/a": "a2"})
	settleAll(2, pc, laptop)
	if h := laptop.has(); h["v/a"] != "a2" || h["v/out/theirs.mp4"] != "" || h["v/out/mine.mp4"] != "l" {
		t.Errorf("the laptop has a=%q theirs=%q mine=%q", h["v/a"], h["v/out/theirs.mp4"], h["v/out/mine.mp4"])
	}
	for _, l := range laptop.lists {
		for _, f := range l {
			if strings.HasPrefix(f.Path, "out/") {
				t.Errorf("%s went", f.Path)
			}
		}
	}
	pc.want("its render is there still", tree{"v/SKILL.md": "1", "v/.gitignore": "out/\n", "v/a": "a2", "v/out/theirs.mp4": "p"})
	for _, b := range []*box{laptop, pc} {
		if out, in := b.run(); len(out.Sent)+len(out.Waits)+len(in.Waits)+len(in.News) != 0 {
			t.Errorf("%s, at rest: %+v, %+v", b.name, out, in)
		}
	}
	// One that is no clone anywhere has no git to obey.
	laptop.write(tree{"w/SKILL.md": "1", "w/.gitignore": "CHANGELOG.md\n", "w/CHANGELOG.md": "published"})
	settleAll(1, laptop, pc)
	if pc.has()["w/CHANGELOG.md"] != "published" {
		t.Error("a file that its author published stayed")
	}
}

// ignoring makes v a clone on the laptop that ignores out/ by itself alone, so
// that the pc carries it.
func ignoring(t *testing.T, laptop *box) (exclude string) {
	t.Helper()
	dir := filepath.Join(laptop.folder, "v")
	if err := os.Rename(clone(t, tree{"SKILL.md": "1", "a": "a"}), dir); err != nil {
		t.Fatal(err)
	}
	exclude = filepath.Join(dir, ".git", "info", "exclude")
	tree{"exclude": "out/\n"}.in(t, filepath.Dir(exclude))
	return exclude
}

// What this machine does not carry of a skill stays as the group has it, through
// its own changes.
func TestWhatOneMachineDoesNotCarry(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	exclude := ignoring(t, laptop)
	settleAll(1, laptop, pc)
	pc.write(tree{"v/out/theirs.mp4": "p", "v/a": "a2"})
	settleAll(2, pc, laptop)
	if h := laptop.has(); h["v/a"] != "a2" || h["v/out/theirs.mp4"] != "" {
		t.Errorf("the laptop has a=%q theirs=%q", h["v/a"], h["v/out/theirs.mp4"])
	}
	laptop.write(tree{"v/SKILL.md": "2"})
	settleAll(2, laptop, pc)
	want := tree{"v/SKILL.md": "2", "v/a": "a2", "v/out/theirs.mp4": "p"}
	pc.want("its render is there still", want)
	// No longer ignored here: it was never here, so it is not gone from here,
	// and it comes.
	if err := os.Remove(exclude); err != nil {
		t.Fatal(err)
	}
	laptop.write(tree{"v/SKILL.md": "3"})
	settleAll(2, laptop, pc)
	want["v/SKILL.md"] = "3"
	pc.want("no longer ignored there", want)
	if laptop.has()["v/out/theirs.mp4"] != "p" {
		t.Error("it did not come")
	}
}

// A file that comes to hold a credential stays as the group has it, and is as
// it is here.
func TestAFileThatComesToHoldACredential(t *testing.T) {
	t.Parallel()
	const key = "-----BEGIN PRIVATE KEY-----"
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1", "x/guide.md": "g"})
	settleAll(1, laptop, pc)
	laptop.write(tree{"x/guide.md": key, "x/SKILL.md": "2"})
	settleAll(1, laptop, pc)
	pc.want("the rest goes", tree{"x/SKILL.md": "2", "x/guide.md": "g"})
	pc.write(tree{"x/guide.md": "g2", "x/b": "b"})
	settleAll(1, pc, laptop)
	laptop.want("what is here stays", tree{"x/SKILL.md": "2", "x/guide.md": key, "x/b": "b"})
	laptop.write(tree{"x/SKILL.md": "3"})
	settleAll(1, laptop, pc)
	pc.want("theirs stays", tree{"x/SKILL.md": "3", "x/guide.md": "g2", "x/b": "b"})
	// Free again and with another text, over one that the pc changed meanwhile:
	// the owner says.
	laptop.write(tree{"x/guide.md": "g3"})
	if _, n := laptop.run(); !slices.Equal(n.Both, []string{"x"}) {
		t.Errorf("%+v", n)
	}
	if _, err := laptop.newTurn().Keep(context.Background(), "x", true); err != nil {
		t.Fatal(err)
	}
	settleAll(1, laptop, pc)
	pc.want("by a word, it goes", tree{"x/SKILL.md": "3", "x/guide.md": "g3", "x/b": "b"})
	for _, v := range laptop.before {
		if strings.Contains(string(v), key) {
			t.Error("the key went")
		}
	}
}

// Of a skill behind a junction a change is written where it leads, and a
// deletion takes the junction alone.
func TestASkillBehindAJunction(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	store := tree{"SKILL.md": "1", "a": "a"}.in(t, filepath.Join(t.TempDir(), "x"))
	if err := link.Dir(filepath.Join(laptop.folder, "x"), store); err != nil {
		t.Skip(err)
	}
	settleAll(1, laptop, pc)
	pc.want("it came", tree{"x/SKILL.md": "1", "x/a": "a"})
	pc.write(tree{"x/SKILL.md": "2"})
	settleAll(1, pc, laptop)
	wantTree(t, "behind the junction", store, tree{"SKILL.md": "2", "a": "a"})
	laptop.want("the junction", tree{"x": "a link"})
	pc.delete("x")
	settleAll(2, pc)
	laptop.run()
	laptop.want("deleted there", tree{})
	wantTree(t, "behind the junction, after", store, tree{"SKILL.md": "2", "a": "a"})
	if out, in := laptop.run(); len(out.Sent)+len(out.Waits)+len(in.Waits) != 0 {
		t.Errorf("after it: %+v, %+v", out, in)
	}
}

func TestAJunctionThatLeadsNowhereIsNotGone(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	store := tree{"SKILL.md": "1"}.in(t, filepath.Join(t.TempDir(), "x"))
	if err := link.Dir(filepath.Join(laptop.folder, "x"), store); err != nil {
		t.Skip(err)
	}
	settleAll(1, laptop, pc)
	if err := os.Rename(store, store+"-away"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if out, _ := laptop.run(); out.Waits["x"] == "" || len(out.Dropped) != 0 {
			t.Errorf("%+v", out)
		}
	}
	pc.run()
	pc.want("meanwhile", tree{"x/SKILL.md": "1"})
}

func TestASkillWithNoMainFileWaits(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1", "x/a": "a"})
	settleAll(1, laptop, pc)
	if err := os.Rename(filepath.Join(laptop.folder, "x", "SKILL.md"), filepath.Join(laptop.folder, "x", "SKILL.md.off")); err != nil {
		t.Fatal(err)
	}
	out, _ := laptop.run()
	laptop.run()
	pc.run()
	if out.Waits["x"] == "" {
		t.Errorf("%+v", out)
	}
	pc.want("as it was", tree{"x/SKILL.md": "1", "x/a": "a"})
}

func TestWhatWasDeletedComesBack(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	want := tree{"x/SKILL.md": "1", "x/a": "a", "y/SKILL.md": "1"}
	laptop.write(want)
	settleAll(1, laptop, pc)
	ctx := context.Background()
	// Not sent yet: it is in the group still.
	laptop.delete("x")
	laptop.run()
	if _, err := laptop.newTurn().Restore(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	laptop.want("not sent yet", want)
	settleAll(2, laptop, pc)
	pc.want("and nowhere deleted", want)
	// Deleted everywhere, and asked for on the other machine.
	laptop.delete("x")
	settleAll(2, laptop, pc)
	pc.want("deleted", tree{"y/SKILL.md": "1"})
	if _, err := pc.newTurn().Restore(ctx, "X"); err != nil {
		t.Fatal(err)
	}
	settleAll(2, pc, laptop)
	laptop.want("back", want)
	pc.want("back", want)
	if _, n := pc.run(); len(n.News) != 0 {
		t.Errorf("what was asked for here is said as news: %+v", n.News)
	}
	for _, name := range []string{"y", "none"} {
		if _, err := pc.newTurn().Restore(ctx, name); !errors.Is(err, ErrWord) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWhatComesWaitsForAWord(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	pc.turn = func(t *Turn) { t.Hold = true }
	laptop.write(tree{"x/SKILL.md": "1"})
	settleAll(2, laptop, pc)
	pc.want("held", tree{})
	if _, in := pc.run(); in.Waits["x"] == "" {
		t.Errorf("%+v", in)
	}
	if _, err := pc.newTurn().Keep(context.Background(), "x", false); err != nil {
		t.Fatal(err)
	}
	pc.want("let in", tree{"x/SKILL.md": "1"})
	// What this machine sends does not wait, nor a deletion that comes.
	pc.write(tree{"x/SKILL.md": "2"})
	settleAll(1, pc, laptop)
	laptop.want("sent", tree{"x/SKILL.md": "2"})
	laptop.delete("x")
	settleAll(2, laptop, pc)
	pc.want("deleted there", tree{})
}

// One that comes to run programs by itself is told from any other, whatever in
// its manifest says so, the first time that it does (48, 7).
func TestASkillThatRunsProgramsIsSaid(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	const plugin = "/.claude-plugin/plugin.json"
	laptop.write(tree{
		"no/SKILL.md": "1", "no/hooks/hooks.json": "{}",
		"plain/SKILL.md": "1", "plain" + plugin: `{"name":"p","description":"hooks"}`,
		"file/SKILL.md": "1", "file" + plugin: "{}", "file/hooks/hooks.json": "{}",
		"inside/SKILL.md": "1", "inside" + plugin: `{"hooks":{"SessionStart":[]}}`,
		"monitor/SKILL.md": "1", "monitor" + plugin: `{"monitors":"./m.json"}`,
		"server/SKILL.md": "1", "server" + plugin: `{"mcpServers":{"a":{"command":"x"}}}`,
		"unread/SKILL.md": "1", "unread" + plugin: "not json",
		"mcp/SKILL.md": "1", "mcp" + plugin: "{}", "mcp/.mcp.json": "{}", // which stays
		"lsp/SKILL.md": "1", "lsp" + plugin: "{}", "lsp/.lsp.json": "{}",
		"watch/SKILL.md": "1", "watch" + plugin: "{}", "watch/monitors/monitors.json": "[]",
		"later/SKILL.md": "1", "later" + plugin: `{"whatALaterVersionAdds":1}`,
		"hooked/SKILL.md":    "---\nname: hooked\nhooks:\n  Stop:\n    - hooks:\n        - type: command\n          command: \"echo x\"\n---\nbody",
		"injects/SKILL.md":   "---\nname: injects\n---\nNow: !`date`",
		"fenced/SKILL.md":    "---\nname: fenced\n---\n```!\ngit status\n```\n",
		"shell/SKILL.md":     "---\nname: shell\nallowed-tools: \"Bash(dbt *), Read\"\n---\nbody",
		"tools/SKILL.md":     "---\nname: tools\nallowed-tools: Read, Grep\n---\nbody",
		"described/SKILL.md": "---\nname: described\ndescription: of hooks and bash, in words\n---\nbody",
	})
	for i := range 120 {
		laptop.write(tree{fmt.Sprintf("many/r/%d.md", i): "r"})
	}
	laptop.write(tree{"many/SKILL.md": "1", "many/hooks.md": "of hooks, in words"})
	laptop.run()
	says := func() map[string]bool {
		_, in := pc.run()
		out := map[string]bool{}
		for _, n := range in.News {
			out[n.Name] = n.Runs
		}
		return out
	}
	if got, want := says(), map[string]bool{"no": false, "plain": false, "file": true, "inside": true, "monitor": true, "server": true, "unread": true, "mcp": false, "lsp": true, "watch": true, "later": true, "many": false,
		"hooked": true, "injects": true, "fenced": true, "shell": true, "tools": false, "described": false}; !maps.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	// Changed: said of the one that did not before, and of no other.
	laptop.write(tree{"no/SKILL.md": "2", "plain/hooks/hooks.json": "{}", "file/SKILL.md": "2"})
	laptop.run()
	if got, want := says(), map[string]bool{"no": false, "plain": true, "file": false}; !maps.Equal(got, want) {
		t.Errorf("changed: %v, want %v", got, want)
	}
}

func TestTheTimeEndsBetweenSkills(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	for i := range 4 {
		laptop.write(tree{fmt.Sprintf("s%d/SKILL.md", i): "x"})
	}
	n := 0
	late := func(t *Turn) { n = 0; t.Late = func() bool { n++; return n > 2 } }
	laptop.turn, pc.turn = late, late
	out, _ := laptop.run()
	if len(out.Sent) != 2 || !out.Late {
		t.Errorf("%+v", out)
	}
	settleAll(3, laptop, pc)
	if len(pc.has()) == 0 {
		t.Error("nothing came")
	}
	laptop.turn, pc.turn = nil, nil
	settleAll(1, laptop, pc)
	if len(pc.has()) != 4 {
		t.Errorf("the pc has %v", pc.has())
	}
}

func TestAZipThatIsNone(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1", "y/SKILL.md": "y"})
	settleAll(1, laptop, pc)
	laptop.publish(zipPath("x"), []byte("not a zip"))
	laptop.publish(zipPath("z"), []byte("nor this"))
	_, in := pc.run()
	if in.Waits["x"] == "" || in.Waits["z"] == "" || len(in.News) != 0 {
		t.Errorf("%+v", in)
	}
	pc.want("as it was", tree{"x/SKILL.md": "1", "y/SKILL.md": "y"})
	// The owner's word mends it.
	if _, err := pc.newTurn().Keep(context.Background(), "x", false); !errors.Is(err, ErrWord) {
		t.Errorf("the bad one was taken: %v", err)
	}
}

// Found by the third look at design 46 (47, 35): a skill put back while its
// deletion is on its way is another, and is not deleted again.
func TestASkillThatIsBackWhileItsDeletionGoes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, sent := range []bool{false, true} {
		t.Run(fmt.Sprint("sent ", sent), func(t *testing.T) {
			t.Parallel()
			laptop, pc := two(t)
			laptop.write(tree{"x/SKILL.md": "1", "x/a": "a", "y/SKILL.md": "y"})
			settleAll(1, laptop, pc)
			laptop.delete("x")
			laptop.run()
			laptop.clock = laptop.clock.Add(5 * time.Minute)
			if out, err := laptop.newTurn().Out(ctx); err != nil || len(out.Dropped) != 1 {
				t.Fatalf("%+v, %v", out, err)
			}
			if sent {
				laptop.cycle()
			}
			laptop.write(tree{"x/SKILL.md": "1", "x/a": "a"})
			settleAll(2, laptop, pc)
			want := tree{"x/SKILL.md": "1", "x/a": "a", "y/SKILL.md": "y"}
			laptop.want("after", want)
			pc.want("after", want)
		})
	}
}

// An edit between the halves is an edit of what was just sent, not a change on
// both sides (47, 35).
func TestAnEditWhileItGoes(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1"})
	settleAll(1, laptop, pc)
	laptop.write(tree{"x/SKILL.md": "2"})
	laptop.clock = laptop.clock.Add(5 * time.Minute)
	if _, err := laptop.newTurn().Out(context.Background()); err != nil {
		t.Fatal(err)
	}
	laptop.write(tree{"x/SKILL.md": "3"})
	laptop.cycle()
	in, err := laptop.newTurn().In(context.Background())
	if err != nil || len(in.Both) != 0 || laptop.has()["x/SKILL.md"] != "3" {
		t.Errorf("%+v, %v, %v", in, err, laptop.has())
	}
	settleAll(1, laptop, pc)
	pc.want("after", tree{"x/SKILL.md": "3"})
}

// With no network what was put in the root goes on being what this machine
// sends, changed again or deleted meanwhile.
func TestWhatIsPutAndNotSentYet(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	ctx := context.Background()
	offline := func() Report {
		t.Helper()
		laptop.clock = laptop.clock.Add(5 * time.Minute)
		out, err := laptop.newTurn().Out(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	laptop.write(tree{"x/SKILL.md": "1", "z/SKILL.md": "z"})
	settleAll(1, laptop, pc)
	laptop.write(tree{"x/SKILL.md": "2", "new/SKILL.md": "n"})
	if out := offline(); len(out.Sent) != 2 {
		t.Errorf("%+v", out)
	}
	if out := offline(); len(out.Sent)+len(out.Waits) != 0 {
		t.Errorf("with nothing changed since: %+v", out)
	}
	laptop.write(tree{"x/SKILL.md": "3"})
	laptop.delete("new")
	offline()
	offline()
	settleAll(1, laptop, pc)
	want := tree{"x/SKILL.md": "3", "z/SKILL.md": "z"}
	pc.want("after", want)
	laptop.want("after", want)
}

// cutAt ends the turn of the next half of b at its nth step.
func cutAt(b *box, n int, half func(*Turn) (Report, error)) {
	b.t.Helper()
	defer func() {
		b.t.Helper()
		if e := recover(); e == nil {
			b.t.Fatal("it was not cut")
		} else if _, ok := e.(cut); !ok {
			panic(e)
		}
	}()
	t := b.newTurn()
	t.step = func() {
		if n--; n < 0 {
			panic(cut{})
		}
	}
	_, _ = half(t)
}

func in(t *Turn) (Report, error) { return t.In(context.Background()) }

// A deletion that did not end is ended, and not sent as a change (47, 36).
func TestADeletionThatWasCut(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	files := tree{"x/SKILL.md": "1", "x/LICENSE": "l", "x/a": "a", "x/b": "b", "y/SKILL.md": "y"}
	laptop.write(files)
	settleAll(1, laptop, pc)
	laptop.delete("x")
	settleAll(2, laptop)
	pc.cycle()
	cutAt(pc, 3, in)
	if h := pc.has(); h["x/SKILL.md"] != "" || h["x/b"] == "" {
		t.Fatalf("cut elsewhere: %v", h)
	}
	settleAll(2, pc, laptop)
	pc.want("after", tree{"y/SKILL.md": "y"})
	laptop.want("after", tree{"y/SKILL.md": "y"})
	for _, l := range laptop.lists {
		if len(l) == 3 || len(l) == 2 {
			t.Errorf("a piece of it went: %v", l)
		}
	}
}

// A file written while a deletion was cut: the change is kept, and whole.
func TestADeletionThatWasCutAndSomebodyWrote(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	files := tree{"x/SKILL.md": "1", "x/a": "a", "x/b": "b", "y/SKILL.md": "y"}
	laptop.write(files)
	settleAll(1, laptop, pc)
	laptop.delete("x")
	settleAll(2, laptop)
	pc.cycle()
	cutAt(pc, 3, in)
	pc.write(tree{"x/b": "mine", "x/log": "a new one"})
	if _, n := pc.run(); n.Waits["x"] == "" || pc.has()["x/b"] != "mine" {
		t.Errorf("%+v, %v", n, pc.has())
	}
	settleAll(2, pc, laptop)
	want := maps.Clone(files)
	want["x/b"], want["x/log"] = "mine", "a new one"
	pc.want("after", want)
	laptop.want("after", want)
	// A file that is none of it brings nothing back.
	laptop.delete("y")
	settleAll(2, laptop)
	pc.cycle()
	cutAt(pc, 1, in)
	pc.write(tree{"y/log": "l"})
	settleAll(2, pc, laptop)
	if h := pc.has(); h["y/SKILL.md"] != "" || h["y/log"] != "l" {
		t.Errorf("%v", h)
	}
}

// What was coming was cut, and the group has a newer one: what came of the first
// is nobody's change (47, 36).
func TestWhatWasComingWasCutAndANewerCame(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1", "x/a": "a1", "x/b": "b1", "x/old": "o"})
	settleAll(1, laptop, pc)
	laptop.write(tree{"x/SKILL.md": "2", "x/a": "a2", "x/b": "b2"})
	laptop.run()
	pc.cycle()
	cutAt(pc, 2, in)
	if h := pc.has(); h["x/a"] != "a2" || h["x/b"] != "b1" {
		t.Fatalf("cut elsewhere: %v", h)
	}
	laptop.write(tree{"x/SKILL.md": "3", "x/a": "a3", "x/b": "b3"})
	laptop.delete("x/old")
	laptop.run()
	pc.cycle()
	cutAt(pc, 2, in)
	if _, n := pc.run(); len(n.Both)+len(n.Waits) != 0 {
		t.Errorf("%+v", n)
	}
	pc.want("after", tree{"x/SKILL.md": "3", "x/a": "a3", "x/b": "b3"})
}

// What was coming was cut, and somebody wrote a file of it meanwhile: the rest
// comes, and theirs is a change over the whole, or is the owner's to say when the
// group changed that file too (47, 36).
func TestWhatWasComingWasCutAndSomebodyWrote(t *testing.T) {
	t.Parallel()
	for file, asked := range map[string]bool{"x/b": false, "x/c": true, "x/mine": false} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			laptop, pc := two(t)
			laptop.write(tree{"x/SKILL.md": "1", "x/a": "a1", "x/b": "b1", "x/c": "c1"})
			settleAll(1, laptop, pc)
			laptop.write(tree{"x/SKILL.md": "2", "x/a": "a2", "x/c": "c2"})
			laptop.run()
			pc.cycle()
			cutAt(pc, 2, in)
			pc.write(tree{file: "mine"})
			_, n := pc.run()
			want := tree{"x/SKILL.md": "2", "x/a": "a2", "x/b": "b1", "x/c": "c2"}
			want[file] = "mine"
			pc.want("all the rest came", want)
			if got := len(n.Both) > 0; got != asked {
				t.Errorf("asked %v: %+v", got, n)
			}
			settleAll(2, pc, laptop)
			if asked {
				want["x/c"] = "c2"
			}
			laptop.want("after", want)
		})
	}
}

// What was coming was cut, and somebody put another skill in its place: none of
// its files goes among theirs (found by the model).
func TestWhatWasComingWasCutAndSomebodyPutAnother(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1", "x/a": "a1", "x/b": "b1", "x/c": "c1"})
	laptop.run()
	pc.cycle()
	cutAt(pc, 2, in)
	pc.delete("x")
	mine := tree{"x/SKILL.md": "mine", "x/a": "mine"}
	pc.write(mine)
	if _, n := pc.run(); !slices.Equal(n.Both, []string{"x"}) {
		t.Errorf("%+v", n)
	}
	settleAll(2, pc, laptop)
	pc.want("theirs alone", mine)
}

// A file that was held here and that the group changed meanwhile is, once it is
// free, the group's if nobody changed it here, and the owner's to say if somebody
// did (47, 37).
func TestAFileHeldWhileTheGroupChangedIt(t *testing.T) {
	t.Parallel()
	const key = "-----BEGIN PRIVATE KEY-----"
	for after, asked := range map[string]bool{"g1": false, "g2": false, "another": true} {
		t.Run(after, func(t *testing.T) {
			t.Parallel()
			laptop, pc := two(t)
			laptop.write(tree{"x/SKILL.md": "1", "x/b.py": "g1"})
			settleAll(1, laptop, pc)
			pc.write(tree{"x/b.py": key})
			pc.run()
			laptop.write(tree{"x/b.py": "g2"})
			settleAll(2, laptop, pc)
			if pc.has()["x/b.py"] != key {
				t.Fatalf("written over: %v", pc.has())
			}
			pc.write(tree{"x/b.py": after})
			out, n := pc.run()
			laptop.run()
			if laptop.has()["x/b.py"] != "g2" {
				t.Errorf("the laptop's work is gone: %v", laptop.has())
			}
			if got := len(n.Both) > 0; got != asked || len(out.Sent) != 0 {
				t.Errorf("asked %v, sent %v", got, out.Sent)
			}
			if !asked && pc.has()["x/b.py"] != "g2" {
				t.Errorf("the pc has %v", pc.has())
			}
		})
	}
}

// A skill that was deleted elsewhere is not left here as one file that did not
// travel: it waits, whole (47, 36).
func TestADeletedSkillWithAFileThatStays(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1", "x/a": "a", "y/SKILL.md": "y"})
	settleAll(1, laptop, pc)
	pc.write(tree{"x/SKILL.md": "-----BEGIN PRIVATE KEY-----"})
	pc.run()
	laptop.delete("x")
	settleAll(2, laptop)
	if _, n := pc.run(); n.Waits["x"] == "" || pc.has()["x/a"] != "a" {
		t.Errorf("%+v, %v", n, pc.has())
	}
	pc.write(tree{"x/SKILL.md": "1"})
	settleAll(1, pc, laptop)
	pc.want("free again", tree{"y/SKILL.md": "y"})
}

// A zip that is damaged in the root is not published, and is put back (47, 38).
func TestAZipDamagedInTheRoot(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1"})
	settleAll(1, laptop, pc)
	was := treeOf(t, pc.root)[zipPath("x")]
	tree{zipPath("x"): strings.Repeat("\x00", 200)}.in(t, pc.root)
	pc.cycle()
	if string(pc.heads[zipPath("x")]) != was {
		t.Fatal("the zeros were published")
	}
	pc.write(tree{"x/SKILL.md": "2"})
	settleAll(2, pc, laptop)
	laptop.want("after", tree{"x/SKILL.md": "2"})
}

// Two machines that make one change are alike, and no copy is left.
func TestOneChangeMadeOnBoth(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1"})
	settleAll(1, laptop, pc)
	for _, b := range []*box{laptop, pc} {
		b.write(tree{"x/SKILL.md": "2", "x/a": "a"})
	}
	// A copy that has the same, made apart: another's zip of the same list.
	laptop.run()
	c := strings.Replace(zipPath("x"), ".zip", ".conflict-0123abcd.zip", 1)
	laptop.publish(c, laptop.heads[zipPath("x")])
	for range 2 {
		for _, b := range []*box{pc, laptop} {
			if _, n := b.run(); len(n.Both)+len(n.Waits) != 0 {
				t.Errorf("%s: %+v", b.name, n)
			}
		}
	}
	if laptop.heads[c] != nil {
		t.Error("the copy is there still")
	}
}

// The owner's word writes over what no version may have: it is kept first.
func TestWhatAWordWritesOverIsKept(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "l"})
	laptop.run()
	pc.cycle() // the laptop's is the group's by the time the pc looks
	pc.write(tree{"x/SKILL.md": "p", "x/a": "a"})
	pc.run()
	r, err := pc.newTurn().Keep(context.Background(), "x", false)
	if err != nil || len(r.News) != 0 {
		t.Fatalf("%+v, %v", r, err)
	}
	pc.want("after the word", tree{"x/SKILL.md": "l"})
	kept := treeOf(t, filepath.Join(pc.root, "..", "kept"))
	if len(kept) != 1 {
		t.Fatalf("kept %d", len(kept))
	}
	for name := range kept {
		z, err := OpenZip(filepath.Join(pc.root, "..", "kept", name))
		if err != nil || !slices.Equal(z.List, listOf(t, tree{"SKILL.md": "p", "a": "a"})) || !strings.HasPrefix(name, "x-") {
			t.Errorf("%s: %v", name, err)
		}
		if err == nil {
			_ = z.Close()
		}
	}
}

// One too large to travel waits, is not packed again until it changes, and the
// others go.
func TestASkillTooLargeToTravel(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("it makes a file of 61 MB")
	}
	laptop, pc := two(t)
	noise := make([]byte, MaxZip+1<<20)
	r := rand.New(rand.NewPCG(1, 2))
	for i := range noise {
		noise[i] = byte(r.Uint32())
	}
	half := len(noise) / 2
	laptop.write(tree{"big/SKILL.md": "1", "big/a": string(noise[:half]), "big/b": string(noise[half:]), "x/SKILL.md": "x"})
	for i := range 2 {
		began := time.Now()
		out, _ := laptop.run()
		if out.Waits["big"] != tooLarge || (len(out.Sent) == 1) != (i == 0) {
			t.Errorf("%+v", out)
		}
		t.Logf("turn %d: %v", i, time.Since(began))
	}
	for p := range treeOf(t, laptop.root) {
		if p != zipPath("x") {
			t.Errorf("the root has %s", p)
		}
	}
	if err := os.Remove(filepath.Join(laptop.folder, "big", "b")); err != nil {
		t.Fatal(err)
	}
	if out, _ := laptop.run(); out.Sent["big"] != 2 {
		t.Errorf("%+v", out)
	}
	pc.run()
	if len(pc.has()) != 3 {
		t.Errorf("the pc has %d files", len(pc.has()))
	}
}

// A clone's zip that goes and comes back as it was is a clone's still.
func TestAClonedSkillThatComesBack(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	dir := clone(t, tree{"SKILL.md": "1", ".gitignore": "out/\n"})
	if err := os.Rename(dir, filepath.Join(laptop.folder, "v")); err != nil {
		t.Fatal(err)
	}
	laptop.write(tree{"y/SKILL.md": "y"})
	settleAll(1, laptop, pc)
	pc.delete("v")
	settleAll(2, pc)
	if _, err := pc.newTurn().Restore(context.Background(), "v"); err != nil {
		t.Fatal(err)
	}
	settleAll(1, pc)
	pc.write(tree{"v/out/a.mp4": "a render"})
	if out, _ := pc.run(); len(out.Sent) != 0 {
		t.Errorf("a render went: %+v", out)
	}
}
