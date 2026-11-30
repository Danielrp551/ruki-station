package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/memory"
	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// tree is Claude Code's memory below a projects folder, as the program will
// wire it.
type tree struct{ projects string }

func (t tree) Scan() (Found, error) {
	files, skipped, err := memory.Scan(t.projects)
	var out Found
	for _, f := range files {
		out.Files = append(out.Files, File{Path: f.Path, Disk: f.Disk, Content: f.Content})
	}
	for _, s := range skipped {
		out.Notes = append(out.Notes, s.Disk+": "+s.Reason)
		if s.Unknown {
			out.Unknown = append(out.Unknown, s.Path)
		}
	}
	return out, err
}

func (t tree) Locate(path string) (string, error) { return memory.Locate(t.projects, path) }

func policy() Policy {
	return Policy{Rules: memory.Rules(), Guard: memory.DefaultGuards().Check, MaxChanged: 0.5, ChangedFloor: 10, BlobLimit: 64 << 20}
}

// station is a machine with its memory folder.
type station struct {
	Machine
	tree tree
}

func stations(t *testing.T) (laptop, pc station) {
	t.Helper()
	l, p, _ := pair(t)
	return station{l, tree{t.TempDir()}}, station{p, tree{t.TempDir()}}
}

const notesPath = "C--src-acme-billing/memory/notes.md"

func (s station) write(t *testing.T, path, content string) {
	t.Helper()
	disk, err := s.tree.Locate(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(disk), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(disk, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (s station) read(t *testing.T, path string) (string, bool) {
	t.Helper()
	disk, err := s.tree.Locate(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(disk)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data), true
}

func (s station) remove(t *testing.T, path string) {
	t.Helper()
	disk, _ := s.tree.Locate(path)
	if err := os.Remove(disk); err != nil {
		t.Fatal(err)
	}
}

func (s station) cycle(t *testing.T) Report {
	t.Helper()
	r, err := Cycle(ctx, s.Machine, s.tree, policy())
	if err != nil {
		t.Fatalf("cycle on %s: %v\nnotes: %v", s.Identity.Machine[:8], err, r.Notes)
	}
	return r
}

// snapshot returns every memory file of s.
func (s station) snapshot(t *testing.T) map[string]string {
	t.Helper()
	found, err := s.tree.Scan()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range found.Files {
		out[f.Path] = string(f.Content)
	}
	return out
}

func sameTrees(t *testing.T, a, b station) {
	t.Helper()
	sa, sb := a.snapshot(t), b.snapshot(t)
	if len(sa) != len(sb) {
		t.Fatalf("the machines hold %d and %d files", len(sa), len(sb))
	}
	for p, c := range sa {
		if sb[p] != c {
			t.Fatalf("%s differs:\n%s\n---\n%s", p, c, sb[p])
		}
	}
}

func memoryText(modified, body string) string {
	return "---\nname: notes\ndescription: billing notes\nmetadata:\n  type: project\n  originSessionId: s-" + modified +
		"\n  modified: " + modified + "\n---\n" + body
}

const threeParagraphs = "First paragraph.\n\nSecond paragraph.\n\nThird paragraph.\n"

func TestAnEditReachesTheOtherMachineAndBack(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	if r := laptop.cycle(t); r.Published != 1 {
		t.Fatalf("the laptop published %d versions, want 1", r.Published)
	}
	r := pc.cycle(t)
	if r.Read != 3 || !slices.Equal(r.Written, []string{notesPath}) {
		t.Fatalf("the PC read %d records and wrote %v", r.Read, r.Written)
	}
	sameTrees(t, laptop, pc)

	pc.write(t, notesPath, memoryText("2026-11-29T11:00:00Z", threeParagraphs+"\nA line from the PC.\n"))
	pc.cycle(t)
	laptop.cycle(t)
	sameTrees(t, laptop, pc)
	if got, _ := laptop.read(t, notesPath); !strings.Contains(got, "A line from the PC.") {
		t.Errorf("the PC's edit did not reach the laptop:\n%s", got)
	}
	// Nothing changed: a cycle publishes and writes nothing.
	if r := laptop.cycle(t); r.Published != 0 || len(r.Written) != 0 || r.Read != 0 {
		t.Errorf("an idle cycle did %+v", r)
	}
}

func TestEditsMadeApartAreMerged(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)

	laptop.write(t, notesPath, memoryText("2026-11-29T12:00:00Z", strings.Replace(threeParagraphs, "First", "First, from the laptop,", 1)))
	pc.write(t, notesPath, memoryText("2026-11-29T11:00:00Z", strings.Replace(threeParagraphs, "Third", "Third, from the PC,", 1)))
	laptop.cycle(t)
	r := pc.cycle(t)
	if !slices.Equal(r.Merged, []string{notesPath}) || len(r.Conflicts) != 0 {
		t.Fatalf("the PC merged %v with conflicts in %v; notes %v", r.Merged, r.Conflicts, r.Notes)
	}
	laptop.cycle(t)
	sameTrees(t, laptop, pc)
	got, _ := laptop.read(t, notesPath)
	want := memoryText("2026-11-29T12:00:00Z", "First, from the laptop, paragraph.\n\nSecond paragraph.\n\nThird, from the PC, paragraph.\n")
	if got != want {
		t.Errorf("merged:\n%s\nwant:\n%s", got, want)
	}
}

// hiding wraps a remote and hides, while it is set, the objects hide says,
// as a file-sync tool that has not copied them yet would.
type hiding struct {
	remote.Remote
	mu   sync.Mutex
	hide func(name string) bool
}

func (h *hiding) Get(ctx context.Context, name string, limit int64) ([]byte, error) {
	h.mu.Lock()
	hide := h.hide
	h.mu.Unlock()
	if hide != nil && hide(name) {
		return nil, fs.ErrNotExist
	}
	return h.Remote.Get(ctx, name, limit)
}

func (h *hiding) List(ctx context.Context, dir string) ([]string, error) {
	names, err := h.Remote.List(ctx, dir)
	h.mu.Lock()
	hide := h.hide
	h.mu.Unlock()
	if hide == nil || err != nil {
		return names, err
	}
	var out []string
	for _, n := range names {
		if !hide(n) {
			out = append(out, n)
		}
	}
	return out, nil
}

func (h *hiding) set(hide func(string) bool) {
	h.mu.Lock()
	h.hide = hide
	h.mu.Unlock()
}

// behind returns a station that sees the remote through h.
func behind(s station, h *hiding) station {
	h.Remote = s.Remote
	s.Remote = h
	return s
}

// logFrom hides machine's log from record seq on.
func logFrom(machine string, seq uint64) func(string) bool {
	return func(name string) bool {
		var n uint64
		_, err := fmt.Sscanf(name, "logs/"+machine+"/%d", &n)
		return err == nil && n >= seq
	}
}

func logPosition(t *testing.T, s station) uint64 {
	t.Helper()
	ses := openSession(t, s.Machine)
	defer ses.close()
	return ses.state.Logs[s.Identity.Machine].Seq
}

// Both machines merge the same two edits, each without seeing the other's
// merge, and make the same version: no third merge, no back and forth.
func TestMachinesThatMergeApartAgree(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T12:00:00Z", strings.Replace(threeParagraphs, "First", "First, laptop,", 1)))
	pc.write(t, notesPath, memoryText("2026-11-29T11:00:00Z", strings.Replace(threeParagraphs, "Third", "Third, PC,", 1)))

	// Each publishes its edit without seeing the other's.
	laptop.cycle(t)
	edit := logPosition(t, laptop)
	h := &hiding{}
	pcBehind := behind(pc, h)
	h.set(logFrom(laptop.Identity.Machine, edit))
	if r := pcBehind.cycle(t); r.Published != 1 || len(r.Merged) != 0 {
		t.Fatalf("the PC, not seeing the laptop's edit, did %+v", r)
	}
	// The laptop merges; the PC merges too, not seeing the laptop's merge.
	if r := laptop.cycle(t); !slices.Equal(r.Merged, []string{notesPath}) {
		t.Fatalf("the laptop did not merge: %+v", r)
	}
	h.set(logFrom(laptop.Identity.Machine, edit+1))
	if r := pcBehind.cycle(t); !slices.Equal(r.Merged, []string{notesPath}) {
		t.Fatalf("the PC did not merge on its own: %+v", r)
	}
	h.set(nil)
	laptop.cycle(t)
	pc.cycle(t)
	sameTrees(t, laptop, pc)
	a := openSession(t, laptop.Machine)
	ha := a.graph.Heads(notesPath)
	a.close()
	b := openSession(t, pc.Machine)
	hb := b.graph.Heads(notesPath)
	b.close()
	if len(ha) != 1 || !slices.Equal(ha, hb) {
		t.Fatalf("the machines end on heads %v and %v, want one and the same", ha, hb)
	}
	for _, s := range []station{laptop, pc} {
		if r := s.cycle(t); r.Published != 0 || len(r.Merged) != 0 || len(r.Written) != 0 {
			t.Errorf("after agreeing, a cycle still did %+v", r)
		}
	}
}

func TestDeletions(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	other := "C--src-acme-billing/memory/other.md"
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.write(t, other, memoryText("2026-11-29T10:00:00Z", "Other.\n"))
	// A file that stays: a cycle never leaves a machine with none.
	laptop.write(t, laterPath, "- stays\n")
	laptop.cycle(t)
	pc.cycle(t)

	// Deleted on one machine, left alone on the other: deleted on both.
	laptop.remove(t, other)
	laptop.cycle(t)
	if r := pc.cycle(t); !slices.Equal(r.Removed, []string{other}) {
		t.Fatalf("the PC removed %v", r.Removed)
	}
	if _, ok := pc.read(t, other); ok {
		t.Error("the deletion did not reach the PC")
	}

	// Deleted on one, changed on the other: the change is kept on both.
	laptop.remove(t, notesPath)
	pc.write(t, notesPath, memoryText("2026-11-29T11:00:00Z", threeParagraphs+"\nKept.\n"))
	laptop.cycle(t)
	pc.cycle(t)
	laptop.cycle(t)
	sameTrees(t, laptop, pc)
	if got, ok := laptop.read(t, notesPath); !ok || !strings.Contains(got, "Kept.") {
		t.Errorf("the change was lost to the deletion: %q %v", got, ok)
	}
}

// A file damaged here is not published, and the good copy elsewhere stays.
func TestADamagedFileIsNotPublished(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	good := memoryText("2026-11-29T10:00:00Z", threeParagraphs)
	laptop.write(t, notesPath, good)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, notesPath, good[:20]+strings.Repeat("\x00", 200))
	r := laptop.cycle(t)
	if r.Published != 0 || !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "NUL") }) {
		t.Fatalf("the damaged file: published %d, notes %v", r.Published, r.Notes)
	}
	pc.cycle(t)
	if got, _ := pc.read(t, notesPath); got != good {
		t.Error("the damage reached the PC")
	}
	// A newer version from the PC is not written over the damaged file
	// either: the person sees the note and decides.
	damaged, _ := laptop.read(t, notesPath)
	pc.write(t, notesPath, memoryText("2026-11-29T11:00:00Z", threeParagraphs+"\nFrom the PC.\n"))
	pc.cycle(t)
	laptop.cycle(t)
	if got, _ := laptop.read(t, notesPath); got != damaged {
		t.Error("the damaged file was written over")
	}
}

// A memory that quotes NUL bytes on purpose is no damage: a real one quotes
// the Exif signature, and was once never published. It reaches the other
// machine, and edits made apart on it merge.
func TestTextQuotingNulBytesIsSynchronized(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	body := "1. Exif\n\n2. Check `Exif\x00\x00`.\n\n3. Offsets.\n"
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", body))
	if r := laptop.cycle(t); r.Published != 1 {
		t.Fatalf("the laptop published %d versions, want 1; notes %v", r.Published, r.Notes)
	}
	pc.cycle(t)
	sameTrees(t, laptop, pc)

	laptop.write(t, notesPath, memoryText("2026-11-29T12:00:00Z", strings.Replace(body, "1. Exif", "1. Exif, in the sub-IFD", 1)))
	pc.write(t, notesPath, memoryText("2026-11-29T11:00:00Z", strings.Replace(body, "3. Offsets.", "3. Offsets, not values.", 1)))
	laptop.cycle(t)
	if r := pc.cycle(t); !slices.Equal(r.Merged, []string{notesPath}) || len(r.Conflicts) != 0 {
		t.Fatalf("the PC merged %v with conflicts in %v; notes %v", r.Merged, r.Conflicts, r.Notes)
	}
	laptop.cycle(t)
	sameTrees(t, laptop, pc)
	want := memoryText("2026-11-29T12:00:00Z", "1. Exif, in the sub-IFD\n\n2. Check `Exif\x00\x00`.\n\n3. Offsets, not values.\n")
	if got, _ := laptop.read(t, notesPath); got != want {
		t.Errorf("merged:\n%q\nwant:\n%q", got, want)
	}
}

// A member that publishes a version whose blob holds other content is
// caught before that content is written anywhere, and stops that one file
// only: the others are written, and the state is saved.
func TestAVersionWhoseBlobIsOtherContentIsRefused(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.write(t, laterPath, "- a note in a later project\n")
	laptop.cycle(t)
	s := openSession(t, laptop.Machine)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	head := s.graph.Heads(notesPath)[0]
	real := s.graph.versions[head]
	forged := Version{Path: notesPath, Parents: []string{head}, Content: seal.Name(s.key, []byte("something else")), Blob: real.Blob}
	body, _ := json.Marshal(changeBody{Versions: []Version{forged}})
	if err := s.append(ctx, ledger.Change, body); err != nil {
		t.Fatal(err)
	}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	s.close()
	r := pc.cycle(t)
	if _, ok := pc.read(t, notesPath); ok {
		t.Error("the PC wrote a file whose blob is not the content its version names")
	}
	if !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "is not the content of version") }) {
		t.Errorf("the refused file is not reported: %v", r.Notes)
	}
	if _, ok := pc.read(t, laterPath); !ok {
		t.Error("one bad blob stopped the other files too")
	}
}

// laterPath sorts after notesPath, so it is reached after a bad notes.md.
const laterPath = "C--src-acme-zeta/memory/later.md"

// Found by the independent review: a file larger than the policy's blob
// limit was published though no machine would open it, and every machine
// that tried stopped for good, every other file with it. It is now refused
// where it is, and the others go on.
func TestAFileOverTheBlobLimitIsNotPublished(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	p := policy()
	p.BlobLimit = 4 << 10
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", strings.Repeat("A long line of notes.\n", 400)))
	laptop.write(t, laterPath, "- a small note\n")
	r, err := Cycle(ctx, laptop.Machine, laptop.tree, p)
	if err != nil {
		t.Fatal(err)
	}
	if r.Published != 1 || !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "would open") }) {
		t.Errorf("the laptop published %d versions, notes %v; want the small one only and the large one reported", r.Published, r.Notes)
	}
	for i := range 2 {
		if _, err := Cycle(ctx, pc.Machine, pc.tree, p); err != nil {
			t.Fatalf("PC cycle %d: %v", i+1, err)
		}
	}
	if _, ok := pc.read(t, laterPath); !ok {
		t.Error("the small file never reached the PC")
	}
}

// A blob broken on the remote, by a hostile remote or a file-sync tool that
// copied half of it, stops its own file only.
func TestABrokenBlobStopsOnlyItsFile(t *testing.T) {
	t.Parallel()
	l, p, root := pair(t)
	laptop, pc := station{l, tree{t.TempDir()}}, station{p, tree{t.TempDir()}}
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.write(t, laterPath, "- a small note\n")
	laptop.cycle(t)
	s := openSession(t, laptop.Machine)
	blob := s.graph.versions[s.graph.Heads(notesPath)[0]].Blob
	s.close()
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(blob)), []byte("half a blob"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := pc.cycle(t)
	if _, ok := pc.read(t, notesPath); ok {
		t.Error("the PC wrote a file from a broken blob")
	}
	if _, ok := pc.read(t, laterPath); !ok {
		t.Errorf("a broken blob stopped the other files too: %+v", r)
	}
}

// Found by the independent review: a small file a power cut left empty was
// published, under the shrink guard's floor, and emptied the other copy.
func TestASmallFileLeftEmptyIsNotPublished(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	good := memoryText("2026-11-29T10:00:00Z", strings.Repeat("A real note line.\n", 30))
	laptop.write(t, notesPath, good)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, notesPath, "")
	if r := laptop.cycle(t); r.Published != 0 {
		t.Errorf("the laptop published %d versions of a file left empty", r.Published)
	}
	pc.cycle(t)
	if got, _ := pc.read(t, notesPath); got != good {
		t.Errorf("the PC's good copy (%d bytes) became %d bytes", len(good), len(got))
	}
}

// Found by the independent review: the floor let a memory of up to that
// many files be deleted whole, as when ~/.claude is removed to reset Claude
// Code, and the share was taken of the files left after the deletions made
// here. Leaving none of the files here is never let through by the floor:
// not by publishing deletions made here, nor by applying another machine's.
// A small memory otherwise changes freely, and a share of 1 lets any
// change through.
func TestAWholeSmallMemoryIsNeverEmptied(t *testing.T) {
	t.Parallel()
	all := policy()
	all.MaxChanged = 1
	for _, n := range []int{1, 5} {
		laptop, pc := stations(t)
		var paths []string
		for i := range n {
			p := fmt.Sprintf("C--src-acme-billing/memory/note-%02d.md", i)
			paths = append(paths, p)
			laptop.write(t, p, fmt.Sprintf("- note %d\n", i))
		}
		laptop.cycle(t)
		pc.cycle(t)
		for _, p := range paths {
			laptop.remove(t, p)
		}
		if _, err := Cycle(ctx, laptop.Machine, laptop.tree, policy()); !errors.Is(err, ErrTooManyChanges) || !strings.Contains(err.Error(), "take away every one") {
			t.Fatalf("%d files: a cycle deleting every file here = %v, want ErrTooManyChanges", n, err)
		}
		if r := pc.cycle(t); r.Read != 0 || len(r.Removed) != 0 {
			t.Fatalf("%d files: the stopped cycle published something: %+v", n, r)
		}
		if r, err := Cycle(ctx, laptop.Machine, laptop.tree, all); err != nil || r.Published != n {
			t.Fatalf("%d files: with a share of 1, the laptop = %+v, %v", n, r, err)
		}
		if _, err := Cycle(ctx, pc.Machine, pc.tree, policy()); !errors.Is(err, ErrTooManyChanges) || !strings.Contains(err.Error(), "take away every one") {
			t.Fatalf("%d files: a cycle applying deletions of every file here = %v, want ErrTooManyChanges", n, err)
		}
		if _, ok := pc.read(t, paths[0]); !ok {
			t.Fatalf("%d files: the PC's copies are gone", n)
		}
		if r, err := Cycle(ctx, pc.Machine, pc.tree, all); err != nil || len(r.Removed) != n {
			t.Errorf("%d files: with a share of 1, the PC = %+v, %v", n, r, err)
		}
	}
	// Deletions are held to the share whatever the floor, and one may always
	// go: found by the third independent review, the floor let all but one
	// of a small memory's files be deleted. Of five, two may go, not three.
	for removed, stops := range map[int]bool{2: false, 3: true} {
		laptop, pc := stations(t)
		for i := range 5 {
			laptop.write(t, fmt.Sprintf("C--src-acme-billing/memory/note-%02d.md", i), fmt.Sprintf("- note %d\n", i))
		}
		laptop.cycle(t)
		pc.cycle(t)
		for i := range removed {
			laptop.remove(t, fmt.Sprintf("C--src-acme-billing/memory/note-%02d.md", i))
		}
		_, err := Cycle(ctx, laptop.Machine, laptop.tree, policy())
		if errors.Is(err, ErrTooManyChanges) != stops {
			t.Errorf("deleting %d of 5 files = %v, want a stop: %v", removed, err, stops)
		}
		if !stops {
			if r := pc.cycle(t); len(r.Removed) != removed {
				t.Errorf("the PC removed %v", r.Removed)
			}
		}
	}
	// With a share so small that none would go, one still may.
	small := policy()
	small.MaxChanged = 0.1
	laptop, _ := stations(t)
	for i := range 5 {
		laptop.write(t, fmt.Sprintf("C--src-acme-billing/memory/note-%02d.md", i), fmt.Sprintf("- note %d\n", i))
	}
	laptop.cycle(t)
	laptop.remove(t, "C--src-acme-billing/memory/note-00.md")
	if _, err := Cycle(ctx, laptop.Machine, laptop.tree, small); err != nil {
		t.Errorf("deleting 1 of 5 files with a share of a tenth = %v, want it let through", err)
	}
	// Of one, the one may go only with a share of 1: it is every one.
	laptop, _ = stations(t)
	laptop.write(t, notesPath, "- the only note\n")
	laptop.cycle(t)
	laptop.remove(t, notesPath)
	if _, err := Cycle(ctx, laptop.Machine, laptop.tree, policy()); !errors.Is(err, ErrTooManyChanges) {
		t.Errorf("deleting the only file = %v, want ErrTooManyChanges", err)
	}
}

// Found by the second independent review: a rename of every file, as when a
// project's folder moves with its memory, was taken for taking every file
// away, and the receiving machine stopped on every cycle. A file whose
// content comes back under another name in the same cycle is moved.
func TestARenameOfEveryFileIsAMove(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	names := []string{"a.md", "b.md", "c.md"}
	for _, n := range names {
		laptop.write(t, "C--src-old/memory/"+n, "- a note "+n+"\n")
	}
	laptop.cycle(t)
	pc.cycle(t)
	for _, n := range names {
		laptop.remove(t, "C--src-old/memory/"+n)
		laptop.write(t, "C--src-new/memory/"+n, "- a note "+n+"\n")
	}
	if r := laptop.cycle(t); r.Published != 6 {
		t.Fatalf("the laptop published %d", r.Published)
	}
	r, err := Cycle(ctx, pc.Machine, pc.tree, policy())
	if err != nil || len(r.Written) != 3 || len(r.Removed) != 3 {
		t.Fatalf("the PC after the rename = %+v, %v", r, err)
	}
	for _, n := range names {
		if got, ok := pc.read(t, "C--src-new/memory/"+n); !ok || got != "- a note "+n+"\n" {
			t.Errorf("the PC holds %q at C--src-new/memory/%s", got, n)
		}
	}
	// Renamed and changed, every file is taken away: the content is gone.
	for _, n := range names {
		laptop.remove(t, "C--src-new/memory/"+n)
		laptop.write(t, "C--src-other/memory/"+n, "- another note "+n+"\n")
	}
	if _, err := Cycle(ctx, laptop.Machine, laptop.tree, policy()); !errors.Is(err, ErrTooManyChanges) {
		t.Errorf("a rename that changes every file = %v, want ErrTooManyChanges", err)
	}
}

// Found by the second independent review: one file that was not held before,
// new on the machine that lost the others or on the machine receiving their
// deletions, defeated the rule that a cycle never takes every file away.
func TestANewFileDoesNotLetEveryFileBeTakenAway(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	var paths []string
	for i := range 5 {
		p := fmt.Sprintf("C--src-acme-billing/memory/note-%02d.md", i)
		paths = append(paths, p)
		laptop.write(t, p, fmt.Sprintf("- note %d\n", i))
	}
	laptop.cycle(t)
	pc.cycle(t)
	for _, p := range paths {
		laptop.remove(t, p)
	}
	laptop.write(t, "C--src-fresh/memory/first.md", "- the first note after a reset\n")
	if _, err := Cycle(ctx, laptop.Machine, laptop.tree, policy()); !errors.Is(err, ErrTooManyChanges) {
		t.Fatalf("the laptop with one new file = %v, want ErrTooManyChanges", err)
	}
	all := policy()
	all.MaxChanged = 1
	if _, err := Cycle(ctx, laptop.Machine, laptop.tree, all); err != nil {
		t.Fatal(err)
	}
	pc.write(t, "C--src-pc/memory/today.md", "- a note of today\n")
	if _, err := Cycle(ctx, pc.Machine, pc.tree, policy()); !errors.Is(err, ErrTooManyChanges) {
		t.Errorf("the PC with one new file of its own = %v, want ErrTooManyChanges", err)
	}
	if _, ok := pc.read(t, paths[0]); !ok {
		t.Error("the PC's copies are gone")
	}
}

// The share is of the files here before the cycle, deletions made here
// included: half of them may go, not more.
func TestTheShareIsOfTheFilesBeforeTheCycle(t *testing.T) {
	t.Parallel()
	p := policy()
	p.ChangedFloor = 0
	for removed, stops := range map[int]bool{5: false, 6: true} {
		laptop, _ := stations(t)
		for i := range 10 {
			laptop.write(t, fmt.Sprintf("C--src-acme-billing/memory/note-%02d.md", i), "- a note\n")
		}
		laptop.cycle(t)
		for i := range removed {
			laptop.remove(t, fmt.Sprintf("C--src-acme-billing/memory/note-%02d.md", i))
		}
		if _, err := Cycle(ctx, laptop.Machine, laptop.tree, p); errors.Is(err, ErrTooManyChanges) != stops {
			t.Errorf("deleting %d of 10 files with a share of a half = %v, want a stop: %v", removed, err, stops)
		}
	}
}

// A cycle that changes nothing writes nothing, not even this machine's
// state, which a cycle every few minutes would otherwise write each time.
func TestAnIdleCycleWritesNothing(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	statePath := filepath.Join(pc.State, stateFile)
	before, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	// On Windows, Go reads a file's identity only when it is first compared,
	// by its path: compared after a write, before would be the new file.
	// Comparing it now pins it to the file there now.
	os.SameFile(before, before)
	for range 2 {
		if r := pc.cycle(t); r.Read != 0 || r.Published != 0 || len(r.Written) != 0 {
			t.Fatalf("an idle cycle did %+v", r)
		}
	}
	if after, err := os.Stat(statePath); err != nil || !os.SameFile(before, after) {
		t.Errorf("an idle cycle wrote the state again: %v", err)
	}
	// A cycle that learns something writes it.
	laptop.write(t, notesPath, memoryText("2026-11-29T11:00:00Z", threeParagraphs+"\nMore.\n"))
	laptop.cycle(t)
	pc.cycle(t)
	if after, err := os.Stat(statePath); err != nil || os.SameFile(before, after) {
		t.Errorf("a cycle that learned a version did not write the state: %v", err)
	}
}

// Files overwritten count toward the share too, above the floor: a remote
// gone wrong rewriting most files is stopped before it spreads.
func TestManyFilesOverwrittenAreStopped(t *testing.T) {
	t.Parallel()
	for edited, stops := range map[int]bool{15: false, 20: true} {
		laptop, pc := stations(t)
		for i := range 30 {
			laptop.write(t, fmt.Sprintf("C--src-acme-billing/memory/note-%02d.md", i), fmt.Sprintf("- note %d\n", i))
		}
		laptop.cycle(t)
		pc.cycle(t)
		for i := range edited {
			laptop.write(t, fmt.Sprintf("C--src-acme-billing/memory/note-%02d.md", i), fmt.Sprintf("- note %d, edited\n", i))
		}
		laptop.cycle(t)
		if _, err := Cycle(ctx, pc.Machine, pc.tree, policy()); errors.Is(err, ErrTooManyChanges) != stops {
			t.Errorf("%d of 30 files overwritten = %v, want a stop: %v", edited, err, stops)
		}
	}
}

// A memory folder emptied by mistake must not empty every other machine's.
func TestEmptyingTheFolderIsStopped(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	var paths []string
	for i := range 30 {
		p := fmt.Sprintf("C--src-acme-billing/memory/note-%02d.md", i)
		paths = append(paths, p)
		laptop.write(t, p, memoryText("2026-11-29T10:00:00Z", fmt.Sprintf("Note %d.\n", i)))
	}
	laptop.cycle(t)
	pc.cycle(t)
	for _, p := range paths {
		laptop.remove(t, p)
	}
	_, err := Cycle(ctx, laptop.Machine, laptop.tree, policy())
	if !errors.Is(err, ErrTooManyChanges) {
		t.Fatalf("a cycle deleting every file = %v, want ErrTooManyChanges", err)
	}
	if r := pc.cycle(t); r.Read != 0 || len(r.Removed) != 0 {
		t.Fatalf("the stopped cycle published something: %+v", r)
	}
	// Put back, everything goes on as before.
	for i, p := range paths {
		laptop.write(t, p, memoryText("2026-11-29T10:00:00Z", fmt.Sprintf("Note %d.\n", i)))
	}
	if r := laptop.cycle(t); r.Published != 0 {
		t.Errorf("after restoring, the laptop published %d", r.Published)
	}
}

// stale is a tree whose scan returns what was there before a write that
// happened while the cycle ran, as Claude Code writing would.
type stale struct {
	tree
	after func()
}

func (s stale) Scan() (Found, error) {
	found, err := s.tree.Scan()
	s.after()
	return found, err
}

func TestAFileChangedDuringTheCycleIsNotOverwritten(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T12:00:00Z", strings.Replace(threeParagraphs, "First", "First, laptop,", 1)))
	laptop.cycle(t)
	written := memoryText("2026-11-29T13:00:00Z", strings.Replace(threeParagraphs, "Second", "Second, written meanwhile,", 1))
	r, err := Cycle(ctx, pc.Machine, stale{pc.tree, func() { pc.write(t, notesPath, written) }}, policy())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Written) != 0 {
		t.Fatalf("the file changed meanwhile was written over: %+v", r)
	}
	if got, _ := pc.read(t, notesPath); got != written {
		t.Fatal("what was written meanwhile is gone")
	}
	pc.cycle(t)
	laptop.cycle(t)
	sameTrees(t, laptop, pc)
	got, _ := pc.read(t, notesPath)
	for _, want := range []string{"First, laptop,", "Second, written meanwhile,"} {
		if !strings.Contains(got, want) {
			t.Errorf("the merge lost %q:\n%s", want, got)
		}
	}
}

// Through a folder a file-sync tool copies, a record can arrive before the
// blob it names: the file waits, and is written once the blob is there.
func TestContentThatHasNotArrivedWaits(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.cycle(t)
	h := &hiding{}
	view := behind(pc, h)
	h.set(func(name string) bool { return strings.HasPrefix(name, "blobs/") })
	r := view.cycle(t)
	if len(r.Written) != 0 || !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "not arrived") }) {
		t.Fatalf("with the blob missing the PC did %+v", r)
	}
	h.set(nil)
	if r := view.cycle(t); !slices.Equal(r.Written, []string{notesPath}) {
		t.Fatalf("once the blob arrived the PC wrote %v", r.Written)
	}
	sameTrees(t, laptop, pc)
}

// A machine new to a project gets its memory folder made.
func TestAProjectNewToAMachineGetsItsMemory(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	for i := range 5 {
		laptop.write(t, fmt.Sprintf("C--src-acme-p%d/memory/MEMORY.md", i), fmt.Sprintf("- note %d\n", i))
	}
	laptop.cycle(t)
	if r := pc.cycle(t); len(r.Written) != 5 {
		t.Fatalf("the PC wrote %v", r.Written)
	}
	sameTrees(t, laptop, pc)
}

func TestAPolicyMustBeComplete(t *testing.T) {
	t.Parallel()
	laptop, _ := stations(t)
	for name, p := range map[string]Policy{
		"no guard":        {Rules: memory.Rules(), MaxChanged: 0.5, BlobLimit: 1},
		"share of zero":   {Rules: memory.Rules(), Guard: memory.DefaultGuards().Check, BlobLimit: 1},
		"share over one":  {Rules: memory.Rules(), Guard: memory.DefaultGuards().Check, MaxChanged: 2, BlobLimit: 1},
		"negative floor":  {Rules: memory.Rules(), Guard: memory.DefaultGuards().Check, MaxChanged: 0.5, ChangedFloor: -1, BlobLimit: 1},
		"no blob allowed": {Rules: memory.Rules(), Guard: memory.DefaultGuards().Check, MaxChanged: 0.5},
	} {
		if _, err := Cycle(ctx, laptop.Machine, laptop.tree, p); err == nil {
			t.Errorf("%s: the cycle ran", name)
		}
	}
}

// Two edits each under the blob limit can merge into a file over it: the
// merge is not published, since no machine would open it, and is reported.
func TestAMergeOverTheBlobLimitIsNotPublished(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	p := policy()
	p.BlobLimit = 6 << 10
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	if _, err := Cycle(ctx, laptop.Machine, laptop.tree, p); err != nil {
		t.Fatal(err)
	}
	if _, err := Cycle(ctx, pc.Machine, pc.tree, p); err != nil {
		t.Fatal(err)
	}
	laptop.write(t, notesPath, memoryText("2026-11-29T12:00:00Z", strings.Repeat("A laptop line of notes.\n", 160)+threeParagraphs))
	pc.write(t, notesPath, memoryText("2026-11-29T11:00:00Z", threeParagraphs+strings.Repeat("A PC line of notes, other.\n", 160)))
	if _, err := Cycle(ctx, laptop.Machine, laptop.tree, p); err != nil {
		t.Fatal(err)
	}
	r, err := Cycle(ctx, pc.Machine, pc.tree, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Merged) != 0 || !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "the merge is") }) {
		t.Errorf("a merge over the limit: merged %v, notes %v", r.Merged, r.Notes)
	}
	if got, _ := pc.read(t, notesPath); !strings.Contains(got, "A PC line") || strings.Contains(got, "A laptop line") {
		t.Error("the PC's file is not its own edit, left as it was")
	}
}

// A folder that cannot be made here, as when a file stands where a
// project's folder would be, stops that path only.
func TestAFolderThatCannotBeMadeStopsOnlyItsPath(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	blocked := "C--src-blocked/memory/a.md"
	laptop.write(t, blocked, "- a note\n")
	laptop.write(t, laterPath, "- another note\n")
	laptop.cycle(t)
	if err := os.WriteFile(filepath.Join(pc.tree.projects, "C--src-blocked"), []byte("a file, not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := pc.cycle(t)
	if _, ok := pc.read(t, laterPath); !ok {
		t.Errorf("a path that cannot be written stopped the others: %+v", r)
	}
}
