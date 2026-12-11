// Package link makes and reads directory links: junctions on Windows, which
// need no privilege, symbolic links elsewhere.
package link

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Dir makes path a link to the existing folder target. It refuses to replace
// anything already at path.
func Dir(path, target string) error {
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("link: %s is not a folder that exists", target)
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("link: %s already exists", path)
	}
	return dir(path, target)
}

// Target returns the folder a link at path points to, and false when path is
// not a directory link.
func Target(path string) (string, bool) {
	return target(path)
}

// Read returns where the link at path leads as the link says it, made
// absolute against the link's own folder when it is written relative, and
// false when path is no link: a symbolic link, or a junction on Windows.
// Unlike Target, what it leads to need not exist, nor be a folder: a link to
// a folder that is gone is a link (found by the independent review of step
// 14d's third commit: outside Windows, Target took one for no link).
func Read(path string) (string, bool) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		return "", false
	}
	t, err := os.Readlink(path)
	if err != nil {
		return "", false
	}
	t = strings.TrimPrefix(strings.TrimPrefix(t, `\??\`), `\\?\`)
	if !filepath.IsAbs(t) {
		t = filepath.Join(filepath.Dir(path), t)
	}
	return t, true
}
