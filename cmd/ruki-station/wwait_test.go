package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/lockfile"
)

// waitsLine is what a person's command says when a cycle holds the lock.
const waitsLine = "A workspace cycle is running: it was asked to stop, and this waits for it"

// sayings is a command's output, read while the command runs: said is
// closed once it has said it waits.
type sayings struct {
	mu   sync.Mutex
	b    bytes.Buffer
	said chan struct{}
	once sync.Once
}

func (s *sayings) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b.Write(p)
	if strings.Contains(s.b.String(), waitsLine) {
		s.once.Do(func() { close(s.said) })
	}
	return len(p), nil
}

func (s *sayings) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// A person's workspace sync, mark, restore and leave say, on the screen,
// that they wait for a cycle holding the group's lock. Found by the trial
// (design, step 12, 12d): the leave waited in silence, its station copied
// for the workspace before the saying was set on it.
//
// The lock is let go once the command has said it waits, not after a time:
// on a slow runner a command took more than the second and a half the test
// once gave it to meet the lock, and was taken for silent (CI, 2026-12-10).
func TestAPersonsCommandSaysItWaitsForACycle(t *testing.T) {
	m := newMachine(t)
	if _, errs, code := m.cli(t, "workspace", "init", "--remote", t.TempDir(), "--root", m.root(t)); code != 0 {
		t.Fatalf("workspace init: %d %s", code, errs)
	}
	lock := filepath.Join(m.ruki, "workspace", "state", "lock")
	for _, args := range [][]string{
		{"workspace", "sync"},
		{"workspace", "mark"},
		{"workspace", "restore", "--held"},
		{"workspace", "leave"},
	} {
		held, err := lockfile.Acquire(lock)
		if err != nil {
			t.Fatal(err)
		}
		out := &sayings{said: make(chan struct{})}
		released := make(chan struct{})
		go func() {
			defer close(released)
			select {
			case <-out.said:
			case <-time.After(time.Minute):
			}
			_ = held.Release()
		}()
		t.Setenv("RUKI_STATION_HOME", m.ruki)
		t.Setenv("USERPROFILE", m.home)
		t.Setenv("HOME", m.home)
		var errs bytes.Buffer
		run(args, out, &errs)
		<-released
		if !strings.Contains(out.String(), waitsLine) {
			t.Errorf("%v did not say it waits:\n%s\n%s", args, out.String(), errs.String())
		}
	}
}
