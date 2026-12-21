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
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// A machine keeps each group of files it synchronizes in a folder of its
// own: its remote, its secret, its state and what it left. Memory's is the
// sync folder, as it always was; the workspace's is the workspace folder,
// which also keeps the root's record (design, step 8, item 2); the config
// group's is the config folder, which also holds its root (design 28). Each
// state folder has its own lock, so a cycle of one group never waits for
// another's.
type group int

const (
	// memoryGroup is the zero value: a Station is memory's unless told.
	memoryGroup group = iota
	workspaceGroup
	configGroup
	talkGroup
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
	// fixed tells a group whose root is fixed, in its own folder, never
	// named: its files are this program's own declarations (design 28,
	// R7).
	fixed bool
}

// groups are the groups this program knows, by their number.
var groups = [...]groupInfo{
	memoryGroup:    {name: "memory", dir: "sync", class: ledger.Memory, prefix: "ruki-station "},
	workspaceGroup: {name: "workspace", dir: "workspace", class: ledger.Workspace, prefix: "ruki-station workspace ", rooted: true},
	configGroup:    {name: "config", dir: "config", class: ledger.Config, prefix: "ruki-station config ", rooted: true, fixed: true},
	talkGroup:      {name: "conversations", dir: "talk", class: ledger.Talk, prefix: "ruki-station conversations ", rooted: true, fixed: true},
}

func (s Station) info() groupInfo { return groups[s.group] }

// Workspace returns this machine's station for its workspace group.
func (s Station) Workspace() Station {
	s.group = workspaceGroup
	return s
}

// Config returns this machine's station for its config group.
func (s Station) Config() Station {
	s.group = configGroup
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

// fixedRoot is where a group whose root is fixed keeps it: in its own folder
// (design 28).
func (s Station) fixedRoot() string { return filepath.Join(s.syncDir(), "root") }

// rootFor returns the root a group is set up with: root as named, for a
// group that names one; for one whose root is fixed, that root, made when
// missing, and no other. made is the folder it made, for unmake to take away
// when the root's checks refuse it: found by the independent review of step
// 14c3, a refused root was left where it was made, as in another group's
// root that the group's folder led into.
func (s Station) rootFor(root string) (_, made string, _ error) {
	if !s.info().fixed {
		return root, "", nil
	}
	if !filepath.IsAbs(s.Home) {
		return "", "", fmt.Errorf("station: this program's folder %s is not an absolute path", s.Home)
	}
	if root != "" && filepath.Clean(root) != s.fixedRoot() {
		return "", "", fmt.Errorf("station: the %s group's root is %s, never named", s.groupName(), s.fixedRoot())
	}
	if _, err := os.Lstat(s.fixedRoot()); errors.Is(err, fs.ErrNotExist) {
		made = s.fixedRoot()
	}
	if err := os.MkdirAll(s.fixedRoot(), 0o700); err != nil {
		return "", "", fmt.Errorf("station: the %s root %s cannot be made: %w", s.groupName(), s.fixedRoot(), err)
	}
	return s.fixedRoot(), made, nil
}

// unmake takes away the folder rootFor made, when it is still an empty
// folder: never a file or a link put there since.
func unmake(made string) {
	if made == "" {
		return
	}
	if fi, err := os.Lstat(made); err == nil && fi.IsDir() {
		_ = os.Remove(made)
	}
}

// unmakeUnlessSetUp takes away the folder rootFor made for an init or a
// request that failed, unless the group is set up all the same (a state made
// meanwhile keeps the record of the remote, and the root is then the
// group's). A group not set up, or whose record does not read, or whose leave
// stopped midway, is not the root's owner: the folder goes. Found in the
// first real run of the config group (14c5): a request the bucket refused
// left the root it had made.
func (s Station) unmakeUnlessSetUp(made string) {
	if made == "" {
		return
	}
	if _, err := s.recorded(); err != nil {
		unmake(made)
	}
}

// isFixedRoot tells whether root is this group's fixed root: by its path,
// or as one folder, however this program's folder is spelled now (found by
// the independent review of step 14c3: an 8.3 or a case spelling of it lost
// the root's exemption, and every cycle was refused).
func (s Station) isFixedRoot(root string) bool {
	if !s.info().fixed {
		return false
	}
	if root == s.fixedRoot() {
		return true
	}
	a, err := os.Stat(root)
	if err != nil {
		return false
	}
	b, err := os.Stat(s.fixedRoot())
	return err == nil && os.SameFile(a, b)
}

// rootFormat is the version of root.json.
const rootFormat = 1

type rootRecord struct {
	Format int    `json:"format"`
	Root   string `json:"root"`
}

// ErrNoRoot reports a group with a root whose root is not recorded; for a
// group but the workspace's, it is said in that group's words (noRoot).
var ErrNoRoot = errors.New("station: this machine's workspace root is not recorded: run workspace request again, or workspace init on the machine that made the group, with the same remote and --root")

// noRoot is ErrNoRoot in the words of a group whose root is fixed.
type noRoot struct{ g groupInfo }

func (e noRoot) Error() string {
	return fmt.Sprintf("station: this machine's %s root is not recorded: run %srequest again, or %sinit on the machine that made the group, with the same remote", e.g.name, e.g.prefix, e.g.prefix)
}

func (noRoot) Is(target error) bool { return target == ErrNoRoot }

// Root returns the root this machine recorded for the group a command named
// for a group with a root is about (rooted).
func (s Station) Root() (string, error) {
	r := s.rooted()
	return r.readRoot(r.rootPath())
}

// readRoot reads the record of this group's root at path: its own, or the
// one a leave moved aside.
func (s Station) readRoot(path string) (string, error) {
	data, err := atomicfile.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if s.info().fixed {
			return "", noRoot{s.info()}
		}
		return "", ErrNoRoot
	}
	if err != nil {
		return "", fmt.Errorf("station: %w", err)
	}
	var r rootRecord
	if err := json.Unmarshal(data, &r); err != nil || r.Format != rootFormat || !filepath.IsAbs(r.Root) {
		return "", fmt.Errorf("station: %s is not a %s root this program knows how to read", path, s.groupName())
	}
	return r.Root, nil
}

// checkRoot tells whether root can be this machine's workspace root: a
// folder the workspace package takes as a root, with every folder above it
// (workspace.CheckRoot), that neither holds nor lies in this program's
// folder, a Claude Code folder of this user (~/.claude, ~/.claude-<name>,
// whose files memory's group keeps), or a folder remote, given among
// others (design, step 8, revision item 3). It returns the root cleaned.
//
// A group whose root is fixed has it in this program's folder: for that
// very root alone, the overlap with the program's folder is allowed, and
// the folders of the program's other groups are kept clear of instead
// (design 28, R7). Another group's root is never held nor in it.
func (s Station) checkRoot(root string, others ...string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("station: the %s root must be an absolute path, got %q", s.groupName(), root)
	}
	root = filepath.Clean(root)
	if err := workspace.CheckRoot(root); err != nil {
		return "", fmt.Errorf("station: %w", err)
	}
	own := s.ownFolders(others...)
	if s.isFixedRoot(root) {
		own = slices.DeleteFunc(own, func(f string) bool { return f == s.Home })
		own = append(own, s.identityPath(), s.stateDir())
		for _, o := range s.others() {
			own = append(own, o.syncDir())
		}
	}
	for _, o := range s.others() {
		if !o.info().rooted {
			continue
		}
		if r, err := o.readRoot(o.rootPath()); err == nil {
			own = append(own, r)
		}
	}
	for _, other := range own {
		if other != "" && overlaps(root, other) {
			return "", fmt.Errorf("station: the %s root %s and %s hold one another: the root must hold neither this program's folder, nor Claude Code's, nor a remote", s.groupName(), root, other)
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
