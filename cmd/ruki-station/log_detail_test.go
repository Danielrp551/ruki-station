package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// A first synchronization's burst of paths leaves the summaries before it:
// the log says the first logListed paths of a list and how many more, and
// the detail log holds every path (design, step 13, 13c; found in real
// use: 73,000 "written" lines rotated every summary away).
func TestABurstOfPathsLeavesTheSummaries(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sync.log")
	l := cycleLog{path: path, limit: logLimit}
	at := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)
	for i := range 3 {
		if err := l.record(at.Add(time.Duration(i)*time.Minute), reconcile.Report{Published: i + 1}, nil); err != nil {
			t.Fatal(err)
		}
	}
	written := make([]string, 73000)
	for i := range written {
		written[i] = fmt.Sprintf("saya/clinics/folder-%03d/file-%05d.txt", i%400, i)
	}
	if err := l.record(at.Add(time.Hour), reconcile.Report{Read: 1, Written: written}, nil); err != nil {
		t.Fatal(err)
	}
	log := readLog(t, path)
	for i := range 3 {
		if want := fmt.Sprintf("published %d,", i+1); !strings.Contains(log, want) {
			t.Errorf("a summary before the burst is gone: %q", want)
		}
	}
	if n := strings.Count(log, "  written: "); n != logListed {
		t.Errorf("the log lists %d written paths, want %d", n, logListed)
	}
	if !strings.Contains(log, fmt.Sprintf("  and %d more written (every path in sync-detail.log)", 73000-logListed)) {
		t.Errorf("the log does not say how many more, and where:\n%s", tail(log, 400))
	}
	detail := readLog(t, l.detailPath())
	if n := strings.Count(detail, "  written: "); n != 73000 {
		t.Errorf("the detail log holds %d written paths, want every one", n)
	}
	if !strings.Contains(detail, "written 73000") || !strings.Contains(detail, written[72999]) {
		t.Error("the detail log does not hold the cycle's summary and its last path")
	}
	if _, err := os.Stat(path + ".1"); err == nil {
		t.Error("the burst moved the summary log aside")
	}
}

// The summary log keeps logKeep generations past its limit, the oldest
// dropped.
func TestTheLogKeepsItsGenerations(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sync.log")
	l := cycleLog{path: path, limit: 300}
	for i := range 80 {
		r := reconcile.Report{Published: i + 1, Written: []string{fmt.Sprintf("C--a/memory/%02d.md", i)}}
		if err := l.record(time.Now(), r, nil); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	for k := 1; k <= logKeep; k++ {
		info, err := os.Stat(fmt.Sprintf("%s.%d", path, k))
		if err != nil || info.Size() > 300+200 {
			t.Errorf("generation %d: %v, %v", k, err, info)
		}
	}
	if _, err := os.Stat(fmt.Sprintf("%s.%d", path, logKeep+1)); err == nil {
		t.Errorf("a generation past the %d kept", logKeep)
	}
	newest, oldest := readLog(t, path), readLog(t, fmt.Sprintf("%s.%d", path, logKeep))
	if !strings.Contains(newest, "published 80,") || strings.Contains(oldest, "published 80,") {
		t.Error("the generations are not in order, newest in the log itself")
	}
}

// Lists no longer than logListed are said whole in the log, and no detail
// log is made.
func TestShortListsMakeNoDetailLog(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sync.log")
	l := cycleLog{path: path, limit: logLimit}
	paths := make([]string, logListed)
	for i := range paths {
		paths[i] = fmt.Sprintf("a/%02d.md", i)
	}
	if err := l.record(time.Now(), reconcile.Report{Written: paths, Removed: paths[:3]}, nil); err != nil {
		t.Fatal(err)
	}
	log := readLog(t, path)
	if strings.Count(log, "  written: ") != logListed || strings.Count(log, "  removed: ") != 3 || strings.Contains(log, "more") {
		t.Errorf("short lists not said whole:\n%s", log)
	}
	if _, err := os.Stat(l.detailPath()); err == nil {
		t.Error("a detail log made for short lists")
	}
}

// tail returns the last n bytes of s.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
