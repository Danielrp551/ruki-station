package station

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Windows refuses to move a folder holding an open file, as the state is
// while a cycle runs: moving it aside waits that out.
func TestMovingTheStateAsideWaitsOutACycle(t *testing.T) {
	_, pc, _ := joined(t)
	tries, wait := renameTries, renameWait
	renameTries, renameWait = 50, 20*time.Millisecond
	t.Cleanup(func() { renameTries, renameWait = tries, wait })
	held, err := os.Open(filepath.Join(pc.stateDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = held.Close()
	}()
	mark, err := pc.newLeaving(nil)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := pc.moveAside(mark)
	if err != nil || !exists(filepath.Join(kept, "state", "state.json")) {
		t.Fatalf("moveAside = %s, %v", kept, err)
	}
}
