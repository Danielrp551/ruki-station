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

// Get returns the object stored under name, of at most limit bytes.
func (f *Folder) Get(ctx context.Context, name string, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := f.path(name)
	if err != nil {
		return nil, err
	}
	if err := f.folders(name, false); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("remote: %w", err)
	}
	if !isObject(info.Mode(), path) {
		return nil, fmt.Errorf("remote: %s is not an object", path)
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
	}
	// The root may itself be a link, to a share or a synced folder; it is
	// followed. Links below it are not.
	info, err := os.Stat(path)
	if dir != "" && (errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir())) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("remote: %w", err)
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
		info, err := os.Lstat(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist) && create:
			if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return fmt.Errorf("remote: %w", err)
			}
			if info, err = os.Lstat(dir); err != nil {
				return fmt.Errorf("remote: %w", err)
			}
		case err != nil:
			return fmt.Errorf("remote: %w", err)
		}
		if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("remote: %s is not a plain folder, and nothing is read or written through it", dir)
		}
		if _, isLink := link.Target(dir); isLink {
			return fmt.Errorf("remote: %s is a link, and nothing is read or written through it", dir)
		}
	}
	return nil
}
