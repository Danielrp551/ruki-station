package reconcile

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// restorePolicy is a restore into w's root.
func restorePolicy(w wstation) RestorePolicy {
	return RestorePolicy{Root: w.root, BlobLimit: 64 << 20}
}

// versionsOn returns what w knows of p's versions.
func versionsOn(t *testing.T, w wstation, p string) PathVersions {
	t.Helper()
	v, err := Versions(w.Identity, w.State, p, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// idOf returns the id of the version of p on w that holds text.
func idOf(t *testing.T, w wstation, p, text string) string {
	t.Helper()
	content := shortName(contentNameOn(t, w.Machine, text))
	for _, v := range versionsOn(t, w, p).Versions {
		if v.Content == content {
			return v.ID
		}
	}
	t.Fatalf("no version of %s holds %q", p, text)
	return ""
}

// A path's versions are listed by its fold, each before those it came
// from, with what each is, who sent it, and marks; its conflict copies; and,
// for a folder, what was deleted below it.
func TestVersionsListAPathsHistory(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "docs/a.md", "one\n")
	laptop.put(t, "docs/gone.md", "gone\n")
	laptop.put(t, "keep.md", "k\n")
	laptop.cycle(t)
	laptop.put(t, "docs/a.md", "two\n")
	laptop.remove(t, "docs/gone.md")
	laptop.cycle(t)
	pc.cycle(t)
	v := versionsOn(t, pc, "DOCS/A.md")
	if v.Path != "docs/a.md" || len(v.Versions) != 2 {
		t.Fatalf("versions %+v", v)
	}
	newest, first := v.Versions[0], v.Versions[1]
	if newest.Kind != "edit" || !newest.Here || !newest.Head || newest.Machine != laptop.Identity.Machine || !slices.Equal(newest.Parents, []string{first.ID}) {
		t.Errorf("the newest: %+v", newest)
	}
	if first.Kind != "new" || first.Here || first.Head || !first.Restorable || first.Content != shortName(contentNameOn(t, pc.Machine, "one\n")) {
		t.Errorf("the first: %+v", first)
	}
	if small, err := Versions(pc.Identity, pc.State, "docs/a.md", 1); err != nil || small.Versions[1].Restorable {
		t.Errorf("a version past the size kept here is said restorable: %+v, %v", small.Versions, err)
	}
	if d := versionsOn(t, pc, "docs"); !slices.Equal(d.Deleted, []string{"docs/gone.md"}) || len(d.Versions) != 0 {
		t.Errorf("below docs: %+v", d)
	}
	if g := versionsOn(t, pc, "docs/gone.md"); len(g.Versions) != 2 || g.Versions[0].Kind != "deletion" {
		t.Errorf("a deleted file's: %+v", g.Versions)
	}
}

// A version restored in place is written with the time it is written, and
// the next cycle sends it as a change, never held for it by the caps.
func TestAVersionRestoredInPlaceIsSentNextCycle(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.put(t, "b.md", "b\n")
	laptop.cycle(t)
	laptop.put(t, "a.md", "two\n")
	laptop.cycle(t)
	before := time.Now().Add(-2 * time.Second)
	r, err := Restore(ctx, laptop.Machine, restorePolicy(laptop), "a.md", idOf(t, laptop, "a.md", "one\n"))
	if err != nil || !slices.Equal(r.Wrote, []string{"a.md"}) {
		t.Fatalf("restore: %+v, %v", r, err)
	}
	info, err := os.Stat(filepath.Join(laptop.root, "a.md"))
	if err != nil || laptop.files(t)["a.md"] != "one\n" || info.ModTime().Before(before) {
		t.Fatalf("restored: %q, dated %v: %v", laptop.files(t)["a.md"], info.ModTime(), err)
	}
	// Another edit beside it, past a cap of one edit: it waits, the restored
	// file goes.
	laptop.put(t, "b.md", "edited\n")
	if r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.MaxEdits = 1 }, false); !slices.Equal(r.NotSent, []string{"b.md"}) || r.Published != 1 {
		t.Errorf("the next cycle: %+v", r)
	}
	pc.cycle(t)
	if got := pc.files(t)["a.md"]; got != "one\n" {
		t.Errorf("the PC holds %q", got)
	}
}

// A restore in place never writes over a change not sent, nor where the path
// has a version this machine has not taken in: it says why, and writes
// nothing.
func TestARestoreInPlaceIsRefusedOverWhatItWouldLose(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.cycle(t)
	laptop.put(t, "a.md", "two\n")
	laptop.cycle(t)
	one := idOf(t, laptop, "a.md", "one\n")
	laptop.put(t, "a.md", "not sent\n")
	if _, err := Restore(ctx, laptop.Machine, restorePolicy(laptop), "a.md", one); !errors.Is(err, ErrRestore) || !strings.Contains(err.Error(), "changed here since") {
		t.Errorf("over a change not sent: %v", err)
	}
	if got := laptop.files(t)["a.md"]; got != "not sent\n" {
		t.Errorf("the change not sent became %q", got)
	}
	laptop.put(t, "a.md", "two\n")
	pc.cycle(t)
	pc.put(t, "a.md", "the PC's\n")
	pc.cycle(t)
	if err := readAndSave(t, laptop.Machine); err != nil { // the PC's taken in, not written
		t.Fatal(err)
	}
	if _, err := Restore(ctx, laptop.Machine, restorePolicy(laptop), "a.md", one); !errors.Is(err, ErrRestore) || !strings.Contains(err.Error(), "not taken in") {
		t.Errorf("with a head not taken in: %v", err)
	}
}

// A version restored to another file: outside the root, a file made there,
// never over one, never in the program's own folder; below the root, a new
// file of the workspace, never one the group keeps.
func TestAVersionRestoredToAnotherFile(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.put(t, "b.md", "b\n")
	laptop.cycle(t)
	laptop.put(t, "a.md", "two\n")
	laptop.cycle(t)
	one := idOf(t, laptop, "a.md", "one\n")
	elsewhere := t.TempDir()
	p := restorePolicy(laptop)
	p.To = filepath.Join(elsewhere, "a-then.md")
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", one); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(p.To); err != nil || string(data) != "one\n" {
		t.Errorf("written elsewhere: %q, %v", data, err)
	}
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", one); !errors.Is(err, ErrRestore) {
		t.Errorf("over a file there: %v", err)
	}
	p.To, p.Refused = filepath.Join(elsewhere, "own", "a.md"), []string{filepath.Join(elsewhere, "own")}
	if err := os.Mkdir(filepath.Join(elsewhere, "own"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", one); !errors.Is(err, ErrRestore) || !strings.Contains(err.Error(), "a folder this program keeps") {
		t.Errorf("into the program's own folder: %v", err)
	}
	p.Refused = nil
	p.To = filepath.Join(laptop.root, "b.md")
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", one); !errors.Is(err, ErrRestore) || laptop.files(t)["b.md"] != "b\n" {
		t.Errorf("over a file the group keeps: %v", err)
	}
	p.To = filepath.Join(laptop.root, "a-then.md")
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", one); err != nil || laptop.files(t)["a-then.md"] != "one\n" {
		t.Errorf("a new file of the workspace: %v", err)
	}
	if r := laptop.cycle(t); r.Published != 1 {
		t.Errorf("the next cycle sends it: %+v", r)
	}
}

// A deleted file restored comes back, made again, the next cycle sending it.
func TestADeletedFileRestoredComesBack(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.put(t, "keep.md", "k\n")
	laptop.cycle(t)
	laptop.remove(t, "a.md")
	laptop.cycle(t)
	if _, err := Restore(ctx, laptop.Machine, restorePolicy(laptop), "a.md", idOf(t, laptop, "a.md", "one\n")); err != nil {
		t.Fatal(err)
	}
	if r := laptop.cycle(t); r.Published != 1 {
		t.Errorf("the next cycle: %+v", r)
	}
	if v := versionsOn(t, laptop, "a.md").Versions; len(v) != 3 || v[0].Kind != "made again" {
		t.Errorf("its versions: %+v", v)
	}
	pc.cycle(t)
	if got := pc.files(t)["a.md"]; got != "one\n" {
		t.Errorf("the PC holds %q", got)
	}
}

// What the caps held is put back as this machine last sent it, what they
// held never sent; a new file held is left as it is, said, never removed (a
// first synchronization held is no mistake to undo).
func TestWhatTheCapsHeldIsPutBack(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	putMany(t, laptop, "docs", 3)
	laptop.cycle(t)
	for i := range 3 {
		laptop.put(t, fmt.Sprintf("docs/f%03d.md", i), "a mistake\n")
	}
	laptop.put(t, "docs/new.md", "new and held\n")
	caps := func(p *WorkspacePolicy) { p.DayVersions = 1 }
	if r := sendCycle(t, laptop, caps, false); len(r.NotSent) != 4 {
		t.Fatalf("held back %v", r.NotSent)
	}
	r, err := RestoreHeld(ctx, laptop.Machine, restorePolicy(laptop), "docs")
	if err != nil || len(r.Wrote) != 3 || len(r.Removed) != 0 || !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.HasPrefix(n, "1 new file held left as they are") }) {
		t.Fatalf("put back: %+v, %v", r, err)
	}
	files := laptop.files(t)
	for i := range 3 {
		if got := files[fmt.Sprintf("docs/f%03d.md", i)]; got != "f\n" {
			t.Errorf("f%03d holds %q", i, got)
		}
	}
	if files["docs/new.md"] != "new and held\n" {
		t.Error("the new file held was not left as it is")
	}
	if st, err := Inspect(laptop.Identity, laptop.State); err != nil || !slices.Equal(st.NotSent, []string{"docs/new.md"}) {
		t.Errorf("status lists %v unsent: %v", st.NotSent, err)
	}
	// The day's budget counts the three files sent at first: widened, the
	// new file goes alone.
	if r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.DayVersions = 10 }, false); len(r.NotSent) != 0 || r.Published != 1 {
		t.Errorf("the next cycle sends the new file alone: %+v", r)
	}
}

// Every file the group deleted below a folder comes back as it was, sent
// the next cycle, never held for it by the caps.
func TestFilesDeletedBelowAFolderComeBack(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for i := range 3 {
		laptop.put(t, fmt.Sprintf("docs/f%d.md", i), fmt.Sprintf("f%d\n", i))
	}
	laptop.put(t, "keep.md", "k\n")
	laptop.cycle(t)
	for i := range 3 {
		laptop.remove(t, fmt.Sprintf("docs/f%d.md", i))
	}
	laptop.cycle(t)
	r, err := RestoreDeleted(ctx, laptop.Machine, restorePolicy(laptop), "docs")
	if err != nil || len(r.Wrote) != 3 {
		t.Fatalf("brought back: %+v, %v", r, err)
	}
	if r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.MaxEdits = 1 }, false); len(r.NotSent) != 0 || r.Published != 3 {
		t.Errorf("the next cycle: %+v", r)
	}
	pc.cycle(t)
	same(t, laptop, pc)
}

// A restore checks the root's marker first, takes a version by a unique
// prefix of its id, never a deletion, and never writes a path the rules
// hold.
func TestARestoreIsRefusedWhereItShouldBe(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.put(t, "keep.md", "k\n")
	laptop.cycle(t)
	laptop.remove(t, "a.md")
	laptop.cycle(t)
	p := restorePolicy(laptop)
	vs := versionsOn(t, laptop, "a.md").Versions
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", vs[0].ID); !errors.Is(err, ErrRestore) || !strings.Contains(err.Error(), "deletion") {
		t.Errorf("a deletion's id: %v", err)
	}
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", "zzzz"); !errors.Is(err, ErrRestore) {
		t.Errorf("no such id: %v", err)
	}
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", ""); !errors.Is(err, ErrRestore) {
		t.Errorf("no id: %v", err)
	}
	if _, err := Restore(ctx, laptop.Machine, p, "nothing.md", "ab"); !errors.Is(err, ErrRestore) {
		t.Errorf("a path never kept: %v", err)
	}
	laptop.put(t, workspace.IgnoreFile, "a.md\n")
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", vs[1].ID); !errors.Is(err, ErrRestore) || !strings.Contains(err.Error(), "held here") {
		t.Errorf("a path the rules hold: %v", err)
	}
	laptop.remove(t, workspace.IgnoreFile)
	if err := os.Remove(filepath.Join(laptop.root, workspace.RootMarker)); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", vs[1].ID); !errors.Is(err, ErrRoot) {
		t.Errorf("a root not marked: %v", err)
	}
}

// A prefix that names two versions, or none given, restores nothing.
func TestAnIDMustNameOneVersion(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "one.md", "only\n")
	// Ids are hex: of 17 versions, two begin with the same character.
	for i := range 17 {
		laptop.put(t, "a.md", fmt.Sprintf("version %d\n", i))
		laptop.cycle(t)
	}
	p := restorePolicy(laptop)
	if _, err := Restore(ctx, laptop.Machine, p, "one.md", ""); !errors.Is(err, ErrRestore) {
		t.Errorf("no id, for a path of one version: %v", err)
	}
	seen := map[string]bool{}
	shared := ""
	for _, v := range versionsOn(t, laptop, "a.md").Versions {
		if seen[v.ID[:1]] {
			shared = v.ID[:1]
			break
		}
		seen[v.ID[:1]] = true
	}
	if shared == "" {
		t.Fatal("no two of 17 versions share a first character")
	}
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", shared); !errors.Is(err, ErrRestore) || !strings.Contains(err.Error(), "names") {
		t.Errorf("a prefix of two versions: %v", err)
	}
}

// A deletion the caps held, restored in place, is said held no more, and a
// file deleted after it was rewritten in each of the last looks, brought
// back, does not wait to settle.
func TestWhatIsRestoredIsNeitherHeldNorWaiting(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "keep.md", "k\n")
	laptop.put(t, "a.md", "a\n")
	laptop.put(t, "b.md", "b\n")
	laptop.cycle(t)
	laptop.remove(t, "a.md")
	laptop.remove(t, "b.md")
	if r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.MaxDeleted = 1 }, false); len(r.NotSent) != 2 {
		t.Fatalf("held back %v", r.NotSent)
	}
	if _, err := Restore(ctx, laptop.Machine, restorePolicy(laptop), "a.md", idOf(t, laptop, "a.md", "a\n")); err != nil {
		t.Fatal(err)
	}
	if st, err := Inspect(laptop.Identity, laptop.State); err != nil || slices.Contains(st.NotSent, "a.md") {
		t.Errorf("status lists %v unsent: %v", st.NotSent, err)
	}
	for i := range 2 {
		laptop.put(t, "docs/state.json", strings.Repeat("x", i+1))
		rewriteCycle(t, laptop, time.Hour)
	}
	laptop.remove(t, "docs/state.json")
	rewriteCycle(t, laptop, time.Hour)
	if _, err := RestoreDeleted(ctx, laptop.Machine, restorePolicy(laptop), "docs"); err != nil {
		t.Fatal(err)
	}
	if r := rewriteCycle(t, laptop, time.Hour); len(r.Rewriting) != 0 || !slices.Contains(sentPaths(t, laptop), "docs/state.json") {
		t.Errorf("brought back, the next cycle: %+v", r)
	}
}

// sentPaths returns the paths whose version here is the group's head.
func sentPaths(t *testing.T, w wstation) []string {
	t.Helper()
	s, err := open(w.Machine)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	var out []string
	for p, id := range s.state.Local {
		if heads := s.graph.Heads(p); len(heads) == 1 && heads[0] == id {
			out = append(out, p)
		}
	}
	return out
}

// A version whose blob holds another content is never written to another
// file: checked before it is made there.
func TestARestoreToElsewhereChecksTheContent(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a.md", "1\n")
	laptop.cycle(t)
	content := []byte("what the blob holds\n")
	path, sum := onDisk(t, content)
	s, err := open(laptop.Machine)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.readLogs(ctx); err != nil {
		s.close()
		t.Fatal(err)
	}
	blob, err := s.storeBlob(ctx, path, int64(len(content)), sum)
	if err != nil {
		s.close()
		t.Fatal(err)
	}
	lying := Version{Path: "a.md", Parents: []string{s.state.Local["a.md"]}, Blob: blob, Size: int64(len(content)), Time: 1e18,
		Content: s.contentName(sha256.Sum256([]byte("what the version says\n")))}
	err = s.publish(ctx, [][]Version{{lying}}, s.state.Change+1, false)
	s.close()
	if err != nil {
		t.Fatal(err)
	}
	p := restorePolicy(laptop)
	p.To = filepath.Join(t.TempDir(), "a.md")
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", shortName(laptop.graphID(t, lying))); err == nil {
		t.Error("a content not its version's was restored")
	}
	if _, err := os.Stat(p.To); err == nil {
		t.Error("a content not its version's was made elsewhere")
	}
}

// graphID returns the id w's group gives v.
func (w wstation) graphID(t *testing.T, v Version) string {
	t.Helper()
	s, err := open(w.Machine)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	return s.graph.ID(v)
}

// --deleted takes a folder, never the root; leaves out a file moved (what it
// held lives on at another path) and one with a file there now, saying why.
func TestDeletedLeavesOutWhatItShould(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "keep.md", "k\n")
	laptop.put(t, "docs/moved.md", "moved\n")
	laptop.put(t, "docs/there.md", "there\n")
	laptop.cycle(t)
	if err := os.Mkdir(filepath.Join(laptop.root, "elsewhere"), 0o700); err != nil {
		t.Fatal(err)
	}
	laptop.rename(t, "docs/moved.md", "elsewhere/moved.md")
	laptop.remove(t, "docs/there.md")
	laptop.cycle(t)
	laptop.put(t, "docs/there.md", "a new file there, not sent\n")
	p := restorePolicy(laptop)
	if _, err := RestoreDeleted(ctx, laptop.Machine, p, ""); !errors.Is(err, ErrRestore) {
		t.Errorf("the root: %v", err)
	}
	r, err := RestoreDeleted(ctx, laptop.Machine, p, "docs")
	if err != nil {
		t.Fatal(err)
	}
	said := strings.Join(r.Notes, "; ")
	if len(r.Wrote)+len(r.Failed) != 0 || !strings.Contains(said, "1 file left out: moved") || !strings.Contains(said, "1 file left out: a file is there") {
		t.Errorf("--deleted docs: %+v", r)
	}
}

// A move held is put back whole whichever name comes first: its file where
// it was first, then its new name removed.
func TestAMoveToANameBeforeItsOwnIsPutBackWhole(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "z/f.md", "moved\n")
	laptop.put(t, "keep.md", "k\n")
	laptop.cycle(t)
	if err := os.Mkdir(filepath.Join(laptop.root, "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	laptop.rename(t, "z/f.md", "a/f.md")
	if r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.DayVersions = 1 }, false); len(r.NotSent) != 2 {
		t.Fatalf("held back %v", r.NotSent)
	}
	r, err := RestoreHeld(ctx, laptop.Machine, restorePolicy(laptop), "a")
	if err != nil {
		t.Fatal(err)
	}
	files := laptop.files(t)
	_, atA := files["a/f.md"]
	if files["z/f.md"] != "moved\n" || atA {
		t.Errorf("the move to a name before its own: %v (wrote %v, removed %v)", files, r.Wrote, r.Removed)
	}
}

// A file held whose content changed again since, and was not held for it
// (it waits to settle), is left as it is: its newest change was never put
// back over.
func TestAHeldFileChangedAgainIsLeftAsItIs(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "keep.md", "k\n")
	laptop.put(t, "a.md", "0\n")
	rewriteCycle(t, laptop, time.Hour)
	both := laptop.policy()
	both.NoWait, both.RewriteWait, both.DayVersions = false, time.Hour, 1
	laptop.put(t, "a.md", "1\n")
	if r, err := WorkspaceCycle(ctx, laptop.Machine, both); err != nil || !slices.Equal(r.NotSent, []string{"a.md"}) {
		t.Fatalf("held: %+v, %v", r, err)
	}
	laptop.put(t, "a.md", "2\n")
	if r, err := WorkspaceCycle(ctx, laptop.Machine, both); err != nil || !slices.Equal(r.Rewriting, []string{"a.md"}) {
		t.Fatalf("waiting: %+v, %v", r, err)
	}
	r, err := RestoreHeld(ctx, laptop.Machine, restorePolicy(laptop), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := laptop.files(t)["a.md"]; got != "2\n" || len(r.Wrote) != 0 || !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "changed again") }) {
		t.Errorf("a held file changed again: holds %q, %+v", got, r)
	}
}

// A path below a folder is judged in its own case, folded where the file
// system folds it.
func TestBelowFoldsCaseWhereTheDiskDoes(t *testing.T) {
	t.Parallel()
	rel, ok := below(filepath.FromSlash("/Some/Root"), filepath.FromSlash("/some/root/Sub/x.md"))
	folds := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	if folds && (!ok || rel != filepath.FromSlash("Sub/x.md")) || !folds && ok {
		t.Errorf("below = %q, %v", rel, ok)
	}
}

// A file holding a change this machine has not sent (held by the caps) is
// never restored over in place: said, and left as it is.
func TestARestoreInPlaceIsRefusedOverAChangeNotSent(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "keep.md", "k\n")
	laptop.put(t, "a.md", "one\n")
	laptop.cycle(t)
	laptop.put(t, "a.md", "two\n")
	laptop.cycle(t)
	laptop.put(t, "a.md", "held\n")
	if r := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.DayVersions = 1 }, false); !slices.Equal(r.NotSent, []string{"a.md"}) {
		t.Fatalf("held back %v", r.NotSent)
	}
	_, err := Restore(ctx, laptop.Machine, restorePolicy(laptop), "a.md", idOf(t, laptop, "a.md", "one\n"))
	if !errors.Is(err, ErrRestore) || !strings.Contains(err.Error(), "not sent") || laptop.files(t)["a.md"] != "held\n" {
		t.Errorf("over a change held: %v, holds %q", err, laptop.files(t)["a.md"])
	}
}

// A version restored to another file below the root is refused where the
// rules would hold that file here.
func TestARestoreToAFileTheRulesHoldIsRefused(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, workspace.IgnoreFile, "*.tmp\n")
	laptop.put(t, "a.md", "one\n")
	laptop.cycle(t)
	p := restorePolicy(laptop)
	p.To = filepath.Join(laptop.root, "a.tmp")
	_, err := Restore(ctx, laptop.Machine, p, "a.md", idOf(t, laptop, "a.md", "one\n"))
	if !errors.Is(err, ErrRestore) || !strings.Contains(err.Error(), "would be held here") {
		t.Errorf("to a file the rules hold: %v", err)
	}
	if _, err := os.Lstat(p.To); err == nil {
		t.Error("a file the rules hold was made")
	}
}
