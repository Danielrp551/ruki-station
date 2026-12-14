package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	core "github.com/Danielrp551/ruki-station/internal/render"
	"github.com/Danielrp551/ruki-station/internal/station"
)

// looped is a profile taken on by a person, on a machine whose installed
// Claude Code is the tests' own, with a cycle's log.
type looped struct {
	profileAt
	log string
}

func newLooped(t *testing.T) looped {
	t.Helper()
	p := looped{profileAt: newProfileAt(t), log: filepath.Join(t.TempDir(), "config.log")}
	p.declare(`{"language":"es"}`)
	p.does()
	approveConfig(t, p.machine)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(p.home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	from, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = from.Close() }()
	name := "claude"
	if filepath.Ext(exe) == ".exe" || os.PathSeparator == '\\' {
		name += ".exe"
	}
	to, err := os.OpenFile(filepath.Join(bin, name), os.O_CREATE|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(to, from); err != nil {
		t.Fatal(err)
	}
	if err := to.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p looped) enable() {
	p.t.Helper()
	if _, errs, code := p.cli(p.t, "config", "apply", "--enable", "test"); code != 0 {
		p.t.Fatalf("--enable: %d %s", code, errs)
	}
}

// cycle runs the scheduled task's cycle, and returns what it said and what it
// added to the log.
func (p looped) cycle(args ...string) (out, logged string) {
	p.t.Helper()
	p.still()
	before, _ := os.ReadFile(p.log)
	if len(args) == 0 {
		args = []string{"--unattended"}
	}
	out, errs, code := p.cli(p.t, append([]string{"config", "sync", "--log", p.log}, args...)...)
	if code != 0 {
		p.t.Fatalf("config sync %v: %d %s", args, code, errs)
	}
	after, _ := os.ReadFile(p.log)
	if strings.Contains(string(after)+out, "hunter2") || strings.Contains(string(after)+out, "Bash(") {
		p.t.Errorf("a value is said:\n%s\n%s", out, after)
	}
	return out, strings.TrimPrefix(string(after), string(before))
}

// The scheduled cycle brings together the settings of the profiles this
// machine says, and of no other: both ways, what it captures sent by the next
// one, what waits still waiting, and said in the log as it changes.
func TestTheScheduledCycleAppliesWhatItIsToldTo(t *testing.T) {
	p := newLooped(t)
	set := func(args ...string) string {
		t.Helper()
		out, errs, code := p.cli(t, append([]string{"config", "apply"}, args...)...)
		if code != 0 {
			t.Fatalf("config apply %v: %d %s", args, code, errs)
		}
		return out
	}
	p.declare(`{"language":"en"}`)
	if out, logged := p.cycle(); p.live() != `{"language":"es"}` || strings.Contains(out+logged, "ettings of") {
		t.Errorf("with no profile enabled: %s\n%s%s", p.live(), out, logged)
	}
	// One never applied here is a person's to take on.
	if _, errs, code := p.cli(t, "config", "apply", "--enable", "work"); code != 1 || !strings.Contains(errs, "config apply --profile work --preview") {
		t.Errorf("one never applied: %d %s", code, errs)
	}
	if _, errs, code := p.cli(t, "config", "apply", "--enable", "none"); code != 1 || !strings.Contains(errs, "enables no profile none") {
		t.Errorf("one that is none: %d %s", code, errs)
	}
	has(t, "--enable", set("--enable", "test"), "from now on")
	has(t, "again", set("--enable", "test"), "already")

	// A cycle a person runs does not: they run config apply too.
	if _, logged := p.cycle("--verbose"); p.live() != `{"language":"es"}` || strings.Contains(logged, "settings of") {
		t.Errorf("a person's cycle: %s\n%s", p.live(), logged)
	}
	out, logged := p.cycle()
	if p.live() != `{"language":"en"}` {
		t.Errorf("the file holds %s\n%s", p.live(), out)
	}
	has(t, "the log", logged, "  settings of test\n  written into the file (1): /language\n")
	has(t, "the cycle", out, "Settings of test: written into the file (1): /language")

	// What the app changes goes the other way, and is sent by the next.
	p.write(p.file, `{"language":"fr","verbose":true}`)
	_, logged = p.cycle()
	if !regexp.MustCompile(`  settings of test\n  published /language in profiles/test/settings.json \(capture [0-9a-f]{8}, now [0-9a-f]{8}\)`).MatchString(logged) {
		t.Errorf("the log:\n%s", logged)
	}
	if p.layer() != `{"language":"fr","verbose":true}` {
		t.Errorf("the layer holds %s", p.layer())
	}
	if _, logged = p.cycle(); !strings.Contains(logged, "published 1") || strings.Contains(logged, "settings of") {
		t.Errorf("the next one:\n%s", logged)
	}
	if _, logged = p.cycle(); logged != "" {
		t.Errorf("with nothing new it logs:\n%s", logged)
	}

	// What waits for a word waits, said once.
	p.write(p.file, `{"language":"fr","verbose":true,`+aToken+`}`)
	if _, logged = p.cycle(); !strings.Contains(logged, "  settings of test\n  note: waiting for a word (1): 1 ") {
		t.Errorf("a token: the log\n%s", logged)
	}
	if _, logged = p.cycle(); logged != "" || strings.Contains(p.layer(), "MY_TOKEN") {
		t.Errorf("it waits still: the log\n%s\n%s", logged, p.layer())
	}
	out, _, _ = p.cli(t, "config", "status")
	has(t, "config status", out, ", by the scheduled cycle after each one; ")

	// The entry of the notices goes in with it, and is looked after.
	installed(t, t.TempDir())
	if _, logged = p.cycle(); !strings.Contains(logged, "  the entry of ruki-station notices put in the file") {
		t.Errorf("the entry: the log\n%s", logged)
	}
	if _, err := os.Stat(filepath.Join(p.ruki, "config", "applied", "test", "entry")); err != nil {
		t.Errorf("the entry is not remembered: %v", err)
	}

	// Off, it is left.
	has(t, "--disable", set("--disable", "test"), "from now on")
	has(t, "again", set("--disable", "test"), "already")
	p.declare(`{"language":"pt","verbose":true}`)
	if _, logged = p.cycle(); strings.Contains(p.live(), `"pt"`) || strings.Contains(logged, "written into the file") {
		t.Errorf("disabled: %s\n%s", p.live(), logged)
	}
}

// What keeps the cycle from a profile is said, once, and is no failure of the
// cycle; what is in use is left for the next, with nothing said; a cycle that
// failed, or was never approved, does nothing of it.
func TestWhatKeepsTheScheduledCycleFromAProfile(t *testing.T) {
	p := newLooped(t)
	p.enable()
	p.cycle()
	p.declare(`{"language":"en"}`)
	l, err := lockfile.Acquire(filepath.Join(p.ruki, "config", "applied", "test", "lock"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	if _, logged := p.cycle(); p.live() != `{"language":"es"}` || strings.Contains(logged, "settings of") {
		t.Errorf("in use: %s\n%s", p.live(), logged)
	}
	if took := time.Since(at); took > 40*time.Second {
		t.Errorf("it waited %s", took)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}

	// The group in use by another command: it neither waits nor asks for room.
	st, err := newStation()
	if err != nil {
		t.Fatal(err)
	}
	if l, err = lockfile.Acquire(filepath.Join(p.ruki, "config", "state", "lock")); err != nil {
		t.Fatal(err)
	}
	at = time.Now()
	var list []station.Looped
	err = st.ApplyLoop(context.Background(), func(l station.Looped) { list = append(list, l) })
	if took := time.Since(at); err != nil || len(list) > 0 || p.live() != `{"language":"es"}` || took > 10*time.Second {
		t.Errorf("the group in use: %+v, %v, %s, in %s", list, err, p.live(), took)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}

	p.write(p.file, `{`)
	if _, logged := p.cycle(); !strings.Contains(logged, "  settings of test\n  note: ") || p.live() != "{" {
		t.Errorf("damaged: %s\n%s", p.live(), logged)
	}
	if _, logged := p.cycle(); logged != "" {
		t.Errorf("damaged still, it logs:\n%s", logged)
	}
	p.write(p.file, `{"language":"es"}`)

	// A remote out of reach, and an approval taken back.
	out, _, _ := p.cli(t, "config", "status")
	remote := field(t, out, `Remote: +(\S+)`)
	if err := os.Rename(remote, remote+"-gone"); err != nil {
		t.Fatal(err)
	}
	if _, _, code := p.cli(t, "config", "sync", "--unattended", "--log", p.log); code == 0 || p.live() != `{"language":"es"}` {
		t.Errorf("with the remote gone: %d, %s", code, p.live())
	}
	if err := os.Rename(remote+"-gone", remote); err != nil {
		t.Fatal(err)
	}
	if _, logged := p.cycle(); p.live() != `{"language":"en"}` {
		t.Errorf("once it is back: %s\n%s", p.live(), logged)
	}
	// A group left and joined again forgets the profile: it is met again by a
	// person.
	if err := os.Rename(filepath.Join(p.ruki, "config", "applied"), filepath.Join(p.ruki, "config", "applied-aside")); err != nil {
		t.Fatal(err)
	}
	p.declare(`{"language":"pt"}`)
	if _, logged := p.cycle(); p.live() != `{"language":"en"}` || !strings.Contains(logged, "its first time is a person's") {
		t.Errorf("not known: %s\n%s", p.live(), logged)
	}
	out, _, _ = p.cli(t, "config", "status")
	has(t, "config status", out, "Settings of test: the scheduled cycle is to bring them together, and they were never applied whole here")
}

// Only a scheduled cycle of the config group that ended well and whole goes on
// to the profiles; and without Claude Code nothing is written into a file,
// which is said.
func TestWhatTheLoopFollows(t *testing.T) {
	p := newLooped(t)
	p.enable()
	p.declare(`{"language":"en"}`)
	st, err := newStation()
	if err != nil {
		t.Fatal(err)
	}
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	task, ctx := station.WorkspaceOptions{Unattended: true}, context.Background()
	for name, tc := range map[string]struct {
		ctx context.Context
		g   rootedCmd
		o   station.WorkspaceOptions
		r   reconcile.WorkspaceReport
		err error
	}{
		"a person's":      {ctx: ctx, g: configCmd},
		"one that failed": {ctx: ctx, g: configCmd, o: task, err: errors.New("x")},
		"one cut":         {ctx: ctx, g: configCmd, o: task, r: reconcile.WorkspaceReport{Cut: true}},
		"the workspace's": {ctx: ctx, g: workspaceCmd, o: task},
		"one stopped":     {ctx: stopped, g: configCmd, o: task},
	} {
		var out bytes.Buffer
		settingsLoop(tc.ctx, tc.g, st, tc.o, time.Now(), tc.r, tc.err, p.log, &out, &out)
		if out.Len() > 0 || p.live() != `{"language":"es"}` {
			t.Errorf("%s: %s, %s", name, out.String(), p.live())
		}
	}
	// A person's command that asks for the group is let go first.
	stop := filepath.Join(p.ruki, "config", "stop")
	p.write(stop, fmt.Sprintf(`{"pid":%d,"at":%d}`, os.Getpid()+1, time.Now().Unix()))
	if asked, why := reconcile.StopAsked(stop, time.Now()); !asked {
		t.Fatalf("no request: %s", why)
	}
	settingsLoop(ctx, configCmd, st, task, time.Now(), reconcile.WorkspaceReport{}, nil, "", io.Discard, io.Discard)
	if p.live() != `{"language":"es"}` {
		t.Errorf("with a person waiting: %s", p.live())
	}
	if err := os.Remove(stop); err != nil {
		t.Fatal(err)
	}
	claude := st.ClaudeCode()
	if err := os.Rename(claude, claude+".aside"); err != nil {
		t.Fatal(err)
	}
	applied := regexp.MustCompile(`"applied":"[^"]*"`)
	state := filepath.Join(p.ruki, "config", "applied", "test", "state.json")
	was := applied.FindString(readFile(t, state))
	for _, script := range []bool{false, true} {
		if script {
			p.write(claude, "#!/bin/sh\n")
		}
		var out bytes.Buffer
		settingsLoop(ctx, configCmd, st, task, time.Now(), reconcile.WorkspaceReport{}, nil, "", &out, &out)
		if p.live() != `{"language":"es"}` || !strings.Contains(out.String(), "Settings of test: nothing is written into the file: ") {
			t.Errorf("with no Claude Code, a script %v: %s\n%s", script, p.live(), out.String())
		}
	}
	// It did not end whole, so the notices say it once it is a day; and who
	// enables it is told.
	if now := applied.FindString(readFile(t, state)); now != was {
		t.Errorf("it counts as applied: %s, and was %s", now, was)
	}
	p.cli(t, "config", "apply", "--disable", "test")
	if out, _, _ := p.cli(t, "config", "apply", "--enable", "test"); !strings.Contains(out, "It writes nothing into the file until Claude Code is where it looks for it") {
		t.Errorf("--enable with no Claude Code: %s", out)
	}
}

// What the loop did is said a line each, with no value, and what it has to
// say otherwise apart, as that is the same at each cycle.
func TestWhatTheLoopSays(t *testing.T) {
	t.Parallel()
	gone := core.Plan{Gone: []string{"/a", "/b"}, Held: []core.Held{{Hold: core.Hold{Why: core.Lost}}}}
	const resumed = "published by a run before this one, which did not end: 2 (config apply --profile x --log has them)"
	for name, tc := range map[string]struct {
		r           apply.Result
		err         error
		done, notes []string
	}{
		"nothing": {},
		"a capture": {r: apply.Result{Captured: []apply.Captured{{ID: "0a1b2c3d", Layer: "profiles/x/settings.json", Pointer: "/language", New: `"hunter2"`}}},
			done: []string{"published /language in profiles/x/settings.json (capture 0a1b2c3d, now 4ddbb67b)"}},
		"one taken out": {r: apply.Result{Captured: []apply.Captured{{ID: "0a1b2c3d", Layer: "shared/settings.json", Pointer: "/language", Old: `"hunter2"`}}},
			done: []string{"published /language in shared/settings.json, for every Claude profile (capture 0a1b2c3d, gone)"}},
		"taken up":              {r: apply.Result{Resumed: []string{"/a", "/b"}}, done: []string{resumed}},
		"taken up, in trouble":  {r: apply.Result{Resumed: []string{"/a", "/b"}}, err: errors.New("y"), notes: []string{resumed, "y"}},
		"taken up, over a loss": {r: apply.Result{Resumed: []string{"/a", "/b"}, Plan: gone}, notes: []string{resumed, "the file lost most of what it held (2): nothing is done with it until it is settled"}},
		"written, and then an error": {r: apply.Result{Wrote: []string{"/b", "/a"}}, err: errors.New("y"),
			done: []string{"written into the file (2): /a, /b"}, notes: []string{"y"}},
		"the entry": {r: apply.Result{Entry: apply.EntryPut}, done: []string{"the entry of ruki-station notices put in the file"}},
		"the entry, refused": {r: apply.Result{Entry: apply.EntryRefused},
			notes: []string{"the entry of ruki-station notices not put in the file: Claude Code does not take it with it, or cannot be asked"}},
		"lost": {r: apply.Result{Plan: gone}, notes: []string{"the file lost most of what it held (2): nothing is done with it until it is settled"}},
		"held": {r: apply.Result{Plan: core.Plan{Held: []core.Held{{Hold: core.Hold{Why: core.LooksSecret}}, {Hold: core.Hold{Why: core.WentBack}}, {Hold: core.Hold{Why: core.LooksSecret}}}}},
			notes: []string{"waiting for a word (3): " + counts(map[core.Why]int{core.LooksSecret: 2, core.WentBack: 1})}},
		"unchecked": {r: apply.Result{Unchecked: errors.New("z")}, notes: []string{"nothing is written into the file: z"}},
	} {
		done, notes := saidLooped(station.Looped{ID: "x", Result: tc.r, Err: tc.err})
		if !slices.Equal(done, tc.done) || !slices.Equal(notes, tc.notes) {
			t.Errorf("%s: %q, notes %q", name, done, notes)
		}
	}
}

// Of each profile the log says what was done, and what it has to say when
// that changes, with for how long it said what it said before.
func TestTheLogOfTheSettings(t *testing.T) {
	t.Parallel()
	l := cycleLog{path: filepath.Join(t.TempDir(), "x.log"), limit: 1 << 20}
	at := time.Date(2026, 12, 12, 10, 0, 0, 0, time.Local)
	was := ""
	for i, tc := range []struct {
		of          string
		done, notes []string
		want        string
	}{
		{"a", nil, nil, ""},
		{"a", nil, []string{"n"}, "2026-12-12 10:01:00  a\n  note: n\n"},
		{"b", []string{"d"}, nil, "2026-12-12 10:02:00  b\n  d\n"},
		{"a", nil, []string{"n"}, ""},
		{"a", []string{"d"}, []string{"n"}, "2026-12-12 10:04:00  a\n  d\n"},
		{"b", nil, nil, ""},
		{"a", nil, []string{"m", "n"}, "2026-12-12 10:06:00  a\n  note: m\n  note: n\n  (the notes before were said by 3 cycles, from 2026-12-12 10:01:00 to 2026-12-12 10:04:00)\n"},
		{"a", nil, nil, "2026-12-12 10:07:00  a\n  notes: none now\n"},
		{"a", nil, nil, ""},
	} {
		if err := l.recordSettings(at.Add(time.Duration(i)*time.Minute), tc.of, tc.done, tc.notes); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(l.path)
		if got := strings.TrimPrefix(string(data), was); got != tc.want {
			t.Errorf("%d: %q", i, got)
		}
		was = string(data)
	}
	// What was said last that does not read is said anew.
	if err := l.recordSettings(at, "a", nil, []string{"n"}); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"{", "null"} {
		if err := os.WriteFile(l.path+".settings.last", []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		before := readFile(t, l.path)
		for range 2 {
			if err := l.recordSettings(at, "a", nil, []string{"n"}); err != nil {
				t.Fatal(err)
			}
		}
		if got := strings.TrimPrefix(readFile(t, l.path), before); strings.Count(got, "note: n") != 1 {
			t.Errorf("after %q: %s", text, got)
		}
	}
}

func counts(m map[core.Why]int) string {
	var out []string
	for _, w := range slices.Sorted(maps.Keys(m)) {
		out = append(out, fmt.Sprintf("%d %s", m[w], w))
	}
	return strings.Join(out, "; ")
}
