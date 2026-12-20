// Package apply brings a Claude Code profile's settings file and the config
// group's declarations together on this machine (design 35, step 14e):
// render says what to do, and this package does it, in an order that a stop
// anywhere, and an app that writes meanwhile, leave for the next run to take
// up. Nothing it keeps beside the file is published.
package apply

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/render"
)

const (
	// maxSettings is the most bytes read of a settings file, and maxState of
	// what is remembered of one.
	maxSettings = 16 << 20
	maxState    = 64 << 20
	// copiesKept are the last-good copies kept by count, and copiesDays the
	// days on which one was made of which the last one of each is kept too:
	// five writes in a bad hour do not rotate away the one from before a loss
	// (D14e-9).
	copiesKept = 5
	copiesDays = 7
	copyTime   = "20060102T150405Z"
	// beforeFile is the settings file as it was before any run was over it.
	beforeFile = "before.json"
	// maxLog is the size past which the log of captures loses its older half.
	maxLog = 8 << 20
)

// store is what is kept of one profile on this machine: a folder of the
// owner's alone, outside every group's root.
type store struct{ dir string }

func (s store) path(name string) string { return filepath.Join(s.dir, name) }

// make makes the folder, and what it holds.
func (s store) make() error {
	for _, folder := range []string{"copies", "replaced"} {
		if err := os.MkdirAll(s.path(folder), 0o700); err != nil {
			return fmt.Errorf("apply: %w", err)
		}
	}
	return nil
}

// known tells whether the profile was looked at before, whatever became of
// what was remembered of it: its mark or a copy is there.
func (s store) known() bool {
	if _, err := os.Stat(s.path("seen")); err == nil {
		return true
	}
	copies, err := s.kept("copies")
	return err != nil || len(copies) > 0
}

// stateFile is what state.json holds: the version, so that a release that
// reads another's knows it.
type stateFile struct {
	Version int          `json:"version"`
	State   render.State `json:"state"`
	// Applied is when a run last ended whole, with Claude Code there to check
	// what it was to write, and Asked what Claude Code was
	// last asked about, and which: what it refused then, it would again.
	Applied time.Time `json:"applied,omitzero"`
	Asked   string    `json:"asked,omitempty"`
	// HasEntry is that the file was left with this program's own entry, and
	// Entry when it was put back in one that had lost it, the last times
	// (entryTimes).
	HasEntry bool        `json:"hasEntry,omitempty"`
	Entry    []time.Time `json:"entry,omitempty"`
	// EntryAsked is what Claude Code was asked about with the entry in it,
	// and refused, as Asked is.
	EntryAsked string `json:"entryAsked,omitempty"`
}

const stateVersion = 1

// ErrState reports a state that does not read: what was applied is not
// known, so nothing is done until a person moves it aside. The next run then
// meets the profile as a machine that joins it does: what the file has stays
// its own, or is asked about.
var ErrState = errors.New("apply: what is remembered of this profile does not read (moved aside, the next run meets the profile again: what its file has stays its own, or waits for a word)")

// load reads what is remembered of the profile: nothing, when it was never
// looked at.
func (s store) load() (stateFile, error) {
	data, err := atomicfile.ReadFileLimit(s.path("state.json"), maxState)
	if errors.Is(err, fs.ErrNotExist) {
		return stateFile{Version: stateVersion}, nil
	}
	if err != nil {
		return stateFile{}, fmt.Errorf("apply: %w", err)
	}
	var f stateFile
	if err := json.Unmarshal(data, &f); err != nil {
		return stateFile{}, fmt.Errorf("%w: %s: %w", ErrState, s.path("state.json"), err)
	}
	if f.Version != stateVersion {
		return stateFile{}, fmt.Errorf("%w: %s was written by another release (version %d, this one reads %d)", ErrState, s.path("state.json"), f.Version, stateVersion)
	}
	return f, nil
}

// save remembers state. The file is flushed before this returns: what comes
// after it counts on it.
func (s store) save(f stateFile) error {
	f.Version = stateVersion
	if _, err := os.Stat(s.path("seen")); err != nil {
		if err := os.WriteFile(s.path("seen"), nil, 0o600); err != nil {
			return fmt.Errorf("apply: %w", err)
		}
	}
	data, err := json.Marshal(f)
	if err != nil {
		return fmt.Errorf("apply: %w", err)
	}
	if err := atomicfile.Replace(s.path("state.json"), append(data, '\n')); err != nil {
		return fmt.Errorf("apply: %w", err)
	}
	return nil
}

// Copy is a copy kept of a settings file: what it held before something took
// its place.
type Copy struct {
	Path string
	At   time.Time
	n    int
}

// kept are the copies in folder, the newest first, by their number: a clock
// set back, or ahead, changes nothing of which came last. A name that is none
// of this program's is left out, and left alone.
func (s store) kept(folder string) ([]Copy, error) {
	entries, err := os.ReadDir(s.path(folder))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("apply: %w", err)
	}
	var out []Copy
	for _, e := range entries {
		parts := strings.Split(strings.TrimSuffix(e.Name(), ".json"), "-")
		if len(parts) != 3 || !e.Type().IsRegular() {
			continue
		}
		n, err := strconv.Atoi(parts[0])
		at, err2 := time.Parse(copyTime, parts[1])
		if err != nil || err2 != nil {
			continue
		}
		out = append(out, Copy{Path: filepath.Join(s.path(folder), e.Name()), At: at, n: n})
	}
	slices.SortFunc(out, func(a, b Copy) int { return b.n - a.n })
	return out, nil
}

// before keeps data as the file before any run was over it: the first time, and
// never over what is there.
func (s store) before(data []byte) error {
	if err := atomicfile.CreateNew(s.path(beforeFile), data); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("apply: %w", err)
	}
	return nil
}

// keep makes a copy of data in folder, unless the newest one there is the
// same, and forgets those past count and age.
func (s store) keep(folder string, data []byte, now time.Time) (string, error) {
	have, err := s.kept(folder)
	if err != nil {
		return "", err
	}
	n := 1
	if len(have) > 0 {
		last, err := atomicfile.ReadFileLimit(have[0].Path, maxSettings)
		if err == nil && bytes.Equal(last, data) {
			return have[0].Path, nil
		}
		n = have[0].n + 1
	}
	sum := sha256.Sum256(data)
	path := filepath.Join(s.path(folder), fmt.Sprintf("%08d-%s-%s.json", n, now.UTC().Format(copyTime), hex.EncodeToString(sum[:4])))
	if err := atomicfile.CreateNew(path, data); err != nil {
		return "", fmt.Errorf("apply: %w", err)
	}
	// By their order alone: what a clock says of their age may be wrong.
	days := map[string]bool{now.UTC().Format(time.DateOnly): true}
	for i, c := range have {
		day := c.At.Format(time.DateOnly)
		last := !days[day] && len(days) < copiesDays
		days[day] = true
		if i+1 < copiesKept || last {
			continue
		}
		// One that something holds open goes another time.
		_ = os.Remove(c.Path)
	}
	return path, nil
}

// Captured is a change of the app's that went into a layer, as it is logged
// on this machine: what Undo takes back.
type Captured struct {
	// ID names it: eight hex digits.
	ID string    `json:"id"`
	At time.Time `json:"at"`
	// Layer is the declaration's path in the config root.
	Layer   string `json:"layer"`
	Pointer string `json:"pointer"`
	Old     string `json:"old"`
	New     string `json:"new"`
	// Both is set for a rule taken out of the profile's layer, which Layer is,
	// and of this machine's.
	Both bool `json:"both,omitempty"`
	// List is set for the first rule of one of autoMode's lists that was
	// there with none, which says something.
	List bool `json:"list,omitempty"`
}

// Name is what changed, as it may be said.
func (c Captured) Name() string { return render.Name(c.Pointer) }

// logged are the captures of a run, named for the log. says are what the
// layers said before them.
func logged(captures []render.Capture, layers render.Sources, says render.Values, now time.Time) []Captured {
	var out []Captured
	for _, c := range captures {
		sum := sha256.Sum256([]byte(strings.Join([]string{now.UTC().Format(time.RFC3339Nano), c.Pointer, c.Old, c.New}, "\x00")))
		out = append(out, Captured{ID: hex.EncodeToString(sum[:4]), At: now.UTC(), Layer: layers[c.Level].Path, Pointer: c.Pointer, Old: c.Old, New: c.New, Both: c.Both,
			List: render.Empty(says, c.Pointer)})
	}
	return out
}

// log adds captures to the log, flushed.
func (s store) log(captures []Captured) error {
	if len(captures) == 0 {
		return nil
	}
	if err := s.trim(); err != nil {
		return err
	}
	f, err := os.OpenFile(s.path("captures.jsonl"), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("apply: %w", err)
	}
	var b bytes.Buffer
	// A line a stop cut short ends here, or it would take the next with it.
	if size, err := f.Seek(0, io.SeekEnd); err == nil && size > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, size-1); err == nil && last[0] != '\n' {
			b.WriteByte('\n')
		}
	}
	for _, c := range captures {
		line, err := json.Marshal(c)
		if err != nil {
			_ = f.Close()
			return fmt.Errorf("apply: %w", err)
		}
		b.Write(append(line, '\n'))
	}
	_, err = f.Write(b.Bytes())
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("apply: %w", err)
	}
	return nil
}

// trim forgets the older half of a log that grew past maxLog.
func (s store) trim() error {
	info, err := os.Stat(s.path("captures.jsonl"))
	if err != nil || info.Size() < maxLog {
		return nil //nolint:nilerr // one that is not there has nothing to lose
	}
	data, err := atomicfile.ReadFile(s.path("captures.jsonl"))
	if err != nil {
		return fmt.Errorf("apply: %w", err)
	}
	half := data[len(data)/2:]
	if i := bytes.IndexByte(half, '\n'); i >= 0 {
		half = half[i+1:]
	}
	if err := atomicfile.Replace(s.path("captures.jsonl"), half); err != nil {
		return fmt.Errorf("apply: %w", err)
	}
	return nil
}

// captures reads the log, the oldest first. A line cut short by a stop is
// left out.
func (s store) captures() ([]Captured, error) {
	data, err := atomicfile.ReadFileLimit(s.path("captures.jsonl"), maxState)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("apply: %w", err)
	}
	var out []Captured
	for line := range bytes.Lines(data) {
		var c Captured
		if json.Unmarshal(line, &c) == nil && c.ID != "" {
			out = append(out, c)
		}
	}
	return out, nil
}
