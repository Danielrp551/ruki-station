package migrate

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Journal operations. Every mutating step appends its entry before it acts,
// so that a migration interrupted at any point, by an error, a crash or a
// power cut, can be undone from the journal alone.
const (
	opPlan      = "plan"      // the plan the migration ran from
	opMkdir     = "mkdir"     // a parent folder of the destination was created
	opMove      = "move"      // the workspace folder is being moved
	opRewrite   = "rewrite"   // a file is about to be replaced; its original is in Backup
	opRewritten = "rewritten" // the replacement is in place, with this size and time
	opRename    = "rename"    // a Claude Code project folder is being renamed
	opGitRepair = "git-repair"
	opBridge    = "bridge" // a link was left at From pointing to To
	opDone      = "done"
	opUndone    = "undone"
)

type entry struct {
	Op     string    `json:"op"`
	Seq    int       `json:"seq,omitempty"`
	From   string    `json:"from,omitempty"`
	To     string    `json:"to,omitempty"`
	Path   string    `json:"path,omitempty"`
	Final  string    `json:"final,omitempty"` // where Path ends up once project folders are renamed
	Backup string    `json:"backup,omitempty"`
	Temp   string    `json:"temp,omitempty"`
	Size   int64     `json:"size,omitempty"`
	MTime  int64     `json:"mtime,omitempty"` // unix nanoseconds
	Args   []string  `json:"args,omitempty"`
	Undo   []string  `json:"undo,omitempty"`
	Time   time.Time `json:"time"`
}

// journal is an append-only log of one migration, in its own folder with the
// backups of the files it replaced.
type journal struct {
	dir string
	f   *os.File
}

const journalFile = "journal.jsonl"

func createJournal(stateDir string) (*journal, error) {
	var suffix [3]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return nil, err
	}
	name := time.Now().UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(suffix[:])
	dir := filepath.Join(stateDir, name)
	if err := os.MkdirAll(filepath.Join(dir, "backup"), 0o700); err != nil {
		return nil, fmt.Errorf("migrate: creating journal: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(dir, journalFile), os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("migrate: creating journal: %w", err)
	}
	return &journal{dir: dir, f: f}, nil
}

func openJournal(dir string) (*journal, error) {
	f, err := os.OpenFile(filepath.Join(dir, journalFile), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("migrate: opening journal: %w", err)
	}
	return &journal{dir: dir, f: f}, nil
}

// append writes e and waits until it is on disk. A step is only taken after
// its entry is durable; otherwise a crash could leave a change no entry
// describes.
func (j *journal) append(e entry) error {
	e.Time = time.Now().UTC()
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := j.f.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("migrate: writing journal: %w", err)
	}
	if err := j.f.Sync(); err != nil {
		return fmt.Errorf("migrate: writing journal: %w", err)
	}
	return nil
}

func (j *journal) close() error { return j.f.Close() }

// readJournal returns the entries of a journal. A last line cut short by a
// crash is ignored: its step was never taken, because steps follow entries.
func readJournal(dir string) ([]entry, error) {
	f, err := os.Open(filepath.Join(dir, journalFile))
	if err != nil {
		return nil, fmt.Errorf("migrate: reading journal: %w", err)
	}
	defer func() { _ = f.Close() }() // read only
	var out []entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var e entry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			break
		}
		out = append(out, e)
	}
	return out, sc.Err()
}

// lock keeps two migrations from running at once over the same state. It is
// a file created exclusively, removed by the returned function.
func lock(stateDir string) (func(), error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(stateDir, "lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("migrate: another migration holds %s; if none is running, remove that file", path)
	}
	if err != nil {
		return nil, err
	}
	// The pid inside only helps a person tell whether the holder still runs.
	// The lock is the file's existence, so a failed write still locks, but it
	// is reported rather than left as a lock nobody can read.
	_, werr := fmt.Fprintf(f, "%d\n", os.Getpid())
	if err := errors.Join(werr, f.Close()); err != nil {
		os.Remove(path)
		return nil, fmt.Errorf("migrate: writing %s: %w", path, err)
	}
	return func() { os.Remove(path) }, nil
}
