package reconcile

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// storeMachine is the machine the store tests' states belong to.
const storeMachine = "0123456789abcdef0123456789abcdef"

// newTestStore makes a store in a folder of its own and opens it.
func newTestStore(t *testing.T) (string, *store, *state) {
	t.Helper()
	dir := t.TempDir()
	st := &state{Machine: storeMachine, Epoch: 1, Wrap: []byte("wrap"), Class: ledger.Workspace,
		Members: map[string]memberKeys{}, Logs: map[string]position{}, Local: map[string]string{}, Left: map[string]departure{}}
	if err := createStore(dir, st); err != nil {
		t.Fatal(err)
	}
	s, st := openTestStore(t, dir)
	return dir, s, st
}

func openTestStore(t *testing.T, dir string) (*store, *state) {
	t.Helper()
	s, st, err := openStore(dir, storeMachine, ledger.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	return s, st
}

// graphOf is the graph of the versions s holds.
func graphOf(t *testing.T, s *store) *Graph {
	t.Helper()
	g := newGraph(ledger.Workspace)
	for _, id := range slices.Sorted(maps.Keys(s.versions)) {
		if _, err := g.Add(s.versions[id]); err != nil {
			t.Fatal(err)
		}
	}
	return g
}

// step is what the store tests' writers do at their i-th step: a version of
// a path of its own, that path on it, the log read to i.
func step(st *state, g *Graph, i int) error {
	v := Version{Path: fmt.Sprintf("f/%06d", i), Content: fmt.Sprintf("%064x", i), Blob: fmt.Sprintf("blobs/%s/%064x", storeMachine, i),
		Size: int64(i), Time: int64(i) * 1e9}
	id, err := g.Add(v)
	if err != nil {
		return err
	}
	st.Local[v.Path] = id
	st.Logs[storeMachine] = position{Seq: uint64(i + 1), Digest: fmt.Sprintf("%064x", i)}
	return nil
}

// stepsHeld returns how many steps s holds, and an error unless it holds
// exactly those steps' versions, paths and position, and, of their blobs,
// the first ones: what any prefix of the writers' frames holds. A writer
// that stores blobs stores each after its step: those tests check there is
// at most one fewer.
func stepsHeld(s *store, st *state) (int, error) {
	n := len(s.versions)
	for i := range n {
		v := Version{Path: fmt.Sprintf("f/%06d", i), Content: fmt.Sprintf("%064x", i)}
		id := workspaceID(v)
		if _, ok := s.versions[id]; !ok {
			return n, fmt.Errorf("%d versions held, and not the one of step %d", n, i)
		}
		if st.Local[v.Path] != id {
			return n, fmt.Errorf("step %d's version is held but its path is on %q", i, st.Local[v.Path])
		}
	}
	if len(st.Local) != n {
		return n, fmt.Errorf("%d versions held, and %d paths", n, len(st.Local))
	}
	if got := st.Logs[storeMachine].Seq; got != uint64(n) {
		return n, fmt.Errorf("%d versions held, and the log read to %d", n, got)
	}
	blobs := len(s.blobs)
	if blobs > n {
		return n, fmt.Errorf("%d versions held, and %d blobs", n, blobs)
	}
	for i := range blobs {
		if _, ok := s.blobs[fmt.Sprintf("%064x", i)]; !ok {
			return n, fmt.Errorf("%d blobs held, and not step %d's", blobs, i)
		}
	}
	return n, nil
}

// A store gives back, opened again, all it was given: the state, the
// versions with their workspace fields, the paths, the scan cache and the
// blobs.
func TestAStoreKeepsWhatItWasGiven(t *testing.T) {
	t.Parallel()
	dir, s, st := newTestStore(t)
	g := graphOf(t, s)
	for i := range 3 {
		if err := step(st, g, i); err != nil {
			t.Fatal(err)
		}
	}
	child := Version{Path: "f/000000", Parents: []string{st.Local["f/000000"]}, Content: "c2", Blob: "b2", Zone: 3, Time: 7}
	id, err := g.Add(child)
	if err != nil {
		t.Fatal(err)
	}
	st.Local["f/000000"] = id
	st.Members[storeMachine] = memberKeys{Machine: storeMachine, Recipient: "r", Signing: []byte("k")}
	st.Left["other"] = departure{Seq: 4, Note: "moved"}
	if err := s.flush(st, g); err != nil {
		t.Fatal(err)
	}
	scan := workspace.Scan{Started: time.Unix(0, 1234567890), Files: []workspace.File{
		{Path: "a", Size: 1, ModTime: 2, Hash: "h1"}, {Path: "b/c", Size: 3, ModTime: 4, Hash: "h2", Zone: 3}}}
	if err := s.saveScan(scan, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.wrote(st, "w", "id-w", &workspace.File{Path: "w", Size: 9, ModTime: 10, Hash: "h3"}); err != nil {
		t.Fatal(err)
	}
	if err := s.storedBlob("sum", "blobs/x/y"); err != nil {
		t.Fatal(err)
	}
	if err := s.commit(); err != nil {
		t.Fatal(err)
	}
	s.close()

	again, back := openTestStore(t, dir)
	if !reflect.DeepEqual(back, st) {
		t.Errorf("the state read back is\n%+v\nwant\n%+v", back, st)
	}
	g2 := graphOf(t, again)
	if !reflect.DeepEqual(g2.all(), g.all()) {
		t.Errorf("the versions read back are\n%+v\nwant\n%+v", g2.all(), g.all())
	}
	last := again.lastScan()
	want := append(slices.Clone(scan.Files), workspace.File{Path: "w", Size: 9, ModTime: 10, Hash: "h3"})
	if !last.Started.Equal(scan.Started) || !reflect.DeepEqual(last.Files, want) {
		t.Errorf("the scan read back is %v %+v, want %v %+v", last.Started, last.Files, scan.Started, want)
	}
	if name, ok := again.blob("sum"); !ok || name != "blobs/x/y" {
		t.Errorf("the blob read back is %q %v", name, ok)
	}
	if _, ok := again.blob("other"); ok {
		t.Error("a blob never stored is found")
	}
}

// A scan saved again keeps only what changed: a file changed, one gone, one
// new, the time; a path written as removed leaves the cache and the paths.
func TestAScanIsSavedByWhatChanged(t *testing.T) {
	t.Parallel()
	dir, s, st := newTestStore(t)
	first := workspace.Scan{Started: time.Unix(5, 0), Files: []workspace.File{
		{Path: "a", Size: 1, Hash: "1"}, {Path: "b", Size: 2, Hash: "2"}, {Path: "c", Size: 3, Hash: "3"}}}
	if err := s.saveScan(first, nil, nil); err != nil {
		t.Fatal(err)
	}
	before := s.size
	if err := s.saveScan(first, nil, nil); err != nil {
		t.Fatal(err)
	}
	if s.size != before {
		t.Errorf("the same scan saved again wrote %d bytes", s.size-before)
	}
	second := workspace.Scan{Started: time.Unix(6, 0), Files: []workspace.File{
		{Path: "a", Size: 1, Hash: "1"}, {Path: "c", Size: 30, Hash: "33"}, {Path: "d", Size: 4, Hash: "4"}}}
	if err := s.saveScan(second, nil, nil); err != nil {
		t.Fatal(err)
	}
	st.Local["a"] = "id-a"
	if err := s.wrote(st, "a", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.commit(); err != nil {
		t.Fatal(err)
	}
	s.close()
	again, back := openTestStore(t, dir)
	last := again.lastScan()
	want := second.Files[1:]
	if !last.Started.Equal(second.Started) || !reflect.DeepEqual(last.Files, want) {
		t.Errorf("the scan read back is %v %+v, want %v %+v", last.Started, last.Files, second.Started, want)
	}
	if _, ok := back.Local["a"]; ok {
		t.Error("a path written as removed is still on a version")
	}
	if err := again.saveScan(workspace.Scan{}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if last := again.lastScan(); !last.Started.IsZero() || len(last.Files) != 0 {
		t.Errorf("an empty scan saved reads back as %v %+v", last.Started, last.Files)
	}
}

// A store with nothing changed is not written to; one whose versions
// changed only in their workspace fields writes them again.
func TestAStoreWritesOnlyWhatChanged(t *testing.T) {
	t.Parallel()
	_, s, st := newTestStore(t)
	g := graphOf(t, s)
	if err := step(st, g, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.flush(st, g); err != nil {
		t.Fatal(err)
	}
	before := s.size
	if err := s.flush(st, g); err != nil {
		t.Fatal(err)
	}
	if s.size != before {
		t.Errorf("a flush of nothing new wrote %d bytes", s.size-before)
	}
	v := Version{Path: "f/000000", Content: fmt.Sprintf("%064x", 0), Blob: fmt.Sprintf("blobs/%s/%064x", storeMachine, 0), Zone: 3}
	if _, err := g.Add(v); err != nil {
		t.Fatal(err)
	}
	if err := s.flush(st, g); err != nil {
		t.Fatal(err)
	}
	if s.size == before {
		t.Error("a version whose zone rose was not written again")
	}
	if got := s.versions[workspaceID(v)].Zone; got != 3 {
		t.Errorf("the version's zone kept is %d, want 3", got)
	}
	id := workspaceID(v)
	for name, change := range map[string]func(){
		"size": func() { v.Size = 1 << 40; _, _ = g.Add(v) },
		"time": func() { v.Time = 1 << 50; _, _ = g.Add(v) },
		"blob": func() { g.setBlob(id, "blobs/elsewhere") },
	} {
		change()
		before := s.size
		if err := s.flush(st, g); err != nil {
			t.Fatal(err)
		}
		if s.size == before {
			t.Errorf("a version whose %s changed was not written again", name)
		}
	}
	if got, want := s.versions[id], g.versions[id]; !reflect.DeepEqual(got, want) {
		t.Errorf("the version kept is %+v, want %+v", got, want)
	}
	delete(st.Local, "f/000000")
	if err := s.flush(st, g); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.local["f/000000"]; ok {
		t.Error("a path no longer on a version is still kept on one")
	}
}

// Versions written in one flush are kept parents first, whatever their ids,
// so the graph built from the store has none waiting.
func TestAStoreKeepsParentsBeforeTheirChildren(t *testing.T) {
	t.Parallel()
	dir, s, st := newTestStore(t)
	g := graphOf(t, s)
	parent := ""
	var chain []string
	for i := range 40 {
		v := Version{Path: "p", Content: fmt.Sprintf("c%d", i), Blob: fmt.Sprintf("b%d", i)}
		if parent != "" {
			v.Parents = []string{parent}
		}
		id, err := g.Add(v)
		if err != nil {
			t.Fatal(err)
		}
		chain, parent = append(chain, id), id
	}
	st.Local["p"] = parent
	if err := s.flush(st, g); err != nil {
		t.Fatal(err)
	}
	s.close()
	again, _ := openTestStore(t, dir)
	at := map[string]int{}
	for i, id := range again.order {
		at[id] = i
	}
	for i := 1; i < len(chain); i++ {
		if at[chain[i-1]] >= at[chain[i]] {
			t.Fatalf("version %d of the chain is kept at %d, its parent at %d", i, at[chain[i]], at[chain[i-1]])
		}
	}
	g2, err := again.graph(ledger.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	if got := g2.Heads("p"); len(got) != 1 || got[0] != parent {
		t.Errorf("the heads of the chain read back are %v", got)
	}
}

// A store cut anywhere reads as it was at the end of its last whole frame,
// and is cut back to there, so what is appended next reads; the same for
// zeros after the cut, as a power cut leaves.
func TestAStoreCutShortReadsAsItsLastWholeFrame(t *testing.T) {
	t.Parallel()
	dir, s, st := newTestStore(t)
	g := graphOf(t, s)
	ends := []int64{s.size}
	for i := range 4 {
		if err := step(st, g, i); err != nil {
			t.Fatal(err)
		}
		if err := s.flush(st, g); err != nil {
			t.Fatal(err)
		}
		ends = append(ends, s.size)
	}
	if err := s.commit(); err != nil {
		t.Fatal(err)
	}
	s.close()
	whole, err := os.ReadFile(filepath.Join(dir, storeFile))
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(whole)) != ends[len(ends)-1] {
		t.Fatalf("the store holds %d bytes, and its frames end at %d", len(whole), ends[len(ends)-1])
	}
	framesBefore := func(n int64) int {
		k := 0
		for k+1 < len(ends) && ends[k+1] <= n {
			k++
		}
		return k
	}
	// Every byte of the last frame's length and CRC, some of its entries,
	// and around each frame's end and head.
	cuts := map[int64]bool{}
	for c := ends[len(ends)-2]; c <= ends[len(ends)-1]; c++ {
		if c-ends[len(ends)-2] <= frameHead || c%23 == 0 {
			cuts[c] = true
		}
	}
	for _, e := range ends {
		for _, d := range []int64{-1, 0, 1, frameHead - 1, frameHead, frameHead + 1} {
			if c := e + d; c >= ends[0] && c <= int64(len(whole)) {
				cuts[c] = true
			}
		}
	}
	tails := map[string][]byte{"nothing": nil, "zeros": make([]byte, 40), "many zeros": make([]byte, 5000)}
	sub := t.TempDir()
	for _, cut := range slices.Sorted(maps.Keys(cuts)) {
		for name, tail := range tails {
			if tail == nil && cut == int64(len(whole)) {
				continue
			}
			data := append(slices.Clone(whole[:cut]), tail...)
			if err := os.WriteFile(filepath.Join(sub, storeFile), data, 0o600); err != nil {
				t.Fatal(err)
			}
			again, back, err := openStore(sub, storeMachine, ledger.Workspace)
			if err != nil {
				t.Fatalf("cut at %d, then %s: %v", cut, name, err)
			}
			t.Cleanup(again.close)
			want := framesBefore(cut)
			if n, err := stepsHeld(again, back); err != nil || n != want {
				t.Fatalf("cut at %d, then %s: %d steps read (%v), want %d", cut, name, n, err, want)
			}
			if info, err := os.Stat(filepath.Join(sub, storeFile)); err != nil || info.Size() != ends[want] {
				t.Fatalf("cut at %d, then %s: the file was not cut back to %d: %v", cut, name, ends[want], err)
			}
			g2 := graphOf(t, again)
			if err := step(back, g2, want); err != nil {
				t.Fatal(err)
			}
			if err := again.flush(back, g2); err != nil {
				t.Fatal(err)
			}
			again.close()
			third, back3, err := openStore(sub, storeMachine, ledger.Workspace)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(third.close)
			if n, err := stepsHeld(third, back3); err != nil || n != want+1 {
				t.Fatalf("cut at %d, then %s, then a step: %d steps read (%v), want %d", cut, name, n, err, want+1)
			}
			third.close()
		}
	}
}

// Found by the independent review: a frame damaged in the middle of the
// file, with frames committed after it, was taken for a stop's and every
// frame after it cut off for good, saying nothing. No stop or power cut
// leaves more than zeros after a frame that does not read: such a store is
// refused and left as it is; a reader without the lock reads it to there.
func TestAStoreDamagedMidwayIsRefusedNotCut(t *testing.T) {
	t.Parallel()
	dir, s, st := newTestStore(t)
	g := graphOf(t, s)
	var ends []int64
	for i := range 4 {
		if err := step(st, g, i); err != nil {
			t.Fatal(err)
		}
		if err := s.flush(st, g); err != nil {
			t.Fatal(err)
		}
		if err := s.commit(); err != nil {
			t.Fatal(err)
		}
		ends = append(ends, s.size)
	}
	s.close()
	path := filepath.Join(dir, storeFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, at := range map[string]int64{"a bit of an entry": ends[0] + frameHead + 3, "a bit of a length": ends[0] + 1,
		"a bit of the length's CRC": ends[0] + 5, "a bit of the entries' CRC": ends[0] + 9} {
		damaged := slices.Clone(data)
		damaged[at] ^= 0x40
		if err := os.WriteFile(path, damaged, 0o600); err != nil {
			t.Fatal(err)
		}
		if again, _, err := openStore(dir, storeMachine, ledger.Workspace); !errors.Is(err, errDamaged) {
			if again != nil {
				again.close()
			}
			t.Errorf("%s damaged mid-file: opened (%v)", name, err)
		}
		if got, _ := os.ReadFile(path); !bytes.Equal(got, damaged) {
			t.Errorf("%s damaged mid-file: the file was changed from %d bytes to %d", name, len(damaged), len(got))
		}
		r, back, err := readStore(dir, storeMachine)
		if err != nil {
			t.Fatalf("%s damaged mid-file: a reader without the lock = %v", name, err)
		}
		if n, err := stepsHeld(r, back); err != nil || n != 1 {
			t.Errorf("%s damaged mid-file: a reader without the lock read %d steps (%v), want 1", name, n, err)
		}
	}
	// The same frame followed by nothing but zeros is what a power cut
	// leaves: cut.
	cutHere := slices.Clone(data[:ends[1]])
	cutHere[ends[0]+frameHead+3] ^= 0x40
	cutHere = append(cutHere, make([]byte, 300)...)
	if err := os.WriteFile(path, cutHere, 0o600); err != nil {
		t.Fatal(err)
	}
	again, back, err := openStore(dir, storeMachine, ledger.Workspace)
	if err != nil {
		t.Fatalf("a frame that does not read, then zeros: %v", err)
	}
	defer again.close()
	if n, err := stepsHeld(again, back); err != nil || n != 1 {
		t.Errorf("a frame that does not read, then zeros: %d steps read (%v), want 1", n, err)
	}
}

// Found by the independent review: a walk that took a parent on its stack
// for written kept a merge's second parent before the first, its own
// parent. A merge X of A and B, B a child of A, with ids X < A < B.
func TestAMergeIsKeptAfterBothItsParents(t *testing.T) {
	t.Parallel()
	var a, b, x Version
	var ia, ib, ix string
	for i := 0; ; i++ {
		a = Version{Path: "p", Content: fmt.Sprintf("a%d", i), Blob: "ba"}
		ia = workspaceID(a)
		b = Version{Path: "p", Parents: []string{ia}, Content: fmt.Sprintf("b%d", i), Blob: "bb"}
		ib = workspaceID(b)
		if ia < ib {
			break
		}
	}
	for i := 0; ; i++ {
		x = Version{Path: "p", Parents: []string{ia, ib}, Content: fmt.Sprintf("x%d", i), Blob: "bx"}
		ix = workspaceID(x)
		if ix < ia {
			break
		}
	}
	dir, s, st := newTestStore(t)
	g := graphOf(t, s)
	for _, v := range []Version{a, b, x} {
		if _, err := g.Add(v); err != nil {
			t.Fatal(err)
		}
	}
	st.Local["p"] = ix
	if err := s.flush(st, g); err != nil {
		t.Fatal(err)
	}
	s.close()
	again, _ := openTestStore(t, dir)
	at := map[string]int{}
	for i, id := range again.order {
		at[id] = i
	}
	if at[ia] >= at[ib] || at[ib] >= at[ix] {
		t.Errorf("kept in the order A %d, B %d, X %d", at[ia], at[ib], at[ix])
	}
}

// Found by the independent review: wrote told the store alone, and the
// next save wrote the path back to what the session's Local said, leaving
// its scan-cache entry: Local and the cache no longer went together.
func TestAWriteStaysAfterTheNextSave(t *testing.T) {
	t.Parallel()
	dir, s, st := newTestStore(t)
	g := graphOf(t, s)
	id, err := g.Add(Version{Path: "w", Content: "cw", Blob: "bw"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.flush(st, g); err != nil {
		t.Fatal(err)
	}
	if err := s.wrote(st, "w", id, &workspace.File{Path: "w", Size: 2, ModTime: 3, Hash: "hw"}); err != nil {
		t.Fatal(err)
	}
	st.Logs["other"] = position{Seq: 1}
	if err := s.flush(st, g); err != nil {
		t.Fatal(err)
	}
	if err := s.commit(); err != nil {
		t.Fatal(err)
	}
	s.close()
	again, back := openTestStore(t, dir)
	if _, cached := again.files["w"]; back.Local["w"] != id || !cached {
		t.Errorf("after a write and a save, Local[w] = %q (want %q), the scan cache holding w: %v", back.Local["w"], id, cached)
	}
}

// Found by the independent review: a store that could not be written anew
// failed the commit, though what it committed was flushed, and every commit
// after it tried again. The commit stands; writing anew waits for the next
// session.
func TestAStoreNotWrittenAnewStillCommits(t *testing.T) {
	t.Parallel()
	dir, s, st := newTestStore(t)
	s.slack = 1 << 10
	tries := 0
	s.prepare = func(string, func(io.Writer) error) (*atomicfile.Pending, error) {
		tries++
		return nil, errors.New("no room")
	}
	g := graphOf(t, s)
	for i := range 3 {
		if err := step(st, g, i); err != nil {
			t.Fatal(err)
		}
		for j := range 40 {
			st.Logs["other"] = position{Seq: uint64(j)}
			if err := s.flush(st, g); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.commit(); err != nil {
			t.Errorf("a commit whose writing anew failed = %v", err)
		}
	}
	if tries != 1 || s.unsettled == nil {
		t.Errorf("writing anew was tried %d times in one session (%v), want once", tries, s.unsettled)
	}
	s.close()
	again, back := openTestStore(t, dir)
	delete(back.Logs, "other")
	if n, err := stepsHeld(again, back); err != nil || n != 3 {
		t.Errorf("after commits whose writing anew failed, %d steps read (%v), want 3", n, err)
	}
	again.slack = 1 << 10
	if err := again.commit(); err != nil || again.size >= s.size {
		t.Errorf("the next session did not write it anew: %v, %d bytes of %d", err, again.size, s.size)
	}
}

// The graph a store builds holds nothing new; a version added is, as is
// one whose workspace fields or blob changed, and nothing else.
func TestAWorkspaceGraphNotesWhatChanged(t *testing.T) {
	t.Parallel()
	_, s, st := newTestStore(t)
	g := graphOf(t, s)
	for i := range 3 {
		if err := step(st, g, i); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.flush(st, g); err != nil {
		t.Fatal(err)
	}
	if len(g.fresh) != 0 {
		t.Fatalf("after a flush %d versions are still new", len(g.fresh))
	}
	g2, err := s.graph(ledger.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	if len(g2.fresh) != 0 {
		t.Errorf("a graph built from the store holds %d versions new", len(g2.fresh))
	}
	v := Version{Path: "f/000001", Content: fmt.Sprintf("%064x", 1), Blob: fmt.Sprintf("blobs/%s/%064x", storeMachine, 1), Size: 1, Time: 1e9}
	if _, err := g2.Add(v); err != nil || len(g2.fresh) != 0 {
		t.Errorf("a version added again as it was is new: %v %v", err, g2.fresh)
	}
	v.Zone = 3
	if _, err := g2.Add(v); err != nil || len(g2.fresh) != 1 {
		t.Errorf("a version whose zone rose is not new: %v %v", err, g2.fresh)
	}
	if NewGraph().fresh != nil {
		t.Error("memory's graph keeps notes of what changed")
	}
}

// What is not a store, or a store this program cannot read, is refused and
// left as it is, never cut: a file of nothing, one that does not begin as a
// store, one of another format, and a frame that reads but holds an entry
// of a kind not known.
func TestAStoreNotReadIsRefusedAndLeftAsItIs(t *testing.T) {
	t.Parallel()
	dir, s, st := newTestStore(t)
	s.close()
	good, err := os.ReadFile(filepath.Join(dir, storeFile))
	if err != nil {
		t.Fatal(err)
	}
	head, err := headOf(st)
	if err != nil {
		t.Fatal(err)
	}
	var known opWriter
	known.headBytes(head)
	headFrame := known.frames()[0]
	memory := *st
	memory.Class = ledger.Memory
	var asMemory opWriter
	if err := asMemory.head(&memory); err != nil {
		t.Fatal(err)
	}
	memoryHead := asMemory.frames()[0]
	unknown := append(slices.Clone(headFrame), 99, 1, 2, 3)
	cases := map[string][]byte{
		"nothing":             nil,
		"not a store":         append(frame([]byte("ruki-station something else\n\x01")), frame(headFrame)...),
		"another format":      append(frame([]byte(storeMagic+"\x02")), good[len(frame(header())):]...),
		"a header cut":        good[:10],
		"an entry not known":  append(slices.Clone(good), frame(unknown)...),
		"an entry cut":        append(slices.Clone(good), frame([]byte{opLocal, 5, 'a'})...),
		"a header of no name": append(frame([]byte{storeFormat}), frame(headFrame)...),
		"countless parents": append(slices.Clone(good),
			frame(append([]byte{opVersion, 1, 'p'}, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f, 1, 'x'))...),
		"memory's class": append(frame(header()), frame(memoryHead)...),
	}
	for name, data := range cases {
		sub := t.TempDir()
		path := filepath.Join(sub, storeFile)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := openStore(sub, storeMachine, ledger.Workspace); err == nil {
			t.Errorf("%s: opened", name)
		}
		if got, _ := os.ReadFile(path); !bytes.Equal(got, data) {
			t.Errorf("%s: the file was changed to %d bytes from %d", name, len(got), len(data))
		}
	}
	if _, _, err := openStore(dir, "ffffffffffffffffffffffffffffffff", ledger.Workspace); err == nil || !strings.Contains(err.Error(), "belongs to machine") {
		t.Errorf("another machine's store opened: %v", err)
	}
}

// A store holding mostly what no longer stands is written anew at a
// commit, and reads as before; what a stop left of an earlier writing anew
// is removed when it is opened.
func TestAStoreIsWrittenAnewWhenMostlyStale(t *testing.T) {
	t.Parallel()
	dir, s, st := newTestStore(t)
	s.slack = 4 << 10
	g := graphOf(t, s)
	for i := range 3 {
		if err := step(st, g, i); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.flush(st, g); err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		st.Logs["other"] = position{Seq: uint64(i), Digest: fmt.Sprintf("%064x", i)}
		if err := s.flush(st, g); err != nil {
			t.Fatal(err)
		}
	}
	grown := s.size
	if err := s.commit(); err != nil {
		t.Fatal(err)
	}
	if s.size >= grown/4 {
		t.Errorf("written anew, the store holds %d bytes of the %d it held", s.size, grown)
	}
	info, err := os.Stat(filepath.Join(dir, storeFile))
	if err != nil || info.Size() != s.size {
		t.Fatalf("the store holds %v bytes, and is said to hold %d: %v", info.Size(), s.size, err)
	}
	if err := step(st, g, 3); err != nil {
		t.Fatal(err)
	}
	if err := s.flush(st, g); err != nil {
		t.Fatal(err)
	}
	scan := workspace.Scan{Started: time.Unix(0, 77), Files: []workspace.File{{Path: "a", Size: 1, Hash: "h"}}}
	if err := s.saveScan(scan, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.storedBlob(fmt.Sprintf("%064x", 0), "name"); err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		st.Logs["other"] = position{Seq: uint64(1000 + i)}
		if err := s.flush(st, g); err != nil {
			t.Fatal(err)
		}
	}
	grown = s.size
	if err := s.commit(); err != nil {
		t.Fatal(err)
	}
	if s.size >= grown/4 {
		t.Errorf("written anew again, the store holds %d bytes of the %d it held", s.size, grown)
	}
	s.close()
	left := filepath.Join(dir, atomicfile.TempPrefix+"stopped")
	if err := os.WriteFile(left, []byte("half a store"), 0o600); err != nil {
		t.Fatal(err)
	}
	again, back := openTestStore(t, dir)
	delete(back.Logs, "other")
	if n, err := stepsHeld(again, back); err != nil || n != 4 {
		t.Errorf("written anew, then a step: %d steps read (%v), want 4", n, err)
	}
	if last := again.lastScan(); !last.Started.Equal(scan.Started) || !reflect.DeepEqual(last.Files, scan.Files) {
		t.Errorf("written anew, the scan reads back as %v %+v", last.Started, last.Files)
	}
	if name, ok := again.blob(fmt.Sprintf("%064x", 0)); !ok || name != "name" {
		t.Errorf("written anew, the blob reads back as %q %v", name, ok)
	}
	if _, err := os.Lstat(left); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("what a stopped writing left is still there: %v", err)
	}
}

// A store opened only to read refuses to be written.
func TestAStoreReadWithoutTheLockIsNotWritten(t *testing.T) {
	t.Parallel()
	dir, s, _ := newTestStore(t)
	s.close()
	r, _, err := readStore(dir, storeMachine)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.storedBlob("a", "b"); err == nil {
		t.Error("a store read without the lock was written")
	}
	if err := r.commit(); err == nil {
		t.Error("a store read without the lock was committed")
	}
}

// A reader without the lock, as status, reads the store whole while a
// writer appends, commits and writes it anew: every time as the writer left
// it after one of its steps.
func TestAStoreIsReadWithoutTheLockWhileWritten(t *testing.T) {
	t.Parallel()
	dir, s, st := newTestStore(t)
	s.slack = 8 << 10
	g := graphOf(t, s)
	const total = 300
	done := make(chan error, 1)
	go func() {
		for i := range total {
			if err := step(st, g, i); err != nil {
				done <- err
				return
			}
			if err := s.flush(st, g); err != nil {
				done <- err
				return
			}
			if err := s.storedBlob(fmt.Sprintf("%064x", i), "b"); err != nil {
				done <- err
				return
			}
			st.Logs["other"] = position{Seq: uint64(i)}
			if err := s.flush(st, g); err != nil {
				done <- err
				return
			}
			if i%3 == 0 {
				if err := s.commit(); err != nil {
					done <- err
					return
				}
			}
		}
		done <- nil
	}()
	reads, last := 0, -1
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			if reads < 10 {
				t.Errorf("only %d reads while the store was written", reads)
			}
			return
		default:
		}
		r, back, err := readStore(dir, storeMachine)
		if err != nil {
			t.Fatalf("read %d: %v", reads, err)
		}
		delete(back.Logs, "other")
		n, err := stepsHeld(r, back)
		if err != nil {
			t.Fatalf("read %d: %v", reads, err)
		}
		if len(r.blobs) < n-1 {
			t.Fatalf("read %d holds %d steps, and %d blobs", reads, n, len(r.blobs))
		}
		if n < last {
			t.Fatalf("read %d holds %d steps, after a read of %d", reads, n, last)
		}
		last = n
		reads++
	}
}

// The reason for the store's frames: a process killed while it writes,
// commits or writes the store anew leaves a store that reads, holding every
// step it finished, and goes on from there.
func TestAStoreKilledMidwayKeepsEveryStepItFinished(t *testing.T) {
	t.Parallel()
	dir, s, _ := newTestStore(t)
	s.close()
	runs := 12
	if testing.Short() {
		runs = 4
	}
	r := rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 7))
	killedDuring, held := 0, 0
	for run := range runs {
		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHelperWritesTheStoreUntilKilled$")
		child.Env = append(os.Environ(), "RUKI_STORE_HELPER="+dir)
		out, err := child.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		lines, begun := make(chan []string, 1), make(chan struct{})
		go func() {
			var got []string
			sc := bufio.NewScanner(out)
			for sc.Scan() {
				if sc.Text() == "begun" {
					close(begun)
				}
				got = append(got, sc.Text())
			}
			lines <- got
		}()
		// The helper says when it has begun; it is killed some time after.
		select {
		case <-begun:
		case <-time.After(time.Minute):
			t.Fatal("the helper did not begin")
		}
		time.Sleep(time.Duration(r.IntN(150)) * time.Millisecond)
		if err := child.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		got := <-lines
		_ = child.Wait()
		if code := child.ProcessState.ExitCode(); code == 2 {
			t.Fatalf("run %d: the helper failed: %v", run, got)
		}
		finished := held - 1
		for _, line := range got {
			if n, ok := strings.CutPrefix(line, "flushed "); ok {
				finished, _ = strconv.Atoi(n)
			}
		}
		if finished >= held {
			killedDuring++
		}
		again, back, err := openStore(dir, storeMachine, ledger.Workspace)
		if err != nil {
			t.Fatalf("run %d: the store does not open after the kill: %v", run, err)
		}
		n, err := stepsHeld(again, back)
		blobs := len(again.blobs)
		again.close()
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if blobs < n-1 {
			t.Fatalf("run %d: %d steps read, and %d blobs", run, n, blobs)
		}
		if n < finished+1 || n > finished+2 {
			t.Fatalf("run %d: %d steps read, and the helper said it finished step %d", run, n, finished)
		}
		held = n
		des, _ := os.ReadDir(dir)
		for _, d := range des {
			if strings.HasPrefix(d.Name(), atomicfile.TempPrefix) {
				t.Errorf("run %d: %s left after opening", run, d.Name())
			}
		}
	}
	if killedDuring == 0 {
		t.Error("no run was killed while it wrote")
	}
}

// TestHelperWritesTheStoreUntilKilled is run by
// TestAStoreKilledMidwayKeepsEveryStepItFinished in a process of its own: it
// takes steps until killed, committing every third and writing the store
// anew often, and says each step it finished.
func TestHelperWritesTheStoreUntilKilled(t *testing.T) {
	dir := os.Getenv("RUKI_STORE_HELPER")
	if dir == "" {
		t.Skip("run by TestAStoreKilledMidwayKeepsEveryStepItFinished")
	}
	s, st, err := openStore(dir, storeMachine, ledger.Workspace)
	if err != nil {
		os.Exit(2)
	}
	s.slack = 16 << 10
	g := newGraph(ledger.Workspace)
	for _, id := range slices.Sorted(maps.Keys(s.versions)) {
		if _, err := g.Add(s.versions[id]); err != nil {
			os.Exit(2)
		}
	}
	if n := len(s.versions); n > 0 {
		if _, ok := s.blobs[fmt.Sprintf("%064x", n-1)]; !ok {
			if err := s.storedBlob(fmt.Sprintf("%064x", n-1), "b"); err != nil {
				os.Exit(2)
			}
		}
	}
	_, _ = fmt.Fprintln(os.Stdout, "begun")
	for i := len(s.versions); ; i++ {
		if err := step(st, g, i); err != nil {
			os.Exit(2)
		}
		if err := s.flush(st, g); err != nil {
			os.Exit(2)
		}
		_, _ = fmt.Fprintf(os.Stdout, "flushed %d\n", i)
		if err := s.storedBlob(fmt.Sprintf("%064x", i), "b"); err != nil {
			os.Exit(2)
		}
		if i%3 == 0 {
			if err := s.commit(); err != nil {
				os.Exit(2)
			}
		}
	}
}

// A workspace machine keeps its state in a store, not in state.json; a
// machine given memory's class does not take it, nor the reverse.
func TestAWorkspaceMachineKeepsItsStateInAStore(t *testing.T) {
	t.Parallel()
	m := workspaceMachine(t, t.TempDir())
	if err := Init(ctx, m); err != nil {
		t.Fatal(err)
	}
	if !storeExists(m.State) {
		t.Fatal("no store after a workspace Init")
	}
	if _, err := os.Lstat(filepath.Join(m.State, stateFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a workspace Init wrote %s: %v", stateFile, err)
	}
	if !Joined(m.State) {
		t.Error("a workspace machine is not told joined")
	}
	asMemory := m
	asMemory.Class = ledger.Memory
	if _, err := open(asMemory); err == nil || !strings.Contains(err.Error(), "is of the "+className(ledger.Workspace)) {
		t.Errorf("a memory session opened a workspace state: %v", err)
	}
	if err := Init(ctx, asMemory); err == nil {
		t.Error("a memory Init went over a workspace state")
	}

	mem := machine(t, t.TempDir())
	if err := Init(ctx, mem); err != nil {
		t.Fatal(err)
	}
	asWorkspace := mem
	asWorkspace.Class = ledger.Workspace
	if _, err := open(asWorkspace); err == nil || !strings.Contains(err.Error(), "is of the memory class") {
		t.Errorf("a workspace session opened a memory state: %v", err)
	}
	st, err := Inspect(m.Identity, m.State)
	if err != nil || len(st.Members) != 1 {
		t.Errorf("status of a workspace machine = %+v, %v", st, err)
	}
}

// What a workspace session saves, the next reads: members a leave or an
// enroll changed, and the versions read, through the store.
func TestAWorkspaceSessionSavesThroughItsStore(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	laptop, pc := workspaceMachine(t, root), workspaceMachine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	enroll(t, laptop, pc)
	s := openSession(t, laptop)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	v := Version{Path: "a/b", Content: "c", Blob: "blobs/x/y", Size: 5, Zone: 3, Time: 9}
	body, err := json.Marshal(workspaceBody{Format: 1, Cycle: 1, Versions: []Version{v}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.append(ctx, ledger.Change, body); err != nil {
		t.Fatal(err)
	}
	id, err := s.graph.Add(v)
	if err != nil {
		t.Fatal(err)
	}
	s.state.Local[v.Path] = id
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	s.close()
	again := openSession(t, laptop)
	if got, ok := again.graph.Version(id); !ok || !reflect.DeepEqual(got, v) {
		t.Errorf("the version read back is %+v %v", got, ok)
	}
	if again.state.Local[v.Path] != id || len(again.state.Members) != 2 || again.state.Logs[laptop.Identity.Machine].Seq != 3 {
		t.Errorf("the state read back is %+v", again.state)
	}
	again.close()
	other := openSession(t, pc)
	if err := other.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	if err := other.save(); err != nil {
		t.Fatal(err)
	}
	other.close()
	third := openSession(t, pc)
	if _, ok := third.graph.Version(id); !ok {
		t.Error("the version the other machine read was not saved")
	}
}

// BenchmarkStoreSmallCommit is a cycle's commit of a small change: one
// version, its path, the log position, flushed to disk.
func BenchmarkStoreSmallCommit(b *testing.B) {
	dir := b.TempDir()
	st := &state{Machine: storeMachine, Epoch: 1, Class: ledger.Workspace,
		Members: map[string]memberKeys{}, Logs: map[string]position{}, Local: map[string]string{}, Left: map[string]departure{}}
	if err := createStore(dir, st); err != nil {
		b.Fatal(err)
	}
	s, st, err := openStore(dir, storeMachine, ledger.Workspace)
	if err != nil {
		b.Fatal(err)
	}
	defer s.close()
	g := newGraph(ledger.Workspace)
	i := 0
	for b.Loop() {
		if err := step(st, g, i); err != nil {
			b.Fatal(err)
		}
		if err := s.flush(st, g); err != nil {
			b.Fatal(err)
		}
		if err := s.commit(); err != nil {
			b.Fatal(err)
		}
		i++
	}
}

// BenchmarkStoreLoad loads a store of RUKI_STORE_VERSIONS versions (100,000
// if unset) over a seventh as many paths, and builds their graph, as a
// workspace session does when it opens.
func BenchmarkStoreLoad(b *testing.B) {
	n := 100_000
	if v, err := strconv.Atoi(os.Getenv("RUKI_STORE_VERSIONS")); err == nil {
		n = v
	}
	dir := b.TempDir()
	st := &state{Machine: storeMachine, Epoch: 1, Class: ledger.Workspace,
		Members: map[string]memberKeys{}, Logs: map[string]position{}, Local: map[string]string{}, Left: map[string]departure{}}
	if err := createStore(dir, st); err != nil {
		b.Fatal(err)
	}
	s, st, err := openStore(dir, storeMachine, ledger.Workspace)
	if err != nil {
		b.Fatal(err)
	}
	g := newGraph(ledger.Workspace)
	r := rand.New(rand.NewPCG(1, 2))
	hexOf := func(k int) string {
		buf := make([]byte, k)
		for i := range buf {
			buf[i] = byte(r.Uint32())
		}
		return hex.EncodeToString(buf)
	}
	paths := max(n/7, 1)
	last := make([]string, paths)
	for i := range n {
		p := r.IntN(paths)
		if i < paths {
			p = i
		}
		v := Version{Path: fmt.Sprintf("src/internal/reconcile/projects/notes/file-%d-%s.go", p, "abcd"), Content: hexOf(32),
			Blob: "blobs/" + storeMachine + "/" + hexOf(32), Size: r.Int64N(1 << 20), Time: r.Int64N(1 << 62)}
		if last[p] != "" {
			v.Parents = []string{last[p]}
		}
		id, err := g.Add(v)
		if err != nil {
			b.Fatal(err)
		}
		last[p] = id
		st.Local[v.Path] = id
		if i%4000 == 3999 {
			if err := s.flush(st, g); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := s.flush(st, g); err != nil {
		b.Fatal(err)
	}
	if err := s.commit(); err != nil {
		b.Fatal(err)
	}
	s.close()
	info, _ := os.Stat(filepath.Join(dir, storeFile))
	for b.Loop() {
		s, _, err := openStore(dir, storeMachine, ledger.Workspace)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := s.graph(ledger.Workspace); err != nil {
			b.Fatal(err)
		}
		s.close()
	}
	b.ReportMetric(float64(info.Size())/float64(n), "B/version")
}
