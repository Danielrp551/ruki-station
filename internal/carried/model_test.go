package carried

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

var ctx = context.Background()

// world is a group of machines with a fake of the engine, which says of each path
// what the real one does of a file that it merges whole. (The real one is in
// station's tests.)
type world struct {
	t     *testing.T
	clock time.Time
	heads map[string]string // what the group has, "" for a deletion
	ever  map[string]bool   // what a version of a path ever held
	lost  map[string]bool   // "path content" that another was kept over
}

// box is one machine.
type box struct {
	*world
	turn  Turn
	taken map[string]string // what it took of each path, "" for a deletion
	cut   int               // the step that its turn is cut at, 0 for none
}

func newWorld(t *testing.T) *world {
	return &world{t: t, clock: time.Now().Add(time.Hour), heads: map[string]string{}, ever: map[string]bool{}, lost: map[string]bool{}}
}

func (w *world) box() *box {
	w.t.Helper()
	dir := w.t.TempDir()
	b := &box{world: w, taken: map[string]string{}}
	b.turn = Turn{
		Folder: filepath.Join(dir, ".claude"), Root: filepath.Join(dir, "root"), Dir: filepath.Join(dir, "applied"),
		Places: []Place{{Global, []string{"CLAUDE.md", "rules"}}, {Own("default"), []string{"agents", "commands", "keybindings.json"}}},
		Group:  b, Locked: func(_ context.Context, do func() error) error { return do() },
		Now:    func() time.Time { return w.clock },
		Secret: func(text string) bool { return strings.Contains(text, "password:") },
		Holds: func(path string, _ []byte) (string, error) {
			if strings.Contains(path, "credentials") {
				return "its name", nil
			}
			return "", nil
		},
	}
	for _, d := range []string{b.turn.Folder, b.turn.Root} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			w.t.Fatal(err)
		}
	}
	return b
}

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func (b *box) Stands(folder string, disk map[string]string, known map[string]reconcile.Known) (map[string]reconcile.Stand, error) {
	out := map[string]reconcile.Stand{}
	for p := range disk {
		out[p] = reconcile.Stand{}
	}
	for p, v := range b.taken {
		if !strings.HasPrefix(p, folder+"/") {
			continue
		}
		hash, there := disk[p]
		if v == "" {
			out[p] = reconcile.Stand{Taken: reconcile.TakenGone, Settled: !there}
			continue
		}
		k := known[p]
		out[p] = reconcile.Stand{Taken: reconcile.TakenFile, Settled: hash == sum(v), Deleting: slices.Contains(k.Deleting, sum(v)), Overruled: k.Alike != sum(v) && b.lost[p+" "+k.Alike]}
	}
	return out, nil
}

func (b *box) PutBack(_ context.Context, p string) error {
	if b.taken[p] == "" {
		return errors.New("the group has none")
	}
	write(b.t, filepath.Join(b.turn.Root, p), b.taken[p])
	return nil
}

func write(t *testing.T, full, text string) {
	t.Helper()
	full = filepath.FromSlash(full)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, full string) {
	t.Helper()
	if err := os.Remove(filepath.FromSlash(full)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

func treeOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) || err == nil && d.IsDir() {
			return nil
		}
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = string(data)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// live are the files of the profile, and at sets or takes away one of them.
func (b *box) live() map[string]string { return treeOf(b.t, b.turn.Folder) }

func (b *box) set(rel, text string) {
	b.t.Helper()
	write(b.t, filepath.Join(b.turn.Folder, rel), text)
}

func (b *box) gone(rel string) { b.t.Helper(); remove(b.t, filepath.Join(b.turn.Folder, rel)) }

// cycle is one of the engine's: what changed in the root is published, where it is
// this program's doing, what changed elsewhere comes, and of two contents made
// apart one is kept and the other put beside it.
func (b *box) cycle() {
	b.t.Helper()
	b.clock = b.clock.Add(5 * time.Minute)
	of := func(string) string { return b.turn.Dir }
	deletes, puts := Deletes(of), Puts(b.turn.Root, of)
	disk := treeOf(b.t, b.turn.Root)
	paths := map[string]bool{}
	for _, m := range []map[string]string{disk, b.taken, b.heads} {
		for p := range m {
			paths[p] = true
		}
	}
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		was, had := b.taken[p]
		now, there := disk[p]
		head, known := b.heads[p]
		theirs := known && (!had || head != was)
		changed := there && (!had || now != was) && puts(p)
		dropped := !there && was != "" && deletes(p, func(s [sha256.Size]byte) bool { return hex.EncodeToString(s[:]) == sum(was) })
		take := func(v string) {
			b.heads[p], b.taken[p] = v, v
			b.ever[v] = true
			if v == "" {
				remove(b.t, filepath.Join(b.turn.Root, p))
			} else if now != v {
				write(b.t, filepath.Join(b.turn.Root, p), v)
			}
		}
		switch {
		case changed && theirs && head != "" && head != now:
			win, lose := head, now
			if sum(now) < sum(head) {
				win, lose = now, head
			}
			b.lost[p+" "+sum(lose)] = true
			b.ever[lose] = true
			c := workspace.CopyName(p, sum(lose))
			b.heads[c], b.taken[c] = lose, lose
			write(b.t, filepath.Join(b.turn.Root, c), lose)
			take(win)
		case changed:
			take(now)
		case theirs && (there || was == "" || dropped): // a change over a deletion wins
			take(head)
		case dropped:
			take("")
		}
	}
}

// run is a turn, with the answers, or cut.
func (b *box) run(take map[string]Answer) Result {
	b.t.Helper()
	b.clock = b.clock.Add(2 * time.Minute)
	t, n := b.turn, 0
	stopped := errors.New("stopped")
	t.at = func(string) error {
		if n++; n == b.cut {
			return stopped
		}
		return nil
	}
	r, err := t.Run(ctx, Options{Yes: true, Take: take})
	b.cut = 0
	if err != nil && !errors.Is(err, stopped) {
		b.t.Fatal(err)
	}
	for _, s := range r.Steps {
		if s.Err != nil {
			b.t.Errorf("%s: %v", s.Path, s.Err)
		}
	}
	return r
}

// seeds are those that RUKI_MODEL_SEEDS names, as 0-99, or a few.
func seeds(t *testing.T) []uint64 {
	t.Helper()
	from, to := uint64(0), uint64(11)
	if is := os.Getenv("RUKI_MODEL_SEEDS"); is != "" {
		if _, err := fmt.Sscanf(is, "%d-%d", &from, &to); err != nil {
			t.Fatal(err)
		}
	}
	var out []uint64
	for s := from; s <= to; s++ {
		out = append(out, s)
	}
	return out
}

func waiting(r Result) []Step {
	return slices.DeleteFunc(slices.Clone(r.Steps), func(s Step) bool { return s.What != Wait })
}

// Two machines, whatever is written, deleted, lost and cut, and whatever the
// answers: in the end both have the same, what nobody deleted is there, and no
// text that a person wrote was lost.
func TestWhateverHappensNothingIsLost(t *testing.T) {
	t.Parallel()
	for _, seed := range seeds(t) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(seed, 61))
			w := newWorld(t)
			boxes := []*box{w.box(), w.box()}
			names := []string{"CLAUDE.md", "rules/a.md", "agents/r.md", "keybindings.json"}
			wrote, deleted := map[string]string{}, map[string]bool{}
			// last is which text of each file a person wrote last on each machine, and
			// asked the files that an answer was given for, on any.
			last, asked := []map[string]int{{}, {}}, map[string]bool{}
			var did []string
			note := func(i int, format string, a ...any) {
				did = append(did, fmt.Sprintf("%d %s", i, fmt.Sprintf(format, a...)))
			}
			for n := range 70 {
				i := r.IntN(2)
				b, name := boxes[i], names[r.IntN(len(names))]
				switch k := r.IntN(20); {
				case k < 4:
					text := fmt.Sprintf("%s, text %d of %d", name, n, i)
					wrote[text] = name
					b.set(name, text)
					last[i][name] = n
					note(i, "writes %s: %d", name, n)
				case k < 5:
					if _, there := b.live()[name]; there {
						b.gone(name)
						deleted[name] = true
						note(i, "deletes %s", name)
					}
				case k < 6: // something takes a file of the root away, or zeros it
					for p := range treeOf(t, b.turn.Root) {
						if r.IntN(2) == 0 {
							remove(t, filepath.Join(b.turn.Root, p))
						} else {
							write(t, filepath.Join(b.turn.Root, p), "\x00\x00\x00")
						}
						note(i, "the root loses %s", p)
						break
					}
				case k < 12:
					b.cycle()
					note(i, "cycle")
				case k < 14:
					b.cut = 1 + r.IntN(6)
					note(i, "turn, cut at %d", b.cut)
					b.run(nil)
				default:
					res := b.run(nil)
					note(i, "turn")
					if ws := waiting(res); len(ws) > 0 && r.IntN(2) == 0 {
						s := ws[r.IntN(len(ws))]
						a := TakeGroup
						if s.Here && r.IntN(2) == 0 {
							a = TakeMine
						}
						if a == TakeGroup && !s.There || s.Why == ManyGone && a == TakeMine {
							deleted[s.Rel] = true
						}
						asked[s.Rel] = true
						note(i, "answers %s (%s): %d", s.Path, s.Why, a)
						b.run(map[string]Answer{s.Code: a})
					}
				}
				// Nobody's earlier text of one machine takes the place of a later one there.
				for rel, text := range b.live() {
					var of, by int
					if _, err := fmt.Sscanf(strings.TrimPrefix(text, rel+", "), "text %d of %d", &of, &by); err == nil && by == i && of < last[i][rel] && !asked[rel] {
						t.Fatalf("%s of %d is text %d again, after %d:\n%s", rel, i, of, last[i][rel], strings.Join(did, "\n"))
					}
				}
			}
			// All comes to rest, with the group's side for what waits.
			for round, still := 0, 0; ; round++ {
				quiet := true
				for i, b := range boxes {
					b.cycle()
					res := b.run(nil)
					take := map[string]Answer{}
					for _, s := range waiting(res) {
						take[s.Code] = TakeGroup
						if !s.There {
							take[s.Code] = TakeMine // what one still has is no loss
						}
						note(i, "at the end, %s (%s): %d", s.Path, s.Why, take[s.Code])
					}
					if len(take) > 0 {
						b.run(take)
					}
					quiet = quiet && !slices.ContainsFunc(res.Steps, func(s Step) bool { return s.What != Leave })
				}
				if still++; !quiet {
					still = 0
				}
				if still == 3 { // what one sent is in the other by now
					break
				}
				if round > 15 {
					t.Fatalf("it never comes to rest:\n%s", strings.Join(did, "\n"))
				}
			}
			bad := func(format string, a ...any) { t.Errorf(format+"\n%s", append(a, strings.Join(did, "\n"))...) }
			one, two := boxes[0].live(), boxes[1].live()
			if !maps.Equal(one, two) {
				bad("not the same: %v and %v", one, two)
			}
			kept := map[string]bool{}
			for _, b := range boxes {
				for _, text := range treeOf(t, filepath.Join(b.turn.Dir, "files-aside")) {
					kept[text] = true
				}
			}
			written := map[string]bool{}
			for text, name := range wrote {
				written[name] = true
				_ = text
			}
			for name := range written {
				if _, there := one[name]; !there && !deleted[name] {
					bad("%s is gone, and nobody deleted it", name)
				}
			}
			// What the engine wrote over was in a version, or is aside.
			for _, text := range one {
				if strings.Contains(text, "\x00") {
					bad("zeros came to a profile")
				}
			}
			for p := range one {
				if _, is := workspace.CopyOf(p); is {
					bad("%s came to a profile", p)
				}
			}
			for text := range kept {
				if !w.ever[text] && wrote[text] == "" && !strings.Contains(text, "\x00") {
					bad("kept aside, and nobody's: %q", text)
				}
			}
		})
	}
}

// Nothing that a person wrote is written over or taken away with no copy of it in
// the group or aside, whatever the turn finds.
func TestWhatIsWrittenOverIsKept(t *testing.T) {
	t.Parallel()
	for seed := range uint64(8) {
		r := rand.New(rand.NewPCG(seed, 7))
		w := newWorld(t)
		boxes := []*box{w.box(), w.box()}
		for n := range 40 {
			b, name := boxes[r.IntN(2)], []string{"CLAUDE.md", "agents/r.md"}[r.IntN(2)]
			switch r.IntN(4) {
			case 0:
				b.set(name, fmt.Sprintf("%s %d", name, n))
			case 1:
				b.cycle()
			default:
				before := b.live()
				res := b.run(nil)
				if ws := waiting(res); len(ws) > 0 {
					b.run(map[string]Answer{ws[0].Code: TakeGroup})
				}
				after, aside := b.live(), map[string]bool{}
				for _, text := range treeOf(t, filepath.Join(b.turn.Dir, "files-aside")) {
					aside[text] = true
				}
				for p, text := range before {
					if after[p] != text && !aside[text] {
						t.Fatalf("seed %d: %s held %q, which is nowhere now", seed, p, text)
					}
				}
			}
		}
	}
}
