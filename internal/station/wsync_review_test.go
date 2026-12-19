package station

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/lockfile"
)

// Tests of the independent review of step 12c, taken in: each showed a
// defect, fixed since, and its comment says it as it was.

// Review of 12c: a person's command A waits for the lock; another person's
// command B, of another process, writes its own request over A's and takes
// the lock for its own cycle, which by design does not obey B's own request.
// A only writes its request again when the file is gone, so while it waits
// no request of A's stands: B's cycle runs to its deadline (8 minutes and
// its puts), and A, which came first, may run out of its 11 minutes.
func TestAWaitingCommandAsksAgainOverAnotherProcesssRequest(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	soloWorkspace(t, s, map[string]string{"a.md": "a\n"})
	approved(t, s)
	ws := s.Workspace()
	// B's cycle holding the lock, B's request in the file.
	held, err := lockfile.Acquire(filepath.Join(ws.stateDir(), "lock"))
	if err != nil {
		t.Fatal(err)
	}
	stop := ws.stopPath()
	foreign := os.Getpid() + 100000
	waiting := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := s.WorkspaceSync(ctx, WorkspaceOptions{Waiting: func() { close(waiting) }})
		done <- err
	}()
	select {
	case <-waiting:
	case <-time.After(time.Minute):
		t.Fatal("the person's command did not wait")
	}
	data, _ := json.Marshal(map[string]int64{"pid": int64(foreign), "at": time.Now().Unix()})
	if err := os.WriteFile(stop, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// It polls five times a second, and later than that on a loaded machine: one
	// that never asks again is the fault, and not one that is slow to.
	var r struct {
		PID int `json:"pid"`
	}
	for until := time.Now().Add(30 * time.Second); r.PID != os.Getpid() && time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
		if got, err := os.ReadFile(stop); err == nil {
			_ = json.Unmarshal(got, &r) // one half written is read again
		}
	}
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if r.PID != os.Getpid() {
		t.Errorf("while A waited the request was B's (pid %d), never A's again: a cycle of B's runs on to its deadline", r.PID)
	}
}
