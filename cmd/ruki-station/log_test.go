package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

func readLog(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

// A log of cycles run every few minutes holds what happened: a cycle that
// did nothing new writes nothing, a note or an error said on every cycle is
// written once, and once more when it is gone.
func TestTheLogHoldsWhatHappenedOnce(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "logs", "sync.log")
	l := cycleLog{path: path, limit: logLimit}
	at := time.Date(2026, 11, 30, 5, 0, 0, 0, time.UTC)
	steps := []struct {
		name  string
		r     reconcile.Report
		err   error
		wrote []string
		not   []string
	}{
		{name: "idle", wrote: nil},
		{name: "a change", r: reconcile.Report{Read: 1, Written: []string{"C--a/memory/a.md"}, Removed: []string{"C--a/memory/b.md"}},
			wrote: []string{"2026-11-30 05:01:00  read 1, published 0, written 1, removed 1", "  written: C--a/memory/a.md", "  removed: C--a/memory/b.md"},
			not:   []string{"note:", "error:"}},
		{name: "a note", r: reconcile.Report{Notes: []string{"C--a/memory/c.md: not published"}}, wrote: []string{"  note: C--a/memory/c.md: not published"}},
		{name: "the same note", r: reconcile.Report{Notes: []string{"C--a/memory/c.md: not published"}}, wrote: nil},
		{name: "a change and the same note", r: reconcile.Report{Published: 2}, wrote: []string{"published 2", "  notes: none now"}},
		{name: "an error", err: errors.New("the remote cannot be read now"), wrote: []string{"  error: the remote cannot be read now"}},
		{name: "the same error", err: errors.New("the remote cannot be read now"), wrote: nil},
		{name: "another error", err: errors.New("too many changes"), wrote: []string{"  error: too many changes"}},
		{name: "no error", wrote: []string{"  error: none now"}, not: []string{"note"}},
		{name: "idle again", wrote: nil},
	}
	before := ""
	for i, s := range steps {
		if err := l.record(at.Add(time.Duration(i)*time.Minute), s.r, s.err); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		now := readLog(t, path)
		added := strings.TrimPrefix(now, before)
		if (added == "") != (s.wrote == nil) {
			t.Errorf("%s: wrote %q", s.name, added)
		}
		for _, w := range s.wrote {
			if !strings.Contains(added, w) {
				t.Errorf("%s: %q not in %q", s.name, w, added)
			}
		}
		for _, n := range s.not {
			if strings.Contains(added, n) {
				t.Errorf("%s: %q in %q", s.name, n, added)
			}
		}
		before = now
	}
}

// Found by the third independent review: a cycle that stops saves nothing,
// so on every run it reads and merges the same again, and the same entry was
// written each time; and a cycle that failed before gathering its notes, as
// with the share out of reach, was logged as the notes gone, and the next as
// the notes back. A failed cycle is written for its error, once, and for
// what it did that does not happen again; its notes are left as they were.
func TestAFailedCycleIsWrittenForWhatIsNew(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sync.log")
	l := cycleLog{path: path, limit: logLimit}
	at := time.Date(2026, 11, 30, 5, 0, 0, 0, time.UTC)
	note := reconcile.Report{Notes: []string{"C--a/memory/c.md: not published: it shrank"}}
	stopped := errors.New("reconcile: the cycle would change more files than allowed")
	away := errors.New(`remote: CreateFile \\server\ruki: The network path was not found.`)
	for i, step := range []struct {
		r   reconcile.Report
		err error
	}{
		{note, nil},
		{reconcile.Report{Read: 1, Merged: []string{"C--a/memory/a.md"}}, stopped},
		{reconcile.Report{Read: 1, Merged: []string{"C--a/memory/a.md"}}, stopped},
		{reconcile.Report{Read: 1, Merged: []string{"C--a/memory/a.md"}}, stopped},
		{reconcile.Report{}, away},
		{note, nil},
		{reconcile.Report{Published: 1}, away},
		// The same error, after publishing: what it published is new.
		{reconcile.Report{Published: 2}, away},
	} {
		if err := l.record(at.Add(time.Duration(i)*time.Minute), step.r, step.err); err != nil {
			t.Fatal(err)
		}
	}
	logged := readLog(t, path)
	for want, n := range map[string]int{
		"  error: " + stopped.Error(): 1,
		"  error: " + away.Error():    3,
		"published 2,":                1,
		"note: C--a/memory/c.md":      1,
		"notes: none now":             0,
		"  error: none now":           1,
		"published 1,":                1,
	} {
		if got := strings.Count(logged, want); got != n {
			t.Errorf("%q written %d times, want %d:\n%s", want, got, n, logged)
		}
	}
}

// The log is moved aside once it reaches its limit, so the two files stay
// under about twice it.
func TestTheLogIsKeptSmall(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sync.log")
	l := cycleLog{path: path, limit: 300}
	for i := range 40 {
		r := reconcile.Report{Published: 1, Written: []string{"C--a/memory/a.md"}}
		if err := l.record(time.Now(), r, nil); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	for _, p := range []string{path, path + ".1"} {
		info, err := os.Stat(p)
		if err != nil || info.Size() > 300+200 {
			t.Errorf("%s: %v, %v bytes", p, err, info)
		}
	}
}
