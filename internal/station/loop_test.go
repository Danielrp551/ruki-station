package station

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/apply"
)

// A profile in use is left with nothing said, unless something was done of it
// first.
func TestWhatTheLoopLeaves(t *testing.T) {
	t.Parallel()
	busy := fmt.Errorf("x: %w", apply.ErrBusy)
	for name, tc := range map[string]struct {
		l    Looped
		want bool
	}{
		"in use":              {Looped{Err: busy}, true},
		"nothing wrong":       {Looped{}, false},
		"another error":       {Looped{Err: errors.New("x")}, false},
		"published, in use":   {Looped{Result: apply.Result{Captured: []apply.Captured{{}}}, Err: busy}, false},
		"written, in use":     {Looped{Result: apply.Result{Wrote: []string{"/a"}}, Err: busy}, false},
		"taken up and in use": {Looped{Result: apply.Result{Resumed: []string{"/a"}}, Err: busy}, false},
	} {
		if got := tc.l.left(); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// What did not end well is said once a session saw it an hour before: the
// same, and by a clock that was not ahead.
func TestWhatASessionSaw(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	if err := os.MkdirAll(s.Config().syncDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	last, now := time.Now().Add(-30*time.Hour), time.Now()
	for _, step := range []struct {
		name      string
		last, now time.Time
		want      bool
	}{
		{"first", last, now, false},
		{"a moment later", last, now.Add(59 * time.Minute), false},
		{"an hour later", last, now.Add(61 * time.Minute), true},
		{"still", last, now.Add(50 * time.Hour), true},
		{"it ended well meanwhile", last.Add(time.Hour), now.Add(51 * time.Hour), false},
		{"an hour after that", last.Add(time.Hour), now.Add(53 * time.Hour), true},
		{"seen by a clock that was ahead", last.Add(time.Hour), now, false},
		{"an hour after that too", last.Add(time.Hour), now.Add(2 * time.Hour), true},
	} {
		saw := s.readSeen()
		if got := saw.before("x", step.last, step.now); got != step.want {
			t.Errorf("%s: %v", step.name, got)
		}
		saw.keep()
	}
	// What is asked of no more is forgotten, and one that does not read is
	// seen anew.
	s.readSeen().keep()
	if saw := s.readSeen(); len(saw.was) > 0 {
		t.Errorf("kept: %v", saw.was)
	}
	writeOld(t, filepath.Join(s.Config().syncDir(), "notices-seen.json"), "{")
	if saw := s.readSeen(); saw.before("x", last, now) {
		t.Error("one that does not read says it was seen")
	}
}
