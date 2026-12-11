package reconcile

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Tests of the independent review of step 11b (the wait for files rewritten
// often), taken in: each showed a defect, fixed since, and its comment says
// it as it was.

// rewritePolicy is w's policy with the wait on, at most wait.
func rewritePolicy(w wstation, wait time.Duration) WorkspacePolicy {
	p := w.policy()
	p.NoWait, p.RewriteWait = false, wait
	return p
}

// stoppedRewriteCycle runs a cycle on w with the wait on, stopped at step at.
func stoppedRewriteCycle(t *testing.T, w wstation, wait time.Duration, at string) {
	t.Helper()
	_, err := workspaceCycle(ctx, w.Machine, rewritePolicy(w, wait), func(step string) error {
		if step == at {
			return errCrash
		}
		return nil
	})
	if !errors.Is(err, errCrash) {
		t.Fatalf("a cycle to stop at %s: %v", at, err)
	}
}

// Defect: a clock set back holds a file rewritten often for as long as the
// clock was ahead, and keeps its entry as long. waitRewrites (wrewrite.go,
// the forget loop and the test of the wait) counts the wait as now-e.At,
// e.At being this machine's time of the file's last version here: kept while
// the clock was ahead and set back since, it is ahead of now, now-e.At is
// below zero, below any wait, and the file waits until a cycle finds it
// unchanged, or until the clock passes e.At+W. A program's file never
// settles: it goes nowhere for as long as the clock was ahead (a year here),
// though the wait passes again and again by this clock; the entry is never
// forgotten meanwhile. The sender's day budget drops a time ahead of the
// clock (wsend.go, sendCaps). What should happen: a time far ahead of this
// clock (the wait or more) is no time to count from; the file goes once the
// wait has passed by it.
func TestAClockSetBackDoesNotHoldARewrittenFile(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	const wait = 300 * time.Millisecond
	for i := range 2 {
		laptop.put(t, "state.json", strings.Repeat("s", i+1))
		if r := rewriteCycle(t, laptop, wait); r.Published != 1 {
			t.Fatalf("change %d: %+v", i+1, r)
		}
	}
	// The clock was a year ahead when the last version went: set back since.
	s, err := open(laptop.Machine)
	if err != nil {
		t.Fatal(err)
	}
	m := maps.Clone(s.store.rewrites)
	e := m["state.json"]
	e.At = time.Now().Add(365 * 24 * time.Hour).UnixNano()
	m["state.json"] = e
	if err := s.store.keepRewrites(m); err != nil {
		t.Fatal(err)
	}
	if err := s.store.commit(); err != nil {
		t.Fatal(err)
	}
	s.close()
	for i := range 4 {
		time.Sleep(wait + 50*time.Millisecond)
		laptop.put(t, "state.json", strings.Repeat("s", i+3))
		r := rewriteCycle(t, laptop, wait)
		if r.Published == 1 {
			return
		}
		if !slices.Equal(r.Rewriting, []string{"state.json"}) {
			t.Fatalf("change %d neither went nor waited to settle: %+v", i+3, r)
		}
	}
	t.Errorf("a program's file rewritten every cycle has waited 4 cycles, each past the wait of %v by this clock, for a last version a year ahead of it", wait)
}

// Defect (found as a test that failed now and then under load in WSL, whose
// clock is set to the host's from time to time): any time ahead of the clock
// was none, so a clock stepped back a moment between two cycles let go a file
// that should have waited (waitRewrites, gone). What should happen: a time
// less than the wait ahead of the clock is waited out.
func TestAClockSteppedBackAMomentStillHoldsARewrittenFile(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	const wait = time.Hour
	for i := range 2 {
		laptop.put(t, "state.json", strings.Repeat("m", i+1))
		if r := rewriteCycle(t, laptop, wait); r.Published != 1 {
			t.Fatalf("change %d: %+v", i+1, r)
		}
	}
	// The clock stepped back two seconds since the last version went.
	s, err := open(laptop.Machine)
	if err != nil {
		t.Fatal(err)
	}
	m := maps.Clone(s.store.rewrites)
	e := m["state.json"]
	e.At = time.Now().Add(2 * time.Second).UnixNano()
	m["state.json"] = e
	if err := s.store.keepRewrites(m); err != nil {
		t.Fatal(err)
	}
	if err := s.store.commit(); err != nil {
		t.Fatal(err)
	}
	s.close()
	laptop.put(t, "state.json", "mmm")
	if r := rewriteCycle(t, laptop, wait); r.Published != 0 || !slices.Equal(r.Rewriting, []string{"state.json"}) {
		t.Errorf("rewritten in a third cycle in a row, its last version two seconds ahead of the clock: published %d, waiting %v", r.Published, r.Rewriting)
	}
}

// Defect: a deletion published here, or a removal written here, is not the
// path's change of its cycle. rewritten is called only for versions with a
// content (wcycle.go, publish and finish), and waitRewrites skips the others
// (wrewrite.go). "11b in detail", item 3: a change published from this
// disk, or a version written here from another machine, is the path's
// change of this cycle (one a cycle); item 2: a deletion never waits. So a
// program that deletes its file and makes it again (a lock or pid file, a
// save that deletes then writes, caught between the two) makes a version in
// every cycle for good, never waiting: each made-again file begins a streak
// of one. What should happen: a file made, deleted, and made again in three
// cycles in a row waits the third time, as one changed in each of them.
func TestADeletionIsThePathsChangeOfItsCycle(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	laptop.put(t, "keep.md", "stays\n")
	laptop.put(t, "app.lock", "1")
	rewriteCycle(t, laptop, time.Hour)
	laptop.remove(t, "app.lock")
	if r := rewriteCycle(t, laptop, time.Hour); r.Published != 1 {
		t.Fatalf("the deletion: %+v", r)
	}
	laptop.put(t, "app.lock", "2")
	if r := rewriteCycle(t, laptop, time.Hour); r.Published != 0 || !slices.Equal(r.Rewriting, []string{"app.lock"}) {
		t.Errorf("made, deleted and made again in three cycles in a row, it went at once: published %d, waiting %v", r.Published, r.Rewriting)
	}
}

// Defect: a cut cycle breaks the streak, and the file that waits goes at
// once. A cycle cut before local() (its scan past the deadline), or whose
// scan could not read the file, never sees it; its number goes up all the
// same (wcycle.go, run: Cycle++ before the scan), and the next cycle's change
// finds the entry two cycles behind (changedHere, wrewrite.go): a streak of
// one, Waited cleared. The file goes though no cycle found it unchanged and
// the wait has not passed. R7: it waits until a cycle sees it unchanged, or
// until W has passed; the program kept rewriting it through the cut cycle.
// What should happen: a cycle that did not see the file is no quiet cycle;
// the file goes on waiting.
func TestACutCycleDoesNotLetAWaitingFileGo(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 3 {
		laptop.put(t, "state.json", strings.Repeat("x", i+1))
		rewriteCycle(t, laptop, time.Hour)
	}
	if st, err := Inspect(laptop.Identity, laptop.State); err != nil || len(st.Rewriting) != 1 {
		t.Fatalf("the third change in a row does not wait: %v, %v", st.Rewriting, err)
	}
	laptop.put(t, "state.json", "xxxx")
	p := rewritePolicy(laptop, time.Hour)
	p.Deadline = time.Nanosecond
	r, err := WorkspaceCycle(ctx, laptop.Machine, p)
	if err != nil || !r.Cut {
		t.Fatalf("a cut cycle: %v, %+v", err, r)
	}
	laptop.put(t, "state.json", "xxxxx")
	if r := rewriteCycle(t, laptop, time.Hour); r.Published != 0 || len(r.Rewriting) != 1 {
		t.Errorf("rewritten in every cycle, one of them cut, it went at once: published %d, waiting %v", r.Published, r.Rewriting)
	}
}

// Defect: the streak counts the cycles a change waits unpublished, not the
// cycles the file changes. waitRewrites takes every content version local()
// made this cycle for the path's change (wrewrite.go, changedHere for each
// in c.groups), and local() makes the same version again in every cycle
// until it is published: held past the sender's caps, its upload failed,
// its change cut at the deadline. A file a person edited once, held two
// cycles by the caps, is taken for one rewritten in each of the last three
// cycles: it waits to settle and is said so ("rewritten here in each of the
// last cycles"), then alternates between the caps' hold and this one, and
// once let through may wait a cycle more. What should happen: a file edited
// once is never said rewritten, nor held to settle.
func TestAFileEditedOnceAndHeldByTheCapsIsNotRewritten(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	caps := func(p *WorkspacePolicy) { p.MaxEdits, p.NoWait, p.RewriteWait = 1, false, time.Hour }
	laptop.put(t, "a.md", "a\n")
	laptop.put(t, "b.md", "b\n")
	if r := sendCycle(t, laptop, caps, false); r.Published != 2 {
		t.Fatalf("two new files: %+v", r)
	}
	laptop.put(t, "a.md", "a, edited once\n")
	laptop.put(t, "b.md", "b, edited once\n")
	for i := range 3 {
		r := sendCycle(t, laptop, caps, false)
		if len(r.Rewriting) != 0 || settleSaid(r) != "" {
			t.Fatalf("cycle %d after one edit each, held by the caps: %v said rewritten in each of the last cycles: %q", i+1, r.Rewriting, settleSaid(r))
		}
	}
	if r := sendCycle(t, laptop, caps, true); r.Published != 2 {
		t.Errorf("let through: published %d, waiting to settle %v", r.Published, r.Rewriting)
	}
}

// Defect: status lists as waiting to settle a file that waits no more.
// Status.Rewriting is every entry of the store whose Waited is set
// (inspect.go), and Waited is cleared only when a cycle makes a version of
// the path from this disk (wrewrite.go): a file that waited and was then
// put back as this machine's version, deleted, or held by a rule, stays
// listed until its entry is forgotten (the wait at least, 30 minutes by
// default; for good with the clock set back), while every cycle's report
// says nothing waits. What should happen: status lists what the last cycle
// held to settle, as NotSent is what the last cycle held past the caps.
func TestStatusListsOnlyWhatWaitsToSettle(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 3 {
		laptop.put(t, "state.json", strings.Repeat("x", i+1))
		rewriteCycle(t, laptop, time.Hour)
	}
	laptop.put(t, "state.json", "xx") // this machine's version, put back
	if r := rewriteCycle(t, laptop, time.Hour); len(r.Rewriting) != 0 || r.Published != 0 {
		t.Fatalf("put back: %+v", r)
	}
	st, err := Inspect(laptop.Identity, laptop.State)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Rewriting) != 0 {
		t.Errorf("status lists %v waiting to settle, the last cycle none", st.Rewriting)
	}
}

// Defect: what a cycle learns of the paths changed lately is kept only at
// its end (keepRewritten, wcycle.go, run and the cut path), apart from the
// records it publishes. A cycle stopped after publishing (a crash, a write
// that fails) loses the time of its versions and their streaks: a program's
// file that has just gone, its wait passed, goes again at once in each of
// the next two cycles. The review of 11a moved SendUsed into the state
// written with each batch's records for the same reason. What should
// happen: the file just published waits again, its last version here
// fresh, its streak unbroken.
func TestAStopAfterPublishingKeepsTheVersionsTime(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	const wait = time.Hour
	for i := range 3 {
		laptop.put(t, "state.json", strings.Repeat("x", i+1))
		rewriteCycle(t, laptop, wait)
	}
	// Its last version two hours old, past the wait: aged in the store rather
	// than slept through, so a loaded machine's slow cycles do not pass the
	// wait meanwhile (taken in so: a wait of two seconds passed under the
	// whole package's load), and by twice the wait, so a clock stepped back
	// a moment since still finds it past.
	s, err := open(laptop.Machine)
	if err != nil {
		t.Fatal(err)
	}
	aged := maps.Clone(s.store.rewrites)
	e := aged["state.json"]
	e.At -= 2 * int64(wait)
	aged["state.json"] = e
	err = s.store.keepRewrites(aged)
	s.close()
	if err != nil {
		t.Fatal(err)
	}
	laptop.put(t, "state.json", "xxxx")
	stoppedRewriteCycle(t, laptop, wait, "record")
	pc.cycle(t)
	if got := pc.files(t)["state.json"]; got != "xxxx" {
		t.Fatalf("the stopped cycle did not publish: the PC holds %q", got)
	}
	// What the store kept, and the clock, to tell a lost entry from a clock
	// set back should it fail again.
	s, err = open(laptop.Machine)
	if err != nil {
		t.Fatal(err)
	}
	kept := s.store.rewrites["state.json"]
	s.close()
	laptop.put(t, "state.json", "xxxxx")
	now := time.Now().UnixNano()
	if r := rewriteCycle(t, laptop, wait); r.Published != 0 {
		t.Errorf("rewritten in the cycle after one that published it and stopped: published %d, waiting %v; kept %+v, now %d",
			r.Published, r.Rewriting, kept, now)
	}
}

// Defect (cost): a change held for cycles appends an entry for every path
// it holds, every cycle, for good. waitRewrites gives every content version
// local() makes an entry and grows its streak each cycle (changedHere), and
// keepRewrites appends each entry that changed: a held change changes them
// all, every cycle. Paths never published here (At 0) can never wait
// (now-At is past any wait) yet are kept and written all the same. A first
// synchronization of about 70,000 files held past MaxNewFiles until the
// preview is approved (step 12) appends some 4 to 6 MB to the store every
// cycle (about 26 bytes a path here, with paths of 12 bytes; 15 plus the
// path's length), and makes it be written anew every few cycles. What
// should happen: a cycle that holds the same change as the last appends
// nothing per path it holds.
func TestAHeldChangeAppendsNoEntryPerPathEachCycle(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	const n = 1000
	putMany(t, laptop, "docs", n)
	// Past the scan's racy window, so the scan cache keeps the files as
	// they are and adds nothing of its own each cycle.
	time.Sleep(workspace.Racy + 500*time.Millisecond)
	held := func(p *WorkspacePolicy) { p.MaxNewFiles = 1 }
	size := func() int64 {
		info, err := os.Stat(filepath.Join(laptop.State, storeFile))
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	sendCycle(t, laptop, held, false)
	sendCycle(t, laptop, held, false)
	before := size()
	if r := sendCycle(t, laptop, held, false); len(r.NotSent) != n || r.Published != 0 {
		t.Fatalf("the held first synchronization: published %d, not sent %d", r.Published, len(r.NotSent))
	}
	// A cycle writes the state's head (its numbers) twice, whatever it
	// holds: what grows past that is per path.
	s, err := open(laptop.Machine)
	if err != nil {
		t.Fatal(err)
	}
	head := int64(len(s.store.head))
	s.close()
	if grown := size() - before; grown > 3*head+n/10 {
		t.Errorf("a cycle holding the same %d files as the last grew the store by %d bytes (its head is %d)", n, grown, head)
	}
}

// Defect: a rename whose arrival waits to settle keeps its deletion waiting
// with it, said nowhere. waitRewrites freezes every path of the group and
// marks each rewriting (wrewrite.go), so the deletion's path is left out of
// Frozen and its note (wcycle.go, workspaceCycle), but only paths with a
// content go into Rewriting and the note's count: the old path stays on
// every other machine, and nothing here says its deletion waits. The
// sender's caps list a held rename's deletion in NotSent. What should
// happen: the deletion that waits with its arrival is said, in Rewriting or
// as a frozen path with its reason.
func TestARenamesDeletionThatWaitsIsSaid(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "keep.md", "stays\n")
	laptop.put(t, "state.json", "1")
	rewriteCycle(t, laptop, time.Hour)
	laptop.put(t, "state.json", "2")
	laptop.put(t, "state.json.new", "3")
	rewriteCycle(t, laptop, time.Hour)
	pc.cycle(t)
	// The program moves its new state over the old: a rename, one group.
	laptop.remove(t, "state.json.new")
	laptop.put(t, "state.json", "3")
	r := rewriteCycle(t, laptop, time.Hour)
	if r.Published != 0 || !slices.Contains(r.Rewriting, "state.json") {
		t.Fatalf("the rename's arrival does not wait: %+v", r)
	}
	pc.cycle(t)
	if _, ok := pc.files(t)["state.json.new"]; !ok {
		t.Fatal("the rename's deletion went")
	}
	said := slices.Contains(r.Rewriting, "state.json.new") || slices.Contains(r.Frozen, "state.json.new")
	for _, n := range r.Notes {
		said = said || strings.Contains(n, "state.json.new")
	}
	if !said {
		t.Errorf("the deletion of state.json.new waits, said nowhere: %+v", r)
	}
}
