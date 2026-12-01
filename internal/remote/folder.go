package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/link"
)

// Folder is a remote kept in a folder: on this disk, on a network share, or
// in a folder a file-sync tool copies between machines.
//
// Each object is a file at its name below the root, made with
// atomicfile.CreateNew: readers see an object complete or not at all, and of
// two writers racing for one name exactly one wins. The temporary files it
// writes start with a dot, which no name does, so they are never objects.
//
// That holds where every machine writes through one file system: a local
// disk or a network share. A file-sync tool copies files between separate
// file systems after the fact and cannot stop two machines from taking one
// name, each in its own copy, so callers using one must never have two
// machines write the same name.
//
// The root must exist. Put makes folders below it, never the root itself, so
// a share or drive that is not there is an error, not an empty remote made in
// its place on the local disk. A mount point with nothing mounted is an
// existing empty folder; telling it from a remote is the caller's job.
type Folder struct {
	root string
}

// OpenFolder returns the remote kept in root, an existing folder named by an
// absolute path.
func OpenFolder(root string) (*Folder, error) {
	if !filepath.IsAbs(root) {
		return nil, fmt.Errorf("remote: the folder must be an absolute path, got %q", root)
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("remote: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("remote: %s is not a folder", root)
	}
	return &Folder{root: filepath.Clean(root)}, nil
}

// errNotObject and errNotPlainFolder tell what a folder holds where an
// object, or a folder on the way to one, was looked for, so that a server
// can answer each as S3 does.
var (
	errNotObject      = errors.New("is not an object")
	errNotPlainFolder = errors.New("nothing is read or written through it")
)

// object returns where the object called name is, once every check a read
// makes has passed: the name, the folders on the way, the object itself.
func (f *Folder) object(ctx context.Context, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path, err := f.path(name)
	if err != nil {
		return "", err
	}
	if err := f.folders(name, false); err != nil {
		return "", err
	}
	info, err := os.Lstat(path) //nolint:gosec // G703: a name in the grammar (CheckName), below the root
	if err != nil {
		return "", fmt.Errorf("remote: %w", err)
	}
	if !isObject(info.Mode(), path) {
		return "", fmt.Errorf("remote: %s %w", path, errNotObject)
	}
	return path, nil
}

// there tells whether the folder's root is there, a folder.
func (f *Folder) there() error {
	info, err := os.Stat(f.root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("remote: %s is not a folder", f.root)
	}
	return nil
}

// head returns at most n bytes from the start of the object called name,
// and its size: a server answering a ranged read needs no more of it.
func (f *Folder) head(ctx context.Context, name string, n int64) ([]byte, int64, error) {
	path, err := f.object(ctx, name)
	if err != nil {
		return nil, 0, err
	}
	data, size, err := atomicfile.ReadHead(path, n)
	if err != nil {
		return nil, 0, fmt.Errorf("remote: %w", err)
	}
	return data, size, nil
}

// level returns, sorted, the objects and the folders directly below dir,
// or below the root when dir is "", both as full names; none when dir is
// not there.
func (f *Folder) level(ctx context.Context, dir string) (objects, folders []string, err error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	path := f.root
	name := func(seg string) string { return seg }
	if dir != "" {
		if path, err = f.path(dir); err != nil {
			return nil, nil, err
		}
		if err := f.folders(dir+"/x", false); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, nil, nil
			}
			return nil, nil, err
		}
		name = func(seg string) string { return dir + "/" + seg }
	}
	entries, err := os.ReadDir(path)
	if errors.Is(err, fs.ErrNotExist) && dir != "" {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("remote: %w", err)
	}
	for _, e := range entries {
		if segmentProblem(e.Name()) != "" {
			continue
		}
		switch {
		case e.IsDir():
			folders = append(folders, name(e.Name()))
		case isObject(e.Type(), filepath.Join(path, e.Name())):
			objects = append(objects, name(e.Name()))
		}
	}
	return objects, folders, nil
}

// Get returns the object stored under name, of at most limit bytes.
func (f *Folder) Get(ctx context.Context, name string, limit int64) ([]byte, error) {
	path, err := f.object(ctx, name)
	if err != nil {
		return nil, err
	}
	data, err := atomicfile.ReadFileLimit(path, limit)
	if errors.Is(err, atomicfile.ErrTooLarge) {
		return nil, fmt.Errorf("%w: %s holds more than %d bytes", ErrTooLarge, name, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("remote: %w", err)
	}
	return data, nil
}

// Put stores data under name if no object has the name yet.
func (f *Folder) Put(ctx context.Context, name string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := f.path(name)
	if err != nil {
		return err
	}
	if err := f.makeFolders(name); err != nil {
		return err
	}
	if err := atomicfile.CreateNew(path, data); err != nil {
		return fmt.Errorf("remote: storing %s: %w", name, err)
	}
	return nil
}

// List returns the objects below dir.
func (f *Folder) List(ctx context.Context, dir string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := f.root
	if dir != "" {
		p, err := f.path(dir)
		if err != nil {
			return nil, err
		}
		path = p
		// The folders above dir are checked as those above an object are, and
		// dir itself is never a link: found by the independent review of the
		// server, a link planted at dir was followed, and the names below its
		// target were listed. Nothing there, or an object, has nothing below.
		if err := f.folders(dir, false); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil, nil
			}
			return nil, err
		}
		info, err := os.Lstat(path) //nolint:gosec // G703: a name in the grammar (CheckName), below the root
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, nil
		case err != nil:
			return nil, fmt.Errorf("remote: %w", err)
		}
		if _, isLink := link.Target(path); isLink || info.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("remote: %s is a link, and %w", path, errNotPlainFolder)
		}
		if !info.IsDir() {
			return nil, nil
		}
	} else {
		// The root may itself be a link, to a share or a synced folder; it
		// is followed. Links below it are not: walk goes into plain folders
		// only.
		if _, err := os.Stat(path); err != nil {
			return nil, fmt.Errorf("remote: %w", err)
		}
	}
	var names []string
	if err := walk(ctx, path, dir, &names); err != nil {
		return nil, err
	}
	slices.Sort(names)
	return names, nil
}

// Dirs returns the folders directly below dir.
func (f *Folder) Dirs(ctx context.Context, dir string, limit int) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := f.path(dir)
	if err != nil {
		return nil, err
	}
	// dir itself is checked as the folders above an object are.
	if err := f.folders(dir+"/"+"x", false); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	d, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("remote: %w", err)
	}
	defer func() { _ = d.Close() }()
	var out []string
	for {
		entries, err := d.ReadDir(256)
		for _, e := range entries {
			if e.IsDir() && segmentProblem(e.Name()) == "" {
				out = append(out, e.Name())
			}
		}
		if len(out) > limit {
			return nil, fmt.Errorf("%w: %s holds more than %d folders", ErrTooLarge, dir, limit)
		}
		if errors.Is(err, io.EOF) || (err == nil && len(entries) == 0) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("remote: %w", err)
		}
	}
	slices.Sort(out)
	return out, nil
}

func walk(ctx context.Context, path, name string, names *[]string) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		return fmt.Errorf("remote: %w", err)
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if segmentProblem(e.Name()) != "" {
			continue
		}
		full := e.Name()
		if name != "" {
			full = name + "/" + full
		}
		p := filepath.Join(path, e.Name())
		switch {
		case e.IsDir():
			if err := walk(ctx, p, full, names); err != nil {
				return err
			}
		case isObject(e.Type(), p):
			*names = append(*names, full)
		}
	}
	return nil
}

// isObject tells whether a file of this mode at path can hold an object: a
// regular file, or a file reported as irregular that is not a link. Since Go
// 1.23 Windows reports every reparse point other than a symbolic link as
// irregular (go.dev/issue/61893), and the files a cloud-sync client keeps,
// such as OneDrive's on-demand files, are reparse points
// (golang.org/issue/22579); left out, a remote in such a folder would look
// empty. A junction is reported the same way, so links are told apart by
// reading them. Folders, links, devices, pipes and sockets hold no object.
func isObject(mode fs.FileMode, path string) bool {
	switch mode.Type() {
	case 0:
		return true
	case fs.ModeIrregular:
		_, isLink := link.Target(path)
		return !isLink
	}
	return false
}

// path returns where the object called name lives.
func (f *Folder) path(name string) (string, error) {
	if err := CheckName(name); err != nil {
		return "", err
	}
	return filepath.Join(f.root, filepath.FromSlash(name)), nil
}

// makeFolders makes the folders a name needs below the root, one at a time
// from the root down, so a root that is gone is never made again.
func (f *Folder) makeFolders(name string) error {
	return f.folders(name, true)
}

// folders checks that every folder between the root and the object called
// name is a plain folder, making the missing ones when create is set. A link
// there is refused: found by the independent review, a link planted in the
// remote led writes, and reads, to a place outside it. The root itself may be
// a link, to a share or a synced folder.
func (f *Folder) folders(name string, create bool) error {
	segments := strings.Split(name, "/")
	dir := f.root
	for _, s := range segments[:len(segments)-1] {
		dir = filepath.Join(dir, s)
		info, err := os.Lstat(dir) //nolint:gosec // G703: segments of a name in the grammar (CheckName), below the root
		switch {
		case errors.Is(err, fs.ErrNotExist) && create:
			if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) { //nolint:gosec // G703: as above
				return fmt.Errorf("remote: %w", err)
			}
			if info, err = os.Lstat(dir); err != nil { //nolint:gosec // G703: as above
				return fmt.Errorf("remote: %w", err)
			}
		case err != nil:
			return fmt.Errorf("remote: %w", err)
		}
		if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("remote: %s is not a plain folder, and %w", dir, errNotPlainFolder)
		}
		if _, isLink := link.Target(dir); isLink {
			return fmt.Errorf("remote: %s is a link, and %w", dir, errNotPlainFolder)
		}
	}
	return nil
}
