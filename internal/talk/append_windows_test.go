package talk

import (
	"testing"

	"golang.org/x/sys/windows"
)

// The handle that adds may never write data where it likes: with that right,
// a write after a read at 0 wrote over the start (research 74, 9).
func TestTheAppendHandleHasNoRightToWriteData(t *testing.T) {
	for _, right := range []uint32{windows.FILE_WRITE_DATA, windows.GENERIC_WRITE, windows.GENERIC_ALL, windows.FILE_WRITE_EA, windows.DELETE} {
		if appendAccess&right != 0 {
			t.Errorf("the handle that adds asks for %#x", right)
		}
	}
	if appendAccess&windows.FILE_APPEND_DATA == 0 || cutAccess&windows.FILE_APPEND_DATA != 0 {
		t.Error("the rights to add are not as meant")
	}
}
