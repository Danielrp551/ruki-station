package station

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/carried"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/skills"
	"github.com/Danielrp551/ruki-station/internal/talk"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The workspace group's cycle, as a person or the scheduled task runs it, and
// its preview (design, step 12, sub-step 12c).

// WorkspaceOptions is how a workspace cycle, or its preview, is run.
type WorkspaceOptions struct {
	// Unattended is the scheduled task's run: it gives way to a person's
	// command waiting for the lock, and files a program keeps rewriting
	// wait to settle. A person's run asks a running cycle to stop, and
	// sends them.
	Unattended bool
	// Approve is the code of the last preview, to approve before the cycle.
	Approve string
	// Deep asks the scan to ask every file its size and time.
	Deep bool
	// The lets, each for this cycle (reconcile.WorkspacePolicy).
	LetIn, LetGo, LetThrough, LetSend, LetCopies bool
	// The caps: zero is the policy's default of each.
	MaxRemoved, MaxOverwritten, MaxEdits, MaxRestored, MaxNewFiles, MaxDeleted, DayVersions, MaxNewCopies int
	MaxNewBytes, DayNewBytes                                                                              int64
	RewriteWait                                                                                           time.Duration
	// Waiting, when set, is called once when a person's command waits for
	// a cycle it asked to stop.
	Waiting func()
}

// policy returns the workspace policy of root under o.
func (s Station) policy(root string, o WorkspaceOptions) reconcile.WorkspacePolicy {
	p := reconcile.WorkspacePolicy{Root: root, BlobLimit: WorkspaceBlobLimit, Deadline: WorkspaceDeadline, Deep: o.Deep,
		LetIn: o.LetIn, LetGo: o.LetGo, LetThrough: o.LetThrough, LetSend: o.LetSend, LetCopies: o.LetCopies,
		MaxRemoved: o.MaxRemoved, MaxOverwritten: o.MaxOverwritten, MaxEdits: o.MaxEdits, MaxRestored: o.MaxRestored,
		MaxNewFiles: o.MaxNewFiles, MaxDeleted: o.MaxDeleted, DayVersions: o.DayVersions, MaxNewBytes: o.MaxNewBytes,
		DayNewBytes: o.DayNewBytes, RewriteWait: o.RewriteWait, NoWait: !o.Unattended, MaxNewCopies: o.MaxNewCopies,
		StopFile: s.rooted().stopPath(), Scheduled: o.Unattended, Release: s.Release}
	if s.group == configGroup {
		// On every machine, with the skills' turn on or not: only a turn deletes
		// a skill's zip, and only a whole one is published (design 46).
		memory := ""
		if on, err := s.SkillsOn(); err == nil && on {
			memory = s.skillsMemory() // where they are off, nobody deletes one
		}
		zipGoes, zipPut := skills.Deletes(memory), skills.Puts(root)
		// So are the files that a profile carries: one that the root lost is
		// nobody's deletion (design 61).
		of := func(id string) string { return filepath.Join(s.appliedPath(), id) }
		fileGoes, filePut := carried.Deletes(of), carried.Puts(root, of)
		p.Deletes = func(path string, holds func(sum [sha256.Size]byte) bool) bool {
			return zipGoes(path, holds) && fileGoes(path, holds)
		}
		p.Puts = func(path string) bool { return zipPut(path) && filePut(path) }
	}
	if s.group == talkGroup {
		talkPolicy(root, &p)
	}
	return p
}

// previewPolicy is the policy of a preview of root under o: a person reads
// a preview whole, so no deadline cuts its scan (a first read of C:\src
// takes longer than a cycle's), and no stop request is its to obey.
func (s Station) previewPolicy(root string, o WorkspaceOptions) reconcile.WorkspacePolicy {
	p := s.policy(root, o)
	p.Deadline, p.StopFile, p.Scheduled = 0, "", false
	return p
}

// stopPath is where a person's command asks the group's running cycle to
// stop (reconcile.AskToStop).
func (s Station) stopPath() string { return filepath.Join(s.syncDir(), "stop") }

// PreviewPaths are where the last preview of the workspace's cycle is kept:
// its manifest, to approve, and the whole of what it said.
func (s Station) PreviewPaths() (manifest, text string) {
	dir := s.rooted().syncDir()
	return filepath.Join(dir, "preview.json"), filepath.Join(dir, "preview.txt")
}

// asPerson runs op, a person's operation on the group's state, which takes
// its lock: a running cycle is asked to stop, and op is tried again while
// the lock is held, for as long as a cycle may take to stop (design, step
// 12, R6). The request is written again while it waits when another
// command took it away, and withdrawn however op ends; while it stands, no
// scheduled cycle starts.
func (s Station) asPerson(ctx context.Context, waiting func(), op func() error) error {
	stop := s.rooted().stopPath()
	if err := os.MkdirAll(filepath.Dir(stop), 0o700); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	if err := reconcile.AskToStop(stop); err != nil {
		return err
	}
	defer func() { _ = reconcile.WithdrawStop(stop) }()
	if waiting == nil {
		waiting = s.Waiting
	}
	until := time.Now().Add(reconcile.StopWait)
	told := false
	for {
		err := op()
		if !errors.Is(err, lockfile.ErrHeld) || time.Now().After(until) {
			return err
		}
		if !told && waiting != nil {
			waiting()
			told = true
		}
		// Asked again when the request is gone, or another process's stands
		// in its place: its cycle does not obey its own (found by the
		// independent review of step 12c).
		_, gone := os.Stat(stop)
		if another, _ := reconcile.StopAsked(stop, time.Now()); another || errors.Is(gone, fs.ErrNotExist) {
			if err := reconcile.AskToStop(stop); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(personWait):
		}
	}
}

// personWait is how often a person's command tries the lock again while it
// waits: a cycle takes seconds to stop at its next check.
var personWait = time.Second

// WorkspaceSync runs one cycle of the workspace group under o, once the
// root passes the checks init made, after approving the last preview when
// o names its code. A machine never approved runs none
// (reconcile.ErrNotApproved).
func (s Station) WorkspaceSync(ctx context.Context, o WorkspaceOptions) (reconcile.WorkspaceReport, error) {
	ws := s.rooted()
	// A cycle that fails before it begins, every cycle until a person looks,
	// is kept as the last cycle's result, for a status to say (found by the
	// independent review of step 13e). A group not set up keeps none.
	began := time.Now()
	failed := func(err error) (reconcile.WorkspaceReport, error) {
		if !errors.Is(err, ErrNotSetUp) {
			reconcile.KeepFailedCycle(ws.stateDir(), began, err)
		}
		return reconcile.WorkspaceReport{}, err
	}
	m, err := ws.member()
	if err != nil {
		return failed(err)
	}
	root, err := s.Root()
	if err != nil {
		return failed(err)
	}
	// The root as init judged it, each cycle: a folder above it may have
	// become a repository, a profile may lead into it (found by the
	// independent review of step 8b). The scan judges the folders above it
	// again, and this machine's folders it does not know.
	if _, err := ws.checkRoot(root, ws.recordedFolders()...); err != nil {
		return failed(err)
	}
	if s.group == talkGroup {
		// What the conversations added goes to the root first; what could
		// not be cut now is the next cycle's, and no reason not to run.
		_ = s.cutTalk(ctx, root, m.Identity.Machine, began.Add(talkCutTime), true)
	}
	// The writings this cut took forward from a turn stopped before it looked
	// at their windows: the shadow names them (research 79; 15c, H3).
	var forwarded []talk.Ended
	if s.group == talkGroup {
		if c, _ := s.LastTalk(); !c.At.Before(began) {
			forwarded = c.Forward.Ended
		}
	}
	p := s.policy(root, o)
	var r reconcile.WorkspaceReport
	run := func() error {
		var err error
		r, err = reconcile.WorkspaceCycle(ctx, m, p)
		if err == nil && s.group == talkGroup && !r.Cut {
			_, _ = s.shadowTalk(root, m.Identity.Machine, began.Add(talkShadowTime), began.Add(talkWriteTime), forwarded) // kept for status to say
		}
		if err == nil && s.group == configGroup {
			// One that cannot be said now is said by a later cycle: until then
			// the others take this machine for one of an older release, which
			// costs nothing.
			_ = s.sayKeeps(root, m.Identity.Machine)
		}
		return err
	}
	if o.Unattended {
		return r, run()
	}
	// The preview approved is read once: tried again while waiting, a
	// manifest of 70,000 versions kept a core busy (found by the independent
	// review of step 12c).
	var manifest reconcile.Manifest
	if o.Approve != "" {
		if manifest, err = s.lastPreview(); err != nil {
			return r, err
		}
	}
	err = s.asPerson(ctx, o.Waiting, func() error {
		if o.Approve != "" {
			if err := reconcile.Approve(m, root, manifest, o.Approve); err != nil {
				return err
			}
		}
		return run()
	})
	return r, err
}

// workspaceSync runs a person's cycle of the workspace group with the
// policy's defaults: the tests' way in.
func (s Station) workspaceSync(ctx context.Context) (reconcile.WorkspaceReport, error) {
	return s.WorkspaceSync(ctx, WorkspaceOptions{})
}

// lastPreview returns the manifest of the last preview, kept in
// preview.json.
func (s Station) lastPreview() (reconcile.Manifest, error) {
	var manifest reconcile.Manifest
	path, _ := s.PreviewPaths()
	data, err := atomicfile.ReadFileLimit(path, maxPreview)
	if errors.Is(err, fs.ErrNotExist) {
		return manifest, fmt.Errorf("%w: no preview to approve: run %s first", reconcile.ErrApproval, s.rooted().command("preview"))
	}
	if err != nil {
		return manifest, fmt.Errorf("station: the last preview: %w", err)
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return manifest, fmt.Errorf("%w: the last preview does not read (%w): run %s again", reconcile.ErrApproval, err, s.rooted().command("preview"))
	}
	return manifest, nil
}

// maxPreview is the most bytes a preview's manifest may hold: a first
// synchronization of 100,000 files names each in some 150 bytes.
const maxPreview = 256 << 20

// WorkspacePreview runs a preview of the workspace's next cycle under o, as
// a person's cycle would run once approved (reconcile.WorkspacePreview),
// and keeps its manifest in preview.json for an approval. It takes no lock:
// a cycle may run meanwhile.
func (s Station) WorkspacePreview(ctx context.Context, o WorkspaceOptions) (reconcile.WorkspacePlan, error) {
	ws := s.rooted()
	m, err := ws.member()
	if err != nil {
		return reconcile.WorkspacePlan{}, err
	}
	root, err := s.Root()
	if err != nil {
		return reconcile.WorkspacePlan{}, err
	}
	if _, err := ws.checkRoot(root, ws.recordedFolders()...); err != nil {
		return reconcile.WorkspacePlan{}, err
	}
	if s.group == talkGroup {
		// A preview shows what the conversations have now: all of it is cut
		// first, however long that takes, as a person reads a preview whole.
		if err := s.cutTalk(ctx, root, m.Identity.Machine, time.Time{}, false); err != nil {
			return reconcile.WorkspacePlan{}, err
		}
	}
	plan, err := reconcile.WorkspacePreview(ctx, m, s.previewPolicy(root, o))
	if err != nil {
		return plan, err
	}
	data, err := json.Marshal(plan.Manifest)
	if err != nil {
		return plan, fmt.Errorf("station: %w", err)
	}
	path, _ := s.PreviewPaths()
	if err := atomicfile.Replace(path, append(data, '\n')); err != nil {
		return plan, fmt.Errorf("station: the preview's manifest: %w", err)
	}
	return plan, nil
}

// RootPlan is what a first synchronization of a folder would send and keep
// out, before any workspace group: no manifest, nothing to approve.
type RootPlan struct {
	Root     string
	Files    []workspace.File
	KeptOut  []reconcile.KeptOut
	Unknown  []string
	Problems []string
}

// PreviewRoot scans root, a folder a workspace group may take, with the
// shipped rules and its own ignore file, and says what a first
// synchronization would send and keep out (design, step 12, decision 6).
// Nothing is written, and no group is needed.
func (s Station) PreviewRoot(ctx context.Context, root string) (RootPlan, error) {
	ws := s.rooted()
	clean, err := ws.checkRoot(root, ws.recordedFolders()...)
	if err != nil {
		return RootPlan{}, err
	}
	var rules workspace.Rules
	data, err := os.ReadFile(filepath.Join(clean, workspace.IgnoreFile))
	switch {
	case err == nil:
		r, errs := workspace.ParseRules(data)
		if len(errs) > 0 {
			return RootPlan{}, fmt.Errorf("station: %s: %w; fix it first", workspace.IgnoreFile, errors.Join(errs...))
		}
		rules = r
	case !errors.Is(err, fs.ErrNotExist):
		return RootPlan{}, fmt.Errorf("station: %w", err)
	}
	scan, err := workspace.Scanner{Root: clean, Rules: rules, MaxSize: WorkspaceBlobLimit}.Scan(ctx, workspace.Scan{})
	if err != nil {
		return RootPlan{}, err
	}
	plan := RootPlan{Root: clean, Files: scan.Files, Unknown: scan.Unknown}
	for _, n := range scan.Problems {
		plan.Problems = append(plan.Problems, n.Path+": "+n.Problem)
	}
	for _, h := range scan.Held {
		if h.Path == workspace.RootMarker {
			continue
		}
		k := reconcile.KeptOut{Path: h.Path, Why: h.Why.String()}
		if info, err := os.Lstat(filepath.Join(clean, filepath.FromSlash(h.Path))); err == nil {
			k.Folder = info.IsDir()
			if !k.Folder {
				k.Size = info.Size()
			}
		}
		plan.KeptOut = append(plan.KeptOut, k)
	}
	return plan, nil
}

// previewCopies are the copies of the state previews left beside it (a
// preview stopped hard): a leave removes them, as nothing of the group's.
func (s Station) previewCopies() []string {
	copies, _ := filepath.Glob(s.stateDir() + ".preview-*")
	return copies
}
