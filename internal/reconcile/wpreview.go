package reconcile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// A preview and its approval (design, step 12, decisions 1 to 5 and their
// revision R2 to R4, R8, R14). A preview is a cycle that never ran: the
// cycle's own steps run on a copy of this machine's state, as it would run
// once approved, with nothing put on the remote and nothing written in the
// root; what it would send, keep out, write and merge is said. Its manifest,
// the versions it would send, is what a person approves, by its code: those
// versions go as admitted, out of the sender's caps, and a machine never
// approved runs no cycle at all (ErrNotApproved). The bucket never deletes.

// ErrNotApproved is a cycle refused because no person approved a preview of
// this machine's: its first synchronization, or its root marked again.
var ErrNotApproved = errors.New("reconcile: this machine's cycles wait for a person to approve a preview of what they would send")

// ErrApproval is an approval refused: why is said.
var ErrApproval = errors.New("reconcile: not approved")

// approvalLife is how long an approval admits what it named: past it, what
// was not sent yet goes through the caps (R8). previewLife is how long a
// preview may be approved after it was made: an older one is not what the
// root holds now (found by the independent review of step 12b: one from a
// shell's history was approved again).
const (
	approvalLife = 7 * 24 * time.Hour
	previewLife  = 24 * time.Hour
)

// PlannedVersion is a version a preview's cycle would send.
type PlannedVersion struct {
	Path string
	// Kind is what it is: "new", "edit", "restored", "made again",
	// "deletion", "moved", "moved away".
	Kind string
	Size int64
	// Zone is its Mark of the Web, 0 for none.
	Zone int
	// Stored is set when its content needs no storing: the group holds it
	// already, or a version before it in the list carries it.
	Stored bool
}

// PlannedWrite is a file a preview's cycle would write here.
type PlannedWrite struct {
	Path string
	Size int64
	// Over is set when it writes over a file here.
	Over bool
}

// KeptOut is a path under the root the scan holds and the group does not
// track: a folder (Folder set, not looked into) or a file, and why.
type KeptOut struct {
	Path   string
	Why    string
	Folder bool
	Size   int64
}

// ManifestEntry is a version a manifest names: its path, content ("" for a
// deletion) and size.
type ManifestEntry struct {
	Path    string `json:"path"`
	Content string `json:"content,omitempty"`
	Size    int64  `json:"size,omitempty"`
}

// Manifest is what a preview would send, as a person approves it: the
// machine, its group, its root, when it was made, whether its scan read the
// whole root, and the versions.
type Manifest struct {
	Format  int    `json:"format"`
	Machine string `json:"machine"`
	Group   string `json:"group"`
	Root    string `json:"root"`
	// Made is when the preview was made, in Unix seconds; Whole is set when
	// its scan was cut by no deadline: a preview that did not read the
	// whole root is not approved (found by the independent review of step
	// 12b: approved, it opened the gate to what it never listed).
	Made    int64           `json:"made"`
	Whole   bool            `json:"whole"`
	Entries []ManifestEntry `json:"entries"`
}

// manifestFormat is the format of a manifest this program writes.
const manifestFormat = 1

// Code is the manifest's code, as a person types it to approve it: the
// first 8 hex of the digest of its canonical bytes, as XXXX-XXXX.
func (m Manifest) Code() string {
	c := m
	c.Entries = slices.Clone(m.Entries)
	slices.SortFunc(c.Entries, func(a, b ManifestEntry) int { return strings.Compare(a.Path, b.Path) })
	data, _ := json.Marshal(c)
	sum := sha256.Sum256(data)
	h := strings.ToUpper(hex.EncodeToString(sum[:4]))
	return h[:4] + "-" + h[4:]
}

// normalCode returns a code as a person may type it, as Code gives it.
func normalCode(code string) string {
	c := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code))
	if len(c) != 8 {
		return code
	}
	return c[:4] + "-" + c[4:]
}

// PlannedApart is a path changed on two machines apart, and its sides.
type PlannedApart struct {
	Path  string
	Sides []PlannedSide
}

// PlannedSide is one side of a path changed apart: the machine that sent
// it (this one's, or one of the others'), its size and time, and whether it
// is a deletion.
type PlannedSide struct {
	Machine string
	Size    int64
	Time    time.Time
	Deleted bool
}

// WorkspacePlan is what a cycle would do once its preview is approved.
type WorkspacePlan struct {
	// Report is the cycle's report as it would be: Published counts what
	// would be sent; Written and Removed are empty (see Write and Remove).
	Report WorkspaceReport
	// Send are the versions it would send, every one made here; CapsHold,
	// the paths of those the sender's caps would hold without an approval.
	Send     []PlannedVersion
	CapsHold []string
	// KeptOut are the paths under the root kept out by the rules and
	// markers, which the group does not track; Unknown, what the scan could
	// not tell; Problems, what it said of paths.
	KeptOut  []KeptOut
	Unknown  []string
	Problems []string
	// Write and Remove are what it would write and remove here.
	Write  []PlannedWrite
	Remove []string
	// Apart are the paths two machines changed apart, never agreed on
	// included (a first synchronization onto files already there), each
	// side as it is before they are merged.
	Apart []PlannedApart
	// Manifest is what a person approves.
	Manifest Manifest
}

// WorkspacePreview runs, on a copy of m's state, the cycle a sync would
// run once approved, and returns what it would do. Nothing is put on the
// remote, nothing written in the root, and m's state is only read; the
// copy is removed after. It takes no lock: a cycle may run meanwhile, and
// the copy is its state as a stop would leave it.
func WorkspacePreview(ctx context.Context, m Machine, p WorkspacePolicy) (WorkspacePlan, error) {
	if err := p.check(); err != nil {
		return WorkspacePlan{}, err
	}
	if m.Class != ledger.Workspace {
		return WorkspacePlan{}, fmt.Errorf("reconcile: a preview is of a workspace, not of the %s", className(m.Class))
	}
	if !storeExists(m.State) {
		return WorkspacePlan{}, ErrNoState
	}
	// A copy of its own, beside the state: two previews at once do not
	// share one (found by the independent review of step 12b); one a
	// stopped preview left is swept once a day old.
	sweepPreviews(m.State)
	copied, err := os.MkdirTemp(filepath.Dir(m.State), filepath.Base(m.State)+previewSuffix)
	if err != nil {
		return WorkspacePlan{}, fmt.Errorf("reconcile: %w", err)
	}
	defer func() { _ = os.RemoveAll(copied) }()
	if err := copyState(m.State, copied); err != nil {
		return WorkspacePlan{}, err
	}
	dry := m
	dry.State, dry.Remote = copied, readOnly(m.Remote)
	s, err := open(dry)
	if err != nil {
		return WorkspacePlan{}, err
	}
	defer s.close()
	s.dry = true
	s.release = p.release()
	// What the caps would hold is said without any approval in force:
	// found by the independent review of step 12b, an earlier approval
	// made it say none (in the copy alone).
	s.store.approved = map[string]sendEntry{}
	if p.versions > 0 {
		s.maxVersions = p.versions
	}
	p.NoWait, p.LetSend = true, false
	c := newRun(s, p, nil)
	c.preview = true
	defer c.dropMerged()
	err = c.run(ctx)
	if errors.Is(err, errCut) {
		c.r.Cut = true
		err = nil
	}
	if err != nil {
		return WorkspacePlan{}, err
	}
	c.closeReport()
	plan := WorkspacePlan{Report: c.r, CapsHold: c.capsHold, Unknown: c.scanned.Unknown, Write: c.plannedWrites, Remove: c.plannedRemovals, Apart: c.apart}
	for _, pr := range c.scanned.Problems {
		plan.Problems = append(plan.Problems, pr.Path+": "+pr.Problem)
	}
	// A folder held here whose files the group keeps is not "never sent":
	// the report's Held says it (found by the independent review of step
	// 12c).
	var kept []string
	for _, p := range c.paths {
		if c.tracked(p) {
			kept = append(kept, workspace.Fold(p))
		}
	}
	slices.Sort(kept)
	for _, h := range c.scanned.Held {
		if c.tracked(h.Path) || h.Path == workspace.RootMarker || anyBelow(kept, workspace.Fold(h.Path)) {
			continue
		}
		k := KeptOut{Path: h.Path, Why: h.Why.String()}
		if info, err := os.Lstat(filepath.Join(p.Root, filepath.FromSlash(h.Path))); err == nil {
			k.Folder, k.Size = info.IsDir(), info.Size()
			if k.Folder {
				k.Size = 0
			}
		}
		plan.KeptOut = append(plan.KeptOut, k)
	}
	plan.Manifest = Manifest{Format: manifestFormat, Machine: m.Identity.Machine, Group: s.ownGroup(), Root: p.Root,
		Made: time.Now().Unix(), Whole: !c.r.Cut}
	for _, g := range c.made {
		for _, v := range g {
			plan.Send = append(plan.Send, PlannedVersion{Path: v.Path, Kind: c.kinds[v.Path], Size: v.Size, Zone: v.Zone, Stored: c.stored[v.Path]})
			plan.Manifest.Entries = append(plan.Manifest.Entries, ManifestEntry{Path: v.Path, Content: v.Content, Size: v.Size})
		}
	}
	return plan, nil
}

// kindMade names what version v of group g, made here, is, before it is
// published (found by the independent review of step 12b: after, an edit
// found itself, and was called restored).
func (s *session) kindMade(g []Version, v Version) string {
	moved := len(g) == 2 && g[0].Content == "" && g[1].Content != ""
	switch {
	case moved && v.Content == "":
		return "moved away"
	case moved:
		return "moved"
	case v.Content == "":
		return "deletion"
	}
	deletedOnly := len(v.Parents) > 0
	for _, parent := range v.Parents {
		if pv, _ := s.graph.Version(parent); pv.Content != "" {
			deletedOnly = false
		}
	}
	switch {
	case deletedOnly:
		return "made again"
	case len(v.Parents) == 0:
		return "new"
	case s.restoredVersion(v):
		return "restored"
	}
	return "edit"
}

// Approve keeps manifest as approved by a person who typed code: the
// versions it names go, as they are, out of the sender's caps, until sent
// or changed, or for seven days; and a machine never approved may now run
// its cycles. The manifest must be of m, its group and root.
func Approve(m Machine, root string, manifest Manifest, code string) error {
	if m.Class != ledger.Workspace {
		return fmt.Errorf("reconcile: an approval is of a workspace, not of the %s", className(m.Class))
	}
	if manifest.Format != manifestFormat {
		return fmt.Errorf("%w: a preview of format %d: run workspace preview again", ErrApproval, manifest.Format)
	}
	if normalCode(code) != manifest.Code() {
		return fmt.Errorf("%w: %s is not the code of the last preview: approve what you saw, or run workspace preview again", ErrApproval, code)
	}
	made := time.Unix(manifest.Made, 0)
	switch {
	case !manifest.Whole:
		return fmt.Errorf("%w: the preview stopped before it read the whole root, so it does not list all a cycle would send: run workspace preview again, with no deadline", ErrApproval)
	case time.Since(made) > previewLife:
		return fmt.Errorf("%w: the preview was made %s, more than a day ago: run workspace preview again", ErrApproval, made.Format(time.DateTime))
	case time.Until(made) > time.Minute:
		return fmt.Errorf("%w: the preview is dated %s, past this machine's clock: run workspace preview again", ErrApproval, made.Format(time.DateTime))
	}
	s, err := open(m)
	if err != nil {
		return err
	}
	defer s.close()
	switch {
	case manifest.Machine != m.Identity.Machine:
		return fmt.Errorf("%w: the preview is of another machine", ErrApproval)
	case manifest.Group != s.ownGroup():
		return fmt.Errorf("%w: the preview is of another group", ErrApproval)
	case !sameRoot(manifest.Root, root):
		return fmt.Errorf("%w: the preview is of the root %s, not %s", ErrApproval, manifest.Root, root)
	}
	approved := map[string]sendEntry{}
	for _, e := range manifest.Entries {
		approved[e.Path] = sendEntry{Content: e.Content, Size: e.Size}
	}
	// The set first, then the code: a stop between leaves the gate as it
	// was (R8).
	if err := s.store.keepApproved(approved); err != nil {
		return err
	}
	s.state.Approved, s.state.ApprovedAt = manifest.Code(), time.Now().UnixNano()
	return s.save()
}

// sameRoot tells whether a and b name one folder, as the file system folds.
func sameRoot(a, b string) bool {
	_, ok := below(a, b)
	_, back := below(b, a)
	return ok && back
}

// pruneApproved lets go of what an approval admitted that it admits no more
// (R8): sent (this machine's version holds it), changed or gone, held by the
// rules, or approved more than seven days ago.
func (c *wrun) pruneApproved() error {
	s := c.s
	if len(s.store.approved) == 0 {
		return nil
	}
	approved := maps.Clone(s.store.approved)
	expired := time.Since(time.Unix(0, s.state.ApprovedAt)) > approvalLife
	for path, e := range approved {
		lv, _ := s.graph.Version(s.state.Local[path])
		f, on := c.disk[path]
		sum, _ := hexSum(f.Hash)
		switch {
		case expired:
		case s.state.Local[path] != "" && lv.Content == e.Content:
		case within(path, c.heldHere):
		case on && (e.Content == "" || f.Hash != "" && s.contentName(sum) != e.Content):
		case !on && e.Content != "" && !c.scanCut && !within(path, c.unknownHere):
		default:
			continue
		}
		delete(approved, path)
	}
	if expired {
		c.r.CycleNotes = append(c.r.CycleNotes, fmt.Sprintf("the approval of %s is over seven days old: what it named and was not sent goes through the caps", s.state.Approved))
	}
	if len(approved) == len(s.store.approved) {
		return nil
	}
	return s.store.keepApproved(approved)
}

// approvedGroup tells whether every version of g is as an approval named it.
func (s *session) approvedGroup(g []Version) bool {
	for _, v := range g {
		if e, ok := s.store.approved[v.Path]; !ok || e != (sendEntry{Content: v.Content, Size: v.Size}) {
			return false
		}
	}
	return len(g) > 0
}

// previewSuffix ends the name of a preview's copy of the state, beside it.
const previewSuffix = ".preview-"

// sweepPreviews removes the copies of state that previews left more than a
// day ago (a preview stopped hard), and leaves the others: a preview may be
// running.
func sweepPreviews(state string) {
	copies, _ := filepath.Glob(state + previewSuffix + "*")
	for _, c := range copies {
		if info, err := os.Lstat(c); err == nil && info.IsDir() && time.Since(info.ModTime()) > previewLife {
			_ = os.RemoveAll(c)
		}
	}
}

// copyState copies the state folder from into to, a folder made for it:
// every file but the lock and temp files, a store being appended to as far
// as it was.
func copyState(from, to string) error {
	return filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		name := d.Name()
		switch {
		case d.IsDir() && (name == "merges" && rel != "."):
			return fs.SkipDir
		case d.IsDir():
			return os.MkdirAll(target, 0o700)
		case !d.Type().IsRegular() || name == lockFile || strings.HasPrefix(name, atomicfile.TempPrefix):
			return nil
		}
		return copyFile(p, target)
	})
}

func copyFile(from, to string) (err error) {
	src, err := atomicfile.Open(from)
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // a copy of this machine's own state, made in a folder made for it
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	defer func() {
		if cerr := dst.Close(); err == nil {
			err = cerr
		}
	}()
	if _, err := io.Copy(dst, src); err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	return nil
}

// errPreviewWrite is a preview that tried to change the remote: a defect,
// which stops it.
var errPreviewWrite = errors.New("reconcile: a preview tried to write to the remote")

// readOnly returns r refusing every write: a preview reads the remote and
// changes nothing there, whatever step a later version adds.
func readOnly(r remote.Remote) remote.Remote {
	if st, ok := r.(remote.Streamer); ok {
		return readOnlyStreamer{readOnlyRemote{r}, st}
	}
	return readOnlyRemote{r}
}

type readOnlyRemote struct{ remote.Remote }

func (readOnlyRemote) Put(context.Context, string, []byte) error { return errPreviewWrite }

type readOnlyStreamer struct {
	readOnlyRemote
	st remote.Streamer
}

func (r readOnlyStreamer) Stat(ctx context.Context, name string) (remote.Info, error) {
	return r.st.Stat(ctx, name)
}

func (readOnlyStreamer) PutFile(context.Context, string, io.ReaderAt, int64, [32]byte) error {
	return errPreviewWrite
}

func (r readOnlyStreamer) GetTo(ctx context.Context, name string, limit int64, sink remote.Sink) (remote.Info, error) {
	return r.st.GetTo(ctx, name, limit, sink)
}

// sayApart keeps, for a preview, the paths left with two heads or more and
// each head as it is: what the merges then make of them is in the report.
func (c *wrun) sayApart() {
	s := c.s
	for _, path := range s.graph.Paths() {
		heads := s.graph.Heads(path)
		if len(heads) < 2 {
			continue
		}
		a := PlannedApart{Path: path}
		for _, h := range heads {
			v, _ := s.graph.Version(h)
			side := PlannedSide{Machine: s.m.Identity.Machine, Size: v.Size, Deleted: v.Content == ""}
			if v.Time != 0 {
				side.Time = time.Unix(0, v.Time)
			}
			if o, ok := s.store.originOf(h); ok {
				side.Machine = o.Machine
			}
			a.Sides = append(a.Sides, side)
		}
		c.apart = append(c.apart, a)
	}
}
