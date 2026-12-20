package station

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/join"
	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
)

// runs says how many Claude Code there are, for the test.
func runs(t *testing.T, some *bool) {
	t.Helper()
	was := noClaude
	noClaude = func() bool { return !*some }
	t.Cleanup(func() { noClaude = was })
}

// withHistories is a machine with three profiles: the default and work with
// histories of their own, and mini with the store that most use, as two do.
func withHistories(t *testing.T) Station {
	t.Helper()
	s, _ := configPair(t)
	at := func(rel string) string { return filepath.Join(s.UserHome, filepath.FromSlash(rel)) }
	put := func(rel, text string) { t.Helper(); writeAt(t, at(rel), text) }
	for _, id := range []string{".claude-mini", ".claude-two"} {
		put(id+"/settings.json", `{"language": "es"}`)
	}
	put("shared/projects/C--x/one.jsonl", "{}")
	put("shared/projects/C--x/two.jsonl", "{}")
	put("shared/projects/C--x/one/subagents/a.jsonl", "{}")
	put("shared/file-history/one/a@v1", "the store's")
	put(".claude/sessions/1.json", "{}")
	if err := os.RemoveAll(at(".claude/projects")); err != nil { // the test machine's own, with nothing in it
		t.Fatal(err)
	}
	for _, id := range []string{".claude", ".claude-work", ".claude-mini", ".claude-two"} {
		if err := link.Dir(at(id+"/projects"), at("shared/projects")); err != nil {
			t.Fatal(err)
		}
		if id != ".claude" {
			if err := link.Dir(at(id+"/sessions"), at(".claude/sessions")); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, id := range []string{".claude-mini", ".claude-two"} {
		if err := link.Dir(at(id+"/file-history"), at("shared/file-history")); err != nil {
			t.Fatal(err)
		}
	}
	put(".claude/file-history/one/a@v1", "the default's")
	put(".claude/file-history/two/b@v1", "b")
	put(".claude/file-history/gone/c@v1", "c")
	put(".claude-work/file-history/two/d@v1", "d")
	put(".claude-codex/settings.json", `{"language": "es"}`)
	put(".claude-codex/file-history/two/z@v1", "codex's")
	put(".claude-work/skills/mine/SKILL.md", "work's own")
	for _, id := range []string{".claude-mini", ".claude-two"} {
		if err := os.MkdirAll(at("shared/skills"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := link.Dir(at(id+"/skills"), at("shared/skills")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AdoptConfig(ctx, AdoptOptions{}); err != nil {
		t.Fatal(err)
	}
	sentFrom(t, s)
	return s
}

// The histories are joined at one yes: later, by the first cycle that finds no
// Claude Code, when some runs; nothing of the store is written over; the links
// that are lacking wait for nothing; and each profile says then that it shares
// them, also when that could not be said at the time.
func TestTheHistoriesAreJoinedAtAYes(t *testing.T) {
	s := withHistories(t)
	open := true
	runs(t, &open)
	all, err := s.ToJoin()
	if err != nil {
		t.Fatal(err)
	}
	names := func(fs []join.Folder) string {
		var out []string
		for _, f := range fs {
			out = append(out, f.Profile+" "+f.Name)
		}
		slices.Sort(out)
		return strings.Join(out, ", ")
	}
	if got := names(all.Own); got != "default file-history, work file-history" || len(all.Odd) != 1 || !strings.Contains(all.Odd[0], "skills of work") {
		t.Errorf("of their own: %s; odd %v", got, all.Odd)
	}
	if got := names(all.Own) + names(all.Missing); strings.Contains(got, "codex") {
		t.Errorf("Codex's profile would be touched: %s", got)
	}
	if got := names(all.Missing); !strings.Contains(got, "work tasks") || !strings.Contains(got, "mini session-env") || strings.Contains(got, "default tasks") || strings.Contains(got, "file-history") {
		t.Errorf("missing: %s", got)
	}

	// With no yes nothing is done, whatever runs.
	var did []join.Outcome
	each := func(o join.Outcome) { did = append(did, o) }
	if _, err := s.JoinFolders(ctx, time.Time{}, each); err != nil || len(did) != 0 {
		t.Errorf("before a yes: %v, %v", did, err)
	}
	if _, _, err := s.PreviewJoin(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.JoinYes(); err != nil {
		t.Fatal(err)
	}
	if left, err := s.JoinFolders(ctx, time.Time{}, each); err != nil || !left.Running || left.Time {
		t.Errorf("with Claude Code open: %+v, %v", left, err)
	}
	work := filepath.Join(s.UserHome, ".claude-work")
	if _, is := link.Read(filepath.Join(work, "tasks")); !is {
		t.Error("a link that was lacking waited")
	}
	if _, is := link.Read(filepath.Join(work, "file-history")); is {
		t.Error("a folder was moved with Claude Code open")
	}
	if w, err := s.JoinWaits(); err != nil || !w.Yes || !w.Running || w.Under || time.Since(w.Since) > time.Minute {
		t.Errorf("it waits: %+v, %v", w, err)
	}
	for hours, want := range map[time.Duration]bool{1: false, 25: true} {
		if w := s.WhatWaits(ctx, "", time.Now().Add(hours*time.Hour)); w.JoinWaits != want || w.JoinStuck {
			t.Errorf("after %d hours it is told: %v, %v", hours, w.JoinWaits, w.JoinStuck)
		}
	}

	// The group's lock is another's when it ends: it is said by the next run.
	open, did = false, nil
	l, err := lockfile.Acquire(filepath.Join(s.Config().stateDir(), "lock"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.JoinFolders(ctx, time.Time{}, each); err == nil || len(did) != 2 {
		t.Errorf("with the group in use: %v, %+v", err, did)
	}
	if w := s.WhatWaits(ctx, "", time.Now().Add(25*time.Hour)); w.JoinWaits || !w.JoinStuck {
		t.Errorf("for another reason than Claude Code: %v, %v", w.JoinWaits, w.JoinStuck)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if got := readRoot(t, s, "profiles/work/profile.json"); strings.Contains(got, "file-history") {
		t.Errorf("the test does not hold the group: %s", got)
	}
	did = nil
	if _, err := s.JoinFolders(ctx, time.Time{}, each); err != nil || len(did) != 0 {
		t.Errorf("the next run: %v, %+v", err, did)
	}
	if w, err := s.JoinWaits(); err != nil || w.Any() {
		t.Errorf("there is something still: %+v, %v", w, err)
	}
	for _, id := range []string{"work", "default"} {
		if got := readRoot(t, s, "profiles/"+id+"/profile.json"); !strings.Contains(got, "file-history") {
			t.Errorf("%s does not say that it shares it: %s", id, got)
		}
	}
	read := func(rel string) string {
		data, err := os.ReadFile(filepath.Join(s.UserHome, filepath.FromSlash(rel)))
		if err != nil {
			return err.Error()
		}
		return string(data)
	}
	if read(".claude-codex/file-history/two/z@v1") != "codex's" || read(".claude-work/skills/mine/SKILL.md") != "work's own" {
		t.Error("what is not to be joined was")
	}
	if read(".claude-work/file-history/one/a@v1") != "the store's" || read(".claude/file-history/two/d@v1") != "d" || read(".claude-mini/file-history/two/b@v1") != "b" {
		t.Error("the folders are not one")
	}
	if _, err := os.Stat(filepath.Join(s.UserHome, "shared", "file-history", "gone")); err == nil {
		t.Error("a session with no conversation was brought")
	}
	if all, err = s.ToJoin(); err != nil || len(all.Own)+len(all.Missing) != 0 {
		t.Errorf("still to join: %+v, %v", all, err)
	}

	// And back, one profile alone.
	open = true
	if _, _, err := s.FoldersApart(ctx, "default"); !errors.Is(err, join.ErrRunning) {
		t.Errorf("back with Claude Code open: %v", err)
	}
	open = false
	back, stopped, err := s.FoldersApart(ctx, "default")
	if err != nil || stopped || !slices.ContainsFunc(back, func(d join.Joined) bool { return d.Name == "file-history" && len(d.Aside) == 1 }) || read(".claude/file-history/one/a@v1") != "the default's" || read(".claude/file-history/gone/c@v1") != "c" {
		t.Errorf("%v, %v: %s", back, err, read(".claude/file-history/one/a@v1"))
	}
	if read(".claude-work/file-history/two/b@v1") != "b" {
		t.Error("the other profile lost what was brought")
	}
	if back, _, err = s.FoldersApart(ctx, "none"); err != nil || len(back) != 0 {
		t.Errorf("%v, %v", back, err)
	}
}

// What a run left under way is ended by the next one before it begins another: the
// folder was moved, and neither it nor the link was there.
func TestAJoiningCutIsEndedFirst(t *testing.T) {
	s := withHistories(t)
	open := false
	runs(t, &open)
	if err := s.JoinYes(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.UserHome, ".claude-work", "file-history")
	aside := path + ".apart-20261219T000000Z"
	mark, err := json.Marshal(map[string]any{"profile": "work", "name": "file-history", "path": path, "store": filepath.Join(s.UserHome, "shared", "file-history"), "aside": []string{aside}})
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(s.joinDir(), "joining.json"), string(mark))
	if err := os.Rename(path, aside); err != nil {
		t.Fatal(err)
	}
	if _, err := s.JoinFolders(ctx, time.Time{}, func(join.Outcome) {}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(path, "two", "d@v1")); err != nil || string(data) != "d" {
		t.Errorf("%q, %v", data, err)
	}
	back, _, err := s.FoldersApart(ctx, "work")
	if err != nil || !slices.ContainsFunc(back, func(d join.Joined) bool { return d.Name == "file-history" && slices.Equal(d.Aside, []string{aside}) }) {
		t.Errorf("%+v, %v", back, err)
	}
}

// A machine with no conversations' folder tells nothing of which sessions have
// theirs, and so joins no history.
func TestHistoriesWithNoConversations(t *testing.T) {
	if _, err := conversations(nil); err == nil || !strings.Contains(err.Error(), "no profile here has a projects folder") {
		t.Errorf("all sessions would be taken for silent: %v", err)
	}
	if _, err := conversations([]string{filepath.Join(t.TempDir(), "none")}); err == nil {
		t.Error("a folder that is not there has none")
	}
}

// What its owner puts back stays so: the yes goes with it, whatever was still to
// be joined.
func TestWhatIsPutBackIsNotJoinedAgain(t *testing.T) {
	s := withHistories(t)
	open := false
	runs(t, &open)
	if err := s.JoinYes(); err != nil {
		t.Fatal(err)
	}
	// The group is in use when it ends, so the yes stands.
	l, err := lockfile.Acquire(filepath.Join(s.Config().stateDir(), "lock"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.JoinFolders(ctx, time.Time{}, func(join.Outcome) {}); err == nil {
		t.Error("the test does not hold the group")
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	back, stopped, err := s.FoldersApart(ctx, "work")
	if err != nil || !stopped || len(back) == 0 {
		t.Fatalf("%v, %v, %v", back, stopped, err)
	}
	if _, err := s.JoinFolders(ctx, time.Time{}, func(o join.Outcome) { t.Errorf("joined again: %+v", o) }); err != nil {
		t.Error(err)
	}
	if _, is := link.Read(filepath.Join(s.UserHome, ".claude-work", "file-history")); is {
		t.Error("the next cycle joined again what its owner put back")
	}
}

// A yes whose folders wait can be taken back before anything is joined.
func TestAYesTakenBack(t *testing.T) {
	s := withHistories(t)
	if err := s.JoinYes(); err != nil {
		t.Fatal(err)
	}
	if back, stopped, err := s.FoldersApart(ctx, "work"); err != nil || !stopped || len(back) != 0 {
		t.Errorf("%v, %v, %v", back, stopped, err)
	}
	if w, err := s.JoinWaits(); err != nil || w.Any() {
		t.Errorf("%+v, %v", w, err)
	}
}

// A way back that was cut is ended by the next cycle, with no yes.
func TestAWayBackCutIsEnded(t *testing.T) {
	s := withHistories(t)
	open := false
	runs(t, &open)
	if err := s.JoinYes(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.JoinFolders(ctx, time.Time{}, func(join.Outcome) {}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.UserHome, ".claude-work", "file-history")
	done, err := join.Joiner{Dir: s.joinDir()}.Done()
	i := slices.IndexFunc(done, func(d join.Joined) bool { return d.Path == path })
	if err != nil || i < 0 {
		t.Fatalf("%+v, %v", done, err)
	}
	done[i].Back = true
	mark, err := json.Marshal(done[i])
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(s.joinDir(), "joining.json"), string(mark))
	if err := os.Remove(path); err != nil { // the link, and cut
		t.Fatal(err)
	}
	if w, err := s.JoinWaits(); err != nil || w.Yes || !w.Under || !w.Any() {
		t.Fatalf("%+v, %v", w, err)
	}
	var did []join.Outcome
	if _, err := s.JoinFolders(ctx, time.Time{}, func(o join.Outcome) { did = append(did, o) }); err != nil || len(did) != 1 || !did[0].Back {
		t.Errorf("%+v, %v", did, err)
	}
	if data, err := os.ReadFile(filepath.Join(path, "two", "d@v1")); err != nil || string(data) != "d" {
		t.Errorf("%q, %v", data, err)
	}
	if _, is := link.Read(path); is {
		t.Error("it is a link still")
	}
}

// Two commands are kept apart, a run ends by the time of the cycle's task, and
// neither is taken for Claude Code running.
func TestAJoiningLeftForTheNextRun(t *testing.T) {
	s := withHistories(t)
	open := false
	runs(t, &open)
	if err := s.JoinYes(); err != nil {
		t.Fatal(err)
	}
	none := func(o join.Outcome) { t.Errorf("joined %+v", o) }
	release, err := s.lockJoin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.JoinFolders(ctx, time.Time{}, none); !errors.Is(err, ErrJoining) {
		t.Errorf("with another at them: %v", err)
	}
	if _, _, err := s.FoldersApart(ctx, "work"); !errors.Is(err, ErrJoining) {
		t.Errorf("back, with another at them: %v", err)
	}
	release()
	stopped, stop := context.WithCancel(ctx)
	stop()
	if l, err := s.JoinFolders(stopped, time.Time{}, none); err != nil || l != (JoinLeft{Stopped: true}) {
		t.Errorf("stopped: %+v, %v", l, err)
	}
	if l, err := s.JoinFolders(ctx, time.Now().Add(-taskTime), none); err != nil || l != (JoinLeft{Time: true}) {
		t.Errorf("with the task ended: %+v, %v", l, err)
	}
	if w, err := s.JoinWaits(); err != nil || !w.Yes {
		t.Errorf("the yes went: %+v, %v", w, err)
	}

	// The links that were lacking are done, and the time ends as a folder is
	// brought.
	cut, end := context.WithCancel(ctx)
	defer end()
	back := ClaudeRuns(func() bool { end(); return false })
	if l, err := s.JoinFolders(cut, time.Time{}, func(join.Outcome) {}); l != (JoinLeft{Stopped: true}) {
		t.Errorf("cut in the middle: %+v, %v", l, err)
	}
	back()

	// Claude Code runs, and the group is in use too: that is no reason of one kind.
	open = true
	l, err := lockfile.Acquire(filepath.Join(s.Config().stateDir(), "lock"))
	if err != nil {
		t.Fatal(err)
	}
	if left, err := s.JoinFolders(ctx, time.Time{}, func(join.Outcome) {}); err == nil || !left.Running {
		t.Errorf("both: %+v, %v", left, err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if w, err := s.JoinWaits(); err != nil || !w.Yes || w.Running {
		t.Errorf("it says that it waits for Claude Code alone: %+v, %v", w, err)
	}
}

// The sessions of a profile whose conversations are in a projects folder of its
// own have theirs: their points go to the store with the others'. A project that
// cannot be listed is no reason to take its sessions for silent.
func TestConversationsOfAProfilesOwn(t *testing.T) {
	s := withHistories(t)
	open := false
	runs(t, &open)
	work := filepath.Join(s.UserHome, ".claude-work")
	if err := os.Remove(filepath.Join(work, "projects")); err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(work, "projects", "C--y", "three.jsonl"), "{}")
	writeAt(t, filepath.Join(work, "projects", "a file"), "x")
	writeAt(t, filepath.Join(work, "file-history", "three", "e@v1"), "e")
	if err := s.JoinYes(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.JoinFolders(ctx, time.Time{}, func(join.Outcome) {}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(work, "file-history", "three", "e@v1")); err != nil || string(data) != "e" {
		t.Errorf("a session with its conversation in the profile lost its points: %q, %v", data, err)
	}
}

// Two profiles that share a projects folder which is not the one of the most: their
// sessions have their conversations there.
func TestConversationsOfALinkElsewhere(t *testing.T) {
	s := withHistories(t)
	open := false
	runs(t, &open)
	other, work := filepath.Join(s.UserHome, "others"), filepath.Join(s.UserHome, ".claude-work")
	writeAt(t, filepath.Join(other, "C--y", "three.jsonl"), "{}")
	if err := os.Remove(filepath.Join(work, "projects")); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(work, "projects"), other); err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(work, "file-history", "three", "e@v1"), "e")
	if err := s.JoinYes(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.JoinFolders(ctx, time.Time{}, func(join.Outcome) {}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(work, "file-history", "three", "e@v1")); err != nil || string(data) != "e" {
		t.Errorf("%q, %v", data, err)
	}
}
