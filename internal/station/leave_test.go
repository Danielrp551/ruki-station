package station

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/lockfile"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/remote/s3fake"
)

const notes = "---\nname: notes\n---\nA note.\n"

// machineID returns the id of a machine set up for synchronization.
func machineID(t *testing.T, s Station) string {
	t.Helper()
	st, err := s.Status()
	if err != nil {
		t.Fatal(err)
	}
	return st.Machine
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// The laptop is lost: the PC leaves the remote taking it away, and starts a
// new one alone, its memory as it was. Its record, its state and the remote's
// record are kept aside, not lost. The laptop, if it still runs, stops.
func TestLeavingTakesAMachineAwayAndStartsAgain(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := joined(t)
	writeMemory(t, laptop, "C--src-acme-billing", "notes.md", notes)
	if _, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Fatal(err)
	}
	lost := machineID(t, laptop)

	taken, kept, err := pc.Leave(ctx, []string{lost}, "laptop lost", false)
	if err != nil || !slices.Equal(taken, []string{lost}) {
		t.Fatalf("Leave = %v, %s, %v", taken, kept, err)
	}
	if filepath.Dir(kept) != pc.leftDir() {
		t.Errorf("kept in %s, not under %s", kept, pc.leftDir())
	}
	for _, name := range []string{"state", "remote.json"} {
		if !exists(filepath.Join(kept, name)) || exists(filepath.Join(pc.syncDir(), name)) {
			t.Errorf("%s was not moved aside", name)
		}
	}
	if !exists(filepath.Join(kept, "state", "objects")) {
		t.Error("the contents this machine kept were not moved with its state")
	}
	if _, err := pc.Status(); !errors.Is(err, ErrNotSetUp) {
		t.Errorf("status after leaving = %v, want ErrNotSetUp", err)
	}
	if got, _ := readMemory(t, pc, "C--src-acme-billing", "notes.md"); got != notes {
		t.Errorf("the PC's memory is now %q", got)
	}

	fresh := t.TempDir()
	if _, err := pc.Init(ctx, Folder(fresh)); err != nil {
		t.Fatalf("init after leaving: %v", err)
	}
	if r, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil || r.Published != 1 {
		t.Fatalf("the PC's first cycle on the new remote published %d: %v", r.Published, err)
	}
	if _, err := laptop.Sync(ctx, DefaultPolicy(), false); !errors.Is(err, reconcile.ErrLeft) {
		t.Errorf("the laptop's cycle = %v, want ErrLeft", err)
	}
}

// A leave stopped between its record and moving the state aside is finished
// by running it again, which writes no second record.
func TestALeaveStoppedMidwayIsFinishedByRunningItAgain(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := joined(t)
	m, err := pc.member()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reconcile.Leave(ctx, m, nil, "moving"); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Sync(ctx, DefaultPolicy(), false); !errors.Is(err, reconcile.ErrLeft) {
		t.Errorf("a cycle between the two = %v, want ErrLeft", err)
	}
	taken, kept, err := pc.Leave(ctx, []string{machineID(t, laptop)}, "", false)
	if err != nil || taken != nil || kept == "" {
		t.Fatalf("leaving again = %v, %s, %v; want the first leave, which took none", taken, kept, err)
	}
	if _, err := laptop.Sync(ctx, DefaultPolicy(), false); !errors.Is(err, reconcile.ErrLeft) {
		t.Errorf("the laptop, the last member, = %v, want ErrLeft", err)
	}
}

// A leave stopped between moving the state aside and moving the record of
// the remote is finished by running it again, whatever it is given, into the
// same folder; until then no command takes the remote for this machine's,
// and no cycle makes its state folder again.
func TestALeaveStoppedBetweenItsMovesIsFinished(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := joined(t)
	lost := machineID(t, laptop)
	m, err := pc.member()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reconcile.Leave(ctx, m, []string{lost}, ""); err != nil {
		t.Fatal(err)
	}
	mark, err := pc.newLeaving([]string{lost})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(mark.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(pc.stateDir(), filepath.Join(mark.Dir, "state")); err != nil {
		t.Fatal(err)
	}

	if _, err := pc.Sync(ctx, DefaultPolicy(), false); !errors.Is(err, ErrLeaving) {
		t.Errorf("a cycle meanwhile = %v, want ErrLeaving", err)
	}
	if exists(pc.stateDir()) {
		t.Error("a cycle made the state folder again")
	}
	if _, err := pc.Status(); !errors.Is(err, ErrLeaving) {
		t.Errorf("status meanwhile = %v", err)
	}
	if _, err := pc.Init(ctx, Folder(t.TempDir())); !errors.Is(err, ErrLeaving) {
		t.Errorf("init meanwhile = %v", err)
	}

	taken, kept, err := pc.Leave(ctx, []string{lost}, "", false)
	if err != nil || kept != mark.Dir || !slices.Equal(taken, []string{lost}) {
		t.Fatalf("leaving again = %v, %s, %v; want %s", taken, kept, err, mark.Dir)
	}
	if !exists(filepath.Join(kept, "remote.json")) || exists(pc.leavingPath()) {
		t.Error("the record of the remote was not moved, or the mark stayed")
	}
	if _, err := pc.Init(ctx, Folder(t.TempDir())); err != nil {
		t.Errorf("init after leaving: %v", err)
	}
}

// A leave waits for a cycle holding the state's lock to end.
func TestALeaveWaitsForACycleToEnd(t *testing.T) {
	_, pc, _ := joined(t)
	tries, wait := lockTries, lockWait
	lockTries, lockWait = 100, 20*time.Millisecond
	t.Cleanup(func() { lockTries, lockWait = tries, wait })
	held, err := lockfile.Acquire(filepath.Join(pc.stateDir(), "lock"))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = held.Release()
	}()
	if _, _, err := pc.Leave(ctx, nil, "", false); err != nil {
		t.Errorf("a leave while a cycle ran: %v", err)
	}
}

// Leaving offline is suggested only when the remote could not be reached or
// read: not for a leave asked for wrongly, nor one this machine cannot make.
func TestOfflineIsSuggestedOnlyWhenTheRemoteFailed(t *testing.T) {
	t.Parallel()
	_, pc, root := joined(t)
	if _, _, err := pc.Leave(ctx, []string{"0123456789abcdef0123456789abcdef"}, "", false); err == nil || strings.Contains(err.Error(), "--offline") {
		t.Errorf("a leave naming a stranger = %v", err)
	}
	if _, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+".gone"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pc.Leave(ctx, nil, "", false); err == nil || !strings.Contains(err.Error(), "leave --offline") {
		t.Errorf("a leave with the remote gone = %v", err)
	}
}

// Leaving offline tells nobody, so it takes nobody away; the machine that
// stays goes on as before.
func TestLeavingOfflineTellsNobody(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := joined(t)
	if _, _, err := pc.Leave(ctx, []string{machineID(t, laptop)}, "", true); err == nil || !strings.Contains(err.Error(), "leave offline takes none") {
		t.Errorf("an offline leave taking a machine away = %v", err)
	}
	if _, kept, err := pc.Leave(ctx, nil, "", true); err != nil || !exists(filepath.Join(kept, "remote.json")) {
		t.Fatalf("offline leave = %s, %v", kept, err)
	}
	if _, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Errorf("the laptop's cycle after an offline leave = %v", err)
	}
	if _, _, err := pc.Leave(ctx, nil, "", true); !errors.Is(err, ErrNotSetUp) {
		t.Errorf("leaving with nothing to leave = %v, want ErrNotSetUp", err)
	}
}

// A machine that only asked to join leaves without telling anybody: it is
// in no log there.
func TestAMachineThatOnlyAskedLeavesQuietly(t *testing.T) {
	t.Parallel()
	laptop, newcomer, remote := machineAt(t), machineAt(t), t.TempDir()
	if _, err := laptop.Init(ctx, Folder(remote)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := newcomer.Request(ctx, Folder(remote)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := newcomer.Leave(ctx, []string{machineID(t, laptop)}, "", false); err == nil {
		t.Error("a machine never in took another away")
	}
	if _, kept, err := newcomer.Leave(ctx, nil, "", false); err != nil || !exists(filepath.Join(kept, "remote.json")) {
		t.Errorf("leave = %s, %v", kept, err)
	}
}

// A bucket's secret is moved aside with its record, and a new bucket, or
// the same under a new prefix, is started with its secret given again.
func TestLeavingABucketMovesItsSecretAside(t *testing.T) {
	t.Parallel()
	_, c := fakeBucket(t)
	pc := machineAt(t)
	if _, err := pc.Init(ctx, Bucket(c, s3fake.Secret)); err != nil {
		t.Fatal(err)
	}
	_, kept, err := pc.Leave(ctx, nil, "", false)
	if err != nil || !exists(filepath.Join(kept, "remote-secret.json")) || exists(pc.secretPath()) {
		t.Fatalf("Leave = %s, %v; the secret was not moved aside", kept, err)
	}
	c.Prefix = "g2/"
	if _, err := pc.Init(ctx, Bucket(c, "")); err == nil {
		t.Error("a bucket was started with no secret")
	}
	if _, err := pc.Init(ctx, Bucket(c, s3fake.Secret)); err != nil {
		t.Errorf("init under a new prefix: %v", err)
	}
}
