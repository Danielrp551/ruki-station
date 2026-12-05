// Package remotetest holds the promises every remote keeps, as tests that
// any implementation runs against itself: a folder, an S3 bucket, a server.
// What only one kind of storage can get wrong, such as a link planted in a
// folder, stays in that implementation's own tests.
package remotetest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/remote"
)

// Handles are two machines' handles on one remote.
type Handles struct {
	A, B remote.Remote
	// Plant stores data under key with no check at all, as someone writing
	// to the storage behind the remote's back would; nil when the storage
	// cannot be reached that way.
	Plant func(key string, data []byte)
}

// Backend makes a new, empty remote for each test.
type Backend func(t *testing.T) Handles

// limit is far above any object these tests store.
const limit = 16 << 20

// pageAndOne is one more name than a page of an S3 listing holds, so that a
// remote that pages has to read past the first.
const pageAndOne = 1001

// Run runs every promise against the remotes backend makes.
func Run(t *testing.T, backend Backend) {
	t.Helper()
	for _, c := range []struct {
		name string
		test func(*testing.T, Handles)
	}{
		{"AnObjectIsNeverReplaced", anObjectIsNeverReplaced},
		{"EmptyAndLargeObjects", emptyAndLargeObjects},
		{"TheLimitIsKept", theLimitIsKept},
		{"StoreCountsTheSameBytesAsStored", storeCountsTheSameBytesAsStored},
		{"TwoMachinesRacingForANameNeverBothWin", twoMachinesRacingForANameNeverBothWin},
		{"ReadersSeeAnObjectWholeOrNotAtAll", readersSeeAnObjectWholeOrNotAtAll},
		{"ListShowsWhatIsBelow", listShowsWhatIsBelow},
		{"DirsReadsOneLevel", dirsReadsOneLevel},
		{"BadNamesTouchNothing", badNamesTouchNothing},
		{"ACancelledCallDoesNothing", aCancelledCallDoesNothing},
		{"WhatIsNotAnObjectIsNeverSeen", whatIsNotAnObjectIsNeverSeen},
		{"StatTellsSizeAndTag", statTellsSizeAndTag},
		{"PutFileStoresOnlyWhatItsSumNames", putFileStoresOnlyWhatItsSumNames},
		{"GetToFillsTheSinkWithTheObject", getToFillsTheSinkWithTheObject},
		{"StreamerCallsRefuseAndStop", streamerCallsRefuseAndStop},
		{"ACallStoppedMidwayStops", aCallStoppedMidwayStops},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.test(t, backend(t))
		})
	}
}

func put(t *testing.T, r remote.Remote, name string, data []byte) {
	t.Helper()
	if err := r.Put(t.Context(), name, data); err != nil {
		t.Fatalf("Put(%s): %v", name, err)
	}
}

func anObjectIsNeverReplaced(t *testing.T, h Handles) {
	put(t, h.A, "format", []byte("1\n"))
	for _, r := range []remote.Remote{h.A, h.B} {
		if err := r.Put(t.Context(), "format", []byte("2\n")); !errors.Is(err, fs.ErrExist) {
			t.Errorf("a second put = %v, want an error matching fs.ErrExist", err)
		}
	}
	for _, r := range []remote.Remote{h.A, h.B} {
		if got, err := r.Get(t.Context(), "format", limit); err != nil || string(got) != "1\n" {
			t.Errorf("format = %q, %v after refused puts", got, err)
		}
	}
	if _, err := h.B.Get(t.Context(), "missing", limit); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a get of a missing object = %v, want an error matching fs.ErrNotExist", err)
	}
}

func emptyAndLargeObjects(t *testing.T, h Handles) {
	put(t, h.A, "empty", nil)
	if got, err := h.B.Get(t.Context(), "empty", limit); err != nil || len(got) != 0 {
		t.Errorf("the empty object = %d bytes, %v", len(got), err)
	}
	if err := h.B.Put(t.Context(), "empty", []byte("x")); !errors.Is(err, fs.ErrExist) {
		t.Errorf("a put over the empty object = %v, want an error matching fs.ErrExist", err)
	}
	large := bytes.Repeat([]byte("0123456789abcdef"), 6<<20/16+1) // over 6 MiB, not a power of two
	put(t, h.A, "blobs/m1/large", large)
	if got, err := h.B.Get(t.Context(), "blobs/m1/large", limit); err != nil || !bytes.Equal(got, large) {
		t.Errorf("the large object read back as %d bytes, %v; want %d", len(got), err, len(large))
	}
}

func theLimitIsKept(t *testing.T, h Handles) {
	data := bytes.Repeat([]byte("x"), 100)
	put(t, h.A, "logs/m1/1", data)
	if got, err := h.B.Get(t.Context(), "logs/m1/1", 100); err != nil || !bytes.Equal(got, data) {
		t.Errorf("a get with a limit of its size = %d bytes, %v", len(got), err)
	}
	for _, l := range []int64{99, 1, 0} {
		if _, err := h.B.Get(t.Context(), "logs/m1/1", l); !errors.Is(err, remote.ErrTooLarge) {
			t.Errorf("a get with a limit of %d = %v, want ErrTooLarge", l, err)
		}
	}
	put(t, h.A, "logs/m1/2", nil)
	if _, err := h.B.Get(t.Context(), "logs/m1/2", 0); err != nil {
		t.Errorf("a get of an empty object with a limit of 0 = %v", err)
	}
}

func storeCountsTheSameBytesAsStored(t *testing.T, h Handles) {
	name := "logs/m1/000001"
	if err := remote.Store(t.Context(), h.A, name, []byte("record")); err != nil {
		t.Fatal(err)
	}
	if err := remote.Store(t.Context(), h.B, name, []byte("record")); err != nil {
		t.Errorf("storing the same bytes again = %v, want nil", err)
	}
	for _, other := range []string{"other!", "recor", "record and more"} {
		if err := remote.Store(t.Context(), h.B, name, []byte(other)); !errors.Is(err, remote.ErrConflict) {
			t.Errorf("storing %q under a taken name = %v, want ErrConflict", other, err)
		}
	}
	if err := remote.Store(t.Context(), h.A, "Bad", []byte("x")); !errors.Is(err, remote.ErrName) {
		t.Errorf("storing under a bad name = %v, want ErrName", err)
	}
}

// Two machines race eight writers at a time for each name. Exactly one wins
// every name, the rest are told it is taken, and the object holds the
// winner's bytes.
func twoMachinesRacingForANameNeverBothWin(t *testing.T, h Handles) {
	const names, writers = 40, 8
	for i := range names {
		name := fmt.Sprintf("logs/race/%06d", i)
		start := make(chan struct{})
		results := make([]error, writers)
		var wg sync.WaitGroup
		for w := range writers {
			r := h.A
			if w%2 == 1 {
				r = h.B
			}
			wg.Go(func() {
				<-start
				results[w] = r.Put(t.Context(), name, fmt.Appendf(nil, "writer %d of name %d\n", w, i))
			})
		}
		close(start)
		wg.Wait()
		winner := -1
		for w, err := range results {
			switch {
			case err == nil && winner >= 0:
				t.Fatalf("%s: writers %d and %d both stored it", name, winner, w)
			case err == nil:
				winner = w
			case !errors.Is(err, fs.ErrExist):
				t.Fatalf("%s: writer %d: %v", name, w, err)
			}
		}
		if winner < 0 {
			t.Fatalf("%s: no writer stored it: %v", name, results)
		}
		got, err := h.B.Get(t.Context(), name, limit)
		if want := fmt.Sprintf("writer %d of name %d\n", winner, i); err != nil || string(got) != want {
			t.Fatalf("%s holds %q (%v), want the winner's %q", name, got, err, want)
		}
	}
}

// Readers on one machine list and read while the other machine writes.
// Every object carries the hash of its own bytes, so a reader that ever saw
// one half written would find the hash wrong.
func readersSeeAnObjectWholeOrNotAtAll(t *testing.T, h Handles) {
	const objects = 80
	body := bytes.Repeat([]byte("memory line\n"), 64<<10/12)
	var done atomic.Bool
	var seen atomic.Int64
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 3 {
		wg.Go(func() {
			for !done.Load() {
				names, err := h.B.List(t.Context(), "blobs")
				if err != nil {
					errs <- err
					return
				}
				for _, n := range names {
					data, err := h.B.Get(t.Context(), n, limit)
					if err != nil {
						errs <- fmt.Errorf("get %s: %w", n, err)
						return
					}
					sum := sha256.Sum256(data[min(len(data), sha256.Size):])
					if len(data) < sha256.Size || !bytes.Equal(data[:sha256.Size], sum[:]) {
						errs <- fmt.Errorf("%s was read with %d bytes that do not match their hash", n, len(data))
						return
					}
					seen.Add(1)
				}
			}
		})
	}
	for i := range objects {
		content := append(fmt.Appendf(nil, "object %d\n", i), body...)
		sum := sha256.Sum256(content)
		put(t, h.A, fmt.Sprintf("blobs/%04d", i), append(sum[:], content...))
	}
	done.Store(true)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if seen.Load() == 0 {
		t.Error("the readers read nothing while the writer wrote")
	}
}

// A dir lists, sorted, every object below it at any depth: not what merely
// starts like it, nothing for an object or a folder not there.
func listShowsWhatIsBelow(t *testing.T, h Handles) {
	objects := []string{"format", "logs/b/000001", "logs/a/000002", "logs/a/000001", "logsx/c", "logs-y"}
	for _, n := range objects {
		put(t, h.A, n, []byte(n))
	}
	for dir, want := range map[string][]string{
		"":        {"format", "logs-y", "logs/a/000001", "logs/a/000002", "logs/b/000001", "logsx/c"},
		"logs":    {"logs/a/000001", "logs/a/000002", "logs/b/000001"},
		"logs/a":  {"logs/a/000001", "logs/a/000002"},
		"logs/b":  {"logs/b/000001"},
		"missing": nil,
		"format":  nil,
	} {
		got, err := h.B.List(t.Context(), dir)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("List(%q) = %v, %v; want %v", dir, got, err, want)
		}
	}
	if _, err := h.B.List(t.Context(), "Logs"); !errors.Is(err, remote.ErrName) {
		t.Errorf("List of a bad name = %v, want ErrName", err)
	}
	// More objects than one page of a listing holds, for remotes that page.
	for i := range pageAndOne {
		put(t, h.A, fmt.Sprintf("many/%05d", i), []byte("x"))
	}
	got, err := h.B.List(t.Context(), "many")
	if err != nil || len(got) != pageAndOne || !slices.IsSorted(got) || got[0] != "many/00000" || got[pageAndOne-1] != fmt.Sprintf("many/%05d", pageAndOne-1) {
		t.Errorf("List(many) = %d names, sorted %v, %v; want %d", len(got), slices.IsSorted(got), err, pageAndOne)
	}
}

// Dirs reads one level: the folders directly below, sorted, never what is
// below them or the objects beside them, none when the folder is not there,
// and no more than allowed.
func dirsReadsOneLevel(t *testing.T, h Handles) {
	for _, name := range []string{"logs/aa/000000000001", "logs/bb/000000000001", "logs/bb/000000000002", "logs/bb/cc/1", "logs/file", "logsx/dd/1"} {
		put(t, h.A, name, []byte("x"))
	}
	if got, err := h.B.Dirs(t.Context(), "logs", 10); err != nil || !slices.Equal(got, []string{"aa", "bb"}) {
		t.Errorf("Dirs(logs) = %v, %v; want [aa bb]", got, err)
	}
	if got, err := h.B.Dirs(t.Context(), "logs", 2); err != nil || len(got) != 2 {
		t.Errorf("Dirs(logs) with a limit of exactly them = %v, %v", got, err)
	}
	if _, err := h.B.Dirs(t.Context(), "logs", 1); !errors.Is(err, remote.ErrTooLarge) {
		t.Errorf("Dirs(logs) past its limit = %v, want ErrTooLarge", err)
	}
	if got, err := h.B.Dirs(t.Context(), "requests", 10); err != nil || got != nil {
		t.Errorf("Dirs of a folder not there = %v, %v", got, err)
	}
	if got, err := h.B.Dirs(t.Context(), "logs/aa", 10); err != nil || got != nil {
		t.Errorf("Dirs of a folder holding only objects = %v, %v", got, err)
	}
	if _, err := h.B.Dirs(t.Context(), "Logs", 10); !errors.Is(err, remote.ErrName) {
		t.Errorf("Dirs of a bad name = %v, want ErrName", err)
	}
	for i := range pageAndOne {
		put(t, h.A, fmt.Sprintf("wide/%05d/1", i), []byte("x"))
	}
	got, err := h.B.Dirs(t.Context(), "wide", 2*pageAndOne)
	if err != nil || len(got) != pageAndOne || !slices.IsSorted(got) {
		t.Errorf("Dirs(wide) = %d names, sorted %v, %v; want %d", len(got), slices.IsSorted(got), err, pageAndOne)
	}
	if _, err := h.B.Dirs(t.Context(), "wide", pageAndOne-1); !errors.Is(err, remote.ErrTooLarge) {
		t.Errorf("Dirs(wide) one past its limit = %v, want ErrTooLarge", err)
	}
}

// A refused name stores nothing, on any method.
func badNamesTouchNothing(t *testing.T, h Handles) {
	for _, name := range []string{"../escape", "Upper/x", "a/./b", "con/x", "", "a//b", "x (1)"} {
		if err := h.A.Put(t.Context(), name, []byte("x")); !errors.Is(err, remote.ErrName) {
			t.Errorf("Put(%q) = %v, want ErrName", name, err)
		}
		if _, err := h.A.Get(t.Context(), name, limit); !errors.Is(err, remote.ErrName) {
			t.Errorf("Get(%q) = %v, want ErrName", name, err)
		}
	}
	if got, err := h.B.List(t.Context(), ""); err != nil || got != nil {
		t.Errorf("refused names left %v (%v)", got, err)
	}
}

// A call made with a cancelled context does nothing and says so: a cycle
// that is stopped, or out of time, stops talking to the remote.
func aCancelledCallDoesNothing(t *testing.T, h Handles) {
	put(t, h.A, "logs/m1/1", []byte("x"))
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := h.A.Put(cancelled, "late", []byte("x")); !errors.Is(err, context.Canceled) {
		t.Errorf("a put with a cancelled context = %v, want context.Canceled", err)
	}
	if _, err := h.B.Get(t.Context(), "late", limit); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a put with a cancelled context stored its object: %v", err)
	}
	if _, err := h.B.Get(cancelled, "logs/m1/1", limit); !errors.Is(err, context.Canceled) {
		t.Errorf("a get with a cancelled context = %v, want context.Canceled", err)
	}
	for _, dir := range []string{"logs", "missing"} {
		if _, err := h.B.List(cancelled, dir); !errors.Is(err, context.Canceled) {
			t.Errorf("a list of %s with a cancelled context = %v, want context.Canceled", dir, err)
		}
	}
	if _, err := h.B.Dirs(cancelled, "logs", 10); !errors.Is(err, context.Canceled) {
		t.Errorf("a dirs with a cancelled context = %v, want context.Canceled", err)
	}
}

// What someone else writes to the storage under a key outside the grammar,
// such as the copy a file-sync tool makes on a conflict, is never listed,
// never counted as a folder, and never takes a name. Only keys every storage
// keeps apart from the names beside them: a folder that ignores case would
// take "Logs" for "logs", and Windows drops a final dot.
func whatIsNotAnObjectIsNeverSeen(t *testing.T, h Handles) {
	if h.Plant == nil {
		t.Skip("this storage cannot be written behind the remote's back")
	}
	put(t, h.A, "logs/a/000001", []byte("record"))
	for _, key := range []string{
		"logs/a/000001 (1)",
		"logs/a/000002.sync-conflict-20261129-101010-ABCDEFG",
		"logs (1)/a/000001",
		"LOGS2/a/000001",
		"logs/B/000001",
		"logs/.tmp-1",
	} {
		h.Plant(key, []byte("planted"))
	}
	if got, err := h.B.List(t.Context(), ""); err != nil || !slices.Equal(got, []string{"logs/a/000001"}) {
		t.Errorf("List = %v, %v; want only the object", got, err)
	}
	if got, err := h.B.Dirs(t.Context(), "logs", 10); err != nil || !slices.Equal(got, []string{"a"}) {
		t.Errorf("Dirs(logs) = %v, %v; want [a]", got, err)
	}
	if err := h.B.Put(t.Context(), "logs/a/000002", []byte("next")); err != nil {
		t.Errorf("a put beside planted keys = %v", err)
	}
}
