package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// machine is one machine as the command line sees it: its program folder
// and its user folder, with a default Claude Code profile.
type machine struct{ ruki, home string }

func newMachine(t *testing.T) machine {
	t.Helper()
	m := machine{ruki: filepath.Join(t.TempDir(), "ruki"), home: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(m.home, ".claude", "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.home, ".claude", "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	return m
}

// cli runs the program as m, as a person at m would.
func (m machine) cli(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	t.Setenv("RUKI_STATION_HOME", m.ruki)
	t.Setenv("USERPROFILE", m.home)
	t.Setenv("HOME", m.home)
	// The launchers' folder is under it: never this machine's own.
	t.Setenv("LOCALAPPDATA", filepath.Join(m.home, "AppData", "Local"))
	var out, errb bytes.Buffer
	code = run(args, &out, &errb)
	return out.String(), errb.String(), code
}

func (m machine) memory(key, name string) string {
	return filepath.Join(m.home, ".claude", "projects", key, "memory", name)
}

// typo returns fp with its first group mistyped, as a person might.
func typo(fp string) string {
	if strings.HasPrefix(fp, "ZZZZ") {
		return "YYYY" + fp[4:]
	}
	return "ZZZZ" + fp[4:]
}

func field(t *testing.T, text, pattern string) string {
	t.Helper()
	got := regexp.MustCompile(pattern).FindStringSubmatch(text)
	if got == nil {
		t.Fatalf("%q not found in:\n%s", pattern, text)
	}
	return got[1]
}

// The whole of letting a machine in and keeping memory the same, through the
// command line a person uses. Not parallel: each machine is its environment.
func TestTheCommandLineFromInitToSync(t *testing.T) {
	remote := t.TempDir()
	laptop, pc := newMachine(t), newMachine(t)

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

	out, _, code = laptop.cli(t, "enroll")
	if code != 0 || !strings.Contains(out, pcID) {
		t.Fatalf("enroll without arguments: %d\n%s", code, out)
	}
	if strings.Contains(out, pcFP) {
		t.Error("the list of machines asking to join shows a fingerprint, which must be read on the machine itself")
	}
	// A fingerprint typed wrong is answered with what to do, and never with
	// the fingerprint the remote holds: found by the independent review, the
	// person could copy it from the error, and a hostile remote's with it.
	for _, wrong := range []string{laptopFP, typo(pcFP)} {
		_, errOut, code := laptop.cli(t, "enroll", pcID, "--fingerprint", wrong)
		if code != 1 || !strings.Contains(errOut, "Read the fingerprint again on the screen of machine "+pcID) {
			t.Errorf("enroll with a wrong fingerprint: %d %s", code, errOut)
		}
		if strings.Contains(errOut, pcFP) {
			t.Errorf("enroll with a wrong fingerprint shows the one the remote holds:\n%s", errOut)
		}
	}
	out, errOut, code = laptop.cli(t, "enroll", pcID, "--fingerprint", pcFP)
	if code != 0 {
		t.Fatalf("enroll: %d %s", code, errOut)
	}
	if got := field(t, out, `join --fingerprint (\S+)`); got != laptopFP {
		t.Fatalf("enroll says to join with %s, the laptop's fingerprint is %s", got, laptopFP)
	}
	// Enrolling a member again is checked as the first time was; the hint
	// speaks of the keys the remote holds, as there is no request then.
	if _, errOut, code := laptop.cli(t, "enroll", pcID, "--fingerprint", typo(pcFP)); code != 1 || strings.Contains(errOut, pcFP) || !strings.Contains(errOut, "the keys the remote holds for it are not that machine's") {
		t.Errorf("enroll of a member with a wrong fingerprint: %d %s", code, errOut)
	}
	if _, errOut, code := laptop.cli(t, "enroll", pcID, "--fingerprint", pcFP); code != 0 {
		t.Errorf("enroll of a member with its fingerprint: %d %s", code, errOut)
	}
	_, errOut, code = pc.cli(t, "join", "--fingerprint", typo(laptopFP))
	if code != 1 || !strings.Contains(errOut, "Read the fingerprint again on the screen of the machine that enrolled this one") || strings.Contains(errOut, laptopFP) {
		t.Errorf("join with a wrong fingerprint: %d %s", code, errOut)
	}
	if _, errOut, code := pc.cli(t, "join", "--fingerprint", laptopFP); code != 0 {
		t.Fatalf("join: %d %s", code, errOut)
	}

	key := "C--src-acme-billing"
	if err := os.MkdirAll(filepath.Dir(laptop.memory(key, "notes.md")), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(laptop.memory(key, "notes.md"), []byte("---\nname: notes\n---\nA note.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, errOut, code := laptop.cli(t, "sync"); code != 0 || !strings.Contains(out, "Versions published: 1.") {
		t.Fatalf("the laptop's sync: %d %s\n%s", code, errOut, out)
	}
	out, _, code = pc.cli(t, "sync", "--dry-run")
	if code != 0 || !strings.Contains(out, "Dry run") || !strings.Contains(out, "Files would be written (1)") {
		t.Fatalf("the PC's dry run: %d\n%s", code, out)
	}
	if _, err := os.Stat(pc.memory(key, "notes.md")); err == nil {
		t.Fatal("the dry run wrote the file")
	}
	if _, errOut, code := pc.cli(t, "sync", "--dry-run", "--log", filepath.Join(t.TempDir(), "x.log")); code != 2 {
		t.Errorf("a dry run with a log: %d %s", code, errOut)
	}
	logPath := filepath.Join(t.TempDir(), "logs", "sync.log")
	if out, errOut, code := pc.cli(t, "sync", "--log", logPath); code != 0 || !strings.Contains(out, "Files written (1)") {
		t.Fatalf("the PC's sync: %d %s\n%s", code, errOut, out)
	}
	if got, _ := os.ReadFile(pc.memory(key, "notes.md")); string(got) != "---\nname: notes\n---\nA note.\n" {
		t.Errorf("the PC holds %q", got)
	}
	logged, err := os.ReadFile(logPath)
	if err != nil || !strings.Contains(string(logged), "  written: "+key+"/memory/notes.md") {
		t.Errorf("the log holds %q, %v", logged, err)
	}
	if _, errOut, code := pc.cli(t, "sync", "--log", logPath); code != 0 {
		t.Fatalf("the PC's idle sync: %d %s", code, errOut)
	}
	if again, _ := os.ReadFile(logPath); !bytes.Equal(again, logged) {
		t.Errorf("an idle sync wrote to the log: %q", again)
	}
	// A log that cannot be written is said, and the cycle that had something
	// to write there is not failed for it.
	if err := os.WriteFile(laptop.memory(key, "more.md"), []byte("- more\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := laptop.cli(t, "sync"); code != 0 {
		t.Fatalf("the laptop's second sync: %d %s", code, errOut)
	}
	blocked := filepath.Join(t.TempDir(), "a file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, errOut, code := pc.cli(t, "sync", "--log", filepath.Join(blocked, "sync.log")); code != 0 || !strings.Contains(out, "Files written (1)") || !strings.Contains(errOut, "the log could not be kept") {
		t.Errorf("a sync with a log that cannot be written: %d %s\n%s", code, errOut, out)
	}

	out, _, code = pc.cli(t, "status")
	if code != 0 || !strings.Contains(out, "0 records published  (this machine)") || strings.Count(out, "records read") != 1 || !strings.Contains(out, "Files: 2.") {
		t.Errorf("status: %d\n%s", code, out)
	}
}

// A repeating sync stops, and says a person must look, when a cycle would
// change too many files: going on would only stop again, or worse.
func TestARepeatingSyncStopsWhenAPersonMustLook(t *testing.T) {
	remote := t.TempDir()
	laptop := newMachine(t)
	if _, errOut, code := laptop.cli(t, "init", "--remote", remote); code != 0 {
		t.Fatalf("init: %s", errOut)
	}
	key := "C--src-acme-billing"
	if err := os.MkdirAll(filepath.Dir(laptop.memory(key, "x")), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 60 {
		if err := os.WriteFile(laptop.memory(key, "note-"+string(rune('a'+i%26))+string(rune('a'+i/26))+".md"), []byte("- a note\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, errOut, code := laptop.cli(t, "sync"); code != 0 {
		t.Fatalf("sync: %s", errOut)
	}
	if err := os.RemoveAll(filepath.Dir(laptop.memory(key, "x"))); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "sync.log")
	_, errOut, code := laptop.cli(t, "sync", "--every", "10ms", "--log", logPath)
	if code != 1 || !strings.Contains(errOut, "a person must look") {
		t.Errorf("a repeating sync that would delete every file: %d %s", code, errOut)
	}
	if logged, err := os.ReadFile(logPath); err != nil || !strings.Contains(string(logged), "  error: ") {
		t.Errorf("the repeating sync's log holds %q, %v", logged, err)
	}
}

func TestUsageErrorsExitTwo(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"nonsense"},
		{"init"},
		{"request", "--remote"},
		{"enroll", "0123456789abcdef0123456789abcdef"},
		{"enroll", "--fingerprint", "AAAA-AAAA-AAAA-AAAA"},
		{"join"},
		{"sync", "--dry-run", "--every", "1m"},
		{"sync", "extra"},
		{"status", "extra"},
	} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("%v exited %d, want 2", args, code)
		}
	}
}
