package remote

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/link"
)

// tempPrefix starts the name of every file Put writes before it becomes an
// object. No name in the grammar starts with a dot, so a temporary file is
// never listed, never read, and never taken for an object.
const tempPrefix = ".tmp-"

// patience bounds how long an operation refused for a reason that passes
// (see passing) is tried again. It is the bound Go's own tool uses for the
// same errors.
const patience = 2 * time.Second

// Folder is a remote kept in a folder: on this disk, on a network share, or
// in a folder a file-sync tool copies between machines.
//
// Each object is a file at its name below the root. Put writes a temporary
// file beside it, flushes it to disk, and then gives it the name with one
// operation the system performs whole and that refuses a name already
// taken. Readers see an object complete or not at all, and of two writers
// racing for one name exactly one wins.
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
	root    string
	publish func(temp, name string) error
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
	return &Folder{root: filepath.Clean(root), publish: publish}, nil
}

// Get returns the object stored under name.
func (f *Folder) Get(ctx context.Context, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := f.path(name)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("remote: %w", err)
	}
	if !isObject(info.Mode(), path) {
		return nil, fmt.Errorf("remote: %s is not an object", path)
	}
	var data []byte
	err = retry(ctx, func() error {
		data, err = os.ReadFile(path)
		return err
	})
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
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, tempPrefix+"*")
	if err != nil {
		return fmt.Errorf("remote: %w", err)
	}
	// Once published the temporary name is gone, or, after a hard link, is a
	// second name for the object; either way it goes.
	defer os.Remove(temp.Name())
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return fmt.Errorf("remote: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("remote: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("remote: %w", err)
	}
	if err := retry(ctx, func() error { return f.publish(temp.Name(), path) }); err != nil {
		return fmt.Errorf("remote: storing %s: %w", name, err)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("remote: %s is stored but its folder could not be flushed: %w", name, err)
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

// retry runs op until it succeeds, fails for a reason that does not pass,
// or patience runs out, waiting twice as long each time.
func retry(ctx context.Context, op func() error) error {
	deadline := time.Now().Add(patience)
	for wait := time.Millisecond; ; wait *= 2 {
		err := op()
		if err == nil || !passing(err) || time.Now().Add(wait).After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
	}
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
	segments := strings.Split(name, "/")
	dir := f.root
	for _, s := range segments[:len(segments)-1] {
		dir = filepath.Join(dir, s)
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("remote: %w", err)
		}
	}
	return nil
}

// publishByLink gives temp the name by making it a hard link, which every
// system refuses when the name exists. It is the way for file systems that
// cannot rename without replacing. Where hard links are not supported
// either, nothing keeps a name from being taken twice, and it says so.
func publishByLink(temp, name string) error {
	err := os.Link(temp, name)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	return fmt.Errorf("this file system can neither rename without replacing nor make hard links, so it cannot keep a name from being taken twice: %w", err)
}
