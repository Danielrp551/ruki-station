//go:build linux

package claudestate

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Running lists the programs running on this machine whose name may be
// Claude Code's (claude, claude-something), from /proc: their pid, their
// parent's, their program and when they began. One that cannot be looked at
// (gone, or of another user) is left out.
func Running() ([]Process, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	boot, err := bootTime()
	if err != nil {
		return nil, err
	}
	var out []Process
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		program, err := os.Readlink("/proc/" + e.Name() + "/exe")
		if err != nil || !claudeName(filepath.Base(program)) {
			continue
		}
		stat, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		parent, ticks, ok := statFields(stat)
		if !ok {
			continue
		}
		// The start is in clock ticks since the machine began, 100 a second
		// on every Linux one meets.
		out = append(out, Process{PID: pid, Parent: parent, Program: program,
			Started: boot.Add(time.Duration(ticks) * (time.Second / 100))})
	}
	return out, nil
}

// statFields reads the parent's pid and the start, in clock ticks, from a
// line of /proc/<pid>/stat: after the program's name in parentheses, the
// fields are state, parent, and, 19 further on, the start.
func statFields(b []byte) (parent int, start int64, ok bool) {
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0, 0, false
	}
	f := strings.Fields(string(b[i+1:]))
	if len(f) < 20 {
		return 0, 0, false
	}
	parent, err := strconv.Atoi(f[1])
	if err != nil {
		return 0, 0, false
	}
	start, err = strconv.ParseInt(f[19], 10, 64)
	if err != nil {
		return 0, 0, false
	}
	return parent, start, true
}

// bootTime is when the machine began, from /proc/stat.
func bootTime() (time.Time, error) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, "btime "); ok {
			s, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64)
			if err != nil {
				return time.Time{}, err
			}
			return time.Unix(s, 0), nil
		}
	}
	return time.Time{}, errors.New("claudestate: /proc/stat says no boot time")
}
