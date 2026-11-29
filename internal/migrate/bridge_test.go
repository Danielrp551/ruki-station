package migrate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/pathspell"
	"github.com/Danielrp551/ruki-station/internal/proc"
)

func bridgeOpts(t *testing.T, f fixture) ApplyOptions {
	t.Helper()
	o := applyOpts(t, f)
	o.Bridge = true
	return o
}

// Sessions that were running before the move keep the paths they started
// with: a plugin hook that runs a script from the moved folder before every
// command would fail, and a failing hook lets the command through. A bridge
// leaves the old path pointing at the new one until they restart.
func TestABridgeKeepsTheOldPathWorkingAndUndoTakesItAway(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	res, err := Apply(bridgeOpts(t, f))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got, ok := link.Target(f.from); !ok || !strings.EqualFold(filepath.Clean(got), filepath.Clean(f.to)) {
		t.Fatalf("Target(%s) = %q, %v; want a link to %s", f.from, got, ok, f.to)
	}
	b, err := os.ReadFile(filepath.Join(f.from, "pipelines", "run.py"))
	if err != nil {
		t.Fatalf("reading through the bridge: %v", err)
	}
	if pathspell.Count(string(b), f.to).Total() == 0 {
		t.Errorf("the file read through the bridge is not the moved one: %q", b)
	}

	if _, err := Undo(f.home, res.Journal); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if _, isLink := link.Target(f.from); isLink || !exists(filepath.Join(f.from, "pipelines", "run.py")) || exists(f.to) {
		t.Errorf("after undo: %s is a link %v, has its files %v; %s exists %v",
			f.from, isLink, exists(filepath.Join(f.from, "pipelines", "run.py")), f.to, exists(f.to))
	}
}

func TestAMigrationWithABridgeStoppedAtAnyStepRollsBackExactly(t *testing.T) {
	t.Parallel()
	for k := 1; ; k++ {
		f := newApplyFixture(t)
		root := filepath.Dir(f.home)
		before := snapshot(t, root)
		opts := bridgeOpts(t, f)
		opts.failAt = k
		_, err := Apply(opts)
		if err == nil {
			t.Logf("checked every stop point: %d steps", k-1)
			return
		}
		if !errors.Is(err, errInjected) {
			t.Fatalf("step %d: Apply failed on its own: %v", k, err)
		}
		if _, isLink := link.Target(f.from); isLink {
			t.Fatalf("step %d: the bridge was left behind", k)
		}
		assertSnapshot(t, root, before)
	}
}

func TestASweepWorksAcrossABridge(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	if _, err := Apply(bridgeOpts(t, f)); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	notes := filepath.Join(f.to, "notes.md")
	write(t, notes, "see "+f.from+`\pipelines`+"\n")
	if _, err := Sweep(sweepOpts(t, f)); err != nil {
		t.Fatalf("Sweep across a bridge: %v", err)
	}
	if b, _ := os.ReadFile(notes); pathspell.Count(string(b), f.from).Total() != 0 {
		t.Errorf("the sweep left %q", b)
	}
	// Anything else at the old path is still refused.
	g, _ := movedWithLeftovers(t)
	mkdir(t, g.from)
	if _, err := BuildSweep(Options{Home: g.home, From: g.from, To: g.to}); err == nil {
		t.Error("BuildSweep accepted an old path that is a real folder again")
	}
}

// Removing the bridge while a session from before the move still runs would
// break that session, so it is refused unless forced. A session whose start
// cannot be told counts as one from before.
func TestUnbridgeWaitsForTheSessionsFromBeforeTheMove(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	if _, err := Apply(bridgeOpts(t, f)); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	elsewhere := filepath.Join(filepath.Dir(f.home), "elsewhere")
	mkdir(t, elsewhere)
	reg := fmt.Sprintf(`{"pid":%d,"sessionId":"x","cwd":%q,"name":"old-session"}`, os.Getpid(), elsewhere)
	session := filepath.Join(f.home, ".claude", "sessions", fmt.Sprintf("%d.json", os.Getpid()))
	write(t, session, reg)

	if err := Unbridge(f.home, f.from, f.to, false); err == nil || !strings.Contains(err.Error(), "old-session") {
		t.Fatalf("Unbridge = %v, want a refusal naming the session from before", err)
	}
	if _, isLink := link.Target(f.from); !isLink {
		t.Fatal("the refused unbridge removed the bridge")
	}
	if err := Unbridge(f.home, f.from, f.to, true); err != nil {
		t.Fatalf("forced Unbridge: %v", err)
	}
	if exists(f.from) || !exists(filepath.Join(f.to, "pipelines", "run.py")) {
		t.Errorf("after unbridge: %s exists %v, the moved files exist %v", f.from, exists(f.from), exists(filepath.Join(f.to, "pipelines", "run.py")))
	}
	if err := Unbridge(f.home, f.from, f.to, true); err == nil {
		t.Error("Unbridge succeeded where there is no bridge")
	}
}

// Where the registration says when the session started, one that started
// after the bridge does not hold it up.
func TestASessionStartedAfterTheBridgeDoesNotHoldItUp(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows registrations record when a session started")
	}
	t.Parallel()
	f := newApplyFixture(t)
	if _, err := Apply(bridgeOpts(t, f)); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	elsewhere := filepath.Join(filepath.Dir(f.home), "elsewhere")
	mkdir(t, elsewhere)
	pid := startSleeper(t, elsewhere)
	snap, err := proc.Take()
	if err != nil {
		t.Fatal(err)
	}
	var created uint64
	for _, p := range snap {
		if p.PID == pid {
			created = p.Created
		}
	}
	if created == 0 {
		t.Fatalf("could not read when pid %d started", pid)
	}
	reg := fmt.Sprintf(`{"pid":%d,"sessionId":"y","cwd":%q,"name":"new-session","procStart":"%d"}`, pid, elsewhere, created)
	write(t, filepath.Join(f.home, ".claude", "sessions", fmt.Sprintf("%d.json", pid)), reg)

	if err := Unbridge(f.home, f.from, f.to, false); err != nil {
		t.Fatalf("Unbridge with only a session from after the bridge: %v", err)
	}
	if exists(f.from) {
		t.Error("the bridge is still there")
	}
}
