package claudestate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// startCheck is what was found of the start time a registration records,
// against its process's own.
type startCheck int

const (
	// startNone: nothing to compare (none recorded, not on Windows, or the
	// process's own could not be read).
	startNone startCheck = iota
	// startSame: the same.
	startSame
	// startEarlier: recorded before the process began: the pid was used again
	// by another process, and the registration is left from one gone.
	startEarlier
	// startLater: recorded after the process began, which no process that had
	// the pid before can have done: the field means something else now.
	startLater
	// startStrange: a number that can be no start of a process running now.
	startStrange
	// startUnread: not a number.
	startUnread
)

// Process is a program running on this machine.
type Process struct {
	PID, Parent int
	Program     string
	Started     time.Time
}

// claudeName tells whether a program's file name may be Claude Code's own
// binary: claude, or claude-something, with or without .exe.
func claudeName(name string) bool {
	n := strings.TrimSuffix(strings.ToLower(name), ".exe")
	return n == "claude" || strings.HasPrefix(n, "claude-")
}

// Opened is what the registrations of every profile say is open, read for a
// program that writes into Claude Code's conversations (research 73,
// condition 3): the ids of the conversations open, in lower case, and every
// doubt. Any doubt makes every conversation of this machine open.
type Opened struct {
	IDs    map[string]bool
	Doubts []string
	// Windows are the processes registered for each conversation open, by
	// its id in lower case: what a writing names when it may have been read
	// as it was written (research 79, read-before-writing).
	Windows map[string][]Window
	// Leftover are the registrations that do not read and were last written
	// before the machine last started: left by a process gone with it, as a
	// power cut leaves one in zeros (research 79). They are no doubt, and
	// are left where they are.
	Leftover []string
	// Leaving are the Claude Code processes running with no registration
	// that left at /exit (ReadOpenLeaving): no doubt, by their pid.
	Leaving []int
}

// Window is a Claude Code process registered for a conversation: its pid,
// its start as the registration records it, and when its registration file
// was made, zero where the system does not say (outside Windows).
type Window struct {
	PID        int       `json:"pid"`
	Start      string    `json:"start,omitempty"`
	Registered time.Time `json:"-"`
}

// bootMargin is how far before the machine's start a registration must have
// been written to be taken for one left from before it: the start is
// reckoned from a clock that counts milliseconds.
const bootMargin = 10 * time.Second

// registerWithin is how long a Claude Code that began may run with no
// registration: it registers some 3.3 seconds after it begins (73, T17).
const registerWithin = 30 * time.Second

// ReadOpen reads the sessions folder of every profile, and asks the process
// behind each registration, as LiveSessions does; but where LiveSessions
// passes over what it cannot read, ReadOpen says a doubt (found by the
// independent review, 74, 6): a sessions folder that cannot be listed, a
// registration that cannot be read, a live process that may be Claude Code
// whose recorded start is in a form not understood, and a Claude Code running
// with no registration here (its config folder elsewhere) for longer than it
// takes one to register. processes lists the programs running; nil lists none.
// now is the clock.
//
// A registration that does not read, last written before the machine last
// started, is no doubt: its process is gone with the machine (research 79, a
// registration left by a power cut). It is said in Leftover. Where the start
// cannot be told, it is a doubt, as before.
func ReadOpen(profiles []Profile, processes func() ([]Process, error), now time.Time) Opened {
	return ReadOpenLeaving(profiles, processes, nil, now)
}

// ReadOpenLeaving is ReadOpen, but a Claude Code running with no registration
// that leaving names is no doubt: a window that left at /exit, in the moment
// after. Its registration is gone before its SessionEnd hooks run, and its
// process ends after them, 1.33 s later at a named window's /exit (research
// 85); a turn that looked then waited two minutes more for every
// conversation. leaving must name such a process only for a short while
// after it left (talk.LeftIn: 20 s), shorter than registerWithin: one that
// runs on longer is a doubt again, and one given its pid since is younger
// than a doubt can be. leaving nil names none.
func ReadOpenLeaving(profiles []Profile, processes func() ([]Process, error), leaving func(Process) bool, now time.Time) Opened {
	boot, ok := BootTime()
	if !ok {
		boot = time.Time{}
	}
	return readOpenWith(profiles, processes, leaving, now, boot)
}

// readOpenWith is ReadOpenLeaving, the machine started at boot; zero is not
// known.
func readOpenWith(profiles []Profile, processes func() ([]Process, error), leaving func(Process) bool, now, boot time.Time) Opened {
	o := Opened{IDs: map[string]bool{}, Windows: map[string][]Window{}}
	// leftover tells a registration that does not read and was written
	// before the machine started: said, and no doubt.
	leftover := func(f string) bool {
		if boot.IsZero() {
			return false
		}
		info, err := os.Lstat(f)
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().Before(boot.Add(-bootMargin)) {
			return false
		}
		o.Leftover = append(o.Leftover, f)
		return true
	}
	doubt := func(format string, a ...any) { o.Doubts = append(o.Doubts, fmt.Sprintf(format, a...)) }
	registered := map[int]bool{}
	programs := map[string]bool{}
	seen := map[string]bool{}
	for _, p := range profiles {
		dir := filepath.Join(p.ConfigDir, "sessions")
		real, err := RealPath(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			doubt("the sessions folder %s: %v", dir, err)
			continue
		}
		if k := strings.ToLower(real); seen[k] {
			continue
		} else {
			seen[k] = true
		}
		// Read with ReadDir: a Glob says nothing of a folder it cannot read.
		// Only a folder that is not there at all is no doubt: Windows says a
		// file there is not there, as a folder.
		entries, err := os.ReadDir(real)
		if errors.Is(err, fs.ErrNotExist) {
			if _, serr := os.Lstat(real); errors.Is(serr, fs.ErrNotExist) {
				continue
			}
		}
		if err != nil {
			doubt("the sessions folder %s does not list: %v", real, err)
			continue
		}
		for _, e := range entries {
			if !strings.HasSuffix(strings.ToLower(e.Name()), ".json") || e.IsDir() {
				continue
			}
			f := filepath.Join(real, e.Name())
			s, err := readRegistration(f)
			if errors.Is(err, fs.ErrNotExist) {
				continue // gone as it was read: a session that ended
			}
			if err != nil {
				if !leftover(f) {
					doubt("the registration %s does not read: %v", f, err)
				}
				continue
			}
			alive, program, start := processCheck(s.PID, s.ProcStart)
			if !alive || !MayBeClaudeCode(program) || start == startEarlier {
				continue
			}
			registered[s.PID] = true
			if program != "" {
				programs[strings.ToLower(program)] = true
			}
			switch start {
			case startLater, startStrange, startUnread:
				doubt("the registration %s says a start of its process in a form not understood (%q)", f, s.ProcStart)
				continue
			case startNone, startSame:
			}
			if s.SessionID == "" {
				doubt("the registration %s names no conversation", f)
				continue
			}
			id := strings.ToLower(s.SessionID)
			o.IDs[id] = true
			w := Window{PID: s.PID, Start: s.ProcStart}
			if info, err := e.Info(); err == nil {
				w.Registered, _ = createdAt(info)
			}
			o.Windows[id] = append(o.Windows[id], w)
		}
	}
	if processes == nil {
		return o
	}
	running, err := processes()
	if err != nil {
		doubt("the programs running could not be listed: %v", err)
	}
	sort.Slice(running, func(i, j int) bool { return running[i].PID < running[j].PID })
	for _, p := range running {
		if !codeBinary(p.Program, programs) || registered[p.PID] || registered[p.Parent] {
			continue
		}
		if p.Started.IsZero() || now.Sub(p.Started) < registerWithin {
			continue
		}
		if leaving != nil && leaving(p) {
			o.Leaving = append(o.Leaving, p.PID)
			continue
		}
		doubt("Claude Code runs with no registration here (pid %d, %s): its config folder may be elsewhere", p.PID, p.Program)
	}
	return o
}

// rereadFor is how long a registration that does not read is read again,
// each time after a wait twice as long, from rereadFirst: Claude Code writes
// its own in place two or three times a prompt (the review of 15c, H4), and a
// reading may fall between the emptying and the writing, which a loaded
// machine makes longer. beforeReread is a test's way to write it then.
var (
	rereadFirst  = 2 * time.Millisecond
	rereadFor    = 60 * time.Millisecond
	beforeReread func(path string)
)

// errUnread is a registration that does not read as one.
var errUnread = errors.New("it is no registration")

// readRegistration reads the registration at path, again for a moment when it
// does not read.
func readRegistration(path string) (Session, error) {
	read := func() (Session, error) {
		var s Session
		b, err := os.ReadFile(path)
		if err != nil {
			return s, err
		}
		if json.Unmarshal(b, &s) != nil || s.PID <= 0 {
			return s, errUnread
		}
		return s, nil
	}
	s, err := read()
	deadline := time.Now().Add(rereadFor)
	for wait := rereadFirst; err != nil && !errors.Is(err, fs.ErrNotExist); wait *= 2 {
		left := time.Until(deadline)
		if left <= 0 {
			break
		}
		time.Sleep(min(wait, left))
		if beforeReread != nil {
			beforeReread(path)
		}
		s, err = read()
	}
	return s, err
}

// codeBinary tells whether program is Claude Code's own binary, for the
// purpose of telling one that runs with no registration: the program of a
// session registered here, or one where Claude Code's own installer puts it
// (.local/bin/claude, .../claude/versions/<version>). Never one of this
// program's launchers, which are named as Claude Code and start it; nor a
// program of the same name elsewhere (the desktop app's), which would make
// every conversation open for as long as it runs.
func codeBinary(program string, known map[string]bool) bool {
	if program == "" {
		return false
	}
	low := strings.ToLower(program)
	parts := strings.FieldsFunc(low, func(r rune) bool { return r == '\\' || r == '/' })
	n := len(parts)
	version := n >= 3 && parts[n-2] == "versions" && parts[n-3] == "claude"
	if n == 0 || !version && !claudeName(parts[n-1]) {
		return false
	}
	for _, part := range parts {
		if part == "ruki-launchers" {
			return false
		}
	}
	return known[low] || version || n >= 3 && parts[n-2] == "bin" && parts[n-3] == ".local"
}
