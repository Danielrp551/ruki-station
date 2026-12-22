package talk

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A read that fails never drops the note (review of 15b2a, 2; the probe 4): a
// turn stopped after what was renamed aside was taken away, and before what
// the cutter remembers was kept; at the next turn the file under its name
// cannot be read for a moment. The note waits; the cutter, which leaves a
// noted file alone, sends nothing anew; once it reads, the turn ends it.
func TestAReadErrorNeverDropsTheNote(t *testing.T) {
	a, b, rel, _, _ := oldWindow(t, leaving())
	cutAt(t, a.placer(), "aside-removed")
	f, err := os.OpenFile(a.path(rel), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ol windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol); err != nil {
		t.Fatal(err)
	}
	fr, err := a.placer().Forward()
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
	_ = f.Close()
	if err != nil || len(fr.Waiting) != 1 || len(fr.Dropped) != 0 {
		t.Fatalf("%+v %v", fr, err)
	}
	if _, err := os.Stat(filepath.Join(a.home, "writing.json")); err != nil {
		t.Fatal("the note was dropped")
	}
	if cr := a.cut(t); cr.Pieces != 0 || len(cr.Anew) != 0 {
		t.Fatalf("sent anew: %+v", cr)
	}
	if fr := a.forward(t); len(fr.Finished) != 1 {
		t.Fatalf("%+v", fr)
	}
	if cr := a.cut(t); cr.Pieces != 0 || len(cr.Anew) != 0 {
		t.Fatalf("sent anew: %+v", cr)
	}
	if r := a.runPlace(t); r.Alike != 1 || len(r.Forks) != 1 || !r.Forks[0].Settled {
		t.Fatalf("%+v", r)
	}
	_ = b
}

// An append of Claude Code's under way as the two are put together (opened by
// the name before, written after): nothing is replaced, the file it holds is
// not taken away while it is held, and what it wrote is added at the next turn
// (found by the second review of 15b2a, the probe N1).
func TestAnAppendUnderWayAsItIsPutTogetherIsKept(t *testing.T) {
	a, _, rel, base, _ := oldWindow(t, leaving())
	late := labLine("cost-state", map[string]any{"late": true})
	s := a.placer()
	s.testHook = func(step, path string) {
		if step == "aside-renamed" {
			write(t, path, late)
		}
	}
	if _, err := s.Run(); err != nil {
		t.Fatal(err)
	}
	age(t, a.path(rel))
	p, err := windows.UTF16PtrFromString(a.path(rel))
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.FILE_APPEND_DATA, shareAll, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if fr := a.forward(t); len(fr.Waiting) != 1 || !strings.Contains(fr.Waiting[0], "waits for the writer") {
		_ = windows.CloseHandle(h)
		t.Fatalf("%+v", fr)
	}
	words := stamped("user", "inflight", "x", at(70))
	var n uint32
	werr := windows.WriteFile(h, words, &n, nil)
	_ = windows.CloseHandle(h)
	if werr != nil {
		t.Fatal(werr)
	}
	if fr := a.forward(t); len(fr.Dropped) != 1 || !strings.Contains(fr.Dropped[0], "put together") {
		t.Fatalf("%+v", fr)
	}
	if got := read(t, a.path(rel)); !bytes.Equal(got, slices.Concat(base, leaving(), late, words)) || len(leftBeside(t, a, rel)) != 0 {
		t.Fatalf("%q", got)
	}
}

// What was renamed aside cannot be read as the end is placed (held by one that
// shares nothing but its deletion): it is put back under its name, never left
// aside while it waits (found by the second review of 15b2a, 3).
func TestRenamedAsideThatDoesNotReadIsPutBack(t *testing.T) {
	a, _, rel, base, _ := oldWindow(t, leaving())
	var h windows.Handle
	s := a.placer()
	s.testHook = func(step, path string) {
		if step != "aside-made" {
			return
		}
		p, err := windows.UTF16PtrFromString(path + asideSuffix)
		if err != nil {
			t.Fatal(err)
		}
		if h, err = windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0); err != nil {
			t.Fatal(err)
		}
	}
	r, err := s.Run()
	_ = windows.CloseHandle(h)
	if err != nil || r.SetAside != 0 || !slices.ContainsFunc(r.Problems, func(p string) bool { return strings.HasSuffix(p, putBack) }) {
		t.Fatalf("%+v %v", r, err)
	}
	if !bytes.Equal(read(t, a.path(rel)), slices.Concat(base, leaving())) || len(leftBeside(t, a, rel)) != 0 {
		t.Fatal("not put back")
	}
}

// A rename refused a moment (a file held without sharing its deletion, as an
// antivirus holds one) is tried again.
func TestARenameRefusedAMomentIsTriedAgain(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	write(t, from, []byte("x"))
	p, err := windows.UTF16PtrFromString(from)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = windows.CloseHandle(h)
	}()
	if err := renameFree(from, to); err != nil {
		t.Fatal(err)
	}
	if got := read(t, to); string(got) != "x" {
		t.Fatalf("%q", got)
	}
}
