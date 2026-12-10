package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// Tests of what a cycle and a command say (design, step 13, 13d).

// init and join say they mark the root: join said nothing was written there.
func TestInitAndJoinSayTheyMarkTheRoot(t *testing.T) {
	laptop, pc := newMachine(t), newMachine(t)
	work := t.TempDir()
	laptopRoot, pcRoot := laptop.root(t), pc.root(t)
	out, errs, code := laptop.cli(t, "workspace", "init", "--remote", work, "--root", laptopRoot)
	if code != 0 {
		t.Fatal(errs)
	}
	if !strings.Contains(out, "The root is marked as this machine's, in a file .ruki-root there.") {
		t.Errorf("init says:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(laptopRoot, ".ruki-root")); err != nil {
		t.Errorf("init did not mark the root: %v", err)
	}
	laptopFP, group := field(t, out, `Fingerprint: (\S+)`), field(t, out, `Group code:  (\S+)`)
	out, errs, code = pc.cli(t, "workspace", "request", "--remote", work, "--root", pcRoot)
	if code != 0 {
		t.Fatal(errs)
	}
	pcID, pcFP := field(t, out, `Machine:     (\S+)`), field(t, out, `Fingerprint: (\S+)`)
	if _, errs, code := laptop.cli(t, "workspace", "enroll", pcID, "--fingerprint", pcFP); code != 0 {
		t.Fatal(errs)
	}
	out, errs, code = pc.cli(t, "workspace", "join", "--fingerprint", laptopFP, "--group", group)
	if code != 0 {
		t.Fatal(errs)
	}
	if !strings.Contains(out, "The root is marked as this machine's, in a file .ruki-root there; nothing else is written there") ||
		strings.Contains(out, "Nothing is sent or written here") {
		t.Errorf("join says:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(pcRoot, ".ruki-root")); err != nil {
		t.Errorf("join did not mark the root: %v", err)
	}
}

// A join that leaves the root unmarked, as one holding another group's
// marker, says nothing is written there, not that it marked it.
func TestAJoinLeavingTheRootUnmarkedSaysSo(t *testing.T) {
	laptop, pc := newMachine(t), newMachine(t)
	work := t.TempDir()
	pcRoot := pc.root(t)
	out, errs, code := laptop.cli(t, "workspace", "init", "--remote", work, "--root", laptop.root(t))
	if code != 0 {
		t.Fatal(errs)
	}
	laptopFP, group := field(t, out, `Fingerprint: (\S+)`), field(t, out, `Group code:  (\S+)`)
	out, errs, code = pc.cli(t, "workspace", "request", "--remote", work, "--root", pcRoot)
	if code != 0 {
		t.Fatal(errs)
	}
	pcID, pcFP := field(t, out, `Machine:     (\S+)`), field(t, out, `Fingerprint: (\S+)`)
	if _, errs, code := laptop.cli(t, "workspace", "enroll", pcID, "--fingerprint", pcFP); code != 0 {
		t.Fatal(errs)
	}
	stray := `{"format":1,"group":"` + strings.Repeat("0", 64) + `","machine":"m","cycle":3}` + "\n"
	if err := os.WriteFile(filepath.Join(pcRoot, ".ruki-root"), []byte(stray), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code = pc.cli(t, "workspace", "join", "--fingerprint", laptopFP, "--group", group)
	if code != 1 || !strings.Contains(errs, "another group") || !strings.Contains(out, "Nothing is sent or written here") ||
		strings.Contains(out, "The root is marked") {
		t.Errorf("a join that left the root unmarked: %d %s\n%s", code, errs, out)
	}
}

// Copies are counted apart from merges and conflicts, a path kept whole
// said as such; memory's log line counts no copies.
func TestCopiesAreCountedApart(t *testing.T) {
	t.Parallel()
	r := reconcile.WorkspaceReport{Published: 4, Merged: []string{"m.md"}, Conflicts: []string{"m.md"},
		Kept: []string{"k.md"}, Copies: []string{"k.conflict-11111111.md"}, CopiesLater: []string{"l.conflict-22222222.md"}}
	path := filepath.Join(t.TempDir(), "sync.log")
	l := cycleLog{path: path, limit: logLimit}
	if err := l.recordEntry(time.Now(), loggedReport(r), nil); err != nil {
		t.Fatal(err)
	}
	log := readLog(t, path)
	for _, want := range []string{"merged 1, copies 2, conflicts 1", "  merged: m.md\n", "  kept whole: k.md\n",
		"  copy: k.conflict-11111111.md\n", "  copy not written here yet: l.conflict-22222222.md\n", "  conflict: m.md\n"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log lacks %q:\n%s", want, log)
		}
	}
	memory := filepath.Join(t.TempDir(), "sync.log")
	if err := (cycleLog{path: memory, limit: logLimit}).record(time.Now(), reconcile.Report{Merged: []string{"a.md"}}, nil); err != nil {
		t.Fatal(err)
	}
	if log := readLog(t, memory); !strings.Contains(log, "merged 1, copies 0, conflicts 0") {
		t.Errorf("memory's log:\n%s", log)
	}
	var out bytes.Buffer
	renderWorkspaceReport(workspaceCmd, &out, r, false)
	for _, want := range []string{"Files merged (1):\n  m.md\n", "Files kept whole, the other versions beside them as conflict copies (1):\n  k.md\n",
		"Conflict copies made, beside their files (1):\n  k.conflict-11111111.md\n",
		"Conflict copies published, not yet written here (each waits until it can be; a note says why) (1):\n  l.conflict-22222222.md\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the console lacks %q:\n%s", want, out.String())
		}
	}
	if !worked(reconcile.WorkspaceReport{Kept: []string{"k.md"}}) {
		t.Error("a cycle that kept a path whole was taken for one that did nothing")
	}
}

// More copies than a log lists are said in the plural, and the preview and
// its text say the paths it would keep whole (found by the independent
// review of step 13d: their notes no longer do).
func TestManyCopiesAndPathsKeptWholeAreSaid(t *testing.T) {
	t.Parallel()
	later := make([]string, logListed+2)
	for i := range later {
		later[i] = fmt.Sprintf("a%02d.conflict-11111111.md", i)
	}
	path := filepath.Join(t.TempDir(), "sync.log")
	if err := (cycleLog{path: path, limit: logLimit}).recordEntry(time.Now(), loggedReport(reconcile.WorkspaceReport{Published: 1, CopiesLater: later}), nil); err != nil {
		t.Fatal(err)
	}
	if log := readLog(t, path); !strings.Contains(log, "  and 2 more copies not written here yet (every path in sync-detail.log)\n") {
		t.Errorf("the log:\n%s", log)
	}
	plan := reconcile.WorkspacePlan{Report: reconcile.WorkspaceReport{Kept: []string{"n.bin"}, Copies: []string{"n.conflict-11111111.bin"}}}
	var out bytes.Buffer
	printPlan(&out, plan, false)
	if !strings.Contains(out.String(), "Files it would keep whole, the other versions beside them as conflict copies (1):\n  n.bin\n") {
		t.Errorf("the preview:\n%s", out.String())
	}
	file := filepath.Join(t.TempDir(), "preview.txt")
	if err := keepPlanText(file, plan); err != nil {
		t.Fatal(err)
	}
	if text := readLog(t, file); !strings.Contains(text, "\nFiles it would keep whole, the other versions beside them as conflict copies (1):\n  n.bin\n") {
		t.Errorf("the preview's text:\n%s", text)
	}
}
