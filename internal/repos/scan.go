package repos

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Scanner finds the repositories below a workspace root, the nested ones
// too (84, S2): the workspace's own scan stops at the outermost.
type Scanner struct {
	// Root is the workspace root, an absolute path; Rules, its ignore file's.
	Root  string
	Rules workspace.Rules
	Git   Git
	// Until is when the scan stops: what it did not reach by then makes it
	// incomplete, and nothing below is taken for gone.
	Until time.Time
	// base is a test's server in GitHub's place.
	base string
}

// Scanned is what a scan found.
type Scanned struct {
	// Repos are the repositories, each as a record names it, made by the
	// owner (the caller knows which this program made).
	Repos []Repo
	// Complete tells that the scan went to its end: only then is a
	// repository not found taken for gone (84, S2).
	Complete bool
	// Unreached are the folders it did not enter: links and junctions,
	// which are never followed, and folders that could not be listed. A
	// repository known below one is not taken for gone.
	Unreached []string
	// Left are the repositories left out, and why: a .git with no commit,
	// or that does not read.
	Left []string
	// Problems are what could not be read.
	Problems []string
}

// Per run of git: a status of a large tree took 17 s (84, U1).
const (
	gitQuick = time.Minute
	gitSlow  = 3 * time.Minute
)

// markerSize is how much of a marker file is read to judge a folder.
const markerSize = 4 << 10

// Scan walks the root, never through a link or a junction, leaving out
// what the workspace's rules leave out but repositories: the folders a tool
// made (node_modules, .terraform, virtual environments), secrets, a
// machine's own (.claude, with the agents' worktrees in it), what the
// ignore file ignores. A folder whose .git is a file (a worktree, Codex's
// among them, or a submodule), another kind of repository, or a bare one is
// left out with what it holds.
func (s Scanner) Scan(ctx context.Context) (Scanned, error) {
	out := Scanned{Complete: true}
	// Every git run of the scan ends with it: its time is a bound, and a git
	// run it ends cuts the scan (found by the independent review of 16a,
	// B-F5: each had a minute or three of its own).
	parent := ctx
	if !s.Until.IsZero() {
		var stop context.CancelFunc
		ctx, stop = context.WithDeadline(ctx, s.Until)
		defer stop()
	}
	cut := func() bool { return ctx.Err() != nil && parent.Err() == nil }
	folds := map[string]bool{}
	info, err := os.Lstat(s.Root)
	if err != nil || !info.IsDir() {
		return out, fmt.Errorf("repos: the root %s is not a folder here", s.Root)
	}
	type folder struct {
		rel  string
		repo bool // a repository's own folder: its .git is not entered
	}
	stack := []folder{{rel: ""}}
	for len(stack) > 0 {
		if err := parent.Err(); err != nil {
			return out, err
		}
		if cut() {
			out.Complete = false
			break
		}
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if f.rel != "" && cut() {
			out.Complete = false
			break
		}
		full := filepath.Join(s.Root, filepath.FromSlash(f.rel))
		des, err := os.ReadDir(full)
		if err != nil {
			if f.rel == "" {
				return out, fmt.Errorf("repos: the root %s cannot be listed: %w", s.Root, err)
			}
			out.Unreached = append(out.Unreached, f.rel)
			out.Problems = append(out.Problems, fmt.Sprintf("%s could not be listed: %v", f.rel, err))
			continue
		}
		if f.rel != "" {
			entries := make([]workspace.Entry, 0, len(des))
			for _, d := range des {
				entries = append(entries, workspace.Entry{Name: d.Name(), Dir: d.IsDir()})
			}
			why := s.Rules.Folder(f.rel, entries, func(name string) ([]byte, error) {
				return readHead(filepath.Join(full, name))
			})
			switch why {
			case workspace.Kept:
			case workspace.Repository:
				if !hasGitFolder(des) {
					continue // a worktree, a submodule, another kind, or a bare one
				}
				r, left, problem := s.inspect(ctx, f.rel, full)
				if cut() {
					out.Complete = false
					break
				}
				if problem != "" {
					out.Problems = append(out.Problems, problem)
				}
				switch {
				case left != "":
					out.Left = append(out.Left, f.rel+": "+left)
				case checkPath(f.rel) != nil:
					// The record's own check, here: one entry it refuses would
					// keep the whole record from being written (found by the
					// independent review of 16a, B-F4).
					out.Problems = append(out.Problems, fmt.Sprintf("%s is left out of the record: %v", f.rel, checkPath(f.rel)))
				case folds[workspace.Fold(f.rel)]:
					out.Problems = append(out.Problems, fmt.Sprintf("%s is left out of the record: another repository's path is one with it to Windows or macOS", f.rel))
				default:
					// What could not be read of it is said, and the rest kept:
					// a repository there is not taken for gone (B-F2).
					folds[workspace.Fold(f.rel)] = true
					out.Repos = append(out.Repos, r)
				}
				f.repo = true
			default:
				continue
			}
		}
		// Children in reverse, so that the stack takes them in order.
		slices.SortFunc(des, func(a, b fs.DirEntry) int { return strings.Compare(b.Name(), a.Name()) })
		for _, d := range des {
			rel := d.Name()
			if f.rel != "" {
				rel = f.rel + "/" + d.Name()
			}
			if d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
				out.Unreached = append(out.Unreached, rel) // never followed
				continue
			}
			if d.Type() != fs.ModeDir {
				continue
			}
			if f.repo && workspace.Fold(d.Name()) == workspace.Fold(".git") {
				continue
			}
			if strings.HasSuffix(workspace.Fold(d.Name()), workspace.Fold(StagingSuffix)) {
				continue // a clone being made, or one a power cut left
			}
			if workspace.CheckPath(rel) != nil {
				continue // no machine holds it as it is: nothing there can be cloned to its place
			}
			stack = append(stack, folder{rel: rel})
		}
	}
	slices.SortFunc(out.Repos, func(a, b Repo) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// shown names a folder below the root for a person.
func shown(rel string) string {
	if rel == "" {
		return "the root"
	}
	return rel
}

// hasGitFolder tells whether a folder's .git is a folder: a repository of
// its own, not a worktree's or a submodule's pointer to another.
func hasGitFolder(des []fs.DirEntry) bool {
	for _, d := range des {
		if workspace.Fold(d.Name()) == workspace.Fold(".git") {
			return d.Type() == fs.ModeDir
		}
	}
	return false
}

func readHead(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, markerSize))
}

// agentBranches are the branches agents make, left out of what is not
// pushed: Claude Code's worktrees (claude/, worktree-agent-, agent-<hex>)
// and Codex's (codex/). 82 counted 315 such branches in one repository.
var agentBranches = func() []string {
	hex8 := strings.Repeat("[0-9a-f]", 8)
	var out []string
	for _, p := range []string{"claude/*", "codex/*", "worktree-agent-*", "agent-" + hex8 + "*"} {
		out = append(out, "--exclude="+p, "--exclude=*/"+p)
	}
	return out
}()

// inspect reads what the record says of the repository at rel: only local
// git, nothing that takes a lock (GIT_OPTIONAL_LOCKS=0), nothing that writes.
// left says why it is left out; problem, what could not be read of one that
// is not.
func (s Scanner) inspect(ctx context.Context, rel, full string) (r Repo, left, problem string) {
	git := func(timeout time.Duration, args ...string) (Result, error) {
		return s.Git.Run(ctx, full, timeout, args...)
	}
	top, err := git(gitQuick, "rev-parse", "--show-toplevel")
	if err != nil || top.Code != 0 {
		return r, "its .git does not read", ""
	}
	if !sameFolder(strings.TrimSpace(string(top.Out)), full) {
		return r, "git takes it for a folder of another repository", ""
	}
	if head, err := git(gitQuick, "rev-parse", "-q", "--verify", "HEAD^{commit}"); err != nil || head.Code != 0 {
		return r, "it has no commit", ""
	}
	r = Repo{Path: rel, By: ByOwner}
	var problems []string
	note := func(what string, err error, res Result) {
		why := strings.TrimSpace(string(res.Err))
		if err != nil {
			why = err.Error()
		}
		problems = append(problems, fmt.Sprintf("%s: %s could not be read: %s", rel, what, firstLine(why)))
	}
	// A partial clone, or one whose configuration does not read, is sized by
	// nothing that may need an object it lacks: on a git older than its
	// security releases of 2024-05, GIT_NO_LAZY_FETCH is not honored, and
	// ls-tree -l would fetch into the owner's .git (found by the independent
	// review of 16a, R5).
	partial := true
	if cfg, err := git(gitQuick, "config", "--local", "-z", "--list"); err != nil || cfg.Code > 1 {
		note("its configuration", err, cfg)
		r.Remote = RemoteOther // not known: never cloned elsewhere by what this scan did not read
	} else {
		c := parseConfig(cfg.Out)
		r.URL, r.Remote, r.NoPush = c.remote(s.base)
		r.Name, r.Email = clip(c.userName), clip(c.userEmail)
		partial = c.partial
	}
	if res, err := git(gitQuick, "count-objects", "-v"); err != nil || res.Code != 0 {
		note("the size of its .git", err, res)
	} else {
		r.Git = objectsSize(res.Out)
	}
	if partial {
		problems = append(problems, rel+": the size of what it checks out is not known: it is a partial clone, whose objects are not all here")
	} else if res, err := git(gitSlow, "ls-tree", "-r", "-l", "-z", "HEAD"); err != nil || res.Code != 0 {
		note("the size of what is checked out", err, res)
	} else {
		r.Tree = treeSize(res.Out)
	}
	if res, err := git(gitQuick, "ls-files", "-z", "--", ":(attr:filter=lfs)"); err == nil && res.Code == 0 {
		r.LFS = len(res.Out) > 0
	}
	// HEAD too: commits on a detached HEAD are on no branch, and on no remote.
	args := slices.Concat([]string{"rev-list", "--count", "HEAD"}, agentBranches, []string{"--branches", "--not", "--remotes"})
	if res, err := git(gitSlow, args...); err != nil || res.Code != 0 {
		note("the commits on no remote", err, res)
	} else {
		r.Commits = count(res.Out)
	}
	if res, err := git(gitQuick, "rev-parse", "-q", "--verify", "refs/stash"); err == nil && res.Code == 0 {
		if res, err := git(gitQuick, "rev-list", "--walk-reflogs", "--count", "refs/stash"); err != nil || res.Code != 0 {
			note("its stashes", err, res)
		} else {
			r.Stashes = count(res.Out)
		}
	}
	// A status compares with HEAD's trees, which a partial clone may lack.
	if partial {
		problems = append(problems, rel+": whether its files changed is not known: it is a partial clone")
	} else if res, err := git(gitSlow, "status", "--porcelain", "-z", "--untracked-files=no", "--ignore-submodules=all"); err != nil || res.Code != 0 {
		note("whether files changed", err, res)
	} else {
		r.Changed = len(res.Out) > 0
	}
	return r, "", strings.Join(problems, "; ")
}

// sameFolder tells whether two paths are one folder here.
func sameFolder(a, b string) bool {
	ia, errA := os.Stat(filepath.FromSlash(a))
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// clip keeps a configuration value a record may hold, "" for one it may not.
func clip(s string) string {
	if !plainText(s) {
		return ""
	}
	return s
}

func count(out []byte) int {
	n, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || n < 0 {
		return 0
	}
	return min(n, maxCount)
}

// objectsSize is what count-objects -v says the objects hold, loose, packed
// and garbage, in bytes.
func objectsSize(out []byte) int64 {
	var kib int64
	for line := range strings.SplitSeq(string(out), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ": ")
		if !ok || (key != "size" && key != "size-pack" && key != "size-garbage") {
			continue
		}
		if n, err := strconv.ParseInt(value, 10, 64); err == nil && n > 0 {
			kib += n
		}
	}
	return min(kib<<10, maxSize)
}

// treeSize sums the blobs of ls-tree -r -l -z: "<mode> <type> <object>
// <size>\t<path>".
func treeSize(out []byte) int64 {
	var n int64
	for entry := range bytes.SplitSeq(out, []byte{0}) {
		head, _, ok := bytes.Cut(entry, []byte{'\t'})
		if !ok {
			continue
		}
		fields := strings.Fields(string(head))
		if len(fields) != 4 || fields[1] != "blob" {
			continue
		}
		if size, err := strconv.ParseInt(fields[3], 10, 64); err == nil && size > 0 {
			n += size
		}
	}
	return min(n, maxSize)
}

// config is what a repository's own configuration says that a record keeps.
type config struct {
	urls, pushurls      map[string]string
	order               []string
	userName, userEmail string
	// partial tells a partial clone: a promisor remote, or the extension
	// that marks one.
	partial bool
}

// parseConfig reads config --list -z: "key\nvalue" entries ended by NUL.
func parseConfig(out []byte) config {
	c := config{urls: map[string]string{}, pushurls: map[string]string{}}
	for entry := range bytes.SplitSeq(out, []byte{0}) {
		key, value, _ := strings.Cut(string(entry), "\n")
		lower := strings.ToLower(key)
		switch {
		case lower == "user.name":
			c.userName = value
		case lower == "user.email":
			c.userEmail = value
		case lower == "extensions.partialclone" && value != "":
			c.partial = true
		case strings.HasPrefix(lower, "remote.") && strings.HasSuffix(lower, ".promisor") && strings.EqualFold(value, "true"):
			c.partial = true
		case strings.HasPrefix(lower, "remote.") && strings.HasSuffix(lower, ".url"):
			name := key[len("remote.") : len(key)-len(".url")]
			if _, ok := c.urls[name]; !ok {
				c.urls[name] = value
				c.order = append(c.order, name)
			}
		case strings.HasPrefix(lower, "remote.") && strings.HasSuffix(lower, ".pushurl"):
			name := key[len("remote.") : len(key)-len(".pushurl")]
			if _, ok := c.pushurls[name]; !ok {
				c.pushurls[name] = value
			}
		}
	}
	return c
}

// remote is the remote a record names: origin's fetch URL, or the only
// remote's (84, S3: the fetch URL only, never the push URL). A pushurl that
// turns pushing off is kept as that.
func (c config) remote(base string) (url, why string, noPush bool) {
	name := ""
	switch {
	case c.urls["origin"] != "":
		name = "origin"
	case len(c.order) == 1:
		name = c.order[0]
	case len(c.order) == 0:
		return "", RemoteNone, false
	default:
		return "", RemoteOther, false
	}
	r, ok := fromConfigVia(c.urls[name], base)
	if !ok {
		return "", RemoteOther, false
	}
	return r.URL(), "", pushOff(c.pushurls[name])
}
