package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	if !strings.Contains(out, "workspace request --remote "+workRemote+" --root") || !strings.Contains(out, "Nothing is synchronized yet") {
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
	if !strings.Contains(out, "The workspace group still has "+pcID) || !strings.Contains(out, "ruki-station workspace leave --remove "+pcID) || !strings.Contains(out, "cuts it from both groups") {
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
	if code != 1 || !strings.Contains(out, "Fingerprint:") || !strings.Contains(errs, "another group") || !strings.Contains(errs, "workspace mark --force") {
		t.Errorf("init at a root marked for another group: %d %s\n%s", code, errs, out)
	}
	if out, _, code := laptop.cli(t, "workspace", "status"); code != 0 || !strings.Contains(out, root) {
		t.Errorf("the group, set up all the same: %d\n%s", code, out)
	}
}

// The workspace noun with no verb, or an unknown one, shows its help.
func TestTheWorkspaceNounShowsItsHelp(t *testing.T) {
	m := newMachine(t)
	for _, args := range [][]string{{"workspace"}, {"workspace", "sync"}} {
		if _, errs, code := m.cli(t, args...); code != 2 || !strings.Contains(errs, "ruki-station workspace join    --fingerprint") || !strings.Contains(errs, "Nothing is synchronized yet") {
			t.Errorf("%v: %d\n%s", args, code, errs)
		}
	}
	if _, errs, _ := m.cli(t); !strings.Contains(errs, "ruki-station workspace init") {
		t.Errorf("the program's help does not name the workspace group:\n%s", errs)
	}
}
