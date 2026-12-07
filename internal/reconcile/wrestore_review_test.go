package reconcile

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Tests of the independent review of step 11c (versions and restore), taken
// in: each showed a defect, fixed since, and its comment says it as it was.

// Defect: a restore in place of a path whose every head is a deletion is let
// through whatever this machine's version of the path is (inPlace: "every
// head is a deletion and there is no file"). Where Local lags the deletion
// (it still names the content the deletion took away: logs read by a cycle
// cut before it wrote, or a removal whose keeping a stop cut off), and the
// version restored is that content, the file written holds Local's content:
// the next cycle sees no change here, and its write phase applies the
// deletion, which descends from Local, removing the file the person just
// put back. The restore is undone, silently; its Going entry lingers.
// Wanted: refused (a cycle first), or the file kept and sent as made again.
func TestARestoreOfADeletedPathIsUndoneWhereLocalLags(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.put(t, "keep.md", "k\n")
	laptop.cycle(t)
	pc.cycle(t)
	pc.remove(t, "a.md")
	pc.cycle(t)
	// The laptop takes in the PC's deletion without writing it, and the
	// person removes a.md here too.
	if err := readAndSave(t, laptop.Machine); err != nil {
		t.Fatal(err)
	}
	laptop.remove(t, "a.md")
	one := idOf(t, laptop, "a.md", "one\n")
	if _, err := Restore(ctx, laptop.Machine, restorePolicy(laptop), "a.md", one); err != nil {
		if errors.Is(err, ErrRestore) {
			return // refused: as wanted
		}
		t.Fatal(err)
	}
	if got := laptop.files(t)["a.md"]; got != "one\n" {
		t.Fatalf("restored: %q", got)
	}
	r := laptop.cycle(t)
	if got, ok := laptop.files(t)["a.md"]; !ok || got != "one\n" {
		t.Errorf("the next cycle took the restore back: a.md %q, %v (removed %v, published %d)", got, ok, r.Removed, r.Published)
	}
	pc.cycle(t)
	if got := pc.files(t)["a.md"]; got != "one\n" {
		t.Errorf("the PC holds %q", got)
	}
}

// Defect, as above, by `restore --deleted`: it brings back a path whose heads
// are all deletions as the deletion's parent held it, which is Local's
// content wherever Local lags the deletion; the next cycle removes it again.
func TestFilesBroughtBackByDeletedAreUndoneWhereLocalLags(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "docs/a.md", "a\n")
	laptop.put(t, "docs/b.md", "b\n")
	laptop.put(t, "keep.md", "k\n")
	laptop.cycle(t)
	pc.cycle(t)
	pc.remove(t, "docs/a.md")
	pc.remove(t, "docs/b.md")
	pc.cycle(t)
	if err := readAndSave(t, laptop.Machine); err != nil {
		t.Fatal(err)
	}
	laptop.remove(t, "docs/a.md")
	laptop.remove(t, "docs/b.md")
	r, err := RestoreDeleted(ctx, laptop.Machine, restorePolicy(laptop), "docs")
	if err != nil {
		if errors.Is(err, ErrRestore) {
			return
		}
		t.Fatal(err)
	}
	// Taken in with the answer of leaving them out, said: run a cycle first.
	if len(r.Wrote) == 0 && slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "run a cycle first") }) {
		return
	}
	if len(r.Wrote) != 2 {
		t.Fatalf("brought back %+v", r)
	}
	c := laptop.cycle(t)
	files := laptop.files(t)
	if files["docs/a.md"] != "a\n" || files["docs/b.md"] != "b\n" {
		t.Errorf("the next cycle took them back: %v (removed %v)", files, c.Removed)
	}
}

// Defect: a restore in place looks up the scan's record of the file by the
// path as the group names it (inPlace: s.store.files[name]), but the store
// keeps the scan's files by the name the disk gives them. A file whose case
// on disk differs from the group's (renamed in case here, which the cycle
// does not publish; or written by another machine and renamed since) is
// never found: the restore is refused as "changed here since this machine's
// last cycle: run a cycle first", which no cycle cures. RestoreHeld looks it
// up the same way and skips such a file as changed again.
func TestAnInPlaceRestoreFindsAFileNamedInAnotherCase(t *testing.T) {
	t.Parallel()
	if !foldsCase(t) {
		t.Skip("the file system here tells names apart by case")
	}
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.put(t, "keep.md", "k\n")
	laptop.cycle(t)
	laptop.put(t, "a.md", "two\n")
	laptop.cycle(t)
	laptop.rename(t, "a.md", "A.md")
	if r := laptop.cycle(t); r.Published != 0 {
		t.Fatalf("a rename in case alone was published: %+v", r)
	}
	one := idOf(t, laptop, "a.md", "one\n")
	if _, err := Restore(ctx, laptop.Machine, restorePolicy(laptop), "a.md", one); err != nil {
		t.Fatalf("a file this machine's last cycle saw as it is: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(laptop.root, "a.md")); err != nil || string(data) != "one\n" {
		t.Errorf("restored: %q, %v", data, err)
	}
}

// Defect: --to below the root names the new file by below(), which folds the
// case of both paths on Windows and macOS before taking one relative to the
// other: a folder the disk names "Docs" becomes "docs". The report names a
// path that is not the file's, and restored() admits "docs/a-then.md" to
// Going, while the next scan names the file "Docs/a-then.md": the restored
// file is not admitted, and the caps hold it (the design: what restore puts
// back goes into Going, never held).
func TestARestoreToBelowTheRootKeepsTheCaseOfItsFolders(t *testing.T) {
	t.Parallel()
	if !foldsCase(t) {
		t.Skip("the file system here tells names apart by case")
	}
	laptop, _ := workspaceStations(t)
	laptop.put(t, "Docs/a.md", "one\n")
	laptop.put(t, "keep.md", "k\n")
	laptop.cycle(t)
	laptop.put(t, "Docs/a.md", "two\n")
	laptop.cycle(t)
	one := idOf(t, laptop, "Docs/a.md", "one\n")
	p := restorePolicy(laptop)
	p.To = filepath.Join(laptop.root, "Docs", "a-then.md")
	r, err := Restore(ctx, laptop.Machine, p, "Docs/a.md", one)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Wrote, []string{"Docs/a-then.md"}) {
		t.Errorf("reported written %v, the disk names it Docs/a-then.md", r.Wrote)
	}
	// One version a day at most: only what was admitted goes.
	if c := sendCycle(t, laptop, func(p *WorkspacePolicy) { p.DayVersions = 1 }, false); len(c.NotSent) != 0 || c.Published != 1 {
		t.Errorf("the next cycle held the restored file: not sent %v, published %d", c.NotSent, c.Published)
	}
}

// Defect: --to is judged by filepath.EvalSymlinks of its folder, which since
// Go 1.23 does not follow a junction (a mount point) on Windows. A --to
// through a junction that leads into the root is taken for a file outside
// it: restoreOutside makes it there directly, past the root writer, its
// rules, the refusal of a path the group keeps, and Going; one through a
// junction into the program's own folder passes the Refused check. (A subst
// drive does the same.) Wanted: both refused, as the same paths named
// directly are.
func TestARestoreToThroughAJunctionIsJudgedByItsRealPath(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("junctions are Windows'")
	}
	laptop, _ := workspaceStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.put(t, "gone.md", "gone\n")
	laptop.put(t, "keep.md", "k\n")
	laptop.cycle(t)
	laptop.remove(t, "gone.md")
	laptop.cycle(t)
	one := idOf(t, laptop, "a.md", "one\n")
	junction := func(link, target string) {
		if out, err := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Skipf("no junction made: %v %s", err, out)
		}
	}
	elsewhere := t.TempDir()
	intoRoot := filepath.Join(elsewhere, "into-root")
	junction(intoRoot, laptop.root)

	p := restorePolicy(laptop)
	p.To = filepath.Join(laptop.root, "gone.md")
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", one); !errors.Is(err, ErrRestore) {
		t.Fatalf("named directly, a path the group keeps: %v", err)
	}
	p.To = filepath.Join(intoRoot, "gone.md")
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", one); !errors.Is(err, ErrRestore) {
		t.Errorf("through a junction into the root, a path the group keeps: %v", err)
	}
	if got, ok := laptop.files(t)["gone.md"]; ok {
		t.Errorf("gone.md was made in the root, past its writer: %q", got)
	}

	own := filepath.Join(elsewhere, "own")
	if err := os.Mkdir(own, 0o700); err != nil {
		t.Fatal(err)
	}
	intoOwn := filepath.Join(elsewhere, "into-own")
	junction(intoOwn, own)
	p.To, p.Refused = filepath.Join(intoOwn, "a.md"), []string{own}
	if _, err := Restore(ctx, laptop.Machine, p, "a.md", one); !errors.Is(err, ErrRestore) {
		t.Errorf("through a junction into the program's own folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(own, "a.md")); err == nil {
		t.Error("a.md was made in the program's own folder")
	}
}

// Defect: `restore --deleted <folder>` brings back every path below it whose
// heads are deletions, conflict copies included: deleting a copy is how a
// person resolves a conflict (step 10), so each copy ever resolved below the
// folder comes back as an unresolved conflict, and `versions` lists them as
// what --deleted brings back. (The same holds of a file moved away: its old
// path comes back beside the new one.) Wanted: a deleted conflict copy is
// not brought back.
func TestDeletedDoesNotBringBackResolvedConflictCopies(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "docs/f.md", "base\n")
	laptop.put(t, "docs/g.md", "g\n")
	laptop.put(t, "keep.md", "k\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, "docs/f.md", "the laptop's\n")
	pc.put(t, "docs/f.md", "the PC's\n")
	laptop.cycle(t)
	r := pc.cycle(t)
	if len(r.Copies) != 1 {
		t.Fatalf("the PC made copies %v", r.Copies)
	}
	copyPath := r.Copies[0]
	// The person resolves the conflict, and later deletes g.md by mistake.
	pc.remove(t, copyPath)
	pc.cycle(t)
	pc.remove(t, "docs/g.md")
	pc.cycle(t)
	if d := versionsOn(t, pc, "docs").Deleted; slices.Contains(d, copyPath) {
		t.Errorf("versions lists a resolved copy as what --deleted brings back: %v", d)
	}
	back, err := RestoreDeleted(ctx, pc.Machine, restorePolicy(pc), "docs")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(back.Wrote, "docs/g.md") {
		t.Errorf("g.md not brought back: %+v", back)
	}
	if slices.Contains(back.Wrote, copyPath) {
		t.Errorf("a conflict copy resolved by its deletion came back: %+v", back)
	}
}

// Defect: `restore --held <folder>` takes the held paths below the folder one
// by one, though the caps hold a rename whole (its deletion and arrival, one
// group). A file moved from a/ to b/ and held (here by the day's budget of
// versions) is, for `--held b`, a new file at b/, removed; its deletion at
// a/ lies outside the folder and is left held, the file gone from a/ too. The
// file is then on no path here, and the next cycle the caps let through
// publishes a/'s deletion as an unpaired one: every machine removes a file
// the person only moved, and asked to put back. Wanted: a group put back
// whole (or left whole), never half.
func TestHeldPutsBackARenameWhole(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	putMany(t, laptop, "a", 3)
	laptop.put(t, "keep.md", "k\n")
	laptop.cycle(t)
	pc.cycle(t)
	if err := os.Mkdir(filepath.Join(laptop.root, "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	laptop.rename(t, "a/f000.md", "b/f000.md")
	caps := func(p *WorkspacePolicy) { p.DayVersions = 1 }
	if r := sendCycle(t, laptop, caps, false); !slices.Equal(r.NotSent, []string{"a/f000.md", "b/f000.md"}) {
		t.Fatalf("held back %v", r.NotSent)
	}
	r, err := RestoreHeld(ctx, laptop.Machine, restorePolicy(laptop), "b")
	if err != nil {
		t.Fatal(err)
	}
	files := laptop.files(t)
	_, inA := files["a/f000.md"]
	_, inB := files["b/f000.md"]
	// Taken in with the move put back whole: where it was, its new name gone.
	if !inA || inB {
		t.Errorf("the move is not put back whole: at a %v, at b %v (removed %v, wrote %v)", inA, inB, r.Removed, r.Wrote)
	}
	laptop.cycle(t)
	pc.cycle(t)
	pcFiles := pc.files(t)
	_, inA = pcFiles["a/f000.md"]
	_, inB = pcFiles["b/f000.md"]
	if !inA && !inB {
		t.Errorf("the PC removed the file moved: it holds %v", pcFiles)
	}
}

// Defect: `restore --deleted` brings a path back as the parent of a deletion
// head holds it (beforeDeletion), one level up. Where two machines deleted a
// file apart, their deletions merge into one deletion whose parents are both
// deletions: no parent holds a content, and the path is skipped, without a
// word, though `versions` lists it as what --deleted brings back. Wanted:
// the last content before the deletions, as for one deletion.
//
// Taken in with the newest content before the deletions (the laptop's edit,
// after the version the PC deleted): what the file last held.
func TestDeletedBringsBackAFileDeletedOnTwoMachines(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "docs/a.md", "a\n")
	laptop.put(t, "keep.md", "k\n")
	laptop.cycle(t)
	pc.cycle(t)
	pc.remove(t, "docs/a.md")
	// The PC's cycle reads the logs; then the laptop edits the file and
	// deletes it; then the PC publishes its own deletion: two deletions made
	// apart, of two versions.
	_, err := workspaceCycle(ctx, pc.Machine, pc.policy(), func(step string) error {
		if step == "scan" {
			laptop.put(t, "docs/a.md", "a, edited\n")
			laptop.cycle(t)
			laptop.remove(t, "docs/a.md")
			laptop.cycle(t)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	laptop.cycle(t) // merges the two deletions
	pc.cycle(t)
	if d := versionsOn(t, laptop, "docs").Deleted; !slices.Equal(d, []string{"docs/a.md"}) {
		t.Fatalf("deleted below docs: %v", d)
	}
	r, err := RestoreDeleted(ctx, laptop.Machine, restorePolicy(laptop), "docs")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Wrote, []string{"docs/a.md"}) || laptop.files(t)["docs/a.md"] != "a, edited\n" {
		t.Errorf("a file deleted on two machines: %+v, holds %q", r, laptop.files(t)["docs/a.md"])
	}
}

// Defect: a path is found by its fold alone (pathNamed returns the first
// path of the graph's sorted paths with that fold), never by its exact name
// first. Where the group keeps two paths of one fold (a case-sensitive
// machine's README.md and readme.md, or a file renamed in case there), the
// one named exactly is unreachable: `versions readme.md` shows README.md's
// history, and `restore readme.md <id>` of readme.md's version says it has
// none, even --to elsewhere. Wanted: the exact name first, as the scan does
// (name(): "the path it names exactly, if one is live").
func TestAPathNamedExactlyIsThatPath(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "README.md", "upper\n")
	laptop.cycle(t)
	// The PC, as a Linux machine keeps both names.
	lower := file(pc.Machine, "readme.md", contentNameOn(t, pc.Machine, "lower\n"))
	if err := publishOn(t, pc.Machine, 1, []Version{lower}); err != nil {
		t.Fatal(err)
	}
	if err := readAndSave(t, laptop.Machine); err != nil {
		t.Fatal(err)
	}
	v := versionsOn(t, laptop, "readme.md")
	if v.Path != "readme.md" || len(v.Versions) != 1 || v.Versions[0].Content != shortName(lower.Content) {
		t.Errorf("versions of readme.md: %+v", v)
	}
	if u := versionsOn(t, laptop, "README.md"); u.Path != "README.md" {
		t.Errorf("versions of README.md: %+v", u)
	}
}
