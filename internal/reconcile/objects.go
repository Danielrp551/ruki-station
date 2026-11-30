package reconcile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// objectsDir is the folder, in a machine's state, of the contents it keeps.
const objectsDir = "objects"

// objects is this machine's store of contents it has seen, by keyed name:
// what it published, what it fetched, and every local file before it was
// overwritten. It is where a person finds a version again without the
// remote, and what a merge reads its base from.
type objects struct {
	dir string
	key seal.EpochKey
}

// get returns the content stored as name, if it is there and is that
// content: a copy damaged on this disk is not believed.
func (o objects) get(name string) ([]byte, bool) {
	data, err := atomicfile.ReadFile(filepath.Join(o.dir, name))
	if err != nil || seal.Name(o.key, data) != name {
		return nil, false
	}
	return data, true
}

func (o objects) put(content []byte) error {
	if err := os.MkdirAll(o.dir, 0o700); err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	err := atomicfile.CreateNew(filepath.Join(o.dir, seal.Name(o.key, content)), content)
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("reconcile: keeping a copy: %w", err)
	}
	return nil
}
