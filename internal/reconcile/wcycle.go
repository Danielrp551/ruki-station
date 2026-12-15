package reconcile

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The workspace class's cycle (design, step 7f). Memory's is cycle.go, as
// it was: this one shares the session, the graph, the logs and the members
// with it, and nothing that touches a content.
//
// A cycle reads the logs, scans the root, keeps the scan, makes versions of
// what changed here, publishes them batch by batch (blobs, then their
// records, then a commit), and writes what the other machines published,
// each step durable before the next: a cycle stopped anywhere leaves the
// next one to go on. A path two machines changed apart is left as it is on
// both and said: merging is step 10. A path the rules keep here, or whose
// state cannot be told now, is never published as deleted and never
// written.

// WorkspacePolicy is what a workspace cycle is to do.
type WorkspacePolicy struct {
	// Root is the workspace root: an absolute path, C:\src. Its ignore
	// file's rules are the cycle's to read (design, step 9).
	Root string
	// BlobLimit is the largest file kept, in bytes.
	BlobLimit int64
	// Deadline, when set, is how long the cycle may run: it stops between
	// durable steps once past it, and the next goes on (design, finding 5;
	// the system stops a task at 10 minutes). The scan takes at most six
	// tenths of it.
	Deadline time.Duration
	// Deep asks the scan to ask every file its size and time.
	Deep bool
	// LetIn lets in, this cycle, the files a change of rules or markers let
	// in that the group does not track: without it they wait (design, step
	// 9, revision item 4), as what goes up is never taken back.
	LetIn bool
	// LetGo lets go, this cycle, the deletions of the folders an earlier
	// cycle said had vanished here, and of every file when one said so
	// (design, step 9, revision item 7): without it they wait.
	LetGo bool
	// MaxRemoved and MaxOverwritten are the most files one cycle of another
	// machine may remove, and write over, here: past them, that cycle's are
	// held back until let through (design, step 9, revision item 9). Zero
	// is DefaultMaxRemoved, DefaultMaxOverwritten.
	MaxRemoved, MaxOverwritten int
	// LetThrough lets through, this cycle, the removals and overwrites of
	// the other machines' cycles an earlier cycle said were held back.
	LetThrough bool
	// MaxEdits, MaxRestored, MaxNewFiles, MaxDeleted and MaxNewBytes are
	// the most edits, files put back as an older version was, new files,
	// deletions and bytes of new contents one change of this machine sends;
	// DayNewBytes and DayVersions, the most bytes of new contents and
	// versions it sends in a day: past them, what passes waits until let
	// through (design, step 11). Zero is the Default of each.
	MaxEdits, MaxRestored, MaxNewFiles, MaxDeleted, DayVersions int
	MaxNewBytes, DayNewBytes                                    int64
	// LetSend lets go, from this cycle, what an earlier cycle held back past
	// the sender's caps, as it was then.
	LetSend bool
	// RewriteWait is how long a file changed here in each of the last
	// cycles waits at most, from its last version here (design, step 11b);
	// zero is DefaultRewriteWait. NoWait sends such files at once: a cycle
	// a person runs.
	RewriteWait time.Duration
	NoWait      bool
	// MaxNewCopies is the most conflict copies one cycle's merges make:
	// past it, every merge of that cycle that makes one waits until let
	// through (design, step 10, revision item 6). Zero is
	// DefaultMaxNewCopies.
	MaxNewCopies int
	// LetCopies lets through, from this cycle, as many conflict copies as
	// an earlier cycle said it held back.
	LetCopies bool
	// StopFile, when set, is where a person's command asks this cycle to
	// stop (wstop.go): it is read once a second, and the cycle stops at its
	// next check as at its deadline. Scheduled says the cycle is a scheduled
	// one, which does not start while such a request holds (design, step 12,
	// revision R6).
	StopFile  string
	Scheduled bool
	// Release is this program's version, which each change record carries
	// (design, step 12, R12); "" is "dev".
	Release string
	// Deletes, when set, is asked of each path that is gone from the root
	// before its deletion is published, with what tells whether the version that
	// would be deleted is the one that hashes to a sum: one that it does not
	// answer for was lost there, not deleted, and stays as it is for every
	// machine (design 46). It is Lost in the report.
	Deletes func(path string, holds func(sum [sha256.Size]byte) bool) bool
	// Puts, when set, is asked of each file of the root that is new or changed
	// before it is published: one that it does not answer for was damaged
	// there, and is Lost too.
	Puts func(path string) bool
	// versions, when set, is the most versions a record and a batch hold:
	// lowered by tests to make many of a few files; batchBytes, the most
	// bytes of new contents a batch stores.
	versions   int
	batchBytes int64
	// stopPoll, when set, is how often the stop request is read, in place
	// of once a second: a test's way to see it at once. stopSeen, when set,
	// is called once the watch has seen a stop request (watchStop): a test's
	// way to hold its remote's puts until the cycle hands out no more.
	stopPoll time.Duration
	stopSeen func()
	// ungated runs a cycle on a machine whose preview no person approved:
	// the tests' cycles, whose roots hold what each test put there.
	ungated bool
	// fetchGets and fetchBytes, when set, stand for fetchGets and
	// fetchBytes (wfetch.go): the tests' way to see the limits bind.
	fetchGets  int
	fetchBytes int64
	// hardAfter, when set, stands for hardAfter (wunavail.go).
	hardAfter time.Duration
	// scanBy, when set, is when the scan stops reading, from the cycle's
	// start, in place of six tenths of Deadline: a test's way to cut a scan
	// without the cycle running late.
	scanBy time.Duration
}

func (p WorkspacePolicy) check() error {
	switch {
	case !filepath.IsAbs(p.Root):
		return fmt.Errorf("reconcile: the workspace root must be an absolute path, got %q", p.Root)
	case p.BlobLimit <= 0:
		return errors.New("reconcile: the policy keeps no file of any size")
	case p.Deadline < 0:
		return errors.New("reconcile: the policy's deadline is past before it starts")
	case !releaseName.MatchString(p.release()):
		return fmt.Errorf("reconcile: %q names no release", p.Release)
	}
	return nil
}

// release is the program's version the policy names.
func (p WorkspacePolicy) release() string {
	if p.Release == "" {
		return "dev"
	}
	return p.Release
}

// batchBytes is the most bytes of new contents one batch stores (design,
// step 12, R5): with its 4,000 versions alone, one batch of a first
// synchronization put for longer than the cycle may run.
const batchBytes = 512 << 20

// WorkspaceReport is what a workspace cycle did.
type WorkspaceReport struct {
	// Read is how many records of other machines it read.
	Read int
	// Published is how many versions it published.
	Published int
	// Written and Removed are the paths it wrote and removed here.
	Written, Removed []string
	// Frozen are the paths it left as they are, each said in Notes.
	Frozen []string
	// Held are the paths the group tracks that this machine's rules or
	// markers hold here: kept on every machine, not synchronized here. Each
	// is said in Notes once, the cycle it is first held (design, step 9).
	Held []string
	// Waiting are the files a change of rules or markers let in, which the
	// group does not track: not published until let in (LetIn).
	Waiting []string
	// Vanished are the folders gone here whole, their files' deletions
	// waiting until let go (LetGo); "" is the root, when every file this
	// machine keeps would go.
	Vanished []string
	// Lost are the paths gone from the root that WorkspacePolicy.Deletes did
	// not answer for, and the files that Puts did not: nothing of them is
	// published, and they are to be put back.
	Lost []string
	// Capped are the other machines' cycles whose removals or overwrites are
	// held back here, past the caps, as "machine/cycle".
	Capped []string
	// NotSent are the paths whose changes here wait, unsent, past this
	// machine's caps (design, step 11); Rewriting, those rewritten here in
	// each of the last cycles, waiting to settle (step 11b).
	NotSent, Rewriting []string
	// Merged are the paths whose heads made apart this cycle merged;
	// Conflicts, those of them left with conflicts between markers; Kept,
	// the paths whose heads made apart kept one content whole, another
	// beside it as a conflict copy, which were said as merged before step
	// 13d; Copies, the conflict copies put beside their files and written
	// here; CopiesLater, those published that this cycle did not write,
	// left to a later cycle (design, step 10; step 13d). Receivers report
	// what they write.
	Merged, Conflicts, Kept, Copies, CopiesLater []string
	// Notes are what a person should know.
	Notes []string
	// CycleNotes are what a person should know of the cycle as a whole: a
	// cycle before it that did not end, objects the remote left, a stop
	// request passed by. Said before Notes, and never cut (design, step 13,
	// R11): per-path notes, sorted and cut at a hundred in the log, hid
	// them.
	CycleNotes []string
	// KeyConflicts are, for the config group, the declarations holding
	// units in conflict, with how many: nothing of them is applied until a
	// person resolves them, and every cycle says them (design 28, R9).
	KeyConflicts []string
	// Approved is how many versions it sent as a person approved them,
	// out of the sender's caps (design, step 12, R3).
	Approved int
	// Cut is set when the cycle stopped at its deadline: the next goes on.
	Cut bool
}

// WorkspaceCycle runs one cycle of the workspace class for machine m.
func WorkspaceCycle(ctx context.Context, m Machine, p WorkspacePolicy) (WorkspaceReport, error) {
	return workspaceCycle(ctx, m, p, nil)
}

// wrun is one workspace cycle under way.
type wrun struct {
	s     *session
	p     WorkspacePolicy
	crash func(step string) error
	start time.Time
	w     *workspace.Writer
	// disk are the files the scan kept, by the path the graph knows them
	// by; gone, the paths it saw gone.
	disk map[string]workspace.File
	gone map[string]bool
	// frozen are the paths left as they are this cycle, and why; hold, the
	// paths not written here, as two names of one fold, whose changes here
	// are published all the same (one of them deleted is how the owner
	// ends it).
	frozen, hold map[string]string
	// paths are the graph's paths as the logs left them, sorted once.
	paths []string
	// rules are the union of every version of the ignore file this machine
	// knows (wrules.go).
	rules workspace.Rules
	// held are the tracked paths this scan holds here, and why; quiet, those
	// already held by the last scan, not said again.
	held  map[string]string
	quiet map[string]bool
	// waiting are the files let in by a change of rules or markers, not yet
	// let in (LetIn); waitingContent, the contents they hold, whose
	// deletions wait with them (a file moved into a waiting folder).
	waiting        map[string]bool
	waitingContent map[string]bool
	// vanished are the paths frozen as below a folder gone here whole, and
	// that folder ("" for the root); newHolds, what this scan holds that
	// the last did not, where such a folder may have gone (wguards.go).
	vanished map[string]string
	newHolds []string
	// arrived are the contents written here this cycle: a rename's removal
	// waits for its arrival (wguards.go).
	arrived map[string]bool
	// capped are the paths held back as a sender cycle's past the caps, and
	// that cycle (wcaps.go).
	capped map[string]string
	// merging is set while the cycle publishes its merges, which are not
	// what its disk holds; mergedFiles, the merges' contents kept in temp
	// files until their blobs are stored (wmergecycle.go).
	merging     bool
	mergedFiles map[string]mergedFile
	// copiesOf counts the conflict copies of each path the group keeps, as
	// the merge phase began; copiesHeld are the paths whose merges the cap
	// per cycle held back, said in one note (wcopies.go).
	copiesOf   map[string]int
	copiesHeld map[string]bool
	// copyIDs are the versions of the conflict copies this cycle made, by
	// path: one Local names is here (design, step 13d).
	copyIDs map[string]string
	// sendHeld are the paths the sender's caps held back, said in one note;
	// sendCounts, what each group they let go sends, by its first path
	// (wsend.go).
	sendHeld   map[string]bool
	sendCounts map[string]sendCount
	// rewrites are the paths changed here lately, as this cycle leaves
	// them; rewriting, those waiting to settle (wrewrite.go).
	rewrites  map[string]rewrite
	rewriting map[string]bool
	// ruleTexts are the ignore file's versions this cycle's scan is judged
	// by, kept with the scan for the next (wrules.go).
	ruleTexts map[string][]byte
	// mark is the root's marker as the cycle last read or wrote it
	// (rootmark.go).
	mark rootMark
	// stop is set once a person's command asks the cycle to stop
	// (wstop.go). whole is set when the scan was cut by no deadline nor
	// stop, and could tell every path the group knows; settle, when local()
	// then left nothing unsent; storeFailed, when a content of this
	// machine's could not be stored. A first synchronization ends only with
	// whole and settle set and everything local() made published (design,
	// step 12, R1).
	stop atomic.Bool
	// unansweredInRow and unansweredAll count the objects the remote left
	// unanswered (wunavail.go); gaveOut is set once unansweredRun were in a
	// row, by the error gaveOutBy says, and stops the cycle as cut.
	unansweredInRow, unansweredAll atomic.Int32
	gaveOut                        atomic.Bool
	gaveOutBy                      atomic.Value
	whole                          bool
	settle                         bool
	storeFailed                    bool
	// scanCut is set when the scan was cut; heldHere and unknownHere are the
	// folds of what it held and could not tell; approvedSend, the groups an
	// approval sends, by their first path (wpreview.go).
	scanCut               bool
	heldHere, unknownHere map[string]bool
	approvedSend          map[string]bool
	// preview is set in a preview's cycle (wpreview.go): made are the groups
	// local made, capsHold the paths the caps would hold without an
	// approval, scanned the scan, plannedWrites and plannedRemovals what the
	// write phase would do.
	preview         bool
	made            [][]Version
	kinds           map[string]string
	stored          map[string]bool
	apart           []PlannedApart
	capsHold        []string
	scanned         workspace.Scan
	plannedWrites   []PlannedWrite
	plannedRemovals []string
	// groups are the versions made here, those that go together in one
	// group; files, the file each made content is read from.
	groups [][]Version
	files  map[string]workspace.File
	r      WorkspaceReport
}

// errCut stops a cycle past its deadline between durable steps.
var errCut = errors.New("reconcile: the cycle's time ran out")

func workspaceCycle(ctx context.Context, m Machine, p WorkspacePolicy, crash func(string) error) (WorkspaceReport, error) {
	if err := p.check(); err != nil {
		return WorkspaceReport{}, err
	}
	if !m.Class.Stored() {
		return WorkspaceReport{}, fmt.Errorf("reconcile: this cycle synchronizes workspaces, not the %s", className(m.Class))
	}
	// A scheduled cycle gives way to a person's command waiting for the
	// lock (design, step 12, R6): a command stopped hard leaves its request,
	// which lapses.
	if asked, _ := StopAsked(p.StopFile, time.Now()); asked && p.Scheduled {
		if r, err := readStop(p.StopFile); err == nil {
			at := time.Unix(r.At, 0)
			return WorkspaceReport{}, fmt.Errorf("%w (asked at %s; a request no command withdraws lapses at %s)", ErrStopAsked,
				at.Format(time.TimeOnly), at.Add(StopWait).Format(time.TimeOnly))
		}
		return WorkspaceReport{}, ErrStopAsked
	}
	began := time.Now()
	s, err := open(m)
	if err != nil {
		// A state that does not open fails every cycle: kept, so a status
		// says it, not an older cycle that ended well. A lock held is
		// another's cycle, whose own result it keeps.
		if !errors.Is(err, lockfile.ErrHeld) {
			KeepFailedCycle(m.State, began, err)
		}
		return WorkspaceReport{}, err
	}
	defer s.close()
	// A machine's first synchronization waits for a person to approve its
	// preview: the bucket never deletes (design, step 12, decision 5).
	if s.state.Approved == "" && !p.ungated {
		return WorkspaceReport{}, ErrNotApproved
	}
	if p.versions > 0 {
		s.maxVersions = p.versions
	}
	s.release = p.release()
	c := newRun(s, p, crash)
	defer c.dropMerged()
	ended, err := openCycleMark(m.State)
	if err != nil {
		return WorkspaceReport{}, err
	}
	if ended != "" {
		c.r.CycleNotes = append(c.r.CycleNotes, ended)
	}
	if p.StopFile != "" {
		// Read once before the cycle starts, so one asked to stop before it
		// began stops at its first check; then once a second. A request
		// passed by is said.
		asked, stale, seen := stopAsked(p.StopFile, time.Now())
		if asked {
			c.stop.Store(true)
		}
		if stale != "" {
			// Removed, so it is said once (design, step 13d).
			if dropLapsed(p.StopFile, seen) {
				stale += "; removed"
			}
			c.r.CycleNotes = append(c.r.CycleNotes, stale)
		}
		watching := make(chan struct{})
		defer close(watching)
		go c.watchStop(p.StopFile, cmp.Or(p.stopPoll, time.Second), watching)
	}
	err = c.run(ctx)
	if errors.Is(err, errCut) {
		// What waits to be resolved is counted by a cut cycle too: found by
		// the independent review of step 10c, a workspace whose cycles were
		// all cut never said it.
		c.learnMarkers()
		c.sayUnresolved()
		c.r.Cut = true
		err = errors.Join(c.keepRewritten(), s.save())
	}
	c.closeReport()
	// The mark goes as the cycle returns, not as it panics: a cycle that
	// panics is said by the next, as one stopped hard (found by the
	// independent review of step 13c: the panic is said on a console the
	// scheduled task does not have). Before the lock goes, deferred above.
	// What it did is kept first, for a status to say (design, step 13, R12).
	keepLastCycle(m.State, resultOf(c, err, time.Now()))
	closeCycleMark(m.State)
	return c.r, err
}

// newRun makes a cycle of s under p.
func newRun(s *session, p WorkspacePolicy, crash func(string) error) *wrun {
	c := &wrun{s: s, p: p, crash: crash, start: time.Now(), disk: map[string]workspace.File{}, gone: map[string]bool{},
		frozen: map[string]string{}, hold: map[string]string{}, files: map[string]workspace.File{},
		held: map[string]string{}, quiet: map[string]bool{}, waiting: map[string]bool{},
		vanished: map[string]string{}, arrived: map[string]bool{}, capped: map[string]string{},
		mergedFiles: map[string]mergedFile{}, copiesHeld: map[string]bool{}, copyIDs: map[string]string{}, sendHeld: map[string]bool{},
		sendCounts: map[string]sendCount{}, rewriting: map[string]bool{}, approvedSend: map[string]bool{},
		heldHere: map[string]bool{}, unknownHere: map[string]bool{}}
	if crash == nil {
		c.crash = func(string) error { return nil }
	}
	return c
}

// closeReport says, in the report, what the cycle left as it is and why.
func (c *wrun) closeReport() {
	for path, why := range c.hold {
		c.freeze(path, why)
	}
	c.r.Held = slices.Sorted(maps.Keys(c.held))
	if c.s.m.Class == ledger.Config {
		if c.r.KeyConflicts = c.keyConflicts(); len(c.r.KeyConflicts) > 0 {
			c.r.CycleNotes = append(c.r.CycleNotes, fmt.Sprintf("%d declarations hold settings in conflict, applied nowhere until resolved: %s lists them", len(c.r.KeyConflicts), verb(c.s.m.Class, "status")))
		}
	}
	// The copies this cycle published and the file here does not hold are
	// said apart, not as made beside their files: a cycle cut before it
	// wrote them, a content the remote did not give now, or a path that
	// cannot be written, said why among the notes (design, step 13d). Here
	// is what Local says, so a copy found in place counts (found by the
	// independent review of step 13d: one is not in Written). A preview
	// writes nothing.
	if !c.preview {
		var here []string
		for _, p := range c.r.Copies {
			if id := c.copyIDs[p]; id != "" && c.s.state.Local[p] == id {
				here = append(here, p)
			} else {
				c.r.CopiesLater = append(c.r.CopiesLater, p)
			}
		}
		c.r.Copies = here
	}
	for _, path := range slices.Sorted(maps.Keys(c.frozen)) {
		_, held := c.held[path]
		_, gone := c.vanished[path]
		_, capped := c.capped[path]
		if !held && !gone && !capped && !c.copiesHeld[path] && !c.sendHeld[path] && !c.rewriting[path] {
			c.r.Frozen = append(c.r.Frozen, path)
			c.r.Notes = append(c.r.Notes, path+": "+c.frozen[path])
		}
	}
	// What is held here is said once, the cycle it is first held, and
	// counted every cycle (design, step 9, revision item 1).
	for _, path := range c.r.Held {
		if !c.quiet[path] {
			c.r.Notes = append(c.r.Notes, path+": "+c.held[path]+": kept on every machine, not synchronized here while so")
		}
	}
	if n := len(c.r.Held); n > 0 {
		c.r.CycleNotes = append(c.r.CycleNotes, fmt.Sprintf("%d files the group keeps are held here by the rules or markers, not synchronized here (%s lists them)", n, verb(c.s.m.Class, "status")))
	}
	c.r.Waiting = slices.Sorted(maps.Keys(c.waiting))
	if n := len(c.r.Waiting); n > 0 {
		c.r.CycleNotes = append(c.r.CycleNotes, fmt.Sprintf("%d files kept out until now are let in by a change of rules or markers (%s): they wait until let in, as what goes up stays", n, strings.Join(sortedFirst(c.r.Waiting, 3), ", ")))
	}
	c.sayUnanswered()
}

func (c *wrun) run(ctx context.Context) error {
	s := c.s
	if left := s.abandoned(); left != nil {
		return left
	}
	before := map[string]uint64{}
	for machine, pos := range s.state.Logs {
		before[machine] = pos.Seq
	}
	if err := s.readLogs(ctx); err != nil {
		return err
	}
	if left := s.abandoned(); left != nil {
		return errors.Join(left, s.save())
	}
	for machine, pos := range s.state.Logs {
		if machine != s.m.Identity.Machine {
			c.r.Read += int(pos.Seq - before[machine]) //nolint:gosec // G115: positions only grow
		}
	}
	c.r.CycleNotes = append(c.r.CycleNotes, s.departures()...)
	if err := c.crash("read"); err != nil {
		return err
	}
	// The root's marker, before anything is written in the root, the
	// ignore file's head included (design, step 9, revision item 6); then
	// this cycle's number, saved before the root is touched, the marker
	// trailing it by one (rootmark.go). Found by the independent review of
	// step 9b1: saved only by a publish or the cycle's last save, the number
	// stood still through cycles stopped after writing into the root, and a
	// backup taken before them passed; marked after a commit that saved
	// nothing, the marker ran ahead of the state, and a sound root was
	// refused.
	if err := c.checkRoot(); err != nil {
		return err
	}
	s.state.Cycle++
	if c.p.LetThrough {
		s.letThrough()
	}
	if c.p.LetCopies {
		s.letCopies()
	}
	if c.p.LetSend {
		if err := s.letSend(); err != nil {
			return err
		}
	}
	if err := s.save(); err != nil {
		return err
	}
	if err := c.crash("saved"); err != nil {
		return err
	}
	c.paths = s.graph.Paths()
	rules, err := c.takeRules(ctx)
	if err != nil {
		return err
	}
	c.rules = rules

	if err := c.scan(ctx); err != nil {
		return err
	}
	if err := c.crash("scan"); err != nil {
		return err
	}
	if c.late() {
		return errCut
	}
	guarded := s.guarded()
	if err := c.local(ctx); err != nil {
		return err
	}
	// What the guards decided (wguards.go), saved before anything is
	// published: what a person let go goes on after a stop.
	if s.guarded() != guarded {
		if err := s.save(); err != nil {
			return err
		}
	}
	if err := c.rootStill(); err != nil {
		return err
	}
	if err := c.publish(ctx); err != nil {
		return err
	}
	// A first synchronization ends once a whole scan left nothing unsent,
	// and what it made is published: found by the independent review of
	// step 12a, ended before its publish was cut, the next cycle took a
	// file made again for the version the group had deleted, and removed it.
	if c.settle && !c.storeFailed {
		s.state.Settling = false
	}
	// What an approval named and this cycle sent goes from it now.
	if err := c.pruneApproved(); err != nil {
		return err
	}
	// A preview says, of each path changed apart, its sides before they are
	// merged.
	if c.preview {
		c.sayApart()
	}
	// What two machines changed apart, merged (wmergecycle.go).
	if err := c.mergeAll(ctx); err != nil {
		return err
	}
	if err := c.rootStill(); err != nil {
		return err
	}
	w, err := workspace.NewWriter(c.p.Root, c.rules)
	if err != nil {
		return err
	}
	c.w = w
	defer func() { _ = w.Close() }()
	if err := c.write(ctx); err != nil {
		return err
	}
	// What waits to be resolved, in sight (wcopies.go).
	c.learnMarkers()
	c.sayUnresolved()
	if err := c.keepRewritten(); err != nil {
		return err
	}
	if err := c.crash("save"); err != nil {
		return err
	}
	return s.save()
}

// late tells whether the cycle is past its deadline, or asked to stop: it
// is read from the writers' goroutines too.
func (c *wrun) late() bool {
	return c.stop.Load() || c.gaveOut.Load() || c.p.Deadline > 0 && time.Since(c.start) > c.p.Deadline
}

// freeze leaves path as it is this cycle, saying why.
func (c *wrun) freeze(path, why string) {
	if _, ok := c.frozen[path]; !ok {
		c.frozen[path] = why
	}
}

// scan scans the root and keeps the scan at once (design, finding 5): a
// cycle stopped after it does not read again what it read. The scan is
// given the files the store keeps, and every path on a file here that they
// lack with no hash, so that it is read or seen gone (design, item 4). What
// the scan could not tell keeps what the store kept of it.
func (c *wrun) scan(ctx context.Context) error {
	s := c.s
	last := s.store.lastScan()
	cached := map[string]bool{}
	for _, f := range last.Files {
		cached[workspace.Fold(f.Path)] = true
	}
	for path, id := range s.state.Local {
		if v, ok := s.graph.Version(id); ok && v.Content != "" && !cached[workspace.Fold(path)] {
			last.Files = append(last.Files, workspace.File{Path: path})
		}
	}
	scanner := workspace.Scanner{Root: c.p.Root, Rules: c.rules, MaxSize: c.p.BlobLimit, Deep: c.p.Deep, Stop: c.stop.Load}
	switch {
	case c.p.scanBy != 0:
		scanner.Until = c.start.Add(c.p.scanBy)
	case c.p.Deadline > 0:
		scanner.Until = c.start.Add(c.p.Deadline * 6 / 10)
	}
	scan, err := scanner.Scan(ctx, last)
	if err != nil {
		return err
	}
	if scan.Cut {
		c.r.Cut = true
		why := "the scan ran out of time"
		if c.stop.Load() {
			why = "the scan was asked to stop"
		}
		c.r.CycleNotes = append(c.r.CycleNotes, why+": what it did not read is read next cycle")
	}
	for _, n := range scan.Problems {
		c.r.Notes = append(c.r.Notes, n.Path+": "+n.Problem)
	}

	// What the graph and the store know a path by, by its fold: a file on
	// disk named in another case is the same file (design, item 13). Two
	// live paths of one fold, both with a content, are left as they are,
	// said; a path deleted long ago is no other file.
	live := map[string][]string{}
	ever := map[string]string{}
	add := func(path string, alive bool) {
		f := workspace.Fold(path)
		if _, ok := ever[f]; !ok {
			ever[f] = path
		}
		if alive && !slices.Contains(live[f], path) {
			live[f] = append(live[f], path)
		}
	}
	for path, id := range s.state.Local {
		v, ok := s.graph.Version(id)
		add(path, ok && v.Content != "")
	}
	for _, path := range c.paths {
		alive := false
		for _, h := range s.graph.Heads(path) {
			if v, _ := s.graph.Version(h); v.Content != "" {
				alive = true
			}
		}
		add(path, alive)
	}
	for _, names := range live {
		if len(names) > 1 {
			slices.Sort(names)
			for _, n := range names {
				c.hold[n] = fmt.Sprintf("is one of %q, one file to Windows or macOS by case or Unicode form: delete one", names)
			}
		}
	}
	// A file on disk is the path it names exactly, if one is live; else the
	// live path of its fold, if there is one; else the path of its fold the
	// graph knew, if any.
	name := func(disk string) (string, bool) {
		f := workspace.Fold(disk)
		names := live[f]
		if slices.Contains(names, disk) {
			return disk, true
		}
		switch len(names) {
		case 1:
			return names[0], true
		case 0:
			if known, ok := ever[f]; ok {
				return known, true
			}
			return disk, true
		}
		return "", false
	}
	for _, f := range scan.Files {
		if path, ok := name(f.Path); ok {
			c.disk[path] = f
		}
	}
	for _, g := range scan.Gone {
		if path, ok := name(g); ok {
			c.gone[path] = true
		}
	}

	// What the scan could not tell, and what the rules keep here, at a path
	// or a folder above it, by their folds (design, step 9).
	unknown := map[string]bool{}
	var unknownSorted []string
	for _, u := range scan.Unknown {
		f := workspace.Fold(strings.TrimSuffix(u, "/"))
		unknown[f] = true
		unknownSorted = append(unknownSorted, f)
	}
	slices.Sort(unknownSorted)
	// Whole when the scan was not cut and told every path the group knows:
	// what it could not tell elsewhere (a link, a junction, a folder it may
	// not list) is no file of the group's. Found by the independent review
	// of step 12a: every Unknown counted, the 22 links and junctions of the
	// real root kept every first synchronization from ending.
	c.whole = !scan.Cut
	for _, path := range c.paths {
		if within(path, unknown) {
			c.whole = false
			break
		}
	}
	prev := s.store.lastHolds()
	holds := map[string]hold{}
	for _, h := range scan.Held {
		why := h.Why
		// A file held now by its size alone keeps the hold it had: found by
		// the independent review of step 9a, an ignored log grown large as
		// its rule went was let in once rotated small.
		if old, ok := prev[h.Path]; ok && why == workspace.TooLarge && old.Why != workspace.TooLarge {
			why = old.Why
		}
		holds[h.Path] = hold{Why: why}
	}
	// A path the group keeps that the rules hold by name, with no folder
	// here for the scan to hold, is held too: found by the same review, it
	// was refused by the writer and said every cycle.
	for _, path := range c.knownPaths() {
		if _, on := c.disk[path]; on || within(path, unknown) || !c.tracked(path) {
			continue
		}
		if why := c.rules.Path(path); why != workspace.Kept {
			holds[path] = hold{Why: why}
		}
	}
	// A hold the scan could not see again, a folder cut short or a file
	// that could not be read, is kept: found by the same review, it was
	// forgotten, and what it held went up the next cycle.
	for path, h := range prev {
		if _, ok := holds[path]; ok {
			continue
		}
		if within(path, unknown) || anyBelow(unknownSorted, workspace.Fold(path)) {
			holds[path] = h
		}
	}
	held := map[string]bool{}
	heldBy := map[string]string{}
	for path := range holds {
		held[workspace.Fold(path)] = true
		heldBy[workspace.Fold(path)] = path
	}
	// What was held before, as the scan saw it: a hold kept for a waiting
	// file says nothing of the paths below it.
	seen := map[string]string{}
	widening := map[string]string{}
	for path, h := range prev {
		if !h.Waiting {
			seen[workspace.Fold(path)] = path
		}
		if h.Why != workspace.TooLarge {
			widening[workspace.Fold(path)] = path
		}
	}
	for _, path := range c.knownPaths() {
		c.frozenHere(path, unknown, held, func(p string) string { return holds[coveringHold(p, heldBy)].Why.String() }, seen)
	}
	// Where a folder gone here whole may have gone (wguards.go).
	for path, h := range holds {
		if _, was := prev[path]; !was && h.Why != workspace.TooLarge {
			c.newHolds = append(c.newHolds, path)
		}
	}

	// A widening waits (design, step 9, revision item 4): a file this
	// machine does not keep, which the last scan held (but by its size) and
	// this one does not, is not published until let in; the hold that
	// covered it is kept meanwhile, marked, so the next scan still sees it.
	// Only what was said is let in: found by the same review, LetIn let in
	// widenings of the same cycle, never said.
	c.waitingContent = map[string]bool{}
	for path, f := range c.disk {
		if c.localHas(path) || within(path, held) {
			continue
		}
		hold := coveringHold(path, widening)
		if hold == "" || (c.p.LetIn && prev[hold].Waiting) {
			continue
		}
		c.waiting[path] = true
		h := prev[hold]
		h.Waiting = true
		holds[hold] = h
		if sum, err := hexSum(f.Hash); err == nil {
			c.waitingContent[s.contentName(sum)] = true
		}
	}

	// The scan kept at once, what it could not tell kept as the store had
	// it, so that a cut scan's next does not read it all again.
	// Kept only by its fold not in the scan, as a file renamed by case is
	// (found by the independent review: its old name was kept for good),
	// and only if its time was settled when it was read: a file read while
	// it could still be changing is read again, not trusted by the next
	// scan's later start (found by the same review).
	keep := slices.Clone(scan.Files)
	have := map[string]bool{}
	for _, f := range scan.Files {
		have[workspace.Fold(f.Path)] = true
	}
	settled := last.Started.Add(-workspace.Racy).UnixNano()
	for _, f := range last.Files {
		if f.Hash != "" && !have[workspace.Fold(f.Path)] && within(f.Path, unknown) && f.ModTime < settled {
			keep = append(keep, f)
		}
	}
	saved := scan
	saved.Files = keep
	if err := s.store.saveScan(saved, holds, c.ruleTexts); err != nil {
		return err
	}
	c.scanCut = scan.Cut
	for _, h := range scan.Held {
		c.heldHere[workspace.Fold(h.Path)] = true
	}
	maps.Copy(c.unknownHere, unknown)
	if c.preview {
		c.scanned = scan
		return nil // a stopped cycle's temps in the root are left as they are
	}
	c.sweep(scan)
	return nil
}

// sweep removes the temps a writer stopped midway left in the root (design,
// item 9): found by the independent review, they stayed for good, up to
// the largest file each. Only names a writer makes, as the scan found them:
// the cycle holds the state's lock and writes before none of its own, so
// any such temp is a stopped cycle's.
func (c *wrun) sweep(scan workspace.Scan) {
	root, err := os.OpenRoot(c.p.Root)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	for _, h := range scan.Held {
		if h.Why != workspace.Litter || !writerTemp.MatchString(path.Base(h.Path)) {
			continue
		}
		name := filepath.FromSlash(h.Path)
		if info, err := root.Lstat(name); err == nil && info.Mode().IsRegular() {
			_ = root.Remove(name)
		}
	}
}

// writerTemp is the name a writer gives its temp: atomicfile's prefix and
// rand.Text's 26 letters and digits.
var writerTemp = regexp.MustCompile(`^` + regexp.QuoteMeta(atomicfile.TempPrefix) + `[A-Z2-7]{26}$`)

// frozenHere leaves path as it is when the scan could not tell it, or the
// rules keep it here: it is never published as deleted, nor written. A
// tracked path held here is held locally (design, step 9, revision item 1):
// said once, the cycle the hold starts, by its reason. A path the group
// keeps no content of is left alone: found by the independent review of
// step 9a, one deleted long ago was said every cycle.
func (c *wrun) frozenHere(path string, unknown, held map[string]bool, why func(string) string, before map[string]string) {
	switch {
	case within(path, unknown):
		c.freeze(path, "its state cannot be told now")
	case within(path, held) && c.tracked(path):
		c.freeze(path, "the rules keep it on this machine")
		c.held[path] = "held here as " + why(path)
		if coveringHold(path, before) != "" {
			c.quiet[path] = true
		}
	}
}

// knownPaths returns the paths the graph and this machine's versions know,
// sorted, each once.
func (c *wrun) knownPaths() []string {
	out := slices.Clone(c.paths)
	for path := range c.s.state.Local {
		if _, ok := c.s.graph.byPath[path]; !ok {
			out = append(out, path)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// anyBelow tells whether sorted, a sorted list of folded paths, holds p or a
// path below it.
func anyBelow(sorted []string, p string) bool {
	i, _ := slices.BinarySearch(sorted, p)
	return i < len(sorted) && (sorted[i] == p || strings.HasPrefix(sorted[i], p+"/"))
}

// localHas tells whether this machine's version of path holds a content.
func (c *wrun) localHas(path string) bool {
	v, ok := c.s.graph.Version(c.s.state.Local[path])
	return ok && v.Content != ""
}

// tracked tells whether the group keeps path: this machine's version of it,
// or a head, holds a content.
func (c *wrun) tracked(path string) bool {
	if v, ok := c.s.graph.Version(c.s.state.Local[path]); ok && v.Content != "" {
		return true
	}
	for _, h := range c.s.graph.Heads(path) {
		if v, _ := c.s.graph.Version(h); v.Content != "" {
			return true
		}
	}
	return false
}

// within tells whether path, or a folder above it, is in folds, a set of
// folded paths: as many lookups as path has folders, whatever the set's
// size (a first scan cut short says tens of thousands Unknown).
func within(path string, folds map[string]bool) bool {
	p := workspace.Fold(path)
	for i := len(p); i > 0; i = strings.LastIndexByte(p[:i], '/') {
		if folds[p[:i]] {
			return true
		}
	}
	return false
}

// local makes versions of what changed here since the last cycle: a file
// new or changed, unless a version that descends from the one it was holds
// its content already (design, item 4: it is adopted), and a file seen gone
// from a path on a file, unless a deletion that descends from it is known.
// A rename's deletion and arrival go together.
func (c *wrun) local(ctx context.Context) error {
	s := c.s
	var arrivals, deletions []Version
	for _, path := range slices.Sorted(maps.Keys(c.disk)) {
		if _, ok := c.frozen[path]; ok || c.waiting[path] {
			continue
		}
		f := c.disk[path]
		sum, err := hexSum(f.Hash)
		if err != nil {
			c.freeze(path, "its hash does not read")
			continue
		}
		content := s.contentName(sum)
		at := s.state.Local[path]
		if v, ok := s.graph.Version(at); ok && v.Content == content {
			continue
		}
		if id := c.adopt(path, at, content); id != "" {
			s.state.Local[path] = id
			continue
		}
		// In a machine's first synchronization, a file at a path the group
		// keeps only as deleted is made again, as a person makes it (step 7),
		// whatever its time: the independent review of the cycle found such
		// a file, just made, removed by the cycle that published it; the
		// independent review of step 10b found one from a backup with its
		// time kept removed (placed) and one without made again.
		again := at == "" && s.state.Settling && c.deletedHeads(path) != nil
		if at == "" && !again {
			// Found by the independent review of the cycle: with nothing here
			// at the path, a file as a write left it (its content and time
			// those of a version, which the writer gives it), its keeping cut
			// off by a stop, is that version.
			if id := c.placed(path, content, f); id != "" {
				s.state.Local[path] = id
				continue
			}
			// In a machine's first synchronization, a file whose content a
			// version of the path held is that version: a stale file, which
			// the newer head is written over, not a change made apart
			// (design, step 10, revision item 5). After the first, a person
			// made it.
			if id := c.heldBefore(path, content); s.state.Settling && id != "" {
				s.state.Local[path] = id
				continue
			}
		}
		// A config declaration changed here: made as the group publishes it
		// before it goes, or held (design 28, R3, R14). Only where a version
		// is about to be made: a file a write placed, or one the group held
		// before, is that version, conflicts and all (found by the
		// independent review of step 14c3: a group's version in conflict,
		// met at a path with nothing here, was held for good).
		if kindFor(s.m.Class, path) == kindDecl {
			if why := c.declared(ctx, path, at, content, f); why != "" {
				c.freeze(path, why)
				continue
			}
		}
		if c.p.Puts != nil && !c.p.Puts(path) {
			c.freeze(path, "does not hold what it should, as a file that was damaged: every machine keeps what the group has")
			c.r.Lost = append(c.r.Lost, path)
			continue
		}
		v := Version{Path: path, Content: content, Size: f.Size, Zone: f.Zone, Time: f.ModTime}
		switch {
		case at != "":
			v.Parents = []string{at}
		default:
			// A file made where the path's history ends in deletions goes on
			// from them: found by the independent review, a version with no
			// parent was the path's first again when it held what the first
			// held, and the deletion after it took the new file away; with
			// another content it made the path two heads.
			v.Parents = c.deletedHeads(path)
		}
		c.files[content] = f
		arrivals = append(arrivals, v)
	}
	for _, path := range slices.Sorted(maps.Keys(c.gone)) {
		if _, ok := c.frozen[path]; ok {
			continue
		}
		if _, on := c.disk[path]; on {
			continue // a file here by another name of its fold: not gone
		}
		at := s.state.Local[path]
		v, ok := s.graph.Version(at)
		if !ok || v.Content == "" {
			continue
		}
		// A file moved into a folder that waits to be let in waits with it:
		// found by the independent review of step 9a, its deletion went up
		// alone, and the other machines removed the file.
		if c.waitingContent[v.Content] {
			c.freeze(path, "moved where files wait to be let in: its deletion waits with them")
			continue
		}
		// Found by the independent review of the cycle: a removal this
		// machine made, its keeping cut off by a stop, or a deletion it
		// published whose answer was lost, is adopted, not published again.
		if id := c.adopt(path, at, ""); id != "" {
			s.state.Local[path] = id
			continue
		}
		holds := func(sum [sha256.Size]byte) bool { return s.contentName(sum) == v.Content }
		if c.p.Deletes != nil && !c.p.Deletes(path, holds) {
			c.freeze(path, "is gone from the root, and was not deleted: every machine keeps it")
			c.r.Lost = append(c.r.Lost, path)
			continue
		}
		deletions = append(deletions, Version{Path: path, Parents: []string{at}})
	}
	// The files this machine keeps, once what another machine changed is
	// adopted, but those left as they are: found by the independent review
	// of step 9b2, counted before the adoptions and with paths held here,
	// every file going was taken for some (wguards.go).
	kept := 0
	for path, id := range s.state.Local {
		if _, frozen := c.frozen[path]; frozen {
			continue
		}
		if v, ok := s.graph.Version(id); ok && v.Content != "" {
			kept++
		}
	}
	// A deletion and an arrival of the content it held are one rename, one
	// to one (design, item 13).
	byContent := map[string][]int{}
	for i, d := range deletions {
		prev, _ := s.graph.Version(d.Parents[0])
		byContent[prev.Content] = append(byContent[prev.Content], i)
	}
	paired := map[int]bool{}
	for _, a := range arrivals {
		if ds := byContent[a.Content]; len(ds) > 0 {
			byContent[a.Content] = ds[1:]
			paired[ds[0]] = true
			c.groups = append(c.groups, []Version{deletions[ds[0]], a})
			continue
		}
		c.groups = append(c.groups, []Version{a})
	}
	var alone []Version
	for i, d := range deletions {
		if !paired[i] {
			alone = append(alone, d)
		}
	}
	for _, d := range c.guardDeletions(alone, kept) {
		c.groups = append(c.groups, []Version{d})
	}
	// Files rewritten often wait, before the caps count (wrewrite.go).
	c.waitRewrites()
	// What an approval admits no more goes (wpreview.go).
	if err := c.pruneApproved(); err != nil {
		return err
	}
	// The sender's caps, before the first blob is stored (wsend.go). A
	// preview says what they would hold without an approval, and goes on as
	// an approved cycle would: with every group made.
	notes := len(c.r.Notes)
	c.made = slices.Clone(c.groups)
	if err := c.sendCaps(); err != nil {
		return err
	}
	if c.preview {
		c.kinds, c.stored = map[string]string{}, map[string]bool{}
		held := map[string]bool{} // the contents the group holds, or a version before carries
		for _, m := range []map[string]Version{s.graph.versions, s.graph.waiting} {
			for _, v := range m {
				held[v.Content] = true
			}
		}
		for _, g := range c.made {
			for _, v := range g {
				c.kinds[v.Path] = s.kindMade(g, v)
				c.stored[v.Path] = v.Content == "" || held[v.Content]
				held[v.Content] = true
			}
		}
		c.capsHold, c.r.NotSent, c.r.Notes, c.groups = c.r.NotSent, nil, c.r.Notes[:notes], c.made
		for path := range c.sendHeld {
			delete(c.frozen, path)
		}
		c.sendHeld = map[string]bool{}
	}
	// A first synchronization ends once nothing it made waits: found by the
	// independent review of step 11a, a file made again there, held by the
	// caps, was taken the next cycle for the deleted version it held, and
	// removed. And only once a scan read the whole root: found by the
	// independent review of step 12's design, a first scan cut at its
	// deadline ended it, and from the next cycle a stale copy went up as a
	// conflict and a file made again was removed. It ends once what this
	// cycle made is published (run).
	c.settle = len(c.r.NotSent) == 0 && c.whole
	return nil
}

// placed returns the newest version of path whose content, size and time
// are the file's: what a write puts in place.
func (c *wrun) placed(path, content string, f workspace.File) string {
	g := c.s.graph
	var found []string
	for _, id := range g.byPath[path] {
		if v := g.versions[id]; v.Content == content && v.Size == f.Size && v.Time == f.ModTime {
			found = append(found, id)
		}
	}
	return newest(g, found)
}

// heldBefore returns the newest version of path whose content is content:
// "" for none.
func (c *wrun) heldBefore(path, content string) string {
	g := c.s.graph
	var found []string
	for _, id := range g.byPath[path] {
		if g.versions[id].Content == content {
			found = append(found, id)
		}
	}
	return newest(g, found)
}

// deletedHeads returns the heads of path, if every one is a deletion.
func (c *wrun) deletedHeads(path string) []string {
	heads := c.s.graph.Heads(path)
	for _, h := range heads {
		if v, _ := c.s.graph.Version(h); v.Content != "" {
			return nil
		}
	}
	return heads
}

// adopt returns the version of path, descending from at, whose content is
// content (a deletion for "") and that no other such descends from: the
// disk holds a version already known, as after a cycle stopped between a
// write and keeping it. With nothing at the path, only a head is adopted.
func (c *wrun) adopt(path, at, content string) string {
	g := c.s.graph
	var found []string
	for _, id := range g.byPath[path] {
		v := g.versions[id]
		if v.Content != content {
			continue
		}
		if at == "" {
			if len(g.children[id]) == 0 {
				found = append(found, id)
			}
			continue
		}
		if g.ancestors(id)[at] {
			found = append(found, id)
		}
	}
	return newest(g, found)
}

// newest returns, of found, the one no other descends from, the smallest
// by id if several: "" for none.
func newest(g *Graph, found []string) string {
	slices.Sort(found)
	for _, id := range found {
		alone := true
		for _, other := range found {
			if other != id && g.ancestors(other)[id] {
				alone = false
				break
			}
		}
		if alone {
			return id
		}
	}
	return ""
}

func hexSum(h string) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != len(sum) {
		return sum, fmt.Errorf("reconcile: %q is not a SHA-256", h)
	}
	copy(sum[:], b)
	return sum, nil
}

// publish stores the blobs of what was made and publishes it, batch by
// batch (design, finding 5): a batch's blobs, then its records, then a
// commit, so the other machine sees work as it lands, and a cycle stopped
// between batches goes on from the next. A content a blob of this group
// already holds is not stored again (design, item 8).
func (c *wrun) publish(ctx context.Context) error {
	s := c.s
	if len(c.groups) == 0 {
		return nil
	}
	blobs := map[string]string{}
	for _, known := range []map[string]Version{s.graph.versions, s.graph.waiting} {
		for _, v := range known {
			if v.Content != "" {
				blobs[v.Content] = v.Blob
			}
		}
	}
	sent := map[string]bool{} // contents the group held before: none charged
	for content := range blobs {
		sent[content] = true
	}
	// One change, one number, however many cycles it takes to publish
	// (state.Change).
	if len(c.groups) > 0 && !s.state.Publishing {
		s.state.Change++
		s.state.Publishing = true
	}
	limit := cmp.Or(c.p.batchBytes, batchBytes)
	for len(c.groups) > 0 {
		// The merges a cycle made before its deadline are published past it
		// (wmergecycle.go, mergeAll); not past a person's stop.
		if c.late() && (!c.merging || c.stop.Load() || c.gaveOut.Load()) {
			return errCut
		}
		n, count := 0, 0
		var size int64
		for n < len(c.groups) {
			more := groupBytes(c.groups[n], blobs)
			if n > 0 && (count+len(c.groups[n]) > s.maxVersions || size+more > limit) {
				break
			}
			count += len(c.groups[n])
			size += more
			n++
		}
		batch := c.groups[:n]
		c.groups = c.groups[n:]
		failed, untried, err := c.storeAll(ctx, batch, blobs)
		if err != nil {
			return err
		}
		var ready [][]Version
		for _, group := range batch {
			ok := true
			for i, v := range group {
				if v.Content == "" {
					continue
				}
				// A content not stored before the cycle's time ran out: its
				// group goes next cycle, whole (design, step 12, R5).
				if untried[v.Content] {
					ok = false
					break
				}
				if why, bad := failed[v.Content]; bad {
					c.freeze(v.Path, why)
					// A merge's too: the first synchronization's end is decided
					// before the merges (run).
					c.storeFailed = true
					ok = false
					break
				}
				group[i].Blob = blobs[v.Content]
			}
			if ok {
				ready = append(ready, group)
			}
		}
		if err := c.crash("blob"); err != nil {
			return err
		}
		if !c.merging {
			c.countSent(ready, sent)
			// Each version sent is its path's change of this look, kept
			// with its records: a stop after them keeps when it went.
			for _, g := range ready {
				for _, v := range g {
					c.rewritten(v.Path, v.Content, true)
				}
			}
			if err := c.keepRewritten(); err != nil {
				return err
			}
		}
		if err := s.publish(ctx, ready, s.state.Change, !c.merging); err != nil {
			return err
		}
		for _, g := range ready {
			c.r.Published += len(g)
		}
		if err := c.crash("record"); err != nil {
			return err
		}
		// What was not tried goes next cycle: the loop's first check ends
		// this one.
		if err := s.store.commit(); err != nil {
			return err
		}
	}
	s.state.Publishing = false // all published: the next change takes the next number
	return nil
}

// groupBytes is how many bytes of contents no blob holds yet group stores.
func groupBytes(group []Version, blobs map[string]string) int64 {
	var n int64
	for _, v := range group {
		if _, known := blobs[v.Content]; v.Content != "" && !known {
			n += v.Size
		}
	}
	return n
}

// puts is how many contents a cycle seals and puts at once (design, item
// 9): one at a time, the laptop put 2,000 small files in 30 s.
const puts = 8

// storeAll stores, puts at once, the contents of batch that no blob of
// this group holds yet, each once, and keeps their names in blobs; it
// returns why each content it could not store was not, the contents it did
// not try because the cycle's time ran out or a person asked it to stop
// (merges go past the deadline, not past a stop: design, step 12, R5), and
// stops at an error that stops the cycle.
func (c *wrun) storeAll(ctx context.Context, batch [][]Version, blobs map[string]string) (map[string]string, map[string]bool, error) {
	var todo []string
	for _, group := range batch {
		for _, v := range group {
			if _, known := blobs[v.Content]; v.Content != "" && !known && !slices.Contains(todo, v.Content) {
				todo = append(todo, v.Content)
			}
		}
	}
	type result struct {
		content, blob string
		err           error
	}
	results := make([]result, len(todo))
	// The puts, and the reading back of a name taken, are cut at the
	// cycle's hard deadline (found by the independent review of step 13b:
	// a batch begun at the deadline ran on past the task's ten minutes).
	hard, endHard := c.hardContext(ctx)
	defer endHard()
	ctx, stop := context.WithCancel(hard)
	defer stop()
	slots := make(chan struct{}, puts)
	var wg sync.WaitGroup
	untried := map[string]bool{}
	for i, content := range todo {
		slots <- struct{}{}
		if c.late() && (!c.merging || c.stop.Load() || c.gaveOut.Load()) {
			<-slots
			for _, rest := range todo[i:] {
				untried[rest] = true
			}
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			var blob string
			var err error
			if m, ok := c.mergedFiles[content]; ok {
				blob, err = c.s.storeBlob(ctx, m.path, m.size, m.sum)
			} else {
				f := c.files[content]
				sum, _ := hexSum(f.Hash)
				blob, err = c.s.storeBlob(ctx, filepath.Join(c.p.Root, filepath.FromSlash(f.Path)), f.Size, sum)
			}
			err = asUntried(ctx, err)
			c.answered(err)
			results[i] = result{content, blob, err}
			if err != nil && !pathOnlyStore(err) {
				stop()
			}
		})
	}
	wg.Wait()
	failed := map[string]string{}
	var stopped error
	for _, r := range results {
		switch {
		case r.content == "":
			// Not tried.
		case r.err == nil:
			blobs[r.content] = r.blob
		case errors.Is(r.err, ledger.ErrChangedWhileRead) || errors.Is(r.err, fs.ErrNotExist):
			failed[r.content] = "it changed while it was read: the next cycle reads it again"
		case errors.Is(r.err, errUnreadable):
			// Found by the independent review of the cycle: a file held by
			// a program that shares no reading stopped every cycle while it
			// was held. It is left as it is, and published once it can be
			// read.
			failed[r.content] = r.err.Error()
		case errors.Is(r.err, remote.ErrConflict):
			failed[r.content] = "no name of its content is free on the remote: " + r.err.Error()
		case unanswered(r.err):
			// The remote did not take it now: its paths go with a later
			// cycle's publish (step 13, 13b).
			failed[r.content] = "the remote did not take it now: " + r.err.Error()
		default:
			// The error that stopped the puts, not a put it stopped: found by
			// the independent review, a stopped put's cancel hid the cause.
			if stopped == nil || errors.Is(stopped, context.Canceled) {
				stopped = r.err
			}
		}
	}
	if stopped != nil {
		return nil, nil, stopped
	}
	return failed, untried, nil
}

// pathOnlyStore tells whether err, storing a content, stops only that
// content's paths, not the cycle.
func pathOnlyStore(err error) bool {
	return errors.Is(err, ledger.ErrChangedWhileRead) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, remote.ErrConflict) ||
		errors.Is(err, errUnreadable) || unanswered(err)
}

// write writes here what the other machines published: every path with
// one head that is not the version here, whose file holds what this machine
// last took it for. Arrivals go before removals, so a rename's content is
// still here to be copied from (design, item 8). A path two machines
// changed apart is left as it is.
//
// Writing a file costs some 25 ms here (measured on the laptop, Defender
// on: a temp flushed, linked, checked): a first synchronization of 70,000
// files would take half an hour one at a time. So they are written by
// several writers at once, each folder by one of them, the folders made
// first one after another (design, finding 9); what each did is kept here
// one after another, as the store wants. Fetching a blob costs far more, a
// round trip of about 245 ms to R2: each writer has its next jobs' blobs
// fetched while it writes (wfetch.go; step 13, 13a).
func (c *wrun) write(ctx context.Context) error {
	s := c.s
	// The graph's paths again: the merges' copies are new (found by the
	// independent review of step 10's design).
	c.paths = s.graph.Paths()
	local := map[string]string{} // content name -> a file here that holds it
	for path, f := range c.disk {
		if sum, err := hexSum(f.Hash); err == nil {
			local[s.contentName(sum)] = path
		}
	}
	// The contents to arrive here, by the sender's cycle that made them, at
	// which paths: every head not here, of a path of two heads or frozen
	// too. A rename's removal waits for its arrival (wguards.go).
	arriving := map[string][]string{}
	var arrivals, removals []wjob
	for _, path := range c.paths {
		for _, h := range s.graph.Heads(path) {
			if h == s.state.Local[path] {
				continue
			}
			if v, _ := s.graph.Version(h); v.Content != "" {
				if o, ok := s.store.originOf(h); ok {
					key := arrivalKey(v.Content, o)
					arriving[key] = append(arriving[key], path)
				}
			}
		}
		if _, ok := c.frozen[path]; ok {
			continue
		}
		if _, ok := c.hold[path]; ok {
			continue
		}
		heads := s.graph.Heads(path)
		switch {
		case len(heads) == 0:
			continue
		case len(heads) > 1:
			c.freeze(path, "two machines changed it apart: it is left as it is here until they are merged")
			continue
		case heads[0] == s.state.Local[path]:
			continue
		}
		// A head whose content the file here holds, as Local left it (a merge
		// that kept this machine's content): it is in place, not written
		// again.
		if f, on := c.disk[path]; on {
			hv, _ := s.graph.Version(heads[0])
			at, _ := s.graph.Version(s.state.Local[path])
			if sum, err := hexSum(f.Hash); err == nil && hv.Content != "" && hv.Content == at.Content && at.Content == s.contentName(sum) {
				if err := c.wrote(path, heads[0], &f); err != nil {
					return err
				}
				continue
			}
		}
		job, ok := c.plan(path, heads[0])
		if !ok {
			continue
		}
		if job.v.Content != "" {
			arrivals = append(arrivals, job)
		} else {
			removals = append(removals, job)
		}
	}
	// The files this cycle would remove or write over, held back by the
	// caps or not: none of them is a file that stays (wguards.go). Found
	// by the independent review of step 9b3: an overwrite held back was
	// taken for a file that stays, and a rename's removal went.
	replaced := map[string]bool{}
	for _, j := range slices.Concat(arrivals, removals) {
		if j.expect != workspace.Absent {
			replaced[j.path] = true
		}
	}
	// The receiver's caps, before any folder is made (wcaps.go), and what
	// they decided saved before anything is written.
	guarded := s.guarded()
	arrivals, removals, err := c.capJobs(arrivals, removals, arriving)
	if err != nil {
		return err
	}
	if s.guarded() != guarded {
		if err := s.save(); err != nil {
			return err
		}
	}
	if c.preview {
		for _, j := range arrivals {
			c.plannedWrites = append(c.plannedWrites, PlannedWrite{Path: j.path, Size: j.v.Size, Over: j.expect != workspace.Absent})
		}
		// A removal of a path with no file here removes nothing.
		for _, j := range removals {
			if j.expect != workspace.Absent {
				c.plannedRemovals = append(c.plannedRemovals, j.path)
			}
		}
		return nil
	}
	for i := range arrivals {
		if c.late() {
			return errCut
		}
		dir, err := c.w.Folders(arrivals[i].path)
		if err != nil {
			c.freeze(arrivals[i].path, "its folder could not be made here: "+err.Error())
			arrivals[i].skip = true
			continue
		}
		arrivals[i].dir = dir
	}
	for i := range removals {
		removals[i].dir = parentOf(removals[i].path)
	}
	// Files new here first, then what writes over a file here, then what
	// removes one: a file written over or removed whose content arrives at
	// another path from the same change (a merge's conflict copy, a rename)
	// waits for that arrival (design, step 10, revision item 7).
	fresh := slices.DeleteFunc(slices.Clone(arrivals), func(j wjob) bool { return j.expect != workspace.Absent })
	over := slices.DeleteFunc(arrivals, func(j wjob) bool { return j.expect == workspace.Absent })
	if err := c.work(ctx, fresh, local); err != nil {
		return err
	}
	// The contents the files here that stay hold: none this cycle removes
	// or writes over, written or not.
	staying := map[string]int{}
	for path, f := range c.disk {
		if sum, err := hexSum(f.Hash); err == nil && !replaced[path] {
			staying[s.contentName(sum)]++
		}
	}
	// An overwrite waits only for an arrival at a path with no file here,
	// written before it: found by the independent review of step 10b, two
	// overwrites that swapped two files' contents each waited for the
	// other, for good. A content written over here and there is fetched
	// (do).
	toNew := map[string][]string{}
	for key, paths := range arriving {
		for _, p := range paths {
			if _, on := c.disk[p]; !on {
				toNew[key] = append(toNew[key], p)
			}
		}
	}
	if err := c.work(ctx, c.awaitArrivals(over, toNew, staying), local); err != nil {
		return err
	}
	return c.work(ctx, c.awaitArrivals(removals, arriving, staying), local)
}

// wjob is a path to write or remove here.
type wjob struct {
	path, head string
	v          Version
	expect     string
	// dir is the path's folder, as the disk names it: the writer that
	// writes in it is told by its fold.
	dir  string
	skip bool
	// sender is the change of another machine the job is counted for, and
	// counted what it does there: a removal or an overwrite (wcaps.go).
	sender  string
	counted tally
}

// wdone is what a writer did of a job: the file it put in place, or why
// the path is left as it is, or an error that stops the cycle.
type wdone struct {
	job   wjob
	file  workspace.File
	err   error
	fatal error
}

// writers is how many writers write at once.
const writers = 8

// plan returns the job of writing path's head here, if the file there is
// what this machine last took it for; else the path is left as it is.
func (c *wrun) plan(path, head string) (wjob, bool) {
	s := c.s
	v, _ := s.graph.Version(head)
	job := wjob{path: path, head: head, v: v, expect: workspace.Absent}
	if v.Size > c.p.BlobLimit {
		c.freeze(path, fmt.Sprintf("it holds %d bytes, more than the %d kept here", v.Size, c.p.BlobLimit))
		return job, false
	}
	if f, on := c.disk[path]; on {
		at, _ := s.graph.Version(s.state.Local[path])
		sum, err := hexSum(f.Hash)
		if err != nil || at.Content != s.contentName(sum) {
			c.freeze(path, "it changed here as well: it is left as it is until the change is published")
			return job, false
		}
		job.expect = f.Hash
	} else if at, ok := s.graph.Version(s.state.Local[path]); ok && at.Content != "" && !c.gone[path] {
		c.freeze(path, "its state here cannot be told now")
		return job, false
	}
	return job, true
}

// work does jobs with several writers, each folder by one, the folders put
// in queues by load, and keeps what each did, one after another. Each
// writer looks fetchWindow jobs ahead and has their blobs fetched (fx); it
// writes its jobs in their order. A cycle past its deadline gives no writer
// another job; an error that stops the cycle stops every writer; no fetch
// or temp outlives the pass.
func (c *wrun) work(ctx context.Context, jobs []wjob, local map[string]string) error {
	queues := queuesByLoad(jobs, writers)
	// Every writer made before any starts: one that cannot be made stops the
	// pass before a job is done, with no writer left running.
	ws := make([]*workspace.Writer, len(queues))
	for i, queue := range queues {
		if len(queue) == 0 {
			continue
		}
		w, err := workspace.NewWriter(c.p.Root, c.rules)
		if err != nil {
			for _, made := range ws {
				if made != nil {
					_ = made.Close()
				}
			}
			return err
		}
		ws[i] = w
	}
	// How many jobs take each blob from its blob, for a fetch to be kept
	// until the last of them (fetches.needs).
	needs := map[string]int{}
	for _, queue := range queues {
		for _, j := range queue {
			if c.needsBlob(j, local) {
				needs[j.v.Blob]++
			}
		}
	}
	ctx, stop := context.WithCancel(ctx)
	fetchCtx, endFetches := c.hardContext(ctx)
	fx := c.newFetches(fetchCtx, needs)
	defer func() {
		stop()
		fx.close()
		endFetches()
	}()
	done := make(chan wdone)
	var wg sync.WaitGroup
	for i, queue := range queues {
		if len(queue) == 0 {
			continue
		}
		w := ws[i]
		wg.Go(func() {
			defer func() { _ = w.Close() }()
			// next is the first job the look ahead has not looked at; it looks
			// at fetchWindow jobs from the one written, and stops, in order,
			// at the first whose blob finds no room.
			next := 0
			for i, j := range queue {
				if ctx.Err() != nil || c.late() {
					return
				}
				for next = max(next, i); next < len(queue) && next < i+fetchWindow; next++ {
					if c.needsBlob(queue[next], local) && !fx.ahead(queue[next]) {
						break
					}
				}
				select {
				case done <- c.do(ctx, w, j, local, fx):
				case <-ctx.Done():
					return
				}
			}
		})
	}
	go func() {
		wg.Wait()
		close(done)
	}()
	var first error
	for d := range done {
		if first != nil {
			continue
		}
		if err := c.finish(d); err != nil {
			first = err
			stop()
		}
	}
	if first != nil {
		return first
	}
	if c.late() {
		return errCut
	}
	return ctx.Err()
}

// do writes or removes job's path with w, as one writer; it touches nothing
// of the cycle's but what it reads.
func (c *wrun) do(ctx context.Context, w *workspace.Writer, j wjob, local map[string]string, fx *fetches) wdone {
	if j.v.Content == "" {
		if j.expect != workspace.Absent {
			if err := w.Remove(j.path, j.expect); err != nil {
				return wdone{job: j, err: err}
			}
		}
		return wdone{job: j}
	}
	data, closeData, here, err := c.content(ctx, j, local, fx)
	if d, stop := contentFailed(j, err); stop {
		return d
	}
	f, err := c.put(w, j, data, closeData)
	// Copied from a file here that a write of this cycle changed meanwhile
	// (two files swapped, a chain of renames): fetched instead. Found by the
	// independent review of step 9b2: the write was refused, and the
	// content was nowhere here until the next cycle.
	if here && errors.Is(err, errNotItsContent) {
		data, closeData, _, err = c.content(ctx, j, nil, fx)
		if d, stop := contentFailed(j, err); stop {
			return d
		}
		f, err = c.put(w, j, data, closeData)
	}
	return wdone{job: j, file: f, err: err}
}

// contentFailed tells what a content that could not be had does to job j:
// withheld, or the cycle stopped.
func contentFailed(j wjob, err error) (wdone, bool) {
	switch {
	case err == nil:
		return wdone{}, false
	case errors.Is(err, fs.ErrNotExist):
		return wdone{job: j, err: errNotArrived}, true
	case unanswered(err):
		// The remote did not give it now: the file waits for a later cycle
		// (step 13, 13b), as one not arrived.
		return wdone{job: j, err: err}, true
	case errors.Is(err, errBlobUnread) || errors.Is(err, remote.ErrTooLarge):
		// Found by the independent review of the cycle: one blob a remote
		// damaged stopped every cycle; it withholds one file, not every
		// other (as memory's errUnusable).
		return wdone{job: j, err: err}, true
	}
	return wdone{job: j, fatal: err}, true
}

// put writes data, j's content, at j's path with w, checked to be it.
func (c *wrun) put(w *workspace.Writer, j wjob, data io.Reader, closeData func() error) (workspace.File, error) {
	s := c.s
	f, err := w.Write(workspace.Put{Path: j.path, Data: data, Zone: j.v.Zone, Expect: j.expect, Time: j.v.Time,
		Check: func(sum [sha256.Size]byte) error {
			if s.contentName(sum) != j.v.Content {
				return errNotItsContent
			}
			return nil
		}})
	if cerr := closeData(); err == nil && cerr != nil {
		err = cerr
	}
	return f, err
}

// finish keeps what a writer did: the path's version here and its file, in
// one entry (design, durable order, "write"); or the path left as it is,
// said.
func (c *wrun) finish(d wdone) error {
	if d.fatal != nil {
		return d.fatal
	}
	if d.err != nil {
		c.freeze(d.job.path, "it could not be written here: "+d.err.Error())
		return nil //nolint:nilerr // a path not written is left as it is and said; the cycle goes on
	}
	// A stop here leaves the file placed and not kept: found by the
	// independent review, the tests' stops came only after the keeping.
	if err := c.crash("written"); err != nil {
		return err
	}
	var f *workspace.File
	c.rewritten(d.job.path, d.job.v.Content, false)
	if d.job.v.Content == "" {
		if d.job.expect != workspace.Absent {
			c.r.Removed = append(c.r.Removed, d.job.path)
		}
	} else {
		c.r.Written = append(c.r.Written, d.job.path)
		c.arrived[d.job.v.Content] = true
		if d.file.Hash != "" {
			f = &d.file
		}
	}
	// What the job did for its sender's change is kept with it, but for a
	// change of no known origin, which is never kept (wcaps.go).
	counted := d.job.counted
	if d.job.sender == "" {
		counted = tally{}
	}
	if err := c.s.store.wroteFor(c.s.state, d.job.path, d.job.head, f, d.job.sender, counted); err != nil {
		return err
	}
	return c.crash("write")
}

// errNotArrived reports a content whose blob is not on the remote yet.
var errNotArrived = errors.New("its content has not arrived yet")

// parentOf is the folder of path, "" for the root.
func parentOf(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[:i]
	}
	return ""
}

// errNotItsContent reports a content that is not the one its version names.
var errNotItsContent = errors.New("its content is not the one its version names")

// content returns a reader of job j's content: a file here that holds it,
// copied, or its blob, fetched (design, item 8), through fx, often ahead of
// the writer (step 13, 13a). The blob is opened here, by the writer, when
// it writes j. With local nil, a copy from a file here failed: the blob is
// fetched for j though fx did not count it.
func (c *wrun) content(ctx context.Context, j wjob, local map[string]string, fx *fetches) (io.Reader, func() error, bool, error) {
	counted := local != nil && c.needsBlob(j, local)
	v := j.v
	// A merge this cycle made, from the file it was kept in: checked as a
	// file here is, and fetched if it is not that content.
	if m, ok := c.mergedFiles[v.Content]; ok && local != nil {
		f, err := os.Open(m.path)
		if err == nil {
			return f, f.Close, true, nil
		}
	}
	if path, ok := local[v.Content]; ok {
		f, err := atomicfile.OpenNow(filepath.Join(c.p.Root, filepath.FromSlash(c.disk[path].Path)))
		if err == nil {
			return f, f.Close, true, nil
		}
	}
	e := fx.take(j, counted)
	select {
	case <-e.done:
	case <-ctx.Done():
		// The pass ends: what e holds goes with it (fetches.close).
		return nil, nil, false, ctx.Err()
	}
	if e.err != nil {
		fx.release(e)
		return nil, nil, false, e.err
	}
	rc, _, err := c.s.openFetched(e.path, v.Blob, c.p.BlobLimit)
	if err != nil {
		fx.release(e)
		return nil, nil, false, err
	}
	return rc, func() error {
		err := rc.Close()
		fx.release(e)
		return err
	}, false, nil
}

// wrote keeps, in one entry, that path is now version id here and what its
// file is (design, durable order, "write").
func (c *wrun) wrote(path, id string, f *workspace.File) error {
	if err := c.s.store.wrote(c.s.state, path, id, f); err != nil {
		return err
	}
	return c.crash("write")
}
