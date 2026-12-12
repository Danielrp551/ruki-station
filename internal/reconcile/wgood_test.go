package reconcile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/remote"
)

// The last cycle that did not fail is remembered through those that do, with
// why the last one did.
func TestTheLastGoodCycleIsRemembered(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	last := func() CycleResult {
		t.Helper()
		r, found, err := LastCycle(state)
		if err != nil || !found {
			t.Fatalf("%v, %v", found, err)
		}
		return r
	}
	began := time.Now().Add(-time.Minute)
	KeepFailedCycle(state, began, errors.New("x"))
	first := last()
	if !first.Good.IsZero() || first.Cause != "" || !first.Since.Equal(began) {
		t.Errorf("none was good: %+v", first)
	}
	KeepFailedCycle(state, time.Now(), errors.New("x"))
	if r := last(); !r.Since.Equal(first.Since) {
		t.Errorf("failing still: %+v", r)
	}
	KeepMemoryCycle(state, began, Report{Read: 2, Published: 3}, nil)
	good := last()
	if !good.Since.IsZero() || good.Outcome != "done" || !good.Good.Equal(good.Ended) || good.Read != 2 || good.Published != 3 {
		t.Errorf("a good one: %+v", good)
	}
	for range 2 {
		KeepMemoryCycle(state, began, Report{}, fmt.Errorf("x: %w", remote.ErrUnavailable))
		if r := last(); r.Outcome != "failed" || !r.Good.Equal(good.Ended) || r.Cause != remote.NoRemote {
			t.Errorf("then a failure: %+v", r)
		}
	}
	// One a release before kept says nothing of it, and was good itself.
	old := `{"Began":"2026-12-01T10:00:00Z","Ended":"2026-12-01T10:00:05Z","Outcome":"done","Read":0}`
	if err := os.WriteFile(filepath.Join(state, lastCycle), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	KeepFailedCycle(state, began, errors.New("x"))
	if r := last(); !r.Good.Equal(time.Date(2026, 12, 1, 10, 0, 5, 0, time.UTC)) || !r.Since.Equal(began) {
		t.Errorf("after one of an older release: %+v", r)
	}
	if err := os.WriteFile(filepath.Join(state, lastCycle), []byte(strings.Replace(old, "done", "failed", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	KeepFailedCycle(state, began, errors.New("x"))
	if r := last(); !r.Good.IsZero() || !r.Since.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("after a failed one of an older release: %+v", r)
	}
}
