package carried

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

const (
	// MaxFile is the largest file that is carried.
	MaxFile = 4 << 20
	// young is how near to now a file's time is for it to be one that somebody is
	// writing.
	young = 10 * time.Second
)

// file is one as it was read.
type file struct {
	rel, full string
	data      []byte
	sum       string
	young     bool
}

func (f *file) digest() string {
	if f == nil {
		return ""
	}
	return f.sum
}

// tree is what one side has: files by their folded path, the other versions of
// some, and what is left, with what is below it, and why.
type tree struct {
	files  map[string]*file
	copies map[string][]*file
	left   map[string]Why
}

func (t tree) leftAt(key string) Why {
	for p := key; p != "." && p != "/"; p = path.Dir(p) {
		if why := t.left[p]; why != "" {
			return why
		}
	}
	return ""
}

// litter are files that systems and editors leave, and nobody's.
func litter(name string) bool {
	low := strings.ToLower(name)
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "~$") || strings.HasSuffix(low, "~") || strings.HasSuffix(low, ".swp") ||
		strings.HasSuffix(low, ".tmp") || low == "desktop.ini" || low == "thumbs.db"
}

// readNames reads the names below root.
func readNames(root string, names []string, now time.Time) tree {
	out := tree{files: map[string]*file{}, copies: map[string][]*file{}, left: map[string]Why{}}
	for _, name := range names {
		out.walk(filepath.Join(root, name), name, now)
	}
	return out
}

// copyOf is the file that the one at p is another version of: of a copy of a copy,
// the same.
func copyOf(p string) (of string, is bool) {
	for {
		next, more := workspace.CopyOf(p)
		if !more {
			return p, is
		}
		p, is = next, true
	}
}

// readCopies reads the other versions that the group put beside files that are
// right below root: their names are not those that are looked at.
func (t *tree) readCopies(root string, names []string, now time.Time) error {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("carried: %w", err)
	}
	for _, e := range entries {
		of, is := copyOf(e.Name())
		if is && !e.IsDir() && slices.ContainsFunc(names, func(n string) bool { return workspace.Fold(n) == workspace.Fold(of) }) {
			t.walk(filepath.Join(root, e.Name()), e.Name(), now)
		}
	}
	return nil
}

func (t *tree) walk(full, rel string, now time.Time) {
	key := workspace.Fold(rel)
	info, err := os.Lstat(full)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		t.left[key] = Unread
		return
	}
	if _, linked := link.Target(full); linked || info.Mode()&fs.ModeSymlink != 0 {
		t.left[key] = Link
		return
	}
	if info.IsDir() {
		entries, err := os.ReadDir(full)
		if err != nil {
			t.left[key] = Unread
			return
		}
		for _, e := range entries {
			if !litter(e.Name()) {
				t.walk(filepath.Join(full, e.Name()), rel+"/"+e.Name(), now)
			}
		}
		return
	}
	switch {
	case !info.Mode().IsRegular():
		t.left[key] = Unread
		return
	case info.Size() > MaxFile:
		t.left[key] = TooLarge
		return
	case t.files[key] != nil:
		t.left[key] = TwoNames
		return
	}
	data, err := atomicfile.ReadFileLimit(full, MaxFile)
	if err != nil {
		t.left[key] = Unread
		return
	}
	f := &file{rel: rel, full: full, data: data, sum: sumOf(data), young: now.Sub(info.ModTime()).Abs() < young}
	if of, is := copyOf(rel); is {
		t.copies[workspace.Fold(of)] = append(t.copies[workspace.Fold(of)], f)
		return
	}
	t.files[key] = f
}
