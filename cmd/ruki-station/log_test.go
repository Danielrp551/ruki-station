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

// Found by the PC's session: written once, an error said by every cycle for
// hours read the same as one said by a single cycle. When an error or the
// notes are no longer said, the log says how many cycles in a row said them,
// from when to when. A failed cycle does not say the notes, so it is not
// counted for them.
func TestTheLogSaysHowLongSomethingWasSaid(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sync.log")
	l := cycleLog{path: path, limit: logLimit}
	at := time.Date(2026, 11, 30, 5, 0, 0, 0, time.UTC)
	away := errors.New("the remote cannot be read now")
	full := errors.New("too many changes")
	odd := errors.New("an odd error")
	note := reconcile.Report{Notes: []string{"C--a/memory/c.md: not published"}}
	other := reconcile.Report{Notes: []string{"C--a/memory/d.md: not published"}}
	steps := []struct {
		r     reconcile.Report
		err   error
		wrote []string
		not   []string
	}{
		{err: away, wrote: []string{"  error: " + away.Error()}, not: []string{"before was said"}},
		{err: away},
		{err: away},
		{wrote: []string{"  error: none now\n  (the error before was said by 3 cycles, from 2026-11-30 05:00:00 to 2026-11-30 05:02:00)\n"}},
		{err: odd, wrote: []string{"  error: " + odd.Error()}},
		// Said by one cycle only: nothing more to say about it.
		{err: full, wrote: []string{"  error: " + full.Error()}, not: []string{"before was said"}},
		{err: full},
		{err: away, wrote: []string{"  error: " + away.Error() + "\n  (the error before was said by 2 cycles, from 2026-11-30 05:05:00 to 2026-11-30 05:06:00)\n"}},
		// The error before was said by one cycle only, and there were no notes.
		{r: note, wrote: []string{"  note: C--a/memory/c.md", "  error: none now\n"}, not: []string{"before w"}},
		{r: note},
		// A failed cycle leaves the notes as they were and is not counted.
		{err: away, wrote: []string{"  error: " + away.Error()}},
		{r: note, wrote: []string{"  error: none now\n"}},
		{r: other, wrote: []string{"  note: C--a/memory/d.md: not published\n  (the notes before were said by 3 cycles, from 2026-11-30 05:08:00 to 2026-11-30 05:11:00)\n"}},
		{wrote: []string{"  notes: none now\n"}, not: []string{"(the notes before"}},
		{err: away, wrote: []string{"  error: " + away.Error()}},
		{err: away},
		// The same error, from a cycle that published first: written again,
		// as what it published is new, and it is still said.
		{r: reconcile.Report{Published: 1}, err: away, wrote: []string{"published 1", "  error: " + away.Error()}, not: []string{"before w"}},
		{wrote: []string{"  error: none now\n  (the error before was said by 3 cycles, from 2026-11-30 05:14:00 to 2026-11-30 05:16:00)\n"}},
	}
	logged := ""
	for i, s := range steps {
		if err := l.record(at.Add(time.Duration(i)*time.Minute), s.r, s.err); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		now := readLog(t, path)
		added := strings.TrimPrefix(now, logged)
		if (added == "") != (s.wrote == nil) {
			t.Errorf("step %d wrote %q", i, added)
		}
		for _, w := range s.wrote {
			if !strings.Contains(added, w) {
				t.Errorf("step %d: %q not in %q", i, w, added)
			}
		}
		for _, n := range s.not {
			if strings.Contains(added, n) {
				t.Errorf("step %d: %q in %q", i, n, added)
			}
		}
		logged = now
	}
}

// A cycle with nothing wrong writes nothing, the record of what was said
// included; one that says the same error again rewrites only that record.
func TestAQuietCycleWritesNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "sync.log")
	l := cycleLog{path: path, limit: logLimit}
	at := time.Date(2026, 11, 30, 5, 0, 0, 0, time.UTC)
	for i := range 3 {
		if err := l.record(at.Add(time.Duration(i)*time.Minute), reconcile.Report{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("quiet cycles wrote %v (%v)", entries, err)
	}
	away := errors.New("the remote cannot be read now")
	for i := range 2 {
		if err := l.record(at.Add(time.Duration(10+i)*time.Minute), reconcile.Report{}, away); err != nil {
			t.Fatal(err)
		}
	}
	if last := readLog(t, path+".last"); !strings.Contains(last, "\n2 2026-11-30T05:10:00Z 2026-11-30T05:11:00Z\n") {
		t.Errorf("the record of what was said holds %q", last)
	}
	if err := l.record(at.Add(20*time.Minute), reconcile.Report{}, nil); err != nil {
		t.Fatal(err)
	}
	logged, last := readLog(t, path), readLog(t, path+".last")
	if last != "\n\n0\n0\n" {
		t.Errorf("with nothing said, the record holds %q, want no digest and no count", last)
	}
	// The same content written again would read the same: the file itself
	// must be the same one. On Windows, os.SameFile reads the file's id only
	// when first asked, so it is asked at once, before any cycle.
	kept, err := os.Stat(path + ".last")
	if err != nil || !os.SameFile(kept, kept) {
		t.Fatal(err)
	}
	for i := range 3 {
		if err := l.record(at.Add(time.Duration(30+i)*time.Minute), reconcile.Report{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	now, err := os.Stat(path + ".last")
	if err != nil || !os.SameFile(kept, now) {
		t.Errorf("quiet cycles after an error wrote the record again (%v)", err)
	}
	if readLog(t, path) != logged {
		t.Errorf("quiet cycles after an error wrote to the log")
	}
}

// A record written before counts, two digests, is read: what it says is not
// said again, and how long it was said is not known, so not said.
// The same holds for a record saved by hand with CRLF line endings.
func TestARecordWithoutCountsIsRead(t *testing.T) {
	t.Parallel()
	for _, eol := range []string{"\n", "\r\n"} {
		path := filepath.Join(t.TempDir(), "sync.log")
		l := cycleLog{path: path, limit: logLimit}
		away := errors.New("the remote cannot be read now")
		if err := os.WriteFile(path+".last", []byte(eol+digest(away.Error())+eol), 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Date(2026, 11, 30, 5, 0, 0, 0, time.UTC)
		if err := l.record(at, reconcile.Report{}, away); err != nil {
			t.Fatal(err)
		}
		if logged := readLog(t, path); logged != "" {
			t.Errorf("%q: the same error after an old record was written again: %q", eol, logged)
		}
		if err := l.record(at.Add(time.Minute), reconcile.Report{}, nil); err != nil {
			t.Fatal(err)
		}
		if logged := readLog(t, path); !strings.Contains(logged, "  error: none now\n") || strings.Contains(logged, "before was said") {
			t.Errorf("%q: after an old record, the error gone was written %q", eol, logged)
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
