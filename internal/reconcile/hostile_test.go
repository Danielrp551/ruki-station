package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// headBlob returns where the content of path's head is stored, as m knows it.
func headBlob(t *testing.T, m Machine, path string) string {
	t.Helper()
	s, err := open(m)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	return s.graph.versions[s.graph.Heads(path)[0]].Blob
}

// Found by the independent review: content put back to what a machine had
// published before needs the blob it stored then, under the same name. With
// that blob damaged by the remote, the name could never be stored again and
// every cycle stopped, every other file with it. The damaged name is passed
// by: the content is stored under the next name the machine may use, and the
// record names that one. A cycle stopped after storing it finds it again.
func TestADamagedOwnBlobIsPassedBy(t *testing.T) {
	t.Parallel()
	for _, stop := range []bool{false, true} {
		l, p, root := pair(t)
		laptop, pc := station{l, tree{t.TempDir()}}, station{p, tree{t.TempDir()}}
		first := memoryText("2026-11-29T10:00:00Z", threeParagraphs)
		laptop.write(t, notesPath, first)
		laptop.cycle(t)
		blob := headBlob(t, laptop.Machine, notesPath)
		laptop.write(t, notesPath, memoryText("2026-11-29T11:00:00Z", threeParagraphs+"\nAn edit.\n"))
		laptop.cycle(t)

		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(blob)), []byte("damaged"), 0o600); err != nil {
			t.Fatal(err)
		}
		laptop.write(t, notesPath, first)
		laptop.write(t, laterPath, "- an unrelated note\n")
		if stop {
			// Stopped once both blobs are stored, the put back notes' at its
			// second name among them, and before the record naming them.
			// Found by the independent review: stopped at the first blob
			// stored, with blobs stored several at once, the second name was
			// never stored by then, and its being found again went untested.
			var steps []string
			if _, err := cycle(ctx, laptop.Machine, laptop.tree, policy(), crashAt(2, &steps)); !errors.Is(err, errCrash) || !slices.Equal(steps, []string{"blob", "blob"}) {
				t.Fatalf("the stopped cycle = %v after %v", err, steps)
			}
			names, err := os.ReadDir(filepath.Join(root, "blobs", laptop.Identity.Machine))
			if err != nil {
				t.Fatal(err)
			}
			second := 0
			for _, n := range names {
				if strings.HasSuffix(n.Name(), ".1") {
					second++
				}
			}
			if second != 1 {
				t.Fatalf("the stopped cycle stored %d blobs at a second name, want 1", second)
			}
		}
		r, err := Cycle(ctx, laptop.Machine, laptop.tree, policy())
		if err != nil || r.Published != 2 {
			t.Fatalf("stopped %v: the cycle after the damage = %+v, %v", stop, r, err)
		}
		if got := headBlob(t, laptop.Machine, notesPath); got == blob || !strings.HasSuffix(got, ".1") {
			t.Errorf("stopped %v: the version is stored at %s, want the second name, not the damaged %s", stop, got, blob)
		}
		pc.cycle(t)
		for path, want := range map[string]string{notesPath: first, laterPath: "- an unrelated note\n"} {
			if got, ok := pc.read(t, path); !ok || got != want {
				t.Errorf("stopped %v: the PC holds %q at %s, want %q", stop, got, path, want)
			}
		}
		if r := laptop.cycle(t); r.Published != 0 || len(r.Written) != 0 || len(r.Notes) != 0 {
			t.Errorf("stopped %v: the next cycle did %+v", stop, r)
		}
	}
}

// Found by the second independent review: a remote that damages each blob
// of one content as it is stored could use up the tries of keyed names, and
// then every cycle stopped. Past the tries, the content goes under a name
// with a random part, which no one can take first.
func TestDamagedBlobsOfOneContentNeverStopTheCycle(t *testing.T) {
	t.Parallel()
	l, p, root := pair(t)
	laptop, pc := station{l, tree{t.TempDir()}}, station{p, tree{t.TempDir()}}
	first := memoryText("2026-11-29T10:00:00Z", threeParagraphs)
	laptop.write(t, notesPath, first)
	laptop.cycle(t)
	for i := range ledger.BlobTries + 1 {
		damaged := headBlob(t, laptop.Machine, notesPath)
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(damaged)), []byte("damaged"), 0o600); err != nil {
			t.Fatal(err)
		}
		laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs+fmt.Sprintf("\nEdit %d.\n", i)))
		laptop.cycle(t)
		laptop.write(t, notesPath, first)
		if _, err := Cycle(ctx, laptop.Machine, laptop.tree, policy()); err != nil {
			t.Fatalf("put back for the %d-th time: %v", i+1, err)
		}
	}
	if got := headBlob(t, laptop.Machine, notesPath); !strings.Contains(got, ".r") {
		t.Errorf("past the tries, the content is at %s, want a name with a random part", got)
	}
	laptop.write(t, laterPath, "- an unrelated note\n")
	laptop.cycle(t)
	pc.cycle(t)
	for path, want := range map[string]string{notesPath: first, laterPath: "- an unrelated note\n"} {
		if got, ok := pc.read(t, path); !ok || got != want {
			t.Errorf("the PC holds %q at %s, want %q", got, path, want)
		}
	}
}

// Found by the second independent review: a blob replaced by a folder, as a
// remote may do, stopped every cycle. It withholds its own file only.
func TestABlobReplacedByAFolderWithholdsOnlyItsFile(t *testing.T) {
	t.Parallel()
	l, p, root := pair(t)
	laptop, pc := station{l, tree{t.TempDir()}}, station{p, tree{t.TempDir()}}
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.write(t, laterPath, "- a small note\n")
	laptop.cycle(t)
	blob := filepath.Join(root, filepath.FromSlash(headBlob(t, laptop.Machine, notesPath)))
	if err := os.Remove(blob); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(blob, 0o700); err != nil {
		t.Fatal(err)
	}
	r, err := Cycle(ctx, pc.Machine, pc.tree, policy())
	if err != nil || !slices.Equal(r.Written, []string{laterPath}) || !strings.Contains(strings.Join(r.Notes, "\n"), notesPath) {
		t.Errorf("the cycle with a blob replaced by a folder = %+v, %v; want the other file written and a note", r, err)
	}
}

// Found by the second independent review: the first record of each log no
// member knows, read on every cycle, was read up to a record's size, and a
// remote may plant any number. A genesis is read within its own size, and
// only the first few strangers are looked at.
//
// Not parallel: it counts what the whole program allocates.
func TestStrangersAreReadWithinAGenesissSizeAndFew(t *testing.T) {
	l, p, root := pair(t)
	laptop, pc := station{l, tree{t.TempDir()}}, station{p, tree{t.TempDir()}}
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	for i := range 4 {
		stranger := fmt.Sprintf("%032x", 0xabc0+i)
		if err := os.MkdirAll(filepath.Join(root, "logs", stranger), 0o700); err != nil {
			t.Fatal(err)
		}
		plant(t, filepath.Join(root, filepath.FromSlash(ledger.Name(stranger, 1))), ledger.MaxRecord)
	}
	var r Report
	var err error
	if n := allocated(func() { r, err = Cycle(ctx, pc.Machine, pc.tree, policy()) }); n > 16<<20 || err != nil {
		t.Errorf("an idle cycle with 4 planted logs allocated %d MiB, and = %v", n>>20, err)
	}
	// Many strangers, each with a genesis of its own: a few are said.
	for i := range maxStrangers + 5 {
		id := machine(t, root).Identity
		object, err := ledger.Sign(ledger.Record{Machine: id.Machine, Seq: 1, Epoch: 1, Kind: ledger.Genesis, Body: []byte("{}")}, id.Signing)
		if err != nil {
			t.Fatal(err)
		}
		if err := pc.Remote.Put(ctx, ledger.Name(id.Machine, 1), object); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	if r, err = Cycle(ctx, pc.Machine, pc.tree, policy()); err != nil {
		t.Fatal(err)
	}
	said := 0
	for _, n := range r.Notes {
		if strings.Contains(n, "made a remote of its own") {
			said++
		}
	}
	if said == 0 || said > maxStrangers {
		t.Errorf("of %d strangers with a genesis, %d are said; want some, and at most %d", maxStrangers+5, said, maxStrangers)
	}
}

// counting is a remote that counts what is listed through it.
type counting struct {
	remote.Remote
	lists atomic.Int32
}

func (c *counting) List(ctx context.Context, dir string) ([]string, error) {
	c.lists.Add(1)
	return c.Remote.List(ctx, dir)
}

// Found by the third independent review: every cycle listed all of logs/,
// every record of every machine, so one folder there that could not be
// listed stopped every cycle on every machine, and the names held grew with
// the history, or with what a remote planted. A cycle reads only the first
// level; anything that keeps it from looking is said, never a stop.
func TestACycleLooksThroughTheLogsOneLevelDeep(t *testing.T) {
	t.Parallel()
	l, p, root := pair(t)
	laptop, pc := station{l, tree{t.TempDir()}}, station{p, tree{t.TempDir()}}
	laptop.write(t, notesPath, memoryText("2026-11-30T10:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)

	c := &counting{Remote: pc.Remote}
	counted := pc
	counted.Remote = c
	if _, err := Cycle(ctx, counted.Machine, counted.tree, policy()); err != nil {
		t.Fatal(err)
	}
	if n := c.lists.Load(); n != 0 {
		t.Errorf("an idle cycle listed the remote %d times; it reads one level of logs/ only", n)
	}

	planted := filepath.Join(root, "logs", strings.Repeat("ab", 16))
	if err := os.MkdirAll(planted, 0o700); err != nil {
		t.Fatal(err)
	}
	denyListing(t, planted)
	edited := memoryText("2026-11-30T11:00:00Z", threeParagraphs+"\nA fourth paragraph.\n")
	laptop.write(t, notesPath, edited)
	if r, err := Cycle(ctx, laptop.Machine, laptop.tree, policy()); err != nil || r.Published != 1 {
		t.Errorf("the laptop with a folder in logs/ it cannot list = %+v, %v", r, err)
	}
	if _, err := Cycle(ctx, pc.Machine, pc.tree, policy()); err != nil {
		t.Errorf("the PC with a folder in logs/ it cannot list = %v", err)
	}
	if got, _ := pc.read(t, notesPath); got != edited {
		t.Errorf("the PC holds %q", got)
	}

	// More machines' logs than any person keeps the same: said, never a stop.
	for i := range maxLogs + 1 {
		if err := os.MkdirAll(filepath.Join(root, "logs", fmt.Sprintf("%032x", i)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Cycle(ctx, pc.Machine, pc.tree, policy())
	if err != nil || !strings.Contains(strings.Join(r.Notes, "\n"), "could not be looked through") {
		t.Errorf("a cycle with %d folders in logs/ = %+v, %v; want a note", maxLogs+1, r, err)
	}
}

// denyListing makes dir impossible for this user to list until the test ends.
func denyListing(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.CommandContext(t.Context(), "icacls", dir, "/deny", "*S-1-1-0:(RD)").CombinedOutput(); err != nil {
			t.Skipf("icacls: %v %s", err, out)
		}
		t.Cleanup(func() { _ = exec.CommandContext(context.Background(), "icacls", dir, "/remove:d", "*S-1-1-0").Run() })
	} else {
		if err := os.Chmod(dir, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	}
	if _, err := os.ReadDir(dir); err == nil {
		t.Skip("this user can list a folder denied to it")
	}
}

// Found by the third independent review: Join held every enrollment found
// before checking any, up to a record's size each. Each is now checked as it
// is found: forged ones before the real one are refused one by one, and the
// search stops at the one that holds.
func TestJoinChecksEachEnrollmentAsItIsFound(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, pc := machine(t, root), machine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	// Forged enrollments of pc, by machines whose ids sort first.
	for i := range 3 {
		forger := machine(t, root)
		forger.Identity.Machine = fmt.Sprintf("%032x", i)
		body, err := json.Marshal(enrollment{Member: keysOf(pc.Identity), Members: map[string]memberKeys{forger.Identity.Machine: keysOf(forger.Identity)}})
		if err != nil {
			t.Fatal(err)
		}
		object, err := ledger.Sign(ledger.Record{Machine: forger.Identity.Machine, Seq: 1, Epoch: 1, Kind: ledger.Enroll, Body: body}, forger.Identity.Signing)
		if err != nil {
			t.Fatal(err)
		}
		if err := forger.Remote.Put(ctx, ledger.Name(forger.Identity.Machine, 1), object); err != nil {
			t.Fatal(err)
		}
	}
	tried := 0
	if err := eachEnrollment(ctx, pc.Remote, pc.Identity.Machine, ledger.MaxRecord, func(candidate) bool { tried++; return tried < 2 }); err != nil || tried != 2 {
		t.Errorf("the search went on past a candidate taken: %d tried, %v", tried, err)
	}
	if err := Join(ctx, pc, fingerprintOf(laptop)); err == nil {
		t.Error("joined with no real enrollment")
	}
	fp, err := Request(ctx, pc)
	if err != nil {
		t.Fatal(err)
	}
	if err := Enroll(ctx, laptop, pc.Identity.Machine, fp); err != nil {
		t.Fatal(err)
	}
	if err := Join(ctx, pc, fingerprintOf(laptop)); err != nil {
		t.Errorf("Join past three forged enrollments = %v", err)
	}
}

// allocated returns the bytes allocated while f ran.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// Found by the independent review: a blob or a record was read whole,
// whatever its size, so a huge file planted where one belongs made every
// cycle hold all of it, and one larger than memory killed every cycle. A
// blob too large is one path's problem; a record too large is a log not what
// its writer wrote. Neither is read.
//
// Not parallel: it counts what the whole program allocates.
func TestAHugeObjectIsNeverReadWhole(t *testing.T) {
	const planted = 64 << 20
	pol := policy()
	pol.BlobLimit = 64 << 10

	l, p, root := pair(t)
	laptop, pc := station{l, tree{t.TempDir()}}, station{p, tree{t.TempDir()}}
	me := laptop.Identity.Machine
	first := memoryText("2026-11-29T10:00:00Z", threeParagraphs)
	laptop.write(t, notesPath, first)
	laptop.write(t, laterPath, "- a small note\n")
	laptop.cycle(t)
	if err := os.Truncate(filepath.Join(root, filepath.FromSlash(headBlob(t, laptop.Machine, notesPath))), planted); err != nil {
		t.Fatal(err)
	}
	var r Report
	var err error
	if n := allocated(func() { r, err = Cycle(ctx, pc.Machine, pc.tree, pol) }); n > 16<<20 {
		t.Errorf("reading a planted blob of %d MiB allocated %d MiB", planted>>20, n>>20)
	}
	if err != nil || !slices.Equal(r.Written, []string{laterPath}) || !strings.Contains(strings.Join(r.Notes, "\n"), notesPath) {
		t.Errorf("the cycle with a planted blob = %+v, %v; want the other file written and a note", r, err)
	}

	// The machine that stored the blob passes it by, unread, when it needs
	// the name again: the notes changed, then put back.
	laptop.write(t, notesPath, memoryText("2026-11-29T11:00:00Z", threeParagraphs+"\nAn edit.\n"))
	if _, err := Cycle(ctx, laptop.Machine, laptop.tree, pol); err != nil {
		t.Fatal(err)
	}
	laptop.write(t, notesPath, first)
	if n := allocated(func() { r, err = Cycle(ctx, laptop.Machine, laptop.tree, pol) }); n > 16<<20 || err != nil || r.Published != 1 {
		t.Errorf("storing over its own planted blob allocated %d MiB, and = %+v, %v", n>>20, r, err)
	}

	next := filepath.Join(root, filepath.FromSlash(ledger.Name(me, logSeq(t, laptop.Machine, me)+1)))
	if err := os.WriteFile(next, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(next, ledger.MaxRecord+1); err != nil {
		t.Fatal(err)
	}
	if n := allocated(func() { _, err = Cycle(ctx, pc.Machine, pc.tree, pol) }); n > 16<<20 {
		t.Errorf("reading a planted record of %d bytes allocated %d MiB", ledger.MaxRecord+1, n>>20)
	}
	if !errors.Is(err, ErrTampered) {
		t.Errorf("the cycle with a planted record = %v, want ErrTampered", err)
	}

	// The same for a record already read, replaced by a planted one; and for
	// the first record of a machine no member knows, read on every cycle to
	// tell whether it made a remote of its own.
	if err := os.Remove(next); err != nil {
		t.Fatal(err)
	}
	stranger := strings.Repeat("ab", 16)
	if err := os.MkdirAll(filepath.Join(root, "logs", stranger), 0o700); err != nil {
		t.Fatal(err)
	}
	plant(t, filepath.Join(root, filepath.FromSlash(ledger.Name(stranger, 1))), ledger.MaxRecord+1)
	if n := allocated(func() { _, err = Cycle(ctx, pc.Machine, pc.tree, pol) }); n > 16<<20 || err != nil {
		t.Errorf("reading a planted first record of a stranger allocated %d MiB, and = %v", n>>20, err)
	}
	plant(t, filepath.Join(root, filepath.FromSlash(ledger.Name(me, logSeq(t, pc.Machine, me)))), ledger.MaxRecord+1)
	if n := allocated(func() { _, err = Cycle(ctx, pc.Machine, pc.tree, pol) }); n > 16<<20 || !errors.Is(err, ErrTampered) {
		t.Errorf("reading a record read before, replaced by a planted one, allocated %d MiB, and = %v, want ErrTampered", n>>20, err)
	}

	// Letting a machine in reads what the remote holds before trusting it:
	// the request, every record in the logs while looking for enrollments,
	// and the enrolling machine's log up to its enrollment.
	root2 := t.TempDir()
	member, joiner := machine(t, root2), machine(t, root2)
	if err := Init(ctx, member); err != nil {
		t.Fatal(err)
	}
	if _, err := Request(ctx, joiner); err != nil {
		t.Fatal(err)
	}
	request := filepath.Join(root2, "requests", joiner.Identity.Machine)
	saved, err := os.ReadFile(request)
	if err != nil {
		t.Fatal(err)
	}
	plant(t, request, planted)
	if n := allocated(func() { err = Enroll(ctx, member, joiner.Identity.Machine, fingerprintOf(joiner)) }); n > 16<<20 || err == nil {
		t.Errorf("enrolling from a planted request allocated %d MiB, and = %v", n>>20, err)
	}
	if err := os.WriteFile(request, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Enroll(ctx, member, joiner.Identity.Machine, fingerprintOf(joiner)); err != nil {
		t.Fatal(err)
	}
	plant(t, filepath.Join(root2, filepath.FromSlash(ledger.Name(member.Identity.Machine, 1))), ledger.MaxRecord+1)
	if n := allocated(func() { err = Join(ctx, joiner, fingerprintOf(member)) }); n > 16<<20 || err == nil {
		t.Errorf("joining past a planted record allocated %d MiB, and = %v", n>>20, err)
	}

	// Init run again after it stopped reads the genesis it left.
	root3 := t.TempDir()
	starter := machine(t, root3)
	genesis := filepath.Join(root3, filepath.FromSlash(ledger.Name(starter.Identity.Machine, 1)))
	if err := os.MkdirAll(filepath.Dir(genesis), 0o700); err != nil {
		t.Fatal(err)
	}
	plant(t, genesis, ledger.MaxRecord+1)
	if n := allocated(func() { err = Init(ctx, starter) }); n > 16<<20 || err == nil {
		t.Errorf("Init over a planted genesis allocated %d MiB, and = %v", n>>20, err)
	}
}

// logSeq returns how far m has read the log of machine.
func logSeq(t *testing.T, m Machine, machine string) uint64 {
	t.Helper()
	s, err := open(m)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	return s.state.Logs[machine].Seq
}

// plant makes path a file of size bytes, as a hostile remote might.
func plant(t *testing.T, path string, size int64) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
}

// A machine never stores a record larger than any machine reads: every
// reader would take its log for tampered with.
func TestARecordLargerThanAnyReaderReadsIsNotStored(t *testing.T) {
	t.Parallel()
	laptop, _, root := pair(t)
	s := openSession(t, laptop)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	seq := s.state.Logs[laptop.Identity.Machine].Seq + 1
	body, err := json.Marshal(changeBody{Versions: []Version{{Path: notesPath}}})
	if err != nil {
		t.Fatal(err)
	}
	s.maxRecord = 100
	if err := s.append(ctx, ledger.Change, body); err == nil {
		t.Fatal("a record over the limit was appended")
	} else if !strings.HasSuffix(err.Error(), "more than the 100 any machine reads; nothing was published") ||
		!strings.HasPrefix(err.Error(), "reconcile: the record would hold ") {
		t.Errorf("a record over the limit = %v, not what memory always said", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(ledger.Name(laptop.Identity.Machine, seq)))); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the record over the limit was stored: %v", err)
	}
	s.maxRecord = ledger.MaxRecord
	if err := s.append(ctx, ledger.Change, body); err != nil {
		t.Errorf("the same record within the limit = %v", err)
	}
}
