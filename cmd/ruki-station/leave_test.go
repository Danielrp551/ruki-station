package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// joinedPair lets the PC into the laptop's remote through the command line.
func joinedPair(t *testing.T, remote string) (laptop, pc machine, laptopID string) {
	t.Helper()
	laptop, pc = newMachine(t), newMachine(t)
	out, errOut, code := laptop.cli(t, "init", "--remote", remote)
	if code != 0 {
		t.Fatalf("init: %d %s", code, errOut)
	}
	laptopFP := field(t, out, `Fingerprint: (\S+)`)
	out, errOut, code = pc.cli(t, "request", "--remote", remote)
	if code != 0 {
		t.Fatalf("request: %d %s", code, errOut)
	}
	pcID, pcFP := field(t, out, `Machine:\s+(\S+)`), field(t, out, `Fingerprint: (\S+)`)
	if _, errOut, code := laptop.cli(t, "enroll", pcID, "--fingerprint", pcFP); code != 0 {
		t.Fatalf("enroll: %d %s", code, errOut)
	}
	if _, errOut, code := pc.cli(t, "join", "--fingerprint", laptopFP); code != 0 {
		t.Fatalf("join: %d %s", code, errOut)
	}
	out, _, _ = laptop.cli(t, "status")
	return laptop, pc, field(t, out, `Machine:\s+(\S+)`)
}

// The laptop is lost: from the command line, the PC leaves the remote taking
// it away and starts a new one, its memory as it was; the laptop's next
// cycle stops and says why.
func TestTheCommandLineTakesAMachineAway(t *testing.T) {
	laptop, pc, laptopID := joinedPair(t, t.TempDir())
	key := "C--src-acme-billing"
	if err := os.MkdirAll(filepath.Dir(laptop.memory(key, "notes.md")), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(laptop.memory(key, "notes.md"), []byte("---\nname: notes\n---\nA note.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, m := range []machine{laptop, pc} {
		if _, errOut, code := m.cli(t, "sync"); code != 0 {
			t.Fatalf("sync: %d %s", code, errOut)
		}
	}

	out, errOut, code := pc.cli(t, "leave", "--remove", laptopID, "--note", "laptop lost")
	if code != 0 {
		t.Fatalf("leave: %d %s", code, errOut)
	}
	for _, want := range []string{"This machine left the remote", "Taken away: " + laptopID, "ruki-station init --remote", "stops synchronizing where this one left"} {
		if !strings.Contains(out, want) {
			t.Errorf("leave says:\n%s\nwithout %q", out, want)
		}
	}
	if _, _, code := pc.cli(t, "status"); code == 0 {
		t.Error("status after leaving found a remote")
	}
	fresh := t.TempDir()
	if _, errOut, code := pc.cli(t, "init", "--remote", fresh); code != 0 {
		t.Fatalf("init after leaving: %d %s", code, errOut)
	}
	if _, errOut, code := pc.cli(t, "sync"); code != 0 {
		t.Fatalf("the PC's sync on the new remote: %d %s", code, errOut)
	}
	if data, err := os.ReadFile(pc.memory(key, "notes.md")); err != nil || string(data) != "---\nname: notes\n---\nA note.\n" {
		t.Errorf("the PC's memory = %q, %v", data, err)
	}
	if _, errOut, code := laptop.cli(t, "sync"); code != 1 || !strings.Contains(errOut, "took this machine away") {
		t.Errorf("the laptop's sync: %d %s", code, errOut)
	}
}

// A repeating sync stops on a remote left: nothing more happens there until
// a person moves the machine.
func TestARepeatingSyncStopsOnARemoteLeft(t *testing.T) {
	laptop, pc, laptopID := joinedPair(t, t.TempDir())
	if _, errOut, code := pc.cli(t, "leave", "--remove", laptopID); code != 0 {
		t.Fatalf("leave: %d %s", code, errOut)
	}
	_, errOut, code := laptop.cli(t, "sync", "--every", "10ms")
	if code != 1 || !strings.Contains(errOut, "took this machine away") || !strings.Contains(errOut, "a person must look") {
		t.Errorf("a repeating sync on a remote left: %d %s", code, errOut)
	}
}

// A leave that takes nobody away says the others go on there.
func TestALeaveTakingNobodySaysTheOthersGoOn(t *testing.T) {
	_, pc, _ := joinedPair(t, t.TempDir())
	out, errOut, code := pc.cli(t, "leave", "--note", "moving")
	if code != 0 || !strings.Contains(out, "The other machines go on synchronizing there") || strings.Contains(out, "stops synchronizing where this one left") {
		t.Errorf("leave: %d %s\n%s", code, errOut, out)
	}
}

// With nothing left to leave, leave says the machine is not set up.
func TestLeavingWithNothingToLeaveSaysSo(t *testing.T) {
	_, pc, laptopID := joinedPair(t, t.TempDir())
	if _, errOut, code := pc.cli(t, "leave", "--offline"); code != 0 {
		t.Fatalf("leave --offline: %d %s", code, errOut)
	}
	if _, errOut, code := pc.cli(t, "leave", "--remove", laptopID); code != 1 || !strings.Contains(errOut, "not set up") {
		t.Errorf("leaving with nothing left to leave: %d %s", code, errOut)
	}
}

// A machine that had left already names what its first leave did, not what
// is asked now.
func TestLeavingAgainSaysWhatTheFirstLeaveDid(t *testing.T) {
	a, b := "0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"
	for _, c := range []struct {
		named, taken []string
		want         string
	}{
		{nil, nil, ""},
		{[]string{a}, []string{a}, "Taken away: " + a + "."},
		{nil, []string{a}, "Taken away: " + a + "."},
		{[]string{b, a}, []string{a, b}, "Taken away: " + a + ", " + b + "."},
		{[]string{a}, nil, "It had left already, taking away none;"},
		{[]string{b}, []string{a}, "It had left already, taking away " + a + ";"},
	} {
		got := takenAway(c.named, c.taken)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("takenAway(%v, %v) = %q, want %q", c.named, c.taken, got, c.want)
		}
	}
}

func TestStatusMarksMembersThatLeftOrWereTakenAway(t *testing.T) {
	for _, c := range []struct {
		m    reconcile.MemberStatus
		want string
	}{
		{reconcile.MemberStatus{Machine: "m", Fingerprint: "F", Read: 3}, "  m  F  3 records read"},
		{reconcile.MemberStatus{Machine: "m", Fingerprint: "F", Read: 3, Self: true}, "  m  F  3 records published  (this machine)"},
		{reconcile.MemberStatus{Machine: "m", Fingerprint: "F", Read: 3, Left: true}, "  m  F  3 records read  (left for another remote)"},
		{reconcile.MemberStatus{Machine: "m", Fingerprint: "F", Read: 3, TakenAway: true}, "  m  F  3 records read  (taken away)"},
		{reconcile.MemberStatus{Machine: "m", Fingerprint: "F", Read: 3, Left: true, TakenAway: true}, "  m  F  3 records read  (taken away)"},
	} {
		if got := memberLine(c.m); got != c.want {
			t.Errorf("memberLine(%+v) = %q, want %q", c.m, got, c.want)
		}
	}
}

func TestLeaveUsageErrorsExitTwo(t *testing.T) {
	for _, args := range [][]string{
		{"leave", "extra"},
		{"leave", "--remove"},
		{"leave", "--note"},
		{"leave", "--offline=maybe"},
	} {
		m := newMachine(t)
		if _, _, code := m.cli(t, args...); code != 2 {
			t.Errorf("%v exited %d, want 2", args, code)
		}
	}
}
