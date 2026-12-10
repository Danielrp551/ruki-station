package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// root makes a workspace root for m, away from its program's folder.
func (m machine) root(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "src")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return root
}

// The whole of letting a machine into a workspace group through the
// command line, beside memory's group, as a person does it on two screens:
// the code of the group read on the enrolling machine's, typed on the other;
// a code mistyped refused; status on each; then a leave that takes the
// other machine away says that memory's group still has it.
func TestTheWorkspaceGroupThroughTheCommandLine(t *testing.T) {
	laptop, pc := newMachine(t), newMachine(t)
	memoryRemote, workRemote := t.TempDir(), t.TempDir()
	laptopRoot, pcRoot := laptop.root(t), pc.root(t)

	if _, errs, code := laptop.cli(t, "init", "--remote", memoryRemote); code != 0 {
		t.Fatalf("memory init: %d %s", code, errs)
	}
	if _, errs, code := laptop.cli(t, "workspace", "init", "--remote", memoryRemote, "--root", laptop.root(t)); code == 0 || !strings.Contains(errs, "remote of its own") {
		t.Errorf("a workspace group at memory's remote: %d %s", code, errs)
	}
	out, errs, code := laptop.cli(t, "workspace", "init", "--remote", workRemote, "--root", laptopRoot)
	if code != 0 {
		t.Fatalf("workspace init: %d %s", code, errs)
	}
	laptopFP := field(t, out, `Fingerprint: (\S+)`)
	code1 := field(t, out, `Group code:  (\S+)`)
	if !strings.Contains(out, "workspace request --remote "+workRemote+" --root") || !strings.Contains(out, "ruki-station workspace preview") {
		t.Errorf("init says:\n%s", out)
	}

	out, errs, code = pc.cli(t, "workspace", "request", "--remote", workRemote, "--root", pcRoot)
	if code != 0 {
		t.Fatalf("workspace request: %d %s", code, errs)
	}
	pcID, pcFP := field(t, out, `Machine:     (\S+)`), field(t, out, `Fingerprint: (\S+)`)
	if !strings.Contains(out, "ruki-station workspace enroll "+pcID+" --fingerprint "+pcFP) {
		t.Errorf("request says:\n%s", out)
	}
	if out, _, code := pc.cli(t, "workspace", "status"); code != 0 || !strings.Contains(out, "asked to join") || !strings.Contains(out, pcRoot) {
		t.Errorf("status before join: %d\n%s", code, out)
	}
	if out, _, _ := laptop.cli(t, "workspace", "enroll"); !strings.Contains(out, pcID) || !strings.Contains(out, "stays on the remote") {
		t.Errorf("enroll lists:\n%s", out)
	}
	out, errs, code = laptop.cli(t, "workspace", "enroll", pcID, "--fingerprint", pcFP)
	if code != 0 {
		t.Fatalf("workspace enroll: %d %s", code, errs)
	}
	if !strings.Contains(out, "join --fingerprint "+laptopFP+" --group "+code1) || !strings.Contains(out, "Group code:                  "+code1) {
		t.Errorf("enroll says:\n%s", out)
	}
	if _, errs, code := pc.cli(t, "workspace", "join", "--fingerprint", laptopFP, "--group", typo(code1)); code != 1 || !strings.Contains(errs, "Read the group code again") {
		t.Errorf("a join with a code mistyped: %d %s", code, errs)
	}
	if _, errs, code := pc.cli(t, "workspace", "join", "--fingerprint", laptopFP); code != 2 || !strings.Contains(errs, "--group") {
		t.Errorf("a join with no code: %d %s", code, errs)
	}
	// The PC's root holds a copy of the laptop's marker: the join stands,
	// the root is left unmarked, said, until marked with force.
	marker, err := os.ReadFile(filepath.Join(laptopRoot, ".ruki-root"))
	if err != nil {
		t.Fatalf("init left no marker: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pcRoot, ".ruki-root"), marker, 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code = pc.cli(t, "workspace", "join", "--fingerprint", laptopFP, "--group", code1)
	if code != 1 || !strings.Contains(out, "joined the workspace group") || !strings.Contains(errs, "a copy of that member's root") || !strings.Contains(errs, "workspace mark --force") {
		t.Fatalf("workspace join into a copy of the laptop's root: %d %s\n%s", code, errs, out)
	}
	if _, errs, code := pc.cli(t, "workspace", "mark"); code != 1 || !strings.Contains(errs, "a copy of that member's root") {
		t.Errorf("workspace mark: %d %s", code, errs)
	}
	if out, errs, code := pc.cli(t, "workspace", "mark", "--force"); code != 0 || !strings.Contains(out, "Marked with force, though") || !strings.Contains(out, "marked as this machine's") {
		t.Errorf("workspace mark --force: %d %s\n%s", code, errs, out)
	}
	if out, errs, code := pc.cli(t, "workspace", "mark"); code != 0 || !strings.Contains(out, "marked as this machine's") {
		t.Errorf("workspace mark once marked: %d %s\n%s", code, errs, out)
	}
	for _, m := range []machine{laptop, pc} {
		out, errs, code := m.cli(t, "workspace", "status")
		if code != 0 || !strings.Contains(out, "Group code:  "+code1) || strings.Count(out, "records") != 2 {
			t.Errorf("workspace status: %d %s\n%s", code, errs, out)
		}
	}
	// Memory's group is as it was: the PC never asked to join it.
	if out, _, code := laptop.cli(t, "status"); code != 0 || strings.Contains(out, pcID) {
		t.Errorf("memory's status: %d\n%s", code, out)
	}

	out, errs, code = laptop.cli(t, "workspace", "leave", "--remove", pcID, "--note", "lost")
	if code != 0 || !strings.Contains(out, "left the workspace group") || !strings.Contains(out, "Taken away: "+pcID) {
		t.Fatalf("workspace leave: %d %s\n%s", code, errs, out)
	}
	if strings.Contains(out, "memory group still has") {
		t.Errorf("a machine memory never had is said to be there:\n%s", out)
	}
	if _, errs, code := laptop.cli(t, "workspace", "status"); code != 1 || !strings.Contains(errs, "workspace init") {
		t.Errorf("status after leaving: %d %s", code, errs)
	}
	if _, _, code := laptop.cli(t, "status"); code != 0 {
		t.Error("memory's status after the workspace's leave failed")
	}
}

// A leave that takes a machine away from memory's group says that the
// workspace group still has it, and how to take it away there.
func TestALeaveSaysTheOtherGroupStillHasTheMachine(t *testing.T) {
	laptop, pc := newMachine(t), newMachine(t)
	memoryRemote, workRemote := t.TempDir(), t.TempDir()
	out, _, _ := laptop.cli(t, "init", "--remote", memoryRemote)
	laptopFP := field(t, out, `Fingerprint: (\S+)`)
	out, _, _ = laptop.cli(t, "workspace", "init", "--remote", workRemote, "--root", laptop.root(t))
	group := field(t, out, `Group code:  (\S+)`)
	out, _, _ = pc.cli(t, "request", "--remote", memoryRemote)
	pcID, pcFP := field(t, out, `Machine:     (\S+)`), field(t, out, `Fingerprint: (\S+)`)
	for _, step := range [][]string{
		{"enroll", pcID, "--fingerprint", pcFP},
		{"workspace", "enroll", pcID, "--fingerprint", pcFP},
	} {
		if step[0] == "workspace" {
			if _, errs, code := pc.cli(t, "workspace", "request", "--remote", workRemote, "--root", pc.root(t)); code != 0 {
				t.Fatal(errs)
			}
		}
		if _, errs, code := laptop.cli(t, step...); code != 0 {
			t.Fatalf("%v: %s", step, errs)
		}
	}
	if _, errs, code := pc.cli(t, "join", "--fingerprint", laptopFP); code != 0 {
		t.Fatal(errs)
	}
	if _, errs, code := pc.cli(t, "workspace", "join", "--fingerprint", laptopFP, "--group", group); code != 0 {
		t.Fatal(errs)
	}
	out, errs, code := laptop.cli(t, "leave", "--remove", pcID)
	if code != 0 {
		t.Fatalf("leave: %s", errs)
	}
	if !strings.Contains(out, "The workspace group still has "+pcID) || !strings.Contains(out, "ruki-station workspace leave --remove "+pcID) || !strings.Contains(out, "cuts it from every group") {
		t.Errorf("memory's leave says:\n%s", out)
	}
}

// An init at a root that holds another group's marker sets the group up,
// says how to reach it, and leaves the root unmarked, saying what to run.
func TestAWorkspaceInitAtARootMarkedForAnotherGroupSaysSo(t *testing.T) {
	laptop := newMachine(t)
	root := laptop.root(t)
	stray := `{"format":1,"group":"` + strings.Repeat("0", 64) + `","machine":"m","cycle":3}` + "\n"
	if err := os.WriteFile(filepath.Join(root, ".ruki-root"), []byte(stray), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code := laptop.cli(t, "workspace", "init", "--remote", t.TempDir(), "--root", root)
	if code != 1 || !strings.Contains(out, "Fingerprint:") || !strings.Contains(errs, "another group") || !strings.Contains(errs, "workspace mark --force") ||
		strings.Contains(out, "The root is marked") {
		t.Errorf("init at a root marked for another group: %d %s\n%s", code, errs, out)
	}
	if out, _, code := laptop.cli(t, "workspace", "status"); code != 0 || !strings.Contains(out, root) {
		t.Errorf("the group, set up all the same: %d\n%s", code, out)
	}
}

// The workspace noun with no verb, or an unknown one, shows its help.
func TestTheWorkspaceNounShowsItsHelp(t *testing.T) {
	m := newMachine(t)
	for _, args := range [][]string{{"workspace"}, {"workspace", "unknown"}} {
		if _, errs, code := m.cli(t, args...); code != 2 || !strings.Contains(errs, "ruki-station workspace join    --fingerprint") || !strings.Contains(errs, "approves exactly that list") {
			t.Errorf("%v: %d\n%s", args, code, errs)
		}
	}
	if _, errs, _ := m.cli(t); !strings.Contains(errs, "ruki-station workspace init") {
		t.Errorf("the program's help does not name the workspace group:\n%s", errs)
	}
}

// A first synchronization through the command line, on two machines: a
// preview of a folder before any group; on the laptop, a sync refused before
// an approval, the preview with its code and what it keeps out, a sync
// approved by another code refused, by its code done; the PC joins, its
// preview shows what it would write, and once approved its cycle writes it;
// status says each approval.
func TestAFirstSynchronizationThroughTheCommandLine(t *testing.T) {
	laptop, pc := newMachine(t), newMachine(t)
	workRemote := t.TempDir()
	laptopRoot, pcRoot := laptop.root(t), pc.root(t)
	for name, content := range map[string]string{"notes/plan.md": "the plan\n", "app/.env": "SECRET=1\n", "data/rows.csv": "a,b\n"} {
		full := filepath.Join(laptopRoot, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, errs, code := laptop.cli(t, "workspace", "preview", "--root", laptopRoot)
	if code != 0 || !strings.Contains(out, "To send: 2 versions") || !strings.Contains(out, "Every secret kept out (1):\n  app/.env") || !strings.Contains(out, "Nothing can be approved before workspace init") {
		t.Fatalf("a preview before any group: %d %s\n%s", code, errs, out)
	}
	out, errs, code = laptop.cli(t, "workspace", "init", "--remote", workRemote, "--root", laptopRoot)
	if code != 0 {
		t.Fatalf("workspace init: %d %s", code, errs)
	}
	laptopFP, group := field(t, out, `Fingerprint: (\S+)`), field(t, out, `Group code:  (\S+)`)
	if _, errs, code := laptop.cli(t, "workspace", "sync"); code != 1 || !strings.Contains(errs, "approve a preview") || !strings.Contains(errs, "workspace sync --approve <code>") {
		t.Errorf("a sync before an approval: %d %s", code, errs)
	}
	out, errs, code = laptop.cli(t, "workspace", "preview")
	if code != 0 || !strings.Contains(out, "To send: 2 versions") || !strings.Contains(out, "app/.env") {
		t.Fatalf("the laptop's preview: %d %s\n%s", code, errs, out)
	}
	approve := field(t, out, `workspace sync --approve (\S+)`)
	if out, errs, code := laptop.cli(t, "workspace", "sync", "--approve", "0000-0000"); code != 1 || !strings.Contains(errs, "not the code") || strings.Contains(out, "Versions published") {
		t.Errorf("a sync approved by another code: %d %s\n%s", code, errs, out)
	}
	if _, errs, code := laptop.cli(t, "workspace", "sync", "--every", "1m", "--let-send"); code != 2 || !strings.Contains(errs, "usage") {
		t.Errorf("a loop with a let: %d %s", code, errs)
	}
	out, errs, code = laptop.cli(t, "workspace", "sync", "--approve", approve)
	if code != 0 || !strings.Contains(out, "Versions published: 2, 2 of them as approved") {
		t.Fatalf("the approved sync: %d %s\n%s", code, errs, out)
	}
	if out, _, _ := laptop.cli(t, "workspace", "status"); !strings.Contains(out, "Approval: "+approve) || !strings.Contains(out, "0 of the versions it named still to send") {
		t.Errorf("the laptop's status:\n%s", out)
	}

	out, _, _ = pc.cli(t, "workspace", "request", "--remote", workRemote, "--root", pcRoot)
	pcID, pcFP := field(t, out, `Machine:     (\S+)`), field(t, out, `Fingerprint: (\S+)`)
	if _, errs, code := laptop.cli(t, "workspace", "enroll", pcID, "--fingerprint", pcFP); code != 0 {
		t.Fatalf("enroll: %d %s", code, errs)
	}
	if out, errs, code := pc.cli(t, "workspace", "join", "--fingerprint", laptopFP, "--group", group); code != 0 || !strings.Contains(out, "workspace preview") {
		t.Fatalf("join: %d %s\n%s", code, errs, out)
	}
	if out, _, _ := pc.cli(t, "workspace", "status"); !strings.Contains(out, "Approval: none") {
		t.Errorf("the PC's status before its approval:\n%s", out)
	}
	out, errs, code = pc.cli(t, "workspace", "preview")
	if code != 0 || !strings.Contains(out, "To write here: 2 new files") || !strings.Contains(out, "To send: 0 versions") {
		t.Fatalf("the PC's preview: %d %s\n%s", code, errs, out)
	}
	out, errs, code = pc.cli(t, "workspace", "sync", "--approve", field(t, out, `workspace sync --approve (\S+)`))
	if code != 0 || !strings.Contains(out, "Files written (2)") {
		t.Fatalf("the PC's approved sync: %d %s\n%s", code, errs, out)
	}
	if got, err := os.ReadFile(filepath.Join(pcRoot, "notes", "plan.md")); err != nil || string(got) != "the plan\n" {
		t.Errorf("the PC holds %q: %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(pcRoot, "app", ".env")); err == nil {
		t.Error("the secret kept out reached the PC")
	}
	// The task's run logs what it did, and gives way to nothing here.
	logFile := filepath.Join(t.TempDir(), "sync.log")
	if err := os.WriteFile(filepath.Join(laptopRoot, "notes", "more.md"), []byte("more\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errs, code := laptop.cli(t, "workspace", "sync", "--unattended", "--log", logFile); code != 0 {
		t.Errorf("the task's run: %d %s", code, errs)
	}
	if got, err := os.ReadFile(logFile); err != nil || !strings.Contains(string(got), "published 1") {
		t.Errorf("the log: %q, %v", got, err)
	}
}

// A preview names the files of each kind a person looks at before they go
// for good, counts only what is new to store, and tells what never goes from
// what goes later.
func TestAPreviewNamesWhatAPersonLooksAt(t *testing.T) {
	t.Parallel()
	plan := reconcile.WorkspacePlan{
		Send: []reconcile.PlannedVersion{
			{Path: "tools/setup.exe", Kind: "new", Size: 1000, Zone: 3},
			{Path: "app/data.db", Kind: "new", Size: 2000},
			{Path: "to/a.md", Kind: "moved", Size: 500, Stored: true},
			{Path: "a.md", Kind: "moved away"},
		},
		Problems: []string{"jn: is a link or a junction, which is never followed"},
		Unknown:  []string{"jn/", "locked.xlsx"},
	}
	var out strings.Builder
	printPlan(&out, plan, false)
	got := out.String()
	for _, want := range []string{
		"To send: 4 versions, 2.9 KiB of new contents in 2 objects",
		"Files that run (programs, scripts) (1):\n  tools/setup.exe",
		"Files downloaded from the internet (a Mark of the Web, kept on every machine) (1):\n  tools/setup.exe",
		"Files a program likely keeps rewriting (databases, logs): each change is a version kept for good (1):\n  app/data.db",
		"Not taken as they are, never sent (1):\n  jn: is a link",
		"Not read now: they go later, through the caps, not as approved (1):\n  locked.xlsx",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the preview lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "  jn/") {
		t.Errorf("a junction said as going later:\n%s", got)
	}
}

// --every is the task's: it runs unattended, and takes neither a let nor an
// approval.
func TestEveryIsTheTasks(t *testing.T) {
	t.Parallel()
	a, ok := parseSync(workspaceCmd, []string{"--every", "5m", "--log", "x.log"}, io.Discard)
	if !ok || !a.o.Unattended || a.every != 5*time.Minute || a.logPath != "x.log" {
		t.Errorf("--every 5m: %+v, %v", a, ok)
	}
	for _, args := range [][]string{{"--every", "5m", "--let-in"}, {"--every", "5m", "--approve", "AAAA-BBBB"}, {"--unattended", "--let-go"}, {"--max-edits", "-1"}, {"extra"}} {
		if _, ok := parseSync(workspaceCmd, args, io.Discard); ok {
			t.Errorf("%q taken", args)
		}
	}
	if a, ok := parseSync(workspaceCmd, []string{"--approve", "AAAA-BBBB", "--let-send"}, io.Discard); !ok || a.o.Unattended || !a.o.LetSend {
		t.Errorf("a person's run: %+v, %v", a, ok)
	}
}

// An approval given stands though its cycle fails, and says so.
func TestAnApprovalStandsThoughItsCycleFails(t *testing.T) {
	m := newMachine(t)
	root := m.root(t)
	if err := os.WriteFile(filepath.Join(root, "a.md"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errs, code := m.cli(t, "workspace", "init", "--remote", t.TempDir(), "--root", root); code != 0 {
		t.Fatalf("init: %d %s", code, errs)
	}
	out, _, _ := m.cli(t, "workspace", "preview")
	code := field(t, out, `workspace sync --approve (\S+)`)
	// A rule the program does not take, after the preview: the cycle stops.
	if err := os.WriteFile(filepath.Join(root, ".rukiignore"), []byte("!x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errs, rc := m.cli(t, "workspace", "sync", "--approve", code); rc != 1 || !strings.Contains(errs, "The approval of "+code+" stands") {
		t.Errorf("an approval whose cycle failed: %d %s", rc, errs)
	}
}
