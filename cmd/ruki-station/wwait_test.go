package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/lockfile"
)

// A person's workspace sync, mark, restore and leave say, on the screen,
// that they wait for a cycle holding the group's lock. Found by the trial
// (design, step 12, 12d): the leave waited in silence, its station copied
// for the workspace before the saying was set on it.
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
		// The command tries the lock again each second: it is let go once
		// the command has met it held at least once.
		released := make(chan struct{})
		go func() {
			defer close(released)
			time.Sleep(1500 * time.Millisecond)
			_ = held.Release()
		}()
		out, errs, _ := m.cli(t, args...)
		<-released
		if !strings.Contains(out, "A workspace cycle is running: it was asked to stop, and this waits for it") {
			t.Errorf("%v did not say it waits:\n%s\n%s", args, out, errs)
		}
	}
}
