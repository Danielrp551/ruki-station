package remote_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/remote/remotetest"
)

// A folder keeps every promise a remote makes, with two machines' handles
// on one root.
func TestFolderKeepsEveryPromise(t *testing.T) {
	t.Parallel()
	remotetest.Run(t, func(t *testing.T) remotetest.Handles {
		root := t.TempDir()
		open := func() remote.Remote {
			f, err := remote.OpenFolder(root)
			if err != nil {
				t.Fatal(err)
			}
			return f
		}
		return remotetest.Handles{
			A: open(),
			B: open(),
			Plant: func(key string, data []byte) {
				path := filepath.Join(root, filepath.FromSlash(key))
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0o600); err != nil {
					t.Fatal(err)
				}
			},
		}
	})
}
