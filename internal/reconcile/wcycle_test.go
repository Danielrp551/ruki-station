package reconcile

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// wstation is a workspace machine and the root it synchronizes.
type wstation struct {
	Machine
	root string
}

// workspaceStations makes a workspace group of two machines, each with a
// root of its own, marked as init and join mark it.
func workspaceStations(t *testing.T) (laptop, pc wstation) {
	t.Helper()
	l, p, _ := workspacePair(t)
	return markedStation(t, l), markedStation(t, p)
}

// markedStation gives m a root of its own, marked.
func markedStation(t *testing.T, m Machine) wstation {
	t.Helper()
	w := wstation{m, t.TempDir()}
	if _, err := MarkRoot(ctx, m, w.root, false); err != nil {
		t.Fatal(err)
	}
	return w
}

// policy is w's: cycles a test runs back to back are a person's, not a
// program rewriting a file, so they send what changed at once (NoWait); the
// wait for files rewritten often is tested on its own (wrewrite_test.go).
func (w wstation) policy() WorkspacePolicy {
	return WorkspacePolicy{Root: w.root, BlobLimit: 64 << 20, NoWait: true, ungated: true}
}

// cycle runs a cycle that must succeed.
func (w wstation) cycle(t *testing.T) WorkspaceReport {
	t.Helper()
	r, err := WorkspaceCycle(ctx, w.Machine, w.policy())
	if err != nil {
		t.Fatalf("cycle on %s: %v", w.Identity.Machine[:8], err)
	}
	return r
}

func (w wstation) put(t *testing.T, path, content string) {
	t.Helper()
	full := filepath.Join(w.root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	// Older than the racy window, as a file is by the next cycle.
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(full, time.Time{}, old); err != nil {
		t.Fatal(err)
	}
}

func (w wstation) remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(filepath.Join(w.root, filepath.FromSlash(path))); err != nil {
		t.Fatal(err)
	}
}

// files returns every file below the root and what it holds, but the
// root's marker, which is each machine's own.
func (w wstation) files(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(w.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(w.root, p)
		if rel == workspace.RootMarker {
			return nil
		}
		b, err := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// same fails unless both machines hold the same files.
func same(t *testing.T, a, b wstation) {
	t.Helper()
	fa, fb := a.files(t), b.files(t)
	if !maps.Equal(fa, fb) {
		t.Fatalf("the machines hold\n%v\nand\n%v", fa, fb)
	}
}

// Two machines share their files: what one makes, edits, removes or
// moves, the other comes to hold, with the time each file had; once they
// agree, a cycle publishes and writes nothing.
func TestTwoWorkspaceMachinesShareTheirFiles(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "notes/a.md", "a\n")
	laptop.put(t, "src/deep/b.go", "package b\n")
	laptop.put(t, "c.txt", "c\n")
	if r := laptop.cycle(t); r.Published != 3 {
		t.Errorf("the laptop published %d versions, want 3", r.Published)
	}
	if r := pc.cycle(t); len(r.Written) != 3 || r.Read == 0 {
		t.Errorf("the PC wrote %q, read %d records", r.Written, r.Read)
	}
	same(t, laptop, pc)
	src, _ := os.Stat(filepath.Join(laptop.root, "src", "deep", "b.go"))
	dst, _ := os.Stat(filepath.Join(pc.root, "src", "deep", "b.go"))
	if !src.ModTime().Equal(dst.ModTime()) {
		t.Errorf("the file written has the time %v, the laptop's %v", dst.ModTime(), src.ModTime())
	}

	pc.put(t, "notes/a.md", "a, edited on the PC\n")
	pc.remove(t, "c.txt")
	pc.put(t, "new.md", "new\n")
	if err := os.Rename(filepath.Join(pc.root, "src", "deep", "b.go"), filepath.Join(pc.root, "src", "b.go")); err != nil {
		t.Fatal(err)
	}
	pc.cycle(t)
	r := laptop.cycle(t)
	same(t, laptop, pc)
	if len(r.Frozen) != 0 {
		t.Errorf("the laptop left as they are: %v", r.Notes)
	}
	for _, w := range []wstation{laptop, pc} {
		if r := w.cycle(t); r.Published != 0 || len(r.Written) != 0 || len(r.Removed) != 0 {
			t.Errorf("a cycle once agreed: %+v", r)
		}
	}
}

// A move goes as one record, its deletion with its arrival, and the other
// machine copies the content it already holds instead of fetching it.
func TestAWorkspaceMoveTravelsAsOne(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a/old.md", strings.Repeat("moved\n", 100))
	laptop.cycle(t)
	pc.cycle(t)
	if err := os.MkdirAll(filepath.Join(laptop.root, "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(laptop.root, "a", "old.md"), filepath.Join(laptop.root, "b", "new.md")); err != nil {
		t.Fatal(err)
	}
	laptop.cycle(t)
	records := changeRecords(t, laptop.Machine)
	last := records[len(records)-1]
	if len(last) != 2 || last[0].Path != "a/old.md" || last[1].Path != "b/new.md" {
		t.Errorf("the move was published as %+v", last)
	}
	m, c := askingOn(t, pc.Machine)
	pc.Machine = m
	r := pc.cycle(t)
	same(t, laptop, pc)
	if !slices.Equal(r.Written, []string{"b/new.md"}) || !slices.Equal(r.Removed, []string{"a/old.md"}) {
		t.Errorf("the PC wrote %q and removed %q", r.Written, r.Removed)
	}
	for name, n := range c.gets {
		if strings.HasPrefix(name, "blobs/") && n > 0 {
			t.Errorf("the PC fetched %s, a content it held", name)
		}
	}
}

// A file both machines changed apart, over the whole of it, is merged by
// the first that holds both: one content keeps the path, the other goes
// beside it as a conflict copy, and both machines end holding both, the
// one that keeps its own content not writing it again (design, step 10).
// Until step 10 it was left as it is on both.
func TestAWorkspaceFileChangedOnBothKeepsBothContents(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, "a.md", "the laptop's\n")
	pc.put(t, "a.md", "the PC's\n")
	laptop.cycle(t)
	r := pc.cycle(t)
	again := laptop.cycle(t)
	same(t, laptop, pc)
	files := pc.files(t)
	if len(r.Copies) != 1 || !slices.Equal(r.Kept, []string{"a.md"}) || len(r.Merged) != 0 || len(r.Conflicts) != 0 || len(r.Notes) != 0 || len(files) != 2 {
		t.Fatalf("the PC merged %+v and holds %v", r, files)
	}
	kept, copied := files["a.md"], files[r.Copies[0]]
	if both := kept == "the laptop's\n" && copied == "the PC's\n" || kept == "the PC's\n" && copied == "the laptop's\n"; !both {
		t.Errorf("a.md holds %q and its copy %q", kept, copied)
	}
	if of, ok := workspace.CopyOf(r.Copies[0]); !ok || of != "a.md" || len(r.Frozen)+len(again.Frozen) != 0 {
		t.Errorf("the copy %s; frozen %v and %v", r.Copies[0], r.Frozen, again.Frozen)
	}
	// Each wrote what it did not hold: the PC its copy and, if its own was
	// not kept, a.md; the laptop the other.
	if len(r.Written)+len(again.Written) != 3 {
		t.Errorf("the PC wrote %v and the laptop %v", r.Written, again.Written)
	}
}

// What the rules keep on one machine is never published as deleted: the
// other machine keeps its copy. (What a machine cannot tell is tried by
// TestACutCycleKeepsWhatItsScanDidNotRead and the link's test.)
func TestAWorkspaceFileKeptHereIsNotDeletedElsewhere(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "proj/main.go", "package main\n")
	laptop.cycle(t)
	pc.cycle(t)
	// The folder becomes a repository on the laptop: the rules keep it
	// there from now on.
	laptop.put(t, "proj/.git/HEAD", "ref: refs/heads/main\n")
	if r := laptop.cycle(t); r.Published != 0 {
		t.Errorf("the laptop published %d versions of a folder its rules now keep", r.Published)
	}
	pc.cycle(t)
	if got := pc.files(t)["proj/main.go"]; got != "package main\n" {
		t.Errorf("the PC's copy became %q", got)
	}
}

// A first synchronization of many files, in many records and batches, all
// arrive; a cycle stopped at every durable step of the sender or of the
// receiver, the other machine editing meanwhile, goes on and the two agree.
func TestAWorkspaceCycleStoppedAnywhereGoesOn(t *testing.T) {
	t.Parallel()
	steps := []string{"read", "scan", "blob", "record", "written", "write", "save"}
	for _, step := range steps {
		for _, sender := range []bool{true, false} {
			name := step + " on the receiver"
			if sender {
				name = step + " on the sender"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				laptop, pc := workspaceStations(t)
				for i := range 30 {
					laptop.put(t, fmt.Sprintf("d%d/f%02d.md", i%4, i), fmt.Sprintf("file %d\n", i))
				}
				laptop.cycle(t)
				pc.cycle(t)
				// Each machine changes files of its own: the one stopped has
				// some to publish, in batches, and the other's to write.
				for i := range 12 {
					laptop.put(t, fmt.Sprintf("d%d/f%02d.md", i%4, i), fmt.Sprintf("file %d, edited on the laptop\n", i))
				}
				laptop.remove(t, "d1/f29.md")
				for i := 12; i < 20; i++ {
					pc.put(t, fmt.Sprintf("d%d/f%02d.md", i%4, i), fmt.Sprintf("file %d, edited on the PC\n", i))
				}
				victim, other := laptop, pc
				if !sender {
					victim, other = pc, laptop
				}
				other.cycle(t)
				p := victim.policy()
				p.versions = 5
				_, err := workspaceCycle(ctx, victim.Machine, p, func(s string) error {
					if s == step {
						return errors.New("stopped")
					}
					return nil
				})
				if err == nil {
					t.Fatalf("the cycle was not stopped at %s", step)
				}
				other.put(t, "other.md", "written meanwhile by the other\n")
				other.cycle(t)
				for range 3 {
					laptop.cycle(t)
					pc.cycle(t)
				}
				same(t, laptop, pc)
				for _, w := range []wstation{laptop, pc} {
					if r := w.cycle(t); r.Published != 0 || len(r.Written) != 0 || len(r.Frozen) != 0 {
						t.Errorf("once agreed: %+v", r)
					}
				}
			})
		}
	}
}

// Thousands of files go in batches and records the caps make, and arrive.
func TestAWorkspaceOfThousandsOfFilesArrives(t *testing.T) {
	if testing.Short() {
		t.Skip("thousands of files")
	}
	t.Parallel()
	laptop, pc := workspaceStations(t)
	const n = 2000
	for i := range n {
		laptop.put(t, fmt.Sprintf("tree/%02d/%03d/file-%d.txt", i%20, i%97, i), fmt.Sprintf("content %d\n", i))
	}
	p := laptop.policy()
	p.versions = 300
	start := time.Now()
	r, err := WorkspaceCycle(ctx, laptop.Machine, p)
	if err != nil || r.Published != n {
		t.Fatalf("the laptop published %d of %d: %v", r.Published, n, err)
	}
	sent := time.Since(start)
	start = time.Now()
	got := pc.cycle(t)
	t.Logf("%d files: published in %v, written in %v", n, sent.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
	if len(got.Written) != n {
		t.Errorf("the PC wrote %d of %d", len(got.Written), n)
	}
	same(t, laptop, pc)
	if records := changeRecords(t, laptop.Machine); len(records) < n/300 {
		t.Errorf("%d records for %d versions at 300 a record", len(records), n)
	}
}

// A cycle past its deadline stops between durable steps, keeps what it did
// and says so; the next goes on.
func TestAWorkspaceCyclePastItsDeadlineStopsAndTheNextGoesOn(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	for i := range 10 {
		laptop.put(t, fmt.Sprintf("f%d.md", i), fmt.Sprintf("%d\n", i))
	}
	p := laptop.policy()
	p.Deadline = time.Nanosecond
	r, err := WorkspaceCycle(ctx, laptop.Machine, p)
	if err != nil || !r.Cut || r.Published != 0 {
		t.Fatalf("a cycle past its deadline: %+v, %v", r, err)
	}
	// Its scan was given a share of the time, and was cut too.
	if !slices.ContainsFunc(r.CycleNotes, func(n string) bool { return strings.Contains(n, "the scan ran out of time") }) {
		t.Errorf("a cycle past its deadline does not say its scan was cut: %v", r.Notes)
	}
	laptop.cycle(t)
	pc.cycle(t)
	same(t, laptop, pc)
}

// A cycle whose scan was cut keeps, for what the scan did not list or
// read, what the store had of it: the next scan trusts it, not reading it
// all again (the independent review found a cut scan, saved as it was,
// forgot every hash below the folders it skipped).
func TestACutCycleKeepsWhatItsScanDidNotRead(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "top.md", "top\n")
	laptop.put(t, "d1/x.md", "x\n")
	laptop.put(t, "d2/sub/y.md", "y\n")
	laptop.cycle(t)
	s := openSession(t, laptop.Machine)
	before := s.store.lastScan().Files
	s.close()
	if len(before) != 3 {
		t.Fatalf("the cache holds %+v", before)
	}
	p := laptop.policy()
	p.Deadline = time.Nanosecond
	if r, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil || !r.Cut {
		t.Fatalf("a cut cycle: %+v, %v", r, err)
	}
	s = openSession(t, laptop.Machine)
	after := s.store.lastScan().Files
	s.close()
	if !slices.Equal(after, before) {
		t.Errorf("after a cut cycle the cache holds\n%+v\nwant\n%+v", after, before)
	}
}

// Two machines that make one file under two names that differ by case
// alone leave both as they are, said; once one is deleted, the other is a
// file like any, and they agree on it. A name deleted is no other file.
func TestTwoNamesOfOneFoldAreLeftUntilOneIsGone(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "Doc.md", "the laptop's\n")
	laptop.put(t, "stays.md", "stays\n") // not every file goes: that waits (wguards.go)
	pc.put(t, "doc.md", "the PC's\n")
	before := logSeq(t, laptop.Machine, laptop.Identity.Machine)
	laptop.cycle(t)
	// The PC publishes before it sees what the laptop published: a race of
	// the two cycles, which leaves two names of one fold in the logs. (Read
	// first, the PC would take its file for another version of the
	// laptop's, the same file by its fold.)
	h := &hiding{Remote: pc.Remote}
	h.set(logFrom(laptop.Identity.Machine, before+1))
	stale := pc
	stale.Remote = h
	stale.cycle(t)
	for _, w := range []wstation{laptop, pc} {
		r := w.cycle(t)
		if !slices.Contains(r.Frozen, "Doc.md") || !slices.Contains(r.Frozen, "doc.md") {
			t.Errorf("two names of one fold were not left as they are: %+v", r)
		}
	}
	laptop.remove(t, "Doc.md")
	for range 3 {
		laptop.cycle(t)
		pc.cycle(t)
	}
	same(t, laptop, pc)
	if got := pc.files(t); got["doc.md"] != "the PC's\n" || len(got) != 2 {
		t.Errorf("the machines agree on %v", got)
	}
	for _, w := range []wstation{laptop, pc} {
		if r := w.cycle(t); len(r.Frozen) != 0 {
			t.Errorf("a name deleted still leaves the other as it is: %v", r.Notes)
		}
	}
}

// A file both machines hold alike before they first meet is taken by the
// second as the first's version: nothing to merge, nothing written.
func TestAFileBothMachinesHoldAlikeIsAdopted(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "same.md", "alike\n")
	pc.put(t, "same.md", "alike\n")
	laptop.cycle(t)
	r := pc.cycle(t)
	if r.Published != 0 || len(r.Written) != 0 || len(r.Frozen) != 0 {
		t.Errorf("a file both hold alike: %+v", r)
	}
	if r := laptop.cycle(t); len(r.Frozen) != 0 || len(r.Written) != 0 {
		t.Errorf("then on the laptop: %+v", r)
	}
}

// A file that changes after the scan and before it is sealed is left as it
// is, said, and published by the next cycle; the other machine's version of
// it is not written over the change meanwhile.
func TestAFileChangedAfterTheScanIsPublishedNextCycle(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, "a.md", "two\n")
	r, err := workspaceCycle(ctx, laptop.Machine, laptop.policy(), func(step string) error {
		if step == "scan" {
			laptop.put(t, "a.md", "three, written as the cycle ran\n")
		}
		return nil
	})
	if err != nil || !slices.Contains(r.Frozen, "a.md") || r.Published != 0 {
		t.Fatalf("a file changed after the scan: %+v, %v", r, err)
	}
	laptop.cycle(t)
	pc.cycle(t)
	same(t, laptop, pc)
	if got := pc.files(t)["a.md"]; got != "three, written as the cycle ran\n" {
		t.Errorf("the PC holds %q", got)
	}
}

// A path on a file here that the scan's cache lost is read again, so that,
// gone, it is published as deleted (design, item 4).
func TestAPathTheCacheLostIsStillSeenGone(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "a\n")
	laptop.put(t, "stays.md", "stays\n") // not every file goes: that waits (wguards.go)
	laptop.cycle(t)
	pc.cycle(t)
	s := openSession(t, pc.Machine)
	if err := s.store.wrote(s.state, "a.md", s.state.Local["a.md"], nil); err != nil {
		t.Fatal(err)
	}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	s.close()
	pc.remove(t, "a.md")
	if r := pc.cycle(t); r.Published != 1 {
		t.Errorf("a file gone that the cache had lost: %+v", r)
	}
	laptop.cycle(t)
	same(t, laptop, pc)
}

// A content that is not the one its version names is written nowhere: the
// path is left as it is, said.
func TestAContentNotItsVersionsIsNotWritten(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	content := []byte("what the blob holds\n")
	path, sum := onDisk(t, content)
	s := openSession(t, laptop.Machine)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	blob, err := s.storeBlob(ctx, path, int64(len(content)), sum)
	if err != nil {
		t.Fatal(err)
	}
	lying := Version{Path: "lie.md", Content: s.contentName(sha256.Sum256([]byte("what the version says\n"))), Blob: blob, Size: int64(len(content))}
	if err := s.publish(ctx, [][]Version{{lying}}, 1, true); err != nil {
		t.Fatal(err)
	}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	s.close()
	r := pc.cycle(t)
	if _, written := pc.files(t)["lie.md"]; written || !slices.Contains(r.Frozen, "lie.md") {
		t.Errorf("a content not its version's: %+v", r)
	}
}

// A cycle whose scan was cut, though the cycle is not late, says it was
// cut, publishes what its scan read, and the next reads the rest.
func TestACycleWhoseScanWasCutSaysSo(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "top.md", "top\n")
	laptop.put(t, "d/below.md", "below\n")
	p := laptop.policy()
	p.Deadline, p.scanBy = time.Hour, -time.Second
	r, err := WorkspaceCycle(ctx, laptop.Machine, p)
	if err != nil || !r.Cut {
		t.Fatalf("a cycle whose scan was cut: %+v, %v", r, err)
	}
	laptop.cycle(t)
	pc.cycle(t)
	same(t, laptop, pc)
}

// A file of the largest size kept goes through a cycle of each machine
// holding a small part of it at a time (design, sub-step 7f). Not parallel:
// the heap measured is the cycle's alone.
func TestAWorkspaceFileOfTheLargestSizeGoesThroughACycle(t *testing.T) {
	if testing.Short() {
		t.Skip("64 MiB each way")
	}
	laptop, pc := workspaceStations(t)
	const size = 64 << 20
	full := filepath.Join(laptop.root, "big.bin")
	f, err := os.Create(full)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	if _, err := io.CopyN(io.MultiWriter(f, h), rand.NewChaCha8([32]byte{9}), size); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(full, time.Time{}, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	want := h.Sum(nil)
	sent := peakHeap(func() { laptop.cycle(t) })
	got := peakHeap(func() { pc.cycle(t) })
	back, err := os.Open(filepath.Join(pc.root, "big.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = back.Close() }()
	h.Reset()
	if _, err := io.Copy(h, back); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(h.Sum(nil), want) {
		t.Error("the file written is not the one published")
	}
	const bound = 32 << 20
	if sent > bound || got > bound {
		t.Errorf("publishing held %d MiB, writing %d MiB; want at most %d", sent>>20, got>>20, bound>>20)
	}
	t.Logf("64 MiB through a cycle: publishing held %.1f MiB, writing %.1f MiB", float64(sent)/(1<<20), float64(got)/(1<<20))
}

// A file read while it could still be changing is not kept by a cut scan
// for the next to trust: found by the independent review, a cut scan kept
// its entry under its own later start, and a rewrite of the same size and
// time, made in the moment it was first read, was never read again.
func TestAFileReadWhileRacyIsNotTrustedAfterACutScan(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	full := filepath.Join(laptop.root, "a.md")
	if err := os.WriteFile(full, []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Now()
	if err := os.Chtimes(full, time.Time{}, when); err != nil {
		t.Fatal(err)
	}
	laptop.cycle(t) // reads a.md while its time is the scan's own
	// The next scans start more than the racy window later, so that one
	// keeping the entry would trust it by its time.
	time.Sleep(workspace.Racy + 100*time.Millisecond)
	if err := os.WriteFile(full, []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(full, time.Time{}, when); err != nil {
		t.Fatal(err)
	}
	p := laptop.policy()
	p.Deadline = time.Nanosecond
	if r, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil || !r.Cut {
		t.Fatalf("a cut cycle: %+v, %v", r, err)
	}
	laptop.cycle(t)
	pc.cycle(t)
	if got := pc.files(t)["a.md"]; got != "two\n" {
		t.Errorf("the PC holds %q: the rewrite made as the file was read was never read", got)
	}
}

// The cycle is the workspace's alone.
func TestTheWorkspaceCycleIsTheWorkspacesAlone(t *testing.T) {
	t.Parallel()
	laptop, _, _ := pair(t)
	if _, err := WorkspaceCycle(ctx, laptop, WorkspacePolicy{Root: t.TempDir(), BlobLimit: 1}); err == nil {
		t.Error("a memory machine ran the workspace cycle")
	}
	w, _ := workspaceStations(t)
	for name, p := range map[string]WorkspacePolicy{
		"a relative root": {Root: "src", BlobLimit: 1},
		"no file kept":    {Root: w.root},
		"a deadline past": {Root: w.root, BlobLimit: 1, Deadline: -time.Second},
	} {
		if _, err := WorkspaceCycle(ctx, w.Machine, p); err == nil {
			t.Errorf("%s: a cycle ran", name)
		}
	}
}
