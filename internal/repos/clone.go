package repos

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// StagingSuffix ends the name of the folder a clone is made in, beside its
// place (84, S5).
const StagingSuffix = ".ruki-clone"

// stagingMark is the file in a staging folder that says it is this
// program's: a folder is taken away only when it holds the mark with the
// token its state named. Its name is one the workspace leaves out as a file
// being written (".tmp-"), so a cycle never publishes it.
const stagingMark = ".tmp-ruki-clone"

// stagingRepo is the folder in a staging folder that git clones into: git
// clones only into an empty folder, and the mark is there first.
const stagingRepo = "repo"

// Cloner clones a repository into a folder that is free below the root.
type Cloner struct {
	Looker
	// Floor is what must stay free on the root's disk; Free says what is.
	Floor uint64
	Free  func(path string) (uint64, error)
	// Note remembers a staging folder before it is made, and Forget once
	// it is gone: only a folder so named is ever taken away.
	Note, Forget func(Staging) error
	// base is a test's server, in GitHub's place: no record reaches it.
	base string
	// watch is how often the floor is looked at while a clone runs.
	watch time.Duration
	// placing, when set, runs once a clone is ready, before it is put in
	// place: a test's way to put something at its path meanwhile.
	placing func()
}

// Outcome is what a clone did.
type Outcome struct {
	// Done tells it is in place; Already, that it was there before, made
	// by somebody else.
	Done, Already bool
	// Failure and Why say why not.
	Failure Failure
	Why     string
	// Short is how many bytes more the disk should have free, for FailDisk.
	Short uint64
	// LFS tells that its files kept by Git LFS are pointers.
	LFS  bool
	Took time.Duration
}

func failed(f Failure, format string, args ...any) Outcome {
	return Outcome{Failure: f, Why: fmt.Sprintf(format, args...)}
}

// need is what a clone of e takes of the disk: its .git and what is checked
// out, as the other machine counted them, and a margin (84, S6).
func need(e Repo) uint64 {
	n := uint64(max(e.Git, 0)) + uint64(max(e.Tree, 0)) //nolint:gosec // both are bounded and not negative
	return n + n/10 + 16<<20
}

// Clone clones e, of remote, read by account, into its path, which must be
// free: into a folder of this program's beside it, with its mark in it, the
// files flushed, the settings that travel set (D16-8), and then renamed into
// place only if the path is still free, never over anything (84, S5). A
// clone that fails leaves nothing but the folders made on the way, empty.
func (c Cloner) Clone(ctx context.Context, e Repo, remote Remote, account string, timeout time.Duration) (out Outcome) {
	began := time.Now()
	defer func() { out.Took = time.Since(began) }()
	// Stopped by a person anywhere (the settings, the last look, the
	// rename): stopped, never a failure of the repository's (found by the
	// independent review of 16a, N15).
	defer func() {
		if !out.Done && errors.Is(ctx.Err(), context.Canceled) {
			out = Outcome{Failure: FailStopped, Why: "it was stopped"}
		}
	}()
	if !IsLogin(account) {
		return failed(FailAccess, "no account is given that reads it")
	}
	seen := c.Look(ctx, e.Path, remote)
	switch seen.Here {
	case Free:
	case Same:
		return Outcome{Done: true, Already: true, Why: "it is here already"}
	case Unsure:
		return failed(FailOther, "%s", seen.Why)
	default:
		return failed(FailPath, "%s", seen.Why)
	}
	if o, out := c.floor(need(e), "the disk's floor keeps it out"); out {
		return o
	}
	parent := path.Dir(e.Path)
	if parent == "." {
		parent = ""
	}
	made, err := c.folders(parent, seen.Missing)
	if err != nil {
		return failed(FailPath, "%v", err)
	}
	undo := func() { c.unmake(made) }
	st := Staging{Path: e.Path + StagingSuffix, Token: token(), URL: remote.URL(), At: time.Now().Unix()}
	staging := filepath.Join(c.Root, filepath.FromSlash(st.Path))
	switch _, err := os.Lstat(staging); {
	case err == nil:
		undo()
		return failed(FailPath, "%s is there, and holds no clone of this program's under way: the clone is made once it is moved", st.Path)
	case !errors.Is(err, fs.ErrNotExist):
		undo()
		return failed(FailOther, "%s cannot be looked at: %v", st.Path, err)
	}
	if c.Note != nil {
		if err := c.Note(st); err != nil {
			undo()
			return failed(FailOther, "the folder to clone in could not be remembered: %v", err)
		}
	}
	defer func() {
		if !out.Done {
			_ = c.takeAway(st)
			undo()
		}
		// Forgotten once it is gone: one left is taken away by the next
		// Clean.
		if _, err := os.Lstat(staging); errors.Is(err, fs.ErrNotExist) && c.Forget != nil {
			_ = c.Forget(st)
		}
	}()
	if err := os.Mkdir(staging, 0o700); err != nil {
		return failed(FailPath, "%s could not be made: %v", st.Path, err)
	}
	if err := writeMark(staging, st); err != nil {
		return failed(FailOther, "%s: its mark could not be written: %v", st.Path, err)
	}
	repo := filepath.Join(staging, stagingRepo)
	if o := c.fetch(ctx, staging, remote.CloneURL(c.base, account), timeout); !o.Done {
		return o
	}
	// What the checkout writes, as the clone has it now, not as the record
	// said: the other machine's branch may be slimmer than the default one
	// (found by the independent review of 16a, A2).
	left := max(timeout-time.Since(began), time.Minute)
	if head, err := c.Git.Run(ctx, repo, gitQuick, "rev-parse", "-q", "--verify", "HEAD^{commit}"); err != nil || head.Code != 0 {
		return c.stopped(ctx, failed(FailOther, "its remote has no commit to check out yet"))
	}
	tree, err := c.Git.Run(ctx, repo, left, "ls-tree", "-r", "-l", "-z", "HEAD")
	if err != nil || tree.Code != 0 {
		return c.stopped(ctx, failed(FailOther, "what it checks out could not be sized: %s", firstLine(string(tree.Err))))
	}
	if o, out := c.floor(need(Repo{Tree: treeSize(tree.Out)}), "the disk's floor keeps its checkout out"); out {
		return o
	}
	res, short, err := c.watched(ctx, func(ctx context.Context) (Result, error) {
		return c.Git.Run(ctx, repo, max(timeout-time.Since(began), time.Minute), "read-tree", "--reset", "-u", "HEAD")
	})
	switch {
	case short > 0:
		return floorReached(short, "the disk reached its floor while its files were written")
	case err != nil || res.Code != 0:
		why := string(res.Err)
		if err != nil && why == "" {
			why = err.Error()
		}
		f := FailCheckout
		if res.TimedOut {
			f = FailTime
		}
		return c.stopped(ctx, failed(f, "its files could not be written here: %s", firstLine(why)))
	}
	// What it checked out may make its folder one this machine keeps out:
	// a pyvenv.cfg makes it a virtual environment, which tools run from
	// (found by the independent review of 16a, F2).
	if why := c.rootKept(repo, e.Path); why != "" {
		return failed(FailPath, "%s", why)
	}
	if err := c.settings(ctx, repo, e); err != nil {
		return failed(FailOther, "%v", err)
	}
	if err := flushTree(repo); err != nil {
		return failed(FailOther, "what was cloned could not be flushed to the disk: %v", err)
	}
	if c.placing != nil {
		c.placing()
	}
	// Still free, and still reached through plain folders this machine
	// keeps.
	if again := c.Look(ctx, e.Path, remote); again.Here != Free || again.Missing != "" {
		why := again.Why
		if why == "" {
			why = "something came at its path meanwhile"
		}
		return failed(FailPath, "%s", why)
	}
	target := filepath.Join(c.Root, filepath.FromSlash(e.Path))
	if err := renameNew(repo, target); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return failed(FailPath, "something came at its path meanwhile")
		}
		return failed(FailOther, "it could not be put in place: %v", err)
	}
	out = Outcome{Done: true, LFS: e.LFS}
	_ = syncFolder(filepath.Dir(target))
	if err := os.Remove(filepath.Join(staging, stagingMark)); err == nil {
		_ = os.Remove(staging)
	}
	return out
}

// fetch clones remote into the staging folder's repo, with no checkout: a
// checkout that fails is told apart from a download that does (84, S5). The
// disk's floor is looked at while it runs, and the clone ended when it is
// reached, whatever the other machine said of its size.
func (c Cloner) fetch(ctx context.Context, staging, url string, timeout time.Duration) Outcome {
	res, short, err := c.watched(ctx, func(ctx context.Context) (Result, error) {
		return c.Git.Run(ctx, staging, timeout, "clone", "--no-checkout", "--origin", "origin", "--", url, stagingRepo)
	})
	if short > 0 {
		return floorReached(short, "the disk reached its floor while it was cloned")
	}
	if err == nil && res.Code == 0 {
		return Outcome{Done: true}
	}
	why := strings.TrimSpace(string(res.Err))
	if err != nil && why == "" {
		why = err.Error()
	}
	return c.stopped(ctx, Outcome{Failure: classify(why, res.TimedOut), Why: lastLines(why)})
}

// stopped is out, or FailStopped when ctx was ended by a person (a Ctrl-C):
// a clone stopped so says nothing of the repository (found by the
// independent review of 16a, C3: one was said as a path this system
// refuses).
func (c Cloner) stopped(ctx context.Context, out Outcome) Outcome {
	if errors.Is(ctx.Err(), context.Canceled) {
		return Outcome{Failure: FailStopped, Why: "it was stopped"}
	}
	return out
}

// watched runs a git run that writes to the disk, looking at the disk's
// floor while it runs, and ending it when the floor is reached: short is
// then how many bytes more the disk should have free.
func (c Cloner) watched(ctx context.Context, run func(context.Context) (Result, error)) (Result, uint64, error) {
	watching, stop := context.WithCancel(ctx)
	defer stop()
	floor := make(chan uint64, 1)
	if c.Free != nil {
		every := c.watch
		if every == 0 {
			every = 2 * time.Second
		}
		go func() {
			tick := time.NewTicker(every)
			defer tick.Stop()
			for {
				select {
				case <-watching.Done():
					return
				case <-tick.C:
					// A disk that cannot be read is no disk to go on writing on.
					if short, err := c.short(0); short > 0 || err != nil {
						if err != nil {
							short = unreadable
						}
						floor <- short
						stop()
						return
					}
				}
			}
		}()
	}
	res, err := run(watching)
	stop()
	select {
	case short := <-floor:
		return res, short, err
	default:
	}
	return res, 0, err
}

// rootKept judges the clone's own folder, as it was checked out, by the
// workspace's rules, its .git aside: "" when it is a folder this machine
// keeps, or a repository by another of its markers; else why not.
func (c Cloner) rootKept(repo, p string) string {
	des, err := os.ReadDir(repo)
	if err != nil {
		return fmt.Sprintf("what was checked out cannot be listed: %v", err)
	}
	var entries []workspace.Entry
	for _, d := range des {
		if workspace.Fold(d.Name()) != workspace.Fold(".git") {
			entries = append(entries, workspace.Entry{Name: d.Name(), Dir: d.IsDir()})
		}
	}
	switch why := c.Rules.Folder(p, entries, func(n string) ([]byte, error) { return readHead(filepath.Join(repo, n)) }); why {
	case workspace.Kept, workspace.Repository:
		return ""
	default:
		return fmt.Sprintf("what it checks out makes its folder one this machine keeps out (%v): such a repository is cloned by hand only", why)
	}
}

// settings sets in the clone the settings that travel (D16-8): a pushurl
// that turns pushing off, and the repository's own user name and e-mail.
// Values come from another machine: they are given after --, as values,
// and only plain text ever reaches here (Record.check).
func (c Cloner) settings(ctx context.Context, repo string, e Repo) error {
	set := func(key, value string) error {
		res, err := c.Git.Run(ctx, repo, gitQuick, "config", "--local", "--", key, value)
		if err != nil || res.Code != 0 {
			return fmt.Errorf("its setting %s could not be made: %s", key, firstLine(string(res.Err)))
		}
		return nil
	}
	if e.NoPush {
		if err := set("remote.origin.pushurl", NoPush); err != nil {
			return err
		}
	}
	if e.Name != "" && plainText(e.Name) {
		if err := set("user.name", e.Name); err != nil {
			return err
		}
	}
	if e.Email != "" && plainText(e.Email) {
		if err := set("user.email", e.Email); err != nil {
			return err
		}
	}
	return nil
}

// short is how many bytes more the disk should have free for more bytes to
// be written, 0 when it has them, and an error when its free space cannot be
// read.
func (c Cloner) short(more uint64) (uint64, error) {
	if c.Free == nil {
		return 0, nil
	}
	free, err := c.Free(c.Root)
	if err != nil {
		return 0, err
	}
	if want := c.Floor + more; free < want {
		return want - free, nil
	}
	return 0, nil
}

// unreadable is what the floor's watch says of a disk whose free space could
// not be read.
const unreadable = ^uint64(0)

// floorReached is the outcome of a git run the floor's watch ended.
func floorReached(short uint64, why string) Outcome {
	if short == unreadable {
		return Outcome{Failure: FailDisk, Why: "the disk's free space could not be read while it was written"}
	}
	return Outcome{Failure: FailDisk, Why: why, Short: short}
}

// floor is the outcome of a clone the disk's floor keeps out, for more bytes
// to be written: out tells it is. A free space that cannot be read is said
// so, and no amount to free is made up (found by the independent review of
// 16a, N10).
func (c Cloner) floor(more uint64, why string) (o Outcome, out bool) {
	short, err := c.short(more)
	switch {
	case err != nil:
		return Outcome{Failure: FailDisk, Why: "the disk's free space could not be read: " + err.Error()}, true
	case short > 0:
		return Outcome{Failure: FailDisk, Why: why, Short: short}, true
	}
	return Outcome{}, false
}

// folders makes the folders on the way to parent from the first that is
// missing, each as a plain folder this machine keeps, and returns those it
// made, deepest last.
func (c Cloner) folders(parent, missing string) ([]string, error) {
	if missing == "" {
		return nil, nil
	}
	var made []string
	names := strings.Split(parent, "/")
	from := len(strings.Split(missing, "/")) - 1
	for i := from; i < len(names); i++ {
		rel := strings.Join(names[:i+1], "/")
		full := filepath.Join(c.Root, filepath.FromSlash(rel))
		if err := os.Mkdir(full, 0o700); err != nil {
			c.unmake(made)
			return nil, fmt.Errorf("%s could not be made: %w", rel, err)
		}
		made = append(made, full)
		if info, err := os.Lstat(full); err != nil || info.Mode().Type() != fs.ModeDir {
			c.unmake(made)
			return nil, fmt.Errorf("%s is not a plain folder", rel)
		}
	}
	return made, nil
}

// unmake takes away folders made on the way, deepest first, while empty.
func (c Cloner) unmake(made []string) {
	for i := len(made) - 1; i >= 0; i-- {
		if os.Remove(made[i]) != nil {
			return
		}
	}
}

func token() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

type mark struct {
	Token string `json:"token"`
	Path  string `json:"path"`
	URL   string `json:"url"`
}

func writeMark(staging string, st Staging) error {
	data, err := json.Marshal(mark{Token: st.Token, Path: st.Path, URL: st.URL})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(staging, stagingMark), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return syncFolder(staging)
}

// readMark returns the token the mark in a staging folder holds, "" for
// none.
func readMark(staging string) string {
	data, err := os.ReadFile(filepath.Join(staging, stagingMark))
	if err != nil || len(data) > markerSize {
		return ""
	}
	var m mark
	if json.Unmarshal(data, &m) != nil {
		return ""
	}
	return m.Token
}

// takeAway removes the staging folder st names, only when it is this
// program's: it holds the mark with st's token; or it was made after st was
// named, and holds nothing, or nothing but a mark that a power cut left
// unwritten (found by the independent review of 16a, A4 and A13). A folder
// of that name that is not this program's is never touched (84, S5). It goes
// through a handle of the folder that holds it, so a link put in its place
// leads nowhere.
func (c Cloner) takeAway(st Staging) error {
	staging := filepath.Join(c.Root, filepath.FromSlash(st.Path))
	info, err := os.Lstat(staging)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case info.Mode().Type() != fs.ModeDir:
		return fmt.Errorf("%s is not a folder", st.Path)
	}
	mine := st.Token != "" && readMark(staging) == st.Token
	if !mine && !info.ModTime().Before(time.Unix(st.At, 0).Add(-time.Minute)) {
		des, err := os.ReadDir(staging)
		if err != nil {
			return err
		}
		switch {
		case len(des) == 0:
			return os.Remove(staging) // made, and its mark not written yet
		case len(des) == 1 && des[0].Name() == stagingMark && des[0].Type().IsRegular() && !markReads(staging):
			mine = true // its mark cut while it was written
		}
	}
	if !mine {
		return fmt.Errorf("%s is not this program's: it is left as it is", st.Path)
	}
	holder, err := os.OpenRoot(filepath.Dir(staging))
	if err != nil {
		return err
	}
	defer func() { _ = holder.Close() }()
	return holder.RemoveAll(filepath.Base(staging))
}

// markReads tells whether the mark in a staging folder reads as one, of
// whatever token.
func markReads(staging string) bool {
	data, err := os.ReadFile(filepath.Join(staging, stagingMark))
	var m mark
	return err == nil && len(data) <= markerSize && json.Unmarshal(data, &m) == nil && m.Token != ""
}

// Clean takes away what clones stopped by a power cut, or a kill, left:
// each staging folder st names that holds its mark. It returns those whose
// repository had been put in place already, and the staging folders it
// could not take away.
func (c Cloner) Clean(staging []Staging) (placed []Staging, left []string) {
	for _, st := range staging {
		dir := filepath.Join(c.Root, filepath.FromSlash(st.Path))
		if readMark(dir) == st.Token && st.Token != "" {
			if _, err := os.Lstat(filepath.Join(dir, stagingRepo)); errors.Is(err, fs.ErrNotExist) {
				placed = append(placed, st)
			}
		}
		if err := c.takeAway(st); err != nil {
			left = append(left, st.Path)
		}
	}
	return placed, left
}

// flushTree flushes every file of a clone, and on systems that can, every
// folder: git flushes its objects and refs (core.fsync), not the files it
// checks out nor its configuration, and a power cut after the rename must
// not leave files of zeros where the owner works (84, S5). A file already
// on the disk costs little to flush again.
func flushTree(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		var f *os.File
		switch {
		case d.IsDir():
			if f, err = root.Open(p); err != nil {
				return err
			}
		case !d.Type().IsRegular():
			return nil
		default:
			if f, err = root.OpenFile(p, os.O_RDWR, 0); err != nil {
				return nil //nolint:nilerr // a file git made read-only is flushed by the system in its time
			}
		}
		err = syncOpen(f, d.IsDir())
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return err
	})
}

// syncOpen flushes an open file, or a folder where a folder can be.
func syncOpen(f *os.File, folder bool) error {
	if folder && runtime.GOOS == "windows" {
		return nil // Windows cannot flush a folder
	}
	err := f.Sync()
	if err != nil && folder && (errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.EINVAL)) {
		return nil // a file system that cannot flush a folder has nothing more to give
	}
	return err
}

// lastLines keeps the end of what git said, where its reason is.
func lastLines(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > 3 {
		lines = lines[len(lines)-3:]
	}
	return strings.TrimSpace(strings.Join(lines, " "))
}
