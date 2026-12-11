package reconcile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// A person's command that needs the workspace group's lock, while a cycle
// holds it for minutes, asks the cycle to stop (design, step 12, revision
// R6): it writes a stop request, a small file in the group's folder, waits
// for the lock, and withdraws the request however it ends. A running cycle
// reads the request once a second and stops at its next check, between
// durable steps, as at its deadline; a scheduled cycle does not start while
// one is there. A request is its asker's: the cycle of the process that
// wrote it does not obey it, so a person's own cycle runs once the lock is
// its.

// StopWait is how long a person's command waits for a cycle asked to stop,
// and how long a request holds: a cycle ends within its deadline and the
// puts it has in flight (8 minutes and some), and the system stops a
// scheduled run at 10.
const StopWait = 11 * time.Minute

// stopAhead is how far ahead of this machine's clock a request may be dated
// and still hold: a request dated further was written under another clock.
const stopAhead = time.Minute

// ErrStopAsked is a scheduled cycle not started because a person's command
// waits for the lock.
var ErrStopAsked = errors.New("reconcile: a person's command waits for the workspace group's lock; this scheduled cycle did not start")

// stopRequest is what a stop request holds: who asked, and when.
type stopRequest struct {
	PID int   `json:"pid"`
	At  int64 `json:"at"`
}

// AskToStop writes a stop request of this process at file, in one step.
func AskToStop(file string) error {
	data, err := json.Marshal(stopRequest{PID: os.Getpid(), At: time.Now().Unix()})
	if err != nil {
		return err
	}
	return atomicfile.Replace(file, data)
}

// WithdrawStop removes the stop request at file if it is still this
// process's: another command may have written its own over it since.
func WithdrawStop(file string) error {
	r, err := readStop(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil && r.PID != os.Getpid() {
		return nil
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// StopAsked tells whether file holds a stop request another process wrote
// that still holds at now. A request that cannot be read, or is older than
// StopWait, or dated past now by more than a minute, does not hold: stale
// says why, for a person to know.
func StopAsked(file string, now time.Time) (asked bool, stale string) {
	asked, stale, _ = stopAsked(file, now)
	return asked, stale
}

// stopAsked is StopAsked, with the bytes it read for dropLapsed.
func stopAsked(file string, now time.Time) (asked bool, stale string, seen []byte) {
	if file == "" {
		return false, "", nil
	}
	seen, err := atomicfile.ReadFileLimit(file, maxStop)
	if errors.Is(err, fs.ErrNotExist) {
		return false, "", nil
	}
	var r stopRequest
	if err == nil {
		r, err = parseStop(seen)
	}
	switch {
	case err != nil:
		return false, fmt.Sprintf("a stop request that does not read (%s) is passed by: %v", file, err), seen
	case r.PID == os.Getpid():
		return false, "", seen
	}
	at := time.Unix(r.At, 0)
	switch {
	case now.Sub(at) > StopWait:
		return false, fmt.Sprintf("a stop request of %s is passed by: no command waits that long", at.Format(time.DateTime)), seen
	case at.Sub(now) > stopAhead:
		return false, fmt.Sprintf("a stop request dated %s, past this machine's clock, is passed by", at.Format(time.DateTime)), seen
	}
	return true, "", seen
}

// dropLapsed removes the stop request at file that stopAsked found lapsed,
// if it still holds what it held then, seen, and tells whether it did: a
// lapsed request was said by every cycle, for as long as it stayed (design,
// step 13d). Not atomic: a person's command that writes its own request
// between the read and the removal finds it gone, and asks again
// (station.asPerson). One that did not read whole (too large) stays.
func dropLapsed(file string, seen []byte) bool {
	if seen == nil {
		return false
	}
	now, err := atomicfile.ReadFileLimit(file, maxStop)
	if err != nil || !bytes.Equal(now, seen) {
		return false
	}
	return os.Remove(file) == nil
}

// maxStop is the most bytes a stop request may hold.
const maxStop = 256

func readStop(file string) (stopRequest, error) {
	data, err := atomicfile.ReadFileLimit(file, maxStop)
	if err != nil {
		return stopRequest{}, err
	}
	return parseStop(data)
}

// parseStop reads a stop request from what its file holds.
func parseStop(data []byte) (stopRequest, error) {
	var r stopRequest
	if err := json.Unmarshal(data, &r); err != nil {
		return r, err
	}
	if r.PID <= 0 || r.At <= 0 {
		return r, errors.New("it names no process or time")
	}
	return r, nil
}

// watchStop reads the stop request at file every poll until done is
// closed, and sets the cycle's stop when one holds.
func (c *wrun) watchStop(file string, poll time.Duration, done <-chan struct{}) {
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		if asked, _ := StopAsked(file, time.Now()); asked {
			c.stop.Store(true)
			if c.p.stopSeen != nil {
				c.p.stopSeen()
			}
			return
		}
		select {
		case <-done:
			return
		case <-tick.C:
		}
	}
}
