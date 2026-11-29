// Package link makes and reads directory links: junctions on Windows, which
// need no privilege, symbolic links elsewhere.
package link

import (
	"fmt"
	"os"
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
