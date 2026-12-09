package reconcile

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Tests of what a cycle says (design, step 13, 13d).

// The copies a cycle published that the file here does not hold, as Local
// says, are said apart from those it does; a preview, which writes nothing,
// says them as it found them.
func TestCopiesNotHereAreSaidApart(t *testing.T) {
	t.Parallel()
	here, later := "a.conflict-11111111.md", "c.conflict-22222222.md"
	run := func(preview bool) *wrun {
		return &wrun{
			s:       &session{state: &state{Local: map[string]string{here: "id-a", later: "an older version"}}},
			copyIDs: map[string]string{here: "id-a", later: "id-c"},
			preview: preview,
			r:       WorkspaceReport{Copies: []string{here, later}},
		}
	}
	c := run(false)
	c.closeReport()
	if !slices.Equal(c.r.Copies, []string{here}) || !slices.Equal(c.r.CopiesLater, []string{later}) {
		t.Errorf("copies %v, later %v", c.r.Copies, c.r.CopiesLater)
	}
	p := run(true)
	p.closeReport()
	if len(p.r.Copies) != 2 || len(p.r.CopiesLater) != 0 {
		t.Errorf("a preview: copies %v, later %v", p.r.Copies, p.r.CopiesLater)
	}
}

// A lapsed stop request is removed by the cycle that finds it, so it is
// said once.
func TestALapsedStopRequestIsSaidOnce(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	p := laptop.policy()
	p.StopFile = filepath.Join(t.TempDir(), "stop")
	askedBy(t, p.StopFile, time.Now().Add(-StopWait-time.Minute))
	r, err := WorkspaceCycle(ctx, laptop.Machine, p)
	if note := noteHaving(r.CycleNotes, "is passed by"); err != nil || !strings.HasSuffix(note, "; removed") {
		t.Errorf("the lapsed request: %q, %v", r.CycleNotes, err)
	}
	if _, err := os.Stat(p.StopFile); err == nil {
		t.Error("the lapsed request was left")
	}
	if r, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil || noteHaving(r.CycleNotes, "passed by") != "" {
		t.Errorf("said again: %q, %v", r.CycleNotes, err)
	}
}

// dropLapsed removes only what it read: a request written in its place
// since is another's, and one not read whole stays.
func TestDropLapsedRemovesOnlyWhatItRead(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "stop")
	if err := os.WriteFile(file, []byte(`{"pid":2,"at":3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if dropLapsed(file, []byte(`{"pid":2,"at":1}`)) {
		t.Error("a request written since was removed")
	}
	if dropLapsed(file, nil) {
		t.Error("a request not read was removed")
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the request is gone: %v", err)
	}
	if !dropLapsed(file, []byte(`{"pid":2,"at":3}`)) {
		t.Error("the request read was not removed")
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("the request read is still there")
	}
}
