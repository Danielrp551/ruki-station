package repos

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Here is what a path of another machine's record is on this one.
type Here int

const (
	// Free is nothing at the path: a clone may be made there.
	Free Here = iota
	// Same is a repository of the same remote.
	Same
	// Else is something else: a repository of another remote, a folder
	// that is not one, a file, a link, a name that differs by case.
	Else
	// Fenced is a path below a folder this machine keeps out, or through a
	// link: never cloned to.
	Fenced
	// Unsure is what cannot be told now.
	Unsure
)

// Seen is what was found at a path.
type Seen struct {
	Here Here
	// Why says it, for all but Free and Same.
	Why string
	// Missing is the first folder on the way that is not there, "" when
	// the folder that holds the path is.
	Missing string
	// unclonable says why no clone may be made at the path, free as it may
	// be by the rules.
	unclonable string
}

// Looker looks at the paths another machine's record names, below this
// machine's root, as the workspace's writer reaches them: every folder on
// the way as the disk names it, never through a link or a junction, each a
// folder this machine keeps or a repository (one nested in another is
// cloned in it), by its name and by what it holds (84, S4).
type Looker struct {
	Root  string
	Rules workspace.Rules
	Git   Git
	// base is a test's server in GitHub's place.
	base string
}

// Look says what is at p here; want is the remote the record names there.
// A path free by the rules, but of a name no clone may have, is fenced: a
// repository already there is said as it is, so that the turn, which knows
// it by the last scan, and repos, which looks, say one thing (found by the
// independent review of 16a, F4).
func (l Looker) Look(ctx context.Context, p string, want Remote) Seen {
	seen := l.look(ctx, p, want)
	if seen.Here == Free && seen.unclonable != "" {
		return Seen{Here: Fenced, Why: seen.unclonable}
	}
	return seen
}

// look is Look by the rules alone: what a scan, and what is gone, go by.
func (l Looker) look(ctx context.Context, p string, want Remote) Seen {
	if err := checkPath(p); err != nil {
		return Seen{Here: Fenced, Why: err.Error()}
	}
	if why := l.Rules.Path(p); why != workspace.Kept {
		return Seen{Here: Fenced, Why: fmt.Sprintf("it is below what this machine keeps out (%v)", why)}
	}
	// The folder itself is judged as a folder, not as a file: a record that
	// names x/.git, x/node_modules or x/.claude would make a repository of
	// another's content where git, a tool or Claude Code reads it as x's
	// own (found by the independent review of 16a, A1).
	if why := l.Rules.Folder(p, nil, nil); why != workspace.Kept {
		return Seen{Here: Fenced, Why: fmt.Sprintf("its folder's name is one this machine keeps out (%v)", why)}
	}
	unclonable := ""
	if name := toolFolder(p); name != "" {
		unclonable = fmt.Sprintf("%s is a name a tool or the system may read as the folder that holds it, or run from it: such a repository is cloned by hand only", name)
	}
	free := func(s Seen) Seen {
		s.unclonable = unclonable
		return s
	}
	names := strings.Split(p, "/")
	dir := ""
	for i, name := range names {
		last := i == len(names)-1
		full := filepath.Join(l.Root, filepath.FromSlash(dir))
		des, err := os.ReadDir(full)
		if err != nil {
			return Seen{Here: Unsure, Why: fmt.Sprintf("%s could not be listed: %v", shown(dir), err)}
		}
		var found []fs.DirEntry
		for _, d := range des {
			if workspace.Fold(d.Name()) == workspace.Fold(name) {
				found = append(found, d)
			}
		}
		next := join(dir, name)
		switch {
		case len(found) == 0 && last:
			return free(Seen{Here: Free})
		case len(found) == 0:
			return free(Seen{Here: Free, Missing: next})
		case len(found) > 1:
			return Seen{Here: Else, Why: fmt.Sprintf("%s is there by several names that are one to Windows or macOS", next)}
		case found[0].Name() != name:
			return Seen{Here: Else, Why: fmt.Sprintf("%s is there by another name, %s", next, join(dir, found[0].Name()))}
		case found[0].Type() != fs.ModeDir:
			if found[0].Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
				if last {
					return Seen{Here: Else, Why: "a link or a junction is there"}
				}
				return Seen{Here: Fenced, Why: fmt.Sprintf("%s is a link or a junction, never followed", next)}
			}
			return Seen{Here: Else, Why: fmt.Sprintf("%s is a file here", next)}
		}
		if last {
			return free(l.at(ctx, next, want))
		}
		// A folder on the way: one this machine keeps, or a repository
		// that holds the one named.
		sub := filepath.Join(l.Root, filepath.FromSlash(next))
		inner, err := os.ReadDir(sub)
		if err != nil {
			return Seen{Here: Unsure, Why: fmt.Sprintf("%s could not be listed: %v", next, err)}
		}
		entries := make([]workspace.Entry, 0, len(inner))
		for _, d := range inner {
			entries = append(entries, workspace.Entry{Name: d.Name(), Dir: d.IsDir()})
		}
		switch why := l.Rules.Folder(next, entries, func(n string) ([]byte, error) { return readHead(filepath.Join(sub, n)) }); why {
		case workspace.Kept:
		case workspace.Repository:
			if !hasGitFolder(inner) {
				return Seen{Here: Fenced, Why: fmt.Sprintf("%s is a repository's worktree, or not git's", next)}
			}
			// .github is a clone's name only where no repository holds it:
			// inside one it is read as that one's (an assistant's
			// instructions among it), found by the independent review of
			// 16a, F3.
			if rest := names[i+1:]; unclonable == "" && slices.ContainsFunc(rest, func(n string) bool { return workspace.Fold(n) == workspace.Fold(".github") }) {
				unclonable = fmt.Sprintf(".github is inside %s, a repository, which would read it as its own: such a repository is cloned by hand only", next)
			}
		default:
			return Seen{Here: Fenced, Why: fmt.Sprintf("%s is %v on this machine", next, why)}
		}
		dir = next
	}
	return Seen{Here: Unsure, Why: "the path has no name"}
}

// at says what the folder at rel is: a repository of want, of another
// remote, or not one.
func (l Looker) at(ctx context.Context, rel string, want Remote) Seen {
	full := filepath.Join(l.Root, filepath.FromSlash(rel))
	des, err := os.ReadDir(full)
	if err != nil {
		return Seen{Here: Unsure, Why: fmt.Sprintf("%s could not be listed: %v", rel, err)}
	}
	if len(des) == 0 {
		return Seen{Here: Else, Why: "an empty folder is there"}
	}
	git := false
	for _, d := range des {
		git = git || workspace.Fold(d.Name()) == workspace.Fold(".git")
	}
	if !git {
		return Seen{Here: Else, Why: "a folder that is not a repository is there"}
	}
	res, err := l.Git.Run(ctx, full, gitQuick, "config", "-z", "--list")
	if err != nil || res.Code != 0 {
		return Seen{Here: Unsure, Why: "the repository there does not read"}
	}
	url, _, _ := parseConfig(res.Out).remote(l.base)
	if url == "" {
		return Seen{Here: Else, Why: "a repository with no remote on GitHub is there"}
	}
	if r, err := ParseURL(url); err != nil || r.Key() != want.Key() {
		return Seen{Here: Else, Why: "a repository of another remote is there"}
	}
	return Seen{Here: Same}
}

// dotAllowed are the names beginning with a dot that a clone may have, or
// be below: a repository named .github is GitHub's own convention, and
// nothing on a machine runs what it holds. Any other name that begins with a
// dot may be what a tool reads as its parent's configuration (.cargo,
// .mvn, .vscode, .husky, .config...), and a list of them would never be whole
// (found by the independent review of 16a, R2).
var dotAllowed = map[string]bool{workspace.Fold(".github"): true}

// otherVCS are folders of version control systems that do not begin with a
// dot, and folders a tool runs a program from in the folder that holds them:
// a clone at <project>/venv would be the project's Python, at vendor its
// dependencies (found by the independent review of 16a, F2).
var otherVCS = func() map[string]bool {
	m := map[string]bool{}
	for _, n := range []string{"_darcs", "CVS", "RCS", "SCCS", "vendor", "venv", "env", "virtualenv", "gradle"} {
		m[workspace.Fold(n)] = true
	}
	return m
}()

// toolFolder returns the first name of p that a clone may not have nor be
// below, "" for none: one that begins with a dot but those allowed, another
// system's folder, and the workspace's own names (its ignore file and root
// marker, R4).
func toolFolder(p string) string {
	for _, n := range strings.Split(p, "/") {
		key := workspace.Fold(n)
		switch {
		case workspace.IsIgnoreFile(n), key == workspace.Fold(workspace.RootMarker), otherVCS[key]:
			return n
		case strings.HasPrefix(n, ".") && !dotAllowed[key]:
			return n
		}
	}
	return ""
}

func join(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}
