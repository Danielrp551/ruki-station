//go:build !windows

package link

import (
	"os"
	"path/filepath"
)

func dir(path, target string) error {
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	return os.Symlink(abs, path)
}

func target(path string) (string, bool) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return "", false
	}
	t, err := os.Readlink(path)
	if err != nil {
		return "", false
	}
	if !filepath.IsAbs(t) {
		t = filepath.Join(filepath.Dir(path), t)
	}
	if st, err := os.Stat(t); err != nil || !st.IsDir() {
		return "", false
	}
	return t, true
}
