package remote

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A folder's tag follows the file's time as well as its size: an object
// rewritten behind the remote's back with as many bytes gets another tag,
// as long as its time moved, which every write moves.
func TestAFolderTagFollowsTheTime(t *testing.T) {
	t.Parallel()
	f, err := OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Put(t.Context(), "logs/m1/1", []byte("a record")); err != nil {
		t.Fatal(err)
	}
	before, err := f.Stat(t.Context(), "logs/m1/1")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.root, "logs", "m1", "1")
	if err := os.WriteFile(path, []byte("A RECORD"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	after, err := f.Stat(t.Context(), "logs/m1/1")
	if err != nil || after.Size != before.Size || after.Tag == before.Tag {
		t.Errorf("Stat after a rewrite of as many bytes = %+v, %v; before it %+v", after, err, before)
	}
}

// A body longer than the length said is not cut to it and stored: the
// length is checked against what came, one byte past it read to see.
func TestAFolderRefusesABodyLongerThanSaid(t *testing.T) {
	t.Parallel()
	f, err := OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("eleven byte")
	err = f.putFrom(t.Context(), "blobs/m1/x", bytes.NewReader(body), 10, func([32]byte) error { return nil })
	if !errors.Is(err, errBodyCut) {
		t.Errorf("a body of 11 bytes said to be 10 = %v, want errBodyCut", err)
	}
	if _, err := f.Stat(t.Context(), "blobs/m1/x"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("it was stored: %v", err)
	}
}
