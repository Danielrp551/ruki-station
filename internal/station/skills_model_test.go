package station

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/skills"
)

// What a person does to skills at random, on two machines of a real group, with
// the owner's words, and a root that loses its zips or has them damaged: nothing
// that no zip has is lost, both end alike or say why not, and nothing waits for
// ever but what a person is to choose. From the review of the code (48).
// RUKI_MODEL_SEEDS, "from-to", makes it long.
func TestSkillsModelOverARealGroup(t *testing.T) {
	from, to := 0, 4
	if v := os.Getenv("RUKI_MODEL_SEEDS"); v != "" {
		if _, err := fmt.Sscanf(v, "%d-%d", &from, &to); err != nil {
			t.Fatal(err)
		}
	}
	for seed := from; seed < to; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			skillsModel(t, uint64(seed))
		})
	}
}

func skillsModel(t *testing.T, seed uint64) {
	r := rand.New(rand.NewPCG(seed, 48))
	laptop, pc := skillMachines(t)
	ms := []skilled{laptop, pc}
	names := []string{"laptop", "pc"}
	var log []string
	say := func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) }
	defer func() {
		if t.Failed() {
			t.Log(strings.Join(log, "\n"))
		}
	}()
	ever := map[string]bool{} // the hashes of what any zip held
	seen := map[string]bool{} // and those of the zips
	read := func(m skilled) {
		root, _ := m.Config().Root()
		for _, dir := range []string{filepath.Join(root, filepath.FromSlash(skills.Folder)), filepath.Join(m.skillsDir(), "kept")} {
			des, _ := os.ReadDir(dir)
			for _, d := range des {
				p := filepath.Join(dir, d.Name())
				data, err := os.ReadFile(p)
				if err != nil {
					continue
				}
				sum := sha256.Sum256(data)
				h := hex.EncodeToString(sum[:])
				if seen[h] {
					continue
				}
				seen[h] = true
				if z, err := skills.OpenZip(p); err == nil {
					for _, f := range z.List {
						ever[f.Hash] = true
					}
					_ = z.Close()
				}
			}
		}
	}
	guard := func(i int, what string, do func()) {
		before := ms[i].has()
		do()
		for _, m := range ms {
			read(m)
		}
		now := ms[i].has()
		for p, s := range before {
			sum := sha256.Sum256([]byte(s))
			if now[p] != s && !ever[hex.EncodeToString(sum[:])] {
				t.Errorf("%s of %s: %s is gone, and no zip has it: %q", what, names[i], p, s)
			}
		}
	}
	n := 0
	waits := func(i int) map[string]string {
		out := map[string]string{}
		guard(i, "cycle", func() {
			*ms[i].by += 5 * time.Minute
			rep, did, err := ms[i].ConfigSync(ctx, WorkspaceOptions{Unattended: true}, time.Now())
			say("%s cycles: sent %v dropped %v news %v waits %v %v; frozen %v %v %v", names[i], did.Out.Sent, did.Out.Dropped, did.In.News, did.Out.Waits, did.In.Waits, rep.Frozen, did.Err, err)
			maps.Copy(out, did.Out.Waits)
			maps.Copy(out, did.In.Waits)
		})
		return out
	}
	for range 45 {
		i := r.IntN(2)
		m := ms[i]
		name := string(rune('a' + r.IntN(4)))
		n++
		switch op := r.IntN(20); {
		case op < 6:
			files := map[string]string{}
			if _, err := os.Stat(filepath.Join(m.folder, name)); err != nil || r.IntN(3) == 0 {
				_ = os.RemoveAll(filepath.Join(m.folder, name))
				files[name+"/SKILL.md"] = fmt.Sprint("v", n)
				for k := range r.IntN(3) {
					files[fmt.Sprintf("%s/f%d", name, k)] = fmt.Sprint("v", n, "-", k)
				}
			} else {
				files[name+"/"+[]string{"SKILL.md", "f0", "g/h"}[r.IntN(3)]] = fmt.Sprint("v", n)
			}
			say("%s writes %v", names[i], files)
			m.put(files)
		case op < 8:
			say("%s deletes %s", names[i], name)
			_ = os.RemoveAll(filepath.Join(m.folder, name))
		case op == 8:
			say("%s's root loses %s", names[i], name)
			_ = os.Remove(m.packPath(name))
		case op == 9:
			say("%s's root has zeros for %s", names[i], name)
			if _, err := os.Stat(m.packPath(name)); err == nil {
				_ = os.WriteFile(m.packPath(name), make([]byte, 200), 0o600)
			}
		case op == 10:
			here := r.IntN(2) == 0
			guard(i, "keep", func() {
				_, err := m.KeepSkill(ctx, name, here)
				say("%s keeps %s here=%v: %v", names[i], name, here, err)
			})
		case op == 11:
			guard(i, "restore", func() { say("%s restores %s: %v", names[i], name, m.RestoreSkill(ctx, name)) })
		default:
			waits(i)
		}
	}
	last := map[string]string{}
	for k := range 6 {
		for i := range ms {
			w := waits(i)
			if k < 5 {
				continue
			}
			for name, why := range w {
				last[name] += names[i] + ": " + why + "; "
			}
		}
	}
	of := func(m skilled, name string) string {
		out := map[string]string{}
		for p, s := range m.has() {
			if strings.HasPrefix(p, name+"/") {
				out[p] = s
			}
		}
		return fmt.Sprint(out)
	}
	for _, name := range []string{"a", "b", "c", "d"} {
		if l, p := of(laptop, name), of(pc, name); l != p && last[name] == "" {
			t.Errorf("%s is %v on the laptop and %v on the pc, and nothing is said", name, l, p)
		}
		if last[name] != "" && !strings.Contains(last[name], "one of the two") {
			t.Errorf("%s waits for ever: %s", name, last[name])
		}
	}
}
