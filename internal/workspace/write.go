package workspace

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// ErrChanged reports a file that is not what this machine expected of it:
// it is left as it is, and the next scan takes it in as a change made here.
var ErrChanged = errors.New("workspace: the file is not what this machine expected")

// ErrRefused reports a path a writer does not write here: through a link or
// a junction, into what this machine leaves out, onto a folder or a file its
// owner protected (read-only, or an access list that denies it), or by a
// name this machine cannot tell from another.
var ErrRefused = errors.New("workspace: not written here")

// ErrBusy reports a file another program has open in a way that keeps it
// from being read, replaced or removed now: the next cycle tries again.
var ErrBusy = errors.New("workspace: the file is in use by another program")

// Absent is what a writer expects of a file that must not be there.
const Absent = ""

// A Put is a file a writer puts in place.
type Put struct {
	// Path is below the root, with "/", as another machine's record names it.
	Path string
	// Data is what the file is to hold.
	Data io.Reader
	// Zone is the Mark of the Web the file came with (File.Zone).
	Zone int
	// Expect is what the file there holds, as this machine last took it:
	// Absent for no file, else its hash (File.Hash).
	Expect string
	// Time is the time of last change the file is given, in nanoseconds
	// since 1970, as the file the content came from had it; 0 leaves the
	// time it is written. A file given its source's time is trusted by the
	// next scan by its size and time, not read again (design finding 3).
	Time int64
	// Check, when set, is given the SHA-256 of the content once it is all
	// written, before it is put in place: an error from it puts nothing in
	// place and is returned. It is how a content is told to be the one its
	// version names before any file holds it.
	Check func(sum [sha256.Size]byte) error
}

// Writer writes and removes files below a workspace root, as other machines'
// records name them. Every folder on the way is reached as the disk names it,
// never through a link or a junction, and must be one this machine keeps; a
// file is replaced or removed only while it holds what this machine expects,
// and keeps what protects it here. The work in a folder goes through one
// handle of it (os.Root), so a folder swapped or moved meanwhile can neither
// lead a write elsewhere nor keep a temp from being cleared. On Windows that
// handle, like the temp while it is written, keeps the folders above it from
// being renamed meanwhile.
//
// A writer keeps the folders' listings it reads: it is for one cycle, and
// for one goroutine. Close releases it.
type Writer struct {
	root  *os.Root
	rules Rules
	// Own tells that the caller answers for the root, as a Scanner's does:
	// what it holds is not judged. Set before the first write.
	Own bool
	// listed holds the entries of each folder below the root ("" is the
	// root) by their fold, as the disk names them.
	listed map[string]map[string][]fs.DirEntry
	// relisted holds the folders listed again this cycle to tell a file
	// gone: once each, so a batch of removals of what is gone does not list
	// a folder of thousands of names for each.
	relisted map[string]bool
	// checking, when set, runs after the content is written and before the
	// last checks; hashed, after the file there is read for the last check;
	// placed, once the file is in place and before it is looked at. They
	// are a test's way to change the disk between the steps. (Windows lets
	// no folder be renamed while a file in it is open, as the content is
	// while it is written.)
	checking, hashed, placed func()
	// flush, when set, flushes a folder in syncFolder's place: a test's way
	// to fail after a file is placed.
	flush func(*os.Root) error
}

// NewWriter returns a writer for root, an absolute path to a folder, leaving
// out what rules leave out on this machine.
func NewWriter(root string, rules Rules) (*Writer, error) {
	if !filepath.IsAbs(root) {
		return nil, fmt.Errorf("workspace: the root must be an absolute path, got %q", root)
	}
	if info, err := os.Lstat(root); err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	} else if !info.IsDir() {
		return nil, fmt.Errorf("workspace: the root %s is not a folder", root)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}
	return &Writer{root: r, rules: rules, listed: map[string]map[string][]fs.DirEntry{}, relisted: map[string]bool{}}, nil
}

// Close releases the writer's root.
func (w *Writer) Close() error { return w.root.Close() }

// Write puts p in place, if the file there holds what p.Expect says, and
// returns the file put there: its path below the root as the disk names it,
// its size and time as the disk says them once it is in place, and the
// hash of what was written when the file in place is still, by its size and
// time, the one written; else no hash, and the next scan reads it. The
// folders on the way are made for a new file. The content is written whole beside the
// file, with its zone, flushed, then put in place in one step: a reader
// finds the old file or the new, never a part. A new file is put in place
// only if none has appeared meanwhile; a file replaced is read for the last
// check while no other program may write it (Windows; elsewhere its size
// and time tell a change), takes the name the disk gives it then, and keeps
// its protection: its mode, its hidden mark, an access list its owner set
// (Windows).
//
// A program that replaces the file by a rename of its own in the
// microseconds between the last check and the replacement loses its write,
// as with Syncthing; on Windows only a rename with POSIX semantics can.
func (w *Writer) Write(p Put) (_ File, err error) {
	switch {
	case p.Data == nil:
		return File{}, fmt.Errorf("workspace: %s: nothing to write", p.Path)
	case p.Zone < zoneNone || p.Zone > zoneRestricted:
		return File{}, fmt.Errorf("workspace: %s: no zone %d", p.Path, p.Zone)
	}
	dir, name, made, err := w.way(p.Path, p.Expect == Absent)
	defer func() {
		if err != nil {
			w.unmake(made)
			w.failed(dir, err)
		}
	}()
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return File{}, fmt.Errorf("%w: %s is gone: %w", ErrChanged, p.Path, err)
	case err != nil:
		return File{}, err
	}
	folder, err := w.open(dir, p.Path)
	if err != nil {
		return File{}, err
	}
	defer func() { _ = folder.Close() }()
	base, err := w.target(dir, name, p.Path)
	if err != nil {
		return File{}, err
	}
	info, err := w.state(folder, base, p.Path, p.Expect)
	if err != nil {
		return File{}, err
	}
	perm := fs.FileMode(0o600)
	if info != nil {
		perm = info.Mode().Perm()
	}
	temp, written, err := w.temp(folder, p, perm, info)
	if err != nil {
		return File{}, err
	}
	defer func() { _ = folder.Remove(temp) }()
	if w.checking != nil {
		w.checking()
	}
	if err := w.still(dir, folder, p.Path); err != nil {
		return File{}, err
	}
	// placed is the name the file was put in place by, "" for none.
	placed := ""
	if p.Expect == Absent {
		if err = w.create(folder, temp, base, p.Path); err == nil {
			placed = base
		}
	} else {
		placed, err = w.replace(folder, temp, base, p)
	}
	if placed == "" {
		return File{}, err
	}
	w.saw(dir, placed)
	if err == nil {
		flush := syncFolder
		if w.flush != nil {
			flush = w.flush
		}
		if serr := flush(folder); serr != nil {
			err = fmt.Errorf("workspace: %s is written but its folder could not be flushed: %w", p.Path, serr)
		}
	}
	// A file placed is returned whole, an error or not: found by the
	// independent review, a file placed with an error (its access list not
	// put back, its folder not flushed) came back with no size, time or
	// hash for the caller to keep.
	return w.settled(folder, join(dir, placed), placed, p.Zone, written), err
}

// settled is the file placed under name, at path below the root, as the
// next scan will see it. Found by the design's review: a cache entry taken
// from a stat after the rename could hold another program's change, made
// in that moment, with the hash of what this writer wrote, and that change
// would never be read. The file in place is the one written only if its
// size and time are those the temp had before it was put there; else it is
// returned with neither, nor a hash, and the next scan reads it (found by
// the independent review: its size and time alone were trusted by the
// scan, as another program's copy that kept its source's time had them).
func (w *Writer) settled(folder *os.Root, path, name string, zone int, written written) File {
	file := File{Path: path, Zone: zone}
	if w.placed != nil {
		w.placed()
	}
	if now, err := folder.Lstat(name); err == nil && now.Mode().IsRegular() &&
		now.Size() == written.info.Size() && now.ModTime().Equal(written.info.ModTime()) {
		file.Size, file.ModTime, file.Hash = now.Size(), now.ModTime().UnixNano(), written.hash
	}
	return file
}

// create gives the written temp the name base, which must still be free: a
// hard link, which no file system lets replace a name, then the temp's name
// dropped (by Write). Where hard links cannot be made (FAT, some shares), it
// is renamed after one more look.
func (w *Writer) create(folder *os.Root, temp, base, p string) error {
	err := folder.Link(temp, base)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrExist):
		return fmt.Errorf("%w: %s appeared while it was written", ErrChanged, p)
	}
	if _, err := w.state(folder, base, p, Absent); err != nil {
		return err
	}
	if err := folder.Rename(temp, base); err != nil {
		return fmt.Errorf("workspace: %s: %w", p, busy(err))
	}
	return nil
}

// replace puts the written temp in the place of base, which must hold what
// p.Expect says, kept so (guard) until it is replaced, and returns the name
// the disk gave the file then: a rename of its case made meanwhile is kept
// (found by the second review: it was undone). A name is returned with an
// error only when the file is written but its access list could not be put
// back.
func (w *Writer) replace(folder *os.Root, temp, base string, p Put) (string, error) {
	old, err := w.guard(folder, base, p.Path, p.Expect)
	if err != nil {
		return "", err
	}
	defer func() { _ = old.Close() }()
	held, err := old.Stat()
	if err != nil {
		return "", fmt.Errorf("workspace: %s: %w", p.Path, err)
	}
	keep, err := protect(folder, temp, old)
	if err != nil {
		return "", fmt.Errorf("workspace: %s: its protection could not be kept: %w", p.Path, err)
	}
	placed := false
	defer func() {
		if !placed {
			_ = keep(false)
		}
	}()
	base = diskName(old, base)
	if err := w.same(folder, base, held, p.Path); err != nil {
		return "", err
	}
	if err := folder.Rename(temp, base); err != nil {
		if why := refusal(old, err); why != nil {
			return "", fmt.Errorf("workspace: %s: %w", p.Path, why)
		}
		// Only this writer's own hold stands in the way: a file system
		// without POSIX renames (a share, ReFS, FAT) replaces no file that is
		// open. Once more with it let go, after one more look (found by the
		// second review: every replacement there failed).
		_ = old.Close()
		if err := w.same(folder, base, held, p.Path); err != nil {
			return "", err
		}
		if err := folder.Rename(temp, base); err != nil {
			return "", fmt.Errorf("workspace: %s: %w", p.Path, busy(err))
		}
	}
	placed = true
	if err := keep(true); err != nil {
		return base, fmt.Errorf("workspace: %s is written but its access list could not be kept: %w", p.Path, err)
	}
	return base, nil
}

// errGone is a removal that found nothing to remove.
var errGone = errors.New("workspace: already gone")

// Remove deletes the file at path, if it holds what expect says, a hash: a
// file is removed only while it is a version other machines can give back,
// and is kept so while it is removed. A file already gone is no error, once
// a fresh listing agrees. Folders the removal leaves empty go too, up to the
// root, which stays.
func (w *Writer) Remove(p, expect string) (err error) {
	if expect == Absent {
		return fmt.Errorf("workspace: %s: removing needs the hash of what is there", p)
	}
	dir, err := w.remove(p, expect)
	if errors.Is(err, errGone) && !w.relisted[dir] {
		// Found by the review: a folder or file renamed in case since it
		// was listed looked gone. Gone is told by a fresh listing, once a
		// folder a cycle.
		w.relisted[dir] = true
		w.forget(dir)
		dir, err = w.remove(p, expect)
	}
	if errors.Is(err, errGone) {
		return nil
	}
	if err != nil {
		w.failed(dir, err)
		return err
	}
	// A folder that is not empty, or no longer a plain folder, stops this:
	// a junction put in one's place is not taken away.
	for ; dir != "" && w.plain(dir, p) == nil && w.root.Remove(dir) == nil; dir = parent(dir) {
		w.forget(dir)
		w.gone(parent(dir), path.Base(dir))
	}
	return nil
}

// remove is Remove of the file alone. It returns its folder's path below
// the root, as the disk names it, or the last folder it reached.
func (w *Writer) remove(p, expect string) (string, error) {
	dir, name, _, err := w.way(p, false)
	if errors.Is(err, fs.ErrNotExist) {
		return dir, errGone
	}
	if err != nil {
		return dir, err
	}
	folder, err := w.open(dir, p)
	if err != nil {
		return dir, err
	}
	defer func() { _ = folder.Close() }()
	// Found by the second review: a folder swapped for a link inside the
	// root between the walk and the handle was acted in.
	if err := w.still(dir, folder, p); err != nil {
		return dir, err
	}
	base, err := w.target(dir, name, p)
	if err != nil {
		return dir, err
	}
	old, err := w.guard(folder, base, p, expect)
	if errors.Is(err, fs.ErrNotExist) {
		return dir, errGone
	}
	if err != nil {
		return dir, err
	}
	defer func() { _ = old.Close() }()
	held, err := old.Stat()
	if err != nil {
		return dir, fmt.Errorf("workspace: %s: %w", p, err)
	}
	if err := w.same(folder, base, held, p); err != nil {
		return dir, err
	}
	if err := folder.Remove(base); err != nil && !errors.Is(err, fs.ErrNotExist) {
		if why := refusal(old, err); why != nil {
			return dir, fmt.Errorf("workspace: %s: %w", p, why)
		}
		_ = old.Close()
		if err := w.same(folder, base, held, p); err != nil {
			return dir, err
		}
		if err := folder.Remove(base); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return dir, fmt.Errorf("workspace: %s: %w", p, busy(err))
		}
	}
	w.gone(dir, base)
	if err := syncFolder(folder); err != nil {
		return dir, fmt.Errorf("workspace: %s is removed but its folder could not be flushed: %w", p, err)
	}
	return dir, nil
}

// failed drops, after a write or removal failed, the listing of the folder
// it failed in, which may be what made it fail: a file another program made
// meanwhile under another case, which the next write would rename (found by
// TestWriteLearnsNamesMadeMeanwhile). A refusal or a file in use, told by
// the disk, drops nothing: a tree of read-only files does not list its
// folders again for each (found by the second review).
func (w *Writer) failed(dir string, err error) {
	var content refusedContent
	if !errors.Is(err, ErrRefused) && !errors.Is(err, ErrBusy) && !errors.As(err, &content) {
		w.forget(dir)
	}
}

// refusedContent is a content Put.Check refused, which says nothing of its
// folder: found by the independent review, its folder's listing was dropped
// for it, and a batch of contents refused there listed it again for each.
type refusedContent struct{ err error }

func (e refusedContent) Error() string { return e.err.Error() }

func (e refusedContent) Unwrap() error { return e.err }

// Folders makes the folders on the way to a new file at p, as Write would,
// and returns the folder's path below the root as the disk names it: a
// caller writing several files at once, each folder by one writer, makes
// their folders first, one after another (design, finding 9), so that no
// two writers make one folder. A folder made for a file never written is
// left, empty.
func (w *Writer) Folders(p string) (string, error) {
	dir, _, _, err := w.way(p, true)
	if err != nil {
		w.failed(dir, err)
	}
	return dir, err
}

// way walks the folders of path from the root, as the disk names them, and
// returns the last one's path below the root, the file's name, and the
// folders it made. Missing folders are made when make is set, else
// fs.ErrNotExist. Each must be a plain folder this machine keeps, the only
// one of its name by its fold. On an error it returns the last folder it
// reached.
func (w *Writer) way(p string, make bool) (dir, name string, made []string, err error) {
	if err := CheckPath(p); err != nil {
		return "", "", nil, fmt.Errorf("%w: %w", ErrRefused, err)
	}
	if why := w.rules.Path(p); why != Kept {
		return "", "", nil, fmt.Errorf("%w: %s is %v on this machine", ErrRefused, p, why)
	}
	names := strings.Split(p, "/")
	for _, n := range names[:len(names)-1] {
		if err := w.kept(dir, p); err != nil {
			return dir, "", made, err
		}
		next, err := w.step(dir, n, p, make, &made)
		if err != nil {
			return dir, "", made, err
		}
		dir = next
	}
	if err := w.kept(dir, p); err != nil {
		return dir, "", made, err
	}
	return dir, names[len(names)-1], made, nil
}

// step returns the path below the root, as the disk names it, of the plain
// folder name in dir, made if missing and make is set. A listed name the
// disk no longer has is listed again once (found by the review: a listing
// older than a folder's rename).
func (w *Writer) step(dir, name, p string, make bool, made *[]string) (string, error) {
	for range 3 {
		entries, err := w.entries(dir)
		if err != nil {
			return "", err
		}
		found, err := one(entries, name, p)
		switch {
		case err != nil:
			return "", err
		case found != nil:
			next := join(dir, found.Name())
			err := w.plain(next, p)
			if errors.Is(err, fs.ErrNotExist) {
				w.forget(dir)
				continue
			}
			return next, err
		case !make:
			return "", fs.ErrNotExist
		}
		next := join(dir, name)
		switch err := w.root.Mkdir(next, 0o700); {
		case err == nil:
			// Found by the second review: a folder made on the second pass
			// was left for a third that never came.
			*made = append(*made, next)
			w.saw(dir, name)
			return next, w.plain(next, p)
		case errors.Is(err, fs.ErrExist):
			w.forget(dir) // made meanwhile, perhaps by another name
		default:
			return "", fmt.Errorf("workspace: %s: %w", p, err)
		}
	}
	return "", fmt.Errorf("workspace: %s: the folder %s is not to be had: %w", p, join(dir, name), fs.ErrNotExist)
}

// unmake removes the folders a failed write made, the deepest first, if they
// are still empty (found by the review: they stayed).
func (w *Writer) unmake(made []string) {
	for i := len(made) - 1; i >= 0; i-- {
		if w.root.Remove(made[i]) != nil {
			return
		}
		w.forget(made[i])
		w.gone(parent(made[i]), path.Base(made[i]))
	}
}

// kept checks dir is a folder this machine keeps, by what it holds, found in
// its listing by name: a folder of thousands of names costs no more (found
// by the review: 54 ms a write in a folder of 20,000). A marker that cannot
// be read makes it an error: whether the folder is kept cannot be told.
func (w *Writer) kept(dir, p string) error {
	if dir == "" && w.Own {
		return nil
	}
	entries, err := w.entries(dir)
	if err != nil {
		return err
	}
	lookup := func(name string) (Entry, bool) {
		found := entries[Fold(name)]
		if len(found) == 0 {
			return Entry{}, false
		}
		return Entry{Name: found[0].Name(), Dir: found[0].IsDir()}, true
	}
	var unread error
	read := func(name string) ([]byte, error) {
		f, err := w.root.Open(join(dir, name))
		if err != nil {
			unread = err
			return nil, err
		}
		defer func() { _ = f.Close() }()
		data, err := io.ReadAll(io.LimitReader(f, markerSize))
		if err != nil {
			unread = err
		}
		return data, err
	}
	shown := dir
	if dir == "" {
		shown = "the root"
	}
	if why := w.rules.folder(dir, lookup, read); why != Kept {
		return fmt.Errorf("%w: %s is %v on this machine", ErrRefused, shown, why)
	}
	if unread != nil {
		// Found by the review: a marker held by another program let a
		// write into a folder the scan said was unknown. Its error is told,
		// not wrapped: a marker missing must not make the file look gone
		// (found by the second review: a removal then said it was done).
		return fmt.Errorf("workspace: %s: whether %s is kept cannot be told: %s", p, shown, unread.Error())
	}
	return nil
}

// plain checks, asking the disk and not a listing, that dir is a plain
// folder: no link, no junction.
func (w *Writer) plain(dir, p string) error {
	info, err := w.root.Lstat(dir)
	if err != nil {
		return fmt.Errorf("workspace: %s: %w", p, err)
	}
	if info.Mode().Type() != fs.ModeDir {
		return fmt.Errorf("%w: %s goes through %s, which is not a plain folder here", ErrRefused, p, dir)
	}
	return nil
}

// open returns a handle of the folder dir, for the work in it.
func (w *Writer) open(dir, p string) (*os.Root, error) {
	folder, err := w.root.OpenRoot(join(dir, "."))
	if err != nil {
		return nil, fmt.Errorf("workspace: %s: %w", p, err)
	}
	return folder, nil
}

// still checks again that every folder of dir is a plain one, and that dir
// is still the folder the handle holds: one moved or renamed meanwhile is a
// change made here.
func (w *Writer) still(dir string, folder *os.Root, p string) error {
	// From the root down: a folder swapped for a link is told as such, not
	// as a way out of the root found below it.
	var ds []string
	for d := dir; d != ""; d = parent(d) {
		ds = append(ds, d)
	}
	for _, d := range slices.Backward(ds) {
		if err := w.plain(d, p); errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %s: a folder of it moved meanwhile: %w", ErrChanged, p, err)
		} else if err != nil {
			return err
		}
	}
	there, err := w.root.Lstat(join(dir, "."))
	if err != nil {
		return fmt.Errorf("workspace: %s: %w", p, err)
	}
	held, err := folder.Stat(".")
	if err != nil {
		return fmt.Errorf("workspace: %s: %w", p, err)
	}
	if !os.SameFile(there, held) {
		return fmt.Errorf("%w: %s: its folder was moved meanwhile", ErrChanged, p)
	}
	return nil
}

// target returns the name of the file name in dir as the disk gives it.
// What is there, state asks the disk.
func (w *Writer) target(dir, name, p string) (string, error) {
	entries, err := w.entries(dir)
	if err != nil {
		return "", err
	}
	found, err := one(entries, name, p)
	switch {
	case err != nil:
		return "", err
	case found == nil:
		return name, nil
	}
	return found.Name(), nil
}

// state checks, asking the disk, that base in folder is as expect says by
// what can be seen without reading it: there or not, a plain file its owner
// lets be written. It returns the file's information, nil for none. A file
// expected and gone is ErrChanged and fs.ErrNotExist.
func (w *Writer) state(folder *os.Root, base, p, expect string) (fs.FileInfo, error) {
	info, err := folder.Lstat(base)
	switch {
	case errors.Is(err, fs.ErrNotExist) && expect == Absent:
		return nil, nil
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("%w: %s is gone: %w", ErrChanged, p, fs.ErrNotExist)
	case err != nil:
		// Found by the second review: a file another program holds without
		// sharing its reading cannot even be looked at, and is in use.
		return nil, fmt.Errorf("workspace: %s: %w", p, busy(err))
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("%w: %s is not a plain file here", ErrRefused, p)
	case expect == Absent:
		return nil, fmt.Errorf("%w: %s is there, and none was expected", ErrChanged, p)
	case info.Mode().Perm()&0o200 == 0:
		// Found by the review: on Windows a read-only file could never be
		// replaced, and failed every cycle. Its owner made it so.
		return nil, fmt.Errorf("%w: %s is read-only here", ErrRefused, p)
	}
	return info, nil
}

// guard opens base, in folder, checks it holds expect, and returns it open:
// until it is closed, on Windows no other program can write the file, while
// it can still be replaced or removed, and a program writing it already
// makes it ErrBusy. Elsewhere, the file's size and time before and after it
// is read tell a change. (Found by the review: a program writing the file
// while it was read for the last check lost its writes.)
func (w *Writer) guard(folder *os.Root, base, p, expect string) (*os.File, error) {
	before, err := w.state(folder, base, p, expect)
	if err != nil {
		return nil, err
	}
	f, err := folder.Open(base)
	if err != nil {
		return nil, fmt.Errorf("workspace: %s: %w", p, busy(err))
	}
	if f, err = keepWritersOut(f); err != nil {
		return nil, fmt.Errorf("workspace: %s: %w", p, err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
		}
	}()
	opened, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("workspace: %s: %w", p, err)
	}
	if !os.SameFile(opened, before) || !opened.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s changed while it was looked at", ErrChanged, p)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, fmt.Errorf("workspace: %s: %w", p, err)
	}
	if w.hashed != nil {
		w.hashed()
	}
	after, err := f.Stat()
	switch {
	case err != nil:
		return nil, fmt.Errorf("workspace: %s: %w", p, err)
	case after.Size() != opened.Size() || !after.ModTime().Equal(opened.ModTime()):
		return nil, fmt.Errorf("%w: %s changed while it was read", ErrChanged, p)
	case hex.EncodeToString(h.Sum(nil)) != expect:
		return nil, fmt.Errorf("%w: %s holds something else", ErrChanged, p)
	}
	ok = true
	return f, nil
}

// same checks base still names the file held, as it was when checked, just
// before it is replaced or removed: a program may have put another in its
// place, or, where the file could not be held, changed it.
func (w *Writer) same(folder *os.Root, base string, held fs.FileInfo, p string) error {
	now, err := folder.Lstat(base)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w: %s is gone: %w", ErrChanged, p, err)
	case err != nil:
		return fmt.Errorf("workspace: %s: %w", p, busy(err))
	case !os.SameFile(now, held):
		return fmt.Errorf("%w: %s was put in place by another program meanwhile", ErrChanged, p)
	case now.Size() != held.Size() || !now.ModTime().Equal(held.ModTime()):
		return fmt.Errorf("%w: %s changed meanwhile", ErrChanged, p)
	}
	return nil
}

// written is a temp as it was written: what its own stat said once its
// time was set, and the SHA-256 of what it holds, in hex.
type written struct {
	info fs.FileInfo
	hash string
}

// temp writes p's content and zone to a new file in folder, with perm (not
// cut by the umask: found by the review), flushed, checked by p.Check and
// given p.Time, and returns its name and what was written. Its name is the
// engine's own, which no scan takes (exclude.go). old is the file it is to
// replace, nil for none.
func (w *Writer) temp(folder *os.Root, p Put, perm fs.FileMode, old fs.FileInfo) (string, written, error) {
	name := atomicfile.TempPrefix + rand.Text()
	f, err := folder.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return "", written{}, fmt.Errorf("workspace: %s: %w", p.Path, err)
	}
	h := sha256.New()
	err = f.Chmod(perm)
	if err == nil {
		_, err = io.Copy(io.MultiWriter(f, h), p.Data)
	}
	if err == nil {
		err = mark(f, p.Zone)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	if err == nil && p.Check != nil {
		if cerr := p.Check(sum); cerr != nil {
			err = refusedContent{cerr}
		}
	}
	// The time is set once the content and its zone are written, either of
	// which would set it again (an alternate stream is part of the file). A
	// time the file system refuses (some mounts let only the owner set one;
	// FAT keeps 1980 to 2107) leaves the file the time it was written: it is
	// read again by the next scan, no more (found by the independent review:
	// such a refusal failed the write, every cycle).
	if err == nil && p.Time != 0 {
		_ = folder.Chtimes(name, time.Time{}, time.Unix(0, p.Time))
	}
	var info fs.FileInfo
	if err == nil {
		info, err = folder.Lstat(name)
	}
	// Found by the independent review: given its source's time, a version
	// can have the size and time of the one it replaces (two saves of one
	// size in one tick of the source's clock); were what this write returns
	// then lost (a stop before it is kept), the scan cache would still hold
	// the old one's hash, trusted by that size and time. Such a file takes
	// the time it is written instead.
	if err == nil && old != nil && info.Size() == old.Size() && info.ModTime().Equal(old.ModTime()) {
		_ = folder.Chtimes(name, time.Time{}, time.Now())
		info, err = folder.Lstat(name)
	}
	if err != nil {
		_ = folder.Remove(name)
		return "", written{}, fmt.Errorf("workspace: %s: %w", p.Path, err)
	}
	return name, written{info: info, hash: hex.EncodeToString(sum[:])}, nil
}

// syncFolder flushes folder's entries, so a rename or a removal survives a
// crash. Windows keeps their order itself, and flushing a folder there needs
// it open for writing (as atomicfile).
func syncFolder(folder *os.Root) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := folder.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	if err := d.Sync(); err != nil && !errors.Is(err, errors.ErrUnsupported) && !errors.Is(err, syscall.EINVAL) {
		return err
	}
	return nil
}

// one returns the entry named name by its fold, nil for none. Two that are
// one name by it are refused: which is meant cannot be told.
func one(entries map[string][]fs.DirEntry, name, p string) (fs.DirEntry, error) {
	found := entries[Fold(name)]
	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return found[0], nil
	}
	return nil, fmt.Errorf("%w: %s is one of %d names here that differ only in case or Unicode form", ErrRefused, p, len(found))
}

// entries returns dir's entries by their fold, listed once until forgotten.
func (w *Writer) entries(dir string) (map[string][]fs.DirEntry, error) {
	if e, ok := w.listed[dir]; ok {
		return e, nil
	}
	f, err := w.root.Open(join(dir, "."))
	if err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}
	des, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}
	e := make(map[string][]fs.DirEntry, len(des))
	for _, d := range des {
		key := Fold(d.Name())
		e[key] = append(e[key], d)
	}
	w.listed[dir] = e
	return e, nil
}

// A writer keeps the listings it read true to what it does, rather than
// list a folder again after each write: in a folder of thousands of files,
// that would make writing them all take time growing with their square
// (listing 20,000 names by their fold takes 40 ms, measured).

// saw puts in dir's listing, if it has one, the entry name as the disk
// shows it now; one that cannot be seen drops the listing.
func (w *Writer) saw(dir, name string) {
	entries, ok := w.listed[dir]
	if !ok {
		return
	}
	info, err := w.root.Lstat(join(dir, name))
	if err != nil {
		w.forget(dir)
		return
	}
	entries[Fold(name)] = []fs.DirEntry{fs.FileInfoToDirEntry(info)}
}

// gone takes name out of dir's listing, if it has one.
func (w *Writer) gone(dir, name string) {
	if entries, ok := w.listed[dir]; ok {
		delete(entries, Fold(name))
	}
}

// forget drops dir's listing, for one this writer cannot keep true.
func (w *Writer) forget(dir string) { delete(w.listed, dir) }

// join and parent are path's, with "" for the root.
func join(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func parent(dir string) string {
	if p := path.Dir(dir); p != "." {
		return p
	}
	return ""
}
