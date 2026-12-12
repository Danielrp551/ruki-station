//go:build windows

package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A program renaming or deleting a file holds it open with delete access for
// a moment, as Replace does with the file it puts in place. Reading the file
// then does not wait for that program, as a reader that does not share
// delete would have to.
func TestAFileHeldForDeleteIsReadAtOnce(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(path, []byte("held"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.DELETE|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	for name, read := range map[string]func(string) ([]byte, error){
		"ReadFile":      ReadFile,
		"ReadFileLimit": func(p string) ([]byte, error) { return ReadFileLimit(p, 1<<10) },
	} {
		began := time.Now()
		if got, err := read(path); err != nil || string(got) != "held" {
			t.Errorf("%s of a file held for delete = %q, %v", name, got, err)
		}
		if took := time.Since(began); retried(took) {
			t.Errorf("%s of a file held for delete took %v", name, took)
		}
	}
}

// The rename asks for POSIX semantics. Refused because a reader that does
// not share delete holds the file, it gives back the error retry waits out,
// to try the POSIX rename again; refused any other way, it falls back to the
// classic rename, as os.Root does, and gives back what that answers.
func TestTheClassicRenameIsNotTriedForAFileHeldOpen(t *testing.T) {
	t.Parallel()
	const dir = windows.Handle(7)
	type call struct {
		class uint32
		flags uint32
	}
	for _, c := range []struct {
		posix, classic windows.NTStatus // 0 for success
		fallback       bool
	}{
		{0, 0, false},
		{windows.STATUS_SHARING_VIOLATION, 0, false},
		{windows.STATUS_INVALID_PARAMETER, 0, true},
		{windows.STATUS_NOT_SUPPORTED, 0, true},
		{windows.STATUS_INVALID_DEVICE_REQUEST, 0, true},
		{windows.STATUS_ILLEGAL_FUNCTION, 0, true},
		{windows.STATUS_ACCESS_DENIED, 0, true},
		{windows.STATUS_DELETE_PENDING, 0, true},
		{windows.STATUS_ACCESS_DENIED, windows.STATUS_ACCESS_DENIED, true},
		{windows.STATUS_INVALID_PARAMETER, windows.STATUS_SHARING_VIOLATION, true},
	} {
		var calls []call
		set := func(h windows.Handle, info *renameInfo, class uint32) error {
			if info.RootDirectory != dir {
				t.Errorf("renamed relative to %v, want the folder %v", info.RootDirectory, dir)
			}
			if got := windows.UTF16ToString(info.FileName[:info.FileNameLength/2]); got != "notes.md" {
				t.Errorf("renamed to %q", got)
			}
			calls = append(calls, call{class, info.Flags})
			answer := c.classic
			if class == fileRenameInformationEx {
				answer = c.posix
			}
			if answer == 0 {
				return nil
			}
			return answer
		}
		err := renameHandle(0, dir, "notes.md", set)
		want := []call{{fileRenameInformationEx, windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS}}
		answer := c.posix
		if c.fallback {
			want = append(want, call{fileRenameInformation, 1})
			answer = c.classic
		}
		if !slices.Equal(calls, want) {
			t.Errorf("POSIX rename answering %v: calls %v, want %v", c.posix, calls, want)
		}
		switch {
		case answer == 0:
			if err != nil {
				t.Errorf("POSIX rename answering %v, classic %v: %v", c.posix, c.classic, err)
			}
		case !errors.Is(err, answer.Errno()):
			t.Errorf("POSIX rename answering %v, classic %v: %v, want the Windows error %v stands for", c.posix, c.classic, err, answer)
		}
	}
	// A sharing violation is given back as the error retry waits out.
	if err := renameHandle(0, dir, "notes.md", func(windows.Handle, *renameInfo, uint32) error {
		return windows.STATUS_SHARING_VIOLATION
	}); !passing(err) {
		t.Errorf("a sharing violation came back as %v, which is not tried again", err)
	}
}

// Replace goes through that rename: refused for now, as when a reader that
// does not share delete holds the file, it tries the POSIX rename again,
// never the classic one. Not parallel: it stands in for the system's rename.
func TestReplaceTriesPOSIXAgainNeverTheClassicRename(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.md")
	if err := Replace(path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	var classes []uint32
	refused := false
	setRename = func(h windows.Handle, info *renameInfo, class uint32) error {
		classes = append(classes, class)
		if !refused {
			refused = true
			return windows.STATUS_SHARING_VIOLATION
		}
		return ntRename(h, info, class)
	}
	t.Cleanup(func() { setRename = ntRename })
	if err := Replace(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if want := []uint32{fileRenameInformationEx, fileRenameInformationEx}; !slices.Equal(classes, want) {
		t.Errorf("renamed with information classes %v, want %v: POSIX, refused, then POSIX again", classes, want)
	}
	if got, err := ReadFile(path); err != nil || string(got) != "new" {
		t.Errorf("the file holds %q (%v)", got, err)
	}
}

// While the rename holds the file, under its name before and after, another
// program may still open it to read, write, rename or delete it, as Claude
// Code may be doing with the same file.
func TestAFileBeingRenamedStaysOpenToOthers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".tmp-x"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := openFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	opens := 0
	tryOpen := func(name string) {
		p, err := windows.UTF16PtrFromString(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		for what, access := range map[string]uint32{"read": windows.GENERIC_READ, "write": windows.GENERIC_WRITE, "delete": windows.DELETE} {
			other, err := windows.CreateFile(p, access,
				windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
				windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
			if err != nil {
				t.Errorf("another program could not open %s, held by the rename, to %s it: %v", name, what, err)
				continue
			}
			opens++
			_ = windows.CloseHandle(other)
		}
	}
	err = renameIn(f.handle, ".tmp-x", "notes.md", func(h windows.Handle, info *renameInfo, class uint32) error {
		tryOpen(".tmp-x")
		err := ntRename(h, info, class)
		if err == nil {
			tryOpen("notes.md")
		}
		return err
	})
	if err != nil || opens != 6 {
		t.Fatalf("rename = %v; the other program opened the file %d times of 6", err, opens)
	}
	if got, err := ReadFile(filepath.Join(dir, "notes.md")); err != nil || string(got) != "new" {
		t.Errorf("the file holds %q (%v)", got, err)
	}
}

// A name longer than the information holds is refused, not cut short.
func TestARenameToANameTooLongIsRefused(t *testing.T) {
	t.Parallel()
	called := false
	err := renameHandle(0, 7, strings.Repeat("n", windows.MAX_PATH), func(windows.Handle, *renameInfo, uint32) error {
		called = true
		return nil
	})
	if !errors.Is(err, syscall.EINVAL) || called {
		t.Errorf("rename to %d characters = %v (system asked: %v)", windows.MAX_PATH, err, called)
	}
}

// While something holds the file open the rename is tried again, and asked
// about again each time: what changed meanwhile is not written over.
func TestCommitIfAsksBeforeEachTry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Prepare(path, []byte("new"))
	if err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(path) // it does not share delete
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	moved, tries := errors.New("it moved"), 0
	err = p.CommitIf(func() error {
		if tries++; tries == 3 {
			_ = held.Close()
			return moved
		}
		return nil
	})
	if !errors.Is(err, moved) || tries != 3 {
		t.Errorf("asked %d times: %v", tries, err)
	}
	if data, _ := os.ReadFile(path); string(data) != "old" {
		t.Errorf("the file holds %q", data)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), TempPrefix+"*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}
