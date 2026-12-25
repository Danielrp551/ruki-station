package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/talk"
)

// Step 15c (research 79; review 80): the conversations' hooks.

const (
	hookConv = "e5a01462-1111-4222-8333-944445555666"
	hookKey  = "C--src-demo"
)

// window is a conversation's file here, and this program's folder, with what
// a turn left for the hooks.
type window struct {
	t                  *testing.T
	ruki, projects     string
	transcript, file   string
	behind             talk.Behind
	turnsStarted, ends int
	parentAsked        int
}

// newWindow makes a conversation's file, and what a turn found of it: named
// for why, what came said at 14:20 today.
func newWindow(t *testing.T, why string) *window {
	t.Helper()
	return newWindowAt(t, filepath.Join(t.TempDir(), "ruki"), why)
}

// newWindowAt is newWindow, this program's folder ruki.
func newWindowAt(t *testing.T, ruki, why string) *window {
	t.Helper()
	w := &window{t: t, ruki: ruki, projects: filepath.Join(t.TempDir(), "projects")}
	w.file = hookKey + "/" + hookConv + ".jsonl"
	w.transcript = filepath.Join(w.projects, hookKey, hookConv+".jsonl")
	if err := os.MkdirAll(filepath.Dir(w.transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.transcript, []byte(`{"type":"user","uuid":"u1","message":{"content":"hello"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	real, err := claudestate.RealPath(w.projects)
	if err != nil {
		t.Fatal(err)
	}
	n, err := talk.LeftOf(w.transcript, w.file, 0, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	last := time.Date(time.Now().Year(), time.Now().Month(), time.Now().Day(), 14, 20, 0, 0, time.Local)
	now := time.Now()
	w.behind = talk.Behind{At: now.UnixNano(), Until: now.Add(talk.BehindFor).UnixNano(), Placing: true, Projects: real, Entries: []talk.BehindEntry{{
		File: w.file, ID: n.ID, Size: n.Size, Why: why, Judged: now.UnixNano(),
		Came: talk.Came{UUID: "p1", Machine: "bbbbbbbb", First: last.UnixNano(), Last: last.UnixNano()},
	}}}
	w.save()
	wasExit, wasTurn, wasBegun, wasParent := talkExit, startTurn, hookBegun, parentPID
	talkExit = func() { w.ends++ }
	startTurn = func(time.Duration) error { w.turnsStarted++; return nil }
	hookBegun = time.Now
	parentPID = func() int { w.parentAsked++; return os.Getppid() }
	t.Cleanup(func() { talkExit, startTurn, hookBegun, parentPID = wasExit, wasTurn, wasBegun, wasParent })
	t.Setenv("CLAUDE_CODE_SESSION_ATTENDED", "1")
	t.Setenv("RUKI_LAUNCH_PARENT", "")
	return w
}

func (w *window) save() {
	w.t.Helper()
	data, err := json.Marshal(w.behind)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(w.ruki, "talk"), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.ruki, "talk", "behind.json"), data, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// input is a hook's input of event, with fields after the transcript's.
func (w *window) input(event string, fields ...string) string {
	in := fmt.Sprintf(`{"session_id":"s-1","transcript_path":%q,"cwd":"C:\\src\\demo","hook_event_name":%q`, w.transcript, event)
	for i := 0; i+1 < len(fields); i += 2 {
		v, _ := json.Marshal(fields[i+1])
		in += fmt.Sprintf(`,%q:%s`, fields[i], v)
	}
	return in + "}"
}

// hook runs the conversations' hook with input; it must end well and say
// nothing on the error stream.
func (w *window) hook(input string) map[string]string {
	w.t.Helper()
	var out, errs bytes.Buffer
	if code := noticesRun([]string{"--hook", "--home", w.ruki, "--talk"}, strings.NewReader(input), &out, &errs); code != 0 || errs.Len() > 0 {
		w.t.Fatalf("ended with %d: %s", code, errs.String())
	}
	if out.Len() == 0 {
		return nil
	}
	var v map[string]string
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		w.t.Fatalf("%v: %s", err, out.String())
	}
	return v
}

func (w *window) prompt(words string) map[string]string {
	w.t.Helper()
	return w.hook(w.input("UserPromptSubmit", "prompt_id", "x", "permission_mode", "default", "prompt", words))
}

// A prompt typed in a window behind is stopped with the words, and so a
// command; what Claude Code starts by itself goes: a report, a message of
// another session, a tag of a kind not measured, a cron's firing.
func TestAPromptInAWindowBehindIsStopped(t *testing.T) {
	w := newWindow(t, talk.WhyBehind)
	got := w.prompt("go on with the payments module")
	if got["decision"] != "block" {
		t.Fatalf("%v", got)
	}
	for _, want := range []string{"went on at your other machine (its last word there at 14:20)", "Ctrl+U", "/exit", "in a minute or two", "(claude --resume " + hookConv + ")"} {
		if !strings.Contains(got["reason"], want) {
			t.Errorf("no %q in %q", want, got["reason"])
		}
	}
	if got := w.prompt("/review the module"); got["decision"] != "block" {
		t.Errorf("a command: %v", got)
	}
	// Stopped again, the same words (D15c-5).
	if got := w.prompt("go on with the payments module"); got["decision"] != "block" {
		t.Errorf("again: %v", got)
	}
	for _, auto := range []string{"<task-notification>\n<task-id>b1</task-id>", `<cross-session-message from="x">hi</cross-session-message>`, "<a-kind-to-come attr=1>", "  <task-notification>"} {
		if got := w.prompt(auto); got != nil {
			t.Errorf("%q: %v", auto, got)
		}
	}
	// A cron's firing: the transcript ends with its line.
	f, err := os.OpenFile(w.transcript, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"system","subtype":"scheduled_task_fire","uuid":"f1"}` + "\n")
	_ = f.Close()
	if got := w.prompt("check the deploy"); got != nil {
		t.Errorf("a cron: %v", got)
	}
	if w.ends != 0 {
		t.Errorf("out of time %d times", w.ends)
	}
}

// A long prompt is read as far as it needs: stopped all the same (S4).
func TestALongPromptIsStopped(t *testing.T) {
	w := newWindow(t, talk.WhyBehind)
	long := strings.Repeat("words, ", 200<<10/7)
	if got := w.prompt(long); got["decision"] != "block" {
		t.Fatalf("%v", got)
	}
	// The prompt not last: what follows is read too.
	in := strings.TrimSuffix(w.input("UserPromptSubmit", "prompt", long), "}") + `,"session_title":"x","later":{"a":[1,"}"]}}`
	if got := w.hook(in); got["decision"] != "block" {
		t.Fatalf("not last: %v", got)
	}
}

// In print mode the words are for a program (S12).
func TestAPromptOfClaudePIsStoppedForAProgram(t *testing.T) {
	w := newWindow(t, talk.WhyBehind)
	t.Setenv("CLAUDE_CODE_SESSION_ATTENDED", "0")
	if got := w.prompt("go on"); got["decision"] != "block" || got["reason"] != unattendedSaid {
		t.Fatalf("%v", got)
	}
}

// What lets a prompt go: nothing named, past its time, placing off, another
// projects folder, another file under the name, what came added, a window
// that is not the one that read before writing.
func TestWhatLetsAPromptGo(t *testing.T) {
	for name, set := range map[string]func(w *window){
		"not named": func(w *window) {
			w.behind.Entries[0].File = hookKey + "/0f40c9db-1111-4222-8333-944445555666.jsonl"
			w.save()
		},
		"past its time": func(w *window) {
			w.behind.At, w.behind.Until = time.Now().Add(-10*time.Minute).UnixNano(), time.Now().Add(-5*time.Minute).UnixNano()
			w.save()
		},
		"placing off":             func(w *window) { w.behind.Placing = false; w.save() },
		"another projects folder": func(w *window) { w.behind.Projects = filepath.Join(filepath.Dir(w.projects), "other"); w.save() },
		"none left":               func(w *window) { _ = os.Remove(filepath.Join(w.ruki, "talk", "behind.json")) },
		"empty":                   func(w *window) { _ = os.WriteFile(filepath.Join(w.ruki, "talk", "behind.json"), nil, 0o600) },
		"that does not read":      func(w *window) { _ = os.WriteFile(filepath.Join(w.ruki, "talk", "behind.json"), []byte("{x"), 0o600) },
		"another file": func(w *window) {
			// The old one kept under another name while the new is made: a
			// system that hands a file's index out again (Linux) gives the
			// new one another identity all the same.
			data, err := os.ReadFile(w.transcript)
			if err != nil {
				w.t.Fatal(err)
			}
			if err := os.Rename(w.transcript, w.transcript+".old"); err != nil {
				w.t.Fatal(err)
			}
			if err := os.WriteFile(w.transcript, data, 0o600); err != nil {
				w.t.Fatal(err)
			}
			if n, err := talk.LeftOf(w.transcript, w.file, 0, "", time.Now()); err != nil || n.ID == w.behind.Entries[0].ID {
				w.t.Fatalf("not another file: %+v %v", n, err)
			}
		},
		"what came added": func(w *window) {
			f, _ := os.OpenFile(w.transcript, os.O_APPEND|os.O_WRONLY, 0)
			_, _ = f.WriteString(`{"type":"queue-operation"}` + "\n" + `{"type":"user","uuid":"p1"}` + "\n")
			_ = f.Close()
		},
		"a reason of a release to come": func(w *window) { w.behind.Entries[0].Why = "behind-of-a-release-to-come"; w.save() },
		"held longer than a turn writes": func(w *window) {
			w.behind.At, w.behind.Until = time.Now().Add(-6*time.Minute).UnixNano(), time.Now().Add(30*24*time.Hour).UnixNano()
			w.save()
		},
		"read before writing by another window": func(w *window) {
			w.behind.Entries[0].Why, w.behind.Entries[0].Windows = talk.WhyReadBefore, []talk.Window{{PID: os.Getppid() + 1}}
			w.save()
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWindow(t, talk.WhyBehind)
			set(w)
			if got := w.prompt("go on"); got != nil {
				t.Fatalf("%v", got)
			}
		})
	}
	// Its own window is stopped.
	w := newWindow(t, talk.WhyReadBefore)
	w.behind.Entries[0].Windows = []talk.Window{{PID: os.Getppid()}}
	w.save()
	if got := w.prompt("go on"); got["decision"] != "block" {
		t.Fatalf("its own window: %v", got)
	}
	// Lines the window wrote after the size judged, of no node of what came:
	// still behind.
	w = newWindow(t, talk.WhyPartedSilent)
	f, _ := os.OpenFile(w.transcript, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString(`{"type":"system","subtype":"informational","uuid":"i1"}` + "\n")
	_ = f.Close()
	if got := w.prompt("go on"); got["decision"] != "block" {
		t.Fatalf("its own lines after: %v", got)
	}
}

// A window that parted is told once a session, and its prompts go (D15c-7);
// the marks are a hundred at the most.
func TestAWindowThatPartedIsToldOnce(t *testing.T) {
	w := newWindow(t, talk.WhyParted)
	got := w.prompt("go on")
	if got["decision"] != "" || !strings.Contains(got["systemMessage"], "two conversations now") || !strings.Contains(got["systemMessage"], "14:20") {
		t.Fatalf("%v", got)
	}
	if got := w.prompt("go on"); got != nil {
		t.Fatalf("again: %v", got)
	}
	said := filepath.Join(w.ruki, "talk", "told")
	for i := range saidMost + 5 {
		if err := os.WriteFile(filepath.Join(said, fmt.Sprintf("s-old-%d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	in := strings.Replace(w.input("UserPromptSubmit", "prompt", "go on"), `"s-1"`, `"s-2"`, 1)
	if got := w.hook(in); !strings.Contains(got["systemMessage"], "two conversations") {
		t.Fatalf("another session: %v", got)
	}
	if entries, err := os.ReadDir(said); err != nil || len(entries) > saidMost {
		t.Fatalf("%d marks, %v", len(entries), err)
	}
	if _, err := os.Stat(filepath.Join(said, "s-2")); err != nil {
		t.Fatal(err)
	}
}

// /compact asked for in a window named is stopped with the same words; one
// Claude Code starts by itself goes; so does any in a window that parted.
func TestACompactInAWindowBehindIsStopped(t *testing.T) {
	w := newWindow(t, talk.WhyPartedSilent)
	if got := w.hook(w.input("PreCompact", "trigger", "manual", "custom_instructions", "")); got["decision"] != "block" || !strings.Contains(got["reason"], "/exit") {
		t.Fatalf("%v", got)
	}
	if got := w.hook(w.input("PreCompact", "trigger", "auto")); got != nil {
		t.Fatalf("auto: %v", got)
	}
	w = newWindow(t, talk.WhyParted)
	if got := w.hook(w.input("PreCompact", "trigger", "manual")); got != nil {
		t.Fatalf("parted: %v", got)
	}
}

// At /exit in a window named, a note is left and the turn started; at any
// other end, or in a window not named, nothing.
func TestANoteIsLeftAtExit(t *testing.T) {
	w := newWindow(t, talk.WhyBehind)
	if got := w.hook(w.input("SessionEnd", "reason", "clear")); got != nil || w.turnsStarted != 0 {
		t.Fatalf("/clear: %v, %d", got, w.turnsStarted)
	}
	note := filepath.Join(w.ruki, "talk", "exits", hookConv+".json")
	if _, err := os.Stat(note); err == nil {
		t.Fatal("a note at /clear")
	}
	if got := w.hook(w.input("SessionEnd", "reason", "prompt_input_exit")); got != nil || w.turnsStarted != 1 {
		t.Fatalf("/exit: %v, %d", got, w.turnsStarted)
	}
	data, err := os.ReadFile(note)
	if err != nil {
		t.Fatal(err)
	}
	var n talk.Left
	if err := json.Unmarshal(data, &n); err != nil || n.File != w.file || n.PID != os.Getppid() || n.ID != w.behind.Entries[0].ID || n.Size != w.behind.Entries[0].Size {
		t.Fatalf("%+v %v", n, err)
	}
	w = newWindow(t, talk.WhyParted)
	if w.hook(w.input("SessionEnd", "reason", "prompt_input_exit")); w.turnsStarted != 0 {
		t.Fatal("parted: a turn started")
	}
}

// As a conversation named opens, a word on the screen alone: at startup and
// resume, not after a compaction, nor of one that parted; and only in a
// profile with the conversations' hooks on, where the stop and the note at
// /exit make its words true (the review of 15c, F5).
func TestAWordAsAWindowBehindOpens(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	installed(t, t.TempDir())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p.does()
	w := newWindowAt(t, p.ruki, talk.WhyBehind)
	test := filepath.Dir(p.file)
	open := func(dir, source string) (said, context string) {
		t.Helper()
		t.Setenv("USERPROFILE", p.home)
		t.Setenv("HOME", p.home)
		t.Setenv("CLAUDE_CONFIG_DIR", dir)
		defer t.Setenv("CLAUDE_CONFIG_DIR", "")
		var out, errs bytes.Buffer
		if code := noticesRun([]string{"--hook", "--home", w.ruki}, strings.NewReader(w.input("SessionStart", "source", source)), &out, &errs); code != 0 || errs.Len() > 0 {
			t.Fatalf("%d %s", code, errs.String())
		}
		if out.Len() == 0 {
			return "", ""
		}
		var v struct {
			Message string `json:"systemMessage"`
			Hook    struct {
				Context string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(out.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v.Message, v.Hook.Context
	}
	const word = "this window does not have it. Leave with /exit and open it again in a minute or two."
	if said, _ := open(test, "startup"); strings.Contains(said, word) {
		t.Fatalf("with the hooks off: %s", said)
	}
	without := p.live()
	if _, errs, code := p.cli(t, "notices", "--install", "--talk", "--profile", "test", "--claude", exe); code != 0 {
		t.Fatalf("--install --talk: %d %s", code, errs)
	}
	for _, source := range []string{"startup", "resume"} {
		if said, context := open(test, source); !strings.HasPrefix(said, "Ruki Station: this conversation went on at your other machine") || !strings.Contains(said, word) || strings.Contains(context, "window") {
			t.Errorf("%s: %q, for Claude %q", source, said, context)
		}
	}
	if said, _ := open(test, "compact"); strings.Contains(said, word) {
		t.Errorf("compact: %s", said)
	}
	if said, _ := open(filepath.Join(p.home, ".claude-work"), "resume"); strings.Contains(said, word) {
		t.Errorf("another profile: %s", said)
	}
	w.behind.Entries[0].Why = talk.WhyParted
	w.save()
	if said, _ := open(test, "resume"); strings.Contains(said, word) {
		t.Errorf("parted: %s", said)
	}
	// The switch on, and this machine's file without the hooks: no word (the
	// review of 15c, G2).
	w.behind.Entries[0].Why = talk.WhyBehind
	w.save()
	p.write(p.file, without)
	if said, _ := open(test, "resume"); strings.Contains(said, word) {
		t.Errorf("with no hooks here: %s", said)
	}
}

// Whatever is wrong, the hook ends well and silent: no input, one that does
// not read, flags of a release to come, a home that is none; and out of
// time, it ends the process, once, writing nothing after.
func TestTheTalkHookIsNeverInTheWay(t *testing.T) {
	w := newWindow(t, talk.WhyBehind)
	for name, tc := range map[string]struct {
		args []string
		in   io.Reader
	}{
		"no input":           {[]string{"--hook", "--home", w.ruki, "--talk"}, never{}},
		"an input of not":    {[]string{"--hook", "--home", w.ruki, "--talk"}, strings.NewReader("\x00{")},
		"an input cut short": {[]string{"--hook", "--home", w.ruki, "--talk"}, strings.NewReader(`{"session_id":"s","prompt":"go`)},
		"a flag to come":     {[]string{"--hook", "--home", w.ruki, "--talk", "--later"}, strings.NewReader(w.input("UserPromptSubmit", "prompt", "go on"))},
		"no home":            {[]string{"--hook", "--talk"}, strings.NewReader(w.input("UserPromptSubmit", "prompt", "go on"))},
		"an event not known": {[]string{"--hook", "--home", w.ruki, "--talk"}, strings.NewReader(w.input("Stop"))},
	} {
		var out, errs bytes.Buffer
		at := time.Now()
		if code := noticesRun(tc.args, tc.in, &out, &errs); code != 0 || out.Len()+errs.Len() > 0 {
			t.Errorf("%s: %d %s%s", name, code, out.String(), errs.String())
		}
		if took := time.Since(at); took > talkInputWait+time.Second {
			t.Errorf("%s took %s", name, took)
		}
	}
	var out bytes.Buffer
	h := &talkHookRun{home: w.ruki, out: &out}
	h.outOfTime()
	h.say(map[string]string{"decision": "block"})
	h.outOfTime()
	if w.ends != 1 || out.Len() != 0 {
		t.Errorf("out of time: %d ends, %q", w.ends, out.String())
	}
	h = &talkHookRun{home: w.ruki, out: &out}
	h.say(map[string]string{"decision": "block"})
	h.outOfTime()
	if w.ends != 1 || !strings.Contains(out.String(), "block") {
		t.Errorf("said first: %d ends, %q", w.ends, out.String())
	}
}

// An input is read key by key: its strings as far as they are kept, every
// escape, values of other kinds passed over.
func TestTheHookInputIsReadKeyByKey(t *testing.T) {
	t.Parallel()
	in, err := readTalkInput(strings.NewReader(`{"session_id":"s\u002d1","n":12.5,"o":{"a":["}",{}],"b":null},"transcript_path":"C:\\x\\y.jsonl","t":true,` +
		`"hook_event_name":"UserPromptSubmit","prompt":"\ud83d\ude00 <task-notification>` + strings.Repeat("x", 1000) + `"}`))
	if err != nil || in.SessionID != "s-1" || in.TranscriptPath != `C:\x\y.jsonl` || in.Event != "UserPromptSubmit" || !strings.HasPrefix(in.Prompt, "\U0001f600 <task-notification>") || len(in.Prompt) > promptKept {
		t.Fatalf("%+v %v", in, err)
	}
	for _, bad := range []string{"", "[]", `{"a"}`, `{"a":"b"`, `{"a":"\q"}`, `{"a":1 "b":2}`, "{\"a\":\"\x01\"}"} {
		if _, err := readTalkInput(strings.NewReader(bad)); err == nil {
			t.Errorf("%q reads", bad)
		}
	}
	if in, err := readTalkInput(strings.NewReader(" {\n} ")); err != nil || in != (talkInput{}) {
		t.Errorf("an empty object: %+v %v", in, err)
	}
}

// The launcher a session was opened with is named by its environment, and
// claude where it tells none.
func TestTheLauncherNamed(t *testing.T) {
	t.Setenv("RUKI_LAUNCH_PARENT", "")
	if got := launcherName(); got != "claude" {
		t.Errorf("none: %s", got)
	}
	t.Setenv("RUKI_LAUNCH_PARENT", fmt.Sprint(os.Getpid()))
	if got := launcherName(); got != "claude" {
		t.Errorf("a program that is no launcher: %s", got)
	}
}

// The last word is said in local time, with the date when it is not today.
func TestTheLastWord(t *testing.T) {
	t.Parallel()
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 9, 5, 0, 0, time.Local)
	if got := lastWord(talk.Came{Last: today.UnixNano()}); got != " (its last word there at 09:05)" {
		t.Errorf("today: %q", got)
	}
	before := today.AddDate(0, 0, -3)
	if got := lastWord(talk.Came{First: before.UnixNano()}); got != " (its last word there on "+before.Format("2006-01-02")+" at 09:05)" {
		t.Errorf("before: %q", got)
	}
	if got := lastWord(talk.Came{}); got != "" {
		t.Errorf("none: %q", got)
	}
}

// The conversations' hooks go into a profile only once the owner turns them
// on for it (research 79): config apply never adds them before; --install
// --talk turns them on for every machine and puts them here, checked by
// Claude Code; config apply keeps them then; --uninstall --talk takes them
// out alone and turns them off; --uninstall takes all out.
func TestTheConversationsHooksInAProfile(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	installed(t, t.TempDir())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p.does()
	if live := p.live(); strings.Contains(live, "--talk") || !strings.Contains(live, `"notices","--hook"`) {
		t.Fatalf("an apply with them off: %s", live)
	}
	declared := func() string {
		data, _ := os.ReadFile(filepath.Join(p.root, "profiles", "test", "profile.json"))
		return string(data)
	}
	out, errs, code := p.cli(t, "notices", "--install", "--talk", "--profile", "test", "--preview", "--claude", exe)
	if code != 0 || !strings.Contains(out, "would be put in the file") || strings.Contains(p.live(), "--talk") || strings.Contains(declared(), "talk") {
		t.Fatalf("--preview: %d %s%s", code, errs, out)
	}
	out, errs, code = p.cli(t, "notices", "--install", "--talk", "--profile", "test", "--claude", exe)
	if code != 0 || !strings.Contains(out, "the conversations' hooks are put in the file") || !strings.Contains(out, "on for the profile test") {
		t.Fatalf("--install --talk: %d %s%s", code, errs, out)
	}
	live := p.live()
	for _, want := range []string{`"UserPromptSubmit"`, `"PreCompact"`, `"manual"`, `"SessionEnd"`, `"notices","--hook"`} {
		if !strings.Contains(live, want) {
			t.Errorf("no %s in %s", want, live)
		}
	}
	if strings.Count(live, `"--talk"`) != 3 || !strings.Contains(declared(), `"talk": true`) {
		t.Fatalf("the file holds %s, declared %s", live, declared())
	}
	p.does()
	if got := p.live(); strings.Count(got, `"--talk"`) != 3 {
		t.Fatalf("an apply with them on: %s", got)
	}
	if strings.Contains(p.layer(), "hooks") {
		t.Errorf("they are declared: %s", p.layer())
	}
	p.still()
	out, errs, code = p.cli(t, "notices", "--uninstall", "--talk", "--profile", "test")
	if code != 0 || !strings.Contains(out, "taken out of the file") || !strings.Contains(out, "off for the profile test") {
		t.Fatalf("--uninstall --talk: %d %s%s", code, errs, out)
	}
	if got := p.live(); strings.Contains(got, "--talk") || !strings.Contains(got, `"notices","--hook"`) || strings.Contains(declared(), "talk") {
		t.Fatalf("the file holds %s, declared %s", got, declared())
	}
	p.does()
	if got := p.live(); strings.Contains(got, "--talk") {
		t.Fatalf("an apply put them back: %s", got)
	}
	if _, errs, code := p.cli(t, "notices", "--install", "--talk", "--profile", "test", "--claude", exe); code != 0 {
		t.Fatalf("again: %d %s", code, errs)
	}
	p.still()
	if out, errs, code := p.cli(t, "notices", "--uninstall", "--all"); code != 0 || !strings.Contains(out, "taken out of the file") {
		t.Fatalf("--uninstall --all: %d %s%s", code, errs, out)
	}
	if got := p.live(); strings.Contains(got, "ruki-station") {
		t.Fatalf("the file holds %s", got)
	}
	for _, args := range [][]string{{"--talk", "--off", "--profile", "test"}, {"--talk", "--on", "--profile", "test"}, {"--uninstall", "--talk", "--all"}} {
		if _, errs, code := p.cli(t, append([]string{"notices"}, args...)...); code != 2 || !strings.Contains(errs, "usage: ruki-station notices") {
			t.Errorf("%v: %d %s", args, code, errs)
		}
	}
}

// A paste is a person's prompt, though it begins with a tag: stopped, as
// Claude Code hands a long one to the hook (the review of 15c, F1; lab q1,
// hkq.log); a short one has no tag, and words typed before one begin with
// them. What Claude Code starts by itself still goes.
func TestAPasteIsStopped(t *testing.T) {
	w := newWindow(t, talk.WhyBehind)
	var lines []string
	for i := range 40 {
		lines = append(lines, fmt.Sprintf("WORD-pasted line %d of a long paste", i))
	}
	paste := `<pasted_content id="945b">` + "\n" + strings.Join(lines, "\n")
	for name, prompt := range map[string]string{
		"a paste alone":            "\n\n" + paste,
		"typed words, then":        "WORD-typed-first \n\n" + paste,
		"a short paste":            "WORD-short-paste",
		"a paste of another case":  "  <PASTED_CONTENT id=\"1\">x",
		"a paste, the tag closing": "<pasted_content>x",
	} {
		if got := w.prompt(prompt); got["decision"] != "block" {
			t.Errorf("%s: %v", name, got)
		}
	}
	for _, auto := range []string{"<task-notification>\n<task-id>b1</task-id>", "\n<cross-session-message from=\"x\">", "<pasted_contents_of_a_kind_to_come>"} {
		if got := w.prompt(auto); got != nil {
			t.Errorf("%q: %v", auto, got)
		}
	}
}

// A prompt's hook asks for its parent's pid only where an entry needs it (a
// window that read before writing), and a time written by an earlier build
// lets the prompt go with nothing logged (the review of 15c, F2).
func TestThePromptsCommonPathIsCheap(t *testing.T) {
	w := newWindow(t, talk.WhyBehind)
	if got := w.prompt("go on"); got["decision"] != "block" || w.parentAsked != 0 {
		t.Fatalf("%v, the parent asked %d times", got, w.parentAsked)
	}
	w.behind.Entries[0].Why, w.behind.Entries[0].Windows = talk.WhyReadBefore, []talk.Window{{PID: os.Getppid()}}
	w.save()
	if got := w.prompt("go on"); got["decision"] != "block" || w.parentAsked != 1 {
		t.Fatalf("%v, the parent asked %d times", got, w.parentAsked)
	}
	old := fmt.Sprintf(`{"at":"2026-12-23T17:00:00-05:00","until":"2026-12-23T17:05:00-05:00","placing":true,"projects":%q,"entries":[{"file":%q,"id":"x","size":1,"why":"behind","judged":"2026-12-23T17:00:00-05:00"}]}`, w.behind.Projects, w.file)
	if err := os.WriteFile(filepath.Join(w.ruki, "talk", "behind.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := w.prompt("go on"); got != nil {
		t.Fatalf("an earlier build's: %v", got)
	}
	if _, err := os.Stat(filepath.Join(w.ruki, "config", "notices.log")); err == nil {
		t.Fatal("logged")
	}
	// The process was made before its package began, where the system says
	// (the review of 15c, G7).
	if begun := processBegun(); begun.IsZero() || begun.After(processStarted) || runtime.GOOS == "windows" && !begun.Before(processStarted) {
		t.Errorf("the process began %v, its package %v", begun, processStarted)
	}
	if talkBudget < 2*time.Second || talkEndBudget < 2*time.Second {
		t.Errorf("the budgets: %s, %s", talkBudget, talkEndBudget)
	}
}

// No note is left for a parent that is not known: the turn waits as always
// (the review of 15c, F8).
func TestNoNoteForAParentNotKnown(t *testing.T) {
	w := newWindow(t, talk.WhyBehind)
	parentPID = func() int { return -1 }
	if got := w.hook(w.input("SessionEnd", "reason", "prompt_input_exit")); got != nil || w.turnsStarted != 0 {
		t.Fatalf("%v, %d", got, w.turnsStarted)
	}
	if entries, _ := os.ReadDir(filepath.Join(w.ruki, "talk", "exits")); len(entries) != 0 {
		t.Fatalf("a note: %v", entries)
	}
}

// The reader's corners: a byte order mark, half a pair alone, a character
// that does not fit leaves out all after it (the review of 15c, F9).
func TestTheHookInputsCorners(t *testing.T) {
	t.Parallel()
	in, err := readTalkInput(strings.NewReader("\xef\xbb\xbf" + `{"session_id":"s","prompt":"\ud83d\u0041bc \ud83d\ud83d\ude00 \udc00"}`))
	if err != nil || in.SessionID != "s" || in.Prompt != "\uFFFDAbc \uFFFD\U0001F600 \uFFFD" {
		t.Fatalf("%q %v", in.Prompt, err)
	}
	cut, err := readTalkInput(strings.NewReader(`{"prompt":"` + strings.Repeat("x", promptKept-2) + `\u00e9\u00e9 and more"}`))
	if err != nil || cut.Prompt != strings.Repeat("x", promptKept-2)+"\u00e9" {
		t.Fatalf("%q %v", cut.Prompt, err)
	}
	gap, err := readTalkInput(strings.NewReader(`{"prompt":"` + strings.Repeat("x", promptKept-1) + `\u00e9y"}`))
	if err != nil || gap.Prompt != strings.Repeat("x", promptKept-1) {
		t.Fatalf("a gap: %q %v", gap.Prompt, err)
	}
}

// The launcher said is the one that started this session's profile: one whose
// .launch names another, or none, is not (the review of 15c, F11).
func TestTheLauncherSaidIsTheSessions(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("launchers are Windows' alone (cmd/ruki-launch): elsewhere a session is told claude")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "ruki-launchers")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "claude-test"
	program := filepath.Join(dir, name+filepath.Ext(self))
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, data, 0o700); err != nil {
		t.Fatal(err)
	}
	profile := t.TempDir()
	f, _ := json.Marshal(map[string]any{"format": 1, "tool": "claude", "program": self, "config_dir": profile, "unset": []string{}})
	if err := os.WriteFile(filepath.Join(dir, name+".launch"), f, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), program) //nolint:gosec // G204: the test binary's copy
	cmd.Env = append(os.Environ(), "RUKI_FAKE_CLAUDE=sleep")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	t.Setenv("RUKI_LAUNCH_PARENT", fmt.Sprint(cmd.Process.Pid))
	t.Setenv("CLAUDE_CONFIG_DIR", profile)
	if got := launcherName(); got != name {
		t.Errorf("its own: %s", got)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	if got := launcherName(); got != "claude" {
		t.Errorf("another profile's: %s", got)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if got := launcherName(); got != "claude" {
		t.Errorf("the default profile: %s", got)
	}
}

// What a turn left is cleared by an uninstall, never by an install (the
// review of 15c, F13); and the conversations' hooks are turned on for every
// machine only once this machine's file took them (F14).
func TestTurnedOnOnlyOnceTheFileTookThem(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es","a":1,"b":2}`)
	installed(t, t.TempDir())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p.does()
	w := newWindowAt(t, p.ruki, talk.WhyBehind)
	held := func() bool {
		b, err := talk.ReadBehind(filepath.Join(p.ruki, "talk", "behind.json"))
		return err == nil && b.Holds(time.Now())
	}
	p.still()
	if _, errs, code := p.cli(t, "notices", "--install", "--profile", "test", "--claude", exe); code != 0 || !held() {
		t.Fatalf("--install: %d %s, held %v", code, errs, held())
	}
	declared := func() string {
		data, _ := os.ReadFile(filepath.Join(p.root, "profiles", "test", "profile.json"))
		return string(data)
	}
	// A file with a hook of its own for a change of its settings is refused:
	// nothing is turned on.
	p.write(p.file, `{"language":"es","a":1,"b":2,"hooks":{"ConfigChange":[{"hooks":[]}]}}`)
	p.still()
	out, errs, code := p.cli(t, "notices", "--install", "--talk", "--profile", "test", "--claude", exe)
	if code != 1 || !strings.Contains(errs, "ConfigChange") || strings.Contains(declared(), "talk") || strings.Contains(out, "They are on") {
		t.Fatalf("refused here: %d %s%s, declared %s", code, errs, out, declared())
	}
	p.write(p.file, `{"language":"es","a":1,"b":2}`)
	p.still()
	if _, errs, code := p.cli(t, "notices", "--install", "--talk", "--profile", "test", "--claude", exe); code != 0 || !strings.Contains(declared(), `"talk": true`) {
		t.Fatalf("taken here: %d %s, declared %s", code, errs, declared())
	}
	w.save()
	p.still()
	if _, errs, code := p.cli(t, "notices", "--uninstall", "--talk", "--profile", "test"); code != 0 || held() {
		t.Fatalf("--uninstall --talk: %d %s, held %v", code, errs, held())
	}
}

// An uninstall turns the hooks off for every machine first: when they cannot
// be taken out of this machine's file now (it has another name), they are off
// all the same, and it is said that the next config apply takes them out (the
// review of 15c, G6).
func TestAnUninstallTurnsThemOffFirst(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	installed(t, t.TempDir())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p.does()
	if _, errs, code := p.cli(t, "notices", "--install", "--talk", "--profile", "test", "--claude", exe); code != 0 {
		t.Fatalf("--install --talk: %d %s", code, errs)
	}
	if err := os.Link(p.file, p.file+".other"); err != nil {
		t.Skip("no hard links here:", err)
	}
	p.still()
	_, errs, code := p.cli(t, "notices", "--uninstall", "--talk", "--profile", "test")
	data, _ := os.ReadFile(filepath.Join(p.root, "profiles", "test", "profile.json"))
	if code != 1 || !strings.Contains(errs, "the next config apply takes them out") || strings.Contains(string(data), "talk") {
		t.Fatalf("%d %s, declared %s", code, errs, data)
	}
}

// What is left of the budget is never more than it, whatever the clock did
// since the process was made (the review of 15c, G4).
func TestTheBudgetIsNeverLonger(t *testing.T) {
	was := hookBegun
	t.Cleanup(func() { hookBegun = was })
	hookBegun = func() time.Time { return time.Now().Add(time.Hour) }
	if got := budgetLeft(2 * time.Second); got != 2*time.Second {
		t.Errorf("made in the future: %s", got)
	}
	hookBegun = func() time.Time { return time.Now().Add(-3 * time.Second) }
	if got := budgetLeft(2 * time.Second); got != 0 {
		t.Errorf("made long ago: %s", got)
	}
	hookBegun = func() time.Time { return time.Now().Add(-500 * time.Millisecond) }
	if got := budgetLeft(2 * time.Second); got <= time.Second || got > 1500*time.Millisecond {
		t.Errorf("made a moment ago: %s", got)
	}
}
