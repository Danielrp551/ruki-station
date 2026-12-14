package atomicfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"testing"
)

func TestReason(t *testing.T) {
	t.Parallel()
	why := errors.New("the disk is full")
	for _, err := range []error{why, &fs.PathError{Op: "open", Path: ".tmp-12", Err: why}, fmt.Errorf("x: %w", &os.LinkError{Op: "rename", Old: ".tmp-13", New: "y", Err: why})} {
		if got := Reason(err); !errors.Is(got, why) || got.Error() != why.Error() {
			t.Errorf("%v: %v", err, got)
		}
	}
}
