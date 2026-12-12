package reconcile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// lastCycle is the file, in a workspace group's state folder, that says
// what the last cycle did (design, step 13, R12): written as the cycle
// returns, under the lock, so a status, which reads the group without the
// lock while a cycle may hold it for minutes, can say it; and by a cycle
// that failed before it held the lock (KeepFailedCycle), as one whose root
// is now in a repository. Not flushed, as the cycle's mark: one the machine
// stopping left unread is said as such.
const lastCycle = "cycle-last"

// maxResult is the most bytes a cycle's result may hold; its error is cut
// to fit.
const maxResult = 4096

// CycleResult is what a workspace cycle that returned did.
type CycleResult struct {
	Began, Ended time.Time
	// Outcome is "done"; "cut", when the cycle stopped at its deadline, was
	// asked to stop, or the remote left too much unanswered, the next going
	// on; or "failed", Error saying why.
	Outcome string
	Error   string `json:",omitempty"`
	// Cause names what it failed for, by the error's type (remote.Cause), ""
	// for another; Good is when the last one that did not fail ended, this one
	// or one before, zero when none is known.
	// Since is when the first of those that failed after it, or of all when
	// none is known to have been good, began.
	Cause string    `json:",omitempty"`
	Good  time.Time `json:",omitzero"`
	Since time.Time `json:",omitzero"`
	// The counts are the report's (WorkspaceReport).
	Read, Published, Written, Removed, Merged, Kept, Copies, Conflicts int
}

// resultOf is what cycle c, which returned err, did.
func resultOf(c *wrun, err error, now time.Time) CycleResult {
	r := c.r
	res := CycleResult{Began: c.start.UTC(), Ended: now.UTC(), Outcome: "done",
		Read: r.Read, Published: r.Published, Written: len(r.Written), Removed: len(r.Removed),
		Merged: len(r.Merged), Kept: len(r.Kept), Copies: len(r.Copies) + len(r.CopiesLater), Conflicts: len(r.Conflicts)}
	switch {
	case err != nil:
		res.Outcome, res.Error, res.Cause = "failed", err.Error(), remote.Cause(err)
	case r.Cut:
		res.Outcome = "cut"
	}
	return res
}

// keepLastCycle writes res in the state folder state; a result not kept
// leaves the one before, which a status says with its time.
func keepLastCycle(state string, res CycleResult) {
	if res.Outcome != "failed" {
		res.Good = res.Ended
	} else {
		res.Since = res.Began
		if was, found, err := LastCycle(state); found && err == nil {
			if res.Good = was.Good; res.Good.IsZero() && was.Outcome != "failed" {
				res.Good = was.Ended // one a release before this one kept
			}
			if was.Outcome == "failed" && !was.Since.IsZero() {
				res.Since = was.Since
			} else if was.Outcome == "failed" {
				res.Since = was.Began
			}
		}
	}
	if data := encodeResult(res); data != nil {
		_ = replaceUnflushed(filepath.Join(state, lastCycle), data)
	}
}

// KeepFailedCycle keeps, in the state folder state, a cycle begun at began
// that failed with err before it held the lock: what a status says is then
// not an older cycle that ended well (found by the independent review of
// step 13e: a root that became part of a repository failed every cycle for
// days under "done").
func KeepFailedCycle(state string, began time.Time, err error) {
	keepLastCycle(state, CycleResult{Began: began.UTC(), Ended: time.Now().UTC(), Outcome: "failed", Error: err.Error(), Cause: remote.Cause(err)})
}

// KeepMemoryCycle keeps, in the state folder state of memory's group, how a
// cycle of it begun at began ended: its own engine keeps none.
func KeepMemoryCycle(state string, began time.Time, r Report, err error) {
	if err != nil {
		KeepFailedCycle(state, began, err)
		return
	}
	keepLastCycle(state, CycleResult{Began: began.UTC(), Ended: time.Now().UTC(), Outcome: "done", Read: r.Read, Published: r.Published})
}

// encodeResult is res as JSON within maxResult, its error cut to fit (found
// by the independent review of step 13e: an error cut before encoding grew
// past the limit as its <, > and & were escaped, and never read again).
func encodeResult(res CycleResult) []byte {
	for {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(res); err != nil {
			return nil
		}
		if b.Len() <= maxResult || res.Error == "" {
			return b.Bytes()
		}
		if len(res.Error) < 16 {
			res.Error = ""
			continue
		}
		cut := len(res.Error) / 2
		for cut > 0 && !utf8.RuneStart(res.Error[cut]) {
			cut--
		}
		res.Error = res.Error[:cut] + "..."
	}
}

// replaceUnflushed puts data at path in one step, by a file beside it
// renamed over it: a reader without the lock sees the old or the new, never
// one half written (found by the independent review of step 13e: a status
// read a result being written as empty). Not flushed: what it holds need
// not outlive the machine stopping.
func replaceUnflushed(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), atomicfile.TempPrefix+"*")
	if err != nil {
		return err
	}
	temp := f.Name()
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Close()); err != nil {
		_ = os.Remove(temp)
		return err
	}
	if err := atomicfile.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return err
	}
	return nil
}

// LastCycle returns what the last workspace cycle that returned did, read
// from the state folder state without the lock; found is false before the
// first, and an error says a result that does not read.
func LastCycle(state string) (res CycleResult, found bool, err error) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(state, lastCycle), maxResult)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return CycleResult{}, false, nil
	case err != nil:
		return CycleResult{}, true, err
	}
	if err := json.Unmarshal(data, &res); err != nil || res.Outcome == "" {
		return CycleResult{}, true, fmt.Errorf("reconcile: the last cycle's result does not read: %s", strings.ToValidUTF8(firstLine(data), "?"))
	}
	return res, true, nil
}

// firstLine is the start of data, for an error to show.
func firstLine(data []byte) string {
	s, _, _ := strings.Cut(string(data[:min(len(data), 40)]), "\n")
	return fmt.Sprintf("%q", s)
}

// CycleUnderWay tells when the workspace cycle whose mark is in the state
// folder state began: one runs now, or one did not end (stopped hard, or
// the machine stopped), which the next cycle says. began is zero for a mark
// that does not read.
func CycleUnderWay(state string) (began time.Time, found bool) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(state, cycleMark), 256)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, false
	}
	if at, perr := time.Parse(time.RFC3339, strings.TrimSpace(string(data))); err == nil && perr == nil {
		return at, true
	}
	return time.Time{}, true
}
