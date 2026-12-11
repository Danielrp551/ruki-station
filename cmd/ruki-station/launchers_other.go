//go:build !windows

package main

import (
	"os"
	"path/filepath"

	"github.com/Danielrp551/ruki-station/internal/launchers"
)

// searchesOS is this shell's PATH: launchers are made on Windows, where the
// registry's is read too.
func searchesOS() []launchers.Search {
	return []launchers.Search{{Label: "this shell", Dirs: filepath.SplitList(os.Getenv("PATH"))}}
}
