package station

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/repos"
)

// A machine's record of its repositories travels in the config group as a
// plain file, which a release that does not know it carries as it is (84,
// B2): it is no declaration, so nothing merges it by unit or holds it, and
// it reaches the other machine byte for byte. This release changes nothing
// of what carries the config group's files (internal/decl, internal/
// reconcile), so what holds here holds for the release installed before it.
func TestTheRecordTravelsAsAPlainFile(t *testing.T) {
	t.Parallel()
	laptop, pc := configPair(t)
	id := configID(t, laptop)
	rel := repos.RecordFile(id)
	if decl.Declaration(rel) {
		t.Fatalf("%s is a declaration: an older release would merge it by unit", rel)
	}
	data, err := repos.Record{Machine: id, At: 1766570400, Repos: []repos.Repo{
		{Path: "work/api", URL: "https://github.com/example-org/api", By: repos.ByOwner, Git: 1 << 20, Tree: 2 << 20, Commits: 3, Changed: true},
	}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	root, err := laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	// While a cycle holds the config group, the record waits for the next turn.
	l, err := lockfile.Acquire(filepath.Join(laptop.Config().stateDir(), "lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err := laptop.writeRecord(root, id)(data); !errors.Is(err, repos.ErrBusy) {
		t.Errorf("the record was written under a cycle's lock: %v", err)
	}
	_ = l.Release()
	if err := laptop.writeRecord(root, id)(data); err != nil {
		t.Fatal(err)
	}
	sentFrom(t, laptop)
	approvedIn(t, pc.Config())
	cycleOf(t, pc)
	if got := readRoot(t, pc, rel); got != string(data) {
		t.Fatalf("the record reached the PC as\n%s\nnot\n%s", got, data)
	}
	if _, err := repos.DecodeRecord(id, []byte(readRoot(t, pc, rel))); err != nil {
		t.Errorf("the record the PC has does not read: %v", err)
	}
}

// reposStation is a machine with a workspace root and a config group's root
// recorded, as their groups write them, and the state of its repositories.
func reposStation(t *testing.T, st repos.State) (Station, string) {
	t.Helper()
	s := machineAt(t)
	root := t.TempDir()
	for _, g := range []Station{s.Workspace(), s.Config()} {
		r := root
		if g.info().fixed {
			r = g.fixedRoot()
			if err := os.MkdirAll(r, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		data, _ := json.Marshal(rootRecord{Format: rootFormat, Root: r})
		writeAt(t, g.rootPath(), string(data))
	}
	if err := st.Save(s.reposDir()); err != nil {
		t.Fatal(err)
	}
	return s, root
}

const (
	reposSelf  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	reposOther = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

const reposLeft = "cccccccccccccccccccccccccccccccc"

// What the notices say of the repositories: what came, what waits for a
// yes, what no account here reads, what has no remote, what is gone on the
// other machine, and the work not pushed in the session's folder here and
// there; each once a day at most, what came and what is gone once; at most
// three lines at a time, each spent only when it was shown, through the
// hook's own path (found by the independent review of 16a, C1); only the
// records of the group's members, never this machine's own (B-F6, C8).
func TestReposNotices(t *testing.T) {
	t.Parallel()
	now := time.Now()
	st := repos.State{Format: 1, Machine: reposSelf, Members: []string{reposSelf, reposOther},
		Known: []repos.Repo{{Path: "work/api", URL: "https://github.com/example-org/api", By: repos.ByOwner, Commits: 12, Changed: true},
			{Path: "elsewhere/x", URL: "https://github.com/example-org/x", By: repos.ByOwner, Commits: 1}},
		Scanned: now.Add(-time.Hour).Unix(),
		Came:    []repos.Came{{Path: "work/tool", At: now.Add(-time.Minute).Unix()}},
		Turn: &repos.Summary{At: now.Unix(), Waiting: map[string]int{"example-org": 3, "client-org": 1}, Unread: map[string]int{"client-org": 2},
			NoURL: 2, GoneThere: []string{"old/tool"}}}
	s, root := reposStation(t, st)
	record := func(machine string, repo repos.Repo) {
		data, err := repos.Record{Machine: machine, At: now.Add(-2 * time.Hour).Unix(), Repos: []repos.Repo{repo}}.Encode()
		if err != nil {
			t.Fatal(err)
		}
		writeAt(t, filepath.Join(s.Config().fixedRoot(), filepath.FromSlash(repos.RecordFile(machine))), string(data))
	}
	record(reposOther, repos.Repo{Path: "work/web", URL: "https://github.com/example-org/web", By: repos.ByOwner, Stashes: 2})
	// A machine that left, and this machine's own record: never read as the
	// other's.
	record(reposLeft, repos.Repo{Path: "work/gone-machine", URL: "https://github.com/example-org/g", By: repos.ByOwner, Commits: 5})
	record(reposSelf, repos.Repo{Path: "work/mine", URL: "https://github.com/example-org/m", By: repos.ByOwner, Commits: 5})

	cwd := filepath.Join(root, "work")
	dir := filepath.Join(s.UserHome, ".claude")
	told := s.WhatWaitsIn(ctx, dir, cwd, now)
	r := told.Repos
	if r.Came != 1 || r.Waiting["example-org"] != 3 || r.Unread["client-org"] != 2 || r.NoRemote != 2 ||
		len(r.GoneThere) != 1 || len(r.Here) != 1 || r.Here[0].Path != "work/api" || len(r.There) != 1 || r.There[0].Path != "work/web" {
		t.Fatalf("what is said of the repositories: %+v (unread %v)", r, told.Unread)
	}
	// Three lines of them at a time, the most pressing first.
	lines, all := notices.Lines(told.Waiting)
	text := notices.Text(lines)
	for _, want := range []string{"work/api has 12 commits on no remote and changes not committed", "push before you go",
		"on your other machine", "work/web had 2 stashes", "2 repositories could not be cloned"} {
		if !strings.Contains(text, want) {
			t.Errorf("the notices lack %q:\n%s", want, text)
		}
	}
	if len(lines) != 3 || !all {
		t.Errorf("%d lines, all %v:\n%s", len(lines), all, text)
	}
	// Spent as the hook spends them: what was shown, alone.
	if err := told.RememberShown(lines, all); err != nil {
		t.Fatal(err)
	}
	next := s.WhatWaitsIn(ctx, dir, cwd, now.Add(time.Hour))
	if n := next.Repos; n.Came != 1 || len(n.Here) != 0 || len(n.There) != 0 || n.Waiting["example-org"] != 3 || len(n.Unread) != 0 || n.NoRemote != 2 {
		t.Fatalf("an hour later: %+v", n)
	}
	lines, all = notices.Lines(next.Waiting)
	text = notices.Text(lines)
	for _, want := range []string{"4 repositories of your other machine wait for your yes", "example-org (3), client-org (1)",
		"run ruki-station repos clone in your own console", "a repository of your other machine came here by itself",
		"2 repositories of your other machine have no remote on GitHub: they stay there"} {
		if !strings.Contains(text, want) {
			t.Errorf("the notices lack %q:\n%s", want, text)
		}
	}
	if err := next.RememberShown(lines, all); err != nil {
		t.Fatal(err)
	}
	third := s.WhatWaitsIn(ctx, dir, cwd, now.Add(2*time.Hour))
	if n := third.Repos; len(n.Waiting) != 0 || len(n.Unread) != 0 || n.NoRemote != 0 || n.Came != 0 || len(n.GoneThere) != 1 {
		t.Fatalf("two hours later: %+v", n)
	}
	lines, all = notices.Lines(third.Waiting)
	if text := notices.Text(lines); !strings.Contains(text, "old/tool is gone on your other machine; it stays here") {
		t.Errorf("the notices lack the gone one:\n%s", text)
	}
	if err := third.RememberShown(lines, all); err != nil {
		t.Fatal(err)
	}
	if n := s.WhatWaitsIn(ctx, dir, cwd, now.Add(3*time.Hour)).Repos; n.Came+n.NoRemote+len(n.GoneThere)+len(n.Waiting)+len(n.Here)+len(n.There) != 0 {
		t.Errorf("said again within the day: %+v", n)
	}
	later := s.WhatWaitsIn(ctx, dir, cwd, now.Add(23*time.Hour)).Repos
	if later.Came != 0 || later.Waiting["example-org"] != 3 || later.NoRemote != 0 || len(later.GoneThere) != 0 || len(later.Here) != 1 || len(later.There) != 1 {
		t.Errorf("the next day: %+v", later)
	}
	// At the root itself, which holds every repository, nothing of what is
	// not pushed is said.
	if r := s.WhatWaitsIn(ctx, dir, root, now.Add(23*time.Hour)).Repos; len(r.Here)+len(r.There) != 0 {
		t.Errorf("a session at the root is told %+v", r)
	}
}

// With no turn run here, no machine's id is known: no record is read, not
// even this machine's own (B-F6).
func TestReposNoticesWithNoTurnReadNoRecord(t *testing.T) {
	t.Parallel()
	now := time.Now()
	s, root := reposStation(t, repos.State{Format: 1, Members: []string{reposSelf, reposOther}})
	data, err := repos.Record{Machine: reposSelf, At: now.Unix(), Repos: []repos.Repo{
		{Path: "work/mine", URL: "https://github.com/example-org/m", By: repos.ByOwner, Commits: 5}}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(s.Config().fixedRoot(), filepath.FromSlash(repos.RecordFile(reposSelf))), string(data))
	if r := s.WhatWaitsIn(ctx, filepath.Join(s.UserHome, ".claude"), filepath.Join(root, "work"), now).Repos; len(r.There) != 0 {
		t.Errorf("a record was read with no turn run here: %+v", r)
	}
}

// What was not shown is not spent: a line of work not pushed cut from the
// screen is said at the next session (C1).
func TestReposRememberOnlyWhatWasShown(t *testing.T) {
	t.Parallel()
	now := time.Now()
	st := repos.State{Format: 1, Machine: reposSelf, Members: []string{reposSelf},
		Known:   []repos.Repo{{Path: "work/api", URL: "https://github.com/example-org/api", By: repos.ByOwner, Commits: 1}},
		Scanned: now.Unix(), Came: []repos.Came{{Path: "work/tool", At: now.Unix()}}}
	s, root := reposStation(t, st)
	cwd := filepath.Join(root, "work")
	_, remember, err := s.reposWait(cwd, now)
	if err != nil || remember == nil {
		t.Fatalf("%v, %v", remember == nil, err)
	}
	if err := remember(notices.ReposShown{Came: true}); err != nil {
		t.Fatal(err)
	}
	r := s.WhatWaitsIn(ctx, filepath.Join(s.UserHome, ".claude"), cwd, now.Add(time.Hour)).Repos
	if r.Came != 0 || len(r.Here) != 1 {
		t.Errorf("what was shown came again, or what was not did not: %+v", r)
	}
}

// What waits is said from a fresh summary of a machine still in the group
// alone (N9); what is not pushed here, as of the record a state was made
// anew from, and never "as of 1970" (R6).
func TestReposNoticesFreshAndTrue(t *testing.T) {
	t.Parallel()
	now := time.Now()
	known := []repos.Repo{{Path: "work/api", URL: "https://github.com/example-org/api", By: repos.ByOwner, Commits: 1}}
	for name, c := range map[string]struct {
		st      repos.State
		waiting bool
		here    bool
	}{
		"fresh":              {repos.State{Machine: reposSelf, Members: []string{reposSelf}, Recorded: now.Unix(), Known: known, Turn: &repos.Summary{At: now.Unix(), Waiting: map[string]int{"o": 1}}}, true, true},
		"two days old":       {repos.State{Machine: reposSelf, Members: []string{reposSelf}, Recorded: now.Unix(), Known: known, Turn: &repos.Summary{At: now.Add(-48 * time.Hour).Unix(), Waiting: map[string]int{"o": 1}}}, false, true},
		"no more in a group": {repos.State{Machine: reposSelf, Members: []string{reposOther}, Recorded: now.Unix(), Known: known, Turn: &repos.Summary{At: now.Unix(), Waiting: map[string]int{"o": 1}}}, false, true},
		"no time to say":     {repos.State{Machine: reposSelf, Members: []string{reposSelf}, Known: known}, false, false},
	} {
		c.st.Format = 1
		s, root := reposStation(t, c.st)
		r := s.WhatWaitsIn(ctx, filepath.Join(s.UserHome, ".claude"), filepath.Join(root, "work"), now).Repos
		if (r.Waiting != nil) != c.waiting || (len(r.Here) == 1) != c.here {
			t.Errorf("%s: %+v", name, r)
		}
		if len(r.Here) == 1 && r.Here[0].At.Year() < 2000 {
			t.Errorf("%s: as of %v", name, r.Here[0].At)
		}
	}
}
