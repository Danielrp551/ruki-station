package station

import (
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
	if err := s.JoinFolders(ctx, each); err != nil || len(did) != 0 {
		t.Errorf("before a yes: %v, %v", did, err)
	}
	if _, _, err := s.PreviewJoin(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.JoinYes(); err != nil {
		t.Fatal(err)
	}
	if err := s.JoinFolders(ctx, each); !errors.Is(err, join.ErrRunning) {
		t.Errorf("with Claude Code open: %v", err)
	}
	work := filepath.Join(s.UserHome, ".claude-work")
	if _, is := link.Read(filepath.Join(work, "tasks")); !is {
		t.Error("a link that was lacking waited")
	}
	if _, is := link.Read(filepath.Join(work, "file-history")); is {
		t.Error("a folder was moved with Claude Code open")
	}
	if at, waits, err := s.JoinWaits(); err != nil || !waits || time.Since(at) > time.Minute {
		t.Errorf("it waits: %v, %v, %v", at, waits, err)
	}
	for hours, want := range map[time.Duration]bool{1: false, 25: true} {
		if w := s.WhatWaits(ctx, "", time.Now().Add(hours*time.Hour)); w.JoinWaits != want {
			t.Errorf("after %d hours it is told: %v", hours, w.JoinWaits)
		}
	}

	// The group's lock is another's when it ends: it is said by the next run.
	open, did = false, nil
	l, err := lockfile.Acquire(filepath.Join(s.Config().stateDir(), "lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.JoinFolders(ctx, each); err == nil || len(did) != 2 {
		t.Errorf("with the group in use: %v, %+v", err, did)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if got := readRoot(t, s, "profiles/work/profile.json"); strings.Contains(got, "file-history") {
		t.Errorf("the test does not hold the group: %s", got)
	}
	did = nil
	if err := s.JoinFolders(ctx, each); err != nil || len(did) != 0 {
		t.Errorf("the next run: %v, %+v", err, did)
	}
	if _, waits, err := s.JoinWaits(); err != nil || waits {
		t.Errorf("the yes is there still: %v", err)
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
	if _, err := s.FoldersApart(ctx, "default"); !errors.Is(err, join.ErrRunning) {
		t.Errorf("back with Claude Code open: %v", err)
	}
	open = false
	back, err := s.FoldersApart(ctx, "default")
	if err != nil || !slices.ContainsFunc(back, func(d join.Joined) bool { return d.Name == "file-history" && len(d.Aside) == 1 }) || read(".claude/file-history/one/a@v1") != "the default's" || read(".claude/file-history/gone/c@v1") != "c" {
		t.Errorf("%v, %v: %s", back, err, read(".claude/file-history/one/a@v1"))
	}
	if read(".claude-work/file-history/two/b@v1") != "b" {
		t.Error("the other profile lost what was brought")
	}
	if back, err = s.FoldersApart(ctx, "none"); err != nil || len(back) != 0 {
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
	if err := s.JoinFolders(ctx, func(join.Outcome) {}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(path, "two", "d@v1")); err != nil || string(data) != "d" {
		t.Errorf("%q, %v", data, err)
	}
	back, err := s.FoldersApart(ctx, "work")
	if err != nil || !slices.ContainsFunc(back, func(d join.Joined) bool { return d.Name == "file-history" && slices.Equal(d.Aside, []string{aside}) }) {
		t.Errorf("%+v, %v", back, err)
	}
}

// A machine with no conversations' folder tells nothing of which sessions have
// theirs, and so joins no history.
func TestHistoriesWithNoConversations(t *testing.T) {
	if _, err := conversations(""); err == nil || !strings.Contains(err.Error(), "no profile here has a projects folder") {
		t.Errorf("all sessions would be taken for silent: %v", err)
	}
	if _, err := conversations(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Error("a folder that is not there has none")
	}
}
