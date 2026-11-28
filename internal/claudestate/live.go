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
}

// LiveSessions returns the Claude Code sessions whose process is still
// running, across every profile. Registration files outlive crashed
// processes, so each one is checked against the process table: the pid must
// exist and, where Claude Code recorded it, its creation time must match.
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
			if processMatches(s.PID, s.ProcStart) {
				out = append(out, s)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out
}
