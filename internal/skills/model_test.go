package skills

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/link"
)

// cut ends a turn where a program would end: nothing after it runs.
type cut struct{}

// model is two machines to which things happen at random.
type model struct {
	*testing.T
	r     *rand.Rand
	boxes []*box
	// store is where the junctions of the first lead, by the skill.
	store string
	// whole are the skills as a person left them: what each machine ends with
	// is one of them. mixed are the names changed by a person while a turn that
	// was cut had them half written: those may be a mix, and are only to be
	// alike or said.
	whole map[string]map[string]bool
	mixed map[string]bool
	// left are those of which a half may stay on a machine, unsaid.
	left map[string]bool
	log  []string
	n    int
}

func (m *model) say(format string, args ...any) { m.log = append(m.log, fmt.Sprintf(format, args...)) }

// travels is what of a skill's folder is another machine's business.
func (m *model) travels(b *box, name string) tree {
	out := tree{}
	dir := filepath.Join(b.folder, name)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if to, ok := link.Read(dir); ok {
		dir = to
	}
	for p, s := range treeOf(m.T, dir) {
		if !strings.HasPrefix(p, "node_modules") && !strings.HasSuffix(p, "/") {
			out[p] = s
		}
	}
	return out
}

func key(tr tree) string {
	var b strings.Builder
	for _, p := range slices.Sorted(maps.Keys(tr)) {
		fmt.Fprintf(&b, "%s=%s;", p, tr[p])
	}
	return b.String()
}

func (m *model) person(b *box) {
	name := string(rune('a' + m.r.IntN(5)))
	dir := filepath.Join(b.folder, name)
	half := false
	if mem, err := loadMemory(b.memory, b.folder); err == nil {
		if s := mem.Skills[name]; s != nil {
			half = len(s.Coming) > 0 || s.Removing
		}
	}
	_, err := os.Lstat(dir)
	there := err == nil
	has := m.travels(b, name)
	m.n++
	switch op := m.r.IntN(10); {
	case op < 3 || !there && op < 8: // made, or made again whole
		if there && has["SKILL.md"] == "" {
			return
		}
		if _, linked := link.Read(dir); !linked {
			if err := os.RemoveAll(dir); err != nil {
				m.Fatal(err)
			}
			half = false
		} else {
			return
		}
		files := tree{name + "/SKILL.md": fmt.Sprint("v", m.n)}
		for i := range m.r.IntN(4) {
			files[fmt.Sprintf("%s/f%d", name, i)] = fmt.Sprint("v", m.n, "-", i)
		}
		if m.r.IntN(3) == 0 {
			files[name+"/node_modules/j"] = "j"
		}
		m.say("%s makes %s: %v", b.name, name, files)
		b.write(files)
	case !there:
		return
	case op < 6: // one file changed or made
		p := []string{"SKILL.md", "f0", "f1", "g/h"}[m.r.IntN(4)]
		if has["SKILL.md"] == "" {
			return
		}
		m.say("%s writes %s/%s: v%d", b.name, name, p, m.n)
		tree{p: fmt.Sprint("v", m.n)}.in(m.T, dir)
	case op < 7: // one file deleted
		ps := slices.DeleteFunc(slices.Sorted(maps.Keys(has)), isMain)
		if len(ps) == 0 {
			return
		}
		p := ps[m.r.IntN(len(ps))]
		m.say("%s deletes %s/%s", b.name, name, p)
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
			m.Fatal(err)
		}
	default:
		m.say("%s deletes %s", b.name, name)
		if _, linked := link.Read(dir); linked {
			err = os.Remove(dir)
		} else {
			err = os.RemoveAll(dir)
		}
		if err != nil {
			m.Fatal(err)
		}
		return
	}
	if half {
		m.mixed[name] = true
	}
	if m.whole[name] == nil {
		m.whole[name] = map[string]bool{}
	}
	m.whole[name][key(m.travels(b, name))] = true
}

// published are the hashes of every file that a zip of the group ever held.
func (b *box) published() map[string]bool {
	out := map[string]bool{}
	for h := range b.ever {
		for _, f := range b.lists[h] {
			out[f.Hash] = true
		}
	}
	return out
}

// half runs one half of a turn, cut at random, and checks that what it took from
// the skills folder the group has.
func (m *model) half(b *box, in bool, cuts bool) (Report, bool) {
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
	r := newReport() // what a turn that is cut says is lost with it
	ended := func() (ended bool) {
		defer func() {
			if e := recover(); e != nil {
				if _, ok := e.(cut); !ok {
					panic(e)
				}
				m.say("%s is cut, in %v", b.name, in)
			}
		}()
		did, err := t.Out, error(nil)
		if in {
			did = t.In
		}
		r, err = did(context.Background())
		if atomicfile.InUse(err) { // an antivirus, with many tests at once
			m.say("%s, in %v: %v", b.name, in, err)
			return false
		}
		if err != nil && !errors.Is(err, ErrNoFolder) {
			m.Fatalf("%s, in %v: %v", b.name, in, err)
		}
		return true
	}()
	if !ended { // what a program that died leaves
		_ = filepath.WalkDir(b.folder, func(p string, _ os.DirEntry, _ error) error {
			if strings.HasPrefix(filepath.Base(p), ".tmp-") {
				_ = os.Remove(p)
			}
			return nil
		})
	}
	has := b.published()
	for name, was := range before {
		now := m.travels(b, name)
		if !in && key(was) != key(now) {
			m.Errorf("the first half changed %s of %s", name, b.name)
		}
		for p, s := range was {
			if now[p] != s && !has[hashOf(s)] && !m.unlinked(b, name) {
				m.Errorf("%s/%s of %s, which no version holds, is gone: %q", name, p, b.name, s)
			}
		}
	}
	return r, ended
}

// unlinked tells whether the place of a skill that was a junction is empty now,
// and what it led to is there.
func (m *model) unlinked(b *box, name string) bool {
	if b != m.boxes[0] {
		return false
	}
	_, err := os.Lstat(filepath.Join(b.folder, name))
	_, kept := os.Stat(filepath.Join(m.store, name, "SKILL.md"))
	return err != nil && kept == nil
}

func (m *model) run(b *box, cuts bool) Report {
	b.clock = b.clock.Add(5 * time.Minute)
	out, ended := m.half(b, false, cuts)
	if !ended {
		return out
	}
	if cuts && m.r.IntN(6) == 0 {
		m.person(b) // between the halves
	}
	b.cycle()
	b.read()
	in, _ := m.half(b, true, cuts)
	maps.Copy(in.Waits, out.Waits)
	return in
}

// modelSeeds are the first so many seeds, or those that RUKI_MODEL_SEEDS says,
// "from-to", for a long run.
func modelSeeds(t *testing.T, many int) iter.Seq[int] {
	t.Helper()
	from, to := 0, many
	if v := os.Getenv("RUKI_MODEL_SEEDS"); v != "" {
		if _, err := fmt.Sscanf(v, "%d-%d", &from, &to); err != nil {
			t.Fatal(err)
		}
	}
	return func(yield func(int) bool) {
		for seed := from; seed < to && yield(seed); seed++ { //nolint:revive // the body is the condition
		}
	}
}

func TestModel(t *testing.T) {
	for seed := range modelSeeds(t, 12) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			runModel(t, uint64(seed), seed%4 == 3)
		})
	}
}

// runModel lets things happen, then lets both machines be, and looks at what
// they have. loses tells that what is remembered is lost now and then.
func runModel(t *testing.T, seed uint64, loses bool) {
	w := newWorld(t)
	m := &model{T: t, r: rand.New(rand.NewPCG(seed, 14)), boxes: []*box{w.box("laptop"), w.box("pc")}, store: t.TempDir(), whole: map[string]map[string]bool{}, mixed: map[string]bool{}, left: map[string]bool{}}
	defer func() {
		if t.Failed() {
			t.Log(strings.Join(m.log, "\n"))
		}
	}()
	for _, name := range []string{"a", "b"} { // two of the first's are junctions
		files := tree{"SKILL.md": "v0", "f0": "v0-0", "f1": "v0-1"}
		if err := link.Dir(filepath.Join(m.boxes[0].folder, name), files.in(t, filepath.Join(m.store, name))); err != nil {
			t.Skip(err)
		}
		m.whole[name] = map[string]bool{key(files): true}
	}
	for range 60 {
		b := m.boxes[m.r.IntN(2)]
		switch op := m.r.IntN(20); {
		case op < 9:
			m.person(b)
		case op == 9: // the root loses a zip
			p := zipPath(string(rune('a' + m.r.IntN(5))))
			m.say("%s loses %s", b.name, p)
			_ = os.Remove(filepath.Join(b.root, filepath.FromSlash(p)))
		case op == 10 && loses:
			m.say("%s loses what it remembers", b.name)
			// In the middle of one that was cut, nobody knows that it was:
			// accepted (design 46, and 47's second look).
			if mem, err := loadMemory(b.memory, b.folder); err == nil {
				for name, s := range mem.Skills {
					if len(s.Coming) > 0 || s.Removing {
						m.mixed[name], m.left[name] = true, true
					}
				}
			}
			_ = os.Remove(b.memory)
		default:
			r := m.run(b, true)
			m.say("%s: %+v", b.name, r)
		}
	}
	waits := map[string]string{}
	for i := range 8 {
		for _, b := range m.boxes {
			r := m.run(b, false)
			m.say("%s, let be: %+v", b.name, r)
			if i == 7 {
				for n, why := range r.Waits {
					waits[n] = b.name + ": " + why
				}
			}
		}
	}
	for i := range 5 {
		name := string(rune('a' + i))
		l, p := m.travels(m.boxes[0], name), m.travels(m.boxes[1], name)
		if key(l) != key(p) && waits[name] == "" && !m.left[name] {
			t.Errorf("%s is %v on the laptop and %v on the pc, and nothing is said", name, l, p)
		}
		for where, has := range map[string]tree{"the laptop": l, "the pc": p} {
			if len(has) > 0 && !m.whole[name][key(has)] && !m.mixed[name] {
				t.Errorf("%s on %s is in pieces: %v", name, where, has)
			}
		}
		if i < 2 {
			has := treeOf(t, filepath.Join(m.store, name))
			maps.DeleteFunc(has, func(p, _ string) bool { return strings.HasSuffix(p, "/") })
			_, linked := link.Read(filepath.Join(m.boxes[0].folder, name))
			// Once the junction is gone, what was coming when that was cut is
			// half there: accepted (design 46). Nothing of it is deleted.
			if has["SKILL.md"] == "" || linked && !m.whole[name][key(has)] && !m.mixed[name] {
				t.Errorf("behind the junction of %s there is %v", name, has)
			}
		}
	}
}
