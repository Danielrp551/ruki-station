package proc

import (
	"errors"
	"os"
	"testing"
)

func TestTheImageOfThisProcess(t *testing.T) {
	got, err := Image(os.Getpid())
	if errors.Is(err, ErrUnsupported) {
		t.Skip(err)
	}
	want, werr := os.Executable()
	if err != nil || werr != nil {
		t.Fatal(err, werr)
	}
	a, err1 := os.Stat(got)
	b, err2 := os.Stat(want)
	if err1 != nil || err2 != nil || !os.SameFile(a, b) {
		t.Errorf("%s, want %s", got, want)
	}
	if _, err := Image(-1); err == nil {
		t.Error("no process has an image")
	}
}
