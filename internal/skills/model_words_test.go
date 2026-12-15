package skills

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/link"
)

const heldText = "-----BEGIN PRIVATE KEY-----"

// keptHashes are the hashes of every file that a zip of the group ever held, or
// one of those kept for the owner.
func (m *model) keptHashes(b *box) map[string]bool {
	out := b.published()
	dir := filepath.Join(b.root, "..", "kept")
	des, _ := os.ReadDir(dir)
	for _, d := range des {
		z, err := zip.OpenReader(filepath.Join(dir, d.Name()))
		if err != nil {
			continue
		}
		for _, e := range z.File {
			if r, err := e.Open(); err == nil {
				data, _ := io.ReadAll(r)
				out[hashOf(string(data))] = true
				_ = r.Close()
			}
		}
		_ = z.Close()
	}
	return out
}

// guarded runs do, perhaps cut, and checks that no content was lost: what is gone
// from the skills folder is in a version, in a zip kept, or behind the junction
// that was there.
func (m *model) guarded(b *box, what string, cuts bool, do func(*Turn) error) {
	before := map[string]tree{}
	for i := range 5 {
		name := string(rune('a' + i))
		before[name] = m.travels(b, name)
	}
	t := b.newTurn()
	if cuts && m.r.IntN(4) == 0 {
		left := m.r.IntN(12)
		t.step = func() {
			if left--; left < 0 {
				panic(cut{})
			}
		}
	}
	ended := func() (ended bool) {
		defer func() {
			if e := recover(); e != nil {
				if _, ok := e.(cut); !ok {
					panic(e)
				}
				m.say("%s is cut, in %s", b.name, what)
			}
		}()
		err := do(t)
		if err != nil && !errors.Is(err, ErrNoFolder) && !errors.Is(err, ErrWord) && !atomicfile.InUse(err) {
			m.say("%s, in %v: %v", b.name, what, err)
		}
		return true
	}()
	if !ended {
		for _, d := range []string{b.folder, m.storeOf(b)} {
			_ = filepath.WalkDir(d, func(p string, _ os.DirEntry, _ error) error {
				if strings.HasPrefix(filepath.Base(p), ".tmp-") {
					_ = os.Remove(p)
				}
				return nil
			})
		}
	}
	b.read()
	has := m.keptHashes(b)
	now := treeOf(m.T, m.storeOf(b))
	for name, was := range before {
		n := m.travels(b, name)
		for p, s := range was {
			if n[p] == s || has[hashOf(s)] {
				continue
			}
			if now[name+"/"+p] == s { // still behind where the junction led
				continue
			}
			m.Errorf("%s: %s/%s of %s, which no version holds, is gone: %q", what, name, p, b.name, s)
		}
	}
}

// storeOf is where the junctions of b lead.
func (m *model) storeOf(b *box) string { return filepath.Join(m.store, b.name) }

// kind makes the place of a skill another kind: a folder a junction to its like,
// or a junction a folder.
func (m *model) kind(b *box) {
	name := string(rune('a' + m.r.IntN(5)))
	dir := filepath.Join(b.folder, name)
	if _, err := os.Lstat(dir); err != nil {
		return
	}
	store := filepath.Join(m.storeOf(b), name)
	if _, linked := link.Read(dir); linked {
		// a folder in its place, with the same
		files := m.travels(b, name)
		_ = os.Remove(dir)
		files.in(m.T, dir)
		m.say("%s makes %s a folder", b.name, name)
		return
	}
	if err := os.RemoveAll(store); err != nil {
		m.Fatal(err)
	}
	files := m.travels(b, name)
	if len(files) == 0 {
		return
	}
	files.in(m.T, store)
	if err := os.RemoveAll(dir); err != nil {
		m.Fatal(err)
	}
	if err := link.Dir(dir, store); err != nil {
		m.Skip(err)
	}
	m.say("%s makes %s a junction", b.name, name)
}

// The model with more in it: the owner's words at any moment, junctions made
// folders and back, files that come to hold a key, SKILL.md deleted, and cycles
// with the skills off, or with what comes held. From the review of the code (48).
func TestModelWithTheOwnersWords(t *testing.T) {
	for seed := range modelSeeds(t, 12) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			wordsModel(t, uint64(seed))
		})
	}
}

func wordsModel(t *testing.T, seed uint64) {
	w := newWorld(t)
	m := &model{T: t, r: rand.New(rand.NewPCG(seed, 48)), boxes: []*box{w.box("laptop"), w.box("pc")}, store: t.TempDir(), whole: map[string]map[string]bool{}, mixed: map[string]bool{}, left: map[string]bool{}}
	defer func() {
		if t.Failed() {
			t.Log(strings.Join(m.log, "\n"))
		}
	}()
	ctx := context.Background()
	turn := func(b *box, cuts bool) map[string]string {
		b.clock = b.clock.Add(5 * time.Minute)
		waits := map[string]string{}
		off := cuts && m.r.IntN(10) == 0
		if off {
			m.say("%s: the skills are off in this cycle", b.name)
		} else {
			m.guarded(b, "out", cuts, func(t *Turn) error {
				r, err := t.Out(ctx)
				maps.Copy(waits, r.Waits)
				m.say("%s out %+v %v", b.name, r, err)
				return err
			})
		}
		if cuts && m.r.IntN(6) == 0 {
			m.person(b)
		}
		b.cycle()
		b.read()
		if !off {
			m.guarded(b, "in", cuts, func(t *Turn) error {
				r, err := t.In(ctx)
				maps.Copy(waits, r.Waits)
				m.say("%s in %+v %v", b.name, r, err)
				return err
			})
		}
		return waits
	}
	for range 70 {
		b := m.boxes[m.r.IntN(2)]
		name := string(rune('a' + m.r.IntN(5)))
		switch op := m.r.IntN(24); {
		case op < 9:
			m.person(b)
		case op == 9:
			m.kind(b)
		case op == 10: // a file comes to hold a key, or is free again
			p := filepath.Join(b.folder, name, "f0")
			if data, err := os.ReadFile(p); err == nil {
				m.n++
				s := heldText + fmt.Sprint(m.n)
				if strings.HasPrefix(string(data), heldText) {
					s = fmt.Sprint("free", m.n)
				}
				_ = os.WriteFile(p, []byte(s), 0o600)
				m.say("%s writes %s/f0: %s", b.name, name, s)
			}
		case op == 11: // SKILL.md goes
			if os.Remove(filepath.Join(b.folder, name, "SKILL.md")) == nil {
				m.say("%s deletes %s/SKILL.md", b.name, name)
			}
		case op == 12, op == 13:
			here := m.r.IntN(2) == 0
			m.say("%s: --keep %s here=%v", b.name, name, here)
			m.guarded(b, "keep", true, func(t *Turn) error { r, err := t.Keep(ctx, name, here); m.say("   %+v %v", r, err); return err })
		case op == 14:
			m.say("%s: --restore %s", b.name, name)
			m.guarded(b, "restore", true, func(t *Turn) error { r, err := t.Restore(ctx, name); m.say("   %+v %v", r, err); return err })
		case op == 15: // --hold-received, on or off; or --let-go in the next turns
			hold, letGo := m.r.IntN(2) == 0, m.r.IntN(2) == 0
			m.say("%s: hold %v, let go %v", b.name, hold, letGo)
			b.turn = func(t *Turn) { t.Hold, t.LetGo = hold, letGo }
		default:
			turn(b, true)
		}
	}
	for _, b := range m.boxes {
		b.turn = nil
	}
	waits := map[string]string{}
	for i := range 8 {
		for _, b := range m.boxes {
			ws := turn(b, false)
			if i == 7 {
				for n, why := range ws {
					waits[n] += b.name + ": " + why + "; "
				}
			}
		}
	}
	for i := range 5 {
		name := string(rune('a' + i))
		l, p := m.travels(m.boxes[0], name), m.travels(m.boxes[1], name)
		held := func(tr tree) tree {
			return tree(maps.Collect(func(yield func(string, string) bool) {
				for k, v := range tr {
					if !strings.HasPrefix(v, heldText) && !yield(k, v) {
						return
					}
				}
			}))
		}
		hl, hp := held(l), held(p)
		for k := range l {
			if hl[k] == "" {
				delete(hp, k)
			}
		}
		for k := range p {
			if held(p)[k] == "" {
				delete(hl, k)
			}
		}
		if key(hl) != key(hp) && waits[name] == "" && (hl["SKILL.md"] != "" || hp["SKILL.md"] != "") {
			t.Errorf("%s is %v on the laptop and %v on the pc, and nothing is said", name, l, p)
		}
	}
}
