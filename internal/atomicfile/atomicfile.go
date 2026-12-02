// Package atomicfile writes new files that appear whole or not at all and
// never take the place of a file already there, and reads files that
// Windows may hold for a moment after they are written.
package atomicfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"time"
)

// TempPrefix starts the name of the temporary file CreateNew writes beside
// the one it makes. A writer killed midway leaves one behind; it is never
// taken for the file, and callers that list a folder skip names starting
// with a dot.
const TempPrefix = ".tmp-"

// patience bounds how long an operation refused for a reason that passes
// (see passing) is tried again. It is the bound Go's own tool uses for the
// same errors.
const patience = 2 * time.Second

// CreateNew makes a file at path holding data, in a folder that must exist,
// readable and writable by the owner only. It writes a temporary file beside
// path, flushes it to disk, and then gives it the name with one operation the
// system performs whole and that refuses a name already taken. Readers see
// the file complete or not at all, and of two writers racing for one path
// exactly one wins; the others get an error matching fs.ErrExist and the file
// stays as the winner wrote it.
func CreateNew(path string, data []byte) error {
	return createNew(path, data, publish)
}

func createNew(path string, data []byte, publish func(temp, path string) error) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, TempPrefix+"*")
	if err != nil {
		return err
	}
	// Once published the temporary name is gone, or, after a hard link, is a
	// second name for the file; either way it goes.
	defer os.Remove(temp.Name())
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := retry(func() error { return publish(temp.Name(), path) }); err != nil {
		return err
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("%s is written but its folder could not be flushed: %w", path, err)
	}
	return nil
}

// Replace writes data to path, in a folder that must exist, replacing the
// file there if there is one: readers see the old file or the new, never a
// mix. The new file keeps the old one's permissions, or is readable and
// writable by the owner only if there was none.
//
// On Windows the rename asks for POSIX semantics: the file is replaced even
// while another program has it open, if that program shares delete, as
// Claude Code does with its memory files while it reads them, and as
// ReadFile here does. The classic rename os.Rename does waits for every such
// reader to close it. Measured on Windows 11 against a reader in a loop:
// os.Rename replaced 17 times of 20, failing after its two seconds of
// retries, Node's reader being Claude Code's; the POSIX rename replaced 60
// times of 60, ten times faster, and the reader saw no error. A reader that
// does not share delete holds the POSIX rename off too, and it is tried
// again for as long, never the classic rename. Where the file system has no
// POSIX semantics (FAT, the WSL file system, a share served by Windows) the
// classic rename is used; see replace.
func Replace(path string, data []byte) error {
	p, err := Prepare(path, data)
	if err != nil {
		return err
	}
	return p.Commit()
}

// Pending is a replacement written and flushed beside its file, not yet in
// its place. Splitting Replace in two lets a caller check, between the two,
// that the file still holds what it expects, with nothing slow left between
// that check and the rename.
type Pending struct {
	path string
	temp string
}

// Prepare writes data beside path, flushed to disk, ready for Commit to put
// in path's place; Abort throws it away. The permissions are path's, or the
// owner's only if there is no file there.
func Prepare(path string, data []byte) (*Pending, error) {
	perm := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	temp, err := os.CreateTemp(filepath.Dir(path), TempPrefix+"*")
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			os.Remove(temp.Name())
		}
	}()
	if err := temp.Chmod(perm); err != nil {
		_ = temp.Close()
		return nil, err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return nil, err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return nil, err
	}
	if err := temp.Close(); err != nil {
		return nil, err
	}
	keep = true
	return &Pending{path: path, temp: temp.Name()}, nil
}

// Commit puts the prepared file in its place.
func (p *Pending) Commit() error {
	defer os.Remove(p.temp)
	dir := filepath.Dir(p.path)
	f, err := openFolder(dir)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := retry(func() error { return f.replace(filepath.Base(p.temp), filepath.Base(p.path)) }); err != nil {
		return err
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("%s is written but its folder could not be flushed: %w", p.path, err)
	}
	return nil
}

// Abort throws the prepared file away.
func (p *Pending) Abort() { os.Remove(p.temp) }

// ReadFile reads the whole of path, as os.ReadFile does, trying again for a
// moment when the system refuses for a reason that passes. On Windows it
// opens the file sharing delete, as Claude Code does, so that reading a file
// never keeps Replace from replacing it (see open).
func ReadFile(path string) ([]byte, error) {
	return ReadFileLimit(path, math.MaxInt64)
}

// OpenNow opens path to read it as it goes, as os.Open does, but sharing
// delete on Windows as ReadFile does (see open), so that reading it never
// keeps it from being replaced. It tries once: a scan, which tries again at
// its next cycle, does not wait two seconds for each file another program
// holds, or that it may never read (found by the independent review: 32
// such files cost 8 s every scan).
func OpenNow(path string) (*os.File, error) {
	return open(path)
}

// ReadHead reads at most n bytes from the start of path and returns them
// with the file's size, opening it and trying again as ReadFile does: a
// server answering a read of the start of an object needs no more of it,
// however large the file is. A file that ends before its size said is an
// error, not a shorter file.
func ReadHead(path string, n int64) ([]byte, int64, error) {
	if n < 0 {
		return nil, 0, fmt.Errorf("atomicfile: reading %d bytes of %s", n, path)
	}
	var data []byte
	var size int64
	err := retry(func() error {
		f, err := open(path)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		// A folder is refused; a file Windows reports as irregular, as a
		// cloud-sync client's on-demand file is, is read as any file, as
		// ReadFile reads it (found by the independent review).
		if info.IsDir() {
			return fmt.Errorf("atomicfile: %s is a folder, not a file", path)
		}
		size = info.Size()
		data = make([]byte, min(n, size))
		if _, err := io.ReadFull(f, data); err != nil {
			return fmt.Errorf("atomicfile: %s holds fewer bytes than its size says: %w", path, err)
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return data, size, nil
}

// ErrTooLarge reports a file holding more bytes than the reader allows.
var ErrTooLarge = errors.New("atomicfile: the file holds more than allowed")

// ReadFileLimit is ReadFile for a file of at most limit bytes. A larger one
// is an error matching ErrTooLarge: a reader of files others write is not
// made to fill its memory. A file that says it is larger is not read at all;
// one within the limit is read into room for what it says it holds, as
// os.ReadFile does; and one that holds more than it said, as a file growing
// or a pipe, is read only until it is past the limit, into room that doubles
// as it grows.
func ReadFileLimit(path string, limit int64) ([]byte, error) {
	var data []byte
	err := retry(func() error {
		f, err := open(path)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		size := int64(0)
		if info, err := f.Stat(); err == nil {
			size = info.Size()
		}
		if size > limit {
			data = nil
			return nil
		}
		// Room for what the file says it holds and one byte more, to see the
		// end without growing. Found by the second independent review:
		// bytes.Buffer wants 512 free bytes before each read, so it doubled
		// the room before the read that sees the end, and a file cost three
		// times its size.
		data = make([]byte, 0, size+1)
		for {
			if len(data) == cap(data) {
				data = append(data, 0)[:len(data)]
			}
			n, err := f.Read(data[len(data):cap(data)])
			data = data[:len(data)+n]
			if int64(len(data)) > limit {
				return nil
			}
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
		}
	})
	if err != nil {
		return nil, err
	}
	if data == nil || int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: %s holds more than %d bytes", ErrTooLarge, path, limit)
	}
	return data, nil
}

// retry runs op until it succeeds, fails for a reason that does not pass,
// or patience runs out, waiting twice as long each time and never past the
// deadline. Found by the independent review: stopping when the next wait
// would cross the deadline gave up after about one second, not two.
func retry(op func() error) error {
	deadline := time.Now().Add(patience)
	for wait := time.Millisecond; ; wait *= 2 {
		err := op()
		left := time.Until(deadline)
		if err == nil || !passing(err) || left <= 0 {
			return err
		}
		time.Sleep(min(wait, left))
	}
}

// publishByLink gives temp the name by making it a hard link, which every
// system refuses when the name exists. It is the way for file systems that
// cannot rename without replacing. Where hard links are not supported
// either, nothing keeps a name from being taken twice, and it says so.
func publishByLink(temp, path string) error {
	err := os.Link(temp, path)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	return fmt.Errorf("this file system can neither rename without replacing nor make hard links, so it cannot keep a name from being taken twice: %w", err)
}
