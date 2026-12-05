package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Found by the independent review of step 8b, fixed since: The workspace group's leave and status pass on the
// station's messages as they are, and these name memory's verbs: "leave
// --offline" when the remote is out of reach, "run leave again" when a leave
// stopped midway. A person who types what they read runs memory's leave,
// and the machine leaves the memory group the scheduled task synchronizes.
// The help invites the case: the workspace is to be set up only on a remote
// that can be thrown away.
func TestWorkspaceMessagesNameTheWorkspacesCommands(t *testing.T) {
	laptop := newMachine(t)
	memoryRemote := t.TempDir()
	workRemote := filepath.Join(t.TempDir(), "w1")
	if err := os.Mkdir(workRemote, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, errs, code := laptop.cli(t, "init", "--remote", memoryRemote); code != 0 {
		t.Fatal(errs)
	}
	if _, errs, code := laptop.cli(t, "workspace", "init", "--remote", workRemote, "--root", laptop.root(t)); code != 0 {
		t.Fatal(errs)
	}

	// The workspace's remote, a throwaway one, is thrown away.
	if err := os.RemoveAll(workRemote); err != nil {
		t.Fatal(err)
	}
	_, errs, code := laptop.cli(t, "workspace", "leave")
	if code == 0 {
		t.Fatal("a leave of a remote gone succeeded")
	}
	if strings.Contains(errs, "leave --offline") && !strings.Contains(errs, "workspace leave --offline") {
		t.Errorf("workspace leave says:\n%s", errs)
		// What it says, typed as read:
		if _, errs, code := laptop.cli(t, "leave", "--offline"); code == 0 {
			t.Logf("  and `ruki-station leave --offline` succeeded")
		} else {
			t.Logf("  `ruki-station leave --offline`: %s", errs)
		}
		if _, errs, code := laptop.cli(t, "status"); code != 0 {
			t.Logf("  memory's group is gone from this machine: status says %s", errs)
		}
	}

	// A workspace leave stopped midway: its mark is left in the workspace
	// folder, as moveAside leaves it when a rename fails.
	other := newMachine(t)
	if _, errs, code := other.cli(t, "init", "--remote", t.TempDir()); code != 0 {
		t.Fatal(errs)
	}
	if _, errs, code := other.cli(t, "workspace", "init", "--remote", t.TempDir(), "--root", other.root(t)); code != 0 {
		t.Fatal(errs)
	}
	mark, err := json.Marshal(map[string]string{"dir": filepath.Join(other.ruki, "workspace", "left", "20261205T120000Z")})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other.ruki, "workspace", "leaving.json"), mark, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"workspace", "status"}, {"workspace", "init", "--remote", t.TempDir(), "--root", other.root(t)}} {
		_, errs, _ := other.cli(t, args...)
		if strings.Contains(errs, "run leave again") {
			t.Errorf("%v says:\n%s", args, errs)
		}
	}
}

// Found by the independent review of step 8b, fixed since: Once every other machine left the workspace group, a
// member's workspace enroll answers with reconcile's text, which names
// memory's commands outright: "move it too (ruki-station leave, then
// request the remote they use now)".
func TestAWorkspaceEnrollAfterTheOthersLeftNamesTheWorkspacesLeave(t *testing.T) {
	laptop, pc := newMachine(t), newMachine(t)
	work := t.TempDir()
	out, errs, code := laptop.cli(t, "workspace", "init", "--remote", work, "--root", laptop.root(t))
	if code != 0 {
		t.Fatal(errs)
	}
	laptopFP, group := field(t, out, `Fingerprint: (\S+)`), field(t, out, `Group code:  (\S+)`)
	out, errs, code = pc.cli(t, "workspace", "request", "--remote", work, "--root", pc.root(t))
	if code != 0 {
		t.Fatal(errs)
	}
	pcID, pcFP := field(t, out, `Machine:     (\S+)`), field(t, out, `Fingerprint: (\S+)`)
	if _, errs, code := laptop.cli(t, "workspace", "enroll", pcID, "--fingerprint", pcFP); code != 0 {
		t.Fatal(errs)
	}
	if _, errs, code := pc.cli(t, "workspace", "join", "--fingerprint", laptopFP, "--group", group); code != 0 {
		t.Fatal(errs)
	}
	if _, errs, code := pc.cli(t, "workspace", "leave"); code != 0 {
		t.Fatal(errs)
	}
	_, errs, code = laptop.cli(t, "workspace", "enroll", pcID, "--fingerprint", pcFP)
	if code == 0 {
		t.Fatal("an enroll into a group every other machine left succeeded")
	}
	if strings.Contains(errs, "ruki-station leave") {
		t.Errorf("workspace enroll says:\n%s", errs)
	}
}

// Found by the independent review of step 8b, fixed since: A leave that took two machines away prints, for the other
// group, one leave per machine. A leave is this machine's last there: the
// first line typed takes one machine away and leaves; the second finds the
// machine set up no more, and the other machine stays a member there.
func TestALeaveTakingSeveralAwayNamesOneLeaveForTheOtherGroup(t *testing.T) {
	laptop, pc, third := newMachine(t), newMachine(t), newMachine(t)
	memoryRemote, workRemote := t.TempDir(), t.TempDir()
	out, errs, code := laptop.cli(t, "init", "--remote", memoryRemote)
	if code != 0 {
		t.Fatal(errs)
	}
	laptopFP := field(t, out, `Fingerprint: (\S+)`)
	out, errs, code = laptop.cli(t, "workspace", "init", "--remote", workRemote, "--root", laptop.root(t))
	if code != 0 {
		t.Fatal(errs)
	}
	group := field(t, out, `Group code:  (\S+)`)
	var ids []string
	for _, m := range []machine{pc, third} {
		out, errs, code := m.cli(t, "request", "--remote", memoryRemote)
		if code != 0 {
			t.Fatal(errs)
		}
		id, fp := field(t, out, `Machine:     (\S+)`), field(t, out, `Fingerprint: (\S+)`)
		ids = append(ids, id)
		steps := []struct {
			on   machine
			args []string
		}{
			{laptop, []string{"enroll", id, "--fingerprint", fp}},
			{m, []string{"join", "--fingerprint", laptopFP}},
			{m, []string{"workspace", "request", "--remote", workRemote, "--root", m.root(t)}},
			{laptop, []string{"workspace", "enroll", id, "--fingerprint", fp}},
			{m, []string{"workspace", "join", "--fingerprint", laptopFP, "--group", group}},
		}
		for _, s := range steps {
			if _, errs, code := s.on.cli(t, s.args...); code != 0 {
				t.Fatalf("%v: %s", s.args, errs)
			}
		}
	}
	out, errs, code = laptop.cli(t, "workspace", "leave", "--remove", ids[0], "--remove", ids[1])
	if code != 0 {
		t.Fatalf("workspace leave: %s", errs)
	}
	var lines [][]string
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 2 && f[0] == "ruki-station" && f[1] == "leave" {
			lines = append(lines, f[1:])
		}
	}
	if len(lines) != 1 {
		t.Errorf("the memory group's leave is said as %d commands:\n%s", len(lines), out)
		for _, args := range lines {
			_, errs, code := laptop.cli(t, args...)
			t.Logf("  typed %v: exit %d %s", args, code, strings.TrimSpace(errs))
		}
	}
}
