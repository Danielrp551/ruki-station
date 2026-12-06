package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
)

// CheckRoot tells whether root can be a workspace root, judging it and
// every folder above it, to the volume's, by their names and by what each
// holds, as a scan judges the folders below it: none may be a repository,
// derived, a secret, a machine's own, nor a remote's folder. A root in a
// repository would publish what git keeps and write under its feet on the
// other machine; one in Claude Code's folder, what memory's group keeps.
// Only the root and the folders above it are listed; nothing is read but
// the markers that say what a folder is.
//
// Found by the independent review of step 8's design: the scan judged the
// root by its own listing alone, and the rules skip its name, so roots in a
// repository, in node_modules, in .claude or in a secrets folder were taken.
func CheckRoot(root string) error {
	if !filepath.IsAbs(root) {
		return fmt.Errorf("workspace: the root must be an absolute path, got %q", root)
	}
	root = filepath.Clean(root)
	info, err := os.Lstat(root)
	if err != nil {
		return fmt.Errorf("workspace: %w", err)
	}
	if !info.Mode().IsDir() {
		return fmt.Errorf("workspace: the root %s is not a folder, or is a link or a junction to one", root)
	}
	// Judged as named, and where it is: found by the independent review of
	// step 8b, a root reached through a link or a junction into a
	// repository, or named by a short name (NODE_M~1), was taken by its
	// spelling.
	final, err := claudestate.RealPath(root)
	if err != nil {
		return fmt.Errorf("workspace: where the root %s leads cannot be told: %w", root, err)
	}
	chains := []string{root}
	if final != root {
		chains = append(chains, final)
	}
	for _, r := range chains {
		if err := checkChain(r); err != nil {
			if r != root {
				return fmt.Errorf("%w (the root %s is %s)", err, root, r)
			}
			return err
		}
	}
	return nil
}

// checkChain judges the folder root and every folder above it.
func checkChain(root string) error {
	if filepath.Dir(root) == root {
		// Found by the same review: a volume's root holds the system's own
		// folders (a recycle bin, a trash), which no rule names.
		return fmt.Errorf("workspace: the root %s is a volume's root: name a folder below it", root)
	}
	for dir := root; ; {
		why, err := judgeFolder(dir, dir == root)
		if err != nil {
			return err
		}
		if why != Kept {
			if dir == root {
				return fmt.Errorf("workspace: the root %s is %v: nothing below it would be synchronized", root, why)
			}
			return fmt.Errorf("workspace: the root %s is in %s, which is %v: nothing below it is to be synchronized", root, dir, why)
		}
		up := filepath.Dir(dir)
		if up == dir {
			return nil
		}
		dir = up
	}
}

// judgeFolder returns why the folder at dir, an absolute path, is left out
// by its name or what it holds, as Rules.Folder judges a folder below a
// root, with no ignore file. Its markers are asked for by name, never
// listed: a folder above a root may hold thousands of names (a temporary
// folder does), and a scan judges these each time. The root's own marker,
// when dir is the root, is not asked for: a folder above it holding one
// is another root, which this one lies in.
func judgeFolder(dir string, root bool) (Reason, error) {
	var unsure error
	lookup := func(name string) (Entry, bool) {
		if root && Fold(name) == Fold(RootMarker) {
			return Entry{}, false
		}
		// The rules look up a version control folder by its fold; the
		// disk may tell case apart, and such folders are spelled in lower
		// case.
		spellings := []string{name}
		if lower := strings.ToLower(name); lower != name && !foldsCase {
			spellings = append(spellings, lower)
		}
		for _, n := range spellings {
			full := filepath.Join(dir, n)
			info, err := os.Lstat(full)
			switch {
			case err == nil && info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 && browserFiles[Fold(n)]:
				// A Windows home folder holds junctions named Cookies and
				// Recent, kept for old programs: by name, a browser's
				// profile. A link marks no browser.
				return Entry{}, false
			case err == nil && info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0:
				// Any other marker counts as what it leads to: a .git that
				// is a link is a repository, as git takes it (found by the
				// independent review of step 8b).
				target, terr := os.Stat(full)
				return Entry{Name: n, Dir: terr == nil && target.IsDir()}, true
			case err == nil:
				return Entry{Name: n, Dir: info.IsDir()}, true
			case !errors.Is(err, fs.ErrNotExist) && unsure == nil:
				unsure = fmt.Errorf("workspace: %s cannot be listed, so whether it holds %s cannot be told: %w", dir, n, err)
			}
		}
		return Entry{}, false
	}
	read := func(name string) ([]byte, error) {
		data, err := readHead(filepath.Join(dir, name), markerSize)
		if err != nil && unsure == nil {
			unsure = fmt.Errorf("workspace: %s of %s could not be read: %w", name, dir, err)
		}
		return data, err
	}
	name := filepath.Base(dir)
	if filepath.Dir(dir) == dir {
		name = "" // a volume's root has no name of its own
	}
	why := Rules{}.folder(name, lookup, read)
	if why == Kept && unsure != nil {
		return Kept, fmt.Errorf("%w; a marker that cannot be read says nothing of its folder: try again", unsure)
	}
	return why, nil
}

// browserFiles are the names that mark a browser's profile: a link of one
// of these names marks nothing.
var browserFiles = names("Local State", "Login Data", "Cookies", "Web Data", "prefs.js", "key4.db", "logins.json", "cookies.sqlite")

// foldsCase tells whether this system's file names fold case, as Windows's
// and macOS's do: a marker asked for in one case is found in any, and a
// second spelling would cost a lookup more per marker and folder, each scan.
const foldsCase = runtime.GOOS == "windows" || runtime.GOOS == "darwin"
