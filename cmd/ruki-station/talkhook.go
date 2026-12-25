package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/launch"
	"github.com/Danielrp551/ruki-station/internal/station"
	"github.com/Danielrp551/ruki-station/internal/talk"
)

// The conversations' hooks (research 79, 15c): notices --hook --home <home>
// --talk, in exec form, at each prompt (UserPromptSubmit), at a /compact a
// person asked for (PreCompact, manual) and at a session's end (SessionEnd),
// in a profile the owner turned them on for. A release that does not know
// --talk ends at once, well and silent (R5).
//
// In a window behind what another machine said, a prompt typed is stopped
// and the person told how to go on; what Claude Code starts by itself goes
// (D15-4). In one that already parted, a word, once for each conversation
// (a session keeps its id across --resume). At /exit, a note that
// lets the next turn place at once, and that turn started. Whatever goes
// wrong lets the prompt go: exit 0, nothing on the error stream, the reason
// in the notices' log.

// processStarted is about when this process began, where its creation's
// time cannot be read.
var processStarted = time.Now()

// The hook's times, from the process's own creation; a test sets its own. A
// machine at full load once lost half of its stops at 300 ms (the review of
// 15c, F2): a prompt held a moment more is better than a stop lost.
var (
	// hookBegun is when the hook's time is counted from.
	hookBegun = processBegun
	// talkBudget is what a prompt or a /compact waits for the hook, at the
	// most, and talkEndBudget a session's end.
	talkBudget    = 2 * time.Second
	talkEndBudget = 2 * time.Second
	// talkInputWait is how long its input is waited for.
	talkInputWait = time.Second
	// parentPID is the hook's parent's pid, Claude Code's (R1): asked only
	// where it is needed, as it costs a list of every process on Windows.
	parentPID = os.Getppid
	// talkExit ends the process when its time is out, whatever it does then.
	talkExit = func() { os.Exit(0) }
	// startTurn starts the conversations' scheduled turn at once, and waits
	// for it no longer than most.
	startTurn = startTalkTurn
)

// The words said (D15c-2: English, as all of Ruki Station).
const (
	behindSaid = "Ruki Station: this conversation went on at your other machine%s, and this window does not have it."
	stopSaid   = behindSaid + " To keep what you typed, copy it; clear the box (Ctrl+U), leave with /exit, and open it again in a minute or two (%s --resume %s)."
	openSaid   = behindSaid + " Leave with /exit and open it again in a minute or two."
	// unattendedSaid is for a program: no box, no /exit.
	unattendedSaid = "Ruki Station: this conversation went on at another machine and is open here; what came is added once no window here has it open."
	partedSaid     = "Ruki Station: this conversation went on at your other machine too%s, apart from this window: what is said here and there are two conversations now, and neither has what the other said."
)

// leadingTag is a prompt that begins with a tag: what Claude Code starts by
// itself, a task's, an agent's or a Monitor's report (<task-notification>,
// T48, T49, T51), another session's message (<cross-session-message, T52),
// or a kind not measured, let go all the same (D15c-6); but a person's.
var leadingTag = regexp.MustCompile(`^\s*<([A-Za-z][A-Za-z0-9_:.-]*)[\s/>]`)

// personTags are the tags a prompt a person sent begins with: a paste, as
// Claude Code gives a long one to the hook ("\n\n<pasted_content id=...>",
// measured by the review of 15c, F1). Such a prompt is stopped.
var personTags = []string{"pasted_content"}

// automatic tells a prompt Claude Code started by itself, by how it begins.
func automatic(prompt string) bool {
	m := leadingTag.FindStringSubmatch(prompt)
	return len(m) > 1 && !slices.Contains(personTags, strings.ToLower(m[1]))
}

// talkHookRun is one run of the conversations' hook: what it writes, once,
// and the timer that ends it.
type talkHookRun struct {
	home  string
	st    station.Station
	out   io.Writer
	mu    sync.Mutex
	done  bool
	timer *time.Timer
}

// talkHook runs the conversations' hook. It always ends well and silent on
// the error stream.
func talkHook(home string, stdin io.Reader, stdout io.Writer) int {
	h := &talkHookRun{home: home, st: station.Station{Home: home}, out: stdout}
	h.timer = time.AfterFunc(budgetLeft(talkBudget), h.outOfTime)
	defer h.timer.Stop()
	defer func() {
		if r := recover(); r != nil {
			logNotices(home, fmt.Sprintf("the conversations' hook stopped: %v", r))
		}
	}()
	in, ok := h.input(stdin)
	if !ok {
		return 0
	}
	switch in.Event {
	case "UserPromptSubmit":
		h.prompt(in)
	case "PreCompact":
		h.compact(in)
	case "SessionEnd":
		h.timer.Reset(budgetLeft(talkEndBudget))
		h.left(in)
	}
	return 0
}

// budgetLeft is what is left of total, counted from the process's creation:
// never more than total from now, whatever the clock did since (a creation in
// the future, a clock stepped back; the review of 15c, G4).
func budgetLeft(total time.Duration) time.Duration {
	return min(max(0, total-time.Since(hookBegun())), total)
}

// outOfTime ends the process, once what it writes, if anything, is written:
// a prompt goes.
func (h *talkHookRun) outOfTime() {
	defer func() { _ = recover() }()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.done {
		return
	}
	h.done = true
	logNotices(h.home, "the conversations' hook was out of time")
	talkExit()
}

// say writes v, a hook's answer, whole, unless the time is out.
func (h *talkHookRun) say(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		h.fail(err)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.done {
		return
	}
	h.done = true
	if _, err := fmt.Fprintln(h.out, string(data)); err != nil {
		logNotices(h.home, "the conversations' hook: "+err.Error())
	}
}

func (h *talkHookRun) fail(err error) {
	logNotices(h.home, "the conversations' hook lets it go: "+err.Error())
}

// input reads the hook's input, waited for a moment.
func (h *talkHookRun) input(stdin io.Reader) (talkInput, bool) {
	in, err := hookInputWithin(stdin, talkInputWait)
	if err != nil {
		h.fail(err)
		return in, false
	}
	return in, true
}

// hookInputWithin reads a hook's input, for no longer than wait.
func hookInputWithin(stdin io.Reader, wait time.Duration) (talkInput, error) {
	type read struct {
		in  talkInput
		err error
	}
	said := make(chan read, 1)
	go func() {
		var r read
		defer func() {
			if p := recover(); p != nil {
				r.err = fmt.Errorf("reading the input: %v", p)
			}
			said <- r
		}()
		r.in, r.err = readTalkInput(stdin)
	}()
	select {
	case r := <-said:
		return r.in, r.err
	case <-time.After(wait):
		return talkInput{}, fmt.Errorf("no input in %s", wait)
	}
}

// named is what behind.json says of the conversation of a hook's input, still
// so for this window: the entries that stop it, and those that parted. None
// when it says nothing of it, or anything cannot be told.
type named struct {
	stop, parted *talk.BehindEntry
	id           string
}

func (h *talkHookRun) named(in talkInput) named {
	var n named
	path := in.TranscriptPath
	if path == "" || !filepath.IsAbs(path) || !strings.HasSuffix(strings.ToLower(path), ".jsonl") {
		return n
	}
	b, err := talk.ReadBehind(h.st.TalkPath("behind.json"))
	if err != nil {
		h.fail(err)
		return n
	}
	now := time.Now()
	if !b.Holds(now) {
		return n
	}
	real, err := claudestate.RealPath(filepath.Dir(filepath.Dir(path)))
	if err != nil {
		h.fail(err)
		return n
	}
	fold := runtime.GOOS != "linux"
	if same := filepath.Clean(real) == filepath.Clean(b.Projects) || fold && strings.EqualFold(filepath.Clean(real), filepath.Clean(b.Projects)); !same {
		return n
	}
	key, id := filepath.Base(filepath.Dir(path)), strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	entries := b.Named(key, id, now, fold)
	if len(entries) == 0 {
		return n
	}
	n.id = strings.ToLower(id)
	pid, start := 0, ""
	for i, e := range entries {
		if !e.Stops() && e.Why != talk.WhyParted {
			continue // a reason of a release to come: it lets go (G5)
		}
		if e.Why == talk.WhyReadBefore && pid == 0 {
			pid = parentPID()
			start = claudestate.ProcessStart(pid)
		}
		still, err := talk.Still(path, e, pid, start)
		if err != nil {
			h.fail(err)
			continue
		}
		if still != talk.StillSo {
			continue
		}
		switch {
		case e.Why == talk.WhyParted:
			n.parted = &entries[i]
		case e.Stops() && n.stop == nil:
			n.stop = &entries[i]
		}
	}
	return n
}

// prompt is a prompt's hook (research 79, the stop).
func (h *talkHookRun) prompt(in talkInput) {
	n := h.named(in)
	switch {
	case n.stop == nil && n.parted == nil:
		return
	case n.stop == nil:
		if h.firstSaid(in.SessionID) {
			h.say(map[string]string{"systemMessage": fmt.Sprintf(partedSaid, lastWord(n.parted.Came))})
		}
		return
	}
	// What Claude Code starts by itself goes (D15-4).
	if automatic(in.Prompt) {
		return
	}
	if fired, err := talk.ScheduledFire(in.TranscriptPath); err != nil {
		h.fail(err)
		return
	} else if fired {
		return
	}
	h.say(map[string]string{"decision": "block", "reason": stopWords(n)})
}

// compact is a /compact's hook: in a window named, one a person asked for is
// stopped with the same words; one Claude Code starts by itself comes only
// inside a turn that went.
func (h *talkHookRun) compact(in talkInput) {
	if in.Trigger != "" && in.Trigger != "manual" {
		return
	}
	if n := h.named(in); n.stop != nil {
		h.say(map[string]string{"decision": "block", "reason": stopWords(n)})
	}
}

// left is a session's end: after /exit in a window named, a note that lets
// the next turn place at once, and that turn started (D15c-1). /clear,
// /resume and the others go on with the process: left to the turn (R2, S9).
func (h *talkHookRun) left(in talkInput) {
	if in.Reason != "prompt_input_exit" {
		return
	}
	n := h.named(in)
	if n.stop == nil {
		return
	}
	pid := parentPID()
	if pid <= 0 {
		// No process to wait for: the turn waits as it always did.
		h.fail(errors.New("the parent process is not known: no note left"))
		return
	}
	file := filepath.Base(filepath.Dir(in.TranscriptPath)) + "/" + n.id + ".jsonl"
	note, err := talk.LeftOf(in.TranscriptPath, file, pid, claudestate.ProcessStart(pid), time.Now())
	if err != nil {
		h.fail(err)
		return
	}
	if err := talk.WriteLeft(h.st.TalkPath("exits"), note); err != nil {
		h.fail(err)
		return
	}
	// One running already refuses a second: the next minute's turn takes it.
	if err := startTurn(max(0, budgetLeft(talkEndBudget)-100*time.Millisecond)); err != nil {
		h.fail(err)
	}
}

// stopWords are the words of a stop: for a person, or, with nobody there
// (claude -p), for a program.
func stopWords(n named) string {
	if os.Getenv("CLAUDE_CODE_SESSION_ATTENDED") == "0" {
		return unattendedSaid
	}
	return fmt.Sprintf(stopSaid, lastWord(n.stop.Came), launcherName(), n.id)
}

// openWord is what is said as a conversation named opens (research 79, a word
// at the open); "" for none.
func openWord(n named) string {
	if n.stop == nil {
		return ""
	}
	return fmt.Sprintf(openSaid, lastWord(n.stop.Came))
}

// lastWord says when the other machine said its last word, as the pieces
// tell: local time, with the date when it is not today; "" when not known.
func lastWord(c talk.Came) string {
	at := c.Last
	if at == 0 {
		at = c.First
	}
	if at == 0 {
		return ""
	}
	// The time zone is loaded here, on a stop alone (F2).
	t, now := time.Unix(0, at).Local(), time.Now()
	if y, m, d := t.Date(); y == now.Year() && m == now.Month() && d == now.Day() {
		return " (its last word there at " + t.Format("15:04") + ")"
	}
	return " (its last word there on " + t.Format("2006-01-02") + " at " + t.Format("15:04") + ")"
}

// launcherName is the command the session was opened with, as its own
// environment tells: the launcher that started it, when its .launch names
// this session's profile; else claude. A Claude Code started from inside a
// launched session inherits the launcher's mark (the review of 15c, F11).
func launcherName() string {
	pid := 0
	// Launchers are Windows' alone (cmd/ruki-launch): elsewhere, claude.
	if _, err := fmt.Sscan(os.Getenv(launch.ParentVar), &pid); runtime.GOOS != "windows" || err != nil || pid <= 0 {
		return "claude"
	}
	program := claudestate.ProgramOf(pid)
	dir := strings.ToLower(filepath.Base(filepath.Dir(program)))
	name := strings.TrimSuffix(filepath.Base(program), filepath.Ext(program))
	if program == "" || dir != "ruki-launchers" || !launcherNamed.MatchString(name) {
		return "claude"
	}
	f, err := launch.Read(launch.FileFor(program))
	if err != nil || !sameFolderOf(f.ConfigDir, os.Getenv(launch.ConfigVar)) {
		return "claude"
	}
	return name
}

// sameFolderOf tells whether two config folders are one: both none (the
// default profile), or the same path, as the system finally names it.
func sameFolderOf(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	if ra, err := claudestate.RealPath(a); err == nil {
		a = ra
	}
	if rb, err := claudestate.RealPath(b); err == nil {
		b = rb
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	return a == b || runtime.GOOS != "linux" && strings.EqualFold(a, b)
}

// launcherNamed is the form of a launcher's name that may be said.
var launcherNamed = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// saidMost is how many sessions' marks of a word said once are kept.
const saidMost = 100

// sessionNamed is the form of a session's id a mark is named by.
var sessionNamed = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// firstSaid tells whether a word is to be said in session id, the first time:
// a mark is made of it, the oldest taken away past a hundred. One that cannot
// be marked is said.
func (h *talkHookRun) firstSaid(id string) bool {
	if !sessionNamed.MatchString(id) {
		return false
	}
	dir := h.st.TalkPath("told")
	mark := filepath.Join(dir, strings.ToLower(id))
	if _, err := os.Lstat(mark); err == nil {
		return false
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.fail(err)
		return true
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) >= saidMost {
		type one struct {
			path string
			at   time.Time
		}
		var all []one
		for _, e := range entries {
			if info, err := e.Info(); err == nil {
				all = append(all, one{filepath.Join(dir, e.Name()), info.ModTime()})
			}
		}
		for len(all) >= saidMost {
			oldest := 0
			for i := range all {
				if all[i].at.Before(all[oldest].at) {
					oldest = i
				}
			}
			_ = os.Remove(all[oldest].path)
			all = append(all[:oldest], all[oldest+1:]...)
		}
	}
	f, err := os.OpenFile(mark, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		// Another hook of the session marked it as this one looked.
		return !errors.Is(err, fs.ErrExist)
	}
	_ = f.Close()
	return true
}
