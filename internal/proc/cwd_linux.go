//go:build linux

package proc

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

func list() ([]Process, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("proc: listing processes: %w", err)
	}
	var out []Process
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		dir := "/proc/" + e.Name()
		b, err := os.ReadFile(filepath.Join(dir, "stat"))
		if err != nil {
			continue // gone since the listing
		}
		p := Process{PID: pid}
		p.PPID, p.Created = fromStat(b)
		// Another user's process keeps its directory to itself; it stays
		// empty.
		p.Cwd, _ = os.Readlink(filepath.Join(dir, "cwd"))
		if b, err := os.ReadFile(filepath.Join(dir, "comm")); err == nil {
			p.Name = string(bytes.TrimSpace(b))
		}
		out = append(out, p)
	}
	return out, nil
}

// fromStat reads the parent pid and the start time, fields 4 and 22 of
// /proc/<pid>/stat. The second field is the command in parentheses and may
// itself hold spaces or parentheses, so fields are counted from the last
// closing parenthesis. The start time is in clock ticks since boot, and a
// process that loses its parent is given a new one, so the chain is sound;
// the time is kept so that both systems are checked the same way.
func fromStat(b []byte) (ppid int, started uint64) {
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0, 0
	}
	f := bytes.Fields(b[i+1:])
	if len(f) < 20 {
		return 0, 0
	}
	ppid, _ = strconv.Atoi(string(f[1]))
	started, _ = strconv.ParseUint(string(f[19]), 10, 64)
	return ppid, started
}
