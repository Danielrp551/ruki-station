package launch

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// selfPatience bounds how long a launcher waits for its own file when it is
// not there: config launchers --apply moves a launcher aside and renames the
// new one into its place back to back, each rename tried again for up to
// two seconds while Windows refuses it for a moment (atomicfile), and a
// launcher started just before reads its own file in between (found in
// step 14d's third commit: it refused). A test sets its own.
var selfPatience = 3 * time.Second

// statSelf is os.Stat of the launcher's own file, waiting selfPatience for
// it when it is not there.
func statSelf(self string) (os.FileInfo, error) {
	deadline := time.Now().Add(selfPatience)
	for {
		st, err := os.Stat(self)
		if err == nil || !errors.Is(err, fs.ErrNotExist) || time.Now().After(deadline) {
			return st, err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// FileFor is the .launch beside the launcher at exe: the path as it was
// started, never resolved through a link (a junction does not resolve, and a
// file link would read another launcher's file), made long when Windows gave
// it short, ".exe" cut whatever its case (design 34, finding 4).
func FileFor(exe string) string {
	p := longPath(exe)
	if strings.EqualFold(filepath.Ext(p), ".exe") {
		p = p[:len(p)-len(".exe")]
	}
	return p + Ext
}

// Check refuses what a launcher must not start: a program not named by an
// absolute path, not a Windows program (a script runs through cmd, which
// reads the arguments a second time), missing, or a launcher itself (one
// with a .launch beside it, anything in the folder of the launcher at self,
// that launcher or a copy of it, a hard link included), so that launchers
// can never start each other; and a profile folder that is not an absolute
// path to a folder (design 34, finding 6).
func Check(f File, self string) error {
	if err := checkProgram(f.Program, self); err != nil {
		return fmt.Errorf("the program %s %w", f.Program, err)
	}
	if f.ConfigDir == "" {
		return nil
	}
	if !filepath.IsAbs(f.ConfigDir) {
		return fmt.Errorf("the profile folder %s is not an absolute path", f.ConfigDir)
	}
	if st, err := os.Stat(f.ConfigDir); err != nil || !st.IsDir() {
		return fmt.Errorf("the profile folder %s is not a folder that exists", f.ConfigDir)
	}
	return nil
}

func checkProgram(program, self string) error {
	if !filepath.IsAbs(program) {
		return errors.New("is not named by an absolute path")
	}
	if !strings.EqualFold(filepath.Ext(program), ".exe") {
		return errors.New("is not an .exe")
	}
	st, err := os.Stat(program)
	if err != nil {
		return errors.New("does not exist")
	}
	if !st.Mode().IsRegular() {
		return errors.New("is not a file")
	}
	if !startsWithMZ(program) {
		return errors.New("is not a Windows program")
	}
	if _, err := os.Lstat(FileFor(program)); err == nil {
		return errors.New("is a launcher: a launcher's file is beside it")
	}
	me, err := statSelf(self)
	if err != nil {
		return fmt.Errorf("cannot be told apart from this launcher, whose own file cannot be read: %w", err)
	}
	if sameFolder(filepath.Dir(program), filepath.Dir(self)) {
		return errors.New("is in this launcher's own folder, where only launchers are")
	}
	if st.Size() == me.Size() && sameBytes(program, self) {
		return errors.New("is this launcher, or a copy of it")
	}
	return nil
}

func startsWithMZ(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, 2)
	_, err = io.ReadFull(f, head)
	return err == nil && string(head) == "MZ"
}

// sameFolder compares two folders by identity, so a junction, a short name
// or another case of the same folder counts as the same.
func sameFolder(a, b string) bool {
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	return err == nil && os.SameFile(sa, sb)
}

// sameBytes compares two files of the same size; a launcher is a few
// megabytes, so this runs only when the sizes already agree.
func sameBytes(a, b string) bool {
	da, err := os.ReadFile(a)
	if err != nil {
		return false
	}
	db, err := os.ReadFile(b)
	return err == nil && bytes.Equal(da, db)
}

// InHome says whether the folder dir is the home folder, compared by
// identity: Claude Code takes the folder it starts in as a project.
func InHome(dir, home string) bool {
	return dir != "" && home != "" && sameFolder(dir, home)
}
