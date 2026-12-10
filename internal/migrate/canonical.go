package migrate

import (
	"os"
	"path/filepath"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/link"
)

// canonical returns path as the operating system knows it: links in the
// folders above it resolved, Windows short names (C:\Users\RUNNER~1) expanded
// and names in their case on disk. Claude Code records the folders it works
// in this way, and git and the process table report paths this way, so a path
// named any other way compares unequal to all of them. The first CI run found
// it: on GitHub's Windows runners the temporary folder is a short name, and on
// macOS it lies under /var, a link to /private/var.
//
// The last element is resolved too unless it is itself a link: a bridge, or a
// junction the owner means to move, has to stay the thing that was named. A
// path that does not exist yet, such as a move's destination, keeps its
// missing elements after the deepest folder that does.
func canonical(path string) string {
	path = filepath.Clean(path)
	if _, err := os.Lstat(path); err == nil {
		if _, isLink := link.Target(path); !isLink {
			if real, err := claudestate.RealPath(path); err == nil {
				return filepath.Clean(real)
			}
		}
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(canonical(parent), filepath.Base(path))
}

// canonicalOptions puts every path of a plan's options in canonical form.
func canonicalOptions(opts Options) Options {
	for _, p := range []*string{&opts.Home, &opts.From, &opts.To, &opts.Journals} {
		if *p != "" && filepath.IsAbs(*p) {
			*p = canonical(*p)
		}
	}
	opts.ProgramDirs = canonicalAll(opts.ProgramDirs)
	opts.Claim = canonicalAll(opts.Claim)
	opts.Also = canonicalAll(opts.Also)
	return opts
}

func canonicalAll(paths []string) []string {
	if paths == nil {
		return nil
	}
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = p
		if filepath.IsAbs(p) {
			out[i] = canonical(p)
		}
	}
	return out
}
