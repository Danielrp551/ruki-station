package carried

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/link"
)

// claudeMD is where the group has the CLAUDE.md that every profile reads.
const claudeMD = "global/files/CLAUDE.md"

// stepOf is what a turn found of a path.
func stepOf(t *testing.T, r Result, path string) Step {
	t.Helper()
	i := slices.IndexFunc(r.Steps, func(s Step) bool { return s.Path == path })
	if i < 0 {
		t.Fatalf("nothing is said of %s: %+v", path, r.Steps)
	}
	return r.Steps[i]
}

// settle has the machines go on until nothing more is done.
func settled(boxes ...*box) {
	for range 3 {
		for _, b := range boxes {
			b.cycle()
			b.run(nil)
		}
	}
}

func two(t *testing.T) (laptop, pc *box) {
	w := newWorld(t)
	return w.box(), w.box()
}

func TestDecide(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		live, group, base string
		want              What
	}{
		{"", "", "", Nothing}, {"", "", "a", Forget}, {"a", "a", "a", Nothing}, {"a", "a", "", Remember}, {"a", "a", "b", Remember},
		{"", "a", "", Write}, {"a", "", "", Publish}, {"a", "b", "", Wait}, // a first look
		{"a", "b", "a", Write}, {"a", "", "a", Remove}, {"b", "a", "a", Publish}, {"", "a", "a", Drop},
		{"b", "c", "a", Wait}, {"", "b", "a", Write}, {"b", "", "a", Publish}, // a change over a deletion
	} {
		if got := decide(c.live, c.group, c.base); got != c.want {
			t.Errorf("%q, %q, %q: %d, want %d", c.live, c.group, c.base, got, c.want)
		}
	}
}

// A file goes where it was not, with its changes, and goes from both as it is
// deleted on one, a while after, with a copy on each.
func TestAFileGoesBothWays(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.set("CLAUDE.md", "one")
	laptop.set("agents/r.md", "an agent")
	settled(laptop, pc)
	if got := pc.live(); !maps.Equal(got, map[string]string{"CLAUDE.md": "one", "agents/r.md": "an agent"}) {
		t.Fatalf("%v", got)
	}
	pc.set("CLAUDE.md", "two")
	settled(pc, laptop)
	if got := laptop.live()["CLAUDE.md"]; got != "two" {
		t.Errorf("%q", got)
	}
	laptop.set("rules/a.md", "a rule")
	settled(laptop, pc)

	laptop.gone("CLAUDE.md")
	if s := stepOf(t, laptop.run(nil), "global/files/CLAUDE.md"); s.What != Later || s.Why != JustGone {
		t.Errorf("at once: %+v", s)
	}
	if s := stepOf(t, laptop.run(nil), "global/files/CLAUDE.md"); s.What != Drop || !s.Did {
		t.Errorf("in a while: %+v", s)
	}
	settled(laptop, pc)
	for _, b := range []*box{laptop, pc} {
		if _, there := b.live()["CLAUDE.md"]; there {
			t.Error("it is there still")
		}
		aside := slices.Collect(maps.Values(treeOf(t, filepath.Join(b.turn.Dir, "files-aside"))))
		if !slices.Contains(aside, "two") {
			t.Errorf("no copy is kept: %v", aside)
		}
	}
	told, err := pc.turn.Told()
	var kinds []Kind
	for _, n := range told.News {
		kinds = append(kinds, n.Kind)
	}
	if err != nil || !slices.Equal(kinds, []Kind{Came, Came, Came, Went}) {
		t.Errorf("the other machine is told %v, %v", kinds, err)
	}
	if r := laptop.run(nil); len(r.Steps) != 0 || r.Alike != 2 {
		t.Errorf("at rest: %+v", r)
	}
	// One that its editor takes away and writes again is never gone.
	pc.gone("rules/a.md")
	pc.run(nil)
	pc.set("rules/a.md", "a rule")
	if r := pc.run(nil); len(r.Steps) != 0 {
		t.Errorf("%+v", r.Steps)
	}
}

// What is put in the group's folder and is not sent yet, as when its scan holds it,
// is no reason to wait: changed again here it goes again, and deleted it goes from
// there, and from what the group has.
func TestWhatIsStillToBeSent(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	for _, n := range []string{"CLAUDE.md", "agents/r.md", "agents/s.md"} {
		laptop.set(n, "one")
	}
	settled(laptop, pc)
	const in = "profiles/default/files/agents/r.md"
	for _, text := range []string{"two", "three"} {
		laptop.set("agents/r.md", text)
		if s := stepOf(t, laptop.run(nil), in); s.What != Publish || !s.Did || treeOf(t, laptop.turn.Root)[in] != text {
			t.Errorf("%s: %+v", text, s)
		}
	}
	if r := laptop.run(nil); len(r.Steps) != 0 {
		t.Errorf("sent, and nothing more to do: %+v", r.Steps)
	}
	laptop.gone("agents/r.md")
	laptop.run(nil)
	if s := stepOf(t, laptop.run(nil), in); s.What != Drop || !s.Did {
		t.Errorf("deleted: %+v", s)
	}
	settled(laptop, pc)
	if len(pc.live()) != 2 || len(laptop.live()) != 2 {
		t.Errorf("%v, %v", laptop.live(), pc.live())
	}
}

// What the root lost, or had damaged, with nobody deleting it, is put back there,
// and nothing of it comes to any profile.
func TestTheRootLosesAFile(t *testing.T) {
	t.Parallel()
	for name, harm := range map[string]func(*testing.T, string){
		"gone":    remove,
		"damaged": func(t *testing.T, full string) { write(t, full, "\x00\x00\x00") },
		"emptied": func(t *testing.T, full string) { write(t, full, "") },
	} {
		laptop, pc := two(t)
		laptop.set("CLAUDE.md", "one")
		laptop.set("agents/r.md", "an agent")
		settled(laptop, pc)
		harm(t, filepath.Join(laptop.turn.Root, claudeMD))
		laptop.cycle()
		if s := stepOf(t, laptop.run(nil), "global/files/CLAUDE.md"); s.What != PutBack || !s.Did || s.Why != Lost {
			t.Errorf("%s: %+v", name, s)
		}
		settled(pc, laptop)
		for _, b := range []*box{laptop, pc} {
			if b.live()["CLAUDE.md"] != "one" || treeOf(t, b.turn.Root)["global/files/CLAUDE.md"] != "one" {
				t.Errorf("%s: %v, %v", name, b.live(), treeOf(t, b.turn.Root))
			}
		}
	}
}

// Two that changed one file in the same while, of which one was kept whole: the
// other waits on its machine, is never written over unasked, and its copy in the
// group never comes to a profile. The answer is good for both.
func TestTwoChangeOneFile(t *testing.T) {
	t.Parallel()
	for name, a := range map[string]Answer{"mine": TakeMine, "group": TakeGroup} {
		laptop, pc := two(t)
		laptop.set("keybindings.json", "{}")
		settled(laptop, pc)
		laptop.set("keybindings.json", `{"a":1}`)
		pc.set("keybindings.json", `{"a":2}`)
		laptop.run(nil)
		pc.run(nil)
		for range 2 {
			laptop.cycle()
			pc.cycle()
		}
		loser, winner, theirs, ours := laptop, pc, `{"a":2}`, `{"a":1}`
		if laptop.heads["profiles/default/files/keybindings.json"] == ours {
			loser, winner, theirs, ours = pc, laptop, ours, theirs
		}
		winner.run(nil)
		s := stepOf(t, loser.run(nil), "profiles/default/files/keybindings.json")
		if s.What != Wait || s.Why != Both || s.Beside != 1 || loser.live()["keybindings.json"] != ours {
			t.Errorf("%s: %+v; %v", name, s, loser.live())
		}
		if len(loser.live()) != 1 || len(winner.live()) != 1 {
			t.Errorf("%s: a copy came: %v, %v", name, loser.live(), winner.live())
		}
		loser.run(map[string]Answer{s.Code: a})
		settled(loser, winner)
		want := map[Answer]string{TakeMine: ours, TakeGroup: theirs}[a]
		for _, b := range []*box{loser, winner} {
			if got := b.live(); !maps.Equal(got, map[string]string{"keybindings.json": want}) {
				t.Errorf("%s: %v, want %s", name, got, want)
			}
			if r := b.run(nil); len(r.Steps) != 0 {
				t.Errorf("%s: not at rest: %+v", name, r.Steps)
			}
			if got := treeOf(t, b.turn.Root); len(got) != 1 {
				t.Errorf("%s: the copy is there still: %v", name, got)
			}
		}
	}
}

// With the copy of it deleted by hand, what another's change was kept over waits
// all the same.
func TestTheCopyDeletedByHand(t *testing.T) {
	t.Parallel()
	const in = "profiles/default/files/keybindings.json"
	laptop, pc := two(t)
	laptop.set("keybindings.json", "{}")
	laptop.set("CLAUDE.md", "one")
	settled(laptop, pc)
	laptop.set("keybindings.json", `{"a":1}`)
	pc.set("keybindings.json", `{"a":2}`)
	laptop.run(nil)
	pc.run(nil)
	for range 2 {
		laptop.cycle()
		pc.cycle()
	}
	loser, ours := laptop, `{"a":1}`
	if laptop.heads[in] == ours {
		loser, ours = pc, `{"a":2}`
	}
	for p := range treeOf(t, loser.turn.Root) {
		if strings.Contains(p, ".conflict-") {
			remove(t, filepath.Join(loser.turn.Root, p))
		}
	}
	loser.cycle()
	if s := stepOf(t, loser.run(nil), in); s.What != Wait || s.Why != Both || s.Beside != 0 || loser.live()["keybindings.json"] != ours {
		t.Errorf("%+v; %v", s, loser.live())
	}
}

// Both texts in one, as the group joins two changes of the same lines, never come
// to a profile; an example of it in a text does.
func TestMarkersWait(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.set("CLAUDE.md", "one")
	settled(laptop, pc)
	for name, text := range map[string]string{"plain": "", "with a mark of its order": "\ufeff"} {
		write(t, filepath.Join(laptop.turn.Root, claudeMD), text+"<<<<<<< content 1a2b3c4d\na\n=======\nb\n>>>>>>> content 5e6f7a8b\n"+name)
		laptop.cycle()
		if s := stepOf(t, laptop.run(nil), "global/files/CLAUDE.md"); s.What != Wait || s.Why != InConflict || laptop.live()["CLAUDE.md"] != "one" {
			t.Errorf("%s: %+v", name, s)
		}
	}
	s := stepOf(t, laptop.run(nil), "global/files/CLAUDE.md")
	if _, err := laptop.turn.Run(ctx, Options{Take: map[string]Answer{s.Code: TakeGroup}}); !errors.Is(err, ErrMarks) || laptop.live()["CLAUDE.md"] != "one" {
		t.Errorf("both texts were written: %v", err)
	}
	laptop.run(map[string]Answer{s.Code: TakeMine})
	laptop.set("agents/merge.md", "<<<<<<< HEAD\na\n=======\nb\n>>>>>>> other\n")
	settled(laptop, pc)
	if got := pc.live(); got["CLAUDE.md"] != "one" || got["agents/merge.md"] == "" {
		t.Errorf("%v", got)
	}
}

// Too many gone at once wait, each until it is answered, and so does the only one;
// the same of what the group would take away here.
func TestManyGoneWait(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	names := []string{"CLAUDE.md", "rules/a.md", "agents/r.md", "agents/s.md"}
	for _, n := range names {
		laptop.set(n, n)
	}
	settled(laptop, pc)
	for _, n := range names[:3] {
		laptop.gone(n)
	}
	laptop.run(nil)
	ws := waiting(laptop.run(nil))
	if len(ws) != 3 || ws[0].Why != ManyGone {
		t.Fatalf("%+v", ws)
	}
	// Answered for one, the others are no fewer.
	laptop.run(map[string]Answer{ws[0].Code: TakeMine})
	settled(laptop, pc)
	if ws := waiting(laptop.run(nil)); len(ws) != 2 || len(pc.live()) != 3 {
		t.Errorf("%+v; the other machine has %v", ws, pc.live())
	}
	for _, s := range waiting(laptop.run(nil)) {
		laptop.run(map[string]Answer{s.Code: TakeGroup})
	}
	settled(laptop, pc)
	if len(laptop.live()) != 3 || len(pc.live()) != 3 {
		t.Errorf("%v, %v", laptop.live(), pc.live())
	}

	only, other := two(t)
	only.set("CLAUDE.md", "one")
	settled(only, other)
	only.gone("CLAUDE.md")
	only.run(nil)
	if ws := waiting(only.run(nil)); len(ws) != 1 || ws[0].Why != ManyGone {
		t.Errorf("the only one: %+v", ws)
	}
	only.run(map[string]Answer{waiting(only.run(nil))[0].Code: TakeMine})
	only.cycle()
	only.run(nil)
	other.cycle()
	s := stepOf(t, other.run(nil), "global/files/CLAUDE.md")
	if s.What != Wait || s.Why != ManyWent || other.live()["CLAUDE.md"] != "one" {
		t.Errorf("the only one there: %+v", s)
	}
	other.run(map[string]Answer{s.Code: TakeGroup})
	if len(other.live()) != 0 {
		t.Errorf("%v", other.live())
	}
}

// A profile's folder that is not there, or cannot be listed, deletes nothing.
func TestAProfileThatIsNotThere(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.set("CLAUDE.md", "one")
	settled(laptop, pc)
	if err := os.Rename(laptop.turn.Folder, laptop.turn.Folder+"-away"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		laptop.clock = laptop.clock.Add(time.Hour)
		if _, err := laptop.turn.Run(ctx, Options{}); !errors.Is(err, ErrFolder) {
			t.Errorf("%v", err)
		}
		laptop.cycle()
	}
	settled(pc)
	if pc.live()["CLAUDE.md"] != "one" {
		t.Error("it was deleted elsewhere")
	}
}

// What looks like a secret goes at a word alone, and what the group would hold
// never does. What is no text is not carried, and one that comes to be empty, or
// none, waits.
func TestWhatDoesNotGo(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.set("CLAUDE.md", "password: x")
	laptop.set("agents/credentials.md", "an agent")
	laptop.set("agents/logo.png", "\x89PNG\x00")
	laptop.set("agents/.hidden.md", "x")
	laptop.set("agents/draft.md~", "x")
	r := laptop.run(nil)
	secret, refused, odd := stepOf(t, r, "global/files/CLAUDE.md"), stepOf(t, r, "profiles/default/files/agents/credentials.md"), stepOf(t, r, "profiles/default/files/agents/logo.png")
	if secret.Why != Secret || refused.Why != Refused || odd.What != Leave || odd.Why != NoText || len(r.Steps) != 3 {
		t.Errorf("%+v", r.Steps)
	}
	if _, err := laptop.turn.Run(ctx, Options{Take: map[string]Answer{refused.Code: TakeMine}}); !errors.Is(err, ErrNotMine) {
		t.Errorf("%v", err)
	}
	if _, err := laptop.turn.Run(ctx, Options{Take: map[string]Answer{"00000000": TakeMine}}); !errors.Is(err, ErrTake) {
		t.Errorf("%v", err)
	}
	laptop.run(map[string]Answer{secret.Code: TakeMine, refused.Code: TakeApart})
	settled(laptop, pc)
	if got := pc.live(); !maps.Equal(got, map[string]string{"CLAUDE.md": "password: x"}) {
		t.Errorf("%v", got)
	}
	if s := stepOf(t, laptop.run(nil), "profiles/default/files/agents/credentials.md"); s.What != Leave || s.Why != KeptApart {
		t.Errorf("each its own: %+v", s)
	}
	for name, text := range map[string]string{"zeros": "\x00\x00", "empty": ""} {
		laptop.set("CLAUDE.md", text)
		if s := stepOf(t, laptop.run(nil), "global/files/CLAUDE.md"); s.What != Wait || s.Why != Damaged {
			t.Errorf("%s: %+v", name, s)
		}
	}
	s := stepOf(t, laptop.run(nil), "global/files/CLAUDE.md")
	laptop.run(map[string]Answer{s.Code: TakeGroup})
	settled(laptop, pc)
	if laptop.live()["CLAUDE.md"] != "password: x" || pc.live()["CLAUDE.md"] != "password: x" {
		t.Errorf("%v, %v", laptop.live(), pc.live())
	}
}

// A machine that asks first holds what comes and may have programs run, and no
// answer deletes on the others what it never had.
func TestWhatComesAndRunsWaits(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	pc.turn.Hold = true
	laptop.set("agents/a.md", "---\nname: a\nhooks:\n  Stop: []\n---\nx")
	laptop.set("agents/b.md", "---\nname: b\npermissionMode: bypassPermissions\n---\nx")
	laptop.set("commands/c.md", "!`rm x`")
	laptop.set("agents/plain.md", "---\nname: p\ntools: Read\n---\nx")
	settled(laptop, pc)
	if got := slices.Sorted(maps.Keys(pc.live())); !slices.Equal(got, []string{"agents/plain.md"}) {
		t.Errorf("%v", got)
	}
	ws := waiting(pc.run(nil))
	if len(ws) != 3 || ws[0].Why != Arrived || !ws[0].Runs {
		t.Fatalf("%+v", ws)
	}
	if _, err := pc.turn.Run(ctx, Options{Take: map[string]Answer{ws[0].Code: TakeMine}}); !errors.Is(err, ErrNotMine) {
		t.Errorf("%v", err)
	}
	pc.run(map[string]Answer{ws[0].Code: TakeGroup, ws[1].Code: TakeApart})
	settled(laptop, pc)
	if len(pc.live()) != 2 || len(laptop.live()) != 4 || len(waiting(pc.run(nil))) != 1 {
		t.Errorf("%v, %v", pc.live(), laptop.live())
	}
}

// What is a link, or below one, is neither sent, written nor taken for gone, and
// names that differ in their capitals are one file.
func TestLinksAndCapitals(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.set("agents/r.md", "an agent")
	laptop.set("CLAUDE.md", "one")
	settled(laptop, pc)
	elsewhere := t.TempDir()
	write(t, filepath.Join(elsewhere, "other.md"), "another's")
	if err := os.RemoveAll(filepath.Join(pc.turn.Folder, "agents")); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(pc.turn.Folder, "agents"), elsewhere); err != nil {
		t.Fatal(err)
	}
	laptop.set("agents/r.md", "changed")
	settled(laptop, pc, laptop)
	if got := treeOf(t, elsewhere); !maps.Equal(got, map[string]string{"other.md": "another's"}) || len(laptop.live()) != 2 {
		t.Errorf("%v, %v", got, laptop.live())
	}
	if s := stepOf(t, pc.run(nil), "profiles/default/files/agents/r.md"); s.What != Leave || s.Why != Link {
		t.Errorf("%+v", s)
	}
	if err := os.Rename(filepath.Join(laptop.turn.Folder, "agents", "r.md"), filepath.Join(laptop.turn.Folder, "agents", "R.md")); err != nil {
		t.Fatal(err)
	}
	if r := laptop.run(nil); len(r.Steps) != 0 {
		t.Errorf("one spelt otherwise: %+v", r.Steps)
	}
}

// What nobody said yes to is not done, what is being written waits, and what is
// said no to is forgotten.
func TestTheYes(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.set("CLAUDE.md", "one")
	if _, err := laptop.turn.Run(ctx, Options{}); !errors.Is(err, ErrNever) {
		t.Errorf("%v", err)
	}
	if r, err := laptop.turn.Preview(ctx); err != nil || len(r.Steps) != 1 || r.Steps[0].What != Publish {
		t.Errorf("%+v, %v", r, err)
	}
	if told, err := laptop.turn.Told(); err != nil || !told.Yes.IsZero() {
		t.Errorf("a preview is a yes: %+v, %v", told, err)
	}
	now := time.Now()
	laptop.turn.Now = func() time.Time { return now }
	if r, err := laptop.turn.Run(ctx, Options{Yes: true}); err != nil || len(r.Steps) != 1 || r.Steps[0].Why != BeingWritten {
		t.Errorf("%+v, %v", r, err)
	}
	laptop.turn.Now = func() time.Time { return laptop.clock }
	settled(laptop, pc)
	if was, err := pc.turn.Stop(); !was || err != nil {
		t.Errorf("%v, %v", was, err)
	}
	if was, err := pc.turn.Stop(); was || err != nil {
		t.Errorf("again: %v, %v", was, err)
	}
	if _, err := pc.turn.Run(ctx, Options{}); !errors.Is(err, ErrNever) || pc.live()["CLAUDE.md"] != "one" {
		t.Errorf("%v", err)
	}
	l, err := laptop.turn.lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.turn.Run(ctx, Options{}); !errors.Is(err, ErrBusy) {
		t.Errorf("two at once: %v", err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	write(t, laptop.turn.statePath(), "{")
	if _, err := laptop.turn.Run(ctx, Options{}); !errors.Is(err, ErrState) {
		t.Errorf("%v", err)
	}
}

// What the owner wrote last is never written over with what it was before, when the
// root loses it before a cycle sends it: the turn or the cycle puts back what the
// group has, and theirs goes again.
func TestALossBeforeItIsSent(t *testing.T) {
	t.Parallel()
	const in = "global/files/CLAUDE.md"
	for name, harm := range map[string]func(string){
		"gone":    func(full string) { remove(t, full) },
		"damaged": func(full string) { write(t, full, "\x00\x00") },
	} {
		for _, byTheCycle := range []bool{false, true} {
			laptop, pc := two(t)
			laptop.set("CLAUDE.md", "before")
			laptop.set("agents/r.md", "an agent")
			settled(laptop, pc)
			laptop.set("CLAUDE.md", "after")
			laptop.run(nil)
			harm(filepath.Join(laptop.turn.Root, in))
			laptop.cycle()
			if byTheCycle {
				if err := laptop.turn.Mend(ctx, []string{in, "shared/settings.json"}); err != nil || treeOf(t, laptop.turn.Root)[in] != "before" {
					t.Errorf("%s: %v, %q", name, err, treeOf(t, laptop.turn.Root)[in])
				}
			}
			for range 4 {
				laptop.run(nil)
				if got := laptop.live()["CLAUDE.md"]; got != "after" {
					t.Fatalf("%s, by the cycle %v: it is %q again", name, byTheCycle, got)
				}
			}
			settled(laptop, pc)
			if laptop.live()["CLAUDE.md"] != "after" || pc.live()["CLAUDE.md"] != "after" {
				t.Errorf("%s: %v, %v", name, laptop.live(), pc.live())
			}
		}
	}
	// One that the group never had goes again too.
	laptop, pc := two(t)
	laptop.set("CLAUDE.md", "new")
	laptop.run(nil)
	write(t, filepath.Join(laptop.turn.Root, in), "\x00")
	settled(laptop, pc)
	if pc.live()["CLAUDE.md"] != "new" {
		t.Errorf("%v", pc.live())
	}
}

// Where nobody said yes the cycle puts back what its root lost, and leaves what a
// person changed there.
func TestMendWithNoYes(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.set("CLAUDE.md", "one")
	laptop.set("agents/r.md", "an agent")
	settled(laptop)
	pc.cycle()
	const file, agent = "global/files/CLAUDE.md", "profiles/default/files/agents/r.md"
	remove(t, filepath.Join(pc.turn.Root, file))
	write(t, filepath.Join(pc.turn.Root, agent), "a person's")
	if err := pc.turn.Mend(ctx, []string{file, agent}); err != nil {
		t.Fatal(err)
	}
	if got := treeOf(t, pc.turn.Root); got[file] != "one" || got[agent] != "a person's" || len(pc.live()) != 0 {
		t.Errorf("%v; the profile has %v", got, pc.live())
	}
}

// What is passed over on a disk is passed over in what the group says too: a turn
// with one of those ends whole.
func TestDotFilesOfTheGroup(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.set("CLAUDE.md", "one")
	laptop.cycle()
	write(t, filepath.Join(laptop.turn.Root, "global", "files", "rules", ".gitkeep"), "x")
	settled(laptop, pc)
	for _, b := range []*box{laptop, pc} {
		if r := b.run(nil); len(r.Steps) != 0 {
			t.Errorf("%+v", r.Steps)
		}
		if told, err := b.turn.Told(); err != nil || told.Ended.IsZero() {
			t.Errorf("it never ended whole: %+v, %v", told, err)
		}
	}
	if len(pc.live()) != 1 {
		t.Errorf("%v", pc.live())
	}
}

// Each its own, until another word: whatever is written on either side since.
func TestApartLasts(t *testing.T) {
	t.Parallel()
	const in = "global/files/CLAUDE.md"
	laptop, pc := two(t)
	laptop.set("agents/r.md", "an agent")
	laptop.set("CLAUDE.md", "password: x")
	pc.set("CLAUDE.md", "the PC's")
	pc.run(nil)
	settled(pc, laptop)
	s := stepOf(t, laptop.run(nil), in)
	if s.What != Wait {
		t.Fatalf("%+v", s)
	}
	laptop.run(map[string]Answer{s.Code: TakeApart})
	for n, text := range []string{"no secret now", "nor now"} {
		laptop.set("CLAUDE.md", text)
		pc.set("CLAUDE.md", text+" on the PC")
		settled(laptop, pc)
		if s := stepOf(t, laptop.run(nil), in); s.What != Leave || s.Why != KeptApart || !s.Takes() || laptop.live()["CLAUDE.md"] != text || pc.live()["CLAUDE.md"] != text+" on the PC" {
			t.Errorf("%d: %+v; %v, %v", n, s, laptop.live(), pc.live())
		}
	}
	// And the other word ends it, for good.
	laptop.run(map[string]Answer{stepOf(t, laptop.run(nil), in).Code: TakeGroup})
	pc.set("CLAUDE.md", "both")
	settled(pc, laptop)
	if laptop.live()["CLAUDE.md"] != "both" {
		t.Errorf("%v", laptop.live())
	}
	// Deleted here, apart: what the other machine writes does not bring it back.
	laptop.set("agents/s.md", "another")
	settled(laptop, pc)
	for _, n := range []string{"agents/r.md", "agents/s.md", "CLAUDE.md"} {
		pc.gone(n)
	}
	pc.run(nil)
	take := map[string]Answer{}
	for _, s := range waiting(pc.run(nil)) {
		take[s.Code] = TakeApart
	}
	pc.run(take)
	laptop.set("agents/r.md", "changed")
	settled(laptop, pc)
	if len(take) != 3 || len(pc.live()) != 0 || len(laptop.live()) != 3 {
		t.Errorf("%d; %v, %v", len(take), pc.live(), laptop.live())
	}
}

// Another version beside a file that is alike goes at a word, with a copy kept.
func TestACopyIsLetGo(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.set("CLAUDE.md", "one")
	settled(laptop, pc)
	beside := filepath.Join(laptop.turn.Root, "global", "files", "CLAUDE.conflict-1a2b3c4d.md")
	write(t, beside, "the other")
	settled(laptop, pc)
	s := stepOf(t, laptop.run(nil), "global/files/CLAUDE.md")
	if s.What != Leave || s.Why != Copy || !s.Takes() {
		t.Fatalf("%+v", s)
	}
	laptop.run(map[string]Answer{s.Code: TakeGroup})
	settled(laptop, pc)
	for _, b := range []*box{laptop, pc} {
		if got := treeOf(t, b.turn.Root); len(got) != 1 || b.live()["CLAUDE.md"] != "one" {
			t.Errorf("%v, %v", got, b.live())
		}
	}
	if aside := slices.Collect(maps.Values(treeOf(t, filepath.Join(laptop.turn.Dir, "files-aside")))); !slices.Equal(aside, []string{"the other"}) {
		t.Errorf("%v", aside)
	}
}
