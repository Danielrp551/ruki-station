package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// A log is moved aside to <log>.1 once it reaches logLimit, its older
// generations moving up to <log>.<logKeep>: a cycle that acted is a few
// lines, so the generations keep months of them (design, step 13, 13c). A
// list of paths longer than logListed is said by its first logListed and
// how many more; every path of it goes to the detail log (<log> named with
// -detail before its extension), logDetailLimit and logDetailKeep its own:
// disposable, what a path holds being in the state (workspace versions).
// Found in real use: a first synchronization's 73,000 "written" lines
// filled a log of 1 MiB with one generation in a cycle or two, and every
// summary before them was lost.
const (
	logLimit       = 1 << 20
	logKeep        = 5
	logListed      = 20
	logDetailLimit = 8 << 20
	logDetailKeep  = 1
)

// cycleLog appends to path what a cycle did: when it read, published,
// wrote, removed or merged anything, and when its notes, or its error, are
// not those of the cycle before. A cycle that did nothing new writes
// nothing, so a log of cycles run every few minutes holds what happened, not
// that nothing did: a note said on every cycle, as a file refused for as
// long as it is damaged, or an error that stops every cycle until a person
// looks, is written once, and once more when it is gone, with how many
// cycles in a row said it, from when to when.
//
// What the last cycle said is kept in <log>.last: a digest of its notes, of
// its error and of its notes on the cycle itself (a workspace cycle's), and
// for each how many cycles in a row said it, the first and the last. It is rewritten when what is said changes, and while the
// same notes or error are said again, on every cycle whose count it keeps,
// so as long as a file stays refused or the remote out of reach. Cycles
// that say nothing, as cycles with nothing wrong, leave it as it is once one
// of them has written that nothing is said.
//
// Two runs writing one log at once, as a `sync --log` run by hand with the
// scheduled task's log while the task runs, may each count a cycle the other
// does not see, and may each move it aside, a generation dropped early; the
// task never runs twice at once.
type cycleLog struct {
	path  string
	limit int64
	// detailLimit is the detail log's, logDetailLimit when 0.
	detailLimit int64
}

// detailPath is the detail log's: <log> with -detail before its extension.
func (l cycleLog) detailPath() string {
	ext := filepath.Ext(l.path)
	return strings.TrimSuffix(l.path, ext) + "-detail" + ext
}

// rotate moves the log at path aside once it reaches limit, to path.1, its
// older generations up to path.<keep>, the oldest dropped. A generation held
// open by a program that does not share delete, as a reader following the
// log may, does not move: the log stays where it is, moved next time. The
// renames are atomicfile's, which replace under a reader that shares
// delete and try again for a moment.
func rotate(path string, limit int64, keep int) error {
	info, err := os.Stat(path)
	if err != nil || info.Size() < limit {
		return nil //nolint:nilerr // a log not there yet, or under its limit, is not moved
	}
	for i := keep - 1; i >= 1; i-- {
		from := fmt.Sprintf("%s.%d", path, i)
		if _, err := os.Stat(from); err == nil {
			if err := atomicfile.Rename(from, fmt.Sprintf("%s.%d", path, i+1)); err != nil {
				return err
			}
		}
	}
	// A log gone is one another run writing it moved aside just now.
	if err := atomicfile.Rename(path, path+".1"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// appendTo appends text to the log at path, moved aside first as rotate
// says. A log that could not be moved aside is appended to all the same,
// and says so: found by the independent review of step 13c, a reader
// holding a generation open lost every entry while it did, said only on a
// console the scheduled task does not have.
func appendTo(path, text string, limit int64, keep int) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := rotate(path, limit, keep); err != nil {
		text += fmt.Sprintf("  (this log was not moved aside at its limit, tried again next time: %v)\n", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: the log a person named
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// digest returns a digest of what was said, or "" for nothing.
func digest(said string) string {
	if said == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(said))
	return hex.EncodeToString(sum[:])
}

// repeated is something cycles said, as a digest, and how many cycles in a
// row said it, the first and the last. A count of 0 with a digest is one
// whose count was not kept, by a version of this program before counts.
type repeated struct {
	digest      string
	count       int
	first, last time.Time
}

// again is r after a cycle at now that said what digest stands for.
func (r repeated) again(digest string, now time.Time) repeated {
	switch {
	case digest == "":
		return repeated{}
	case digest != r.digest:
		return repeated{digest: digest, count: 1, first: now, last: now}
	case r.count > 0:
		r.count++
		r.last = now
	}
	return r
}

// span is a line saying how long what is no longer said was said, when more
// than one cycle said it and how many is known. what names it with its verb,
// as "the error before was".
func (r repeated) span(what string) string {
	if r.count < 2 {
		return ""
	}
	return fmt.Sprintf("  (%s said by %d cycles, from %s to %s)\n",
		what, r.count, r.first.Format(time.DateTime), r.last.Format(time.DateTime))
}

func (r repeated) String() string {
	if r.count == 0 {
		return "0"
	}
	return fmt.Sprintf("%d %s %s", r.count, r.first.Format(time.RFC3339Nano), r.last.Format(time.RFC3339Nano))
}

// parseRepeated reads what String wrote after the digest; anything else, as
// a line a version before counts never wrote, is a count not kept.
func parseRepeated(digest, line string) repeated {
	r := repeated{digest: digest}
	f := strings.Fields(line)
	if digest == "" || len(f) != 3 {
		return r
	}
	count, err := strconv.Atoi(f[0])
	first, err1 := time.Parse(time.RFC3339Nano, f[1])
	last, err2 := time.Parse(time.RFC3339Nano, f[2])
	if err != nil || err1 != nil || err2 != nil || count < 1 {
		return r
	}
	r.count, r.first, r.last = count, first, last
	return r
}

// logEntry is what a cycle's entry says: its report, and words for the
// entry's first line apart from its notes, whose repeats the log counts
// (found by the independent review of step 12c: a count among the notes
// wrote them all again each cycle); and a workspace cycle's notes on itself,
// said first and counted apart, so one that changes from cycle to cycle, as
// how many objects the remote left, does not write a hundred notes on paths
// again (found by the independent review of step 13c).
type logEntry struct {
	reconcile.Report
	header     string
	cycleNotes []string
	// kept, copies and copiesLater are a workspace cycle's paths kept
	// whole, conflict copies written, and conflict copies published and
	// not written here yet (design, step 13d).
	kept, copies, copiesLater []string
}

// said is what the cycles before said, as <log>.last keeps it.
type said struct{ notes, err, cycle repeated }

// news is what an entry says anew.
type news struct{ notes, err, cycle bool }

// logPart is a list of paths an entry gives: what each is, and what many
// are, for "and N more".
type logPart struct {
	what, many string
	paths      []string
}

// record writes what the memory cycle that ended at now did, its notes in
// order.
func (l cycleLog) record(now time.Time, r reconcile.Report, cycleErr error) error {
	r.Notes = slices.Sorted(slices.Values(r.Notes))
	return l.recordEntry(now, logEntry{Report: r}, cycleErr)
}

// recordEntry writes what the cycle that ended at now did, its notes in
// the order the entry gives them, memory's sorted.
func (l cycleLog) recordEntry(now time.Time, e logEntry, cycleErr error) error {
	r := e.Report
	notes := r.Notes
	errText := ""
	if cycleErr != nil {
		errText = cycleErr.Error()
	}
	lastPath := l.path + ".last"
	data, err := os.ReadFile(lastPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// The first line is empty when the last cycle said no notes: trimmed
	// away, the error's digest would be read as the notes'. The counts are
	// on the third and fourth lines; a version before counts wrote two. A
	// record saved by hand with CRLF line endings reads the same.
	// The notes on the cycle are on the fifth and sixth, which a version
	// before them did not write.
	last := append(strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n"), "", "", "", "", "", "")
	before := said{notes: parseRepeated(last[0], last[2]), err: parseRepeated(last[1], last[3]), cycle: parseRepeated(last[4], last[5])}
	after := before
	after.err = before.err.again(digest(errText), now)
	after.notes = before.notes.again(digest(strings.Join(notes, "\n")), now)
	after.cycle = before.cycle.again(digest(strings.Join(e.cycleNotes, "\n")), now)
	fresh := news{
		notes: after.notes.digest != before.notes.digest,
		err:   after.err.digest != before.err.digest,
		cycle: after.cycle.digest != before.cycle.digest,
	}
	acted := r.Read > 0 || r.Published > 0 || len(r.Written)+len(r.Removed)+len(r.Merged)+len(r.Conflicts)+len(e.kept)+len(e.copies)+len(e.copiesLater) > 0
	if cycleErr != nil {
		// Found by the third independent review: a cycle that stops saves
		// nothing, so what it read and merged is read and merged again on the
		// next run, and the same entry was written on every run; and its
		// notes, gathered or not before it stopped, were taken for the notes
		// gone. Of a failed cycle, only what does not happen again is new:
		// what it published, wrote or removed, and its error.
		acted = r.Published > 0 || len(r.Written)+len(r.Removed) > 0
		fresh.notes = false
		after.notes = before.notes
		// Its notes on itself are said all the same, as a cycle before it
		// that did not end: found by the independent review of step 13c, the
		// cycle after a power cut failing on a network not up yet never said
		// the cut. None are not taken for them gone.
		if len(e.cycleNotes) == 0 {
			fresh.cycle = false
			after.cycle = before.cycle
		}
	}
	if acted || fresh.notes || fresh.err || fresh.cycle {
		if err := l.write(now, e, cycleErr, fresh, before); err != nil {
			return err
		}
	}
	if after == before {
		return nil
	}
	lines := []string{after.notes.digest, after.err.digest, after.notes.String(), after.err.String()}
	if after.cycle != (repeated{}) {
		// Only a workspace's: memory's record stays as it was.
		lines = append(lines, after.cycle.digest, after.cycle.String())
	}
	if err := atomicfile.Replace(lastPath, []byte(strings.Join(lines, "\n")+"\n")); err != nil {
		return fmt.Errorf("the record of what was said, %s: %w", lastPath, err)
	}
	return nil
}

// write appends one entry: what the cycle did; its notes on itself, then its
// notes, each if they are new, with how long those before were said; and its
// error, or that there is none now, with how long the error before was said.
func (l cycleLog) write(now time.Time, e logEntry, cycleErr error, fresh news, before said) error {
	r := e.Report
	// Copies are counted apart from merges and conflicts (design, step
	// 13d): a path kept whole with the other beside it is not merged. As
	// conflicts are among the merged, copies written are among the written.
	first := fmt.Sprintf("%s  read %d, published %d, written %d, removed %d, merged %d, copies %d, conflicts %d%s\n",
		now.Format(time.DateTime), r.Read, r.Published, len(r.Written), len(r.Removed), len(r.Merged),
		len(e.copies)+len(e.copiesLater), len(r.Conflicts), e.header)
	parts := []logPart{{"written", "written", r.Written}, {"removed", "removed", r.Removed}, {"merged", "merged", r.Merged},
		{"kept whole", "kept whole", e.kept}, {"copy", "copies", e.copies},
		{"copy not written here yet", "copies not written here yet", e.copiesLater}, {"conflict", "conflicts", r.Conflicts}}
	// The detail first: a summary that says where every path is is not
	// written before the paths are. One that could not be written is said in
	// the summary, written all the same: found by the independent review of
	// step 13c, a detail log held open kept every summary out.
	where := ""
	if slices.ContainsFunc(parts, func(p logPart) bool { return len(p.paths) > logListed }) {
		var detail strings.Builder
		detail.WriteString(first)
		for _, part := range parts {
			for _, p := range part.paths {
				fmt.Fprintf(&detail, "  %s: %s\n", part.what, p)
			}
		}
		where = "every path in " + filepath.Base(l.detailPath())
		if err := appendTo(l.detailPath(), detail.String(), cmp.Or(l.detailLimit, logDetailLimit), logDetailKeep); err != nil {
			where = "the detail log could not be written: " + err.Error()
		}
	}
	var b strings.Builder
	b.WriteString(first)
	for _, part := range parts {
		for i, p := range part.paths {
			if i == logListed {
				fmt.Fprintf(&b, "  and %d more %s (%s)\n", len(part.paths)-logListed, part.many, where)
				break
			}
			fmt.Fprintf(&b, "  %s: %s\n", part.what, p)
		}
	}
	if fresh.cycle {
		if len(e.cycleNotes) == 0 {
			b.WriteString("  notes on the cycle: none now\n")
		}
		for _, n := range e.cycleNotes {
			fmt.Fprintf(&b, "  note: %s\n", n)
		}
		b.WriteString(before.cycle.span("the notes on the cycle before were"))
	}
	if fresh.notes {
		if len(e.Notes) == 0 {
			b.WriteString("  notes: none now\n")
		}
		for _, n := range e.Notes {
			fmt.Fprintf(&b, "  note: %s\n", n)
		}
		b.WriteString(before.notes.span("the notes before were"))
	}
	switch {
	case cycleErr != nil:
		fmt.Fprintf(&b, "  error: %s\n", cycleErr.Error())
	case fresh.err:
		b.WriteString("  error: none now\n")
	}
	if fresh.err {
		b.WriteString(before.err.span("the error before was"))
	}
	return appendTo(l.path, b.String(), l.limit, logKeep)
}

// lastSaid is a repeated, as the record of what was said of the profiles'
// settings keeps it.
type lastSaid struct {
	Digest      string
	Count       int
	First, Last time.Time
}

// recordSettings writes what the scheduled config cycle did of one thing, a
// profile's settings: what was done, and its notes when they are not those of
// the cycle before, as a cycle's are. What was said last is kept in
// <log>.settings.last, by what it was said of.
func (l cycleLog) recordSettings(now time.Time, of string, done, notes []string) error {
	path := l.path + ".settings.last"
	last := map[string]lastSaid{}
	if data, err := atomicfile.ReadFileLimit(path, 1<<20); err == nil {
		if json.Unmarshal(data, &last) != nil || last == nil {
			last = map[string]lastSaid{} // said anew, once
		}
	}
	was := last[of]
	before := repeated{digest: was.Digest, count: was.Count, first: was.First, last: was.Last}
	after := before.again(digest(strings.Join(notes, "\n")), now)
	fresh := after.digest != before.digest
	if len(done) > 0 || fresh {
		var b strings.Builder
		fmt.Fprintf(&b, "%s  %s\n", now.Format(time.DateTime), of)
		for _, d := range done {
			fmt.Fprintf(&b, "  %s\n", d)
		}
		if fresh {
			if len(notes) == 0 {
				b.WriteString("  notes: none now\n")
			}
			for _, n := range notes {
				fmt.Fprintf(&b, "  note: %s\n", n)
			}
			b.WriteString(before.span("the notes before were"))
		}
		if err := appendTo(l.path, b.String(), l.limit, logKeep); err != nil {
			return err
		}
	}
	if after == before {
		return nil
	}
	last[of] = lastSaid{Digest: after.digest, Count: after.count, First: after.first, Last: after.last}
	data, err := json.Marshal(last)
	if err != nil {
		return err
	}
	if err := atomicfile.Replace(path, append(data, '\n')); err != nil {
		return fmt.Errorf("the record of what was said, %s: %w", path, err)
	}
	return nil
}
