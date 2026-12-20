package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// fakeDoctor is a Claude Code that says what is wrong with a settings file:
// a setting of another type, and one named refused.
func fakeDoctor() int {
	file := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "settings.json")
	data, err := os.ReadFile(file)
	var s struct {
		Days        any            `json:"cleanupPeriodDays"`
		Permissions map[string]any `json:"permissions"`
		Refused     any            `json:"refused"`
	}
	if err != nil || json.Unmarshal(data, &s) != nil {
		return 1
	}
	fmt.Println("Doctor")
	if _, ok := s.Days.(string); ok {
		fmt.Printf("%s: cleanupPeriodDays\n", file)
	}
	if _, ok := s.Permissions["allow"].(string); ok {
		fmt.Printf("%s: permissions.allow\n", file)
	}
	if s.Refused != nil {
		fmt.Printf("%s: refused: sk-ant-api03-said-by-claude-code\n", file)
	}
	return 0
}

// profileAt is a machine with a new profile, test, the config group approved.
type profileAt struct {
	machine
	t          *testing.T
	file, root string
}

func newProfileAt(t *testing.T) profileAt {
	t.Helper()
	m, _, _ := adoptedMachine(t)
	approveConfig(t, m)
	if _, errs, code := m.cli(t, "config", "profiles", "--create", "test"); code != 0 {
		t.Fatalf("--create: %d %s", code, errs)
	}
	return profileAt{machine: m, t: t, file: filepath.Join(m.home, ".claude-test", "settings.json"), root: filepath.Join(m.ruki, "config", "root")}
}

// apply runs config apply over the profile, its Claude Code the tests' own.
func (p profileAt) apply(args ...string) (out, errs string, code int) {
	p.t.Helper()
	args = append([]string{"config", "apply", "--profile", "test"}, args...)
	bare := true
	for _, a := range args {
		bare = bare && a != "--log" && a != "--undo" && a != "--repair"
	}
	if bare {
		exe, err := os.Executable()
		if err != nil {
			p.t.Fatal(err)
		}
		args = append(args, "--claude", exe)
	}
	p.still()
	return p.cli(p.t, args...)
}

func (p profileAt) does(args ...string) string {
	p.t.Helper()
	out, errs, code := p.apply(args...)
	if code != 0 {
		p.t.Fatalf("config apply %v: %d %s\n%s", args, code, errs, out)
	}
	return out
}

// still lets an hour go by for the settings file, so that no run waits for it
// to be still.
func (p profileAt) still() {
	at := time.Now().Add(-time.Hour)
	_ = os.Chtimes(p.file, at, at)
}

// write writes a file as it was an hour ago: nobody is at it.
func (p profileAt) write(path, text string) {
	p.t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		p.t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, at, at); err != nil {
		p.t.Fatal(err)
	}
}

func (p profileAt) declare(text string) {
	p.t.Helper()
	p.write(filepath.Join(p.root, "profiles", "test", "settings.json"), text)
}

func (p profileAt) layer() string {
	p.t.Helper()
	data, err := os.ReadFile(filepath.Join(p.root, "profiles", "test", "settings.json"))
	if err != nil {
		p.t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(data)), "")
}

func (p profileAt) live() string {
	p.t.Helper()
	// Read as the program reads it: a plain read meets the program's replace
	// on Windows, and fails, or makes it fail (seen in CI on 2026-12-15).
	data, err := atomicfile.ReadFile(p.file)
	if err != nil {
		p.t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(data)), "")
}

func has(t *testing.T, what, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, out)
		}
	}
}

// config apply through the command line, as Claude runs it for the owner: a
// new profile's file, changes both ways, what waits and its answer, one taken
// back; and no value of a secret said anywhere.
func TestConfigApply(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es","permissions":{"allow":["Bash(ls:*)","Bash(cat:*)"]}}`)
	before := snapshot(t, p.home)
	has(t, "the preview", p.does("--preview"), "; nothing is changed.", "Would be written into the file (3):", "  /language\n  /permissions/allow, a rule (2)\n")
	if after := snapshot(t, p.home); after != before {
		t.Errorf("--preview changed the home:\n%s", after)
	}
	// Run inside a session of that profile, it says what changes at once.
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Dir(p.file))
	has(t, "the first apply", p.does(), "Written into the file (3):", "This session runs in that profile")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if got := p.live(); got != `{"language":"es","permissions":{"allow":["Bash(cat:*)","Bash(ls:*)"]}}` {
		t.Errorf("the file holds %s", got)
	}
	has(t, "with nothing to do", p.does(), "They say the same: nothing to do.")
	p.declare(`{"language":"pt","permissions":{"allow":["Bash(cat:*)","Bash(ls:*)"]}}`)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(p.home, ".claude-work"))
	if out := p.does(); strings.Contains(out, "This session") || !strings.Contains(out, "Written into the file (1)") {
		t.Errorf("in a session of another profile:\n%s", out)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	p.declare(`{"language":"es","permissions":{"allow":["Bash(cat:*)","Bash(ls:*)"]}}`)
	p.does()

	p.write(p.file, `{"language":"fr","permissions":{"allow":["Bash(cat:*)","Bash(ls:*)"]},"model":"opus","env":{"MY_TOKEN":"sk-ant-api03-hunter2hunter2"}}`)
	p.declare(`{"language":"es","verbose":true,"permissions":{"allow":["Bash(cat:*)","Bash(ls:*)"]}}`)
	out := p.does()
	has(t, "an apply both ways", out, "Written into the file (1):\n  /verbose", "Published from here (2), for the next config cycle to send:",
		"/language (every machine)", "/model (this machine's layer)", "Waiting for a word (1):", "/env/MY_TOKEN: looks like a secret", "What the file held is in ")
	undo := field(t, out, `([0-9a-f]{8})  /language`)
	token := field(t, out, `([0-9a-f]{8})  /env/MY_TOKEN`)
	if got := p.layer(); got != `{"language":"fr","permissions":{"allow":["Bash(cat:*)","Bash(ls:*)"]},"verbose":true}` {
		t.Errorf("the layer holds %s", got)
	}
	has(t, "--show of a secret", p.does("--show", token), "What each side has is not shown: it looks like a secret.")
	has(t, "config status", func() string { out, _, _ := p.cli(t, "config", "status"); return out }(), "Settings of test: applied ", "0 to write, 0 to publish, 1 waiting for a word (ruki-station config apply --profile test --preview)")
	has(t, "kept", p.does("--take", token+"=keep"), "Kept as it is on this machine (1):", "/env/MY_TOKEN: stays on this machine")
	if _, errs, code := p.apply("--take", token+"=live"); code != 1 || !strings.Contains(errs, "nothing was done. See what waits now") {
		t.Errorf("an answer given twice: %d %s", code, errs)
	}

	has(t, "--undo", p.does("--undo", undo), "/language is as it was before "+undo, "--undo ")
	if _, errs, code := p.apply("--undo", undo); code != 1 || !strings.Contains(errs, "it is as it was before that already") {
		t.Errorf("undone twice: %d %s", code, errs)
	}
	p.does()
	if got := p.live(); !strings.Contains(got, `"language":"es"`) {
		t.Errorf("undone, the file holds %s", got)
	}
	has(t, "--log", p.does("--log"), undo, "/language (every machine)", "/model (this machine's layer)")

	// Both sides changed one: each is shown, and one is taken.
	p.write(p.file, strings.Replace(p.live(), `"language":"es"`, `"language":"it"`, 1))
	p.declare(strings.Replace(p.layer(), `"language":"es"`, `"language":"de"`, 1))
	out = p.does("--preview", "--json")
	var said struct {
		Preview bool
		Writes  []struct{ Of string }
		Waits   []struct{ Name, Of, Why string }
	}
	if err := json.Unmarshal([]byte(out), &said); err != nil || !said.Preview || len(said.Waits) != 1 || said.Waits[0].Of != "/language" || len(said.Writes) != 0 {
		t.Fatalf("--json: %v\n%s", err, out)
	}
	has(t, "--show", p.does("--show", said.Waits[0].Name), `in the file: "it"`, `in the group: "de"`)
	p.does("--take", said.Waits[0].Name+"=declared")
	if got := p.live(); !strings.Contains(got, `"language":"de"`) {
		t.Errorf("the group's taken, the file holds %s", got)
	}

	// What Claude Code refuses is not said in its words.
	p.declare(strings.Replace(p.layer(), `{`, `{"refused":1,`, 1))
	out = p.does()
	has(t, "with one refused", out, "/refused: cannot be written in this machine's file as it is declared", "Claude Code would refuse some of it")
	for _, all := range []string{out, p.does("--preview"), p.does("--preview", "--json"), p.does("--log", "--json")} {
		if strings.Contains(all, "hunter2") || strings.Contains(all, "said-by-claude-code") || strings.Contains(all, "Bash(") {
			t.Errorf("a value is said:\n%s", all)
		}
	}
}

// A file that lost most of what it held, or does not read, is left until it
// is repaired or meant.
func TestConfigApplyRepairs(t *testing.T) {
	p := newProfileAt(t)
	const whole = `{"a":1,"b":2,"c":3,"d":4,"e":5,"env":{"MY_TOKEN":"sk-ant-api03-hunter2hunter2"}}`
	p.declare(`{"a":1,"b":2,"c":3,"d":4,"e":5}`)
	p.does()
	p.write(p.file, whole)
	p.does("--take", field(t, p.does(), `([0-9a-f]{8})  /env/MY_TOKEN`)+"=keep")
	p.declare(`{"a":1,"b":2,"c":3,"d":4,"e":6}`)
	p.does() // over a copy
	p.write(p.file, `{"new":1}`)
	out := p.does()
	has(t, "an apply over a loss", out, "The file lost most of what it held (6): /a, /b, /c, /d, /e, /env/MY_TOKEN.", "--repair --preview", "=live   if it was meant")
	has(t, "config status", func() string { out, _, _ := p.cli(t, "config", "status"); return out }(), "Settings of test: the file lost most of what it held")
	has(t, "--repair --preview", p.does("--repair", "--preview"), "would be made again as the last run left it; nothing is changed.")
	if got := p.live(); got != `{"new":1}` {
		t.Errorf("a preview wrote %s", got)
	}
	has(t, "--repair", p.does("--repair"), "is made again as the last run left it.", "What was there is in ")
	if got := p.live(); got != `{"a":1,"b":2,"c":3,"d":4,"e":6,"env":{"MY_TOKEN":"sk-ant-api03-hunter2hunter2"},"new":1}` {
		t.Errorf("repaired, the file holds %s", got)
	}
	if _, errs, code := p.apply("--repair"); code != 1 || !strings.Contains(errs, "nothing to repair") {
		t.Errorf("a repair of a whole file: %d %s", code, errs)
	}
	p.write(p.file, `{"a":`)
	if _, errs, code := p.apply(); code != 1 || !strings.Contains(errs, "--repair --preview") {
		t.Errorf("a damaged file: %d %s", code, errs)
	}
	p.does("--repair")
	p.write(p.file, p.live())
	p.does()
	// Meant.
	p.write(p.file, `{"new":1}`)
	p.does("--take", field(t, p.does("--preview"), `--take ([0-9a-f]{8})=live`)+"=live")
	if got := p.layer(); got != `{"new":1}` {
		t.Errorf("meant, the layer holds %s", got)
	}
}

// What config apply does not take: no profile, one this machine does not
// enable, codex, flags of two ways at once; and a profile with a life of its
// own only when it is meant.
func TestConfigApplyRefuses(t *testing.T) {
	p := newProfileAt(t)
	for _, args := range [][]string{{}, {"--preview"}, {"--profile", "test", "--show", "x", "--log"}, {"--profile", "test", "--undo", "x", "--preview"},
		{"--profile", "test", "--take", "x"}, {"--profile", "test", "--take", "x=maybe"}, {"--profile", "test", "--take", "x=live", "--take", "x=keep"},
		{"--profile", "test", "--alone"}, {"--hold-widening", "maybe"}, {"--hold-widening", "on", "--profile", "test"}, {"--profile", "test", "x"}} {
		if _, errs, code := p.cli(t, append([]string{"config", "apply"}, args...)...); code != 2 || !strings.Contains(errs, "usage: ruki-station config apply") {
			t.Errorf("apply %v: %d %s", args, code, errs)
		}
	}
	for id, want := range map[string]string{"codex": "no Claude Code profile", "none": "enables no profile none"} {
		if _, errs, code := p.cli(t, "config", "apply", "--profile", id, "--preview"); code != 1 || !strings.Contains(errs, want) {
			t.Errorf("apply of %s: %d %s", id, code, errs)
		}
	}
	p.write(filepath.Join(p.home, ".claude-work", "settings.json"), `{"language":"es"}`)
	// One that this machine adopted: what is new in its file is published.
	if _, errs, code := p.cli(t, "config", "apply", "--profile", "work", "--preview"); code != 1 || !strings.Contains(errs, "--meet") || !strings.Contains(errs, "This machine adopted the profile on "+time.Now().Format("2006-")) || !strings.Contains(errs, "what is not as it was adopted waits for a word") {
		t.Errorf("a profile with a file of its own: %d %s", code, errs)
	}
	out, errs, code := p.cli(t, "config", "apply", "--profile", "work", "--preview", "--meet")
	if code != 0 || !strings.Contains(out, "Would be published from here (1)") || !strings.Contains(out, "/language (every machine)") {
		t.Errorf("met: %d %s\n%s", code, errs, out)
	}
	// One that it did not, as it was made here: what only its file has stays.
	p.write(p.file, `{"language":"es"}`)
	if _, errs, code := p.cli(t, "config", "apply", "--profile", "test", "--preview"); code != 1 || !strings.Contains(errs, "what only it has stays its own") || strings.Contains(errs, "adopted the profile") {
		t.Errorf("a profile made here, with a file of its own: %d %s", code, errs)
	}
	out, errs, code = p.cli(t, "config", "apply", "--profile", "test", "--preview", "--meet")
	if code != 0 || !strings.Contains(out, "/language: stays on this machine") || strings.Contains(out, "Would be published") {
		t.Errorf("one made here, met: %d %s\n%s", code, errs, out)
	}
	if err := os.Remove(p.file); err != nil {
		t.Fatal(err)
	}
	// No Claude Code, or a script, and nothing is written.
	p.declare(`{"language":"es"}`)
	out, errs, code = p.cli(t, "config", "apply", "--profile", "test", "--claude", filepath.Join(p.home, "none.exe"))
	if _, err := os.Stat(p.file); err == nil || code != 0 || !strings.Contains(errs, "nothing is written into the settings file") || !strings.Contains(out, "waits until Claude Code can check") {
		t.Errorf("with no Claude Code: %d %s\n%s", code, errs, out)
	}
}

// The file as it was before any of this is kept, and --log says where.
func TestConfigApplySaysWhereTheFileFromBeforeIs(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	const before = `{"own":1}`
	p.write(p.file, before)
	if out, errs, code := p.cli(t, "config", "apply", "--profile", "test", "--meet"); code != 0 {
		t.Fatalf("%d %s %s", code, out, errs)
	}
	out, _, _ := p.cli(t, "config", "apply", "--profile", "test", "--log")
	_, rest, said := strings.Cut(out, "The settings file as it was before any of this: ")
	path, _, _ := strings.Cut(rest, "\n")
	if data, err := os.ReadFile(path); !said || err != nil || string(data) != before {
		t.Errorf("%s: %q, %v", out, data, err)
	}
}

// A machine that asks first about what widens a profile, and what each says
// of what its release keeps.
func TestConfigApplyHolds(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	has(t, "--hold-widening", func() string { out, _, _ := p.cli(t, "config", "apply", "--hold-widening", "on"); return out }(), "waits for a word from now on")
	p.write(p.file, `{"language":"es","permissions":{"allow":["Bash(rm:*)"]}}`)
	has(t, "a widening", p.does(), "/permissions/allow, a rule: widens what the profile may do, and this machine asks first")
	if _, _, code := p.cli(t, "config", "apply", "--hold-widening", "off"); code != 0 {
		t.Error("--hold-widening off")
	}
	has(t, "and not", p.does(), "Published from here (1)")
	has(t, "--hold-received", func() string { out, _, _ := p.cli(t, "config", "apply", "--hold-received", "on"); return out }(), "but for a profile's first apply")
	p.declare(strings.Replace(p.layer(), `"allow":[`, `"allow":["Bash(sudo:*)",`, 1))
	has(t, "one received", p.does(), "/permissions/allow, a rule: arrived from the group, widens what the profile may do, and this machine asks first")
	has(t, "--hold-received off", func() string { out, _, _ := p.cli(t, "config", "apply", "--hold-received", "off"); return out }(), "what waits for that now goes with the next config apply")
	has(t, "and then", p.does(), "Written into the file (1)")
	found, err := filepath.Glob(filepath.Join(p.root, "machines", "*", "apply.json"))
	if err != nil || len(found) != 1 {
		t.Fatalf("%v, %v", found, err)
	}
	data, err := os.ReadFile(found[0])
	if err != nil || strings.Join(strings.Fields(string(data)), "") != `{"keeps":["empty-parts"]}` {
		t.Errorf("this machine says %s, %v", data, err)
	}
}
