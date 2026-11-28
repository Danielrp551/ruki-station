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
		cwd, err := os.Readlink(filepath.Join(dir, "cwd"))
		if err != nil {
			continue // another user's, or gone since the listing
		}
		p := Process{PID: pid, Cwd: cwd}
		if b, err := os.ReadFile(filepath.Join(dir, "comm")); err == nil {
			p.Name = string(bytes.TrimSpace(b))
		}
		if b, err := os.ReadFile(filepath.Join(dir, "stat")); err == nil {
			p.PPID = ppidFromStat(b)
		}
		out = append(out, p)
	}
	return out, nil
}

// ppidFromStat reads the fourth field of /proc/<pid>/stat. The second field
// is the command in parentheses and may itself hold spaces or parentheses,
// so the fields are counted from the last closing parenthesis.
func ppidFromStat(b []byte) int {
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0
	}
	f := bytes.Fields(b[i+1:])
	if len(f) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(string(f[1]))
	return n
}
