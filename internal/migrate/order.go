package migrate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// laterMovesOverlapping returns the journals, oldest first, of finished
// migrations that started after the one in journalDir and moved a folder to
// or from somewhere inside from or to, or around them. Undoing this migration
// before those would carry their folders along or pull the ground from under
// them. Order comes from the time each journal's first entry was written,
// which has nanosecond precision. Sweeps move nothing and are left out.
func laterMovesOverlapping(journalDir, from, to string) []string {
	mine, err := readJournal(journalDir)
	if err != nil || len(mine) == 0 {
		return nil
	}
	started := mine[0].Time
	stateDir := filepath.Dir(journalDir)
	dirs, err := os.ReadDir(stateDir)
	if err != nil {
		return nil
	}
	type later struct {
		name string
		at   int64
	}
	var found []later
	for _, d := range dirs {
		dir := filepath.Join(stateDir, d.Name())
		if !d.IsDir() || strings.EqualFold(dir, journalDir) {
			continue
		}
		entries, err := readJournal(dir)
		if err != nil || len(entries) == 0 || entries[0].Op != opPlan ||
			entries[len(entries)-1].Op != opDone || !entries[0].Time.After(started) {
			continue
		}
		var plan struct {
			From, To string
			Sweep    bool
		}
		if json.Unmarshal([]byte(entries[0].Path), &plan) != nil || plan.Sweep {
			continue
		}
		if overlaps(plan.From, from) || overlaps(plan.From, to) || overlaps(plan.To, from) || overlaps(plan.To, to) {
			found = append(found, later{d.Name(), entries[0].Time.UnixNano()})
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].at < found[j].at })
	out := make([]string, len(found))
	for i, f := range found {
		out[i] = f.name
	}
	return out
}

// overlaps reports whether a and b are the same folder or one holds the other.
func overlaps(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) || within(a, b) || within(b, a)
}
