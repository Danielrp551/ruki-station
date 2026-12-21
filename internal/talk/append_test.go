package talk

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The handle that adds to a conversation's file writes at its end only: after
// a read at 0, and after another program added, the write lands at the end;
// a write at a place never writes over the start (research 74, 9).
func TestTheHandleAddsAtTheEndOnly(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.jsonl")
	write(t, p, []byte("one\ntwo\n"))
	f, id, err := openAppend(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, sid, _ := openShared(p); sid != id {
		t.Fatalf("identity %s, read sharing %s", id, sid)
	}
	b := make([]byte, 4)
	if _, err := io.ReadFull(f, b); err != nil || string(b) != "one\n" {
		t.Fatalf("read at 0: %q %v", b, err)
	}
	if _, err := f.ReadAt(b, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Append([]byte("three\n")); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p); string(got) != "one\ntwo\nthree\n" {
		t.Fatalf("after a read at 0: %q", got)
	}
	appendTo(t, p, []byte("four\n"))
	if err := f.Append([]byte("five\n")); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p); string(got) != "one\ntwo\nthree\nfour\nfive\n" {
		t.Fatalf("after another added: %q", got)
	}
	// A write at a place: refused, or put at the end; never over the start.
	if _, err := f.WriteAt([]byte("XX"), 0); err == nil {
		t.Log("a write at 0 was taken: put at the end")
	} else {
		t.Logf("a write at 0 was refused: %v", err)
	}
	if got := read(t, p); string(got[:8]) != "one\ntwo\n" {
		t.Fatalf("a write at 0 wrote over the start: %q", got)
	}
	if err := f.Sync(); err != nil {
		t.Fatalf("flushed: %v", err)
	}
	when := time.Date(2026, 11, 3, 10, 30, 0, 0, time.UTC)
	if err := f.SetTime(when); err != nil {
		t.Fatal(err)
	}
	if info, err := f.Stat(); err != nil || !info.ModTime().Equal(when) {
		t.Fatalf("its time through the handle: %v %v", info.ModTime(), err)
	}
	// Shared all: another renames it, and deletes it, while it is held.
	if err := os.Rename(p, p+".moved"); err != nil {
		t.Fatalf("a rename was refused while it was held: %v", err)
	}
	if err := os.Remove(p + ".moved"); err != nil {
		t.Fatalf("a deletion was refused while it was held: %v", err)
	}
}

// What cuts this program's own bytes back opens the file sharing all, and
// gives its identity.
func TestTheHandleThatCutsBackSharesAll(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.jsonl")
	write(t, p, []byte("one\ntwo\n"))
	f, _, err := openCut(p)
	if err != nil {
		t.Fatal(err)
	}
	appendTo(t, p, []byte("three\n"))
	if err := f.Truncate(4); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if got := read(t, p); string(got) != "one\n" {
		t.Fatalf("%q", got)
	}
}
