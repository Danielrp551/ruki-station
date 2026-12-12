package station

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// One part that does not read, or never ends, is said as unread, and the
// others are there.
func TestGather(t *testing.T) {
	t.Parallel()
	stop := make(chan struct{})
	defer close(stop)
	limited, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	at := time.Now()
	w := gather(limited, []part{
		{"slow", func() (func(*notices.Waiting), error) { <-stop; return nil, nil }},
		{"good", func() (func(*notices.Waiting), error) {
			return func(w *notices.Waiting) { w.Approval = true }, nil
		}},
		{"broken", func() (func(*notices.Waiting), error) { return nil, errors.New("x") }},
		{"nothing", func() (func(*notices.Waiting), error) { return nil, nil }},
		{"panics", func() (func(*notices.Waiting), error) { panic("x") }},
		{"half", func() (func(*notices.Waiting), error) {
			return func(w *notices.Waiting) { w.NoCheck = true }, errors.New("x")
		}},
	})
	if !w.Approval || !w.NoCheck || !slices.Equal(w.Unread, []string{"broken", "half", "panics", "slow"}) || time.Since(at) > 5*time.Second {
		t.Errorf("%+v, in %s", w, time.Since(at))
	}
}

// A machine that asked to join the config group waits for another's person,
// and not for a preview of its own; one in no group waits for nothing.
func TestWhatWaitsBeforeTheGroup(t *testing.T) {
	t.Parallel()
	laptop, pc := machineAt(t), machineAt(t)
	if w := pc.WhatWaits(ctx, "x", time.Now()); w.Approval || len(w.Unread) > 0 {
		t.Errorf("in no group: %+v", w)
	}
	dir := t.TempDir()
	if _, err := laptop.Config().InitWorkspace(ctx, Folder(dir), ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pc.Config().RequestWorkspace(ctx, Folder(dir), ""); err != nil {
		t.Fatal(err)
	}
	if w := pc.WhatWaits(ctx, "x", time.Now()); w.Approval {
		t.Errorf("asked to join: %+v", w)
	}
	if w := laptop.WhatWaits(ctx, "x", time.Now()); !w.Approval {
		t.Errorf("never approved: %+v", w)
	}
	// A record of what was said that does not read is said once, though
	// nothing is applied here.
	writeOld(t, laptop.saidPath(), "{")
	for _, want := range []bool{true, false} {
		w := laptop.WhatWaits(ctx, "x", time.Now())
		if err := w.Remember(); err != nil || w.WidenedUnknown != want {
			t.Errorf("a damaged record: said %v, %v", w.WidenedUnknown, err)
		}
	}
}

// A Claude Code whose check is worth nothing is said for as long as it is the
// one there.
func TestWhatWaitsForClaudeCode(t *testing.T) {
	t.Parallel()
	laptop, _ := publishedPair(t)
	writeOld(t, laptop.ClaudeCode(), "MZ")
	r, err := laptop.ProfileRun("default", laptop.ClaudeCode())
	if err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(r.Dir, "seen"), "")
	if w := laptop.WhatWaits(ctx, "x", time.Now()); w.NoCheck || len(w.Profiles) != 1 {
		t.Errorf("never asked: %+v", w)
	}
	c, ok := r.Doctor.(apply.Claude)
	if !ok {
		t.Fatalf("%T", r.Doctor)
	}
	data, err := json.Marshal(map[string]any{"build": c.Build(), "at": time.Now().Add(-72 * time.Hour), "usable": false})
	if err != nil {
		t.Fatal(err)
	}
	writeOld(t, filepath.Join(c.Dir, "doctor.json"), string(data))
	if w := laptop.WhatWaits(ctx, "x", time.Now()); !w.NoCheck {
		t.Errorf("worth nothing, three days ago: %+v", w)
	}
	writeOld(t, laptop.ClaudeCode(), "MZ, and newer")
	if w := laptop.WhatWaits(ctx, "x", time.Now()); w.NoCheck {
		t.Errorf("once another is there: %+v", w)
	}
}

// A cycle of memory's keeps how it went, as the others' do; a preview, and
// one a person stopped, do not.
func TestMemorysCycleIsKept(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	dir := t.TempDir()
	if _, err := s.Init(ctx, Folder(dir)); err != nil {
		t.Fatal(err)
	}
	last := func() (reconcile.CycleResult, bool) {
		t.Helper()
		r, found, err := reconcile.LastCycle(s.stateDir())
		if err != nil {
			t.Fatal(err)
		}
		return r, found
	}
	if _, err := s.Sync(ctx, DefaultPolicy(), true); err != nil {
		t.Fatal(err)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	_, _ = s.Sync(stopped, DefaultPolicy(), false)
	if r, found := last(); found {
		t.Errorf("a preview, or one stopped, is kept: %+v", r)
	}
	if _, err := s.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Fatal(err)
	}
	good, found := last()
	if !found || good.Outcome != "done" || good.Good.IsZero() {
		t.Fatalf("a good one: %+v, %v", good, found)
	}
	// Nor is one that found another at it.
	l, err := lockfile.Acquire(filepath.Join(s.stateDir(), "lock"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sync(ctx, DefaultPolicy(), false); !errors.Is(err, lockfile.ErrHeld) {
		t.Errorf("with another at it: %v", err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if r, _ := last(); !r.Ended.Equal(good.Ended) {
		t.Errorf("one that found another is kept: %+v", r)
	}
	if err := os.Rename(dir, dir+"-gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sync(ctx, DefaultPolicy(), false); err == nil {
		t.Fatal("with the remote gone, it ended well")
	}
	if r, _ := last(); r.Outcome != "failed" || !r.Good.Equal(good.Good) {
		t.Errorf("a failed one: %+v", r)
	}
}
