package migrate

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
)

// Undo reverses a completed migration from its journal.
//
// It refuses when undoing would lose work: when a file the migration
// rewrote has changed since, because putting back the original would drop
// what was written after, or when a Claude Code session is running in the
// moved folder.
func Undo(home, journalDir string) ([]string, error) {
	unlock, err := lock(filepath.Dir(journalDir))
	if err != nil {
		return nil, err
	}
	defer unlock()

	entries, err := readJournal(journalDir)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 || entries[len(entries)-1].Op == opUndone {
		return nil, fmt.Errorf("migrate: %s has nothing to undo", journalDir)
	}
	if entries[len(entries)-1].Op != opDone {
		return nil, fmt.Errorf("migrate: %s did not finish; it was rolled back when it failed, or it was interrupted, in which case run undo with --interrupted", journalDir)
	}

	var changed []string
	var moved, movedFrom string
	for _, e := range entries {
		switch e.Op {
		case opMove:
			moved, movedFrom = e.To, e.From
		case opRewritten:
			info, err := os.Stat(e.Final)
			if err != nil || info.Size() != e.Size || info.ModTime().UnixNano() != e.MTime {
				changed = append(changed, e.Final)
			}
		}
	}
	if len(changed) > 0 {
		return nil, fmt.Errorf("migrate: %d files changed after the migration, and undoing would lose those changes; the first is %s", len(changed), changed[0])
	}
	if moved != "" {
		if later := laterMovesOverlapping(journalDir, movedFrom, moved); len(later) > 0 {
			return nil, fmt.Errorf("migrate: a later migration moved a folder inside %s or %s, and undoing this one first would carry it along; undo %s first", movedFrom, moved, later[len(later)-1])
		}
		profiles, err := claudestate.Profiles(home)
		if err != nil {
			return nil, err
		}
		for _, s := range claudestate.LiveSessions(profiles) {
			if c := filepath.Clean(s.Cwd); strings.EqualFold(c, moved) || within(c, moved) {
				return nil, fmt.Errorf("migrate: Claude Code session %q (pid %d) is running in %s; close it first", s.Name, s.PID, c)
			}
		}
		// Checked before anything is reversed: a process in the folder would
		// stop it from moving back only after the files had been restored.
		if busy, err := busyIn(moved, nil); err == nil && len(busy) > 0 {
			b := busy[0]
			return nil, fmt.Errorf("migrate: %s working inside %s would stop it from moving back. The first: pid %d (%s) in %s: %s", count(len(busy), "process", "processes"), moved, b.PID, b.Name, b.Cwd, b.Advice())
		}
	}
	return rollback(journalDir, true)
}

// UndoInterrupted reverses a migration that stopped without finishing and
// without rolling back, such as one whose process was killed. Every step it
// took is in the journal, because steps are only taken after their entries.
func UndoInterrupted(journalDir string) ([]string, error) {
	unlock, err := lock(filepath.Dir(journalDir))
	if err != nil {
		return nil, err
	}
	defer unlock()
	entries, err := readJournal(journalDir)
	if err != nil {
		return nil, err
	}
	if len(entries) > 0 {
		switch entries[len(entries)-1].Op {
		case opDone:
			return nil, fmt.Errorf("migrate: %s finished; use undo", journalDir)
		case opUndone:
			return nil, fmt.Errorf("migrate: %s was already undone", journalDir)
		}
	}
	return rollback(journalDir, false)
}

// rollback walks the journal backwards and reverses each step. Every reversal
// checks the state first, so a step whose action never happened, because the
// failure came between its entry and its action, is left alone. That also
// makes rollback safe to run again after it was itself interrupted.
func rollback(dir string, _ bool) ([]string, error) {
	entries, err := readJournal(dir)
	if err != nil {
		return nil, err
	}
	var warnings []string
	var repairs [][]string
	var errs []error
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		switch e.Op {
		case opRewrite:
			if e.Temp != "" {
				if err := os.Remove(e.Temp); err != nil && !errors.Is(err, fs.ErrNotExist) {
					warnings = append(warnings, "could not remove "+e.Temp+": "+err.Error())
				}
			}
			if !exists(e.Backup) {
				continue // already restored by an earlier rollback
			}
			if err := os.Rename(e.Backup, e.Path); err != nil {
				errs = append(errs, fmt.Errorf("restoring %s: %w", e.Path, err))
				continue
			}
			// Renaming one hard link over another of the same file does
			// nothing on POSIX systems and succeeds; the spare link goes.
			if exists(e.Backup) {
				os.Remove(e.Backup)
			}
		case opRename, opMove:
			switch {
			case exists(e.To) && !exists(e.From):
				if err := os.Rename(e.To, e.From); err != nil {
					errs = append(errs, fmt.Errorf("moving %s back to %s: %w", e.To, e.From, err))
				}
			case exists(e.To) && exists(e.From):
				errs = append(errs, fmt.Errorf("both %s and %s exist; something was created at one of them since, so neither is moved", e.From, e.To))
			}
		case opMkdir:
			if err := os.Remove(e.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				warnings = append(warnings, "left "+e.Path+" in place: "+err.Error())
			}
		case opGitRepair:
			repairs = append(repairs, e.Undo)
		case opBridge:
			// Only the link this step made is removed: a link to the moved
			// folder. Anything else at the old path is left, and the move
			// back below then reports it.
			if bridged(e.From, e.To) {
				if err := os.Remove(e.From); err != nil {
					errs = append(errs, fmt.Errorf("removing the bridge at %s: %w", e.From, err))
				}
			}
		}
	}
	// Worktrees are reconnected last, once their folders are back.
	for _, args := range repairs {
		if out, err := runGit(true, args...); err != nil {
			warnings = append(warnings, fmt.Sprintf("git %s failed: %v: %s", strings.Join(args, " "), err, bytes.TrimSpace(out)))
		}
	}
	if len(errs) > 0 {
		return warnings, errors.Join(errs...)
	}
	j, err := openJournal(dir)
	if err != nil {
		return warnings, err
	}
	err = j.append(entry{Op: opUndone, MTime: time.Now().UnixNano()})
	return warnings, errors.Join(err, j.close())
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
