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
// looks, is written once, and once more when it is gone.
//
// What the last cycle said is kept as two digests, of its notes and of its
// error, in <log>.last.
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

// record writes what the cycle that ended at now did.
func (l cycleLog) record(now time.Time, r reconcile.Report, cycleErr error) error {
	notes := slices.Sorted(slices.Values(r.Notes))
	errText := ""
	if cycleErr != nil {
		errText = cycleErr.Error()
	}
	said := []string{digest(strings.Join(notes, "\n")), digest(errText)}
	lastPath := l.path + ".last"
	data, err := os.ReadFile(lastPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// The first line is empty when the last cycle said no notes: trimmed
	// away, the error's digest would be read as the notes'.
	last := append(strings.Split(strings.TrimSuffix(string(data), "\n"), "\n"), "", "")
	newErr := said[1] != last[1]
	newNotes := said[0] != last[0]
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
		said[0] = last[0]
	}
	if !acted && !newNotes && !newErr {
		return nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s  read %d, published %d, written %d, removed %d, merged %d, conflicts %d\n",
		now.Format(time.DateTime), r.Read, r.Published, len(r.Written), len(r.Removed), len(r.Merged), len(r.Conflicts))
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
	}
	switch {
	case cycleErr != nil:
		fmt.Fprintf(&b, "  error: %s\n", errText)
	case newErr:
		b.WriteString("  error: none now\n")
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
	if err := f.Close(); err != nil {
		return err
	}
	if newNotes || newErr {
		return atomicfile.Replace(lastPath, []byte(strings.Join(said, "\n")+"\n"))
	}
	return nil
}
