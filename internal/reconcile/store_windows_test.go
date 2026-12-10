//go:build windows

package reconcile

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/ledger"
)

// Found by the independent review: a program holding the store a moment
// without sharing write, as an antivirus holds a file just written (what
// atomicfile's retry is for), made opening it to write fail at once; the
// store's first opening after Init or Join is such a file, and the same
// opening after it is written anew broke the session.
func TestAStoreOpensWhileAProgramHoldsItAMoment(t *testing.T) {
	t.Parallel()
	dir, s, _ := newTestStore(t)
	s.close()
	name, err := syscall.UTF16PtrFromString(filepath.Join(dir, storeFile))
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_DELETE, nil,
		syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = syscall.CloseHandle(h)
		close(released)
	}()
	again, _, err := openStore(dir, storeMachine, ledger.Workspace)
	<-released
	if err != nil {
		t.Fatalf("the store did not open while another program held it for 300 ms: %v", err)
	}
	again.close()
}
