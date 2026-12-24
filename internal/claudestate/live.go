package claudestate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Session is a Claude Code process that registered itself in a profile's
// sessions folder.
type Session struct {
	PID       int    `json:"pid"`
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Name      string `json:"name"`
	// ProcStart is the process creation time as the operating system reports
	// it (a FILETIME on Windows), written by Claude Code so that a reused pid
	// can be told from the original process.
	ProcStart string `json:"procStart"`
	// File is the registration file the session was read from.
	File string `json:"-"`
	// Program is the executable the process runs, empty when it cannot be
	// read.
	Program string `json:"-"`
}

// LiveSessions returns the Claude Code sessions whose process is still
// running, across every profile. Registration files outlive crashed
// processes, so each one is checked against the process table: the pid must
// exist and, where Claude Code recorded it, its creation time must match.
//
// Other programs register in the same folder: a peer tool's ghost peers write a
// registration with every field a real session has, so that sessions see
// them, and only the program behind the pid tells them apart. A registration
// whose program cannot be Claude Code is not a session, and is left out.
//
// A session that cannot be checked counts as live. The callers refuse to
// touch files a live session writes, and refusing on doubt is the safe side.
func LiveSessions(profiles []Profile) []Session {
	seen := map[string]bool{}
	var out []Session
	for _, p := range profiles {
		dir := filepath.Join(p.ConfigDir, "sessions")
		real, err := RealPath(dir)
		if err != nil {
			continue
		}
		if k := strings.ToLower(real); seen[k] {
			continue
		} else {
			seen[k] = true
		}
		files, _ := filepath.Glob(filepath.Join(real, "*.json"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			var s Session
			if json.Unmarshal(b, &s) != nil || s.PID <= 0 {
				continue
			}
			s.File = f
			if alive, program := processState(s.PID, s.ProcStart); alive && MayBeClaudeCode(program) {
				s.Program = program
				out = append(out, s)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out
}

// jsRuntimes are the programs Claude Code runs under when installed as a
// package instead of as its own binary. Which script they run cannot be told
// from the program, so a process of one of them may be Claude Code.
var jsRuntimes = map[string]bool{"node": true, "bun": true, "deno": true}

// MayBeClaudeCode reports whether a process running program can be a Claude
// Code session: its own binary, named claude (or claude-something), a version
// of it as the native installer keeps them (.../claude/versions/2.1.332, which
// is what a process started through the claude link reports on Linux), a
// JavaScript runtime that may be running it, or a program that could not be
// read, which is given the benefit of the doubt.
func MayBeClaudeCode(program string) bool {
	if program == "" {
		return true
	}
	// Either separator, since a registration read on one system may name a
	// program of another.
	parts := strings.FieldsFunc(strings.ToLower(program), func(r rune) bool { return r == '\\' || r == '/' })
	if len(parts) == 0 {
		return true
	}
	name := strings.TrimSuffix(parts[len(parts)-1], ".exe")
	if n := len(parts); n >= 3 && parts[n-2] == "versions" && parts[n-3] == "claude" {
		return true
	}
	return name == "claude" || strings.HasPrefix(name, "claude-") || jsRuntimes[name]
}

// Alive tells whether the process pid runs, and, where start is given and
// can be compared (Windows), began then: a pid used again by another process
// is not it. One that cannot be told runs.
func Alive(pid int, start string) bool {
	alive, _ := processState(pid, start)
	return alive
}

// ProgramOf is the program the process pid runs, "" when it cannot be read.
func ProgramOf(pid int) string {
	alive, program := processState(pid, "")
	if !alive {
		return ""
	}
	return program
}
