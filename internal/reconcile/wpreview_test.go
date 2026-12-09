package reconcile

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/remote"
)

// Step 12b: a preview, a cycle that never ran, and its approval (design 21,
// decisions 1 to 6, revision R2 to R4, R8, R14).

// gated is w's policy as a machine's own is: its cycles wait for an
// approval.
func (w wstation) gated() WorkspacePolicy {
	p := w.policy()
	p.ungated = false
	return p
}

// preview runs w's preview under p.
func (w wstation) preview(t *testing.T, p WorkspacePolicy) WorkspacePlan {
	t.Helper()
	plan, err := WorkspacePreview(ctx, w.Machine, p)
	if err != nil {
		t.Fatalf("preview on %s: %v", w.Identity.Machine[:8], err)
	}
	return plan
}

// approve previews w under p and approves what it saw.
func (w wstation) approve(t *testing.T, p WorkspacePolicy) WorkspacePlan {
	t.Helper()
	plan := w.preview(t, p)
	if err := Approve(w.Machine, w.root, plan.Manifest, plan.Manifest.Code()); err != nil {
		t.Fatal(err)
	}
	return plan
}

// treeOf returns every file below dir, by its path there, with a digest of
// its bytes.
func treeOf(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	out := map[string][32]byte{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() {
			out[rel+"/"] = [32]byte{}
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[rel] = sha256.Sum256(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A preview changes no byte of this machine's state, its root or the
// remote, whatever it meets: records to read, a rule head to take, files
// the rules hold, caps, a merge, a store with a torn tail, a temp left in
// the state, writer temps in the root. Its copy of the state goes after.
func TestAPreviewChangesNothing(t *testing.T) {
	t.Parallel()
	l, m, remoteDir := workspacePair(t)
	laptop, pc := markedStation(t, l), markedStation(t, m)
	laptop.put(t, "a.md", "1\n2\n3\n4\n5\n")
	laptop.put(t, "big.bin", strings.Repeat("x", 3000))
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, ".rukiignore", "*.log\n")
	laptop.put(t, "a.md", "one\n2\n3\n4\n5\n")
	laptop.cycle(t)
	pc.put(t, "a.md", "1\n2\n3\n4\nfive\n")
	pc.put(t, "new.md", "the PC's own\n")
	pc.put(t, ".env", "SECRET=1\n")
	pc.put(t, "app.log", "a log\n")
	pc.put(t, ".tmp-ABCDEFGHIJKLMNOPQRSTUVWXYZ", "a writer's temp, as a stopped cycle leaves one\n")
	if err := os.WriteFile(filepath.Join(pc.State, ".tmp-left"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(pc.State, "store")
	if _, err := os.Stat(store); err != nil {
		t.Fatalf("no store at %s: %v", store, err)
	}
	f, err := os.OpenFile(store, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte{0, 0, 7, 1, 2}); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	before := []map[string][32]byte{treeOf(t, pc.State), treeOf(t, pc.root), treeOf(t, remoteDir)}
	p := pc.policy()
	p.MaxNewFiles = 1
	plan := pc.preview(t, p)
	after := []map[string][32]byte{treeOf(t, pc.State), treeOf(t, pc.root), treeOf(t, remoteDir)}
	for i, what := range []string{"state", "root", "remote"} {
		if !maps.Equal(before[i], after[i]) {
			t.Errorf("the preview changed the %s", what)
		}
	}
	if _, err := os.Stat(pc.State + ".preview"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the preview's copy is still there: %v", err)
	}
	if plan.Report.Read == 0 || len(plan.Report.Merged) != 1 || len(plan.Send) == 0 {
		t.Errorf("the preview: read %d, merged %v, send %v", plan.Report.Read, plan.Report.Merged, plan.Send)
	}
}

// What a preview says the next cycle sends, writes, removes, merges and
// copies, it does, once approved: in one cycle, or in two when the first
// one's scan is cut.
func TestAPreviewSaysWhatTheNextCycleDoes(t *testing.T) {
	t.Parallel()
	for _, cut := range []bool{false, true} {
		laptop, pc := workspaceStations(t)
		laptop.put(t, "a.md", "a\n")
		for _, text := range []string{"first\n", "second\n"} {
			laptop.put(t, "b.md", text)
			laptop.cycle(t)
		}
		laptop.put(t, "n.bin", "the laptop's\n")
		laptop.put(t, "gone.md", "to go\n")
		laptop.cycle(t)
		laptop.remove(t, "gone.md")
		laptop.cycle(t)
		pc.put(t, "b.md", "first\n")        // an older copy: written over
		pc.put(t, "n.bin", "the PC's\n")    // never agreed: a conflict copy
		pc.put(t, "c.md", "the PC's own\n") // new
		pc.put(t, ".env", "SECRET=1\n")     // kept out
		plan := pc.approve(t, pc.gated())
		var r WorkspaceReport
		if cut {
			p := pc.gated()
			p.Deadline, p.scanBy = time.Hour, -time.Second
			first, err := WorkspaceCycle(ctx, pc.Machine, p)
			if err != nil || !first.Cut {
				t.Fatalf("the cut cycle: %+v, %v", first, err)
			}
			r = first
		}
		next, err := WorkspaceCycle(ctx, pc.Machine, pc.gated())
		if err != nil {
			t.Fatal(err)
		}
		r.Published += next.Published
		r.Written = append(r.Written, next.Written...)
		r.Removed = append(r.Removed, next.Removed...)
		r.Merged = append(r.Merged, next.Merged...)
		r.Kept = append(r.Kept, next.Kept...)
		r.Copies = append(r.Copies, next.Copies...)
		var written []string
		for _, w := range plan.Write {
			written = append(written, w.Path)
		}
		slices.Sort(written)
		slices.Sort(r.Written)
		if r.Published != plan.Report.Published || !slices.Equal(written, r.Written) || !slices.Equal(plan.Remove, r.Removed) ||
			!slices.Equal(plan.Report.Merged, r.Merged) || !slices.Equal(plan.Report.Kept, r.Kept) || !slices.Equal(plan.Report.Copies, r.Copies) {
			t.Errorf("cut %v: the preview said published %d, wrote %v, removed %v, merged %v, kept whole %v, copies %v; the cycle published %d, wrote %v, removed %v, merged %v, kept whole %v, copies %v",
				cut, plan.Report.Published, written, plan.Remove, plan.Report.Merged, plan.Report.Kept, plan.Report.Copies, r.Published, r.Written, r.Removed, r.Merged, r.Kept, r.Copies)
		}
		if len(plan.Report.Copies) != 1 || len(plan.KeptOut) != 1 || plan.KeptOut[0].Path != ".env" || !strings.HasPrefix(plan.KeptOut[0].Why, "a secret") {
			t.Errorf("cut %v: copies %v, kept out %+v", cut, plan.Report.Copies, plan.KeptOut)
		}
		if len(plan.Apart) != 1 || plan.Apart[0].Path != "n.bin" || len(plan.Apart[0].Sides) != 2 {
			t.Fatalf("cut %v: apart %+v", cut, plan.Apart)
		}
		sides := map[string]int64{}
		for _, side := range plan.Apart[0].Sides {
			sides[side.Machine] = side.Size
			if side.Time.IsZero() || side.Deleted {
				t.Errorf("cut %v: a side %+v", cut, side)
			}
		}
		if sides[laptop.Identity.Machine] != 13 || sides[pc.Identity.Machine] != 9 {
			t.Errorf("cut %v: the sides of n.bin: %v", cut, sides)
		}
		kinds := map[string]string{}
		for _, v := range plan.Send {
			kinds[v.Path] = v.Kind
		}
		if kinds["c.md"] != "new" || kinds["n.bin"] != "new" || len(kinds) != 2 {
			t.Errorf("cut %v: sends %v", cut, kinds)
		}
	}
}

// Every machine waits for its own approval: a cycle before refuses, a
// preview of nothing to send is approved as any.
func TestEveryMachineWaitsForItsApproval(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	for _, w := range []wstation{laptop, pc} {
		if _, err := WorkspaceCycle(ctx, w.Machine, w.gated()); !errors.Is(err, ErrNotApproved) {
			t.Errorf("a cycle before an approval: %v", err)
		}
	}
	laptop.approve(t, laptop.gated())
	if r, err := WorkspaceCycle(ctx, laptop.Machine, laptop.gated()); err != nil || r.Published != 1 || r.Approved != 1 {
		t.Errorf("the laptop approved: %+v, %v", r, err)
	}
	if _, err := WorkspaceCycle(ctx, pc.Machine, pc.gated()); !errors.Is(err, ErrNotApproved) {
		t.Errorf("the PC, not approved: %v", err)
	}
	plan := pc.approve(t, pc.gated())
	if len(plan.Manifest.Entries) != 0 || len(plan.Write) != 1 {
		t.Errorf("the PC's preview: %+v", plan)
	}
	if r, err := WorkspaceCycle(ctx, pc.Machine, pc.gated()); err != nil || len(r.Written) != 1 {
		t.Errorf("the PC approved: %+v, %v", r, err)
	}
	if st, err := Inspect(pc.Identity, pc.State); err != nil || st.Approved != plan.Manifest.Code() || st.ApprovedAt.IsZero() || st.ApprovedLeft != 0 {
		t.Errorf("status: %q at %v, %d left, %v", st.Approved, st.ApprovedAt, st.ApprovedLeft, err)
	}
}

// An approval sends what it named out of the caps, uncounted, over as many
// cycles as it takes; a file new since, or one changed since, goes through
// the caps as any.
func TestAnApprovalSendsWhatItNamedOutOfTheCaps(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 30 {
		laptop.put(t, fmt.Sprintf("f%02d.md", i), fmt.Sprintf("file %d\n", i))
	}
	caps := laptop.gated()
	caps.MaxNewFiles, caps.DayVersions = 5, 10
	plan := laptop.approve(t, caps)
	if len(plan.Manifest.Entries) != 30 || len(plan.CapsHold) != 30 || plan.Report.Published != 30 {
		t.Fatalf("the preview: %d to send, %d the caps would hold, %d published once approved", len(plan.Manifest.Entries), len(plan.CapsHold), plan.Report.Published)
	}
	laptop.put(t, "f00.md", "changed since\n")
	for i := range 6 {
		laptop.put(t, fmt.Sprintf("later%d.md", i), "new since\n")
	}
	cut := caps
	cut.Deadline, cut.scanBy = time.Hour, -time.Second
	if r, err := WorkspaceCycle(ctx, laptop.Machine, cut); err != nil || r.Published != 0 {
		t.Fatalf("the cut cycle: %+v, %v", r, err)
	}
	r, err := WorkspaceCycle(ctx, laptop.Machine, caps)
	if err != nil || r.Published != 29 || r.Approved != 29 || len(r.NotSent) != 7 || !slices.Contains(r.NotSent, "f00.md") {
		t.Fatalf("approved: published %d, %d as approved, not sent %v: %v", r.Published, r.Approved, r.NotSent, err)
	}
	s := openSession(t, laptop.Machine)
	used, day, left := s.state.SendUsed, s.state.SendDay, len(s.store.approved)
	s.close()
	if used.NewFiles != 0 || len(day) != 0 || left != 0 {
		t.Errorf("counted %+v, the day %v, %d approved left", used, day, left)
	}
}

// An approval is of what was seen: another code, another machine's
// preview, another group's or root's, or a format unknown, is refused.
func TestAnApprovalIsRefusedWhenItShould(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	plan := laptop.preview(t, laptop.gated())
	m := plan.Manifest
	if err := Approve(laptop.Machine, laptop.root, m, "0000-0000"); !errors.Is(err, ErrApproval) {
		t.Errorf("another code: %v", err)
	}
	if err := Approve(laptop.Machine, laptop.root, m, strings.ToLower(strings.ReplaceAll(m.Code(), "-", ""))); err != nil {
		t.Errorf("the code typed in lower case, no dash: %v", err)
	}
	if err := Approve(pc.Machine, laptop.root, m, m.Code()); !errors.Is(err, ErrApproval) {
		t.Errorf("another machine's preview, of the same root: %v", err)
	}
	other := m
	other.Group = strings.Repeat("0", 64)
	if err := Approve(laptop.Machine, laptop.root, other, other.Code()); !errors.Is(err, ErrApproval) {
		t.Errorf("another group's preview: %v", err)
	}
	other = m
	other.Root = t.TempDir()
	if err := Approve(laptop.Machine, laptop.root, other, other.Code()); !errors.Is(err, ErrApproval) {
		t.Errorf("another root's preview: %v", err)
	}
	other = m
	other.Format = 2
	if err := Approve(laptop.Machine, laptop.root, other, other.Code()); !errors.Is(err, ErrApproval) {
		t.Errorf("a preview of another format: %v", err)
	}
	for name, made := range map[string]time.Time{"more than a day old": time.Now().Add(-25 * time.Hour), "dated past the clock": time.Now().Add(2 * time.Minute)} {
		other = m
		other.Made = made.Unix()
		if err := Approve(laptop.Machine, laptop.root, other, other.Code()); !errors.Is(err, ErrApproval) {
			t.Errorf("a preview %s: %v", name, err)
		}
	}
	other = m
	other.Whole = false
	if err := Approve(laptop.Machine, laptop.root, other, other.Code()); !errors.Is(err, ErrApproval) {
		t.Errorf("a preview not whole: %v", err)
	}
	if other := m; other.Code() == (Manifest{Format: m.Format, Machine: m.Machine, Group: m.Group, Root: m.Root}).Code() {
		t.Error("a manifest's code does not depend on what it names")
	}
}

// What an approval named goes from it once it names it no more: sent,
// changed, gone, held by a rule, or past seven days.
func TestAnApprovalLetsGoOfWhatItNoLongerNames(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for _, f := range []string{"sent.md", "changed.md", "gone.md", "held.log", "kept.md"} {
		laptop.put(t, f, f+"\n")
	}
	laptop.approve(t, laptop.gated())
	left := func() map[string]sendEntry {
		s := openSession(t, laptop.Machine)
		defer s.close()
		return maps.Clone(s.store.approved)
	}
	if n := len(left()); n != 5 {
		t.Fatalf("approved %d", n)
	}
	laptop.put(t, "changed.md", "changed\n")
	laptop.remove(t, "gone.md")
	laptop.put(t, ".rukiignore", "*.log\n")
	if _, err := WorkspaceCycle(ctx, laptop.Machine, laptop.gated()); err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(left())); len(got) != 0 {
		t.Errorf("still approved: %v", got)
	}
	// Past seven days, what was approved goes through the caps.
	laptop.put(t, "late.md", "late\n")
	laptop.approve(t, laptop.gated())
	s := openSession(t, laptop.Machine)
	s.state.ApprovedAt = time.Now().Add(-8 * 24 * time.Hour).UnixNano()
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	s.close()
	q := laptop.gated()
	q.MaxNewFiles = 0
	r, err := WorkspaceCycle(ctx, laptop.Machine, q)
	if err != nil || r.Approved != 0 || !slices.ContainsFunc(r.CycleNotes, func(n string) bool { return strings.Contains(n, "over seven days old") }) {
		t.Errorf("an approval past seven days: %+v, %v", r, err)
	}
}

// A root in doubt marked with force takes the approval back: its preview
// is to be approved again before a cycle runs.
func TestAForcedMarkInDoubtTakesTheApprovalBack(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 10 {
		laptop.put(t, fmt.Sprintf("f%d.md", i), "f\n")
	}
	laptop.approve(t, laptop.gated())
	if _, err := WorkspaceCycle(ctx, laptop.Machine, laptop.gated()); err != nil {
		t.Fatal(err)
	}
	if r, err := MarkRoot(ctx, laptop.Machine, laptop.root, false); err != nil || r.Unapproved {
		t.Fatalf("a sound root marked: %+v, %v", r, err)
	}
	for i := range 5 {
		laptop.remove(t, fmt.Sprintf("f%d.md", i))
	}
	r, err := MarkRoot(ctx, laptop.Machine, laptop.root, true)
	if err != nil || !r.Marked || !r.Unapproved {
		t.Fatalf("a root in doubt marked with force: %+v, %v", r, err)
	}
	if _, err := WorkspaceCycle(ctx, laptop.Machine, laptop.gated()); !errors.Is(err, ErrNotApproved) {
		t.Errorf("a cycle after: %v", err)
	}
}

// A preview names what it keeps out, folders by name, and why.
func TestAPreviewNamesWhatItKeepsOut(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "app/.env", "SECRET=1\n")
	laptop.put(t, "repo/.git/HEAD", "ref: refs/heads/main\n")
	laptop.put(t, "repo/x.go", "package x\n")
	laptop.put(t, "big.bin", strings.Repeat("b", 2048))
	laptop.put(t, "a.md", "a\n")
	p := laptop.gated()
	p.BlobLimit = 1024
	plan := laptop.preview(t, p)
	got := map[string]KeptOut{}
	for _, k := range plan.KeptOut {
		got[k.Path] = k
	}
	if k := got["app/.env"]; !strings.HasPrefix(k.Why, "a secret") || k.Folder || k.Size != 9 {
		t.Errorf(".env: %+v", k)
	}
	if k := got["repo"]; !k.Folder || k.Why != "a repository" {
		t.Errorf("repo: %+v", k)
	}
	if k := got["big.bin"]; k.Size != 2048 {
		t.Errorf("big.bin: %+v", k)
	}
	if len(plan.Send) != 1 || plan.Send[0].Path != "a.md" {
		t.Errorf("sends %+v", plan.Send)
	}
}

// A preview's remote refuses every write.
func TestAPreviewsRemoteRefusesWrites(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	r := readOnly(laptop.Remote)
	if err := r.Put(ctx, "logs/x/1", []byte("x")); !errors.Is(err, errPreviewWrite) {
		t.Errorf("Put: %v", err)
	}
	st, ok := r.(remote.Streamer)
	if !ok {
		t.Fatalf("a folder's read-only remote is a %T", r)
	}
	if err := st.PutFile(ctx, "blobs/x", strings.NewReader("x"), 1, sha256.Sum256([]byte("x"))); !errors.Is(err, errPreviewWrite) {
		t.Errorf("PutFile: %v", err)
	}
}

// A preview's copy of the state is its own, beside the state; one a
// stopped preview left goes once a day old, and one that may be another's
// running preview stays.
func TestAPreviewSweepsTheCopiesStoppedPreviewsLeft(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	old, fresh := laptop.State+previewSuffix+"old", laptop.State+previewSuffix+"fresh"
	for _, d := range []string{old, fresh} {
		if err := os.MkdirAll(filepath.Join(d, "x"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	back := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(old, back, back); err != nil {
		t.Fatal(err)
	}
	laptop.preview(t, laptop.gated())
	if _, err := os.Stat(old); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a copy a day old: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("a copy of now: %v", err)
	}
	copies, _ := filepath.Glob(laptop.State + previewSuffix + "*")
	if len(copies) != 1 {
		t.Errorf("copies left: %v", copies)
	}
}

// What an approval sends holds nothing else back: a file new since, under
// the caps, goes beside it.
func TestAnApprovedSendHoldsNothingElse(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 30 {
		laptop.put(t, fmt.Sprintf("f%02d.md", i), fmt.Sprintf("file %d\n", i))
	}
	caps := laptop.gated()
	caps.MaxNewFiles = 5
	laptop.approve(t, caps)
	laptop.put(t, "later.md", "new since\n")
	r, err := WorkspaceCycle(ctx, laptop.Machine, caps)
	if err != nil || r.Published != 31 || r.Approved != 30 || len(r.NotSent) != 0 {
		t.Errorf("published %d, %d as approved, not sent %v: %v", r.Published, r.Approved, r.NotSent, err)
	}
}

// A preview stops at a root marked by another machine or group, as a cycle
// does: a cycle moving the marker on beside it is all it lets pass.
func TestAPreviewStopsAtARootNotThisMachines(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	laptop.cycle(t)
	mark, found, err := readRootMark(laptop.root)
	if err != nil || !found {
		t.Fatalf("the laptop's marker: %v", err)
	}
	for name, m := range map[string]rootMark{
		"another machine's": {Format: 1, Group: mark.Group, Machine: pc.Identity.Machine, Cycle: mark.Cycle + 5},
		"another group's":   {Format: 1, Group: strings.Repeat("0", 64), Machine: mark.Machine, Cycle: mark.Cycle + 5},
	} {
		if err := writeRootMark(laptop.root, m); err != nil {
			t.Fatal(err)
		}
		if _, err := WorkspacePreview(ctx, laptop.Machine, laptop.policy()); !errors.Is(err, ErrRoot) {
			t.Errorf("a root marked as %s: %v", name, err)
		}
	}
	ahead := mark
	ahead.Cycle += 5
	if err := writeRootMark(laptop.root, ahead); err != nil {
		t.Fatal(err)
	}
	if _, err := WorkspacePreview(ctx, laptop.Machine, laptop.policy()); err != nil {
		t.Errorf("a root a cycle moved on: %v", err)
	}
}

// What a rule holds goes from an approval even in a cycle whose scan was
// cut, which lets go of nothing it did not read.
func TestAnApprovalLetsGoOfWhatARuleHoldsInACutCycle(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "held.log", "a log\n")
	laptop.put(t, "d/kept.md", "kept\n")
	laptop.approve(t, laptop.gated())
	laptop.put(t, ".rukiignore", "*.log\n")
	p := laptop.gated()
	p.Deadline, p.scanBy = time.Hour, -time.Second
	if r, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil || !r.Cut {
		t.Fatalf("the cut cycle: %+v, %v", r, err)
	}
	s := openSession(t, laptop.Machine)
	defer s.close()
	if _, held := s.store.approved["held.log"]; held || len(s.store.approved) != 1 {
		t.Errorf("approved after a cut cycle with held.log held: %v", s.store.approved)
	}
}

// A preview says which versions store nothing new: a move, a content the
// group holds, one a version before it in the list carries; and a folder
// held here whose files the group keeps is not said kept out.
func TestAPreviewSaysWhatStoresNothingNew(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a.md", "moved\n")
	laptop.put(t, "lib/x.md", "kept\n")
	laptop.cycle(t)
	if err := os.Mkdir(filepath.Join(laptop.root, "to"), 0o700); err != nil {
		t.Fatal(err)
	}
	laptop.rename(t, "a.md", "to/a.md")
	laptop.put(t, "c.md", "twice\n")
	laptop.put(t, "d.md", "twice\n")
	laptop.put(t, ".rukiignore", "lib/\n")
	plan := laptop.preview(t, laptop.gated())
	stored := map[string]bool{}
	for _, v := range plan.Send {
		stored[v.Path] = v.Stored
	}
	if !stored["a.md"] || !stored["to/a.md"] || stored["c.md"] == stored["d.md"] || stored[".rukiignore"] {
		t.Errorf("stored: %v", stored)
	}
	for _, k := range plan.KeptOut {
		if k.Path == "lib" {
			t.Errorf("a folder whose files the group keeps is said kept out: %+v", k)
		}
	}
}
