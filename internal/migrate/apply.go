package migrate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/diskspace"
	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// ApplyOptions says what to move and where to keep the journal.
type ApplyOptions struct {
	Options
	// StateDir holds one folder per migration, with its journal and the
	// backups of the files it replaced.
	StateDir string
	// Bridge leaves a link at From pointing to To once everything else is
	// done, so that processes started before the move, such as sessions
	// running a plugin hook from the moved folder, keep finding their files.
	// Unbridge removes it once they have restarted.
	Bridge bool

	// failAt, when positive, makes the n-th mutating step fail before it
	// runs. Tests use it to prove that a migration stopped after any step
	// rolls back to exactly where it started.
	failAt int
	// panicAt, when positive, makes the n-th mutating step panic, for the
	// same proof when the failure is a bug rather than an error.
	panicAt int
}

// Result is what a migration did.
type Result struct {
	// Journal is the migration's folder, which Undo takes.
	Journal    string
	Plan       *Plan
	Rewritten  int
	References int
	// BackupBytes is the space the originals of replaced files hold until
	// the journal is deleted.
	BackupBytes int64
	Warnings    []string
	// Leftovers are Claude Code state files that mention From again after
	// the move, because a running Claude Code wrote back its copy.
	Leftovers []string
	// Bridged reports that a link was left at From pointing to To.
	Bridged bool
	// DroppedEntries counts the project entries cut out of state files so
	// that each folder keeps one.
	DroppedEntries int
}

var errInjected = errors.New("migrate: injected failure")

// Apply moves the workspace and rewrites everything that refers to it. The
// plan is built afresh, never taken from an earlier run, because the state it
// describes changes while Claude Code runs.
//
// If any step fails, every step already taken is undone before Apply returns.
func Apply(opts ApplyOptions) (*Result, error) {
	return execute(opts, Build, (*applier).run)
}

// Sweep finishes a move that already happened: it rewrites the references to
// the old folder that are still there, because a running Claude Code wrote
// its state back or because an earlier version did not recognise them. It
// keeps a journal and undoes itself on failure exactly as Apply does.
func Sweep(opts ApplyOptions) (*Result, error) {
	return execute(opts, BuildSweep, (*applier).runSweep)
}

// execute holds what Apply and Sweep share: the lock, a fresh plan, the
// checks before anything changes, the journal, and the rollback on failure.
func execute(opts ApplyOptions, build func(Options) (*Plan, error), run func(*applier) error) (*Result, error) {
	if !filepath.IsAbs(opts.StateDir) {
		return nil, fmt.Errorf("migrate: the state folder must be an absolute path, got %q", opts.StateDir)
	}
	opts.StateDir = canonical(opts.StateDir)
	unlock, err := lock(opts.StateDir)
	if err != nil {
		return nil, err
	}
	defer unlock()

	if opts.Journals == "" {
		opts.Journals = opts.StateDir
	}
	p, err := build(opts.Options)
	if err != nil {
		return nil, err
	}
	if err := p.Ready(); err != nil {
		return nil, err
	}
	if err := checkSpace(p, opts.StateDir); err != nil {
		return nil, err
	}

	j, err := createJournal(opts.StateDir)
	if err != nil {
		return nil, err
	}
	a := &applier{opts: opts, plan: p, j: j, res: &Result{Journal: j.dir, Plan: p}}
	runErr := runGuarded(a, run)
	if cerr := j.close(); runErr == nil && cerr != nil {
		runErr = cerr
	}
	if runErr != nil {
		warnings, rbErr := rollback(j.dir, false)
		a.res.Warnings = append(a.res.Warnings, warnings...)
		if rbErr != nil {
			return a.res, fmt.Errorf("%w; undoing it also failed, and the journal in %s says what is left: %w", runErr, j.dir, rbErr)
		}
		return a.res, fmt.Errorf("%w (every step taken was undone)", runErr)
	}
	return a.res, nil
}

type applier struct {
	opts  ApplyOptions
	plan  *Plan
	j     *journal
	res   *Result
	steps int
	seq   int
}

// step counts a mutating step and fails it when a test asked for that.
func (a *applier) step() error {
	a.steps++
	if a.opts.failAt > 0 && a.steps == a.opts.failAt {
		return errInjected
	}
	if a.opts.panicAt > 0 && a.steps == a.opts.panicAt {
		panic("migrate: injected panic")
	}
	return nil
}

// runGuarded runs a migration's steps, turning a panic into an error, so that
// a bug in any step rolls the migration back like any failure instead of
// leaving the folder moved and the rest half done.
func runGuarded(a *applier, run func(*applier) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("migrate: internal error: %v", r)
		}
	}()
	return run(a)
}

func (a *applier) run() error {
	p := a.plan
	planJSON, err := json.Marshal(struct{ From, To string }{p.From, p.To})
	if err != nil {
		return err
	}
	if err := a.j.append(entry{Op: opPlan, Path: string(planJSON)}); err != nil {
		return err
	}

	// The folder moves first: it is the step most likely to fail, since
	// Windows refuses to move a folder with any file open inside, and
	// nothing else has changed yet when it does.
	if err := a.mkdirParents(filepath.Dir(p.To)); err != nil {
		return err
	}
	if err := a.step(); err != nil {
		return err
	}
	if err := a.j.append(entry{Op: opMove, From: p.From, To: p.To}); err != nil {
		return err
	}
	if err := os.Rename(p.From, p.To); err != nil {
		return fmt.Errorf("migrate: moving the folder (is a file inside it open?): %w", err)
	}

	// Claude Code state is rewritten where it is, before its project
	// folders are renamed, so the paths in the plan still hold.
	for _, r := range p.Rewrites {
		if err := a.rewrite(r.Path); err != nil {
			return err
		}
	}
	for _, k := range p.KeyRenames {
		from, to := filepath.Join(k.ProjectsDir, k.OldKey), filepath.Join(k.ProjectsDir, k.NewKey)
		if err := a.step(); err != nil {
			return err
		}
		if err := a.j.append(entry{Op: opRename, From: from, To: to}); err != nil {
			return err
		}
		if err := os.Rename(from, to); err != nil {
			return fmt.Errorf("migrate: renaming project folder %s: %w", k.OldKey, err)
		}
	}
	for _, r := range p.InsideTree {
		if err := a.rewrite(mapPath(r.Path, p.From, p.To)); err != nil {
			return err
		}
	}
	for _, w := range p.Worktrees {
		if err := a.repairWorktree(w); err != nil {
			return err
		}
	}
	a.verify()
	if a.opts.Bridge {
		if err := a.bridge(); err != nil {
			return err
		}
	}
	return a.j.append(entry{Op: opDone})
}

// bridge leaves a link at the old path pointing to the new one.
func (a *applier) bridge() error {
	if err := a.step(); err != nil {
		return err
	}
	p := a.plan
	if err := a.j.append(entry{Op: opBridge, From: p.From, To: p.To}); err != nil {
		return err
	}
	if err := link.Dir(p.From, p.To); err != nil {
		return fmt.Errorf("migrate: leaving a bridge at %s: %w", p.From, err)
	}
	a.res.Bridged = true
	return nil
}

// mkdirParents creates the missing folders above the destination, recording
// each so that undoing removes exactly those.
func (a *applier) mkdirParents(dir string) error {
	var missing []string
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil {
			break
		}
		missing = append(missing, d)
		if filepath.Dir(d) == d {
			break
		}
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if err := a.step(); err != nil {
			return err
		}
		if err := a.j.append(entry{Op: opMkdir, Path: missing[i]}); err != nil {
			return err
		}
		// The folders that will hold the owner's projects, read like any
		// source tree; the umask narrows the mode where that is wanted.
		if err := os.Mkdir(missing[i], 0o755); err != nil && !errors.Is(err, fs.ErrExist) { //nolint:gosec // G301: see above
			return fmt.Errorf("migrate: creating %s: %w", missing[i], err)
		}
	}
	return nil
}

// rewrite replaces the references in one file.
//
// The original is never written to. The new content goes to a temporary file
// beside it, the original gets a hard link in the journal's backup folder,
// and the temporary file is renamed over the original. The link keeps the
// original's content, at no cost in space or time until the rename, and
// putting it back is one rename.
//
// A file that changes while it is being rewritten, such as a history file
// another Claude Code session appends to, is read again.
func (a *applier) rewrite(path string) error {
	if err := a.step(); err != nil {
		return err
	}
	for attempt := 0; attempt < 5; attempt++ {
		before, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			a.res.Warnings = append(a.res.Warnings, path+" disappeared after planning; skipped")
			return nil
		}
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		data, dropped := b, 0
		for _, k := range a.plan.dropsFor(path) {
			var cut bool
			if data, cut = removeProject(data, k); cut {
				dropped++
			}
		}
		out, counts := pathspell.Rewrite(string(data), a.plan.From, a.plan.To)
		rel := 0
		isProse := prose(path, a.plan.kindOf(path))
		if isProse {
			out, rel = a.plan.rewriteRelative(out)
		}
		if counts.Total() == 0 && dropped == 0 && rel == 0 {
			return nil
		}
		if err := checkRewrite(path, b, []byte(out), a.plan.From); err != nil {
			return err
		}
		if n := a.plan.relativeCount(out); isProse && n > 0 {
			return fmt.Errorf("migrate: %s would still mention %s below the home folder %d times after rewriting; refusing", path, a.plan.relTail, n)
		}
		if a.plan.kindOf(path) == KindState {
			if c := newCollisions(b, []byte(out)); len(c) > 0 {
				return fmt.Errorf("migrate: rewriting %s would leave more than one project entry for %s; refusing", path, strings.Join(c, ", "))
			}
		}

		a.seq++
		temp := fmt.Sprintf("%s.ruki-tmp-%d", path, a.seq)
		if err := writeSynced(temp, []byte(out), before.Mode().Perm()); err != nil {
			return err
		}
		if now, err := os.Stat(path); err != nil || now.Size() != before.Size() || !now.ModTime().Equal(before.ModTime()) {
			os.Remove(temp)
			continue
		}
		backup := filepath.Join(a.j.dir, "backup", strconv.Itoa(a.seq))
		if err := linkOrCopy(path, backup); err != nil {
			os.Remove(temp)
			return err
		}
		if err := a.j.append(entry{Op: opRewrite, Seq: a.seq, Path: path, Backup: backup, Temp: temp}); err != nil {
			return err
		}
		if err := a.step(); err != nil {
			return err
		}
		if err := os.Rename(temp, path); err != nil {
			return fmt.Errorf("migrate: replacing %s: %w", path, err)
		}
		after, err := os.Stat(path)
		if err != nil {
			return err
		}
		if err := a.j.append(entry{Op: opRewritten, Seq: a.seq, Path: path, Final: a.finalPath(path),
			Size: after.Size(), MTime: after.ModTime().UnixNano()}); err != nil {
			return err
		}
		a.res.Rewritten++
		a.res.References += counts.Total() + rel
		a.res.DroppedEntries += dropped
		a.res.BackupBytes += before.Size()
		return nil
	}
	return fmt.Errorf("migrate: %s kept changing while it was being rewritten; close what writes it and try again", path)
}

// finalPath is where a file rewritten now will be once the project folders
// are renamed.
func (a *applier) finalPath(path string) string {
	for _, k := range a.plan.KeyRenames {
		old := filepath.Join(k.ProjectsDir, k.OldKey)
		if within(path, old) {
			return filepath.Join(k.ProjectsDir, k.NewKey) + path[len(old):]
		}
	}
	return path
}

// repairWorktree reconnects a repository and a linked worktree after either
// moved. Git documents the case: run repair against the repository, naming
// the linked worktree's new path, and both directions are fixed.
//
// A failed repair does not undo the migration. The worktree can be repaired
// by hand afterwards with the command recorded in the warning, and undoing
// gigabytes of rewrites over one worktree would be the worse outcome.
func (a *applier) repairWorktree(w Worktree) error {
	if err := a.step(); err != nil {
		return err
	}
	p := a.plan
	args := []string{"--git-dir=" + mapPath(w.CommonDir, p.From, p.To), "worktree", "repair", mapPath(w.Linked, p.From, p.To)}
	undo := []string{"--git-dir=" + w.CommonDir, "worktree", "repair", w.Linked}
	if err := a.j.append(entry{Op: opGitRepair, Args: args, Undo: undo}); err != nil {
		return err
	}
	if out, err := runGit(true, args...); err != nil {
		a.res.Warnings = append(a.res.Warnings, fmt.Sprintf("git %s failed: %v: %s", strings.Join(args, " "), err, bytes.TrimSpace(out)))
	}
	return nil
}

// verify looks again at the small state files a running Claude Code keeps in
// memory and writes back, which can undo a rewrite after it was made.
func (a *applier) verify() {
	for _, r := range a.plan.Rewrites {
		if r.Kind != KindState && r.Kind != KindSettings {
			continue
		}
		if b, err := os.ReadFile(r.Path); err == nil && pathspell.Count(string(b), a.plan.From).Total() > 0 {
			a.res.Leftovers = append(a.res.Leftovers, r.Path)
		}
	}
}

// checkRewrite refuses a rewrite that would damage a file: one that leaves a
// reference behind, which would mean the matcher is wrong, or that breaks
// JSON that was valid before.
func checkRewrite(path string, before, after []byte, from string) error {
	if n := pathspell.Count(string(after), from).Total(); n > 0 {
		return fmt.Errorf("migrate: %s would still mention %s %d times after rewriting; refusing", path, from, n)
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".json":
		if json.Valid(before) && !json.Valid(after) {
			return fmt.Errorf("migrate: rewriting %s would make its JSON invalid; refusing", path)
		}
	case ".jsonl":
		bl, al := bytes.Split(before, []byte("\n")), bytes.Split(after, []byte("\n"))
		if len(bl) != len(al) {
			return fmt.Errorf("migrate: rewriting %s would change its line count; refusing", path)
		}
		for i := range bl {
			if json.Valid(bl[i]) && !json.Valid(al[i]) {
				return fmt.Errorf("migrate: rewriting line %d of %s would make it invalid JSON; refusing", i+1, path)
			}
		}
	}
	return nil
}

// checkSpace refuses to start without room for the new copies of every file
// to rewrite: the originals stay in the journal until it is deleted.
func checkSpace(p *Plan, stateDir string) error {
	var need int64
	for _, r := range p.Rewrites {
		need += r.Bytes
	}
	for _, r := range p.InsideTree {
		need += r.Bytes
	}
	need += need / 10
	free, err := diskspace.Free(stateDir)
	if err != nil {
		return nil //nolint:nilerr // space cannot be measured here; the writes report it if it runs out
	}
	if uint64(need) > free { //nolint:gosec // need is a sum of file sizes, never negative
		return fmt.Errorf("migrate: needs %.1f GB free for the rewritten files and their backups, and %.1f GB are", float64(need)/1e9, float64(free)/1e9)
	}
	return nil
}

func mapPath(path, from, to string) string {
	path = filepath.Clean(path)
	if strings.EqualFold(path, from) {
		return to
	}
	if within(path, from) {
		return to + path[len(from):]
	}
	return path
}

func writeSynced(path string, data []byte, perm fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close() // the write error is the one to report
		os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		os.Remove(path)
		return err
	}
	return f.Close()
}

// linkOrCopy makes backup hold the current content of path: a hard link when
// the volume allows it, a copy otherwise.
func linkOrCopy(path, backup string) error {
	if err := os.Link(path, backup); err == nil {
		return nil
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }() // read only
	info, err := src.Stat()
	if err != nil {
		return err
	}
	dst, err := os.OpenFile(backup, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close() // the copy error is the one to report
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		return err
	}
	if err := dst.Close(); err != nil {
		return err
	}
	return os.Chtimes(backup, info.ModTime(), info.ModTime())
}
