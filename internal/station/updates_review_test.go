package station

// The states that the independent review of this code (52) ran over the real
// engine, each with what is to become of it.

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/decl"
)

// r52World is TestUpdatesOverARealGroup's start: x from acme/skills on both
// machines, the laptop with the CLI's lock and a copy in its store, updates
// on at the laptop, nobody trusted.
func r52World(t *testing.T) (laptop, pc skilled, a *gitAuthor, v1 map[string]string, store, lock string) {
	const repo = "acme/skills"
	a = &gitAuthor{}
	v1 = map[string]string{"skills/x/SKILL.md": "---\nname: x\n---\none", "skills/x/ref.md": "r"}
	a.push(v1)
	laptop, pc = skillMachines(t)
	gh := a.client(t, repo)
	laptop.github, pc.github = gh, gh
	laptop.put(map[string]string{"x/SKILL.md": v1["skills/x/SKILL.md"], "x/ref.md": "r"})
	store = filepath.Join(laptop.UserHome, ".agents", "skills")
	writeAt(t, filepath.Join(store, "x", "SKILL.md"), v1["skills/x/SKILL.md"])
	writeAt(t, filepath.Join(store, "x", "ref.md"), "r")
	lock = filepath.Join(laptop.UserHome, ".agents", ".skill-lock.json")
	writeAt(t, lock, `{"version":3,"skills":{"x":{"source":"acme/skills","sourceType":"github","skillPath":"skills/x/SKILL.md","skillFolderHash":"`+folderOf(v1, "skills/x")+`","updatedAt":"2026-01-01T00:00:00.000Z"}}}`)
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, past, past); err != nil {
		t.Fatal(err)
	}
	laptop.cycle()
	pc.cycle()
	if err := laptop.SetUpdates(ctx, "on"); err != nil {
		t.Fatal(err)
	}
	laptop.cycle() // seeded and judged
	laptop.cycle()
	pc.cycle()
	return laptop, pc, a, v1, store, lock
}

// 52, 8: A newer version that waits for a word is in said.json only until the
// next cycle, which writes its own report over it: the notices say it only if a
// session begins in between, and config skills says it no more.
func TestANewerVersionIsKeptUntilTheNextLook(t *testing.T) {
	laptop, _, a, v1, _, _ := r52World(t)
	v2 := maps.Clone(v1)
	v2["skills/x/SKILL.md"] = "---\nname: x\n---\ntwo"
	a.push(v2)
	*laptop.by += 25 * time.Hour
	if did := laptop.cycle(); did.Updates.Newer["x"].Waits == "" {
		t.Fatalf("not seen: %+v %v", did.Updates, did.UpdatesErr)
	}
	r, _ := laptop.LastUpdates()
	t.Logf("said right after the check: newer %v", slices.Collect(maps.Keys(r.Newer)))
	laptop.cycle() // the next scheduled cycle, minutes later
	r, at := laptop.LastUpdates()
	w := laptop.told()
	t.Logf("a cycle later: newer %v (looked at %s); the notice says ToUpdate %v", slices.Collect(maps.Keys(r.Newer)), at.Format(time.TimeOnly), w.ToUpdate)
	if len(r.Newer) == 0 && len(w.ToUpdate) == 0 {
		t.Error("the newer version is no more said, by the notices or by config skills, one cycle after it was found")
	}
}

// 52, 9: skills/updates.json is not in decl.Declaration, so the engine merges it
// as a plain JSON file: two --trust on two machines, or --updates on two at
// once, do not merge by entry and never come to /machine in conflict.
func TestTheUpdatesSettingMerges(t *testing.T) {
	t.Logf("decl.Declaration(skills/updates.json) = %v", decl.Declaration("skills/updates.json"))
	laptop, pc := skillMachines(t)
	laptop.cycle()
	pc.cycle()
	if err := laptop.TrustSkills(ctx, "a/b", true); err != nil {
		t.Fatal(err)
	}
	if err := pc.TrustSkills(ctx, "c/d", true); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		laptop.cycle()
		pc.cycle()
	}
	for _, m := range []skilled{laptop, pc} {
		set, err := m.Updates()
		root, _, _ := m.ConfigDeclarations()
		des, _ := os.ReadDir(filepath.Join(root, "skills"))
		var names []string
		for _, d := range des {
			if strings.Contains(d.Name(), "updates") {
				names = append(names, d.Name())
			}
		}
		t.Logf("trusted %v, err %v; files %v", set.Trusted, err, names)
		if !slices.Contains(set.Trusted, "a/b") || !slices.Contains(set.Trusted, "c/d") {
			t.Errorf("a --trust of one machine is lost (%v)", set.Trusted)
		}
	}
}

// 52, 10: D14g-6 when the other machine brings: the pc brings x at a word; on
// the laptop the turn brings it to Claude's folder, and nothing brings the
// store's copy nor the CLI's lock.
func TestTheCLIsCopyFollowsWhatThePCBrought(t *testing.T) {
	laptop, pc, a, v1, store, lock := r52World(t)
	v2 := maps.Clone(v1)
	v2["skills/x/SKILL.md"] = "---\nname: x\n---\ntwo"
	a.push(v2)
	did, err := pc.UpdateSkills(ctx, []string{"x"}, false)
	if err != nil || !slices.Equal(did.Updates.Brought, []string{"x"}) {
		t.Fatalf("the pc: %+v, %v", did.Updates, err)
	}
	for range 3 {
		pc.cycle()
		laptop.cycle()
	}
	laptop.want("the laptop", map[string]string{"x/SKILL.md": v2["skills/x/SKILL.md"], "x/ref.md": "r"})
	s, _ := os.ReadFile(filepath.Join(store, "x", "SKILL.md"))
	l, _ := os.ReadFile(lock)
	t.Logf("the store's copy: %q; the lock has the new tree: %v", s, strings.Contains(string(l), folderOf(v2, "skills/x")))
	if string(s) != v2["skills/x/SKILL.md"] || !strings.Contains(string(l), folderOf(v2, "skills/x")) {
		t.Error("D14g-6 is not done on the laptop for a version that the pc brought")
	}
}

// 52, 13: The record of a version brought is written to pending.json only when
// Run has ended (updates.go, updates: note after u.Run); the turn's sum then
// joins it only if the record's tree is the one brought (note). Lost between the
// two (a stop, a power cut: here pending.json cannot be written for one cycle),
// the group keeps the old tree and the skill is "changed here" for good.
func TestARecordIsNotLostAfterBringing(t *testing.T) {
	laptop, _, a, v1, _, lock := r52World(t)
	v2 := maps.Clone(v1)
	v2["skills/x/SKILL.md"] = "---\nname: x\n---\ntwo"
	a.push(v2)
	now := time.Now()
	if err := os.Chtimes(lock, now, now); err != nil { // the CLI wrote it a moment ago: not written now
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(laptop.pendingPath(), "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}
	did, err := laptop.UpdateSkills(ctx, []string{"x"}, false)
	t.Logf("brought %v, updates err %v, err %v", did.Updates.Brought, did.UpdatesErr, err)
	if err := os.RemoveAll(laptop.pendingPath()); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		laptop.cycle()
	}
	root, _, _ := laptop.ConfigDeclarations()
	recs, _ := laptop.versions(root)
	did, err = laptop.UpdateSkills(ctx, nil, true)
	t.Logf("the record: tree %s (v1 %s, v2 %s); a check says changed %v (%v)", recs["x"].Tree[:8], folderOf(v1, "skills/x")[:8], folderOf(v2, "skills/x")[:8], did.Updates.Changed, err)
	if recs["x"].Tree == folderOf(v1, "skills/x") && slices.Contains(did.Updates.Changed, "x") {
		t.Error("a version brought by Ruki is said as changed here, for good")
	}
}
