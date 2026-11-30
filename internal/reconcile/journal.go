package reconcile

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// journalFile holds, between a cycle's durable steps and the saving of its
// state, which version each path's file now is on this machine.
const journalFile = "journal"

// entry says that the file at Path is, on this machine, Version.
type entry struct {
	Path    string `json:"path"`
	Version string `json:"version"`
}

// The state is saved once, at the end of a cycle, but what a cycle does to
// the remote and the disk is durable step by step. Found by the independent
// review: a cycle stopped after publishing an edit, or after writing a file,
// left the state naming the version from before, and the next edit made
// here, made to the file as it then was, became a child of that older
// version: merged against its own earlier self, with conflict markers and
// its text twice, published everywhere.
//
// So each step that changes which version a file is here appends an entry,
// once the step is durable: the record is published, the file written or
// removed. Loading the state replays the entries over it, saves the result
// and removes the journal, so the journal only ever holds what came after the
// state it is replayed on. Entries are not flushed one by one: a process
// that is killed loses none, and a power cut in the moment between a write
// and its entry leaves the content-already-there rule to adopt the file.

// journal appends entries for the paths given.
func (s *session) journal(entries ...entry) error {
	if len(entries) == 0 {
		return nil
	}
	var buf bytes.Buffer
	for _, e := range entries {
		line, err := json.Marshal(e)
		if err != nil {
			return fmt.Errorf("reconcile: %w", err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	f, err := os.OpenFile(filepath.Join(s.m.State, journalFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return fmt.Errorf("reconcile: %w", err)
	}
	return f.Close()
}

// replayJournal applies what a stopped cycle journaled to the state just
// loaded, saves it, and removes the journal.
func (s *session) replayJournal() error {
	path := filepath.Join(s.m.State, journalFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var e entry
		// A last line cut short by the stop is not an entry; the ones before
		// it are.
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil || e.Path == "" || e.Version == "" {
			continue
		}
		s.state.Local[e.Path] = e.Version
	}
	if err := s.state.save(s.m.State); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	return nil
}

// clearJournal removes the journal once the state holding what it said is
// saved.
func (s *session) clearJournal() error {
	err := os.Remove(filepath.Join(s.m.State, journalFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("reconcile: %w", err)
	}
	return nil
}
