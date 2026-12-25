package claudestate

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A registration that does not read, written before the machine last
// started, was left by a process gone with it, as a power cut leaves one in
// zeros (research 79): it is said, is no doubt, and is left as it is. One
// written since, or with the start not known, is a doubt, as before.
func TestARegistrationLeftByAPowerCut(t *testing.T) {
	zeros := string(make([]byte, 504))
	for name, c := range map[string]struct {
		written, boot time.Time
		leftover      bool
	}{
		"written before the start":       {time.Now().Add(-8 * time.Hour), time.Now().Add(-time.Hour), true},
		"written since the start":        {time.Now().Add(-time.Minute), time.Now().Add(-time.Hour), false},
		"written right as it started":    {time.Now().Add(-time.Hour - time.Second), time.Now().Add(-time.Hour), false},
		"the start not known":            {time.Now().Add(-8 * time.Hour), time.Time{}, false},
		"the start not known, just made": {time.Now(), time.Time{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := profileWith(t, zeros)
			f := filepath.Join(p.ConfigDir, "sessions", "0.json")
			if err := os.Chtimes(f, c.written, c.written); err != nil {
				t.Fatal(err)
			}
			o := readOpenWith([]Profile{p}, nil, nil, time.Now(), c.boot)
			// Said by the folder's real path: the tests' own may be given by
			// its short name (C:\Users\ABCDEF~1\..., as the gate gives it).
			real, err := RealPath(filepath.Dir(f))
			if err != nil {
				t.Fatal(err)
			}
			if c.leftover {
				if len(o.Doubts) != 0 || len(o.Leftover) != 1 || !strings.EqualFold(o.Leftover[0], filepath.Join(real, "0.json")) {
					t.Fatalf("%+v", o)
				}
			} else if len(o.Doubts) != 1 || len(o.Leftover) != 0 {
				t.Fatalf("%+v", o)
			}
			if b, err := os.ReadFile(f); err != nil || string(b) != zeros {
				t.Fatalf("the file was touched: %v", err)
			}
		})
	}
}

// One left before the start beside a live session: that one is open, the
// other said, and nothing is in doubt.
func TestALeftoverBesideALiveSession(t *testing.T) {
	pid := claudeRunning(t)
	p := profileWith(t, registration(pid, "C1", "x"), "{")
	if runtime.GOOS != "windows" {
		p = profileWith(t, registration(pid, "C1", ""), "{")
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(filepath.Join(p.ConfigDir, "sessions", "1.json"), old, old); err != nil {
		t.Fatal(err)
	}
	o := readOpenWith([]Profile{p}, nil, nil, time.Now(), time.Now().Add(-time.Hour))
	if runtime.GOOS == "windows" {
		// "x" is a start not understood: a doubt of its own, not the leftover's.
		if len(o.Doubts) != 1 || strings.Contains(o.Doubts[0], "1.json") || len(o.Leftover) != 1 {
			t.Fatalf("%+v", o)
		}
		return
	}
	if len(o.Doubts) != 0 || !o.IDs["c1"] || len(o.Leftover) != 1 || len(o.Windows["c1"]) != 1 || o.Windows["c1"][0].PID != pid {
		t.Fatalf("%+v", o)
	}
}

// The windows of a conversation are its registrations' processes, with the
// start each recorded.
func TestTheWindowsOfAConversation(t *testing.T) {
	pid := claudeRunning(t)
	start := ProcessStart(pid)
	if runtime.GOOS == "windows" && start == "" {
		t.Fatal("the start of a process running is not read")
	}
	made := time.Now()
	o := ReadOpen([]Profile{profileWith(t, registration(pid, "0F40-A", start))}, nil, time.Now())
	if w := o.Windows["0f40-a"]; len(o.Doubts) != 0 || len(w) != 1 || w[0].PID != pid || w[0].Start != start {
		t.Fatalf("%+v", o)
	}
	// When its registration was made, where the system says (the review of
	// 15c, G1).
	if got := o.Windows["0f40-a"][0].Registered; runtime.GOOS == "windows" && (got.Before(made.Add(-time.Minute)) || got.After(time.Now().Add(time.Second))) ||
		runtime.GOOS != "windows" && !got.IsZero() {
		t.Fatalf("registered %v, made about %v", got, made)
	}
	if !Alive(pid, start) {
		t.Fatal("a process running is not alive")
	}
	if Alive(0x7ffffff0, "") {
		t.Fatal("a pid nobody has is alive")
	}
	if runtime.GOOS == "windows" && Alive(pid, "132539328000000000") {
		t.Fatal("a pid used again is taken for the one recorded")
	}
}

// The machine's start is known where it can be, and is in the past.
func TestBootTime(t *testing.T) {
	t.Parallel()
	boot, ok := BootTime()
	switch runtime.GOOS {
	case "windows", "linux", "darwin":
		if !ok || !boot.Before(time.Now()) || time.Since(boot) > 10*365*24*time.Hour {
			t.Fatalf("%v %v", boot, ok)
		}
	default:
		if ok {
			t.Fatalf("known: %v", boot)
		}
	}
}

// A registration caught as Claude Code writes it in place is read again for a
// moment: one that reads then is open, with no doubt, whenever in that moment
// it is written; one that still does not is a doubt, or a leftover (the review
// of 15c, H4). The writing is forced at a given reading, never left to time.
func TestARegistrationIsReadAgainForAMoment(t *testing.T) {
	pid := claudeRunning(t)
	p := profileWith(t, "")
	f := filepath.Join(p.ConfigDir, "sessions", "0.json")
	fi, err := os.Stat(f)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { beforeReread = nil })
	for _, at := range []int{1, 3} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		reads := 0
		beforeReread = func(path string) {
			// The file by what it is, whatever name the path gives it.
			if pi, err := os.Stat(path); err != nil || !os.SameFile(pi, fi) {
				t.Errorf("another file: %s", path)
				return
			}
			if reads++; reads == at {
				if err := os.WriteFile(f, []byte(registration(pid, "C1", "")), 0o600); err != nil {
					t.Error(err)
				}
			}
		}
		if o := readOpenWith([]Profile{p}, nil, nil, time.Now(), time.Time{}); len(o.Doubts) != 0 || !o.IDs["c1"] || reads != at {
			t.Fatalf("written at the reading %d, %d readings: %+v", at, reads, o)
		}
	}
	reads := 0
	beforeReread = func(string) { reads++ }
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if o := readOpenWith([]Profile{p}, nil, nil, time.Now(), time.Time{}); len(o.Doubts) != 1 || reads < 2 {
		t.Fatalf("%d readings: %+v", reads, o)
	}
}
