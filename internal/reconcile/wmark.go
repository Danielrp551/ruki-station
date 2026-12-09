package reconcile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// cycleMark is the file, in a workspace group's state folder, a cycle holds
// while it runs: written once the cycle holds the state's lock, removed as
// it returns, before it lets the lock go. The lock ends with its process,
// so a cycle that takes it and finds the file knows the cycle before it did
// not end: stopped hard, as the scheduled task stops a run at ten minutes,
// failed past recovering (a panic), or the machine stopped. Whatever process
// ran it, a person's command or the task, with a log or not (design, step
// 13, R10): a cycle's log entry is written when it ends, so a cycle stopped
// hard left no trace before.
const cycleMark = "cycle-open"

// openCycleMark writes the mark of a cycle beginning now in the state
// folder state, and returns what to say of a mark it found there: the cycle
// before did not end. The mark is not flushed: a cycle stopped with the
// machine moments after it began may leave none, or one of zeros, said with
// when it began not known; a flush on every cycle, idle ones included,
// would cost more than it tells.
func openCycleMark(state string) (string, error) {
	path := filepath.Join(state, cycleMark)
	said := ""
	data, err := atomicfile.ReadFileLimit(path, 256)
	if !errors.Is(err, fs.ErrNotExist) {
		// A mark there: the cycle before did not end. One that does not
		// read (the machine stopping left it as zeros, or larger than any
		// mark) says so as well, when it began not known.
		began := "a time not kept"
		if at, perr := time.Parse(time.RFC3339, strings.TrimSpace(string(data))); err == nil && perr == nil {
			began = at.Local().Format(time.DateTime)
		}
		said = fmt.Sprintf("a cycle that began at %s did not end: it was stopped hard, failed past recovering, or the machine stopped (what it kept is kept; this one goes on)", began)
	}
	if err := os.WriteFile(path, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("reconcile: the mark of a cycle under way: %w", err)
	}
	return said, nil
}

// closeCycleMark removes the mark of a cycle that returns, before it lets
// the state's lock go.
func closeCycleMark(state string) {
	_ = os.Remove(filepath.Join(state, cycleMark))
}
