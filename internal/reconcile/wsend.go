package reconcile

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// The sender's caps (design, step 11, sub-step 11a, after its review): one
// change of this machine sends at most so many edits, files restored as
// they were, new files, deletions and bytes of new contents, and a day at
// most so many; past them, what passes waits, said, until a person lets it
// through. A tool that rewrites every file, a backup restored over the root
// or a dataset dropped in it would otherwise go, for good, to a bucket that
// never deletes, before any receiver's caps stop it (design, step 9, review
// findings 7 and 13).

// The sender's caps when a policy sets none: from the measured month
// (09: 1,500 edits in place and 21,742 new files, 4.1 GB of them, in 30
// days).
const (
	DefaultMaxEdits    = 500
	DefaultMaxRestored = 50
	DefaultMaxNewFiles = 2000
	DefaultMaxDeleted  = 500
	DefaultMaxNewBytes = int64(2 << 30)
	DefaultDayNewBytes = int64(4 << 30)
	DefaultDayVersions = 10000
)

// restoredWithin is how close a file's time is to an older version's of
// its path for the file to be that version restored.
const restoredWithin = int64(2 * time.Second)

// day is how far back the budget of a day counts.
const day = 24 * time.Hour

// sendUsed is what the change under way admitted so far, by kind (design,
// step 11, revision R2): a later cycle of the same change is judged against
// each cap less it.
type sendUsed struct {
	Change   uint64 `json:"change"`
	Edits    int    `json:"edits,omitempty"`
	Restored int    `json:"restored,omitempty"`
	NewFiles int    `json:"newFiles,omitempty"`
	Deleted  int    `json:"deleted,omitempty"`
	NewBytes int64  `json:"newBytes,omitempty"`
}

// sendDay is what one cycle admitted, and when (this machine's clock):
// the budget of a day (R3).
type sendDay struct {
	At       int64 `json:"at"`
	NewBytes int64 `json:"newBytes,omitempty"`
	Versions int   `json:"versions,omitempty"`
}

// sendLimits are a policy's caps, defaults filled in.
type sendLimits struct {
	edits, restored, newFiles, deleted, dayVersions int
	newBytes, dayBytes                              int64
}

func (p WorkspacePolicy) sendLimits() sendLimits {
	or := func(n, d int) int {
		if n <= 0 {
			return d
		}
		return n
	}
	or64 := func(n, d int64) int64 {
		if n <= 0 {
			return d
		}
		return n
	}
	return sendLimits{
		edits: or(p.MaxEdits, DefaultMaxEdits), restored: or(p.MaxRestored, DefaultMaxRestored),
		newFiles: or(p.MaxNewFiles, DefaultMaxNewFiles), deleted: or(p.MaxDeleted, DefaultMaxDeleted),
		dayVersions: or(p.DayVersions, DefaultDayVersions),
		newBytes:    or64(p.MaxNewBytes, DefaultMaxNewBytes), dayBytes: or64(p.DayNewBytes, DefaultDayNewBytes),
	}
}

// sendCount is what some versions would send, by kind.
type sendCount struct {
	edits, restored, newFiles, deleted, versions int
	newBytes                                     int64
	// fresh is set when a version holds a content the group holds nowhere.
	fresh bool
}

func (a *sendCount) add(b sendCount) {
	a.edits += b.edits
	a.restored += b.restored
	a.newFiles += b.newFiles
	a.deleted += b.deleted
	a.versions += b.versions
	a.newBytes += b.newBytes
}

// sendCaps holds back, of the groups local made, what passes the sender's
// caps, and keeps what goes as admitted to the change under way (Going)
// and what waits as said (Said), by identity (design, step 11, R1 to R6).
//
// A change is judged as a whole: what it published so far (SendUsed, kept
// with each batch's records, countSent), what it admitted that waits to be
// published (Going: counted, never held), and what is new. Found by the
// independent review of step 11a: counted when admitted, apart from the
// records, a failed upload kept the admitted versions and lost what they
// used, a change carrying them into a new number counted them nowhere, and
// a content's bytes were charged to a version that waited while another
// sent it.
func (c *wrun) sendCaps() error {
	s := c.s
	limits := c.p.sendLimits()
	next := s.state.Change + 1
	if s.state.Publishing {
		next = s.state.Change
	}
	if s.state.SendUsed.Change != next {
		s.state.SendUsed = sendUsed{Change: next}
	}
	// The day's budget counts what was published in the last day; a time
	// ahead of this clock (the clock set back) is no time to count from.
	now := time.Now()
	s.state.SendDay = slices.DeleteFunc(s.state.SendDay, func(d sendDay) bool {
		return d.At < now.Add(-day).UnixNano() || d.At > now.Add(time.Hour).UnixNano()
	})
	known := map[string]bool{} // the contents the group holds already
	for _, m := range []map[string]Version{s.graph.versions, s.graph.waiting} {
		for _, v := range m {
			if v.Content != "" {
				known[v.Content] = true
			}
		}
	}
	// What was admitted goes on while this cycle would send it still; what
	// was published, or whose file holds another content now, is let go. A
	// path frozen this cycle (its scan cut, say) keeps what it was admitted,
	// and what was said of it stays said (found by the independent review
	// of step 11a: a cut scan emptied what was said, and the let let
	// nothing).
	pending := map[string]string{}
	for _, g := range c.groups {
		for _, v := range g {
			pending[v.Path] = v.Content
		}
	}
	going := maps.Clone(s.store.going)
	for path, e := range going {
		if _, frozen := c.frozen[path]; frozen {
			continue
		}
		if content, ok := pending[path]; !ok || content != e.Content {
			delete(going, path)
		}
	}
	said := map[string]sendEntry{}
	for path, e := range s.store.said {
		if _, frozen := c.frozen[path]; frozen {
			said[path] = e
		}
	}
	counts := make([]sendCount, len(c.groups))
	admittedBefore := make([]bool, len(c.groups))
	// What a person approved in a preview goes as it is, out of the caps
	// altogether: neither judged, nor counted against the other groups, the
	// change or the day (design, step 12, R3). Found by the independent
	// review of step 12's design: counted, a first synchronization approved
	// whole held every other change made while it went.
	approved := make([]bool, len(c.groups))
	var total sendCount // what the change would hold: going and new
	counted := map[string]bool{}
	for i, g := range c.groups {
		admittedBefore[i] = true
		for _, v := range g {
			if e, ok := going[v.Path]; !ok || e.Content != v.Content {
				admittedBefore[i] = false
			}
		}
		counts[i] = s.countGroup(g, known, counted)
		if approved[i] = s.approvedGroup(g); !approved[i] {
			total.add(counts[i])
		}
	}
	used := s.state.SendUsed
	var dayBytes int64
	var dayVersions int
	for _, d := range s.state.SendDay {
		dayBytes, dayVersions = dayBytes+d.NewBytes, dayVersions+d.Versions
	}
	var past []string
	pastIf := func(over bool, what string) bool {
		if over {
			past = append(past, what)
		}
		return over
	}
	edits := pastIf(used.Edits+total.edits > limits.edits, fmt.Sprintf("%d edits (%d one change may)", used.Edits+total.edits, limits.edits))
	restored := pastIf(used.Restored+total.restored > limits.restored, fmt.Sprintf("%d files put back as an older version was, time and all (%d)", used.Restored+total.restored, limits.restored))
	newFiles := pastIf(used.NewFiles+total.newFiles > limits.newFiles, fmt.Sprintf("%d new files (%d)", used.NewFiles+total.newFiles, limits.newFiles))
	deleted := pastIf(used.Deleted+total.deleted > limits.deleted, fmt.Sprintf("%d deletions (%d)", used.Deleted+total.deleted, limits.deleted))
	newBytes := pastIf(used.NewBytes+total.newBytes > limits.newBytes, fmt.Sprintf("%s of new contents (%s)", sizeSaid(used.NewBytes+total.newBytes), sizeSaid(limits.newBytes)))
	dayNew := pastIf(dayBytes+total.newBytes > limits.dayBytes, fmt.Sprintf("%s of new contents in a day (%s)", sizeSaid(dayBytes+total.newBytes), sizeSaid(limits.dayBytes)))
	dayAll := pastIf(dayVersions+total.versions > limits.dayVersions, fmt.Sprintf("%d versions in a day (%d)", dayVersions+total.versions, limits.dayVersions))
	waits := func(i int) bool {
		n := counts[i]
		return !admittedBefore[i] && (edits && n.edits > 0 || restored && n.restored > 0 || newFiles && n.newFiles > 0 ||
			deleted && n.deleted > 0 || (newBytes || dayNew) && n.fresh || dayAll && n.versions > 0)
	}
	// While anything waits, the change's deletions not yet admitted wait
	// with it: a refactor's edits and the files they replace go together
	// (R6).
	anyWaits := false
	for i := range c.groups {
		anyWaits = anyWaits || waits(i)
	}
	var keep [][]Version
	var folders []string
	for i, g := range c.groups {
		if approved[i] {
			keep = append(keep, g)
			c.approvedSend[g[0].Path] = true
			continue
		}
		if goes := !waits(i) && (admittedBefore[i] || !anyWaits || counts[i].deleted == 0); goes {
			keep = append(keep, g)
			c.sendCounts[g[0].Path] = counts[i]
			for _, v := range g {
				going[v.Path] = sendEntry{Content: v.Content, Size: v.Size}
			}
			continue
		}
		for _, v := range g {
			said[v.Path] = sendEntry{Content: v.Content, Size: v.Size}
			c.freeze(v.Path, "held back past this machine's caps")
			c.sendHeld[v.Path] = true
			f := "the root"
			if dir := parentOf(v.Path); dir != "" {
				f = dir + "/"
			}
			if !slices.Contains(folders, f) {
				folders = append(folders, f)
			}
		}
	}
	c.groups = keep
	if len(said) > 0 {
		c.r.NotSent = slices.Sorted(maps.Keys(said))
	}
	if len(folders) > 0 {
		slices.Sort(folders)
		away := ""
		if newBytes || dayNew {
			away = "; a machine back after about two weeks away sends as much: let it through"
		}
		c.r.CycleNotes = append(c.r.CycleNotes, fmt.Sprintf("this machine's change would send %s: %d files wait, unsent, until let through (%s...), or a .rukiignore rule keeps them out; every other machine holds such a change too past its own caps, until let through there%s",
			strings.Join(past, ", "), len(said), strings.Join(folders[:min(3, len(folders))], ", "), away))
	}
	return s.store.keepSend(going, said)
}

// countGroup counts what group g of a cycle would send, by kind: new
// contents (fresh) each counted in counted once.
func (s *session) countGroup(g []Version, known, counted map[string]bool) sendCount {
	var n sendCount
	renamed := len(g) == 2 && g[0].Content == "" && g[1].Content != ""
	for _, v := range g {
		n.versions++
		if v.Content == "" {
			// A rename's deletion goes with its arrival; deleting a
			// conflict copy is how a person resolves it (step 10).
			if prev, _ := s.graph.Version(v.Parents[0]); !renamed && !s.isCopy(v.Path, prev.Content) {
				n.deleted++
			}
			continue
		}
		// An edit where the file is written over: a file the group keeps
		// there, moved over or not, or one made again where it held one (a
		// backup's files, deleted since). A move to a path that holds no
		// file brings nothing new (a folder renamed, or moved back: found
		// by the independent review of step 11a, the files moved back with
		// their times were taken for restored ones).
		switch {
		case renamed && s.liveContent(v.Path):
			n.edits++
		case renamed:
		case s.heldAContent(v.Path):
			n.edits++
			if s.restoredVersion(v) {
				n.restored++
			}
		default:
			n.newFiles++
		}
		if !known[v.Content] {
			n.fresh = true
			if !counted[v.Content] {
				counted[v.Content] = true
				n.newBytes += v.Size
			}
		}
	}
	return n
}

// countSent counts, in the change under way and the day's budget, what the
// groups about to be published send, each new content charged to the
// version that sends it first (known, kept across the batches), before
// their records are appended: the state's head is written with them.
func (c *wrun) countSent(groups [][]Version, known map[string]bool) {
	s := c.s
	var n sendCount
	for _, g := range groups {
		if c.approvedSend[g[0].Path] {
			// Sent as approved: not counted, its contents known for the rest.
			for _, v := range g {
				known[v.Content] = true
			}
			c.r.Approved += len(g)
			continue
		}
		cnt := c.sendCounts[g[0].Path]
		cnt.newBytes = 0
		for _, v := range g {
			if v.Content != "" && !known[v.Content] {
				known[v.Content] = true
				cnt.newBytes += v.Size
			}
		}
		n.add(cnt)
	}
	if n.versions == 0 {
		return
	}
	u := &s.state.SendUsed
	if u.Change != s.state.Change {
		*u = sendUsed{Change: s.state.Change}
	}
	u.Edits += n.edits
	u.Restored += n.restored
	u.NewFiles += n.newFiles
	u.Deleted += n.deleted
	u.NewBytes += n.newBytes
	s.state.SendDay = append(s.state.SendDay, sendDay{At: time.Now().UnixNano(), NewBytes: n.newBytes, Versions: n.versions})
}

// letSend makes what the last cycle held back past the sender's caps go:
// admitted, by identity, until published (R1).
func (s *session) letSend() error {
	going := maps.Clone(s.store.going)
	maps.Copy(going, s.store.said)
	return s.store.keepSend(going, nil)
}

// liveContent tells whether the group keeps a file at path now: this
// machine's version of it, or a head, holds a content.
func (s *session) liveContent(path string) bool {
	if v, ok := s.graph.Version(s.state.Local[path]); ok && v.Content != "" {
		return true
	}
	for _, h := range s.graph.Heads(path) {
		if v, _ := s.graph.Version(h); v.Content != "" {
			return true
		}
	}
	return false
}

// heldAContent tells whether path held a content before: this machine's
// version of it, or any version of it, holds one (R4).
func (s *session) heldAContent(path string) bool {
	if v, ok := s.graph.Version(s.state.Local[path]); ok && v.Content != "" {
		return true
	}
	for _, id := range s.graph.byPath[path] {
		if s.graph.versions[id].Content != "" {
			return true
		}
	}
	return false
}

// restoredVersion tells whether v's content and time are both an older
// version's of its path: a file brought back as it was, by a backup, a copy
// that keeps dates or another machine's root, not made again by a person or
// a tool, which write the time they write (R4).
func (s *session) restoredVersion(v Version) bool {
	for _, id := range s.graph.byPath[v.Path] {
		o := s.graph.versions[id]
		if d := o.Time - v.Time; o.Content == v.Content && d <= restoredWithin && d >= -restoredWithin {
			return true
		}
	}
	return false
}

// sizeSaid says a number of bytes as a person reads it.
func sizeSaid(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}
