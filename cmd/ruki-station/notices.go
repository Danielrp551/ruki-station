package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/station"
)

const noticesUsage = `
What waits for you, or needs your care, on this machine:
  ruki-station notices
  ruki-station notices --install --profile <id> [--preview] [--claude <claude.exe>]
  ruki-station notices --uninstall --profile <id> | --all [--preview]
  ruki-station notices --off | --on --profile <id>

It says, in a line or a few: a preview of the config group to approve,
settings in conflict between the machines, changes that wait for a word in a
profile config apply was run over, a settings file that does not read or lost
most of what it held, a group that has not synchronized well for a day, or a
profile whose settings or MCP servers the scheduled cycle has not brought
together for as long, once it was seen so an hour before, and what the group published since it was last said
that widens what a profile may do. It says nothing when there is nothing, never
a value, and changes nothing but its own notes of what was seen. Each line names the command that looks at it.

A session is told by itself once its profile has the entry: one hook of its
start, which runs this program, installed. config apply puts it in each
profile it is run over; --install puts it in the settings file of any other,
and changes nothing else of it, once Claude Code has checked the result over a
copy: not while the file is being written, nor in one that does not read, has
lost what it held, or has a hook of its own for a change of its settings.
--uninstall takes it out (--all, of every profile here whose settings file has
it, declared or not), and the file is as it was but for what was written
since. --off turns the notices of a profile off on every machine, --on on
again: a profile config apply is run over follows at its next run, and --off
takes the entry out of any other here at once.

With --hook it is what a Claude Code session start runs (--home names this
program's folder): the same lines on the owner's screen and for Claude, in the
form such a hook prints. It always ends well, within two seconds, and says
nothing in a session that nobody attends, as that of claude -p.
`

const (
	// hookInput bounds what is read of a hook's input, and noticesLog what is
	// kept of the hook's own faults.
	hookInput  = 64 << 10
	noticesLog = 64 << 10
)

// A test of anything but time gives them more: a machine may be slow.
var (
	// noticesTime is how long the hook reads before it says what it has: a
	// session waits for it.
	noticesTime = 1500 * time.Millisecond
	// hookWait is how long the hook's input is waited for.
	hookWait = 200 * time.Millisecond
	// saidTime is how long what was told once may take to be remembered: told
	// again is better than waited for.
	saidTime = 300 * time.Millisecond
)

// noticesRun says what waits for the owner (design 35, "Notices").
func noticesRun(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// A hook of this release or another may carry flags this one does not
	// know: it is silent rather than wrong.
	if slices.Contains(args, "--hook") {
		return noticesHook(args, stdin, stdout)
	}
	if len(args) != 0 {
		return noticesEntry(args, stdout, stderr)
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	// Asked by a person it is answered, the profile's notices off or on; and
	// what is said once at a session's start is not said by this.
	w := st.WhatWaits(context.Background(), sessionFolder(st.UserHome), time.Now())
	if lines, _ := notices.Lines(w.Waiting); len(lines) > 0 {
		fmt.Fprintln(stdout, notices.Text(lines))
	} else {
		fmt.Fprintln(stdout, "Nothing waits for you.")
	}
	return 0
}

const noticesArgs = `usage: ruki-station notices
       ruki-station notices --install --profile <id> [--preview] [--claude <claude.exe>]
       ruki-station notices --uninstall --profile <id> | --all [--preview]
       ruki-station notices --off | --on --profile <id>
`

// noticesEntry puts the entry in a profile, takes it out, or turns a
// profile's notices on or off.
func noticesEntry(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("notices", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	install := fs.Bool("install", false, "put the entry in a profile's settings file")
	uninstall := fs.Bool("uninstall", false, "take it out")
	off := fs.Bool("off", false, "turn a profile's notices off, on every machine")
	on := fs.Bool("on", false, "turn them on again")
	id := fs.String("profile", "", "the profile")
	all := fs.Bool("all", false, "with --uninstall, every profile it was put in")
	preview := fs.Bool("preview", false, "say what it would do, changing nothing")
	claude := fs.String("claude", "", "the real Claude Code")
	ways := 0
	err := fs.Parse(args)
	for _, way := range []bool{*install, *uninstall, *off, *on} {
		if way {
			ways++
		}
	}
	switch {
	case err != nil, fs.NArg() != 0, ways != 1, (*id == "") != *all, *all && !*uninstall, !*install && *claude != "", (*off || *on) && *preview:
		fmt.Fprint(stderr, noticesArgs)
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	st.Waiting = waitingSaid(configCmd, stderr)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *off || *on {
		return noticesSwitch(ctx, st, *id, *on, stdout, stderr)
	}
	if *install {
		program := st.ClaudeCode()
		if *claude != "" {
			if program, err = filepath.Abs(*claude); err != nil {
				return fail(stderr, err)
			}
		}
		r, out, err := st.InstallNotices(ctx, *id, program, *preview)
		if err != nil {
			return workspaceFail(configCmd, stderr, err)
		}
		sayInstalled(stdout, r, out, *preview)
		return 0
	}
	ids, code := []string{*id}, 0
	if *all {
		var err error
		if ids, err = st.WithEntry(); err != nil {
			fmt.Fprintf(stderr, "ruki-station: whether these have the entry cannot be told: %v\n", err)
			code = 1
		} else if len(ids) == 0 {
			fmt.Fprintln(stdout, "No profile here has the entry.")
		}
	}
	for _, id := range ids {
		r, out, err := st.UninstallNotices(ctx, id, *preview)
		if err != nil {
			fmt.Fprintf(stderr, "ruki-station: %s: %v\n", id, err)
			code = 1
			continue
		}
		sayInstalled(stdout, r, out, *preview)
	}
	return code
}

// sayInstalled says what became of the entry in one profile's settings file.
func sayInstalled(w io.Writer, r apply.Run, out apply.Result, preview bool) {
	said := saidEntry(out.Entry, preview)
	if said == "" {
		said = map[bool]string{true: "there already, as it should be", false: "not in it"}[*r.Entry != ""]
	}
	if !strings.HasPrefix(said, "would ") {
		said = "is " + said
	}
	fmt.Fprintf(w, "%s: the entry %s.\n", r.File, said)
	if out.Entry == apply.EntryPut {
		fmt.Fprintf(w, "  %s\n  One more hook for a session's start (SessionStart), and nothing else of the file.\n", *r.Entry)
		if r.NoHooks() {
			fmt.Fprintln(w, "  The file turns every hook off (disableAllHooks): no session of it runs this one until it does not.")
		}
		if out.Already > 0 {
			fmt.Fprintf(w, "  Claude Code finds something wrong in this file already, in %d lines that are not about the entry: claude doctor, run in that profile, says what. If it is enough for it to leave the file out, no session runs this hook until it is mended.\n", out.Already)
		}
		if out.EntryUnseen {
			fmt.Fprintln(w, "  Claude Code was not asked about it: the one installed runs the hooks of a file it is asked about.")
		}
	}
	if out.Copy != "" {
		fmt.Fprintf(w, "  What the file held is in %s.\n", out.Copy)
	}
}

// noticesSwitch turns a profile's notices off, or on again, for every machine,
// and off at once here where no config apply will.
func noticesSwitch(ctx context.Context, st station.Station, id string, on bool, stdout, stderr io.Writer) int {
	if err := st.SetNotices(ctx, id, on); err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	fmt.Fprintf(stdout, "The notices of the profile %s are %s, for every machine once the next config cycle sends it.\n", id, map[bool]string{true: "on", false: "off"}[on])
	r, err := st.ProfileRun(id, st.ClaudeCode())
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	switch {
	case r.Known():
		fmt.Fprintf(stdout, "This machine's settings file follows with %s.\n", applyCommand(id))
	case on:
		fmt.Fprintf(stdout, "Into this machine's settings file it goes with ruki-station notices --install --profile %s (--preview says it first).\n", id)
	default:
		r, out, err := st.UninstallNotices(ctx, id, false)
		if err != nil {
			fmt.Fprintf(stderr, "ruki-station: the entry is still in this machine's settings file, and says nothing: %v. To take it out: ruki-station notices --uninstall --profile %s\n", err, id)
			return 1
		}
		sayInstalled(stdout, r, out, false)
	}
	return 0
}

// sessionFolder is the folder of the profile a session runs with, by its
// environment.
func sessionFolder(home string) string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir
	}
	return filepath.Join(home, ".claude")
}

// noticesHook says it as a SessionStart hook does. Whatever happens it ends
// well and says nothing on the error stream: a hook that fails is shown to
// the owner at every session, and this one's own faults go to a log.
func noticesHook(args []string, stdin io.Reader, stdout io.Writer) int {
	fs := flag.NewFlagSet("notices --hook", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Bool("hook", false, "")
	home := fs.String("home", "", "")
	if err := fs.Parse(args); err != nil || *home == "" || !filepath.IsAbs(*home) {
		return 0
	}
	defer func() {
		if r := recover(); r != nil {
			logNotices(*home, fmt.Sprintf("stopped: %v", r))
		}
	}()
	// A session with nobody there, as a script's claude -p, would use up what
	// is said once. Claude Code says so by this, in no document: with none, or
	// another value, somebody is.
	if os.Getenv("CLAUDE_CODE_SESSION_ATTENDED") == "0" {
		return 0
	}
	user, err := os.UserHomeDir()
	if err != nil {
		logNotices(*home, err.Error())
		return 0
	}
	ctx, stop := context.WithTimeout(context.Background(), noticesTime)
	defer stop()
	source := hookSource(stdin)
	// RUKI_STATION_HOME is not read: a settings file sets it for a session's
	// programs.
	w := station.Station{Home: *home, UserHome: user}.WhatWaits(ctx, sessionFolder(user), time.Now())
	if w.Off {
		return 0
	}
	if len(w.Unread) > 0 {
		logNotices(*home, fmt.Sprintf("not read: %v", w.Unread))
	}
	lines, all := notices.Lines(w.Waiting)
	out, err := notices.Hook(lines, programSaid(os.Executable()))
	if err != nil {
		logNotices(*home, err.Error())
		return 0
	}
	if out != "" {
		if _, err := fmt.Fprintln(stdout, out); err != nil {
			logNotices(*home, err.Error())
			return 0
		}
	}
	// What is said once is spent once it was said, on a session that starts,
	// and not on one that goes on after its context was made shorter.
	if all && (source == "startup" || source == "resume" || source == "clear") {
		if err := within(saidTime, w.Remember); err != nil {
			logNotices(*home, err.Error())
		}
	}
	return 0
}

// programSaid is where this program is, as both shells that Claude Code runs
// commands with take it: Git Bash drops the backslashes, and PowerShell runs
// nothing that is quoted, so only a path with a space is. "" when that is not
// known.
func programSaid(path string, err error) string {
	path = filepath.ToSlash(path)
	switch {
	case err != nil:
		return ""
	case strings.Contains(path, " "):
		return `"` + path + `"`
	}
	return path
}

// within runs do, and waits for it no longer than most: what it does after
// that is not known.
func within(most time.Duration, do func() error) error {
	done := make(chan error, 1)
	go func() { done <- do() }()
	select {
	case err := <-done:
		return err
	case <-time.After(most):
		return nil
	}
}

// hookSource is why the session starts, as the hook's input says it, "" when
// it does not, in time.
func hookSource(stdin io.Reader) string {
	said := make(chan string, 1)
	go func() {
		var in struct {
			Source string `json:"source"`
		}
		_ = json.NewDecoder(io.LimitReader(stdin, hookInput)).Decode(&in)
		said <- in.Source
	}()
	select {
	case s := <-said:
		return s
	case <-time.After(hookWait):
		return ""
	}
}

// logNotices keeps what went wrong beside the config group's files, the
// newest alone once it grows.
func logNotices(home, text string) {
	path := filepath.Join(home, "config", "notices.log")
	if info, err := os.Stat(path); err == nil && info.Size() > noticesLog {
		_ = os.Remove(path)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	fmt.Fprintf(f, "%s %s\n", time.Now().UTC().Format(time.RFC3339), text)
	_ = f.Close()
}
