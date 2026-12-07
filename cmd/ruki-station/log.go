package main

import (
	"crypto/sha256"
	"encoding/hex"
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

// logLimit is the size past which a log is moved aside to <log>.1, which
// keeps the two under about twice it.
const logLimit = 1 << 20

// cycleLog appends to path what a cycle did: when it read, published,
// wrote, removed or merged anything, and when its notes, or its error, are
// not those of the cycle before. A cycle that did nothing new writes
// nothing, so a log of cycles run every few minutes holds what happened, not
// that nothing did: a note said on every cycle, as a file refused for as
// long as it is damaged, or an error that stops every cycle until a person
// looks, is written once, and once more when it is gone, with how many
// cycles in a row said it, from when to when.
//
// What the last cycle said is kept in <log>.last: a digest of its notes and
// of its error, and for each how many cycles in a row said it, the first
// and the last. It is rewritten when what is said changes, and while the
// same notes or error are said again, on every cycle whose count it keeps,
// so as long as a file stays refused or the remote out of reach. Cycles
// that say nothing, as cycles with nothing wrong, leave it as it is once one
// of them has written that nothing is said.
//
// Two runs writing one log at once, as a `sync --log` run by hand with the
// scheduled task's log while the task runs, may each count a cycle the other
// does not see; the task never runs twice at once.
type cycleLog struct {
	path  string
	limit int64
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
// wrote them all again each cycle).
type logEntry struct {
	reconcile.Report
	header string
}

// record writes what the memory cycle that ended at now did.
func (l cycleLog) record(now time.Time, r reconcile.Report, cycleErr error) error {
	return l.recordEntry(now, logEntry{Report: r}, cycleErr)
}

// recordEntry writes what the cycle that ended at now did.
func (l cycleLog) recordEntry(now time.Time, e logEntry, cycleErr error) error {
	r := e.Report
	notes := slices.Sorted(slices.Values(r.Notes))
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
	last := append(strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n"), "", "", "", "")
	before := struct{ notes, err repeated }{parseRepeated(last[0], last[2]), parseRepeated(last[1], last[3])}
	after := before
	after.err = before.err.again(digest(errText), now)
	newErr := after.err.digest != before.err.digest
	after.notes = before.notes.again(digest(strings.Join(notes, "\n")), now)
	newNotes := after.notes.digest != before.notes.digest
	acted := r.Read > 0 || r.Published > 0 || len(r.Written)+len(r.Removed)+len(r.Merged)+len(r.Conflicts) > 0
	if cycleErr != nil {
		// Found by the third independent review: a cycle that stops saves
		// nothing, so what it read and merged is read and merged again on the
		// next run, and the same entry was written on every run; and its
		// notes, gathered or not before it stopped, were taken for the notes
		// gone. Of a failed cycle, only what does not happen again is new:
		// what it published, wrote or removed, and its error.
		acted = r.Published > 0 || len(r.Written)+len(r.Removed) > 0
		newNotes = false
		after.notes = before.notes
	}
	if acted || newNotes || newErr {
		if err := l.write(now, r, e.header, notes, newNotes, cycleErr, newErr, before.notes, before.err); err != nil {
			return err
		}
	}
	if after == before {
		return nil
	}
	if err := atomicfile.Replace(lastPath, []byte(strings.Join([]string{
		after.notes.digest, after.err.digest, after.notes.String(), after.err.String(),
	}, "\n")+"\n")); err != nil {
		return fmt.Errorf("the record of what was said, %s: %w", lastPath, err)
	}
	return nil
}

// write appends one entry: what the cycle did, its notes if they are new,
// with how long the notes before were said, and its error, or that there is
// none now, with how long the error before was said.
func (l cycleLog) write(now time.Time, r reconcile.Report, header string, notes []string, newNotes bool, cycleErr error, newErr bool, notesBefore, errBefore repeated) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  read %d, published %d, written %d, removed %d, merged %d, conflicts %d%s\n",
		now.Format(time.DateTime), r.Read, r.Published, len(r.Written), len(r.Removed), len(r.Merged), len(r.Conflicts), header)
	for _, part := range []struct {
		what  string
		paths []string
	}{{"written", r.Written}, {"removed", r.Removed}, {"merged", r.Merged}, {"conflict", r.Conflicts}} {
		for _, p := range part.paths {
			fmt.Fprintf(&b, "  %s: %s\n", part.what, p)
		}
	}
	if newNotes {
		if len(notes) == 0 {
			b.WriteString("  notes: none now\n")
		}
		for _, n := range notes {
			fmt.Fprintf(&b, "  note: %s\n", n)
		}
		b.WriteString(notesBefore.span("the notes before were"))
	}
	switch {
	case cycleErr != nil:
		fmt.Fprintf(&b, "  error: %s\n", cycleErr.Error())
	case newErr:
		b.WriteString("  error: none now\n")
	}
	if newErr {
		b.WriteString(errBefore.span("the error before was"))
	}

	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	if info, err := os.Stat(l.path); err == nil && info.Size() >= l.limit {
		if err := os.Rename(l.path, l.path+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(b.String()); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
