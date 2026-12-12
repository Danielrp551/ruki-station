package station

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// A profile is applied where its declarations enable it, over its own file,
// its state outside the group's root; not codex's, nor one enabled elsewhere.
func TestProfileRun(t *testing.T) {
	t.Parallel()
	laptop, pc := publishedPair(t)
	if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test"}); err != nil {
		t.Fatal(err)
	}
	r, err := laptop.ProfileRun("test", "claude.exe")
	if err != nil {
		t.Fatal(err)
	}
	root, err := laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	if r.File != filepath.Join(laptop.UserHome, ".claude-test", "settings.json") || r.Dir != filepath.Join(laptop.Home, "config", "applied", "test") || holds(root, r.Dir) || r.Root != root {
		t.Errorf("over %s, remembered in %s, below %s", r.File, r.Dir, r.Root)
	}
	if r.Policy.HoldWidening || r.Policy.HoldReceived || r.Policy.EmptyParts { // the PC, a member, did not say what it keeps
		t.Errorf("with nothing chosen, %+v", r.Policy)
	}
	locked := false
	if err := r.Locked(ctx, func() error {
		_, err := lockfile.Acquire(filepath.Join(laptop.Config().stateDir(), "lock"))
		locked = errors.Is(err, lockfile.ErrHeld)
		return nil
	}); err != nil || !locked {
		t.Errorf("the group's lock is held: %v, %v", locked, err)
	}
	// Only over the folder that is its own.
	mine := filepath.Join(root, filepath.FromSlash(profilesFile(configID(t, laptop))))
	was, err := os.ReadFile(mine)
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{".claude-work", "../elsewhere", ".claude-test/x", "elsewhere"} {
		writeOld(t, mine, strings.Replace(string(was), `".claude-test"`, `"`+folder+`"`, 1))
		if _, err := laptop.ProfileRun("test", "claude.exe"); !errors.Is(err, ErrNotApplied) {
			t.Errorf("test in %s: %v", folder, err)
		}
	}
	writeOld(t, mine, string(was))
	for _, id := range []string{"codex", "none", "../test"} {
		if _, err := laptop.ProfileRun(id, "claude.exe"); !errors.Is(err, ErrNotApplied) {
			t.Errorf("%s: %v", id, err)
		}
	}
	// Applied are those a run was over, whatever is declared of them now.
	if ids, err := laptop.Applied(); err != nil || len(ids) > 0 {
		t.Errorf("applied before any run: %v, %v", ids, err)
	}
	writeOld(t, filepath.Join(r.Dir, "seen"), "")
	if err := os.MkdirAll(filepath.Join(filepath.Dir(r.Dir), ".claude-code"), 0o700); err != nil {
		t.Fatal(err)
	}
	if ids, err := laptop.Applied(); err != nil || !slices.Equal(ids, []string{"test"}) {
		t.Errorf("applied: %v, %v", ids, err)
	}
	if _, err := pc.ProfileRun("test", "claude.exe"); err == nil {
		t.Error("a profile enabled on the laptop alone is applied on the PC")
	}
}

// keepsEmpty tells whether s would publish what an older release drops.
func keepsEmpty(t *testing.T, s Station) bool {
	t.Helper()
	root, err := s.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	members, err := s.configMembers()
	if err != nil {
		t.Fatal(err)
	}
	p, err := applyPolicy(root, configID(t, s), members)
	if err != nil {
		t.Fatal(err)
	}
	return p.EmptyParts
}

// Each member of the group says what its release keeps, once its own cycle is
// done, for the next to send; nothing an older release drops is published
// before every one has.
func TestEachMachineSaysWhatItKeeps(t *testing.T) {
	t.Parallel()
	laptop, pc := publishedPair(t)
	id, other := configID(t, laptop), configID(t, pc)
	const said = `{"keeps":["empty-parts"]}`
	says := func(s Station, machine string) string {
		t.Helper()
		root, err := s.Config().Root()
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(applyPath(machine))))
		if err != nil {
			return ""
		}
		return strings.Join(strings.Fields(string(data)), "")
	}
	cycle := func(s Station) int {
		t.Helper()
		r, err := s.Config().WorkspaceSync(ctx, WorkspaceOptions{Unattended: true})
		if err != nil {
			t.Fatal(err)
		}
		return r.Published
	}
	if got := says(laptop, id); got != said {
		t.Errorf("after its cycle the laptop says %q", got)
	}
	if n, m := cycle(laptop), cycle(laptop); n != 1 || m != 0 {
		t.Errorf("sent by the next: %d, and again %d", n, m)
	}
	if keepsEmpty(t, laptop) {
		t.Error("the PC, a member, says nothing, and is taken to keep what is empty")
	}
	// A folder of no member's says nothing, and is waited for by nobody.
	root, err := laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(root, "machines", "0a1b", "profiles.json"), "{}\n")
	approvedIn(t, pc.Config())
	cycle(pc)
	if got := says(pc, id); got != said {
		t.Errorf("of the laptop, the PC knows %q", got)
	}
	cycle(pc)
	cycle(laptop)
	if got := says(laptop, other); got != said || !keepsEmpty(t, laptop) || !keepsEmpty(t, pc) {
		t.Errorf("once both said it: the PC %q, kept %v and %v", got, keepsEmpty(t, laptop), keepsEmpty(t, pc))
	}
	// What another says of itself, when it does not read, is nothing.
	writeOld(t, filepath.Join(root, filepath.FromSlash(applyPath(other))), "{")
	if keepsEmpty(t, laptop) {
		t.Error("one that does not read is taken to keep what is empty")
	}
}

// The members asked are those that take part in the group: one that left is
// waited for by nobody.
func TestAMemberThatLeftIsNotAsked(t *testing.T) {
	t.Parallel()
	laptop, pc := publishedPair(t)
	other := configID(t, pc)
	if members, err := laptop.configMembers(); err != nil || len(members) != 2 || !slices.Contains(members, other) || keepsEmpty(t, laptop) {
		t.Fatalf("%v, %v", members, err)
	}
	if _, _, err := pc.Config().Leave(ctx, nil, "", false); err != nil {
		t.Fatal(err)
	}
	_, _ = laptop.Config().WorkspaceSync(ctx, WorkspaceOptions{Unattended: true}) // the last of two stops, told of it
	if members, err := laptop.configMembers(); err != nil || slices.Contains(members, other) || !keepsEmpty(t, laptop) {
		t.Errorf("once it left: %v, %v", members, err)
	}
}

// Nothing is said by a cycle that was not approved, nor while another command
// is at the group; a declaration that does not read is not written over, and
// the cycle goes on.
func TestSayKeepsWaits(t *testing.T) {
	t.Parallel()
	laptop, _ := publishedPair(t)
	c := laptop.Config()
	root, err := c.Root()
	if err != nil {
		t.Fatal(err)
	}
	id := configID(t, laptop)
	path := filepath.Join(root, filepath.FromSlash(applyPath(id)))
	gone := func() {
		t.Helper()
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	there := func() bool { _, err := os.Stat(path); return err == nil }
	gone()
	l, err := lockfile.Acquire(filepath.Join(c.stateDir(), "lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.sayKeeps(root, id); err != nil || there() {
		t.Errorf("with the lock held: there %v, %v", there(), err)
	}
	_ = l.Release()
	writeOld(t, path, "{")
	if err := c.sayKeeps(root, id); err == nil {
		t.Error("one that does not read, and nothing said")
	}
	if _, err := c.WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Errorf("the cycle: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "{" {
		t.Errorf("written over: %s", data)
	}
	if _, err := applyPolicy(root, id, []string{id}); err == nil {
		t.Error("what this machine chose does not read, and was taken for nothing")
	}
	gone()
	m, err := c.member()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reconcile.Unapprove(m); err != nil {
		t.Fatal(err)
	}
	if _, err := c.WorkspaceSync(ctx, WorkspaceOptions{Unattended: true}); !errors.Is(err, reconcile.ErrNotApproved) || there() {
		t.Errorf("not approved: there %v, %v", there(), err)
	}
}

// What is remembered of the profiles applied is of one group: a leave moves
// it aside with the rest.
func TestLeaveMovesWhatWasApplied(t *testing.T) {
	t.Parallel()
	laptop, _ := publishedPair(t)
	applied := laptop.Config().appliedPath()
	writeOld(t, filepath.Join(applied, "test", "state.json"), "{}")
	if !slices.Contains(laptop.Config().leftParts(), applied) || slices.Contains(laptop.Workspace().leftParts(), laptop.Workspace().appliedPath()) {
		t.Error("a leave of the config group does not move it aside, or the workspace's does")
	}
	if _, _, err := laptop.Config().Leave(ctx, nil, "", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(applied); err == nil {
		t.Error("it is there still")
	}
}

// What a machine asks first about is in its own apply.json, beside what it
// keeps; one in conflict asks.
func TestHoldConfig(t *testing.T) {
	t.Parallel()
	laptop, _ := publishedPair(t)
	root, err := laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	id := configID(t, laptop)
	path := filepath.Join(root, filepath.FromSlash(applyPath(id)))
	for _, name := range []string{"holdWidening", "holdReceived"} {
		for _, on := range []bool{true, false} {
			if err := laptop.HoldConfig(ctx, name, on); err != nil {
				t.Fatal(err)
			}
			p, err := applyPolicy(root, id, []string{id})
			if err != nil || (p.HoldWidening || p.HoldReceived) != on || on && p.HoldWidening != (name == "holdWidening") || !p.EmptyParts {
				t.Errorf("%s %v: %+v, %v", name, on, p, err)
			}
		}
	}
	for _, name := range []string{"loop", "notices"} {
		if err := laptop.HoldConfig(ctx, name, true); err == nil {
			t.Errorf("%s is set", name)
		}
	}
	writeOld(t, path, `{"$ruki":{"conflicts":{"/holdWidening":{"generation":0,"values":[{"value":true},{"absent":true}]}}}}`)
	if p, err := applyPolicy(root, id, []string{id}); err != nil || !p.HoldWidening {
		t.Errorf("in conflict: %+v, %v", p, err)
	}
}
