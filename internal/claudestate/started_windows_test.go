//go:build windows

package claudestate

import (
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A start as ProcessStart says it is told against a process as Running lists
// it: the same instant only (research 85, 15c1).
func TestStartedAs(t *testing.T) {
	at := time.Date(2026, 12, 24, 20, 18, 0, 123456700, time.UTC)
	ft := windows.NsecToFiletime(at.UnixNano())
	start := strconv.FormatUint(uint64(ft.HighDateTime)<<32|uint64(ft.LowDateTime), 10)
	for name, c := range map[string]struct {
		p     Process
		start string
		want  bool
	}{
		"the same start":       {Process{PID: 1, Started: at}, start, true},
		"another start":        {Process{PID: 1, Started: at.Add(time.Microsecond)}, start, false},
		"no start listed":      {Process{PID: 1}, start, false},
		"a start not a number": {Process{PID: 1, Started: at}, "0F40-A", false},
		"no start in the note": {Process{PID: 1, Started: at}, "", false},
		"a start of zero":      {Process{PID: 1, Started: time.Unix(0, 0)}, "0", false},
	} {
		if got := StartedAs(c.p, c.start); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	// A Claude Code running, as Running lists it, against its start as
	// ProcessStart says it: the same.
	pid := claudeRunning(t)
	start = ProcessStart(pid)
	for range 50 {
		list, err := Running()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range list {
			if p.PID == pid {
				if !StartedAs(p, start) {
					t.Fatalf("%+v against %q", p, start)
				}
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("not listed")
}
