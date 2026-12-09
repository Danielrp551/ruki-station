package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/station"
)

// Each status says both groups, the workspace's with its last cycle
// (design, step 13, 13e and R12).
func TestEachStatusSaysBothGroups(t *testing.T) {
	m := newMachine(t)
	root := m.root(t)
	// Only the workspace group: status fails as before, workspace status
	// says memory's group is none here.
	if _, errs, code := m.cli(t, "workspace", "init", "--remote", t.TempDir(), "--root", root); code != 0 {
		t.Fatal(errs)
	}
	out, errs, code := m.cli(t, "workspace", "status")
	if code != 0 || !strings.Contains(out, "Last cycle: none yet.") || !strings.Contains(out, "Memory's group: none here") {
		t.Errorf("workspace status, no cycle yet: %d %s\n%s", code, errs, out)
	}
	if _, errs, code := m.cli(t, "workspace", "sync", "--approve", approvalCode(t, m)); code != 0 {
		t.Fatalf("the first cycle: %s", errs)
	}
	out, _, _ = m.cli(t, "workspace", "status")
	if !strings.Contains(out, "Last cycle: ") || !strings.Contains(out, "; done.") {
		t.Errorf("workspace status after a cycle:\n%s", out)
	}
	// Memory's group too: each status says the other.
	if _, errs, code := m.cli(t, "init", "--remote", t.TempDir()); code != 0 {
		t.Fatal(errs)
	}
	out, _, code = m.cli(t, "status")
	if code != 0 || !strings.Contains(out, "\nWorkspace group: ") || !strings.Contains(out, "for the files under "+root+": ") ||
		!strings.Contains(out, "1 members; approval ") || !strings.Contains(out, "  Last cycle: ") {
		t.Errorf("status:\n%s", out)
	}
	out, _, _ = m.cli(t, "workspace", "status")
	if !strings.Contains(out, "\nMemory's group: ") || !strings.Contains(out, "1 members (ruki-station status says more).") {
		t.Errorf("workspace status with memory's group:\n%s", out)
	}
	// Memory's lock held throughout: busy, said, and the status goes on.
	held, err := lockfile.Acquire(filepath.Join(m.ruki, "sync", "state", "lock"))
	if err != nil {
		t.Fatal(err)
	}
	out, _, code = m.cli(t, "workspace", "status")
	_ = held.Release()
	if code != 0 || !strings.Contains(out, "Memory's group: busy now") {
		t.Errorf("workspace status, memory's lock held: %d\n%s", code, out)
	}
}

// approvalCode runs a preview on m and returns the code to approve it by.
func approvalCode(t *testing.T, m machine) string {
	t.Helper()
	out, errs, code := m.cli(t, "workspace", "preview")
	if code != 0 {
		t.Fatalf("preview: %d %s", code, errs)
	}
	return field(t, out, `workspace sync --approve (\S+)`)
}

// What the last cycle's line says: how long ago, how it ended, an error on
// one line, a result that does not read, a cycle under way, a mark too old
// for a cycle under way, and the mark of the cycle the result is of.
func TestTheLastCycleIsSaidRightly(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.Local)
	began := now.Add(-3 * 24 * time.Hour)
	say := func(s station.WorkspaceStatus) string {
		var b strings.Builder
		sayLastCycle(&b, s, "", now)
		return b.String()
	}
	last := reconcile.CycleResult{Began: began, Ended: began.Add(time.Minute), Outcome: "failed", Error: "one\ntwo", Published: 2}
	if out := say(station.WorkspaceStatus{HasLast: true, Last: last}); !strings.Contains(out, ", 2 days ago: ") ||
		!strings.Contains(out, "published 2,") || !strings.HasSuffix(out, "; failed: one; two.\n") {
		t.Errorf("a failed cycle days ago:\n%s", out)
	}
	last.Outcome, last.Ended = "cut", now.Add(-30*time.Minute)
	if out := say(station.WorkspaceStatus{HasLast: true, Last: last}); !strings.Contains(out, "30 minutes ago") || !strings.HasSuffix(out, "; cut, the next goes on.\n") {
		t.Errorf("a cut cycle:\n%s", out)
	}
	last.Ended = now.Add(-30 * time.Hour)
	if out := say(station.WorkspaceStatus{HasLast: true, Last: last}); !strings.Contains(out, "30 hours ago") {
		t.Errorf("a cycle a day and more ago:%s", out)
	}
	if out := say(station.WorkspaceStatus{HasLast: true, LastErr: errors.New("it does not read")}); !strings.Contains(out, "Last cycle: it does not read; run status again.") {
		t.Errorf("a result that does not read:\n%s", out)
	}
	under := station.WorkspaceStatus{UnderWay: true, Began: now.Add(-2 * time.Minute)}
	if out := say(under); !strings.Contains(out, "Last cycle: none yet.") || !strings.Contains(out, "has not returned: it runs now") {
		t.Errorf("a cycle under way:\n%s", out)
	}
	under.Began = now.Add(-reconcile.StopWait - time.Minute)
	if out := say(under); !strings.Contains(out, "did not end: it was stopped hard") {
		t.Errorf("a mark too old for a cycle under way:\n%s", out)
	}
	under.Began = time.Time{}
	if out := say(under); !strings.Contains(out, "when it began not kept") {
		t.Errorf("a mark that does not read:\n%s", out)
	}
	// The mark of the cycle the result is of, read between the two.
	done := reconcile.CycleResult{Began: now.Add(-time.Minute).Add(300 * time.Millisecond), Ended: now, Outcome: "done"}
	same := station.WorkspaceStatus{HasLast: true, Last: done, UnderWay: true, Began: done.Began.Truncate(time.Second)}
	if out := say(same); strings.Contains(out, "A cycle") {
		t.Errorf("the mark of the cycle the result is of, said as under way:\n%s", out)
	}
}

// Found by the independent review of step 13e, each failing against the
// change as it was reviewed.

// A machine that has asked to join memory's group, and not joined yet, is
// not told it has none.
func TestAMachineAskingToJoinMemoryIsToldSo(t *testing.T) {
	laptop, pc := newMachine(t), newMachine(t)
	memoryRemote := t.TempDir()
	if _, errs, code := laptop.cli(t, "init", "--remote", memoryRemote); code != 0 {
		t.Fatal(errs)
	}
	if _, errs, code := pc.cli(t, "request", "--remote", memoryRemote); code != 0 {
		t.Fatal(errs)
	}
	if _, errs, code := pc.cli(t, "workspace", "init", "--remote", t.TempDir(), "--root", pc.root(t)); code != 0 {
		t.Fatal(errs)
	}
	out, _, _ := pc.cli(t, "workspace", "status")
	if strings.Contains(out, "Memory's group: none here") || !strings.Contains(out, "Memory's group: this machine has asked to join it") {
		t.Errorf("workspace status of a machine that asked to join memory's group:\n%s", out)
	}
}

// A cycle that fails before it begins, as one whose root is now in a
// repository, is the last cycle a status says, not an older one that ended
// well.
func TestAFailureBeforeTheLockIsTheLastCycle(t *testing.T) {
	m := newMachine(t)
	root := m.root(t)
	if _, errs, code := m.cli(t, "workspace", "init", "--remote", t.TempDir(), "--root", root); code != 0 {
		t.Fatal(errs)
	}
	if _, errs, code := m.cli(t, "workspace", "sync", "--approve", approvalCode(t, m)); code != 0 {
		t.Fatal(errs)
	}
	if err := os.Mkdir(filepath.Join(filepath.Dir(root), ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, errs, code := m.cli(t, "workspace", "sync", "--unattended")
	if code == 0 {
		t.Fatal("the cycle with its root in a repository ran")
	}
	out, _, _ := m.cli(t, "workspace", "status")
	if strings.Contains(out, "; done.") || !strings.Contains(out, "; failed: ") {
		t.Errorf("the scheduled cycle failed (%s), and workspace status says:\n%s", strings.TrimSpace(errs), out)
	}
}

// A group's members are those that have neither left nor been taken away.
func TestMembersCountsThoseThatStay(t *testing.T) {
	t.Parallel()
	if n := members([]reconcile.MemberStatus{{Left: true}, {TakenAway: true}, {}}); n != 1 {
		t.Errorf("members: %d", n)
	}
}
