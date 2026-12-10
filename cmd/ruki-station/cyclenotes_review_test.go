package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// Tests for what the independent review of step 13c found.

const ended = "a cycle that began at 2026-12-07 20:47:59 did not end"

// A failed cycle says its notes on itself: the cycle after a power cut that
// fails on a network not up yet says the cut. One with none does not take
// them for gone, so the cycle after it does not say them again.
func TestAFailedCycleSaysItsOwnNotes(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sync.log")
	l := cycleLog{path: path, limit: logLimit}
	at := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	held := "3 files the group keeps are held here by the rules or markers"
	away := errors.New("the network path was not found")
	steps := []struct {
		notes []string
		err   error
	}{{[]string{held}, nil}, {nil, away}, {[]string{held}, nil}, {[]string{ended, held}, away}}
	for i, s := range steps {
		if err := l.recordEntry(at.Add(time.Duration(i)*5*time.Minute), logEntry{cycleNotes: s.notes}, s.err); err != nil {
			t.Fatal(err)
		}
	}
	log := readLog(t, path)
	if n := strings.Count(log, "  note: "+held+"\n"); n != 2 {
		t.Errorf("the steady note said %d times, want twice (first, and with the failed cycle's own):\n%s", n, log)
	}
	if strings.Contains(log, "notes on the cycle: none now") {
		t.Errorf("a failed cycle with no notes on itself took them for gone:\n%s", log)
	}
	if !strings.Contains(log, "  note: "+ended+"\n") {
		t.Errorf("a failed cycle did not say the cycle before it did not end:\n%s", log)
	}
}

// The notes on the cycle are counted apart: one that changes each cycle
// does not write the notes on paths again.
func TestTheCyclesNotesAreCountedApart(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sync.log")
	l := cycleLog{path: path, limit: logLimit}
	var paths []string
	for i := range 50 {
		paths = append(paths, fmt.Sprintf("a/%03d.md: it could not be written here", i))
	}
	at := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	for i := range 3 {
		e := logEntry{Report: reconcile.Report{Notes: paths}, cycleNotes: []string{fmt.Sprintf("%d objects not taken or given now", i+1)}}
		if err := l.recordEntry(at.Add(time.Duration(i)*5*time.Minute), e, nil); err != nil {
			t.Fatal(err)
		}
	}
	log := readLog(t, path)
	if n := strings.Count(log, "  note: a/000.md"); n != 1 {
		t.Errorf("the notes on paths written %d times, want once", n)
	}
	if n := strings.Count(log, "objects not taken or given now"); n != 3 {
		t.Errorf("the notes on the cycle written %d times, want each", n)
	}
}

// A log that cannot be moved aside keeps its entries, and says so.
func TestALogNotMovedAsideKeepsItsEntries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "sync.log")
	if err := os.WriteFile(fmt.Sprintf("%s.%d", path, logKeep-1), []byte("older\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A folder, not empty, where the oldest generation kept is to move: no
	// system renames a file over it, and it is never moved itself.
	if err := os.MkdirAll(filepath.Join(fmt.Sprintf("%s.%d", path, logKeep), "in"), 0o700); err != nil {
		t.Fatal(err)
	}
	l := cycleLog{path: path, limit: 10}
	at := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	for i := range 3 {
		if err := l.record(at.Add(time.Duration(i)*time.Minute), reconcile.Report{Published: i + 1}, nil); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	log := readLog(t, path)
	for i := range 3 {
		if !strings.Contains(log, fmt.Sprintf("published %d,", i+1)) {
			t.Errorf("entry %d lost:\n%s", i+1, log)
		}
	}
	if !strings.Contains(log, "(this log was not moved aside at its limit, tried again next time:") {
		t.Errorf("not said:\n%s", log)
	}
}

// A detail log that cannot be written leaves the summary, which says so.
func TestADetailLogNotWrittenLeavesTheSummary(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sync.log")
	l := cycleLog{path: path, limit: logLimit}
	if err := os.MkdirAll(l.detailPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	written := make([]string, logListed+5)
	for i := range written {
		written[i] = fmt.Sprintf("a/%02d.md", i)
	}
	if err := l.record(time.Now(), reconcile.Report{Written: written}, nil); err != nil {
		t.Fatal(err)
	}
	if log := readLog(t, path); !strings.Contains(log, "  and 5 more written (the detail log could not be written: ") {
		t.Errorf("the summary does not say the detail log was not written:\n%s", log)
	}
}

// The detail log keeps logDetailKeep generations past its own limit.
func TestTheDetailLogKeepsItsGeneration(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sync.log")
	l := cycleLog{path: path, limit: logLimit, detailLimit: 200}
	written := make([]string, logListed+1)
	for i := range written {
		written[i] = fmt.Sprintf("a/%02d.md", i)
	}
	for i := range 4 {
		if err := l.record(time.Now(), reconcile.Report{Published: i + 1, Written: written}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(l.detailPath() + ".1"); err != nil {
		t.Errorf("the detail log was not moved aside: %v", err)
	}
	if _, err := os.Stat(fmt.Sprintf("%s.%d", l.detailPath(), logDetailKeep+1)); err == nil {
		t.Errorf("a detail generation past the %d kept", logDetailKeep)
	}
	if _, err := os.Stat(path + ".1"); err == nil {
		t.Error("the summary log was moved aside with the detail log's limit")
	}
}

// Memory's notes are sorted before the log takes them: gathered from a map,
// the same notes in another order are not new.
func TestMemorysNotesAreSorted(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sync.log")
	l := cycleLog{path: path, limit: logLimit}
	at := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	if err := l.record(at, reconcile.Report{Notes: []string{"b.md: refused", "a.md: refused"}}, nil); err != nil {
		t.Fatal(err)
	}
	before := readLog(t, path)
	if a, b := strings.Index(before, "note: a.md"), strings.Index(before, "note: b.md"); a < 0 || b < a {
		t.Errorf("the notes not in order:\n%s", before)
	}
	if err := l.record(at.Add(5*time.Minute), reconcile.Report{Notes: []string{"a.md: refused", "b.md: refused"}}, nil); err != nil {
		t.Fatal(err)
	}
	if after := readLog(t, path); after != before {
		t.Errorf("the same notes in another order were written again:\n%s", after)
	}
}

// A workspace cycle's notes on itself are said on the console, by the
// preview and in its text, without --verbose.
func TestTheCyclesNotesAreSaidEverywhere(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	renderWorkspaceReport(workspaceCmd, &out, reconcile.WorkspaceReport{CycleNotes: []string{ended}}, false)
	if !strings.Contains(out.String(), ended) {
		t.Errorf("the console does not say it:\n%s", out.String())
	}
	plan := reconcile.WorkspacePlan{Report: reconcile.WorkspaceReport{CycleNotes: []string{ended}, Notes: []string{"a.md: refused"}}}
	out.Reset()
	printPlan(&out, plan, false)
	if !strings.Contains(out.String(), "  note: "+ended+"\n") {
		t.Errorf("the preview does not say it:\n%s", out.String())
	}
	file := filepath.Join(t.TempDir(), "preview.txt")
	if err := keepPlanText(file, plan); err != nil {
		t.Fatal(err)
	}
	if text := readLog(t, file); !strings.Contains(text, "\nNotes (2):\n  "+ended+"\n  a.md: refused\n") {
		t.Errorf("the preview's text does not say it first:\n%s", text)
	}
}
