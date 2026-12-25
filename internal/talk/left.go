package talk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// A note left at /exit (research 79, D15c-1). A window behind is told to
// leave and open the conversation again; but a turn waits two minutes after a
// conversation was last seen open (lately) and a minute after it was written
// (untouched), for Claude Code's last lines, written after its registration
// is gone (T20). SessionEnd comes after those lines (T46, R1), so its hook
// leaves a note: the file, its identity, size and time, the moment, and the
// window's process. A turn that finds the file as noted, no registration
// naming it, and the process ended, does not wait for lately nor untouched;
// everything else stays, the registrations read again right before writing,
// and two seconds after. A note goes once used, or after an hour.

// leftKept is how long a note left at /exit is kept.
const leftKept = time.Hour

// Left is a note a window left at /exit.
type Left struct {
	// File is <key>/<id>.jsonl, the id in lower case.
	File string `json:"file"`
	// ID, Size and Mtime are the file's identity, size and time, in
	// nanoseconds, when the window left.
	ID    string `json:"id"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
	// At is when it left, in Unix nanoseconds: the hook that writes it loads
	// no time zone (the review of 15c, G7); PID and Start the window's
	// process, its start as a registration records it.
	At    int64  `json:"at"`
	PID   int    `json:"pid"`
	Start string `json:"start,omitempty"`
}

// LeftOf is the note of the conversation's file at path, below the projects
// folder as file names it, for the window of process pid begun at start.
func LeftOf(path, file string, pid int, start string, now time.Time) (Left, error) {
	info, id, err := identity(path)
	if err != nil {
		return Left{}, err
	}
	return Left{File: file, ID: id, Size: info.Size(), Mtime: info.ModTime().UnixNano(), At: now.UnixNano(), PID: pid, Start: start}, nil
}

// WriteLeft keeps note n in dir, one file for each conversation, whole.
func WriteLeft(dir string, n Left) error {
	_, id, _, ok := conversationOf(n.File)
	if !ok {
		return fmt.Errorf("talk: %q is no conversation's file", n.File)
	}
	data, err := json.Marshal(n)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return atomicfile.Replace(filepath.Join(dir, id+".json"), data)
}

// loadLeft reads the notes left at /exit in s.LeftDir, by their file in lower
// case; those an hour old, or that do not read, are to be taken away.
func (s Shadow) loadLeft(bt *behindTurn) {
	bt.left = map[string]Left{}
	if s.LeftDir == "" {
		return
	}
	entries, err := os.ReadDir(s.LeftDir)
	if err != nil {
		return
	}
	now := s.now()
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), atomicfile.TempPrefix) {
			// A note's temporary file, left by a hook stopped as it wrote it
			// (the review of 15c, F15): taken away once an hour old.
			if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > leftKept {
				bt.gone = append(bt.gone, filepath.Join(s.LeftDir, e.Name()))
			}
			continue
		}
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(s.LeftDir, e.Name())
		data, err := atomicfile.ReadFileLimit(path, 64<<10)
		var n Left
		at := now.UnixNano()
		if err != nil || json.Unmarshal(data, &n) != nil || n.At < at-int64(leftKept) || n.At > at+int64(time.Minute) {
			bt.gone = append(bt.gone, path)
			continue
		}
		bt.left[strings.ToLower(n.File)] = n
	}
}

// leavingFor is how long after a window left at /exit its Claude Code,
// running on with no registration while its SessionEnd hooks run, is no
// doubt (research 85, 15c1): they ran 1.33 s, and the hooks' budget is 2 s.
// Past it, a process still running is a doubt again: nothing holds the
// conversation it had open but lately and untouched. Shorter than the 30 s a
// Claude Code is given to register, so that a process given the note's pid
// since is too young to be a doubt.
const leavingFor = 20 * time.Second

// LeftIn are the notes left at /exit in dir in the last leavingFor, that name
// a process and its start: for the reading of the windows open, where a
// window that left is no doubt while its SessionEnd hooks still run (research
// 85).
func LeftIn(dir string, now time.Time) []Left {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	at := now.UnixNano()
	var out []Left
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), atomicfile.TempPrefix) {
			continue
		}
		data, err := atomicfile.ReadFileLimit(filepath.Join(dir, e.Name()), 64<<10)
		var n Left
		if err != nil || json.Unmarshal(data, &n) != nil {
			continue
		}
		// Written so that no time a note says wraps around (the second review of
		// 15c1): a note's time is the file's word.
		if n.At < at-int64(leavingFor) || n.At > at+int64(time.Minute) || n.PID <= 0 || n.Start == "" {
			continue
		}
		out = append(out, n)
	}
	return out
}

// leftHonored tells whether the note left at /exit for file lets a writing go
// without waiting for lately or untouched: the file as the cutter cut it is as
// the note says, no registration names its conversation now, and the
// window's process ended. A note the file is not as any more goes.
func (s Shadow) leftHonored(file string, known cutState, l look) bool {
	bt := s.behind
	if bt == nil {
		return false
	}
	n, ok := bt.left[strings.ToLower(file)]
	if !ok {
		return false
	}
	if n.ID != known.ID || n.Size != known.Size || n.Mtime != known.Mtime {
		bt.gone = append(bt.gone, s.leftPath(n))
		delete(bt.left, strings.ToLower(file))
		return false
	}
	id := strings.ToLower(sessionOf(file))
	return l.doubt == "" && !l.now[id] && s.Alive != nil && !s.Alive(n.PID, n.Start)
}

// leftUsed takes the note of file as used: it goes at the turn's end.
func (s Shadow) leftUsed(file string) {
	if s.behind == nil {
		return
	}
	if n, ok := s.behind.left[strings.ToLower(file)]; ok {
		s.behind.gone = append(s.behind.gone, s.leftPath(n))
	}
}

func (s Shadow) leftPath(n Left) string {
	_, id, _, _ := conversationOf(n.File)
	return filepath.Join(s.LeftDir, id+".json")
}

// dropLeft takes away the notes used, past their hour, or that do not read.
func (s Shadow) dropLeft(r *ShadowReport) {
	if s.behind == nil {
		return
	}
	for _, path := range s.behind.gone {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) && len(r.Problems) < 100 {
			r.Problems = append(r.Problems, "a note left at /exit: "+err.Error())
		}
	}
}
