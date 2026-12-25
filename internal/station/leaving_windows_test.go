//go:build windows

package station

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/talk"
)

// A process that left at /exit is told by its note's pid and start; another
// process given the same pid since is not, nor one of no note (research 85,
// 15c1).
func TestLeavingOf(t *testing.T) {
	at := time.Date(2026, 12, 24, 20, 18, 54, 600000000, time.UTC)
	ft := windows.NsecToFiletime(at.UnixNano())
	start := strconv.FormatUint(uint64(ft.HighDateTime)<<32|uint64(ft.LowDateTime), 10)
	reads := 0
	leaving := leavingOf(func() []talk.Left { reads++; return []talk.Left{{PID: 4242, Start: start}} })
	for name, c := range map[string]struct {
		p    claudestate.Process
		want bool
	}{
		"the window that left":            {claudestate.Process{PID: 4242, Started: at}, true},
		"its pid, begun at another time":  {claudestate.Process{PID: 4242, Started: at.Add(time.Second)}, false},
		"another pid, begun at that time": {claudestate.Process{PID: 4243, Started: at}, false},
		"its pid, no start listed":        {claudestate.Process{PID: 4242}, false},
	} {
		if got := leaving(c.p); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if reads != 1 {
		t.Errorf("the notes read %d times", reads)
	}
	if leavingOf(func() []talk.Left { return nil })(claudestate.Process{PID: 4242, Started: at}) {
		t.Error("no notes")
	}
	// Not asked, not read: a turn with no Claude Code unregistered reads none.
	leavingOf(func() []talk.Left { t.Error("read with nothing asked"); return nil })
}

// The turn's reading of what is open: a Claude Code running with no
// registration is a doubt, but not the one whose note, left at /exit in the
// last seconds, names its pid and start (research 85, 15c1).
func TestTheTurnTakesAWindowThatLeftForNoDoubt(t *testing.T) {
	s := machineAt(t)
	at := time.Now().Add(-time.Minute).Truncate(100 * time.Nanosecond)
	ft := windows.NsecToFiletime(at.UnixNano())
	start := strconv.FormatUint(uint64(ft.HighDateTime)<<32|uint64(ft.LowDateTime), 10)
	native := filepath.Join(s.UserHome, ".local", "bin", "claude.exe")
	s.processes = func() ([]claudestate.Process, error) {
		return []claudestate.Process{{PID: 4242, Parent: 1, Program: native, Started: at}}, nil
	}
	profiles, err := claudestate.Profiles(s.UserHome)
	if err != nil {
		t.Fatal(err)
	}
	open := func() error {
		sh, _ := s.talkShadow(t.TempDir(), "m1", projects(s), profiles, false)
		_, err := sh.Open()
		return err
	}
	if err := open(); err == nil || !strings.Contains(err.Error(), "no registration") {
		t.Fatalf("with no note: %v", err)
	}
	n := talk.Left{File: "C--src-demo/aaaaaaaa-0000-4000-8000-000000000001.jsonl", ID: "f-1", Size: 1, Mtime: 1, At: time.Now().UnixNano(), PID: 4242, Start: start}
	if err := talk.WriteLeft(s.talkPath("exits"), n); err != nil {
		t.Fatal(err)
	}
	if err := open(); err != nil {
		t.Fatalf("with its note: %v", err)
	}
}
