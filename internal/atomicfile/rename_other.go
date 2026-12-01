//go:build !windows

package atomicfile

import "os"

// folder is a folder held open to replace files within it.
type folder struct{ root *os.Root }

func openFolder(path string) (*folder, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	return &folder{root: root}, nil
}

func (f *folder) Close() error { return f.root.Close() }

// replace puts the file named from in the place of the one named to, both
// in the folder, as one step: rename(2), which readers never hold up.
func (f *folder) replace(from, to string) error { return f.root.Rename(from, to) }
