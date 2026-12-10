package station

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// A machine keeps each group of files it synchronizes in a folder of its
// own: its remote, its secret, its state and what it left. Memory's is the
// sync folder, as it always was; the workspace's is the workspace folder,
// which also keeps the root (design, step 8, item 2). Each state folder has
// its own lock, so a cycle of one group never waits for the other's.
type group int

const (
	// memoryGroup is the zero value: a Station is memory's unless told.
	memoryGroup group = iota
	workspaceGroup
)

// groupInfo is what a group is to this program (design, step 14c): every
// group but memory's has a root and runs the workspace engine.
type groupInfo struct {
	// name names the group for a person.
	name string
	// dir is the group's folder under the program's.
	dir string
	// class is the class of files the group is for.
	class ledger.Class
	// prefix is what a person types before a verb of the group.
	prefix string
	// rooted tells a group with a root.
	rooted bool
}

// groups are the groups this program knows, by their number.
var groups = [...]groupInfo{
	memoryGroup:    {name: "memory", dir: "sync", class: ledger.Memory, prefix: "ruki-station "},
	workspaceGroup: {name: "workspace", dir: "workspace", class: ledger.Workspace, prefix: "ruki-station workspace ", rooted: true},
}

func (s Station) info() groupInfo { return groups[s.group] }

// Workspace returns this machine's station for its workspace group.
func (s Station) Workspace() Station {
	s.group = workspaceGroup
	return s
}

// others returns this machine's stations for its other groups.
func (s Station) others() []Station {
	var out []Station
	for g := range groups {
		if group(g) != s.group {
			o := s
			o.group = group(g)
			out = append(out, o)
		}
	}
	return out
}

// rooted returns the station of the group with a root that a command named
// for one is about: the station's own group when it has a root, else the
// workspace's, as every such command meant before there were two.
func (s Station) rooted() Station {
	if s.info().rooted {
		return s
	}
	return s.Workspace()
}

// class is the class of files the group is for.
func (s Station) class() ledger.Class { return s.info().class }

// groupName names the group for a person.
func (s Station) groupName() string { return s.info().name }

func (s Station) rootPath() string { return filepath.Join(s.syncDir(), "root.json") }

// rootFormat is the version of root.json.
const rootFormat = 1

type rootRecord struct {
	Format int    `json:"format"`
	Root   string `json:"root"`
}

// ErrNoRoot reports a workspace group whose root is not recorded.
var ErrNoRoot = errors.New("station: this machine's workspace root is not recorded: run workspace request again, or workspace init on the machine that made the group, with the same remote and --root")

// Root returns the root this machine recorded for the group a command named
// for a group with a root is about (rooted).
func (s Station) Root() (string, error) {
	return readRoot(s.rooted().rootPath())
}

// readRoot reads the record of a workspace root at path.
func readRoot(path string) (string, error) {
	data, err := atomicfile.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", ErrNoRoot
	}
	if err != nil {
		return "", fmt.Errorf("station: %w", err)
	}
	var r rootRecord
	if err := json.Unmarshal(data, &r); err != nil || r.Format != rootFormat || !filepath.IsAbs(r.Root) {
		return "", fmt.Errorf("station: %s is not a workspace root this program knows how to read", path)
	}
	return r.Root, nil
}

// checkRoot tells whether root can be this machine's workspace root: a
// folder the workspace package takes as a root, with every folder above it
// (workspace.CheckRoot), that neither holds nor lies in this program's
// folder, a Claude Code folder of this user (~/.claude, ~/.claude-<name>,
// whose files memory's group keeps), or a folder remote, given among
// others (design, step 8, revision item 3). It returns the root cleaned.
func (s Station) checkRoot(root string, others ...string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("station: the workspace root must be an absolute path, got %q", root)
	}
	root = filepath.Clean(root)
	if err := workspace.CheckRoot(root); err != nil {
		return "", fmt.Errorf("station: %w", err)
	}
	for _, other := range s.ownFolders(others...) {
		if other != "" && overlaps(root, other) {
			return "", fmt.Errorf("station: the workspace root %s and %s hold one another: the root must hold neither this program's folder, nor Claude Code's, nor a remote", root, other)
		}
	}
	return root, nil
}

// ownFolders returns the folders a workspace root holds none of, nor lies
// in, and a restore never writes into: this program's folder, the Claude
// Code folders of this user whose files memory's group keeps, and others
// (the folder remotes).
func (s Station) ownFolders(others ...string) []string {
	own := append([]string{s.Home}, others...)
	// The folders memory's group really keeps, where profiles lead to them:
	// found by the independent review of step 8b, a root holding the folder
	// a profile's projects junction leads to was taken.
	if profiles, err := claudestate.Profiles(s.UserHome); err == nil {
		own = append(own, claudestate.ProjectsDirs(profiles)...)
	}
	if entries, err := os.ReadDir(s.UserHome); err == nil {
		for _, e := range entries {
			if name := e.Name(); name == ".claude" || strings.HasPrefix(name, ".claude-") {
				own = append(own, filepath.Join(s.UserHome, name))
			}
		}
	}
	return own
}

// overlaps tells whether one of two folders is, or holds, the other.
func overlaps(a, b string) bool { return holds(a, b) || holds(b, a) }

// holds tells whether the folder a is b or holds it: by where each finally
// leads, junctions, links, short names and substituted drives followed
// (found by the independent review of step 8b: links were followed on
// POSIX only); by identity walking up from b as named, so that a share
// reached by another drive's letter is one; else by their paths, with case
// folded where the system folds it. Found by the independent review of step
// 8's design: paths alone took a remote reached by another spelling for
// another folder.
func holds(a, b string) bool {
	fa, fb := finalPath(a), finalPath(b)
	if within(fb, fa) {
		return true
	}
	if ai, err := os.Stat(a); err == nil {
		for _, start := range []string{b, fb} {
			for dir := start; ; dir = filepath.Dir(dir) {
				if di, err := os.Stat(dir); err == nil && os.SameFile(ai, di) {
					return true
				}
				if filepath.Dir(dir) == dir {
					break
				}
			}
		}
	}
	return within(filepath.Clean(b), filepath.Clean(a))
}

// finalPath returns where path finally leads, where it exists; else path
// cleaned.
func finalPath(path string) string {
	if r, err := claudestate.RealPath(path); err == nil {
		return r
	}
	return filepath.Clean(path)
}

// within tells whether path is dir or lies below it.
func within(path, dir string) bool {
	if runtime.GOOS != "linux" {
		path, dir = strings.ToLower(path), strings.ToLower(dir)
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// sharesRemote tells whether two records name remotes that are one, or one
// within the other: two groups never share a remote (design, step 8, item
// 4).
func (c config) sharesRemote(o config) bool {
	switch {
	case c.Folder != "" && o.Folder != "":
		return overlaps(c.Folder, o.Folder)
	case c.S3 != nil && o.S3 != nil:
		if endpoint(c.S3.Endpoint) != endpoint(o.S3.Endpoint) || c.S3.Bucket != o.S3.Bucket {
			return false
		}
		return strings.HasPrefix(c.S3.Prefix, o.S3.Prefix) || strings.HasPrefix(o.S3.Prefix, c.S3.Prefix)
	}
	return false
}

// endpoint returns an endpoint as one compares it: scheme and host in lower
// case, the scheme's own port left out, no final slash.
func endpoint(e string) string {
	u, err := url.Parse(e)
	if err != nil {
		return strings.ToLower(strings.TrimRight(e, "/"))
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	scheme := strings.ToLower(u.Scheme)
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host + strings.TrimRight(u.EscapedPath(), "/")
}
