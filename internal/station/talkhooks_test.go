package station

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/talk"
)

// Step 15c (research 79): what a turn leaves for the hooks, and turning it
// off.

// A turn of the shadow leaves what it found for the hooks, with the projects
// folder's real path and placing as it is; place --off and a leave let every
// prompt go at once.
func TestATurnLeavesWhatItFoundForTheHooks(t *testing.T) {
	t.Parallel()
	laptop, pc := talkPair(t)
	first := []byte(`{"type":"user","uuid":"u1","parentUuid":null,"origin":{"kind":"human"},"message":{"content":"hello"},"timestamp":"t1"}` + "\n")
	conversation(t, laptop, "C--src-demo", talkConv+".jsonl", first)
	approveTalk(t, laptop.Talk())
	if _, err := laptop.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	approveTalk(t, pc.Talk())
	if _, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	b, err := talk.ReadBehind(pc.talkPath("behind.json"))
	if err != nil || b.Placing || b.Holds(time.Now()) || b.At == 0 {
		t.Fatalf("placing off: %+v %v", b, err)
	}
	if err := pc.SetPlacing(true); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	b, err = talk.ReadBehind(pc.talkPath("behind.json"))
	if err != nil || !b.Placing || !b.Holds(time.Now()) || !strings.EqualFold(b.Projects, realPath(t, projects(pc))) {
		t.Fatalf("placing on: %+v %v", b, err)
	}
	if err := pc.SetPlacing(false); err != nil {
		t.Fatal(err)
	}
	if b, err = talk.ReadBehind(pc.talkPath("behind.json")); err != nil || b.Holds(time.Now()) {
		t.Fatalf("place --off: %+v %v", b, err)
	}
	if err := pc.SetPlacing(true); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pc.Talk().Leave(ctx, nil, "", true); err != nil {
		t.Fatal(err)
	}
	if b, err = talk.ReadBehind(pc.talkPath("behind.json")); err != nil || b.Holds(time.Now()) {
		t.Fatalf("after a leave: %+v %v", b, err)
	}
	if !strings.Contains(strings.Join(pc.Talk().leftParts(), "\n"), "behind.json") {
		t.Error("a leave leaves behind.json")
	}
}

// A registration left by a power cut, in zeros and written before the
// machine started, is taken for no session: nothing is in doubt, it is said
// by the shadow with its path and once in the notices, and it is left as it
// is (research 79).
func TestARegistrationLeftByAPowerCutIsSaid(t *testing.T) {
	t.Parallel()
	laptop, pc := talkPair(t)
	conversation(t, laptop, "C--src-demo", talkConv+".jsonl", []byte(`{"type":"user","uuid":"u1","parentUuid":null,"origin":{"kind":"human"},"message":{"content":"hello"},"timestamp":"t1"}`+"\n"))
	approveTalk(t, laptop.Talk())
	if _, err := laptop.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	approveTalk(t, pc.Talk())
	if err := pc.SetPlacing(true); err != nil {
		t.Fatal(err)
	}
	sessions := filepath.Join(pc.UserHome, ".claude", "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	zeros := filepath.Join(sessions, "17388.json")
	if err := os.WriteFile(zeros, make([]byte, 504), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().AddDate(-1, 0, 0)
	if err := os.Chtimes(zeros, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	_, sh := pc.LastTalk()
	if sh.Report.Placed != 1 || sh.Report.Doubt != "" || len(sh.Report.Leftover) != 1 || !strings.EqualFold(sh.Report.Leftover[0], filepath.Join(realPath(t, sessions), "17388.json")) {
		t.Fatalf("%+v", sh.Report)
	}
	if data, err := os.ReadFile(zeros); err != nil || len(data) != 504 {
		t.Fatalf("the registration was touched: %v", err)
	}
	w := pc.WhatWaits(ctx, filepath.Join(pc.UserHome, ".claude"), time.Now())
	lines, all := notices.Lines(w.Waiting)
	if !strings.Contains(notices.Text(lines), "a registration of Claude Code does not read") || !strings.Contains(notices.Text(lines), "17388.json") {
		t.Fatalf("not said: %s", notices.Text(lines))
	}
	if !all {
		t.Fatal("not all said")
	}
	if err := w.Remember(); err != nil {
		t.Fatal(err)
	}
	w = pc.WhatWaits(ctx, filepath.Join(pc.UserHome, ".claude"), time.Now())
	if lines, _ := notices.Lines(w.Waiting); strings.Contains(notices.Text(lines), "17388.json") {
		t.Fatalf("said again: %s", notices.Text(lines))
	}
}

// A profile's conversations' hooks are off until it says they are on, and
// on only then (research 79): the switch is the profile's own.
func TestTheConversationsHooksAreOffUntilTurnedOn(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write := func(data string) {
		t.Helper()
		p := filepath.Join(root, "profiles", "test", "profile.json")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if talkOn(root, "test") {
		t.Error("with no declaration")
	}
	write(`{"folder":".claude-test"}`)
	if talkOn(root, "test") {
		t.Error("with nothing said")
	}
	write(`{"folder":".claude-test","talk":true}`)
	if !talkOn(root, "test") {
		t.Error("on")
	}
	write(`{"folder":".claude-test","talk":"yes"}`)
	if talkOn(root, "test") {
		t.Error("with another value")
	}
	s := machineAt(t)
	if e, err := s.talkEntry(root, "other"); err != nil || e == nil || *e != "" {
		t.Errorf("off: %v %v", e, err)
	}
}

// The windows the shadow is given keep their process's start and their
// registration's making: a lost one would name every window (the review of
// 15c, H1).
func TestTheWindowsKeepTheirTimes(t *testing.T) {
	t.Parallel()
	registered := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	start := "134110224000000000" // 2025-12-27, a FILETIME
	o := claudestate.Opened{Windows: map[string][]claudestate.Window{"0f40c9db-1111": {{PID: 42, Start: start, Registered: registered}}}}
	got := talkWindows(o, "0F40C9DB-1111")
	if len(got) != 1 || got[0].PID != 42 || got[0].Start != start || !got[0].Registered.Equal(registered) {
		t.Fatalf("%+v", got)
	}
	began, ok := claudestate.Session{ProcStart: start}.StartedAt()
	if !got[0].Began.Equal(began) || ok != !got[0].Began.IsZero() {
		t.Fatalf("began %v, want %v (%v)", got[0].Began, began, ok)
	}
	if runtime.GOOS == "windows" && got[0].Began.IsZero() {
		t.Fatal("no start on Windows")
	}
}

// When the disk's floor keeps what came out, the notices say how much to
// free, at a session's start once a day or so, and to a person always (the
// owner's decision of 2026-12-23).
func TestTheFloorIsSaidOnceADay(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	dir := filepath.Join(s.UserHome, ".claude")
	now := time.Now()
	if err := os.MkdirAll(s.Talk().syncDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	last := TalkShadow{At: now, Report: talk.ShadowReport{Short: 3 << 29}}
	data, _ := json.Marshal(last)
	if err := os.WriteFile(s.talkPath("shadow-last.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	const said = "free 1.5 GB more on it"
	text := func(at time.Time, asked bool) (string, Told) {
		t.Helper()
		w := s.WhatWaits(ctx, dir, at)
		if asked {
			w.DiskToldToday = false
		}
		lines, _ := notices.Lines(w.Waiting)
		return notices.Text(lines), w
	}
	got, w := text(now, false)
	if !strings.Contains(got, said) || !strings.Contains(got, "ruki-station conversations shadow") {
		t.Fatalf("not said: %s", got)
	}
	if err := w.Remember(); err != nil {
		t.Fatal(err)
	}
	if got, _ := text(now.Add(time.Minute), false); strings.Contains(got, said) {
		t.Fatalf("said again at a start: %s", got)
	}
	if got, _ := text(now.Add(time.Minute), true); !strings.Contains(got, said) {
		t.Fatalf("not said to a person: %s", got)
	}
	// A day later it is said again, while the last turn still finds it.
	last.At = now.Add(21 * time.Hour)
	data, _ = json.Marshal(last)
	if err := os.WriteFile(s.talkPath("shadow-last.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := text(now.Add(21*time.Hour), false); !strings.Contains(got, said) {
		t.Fatalf("not said a day later: %s", got)
	}
	// What a turn found long ago is not said.
	if got, _ := text(now.Add(23*time.Hour), true); strings.Contains(got, said) {
		t.Fatalf("an old finding is said: %s", got)
	}
}
