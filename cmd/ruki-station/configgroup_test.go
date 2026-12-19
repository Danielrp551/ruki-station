package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/decl"
)

// configRoot is m's config root, fixed in its program's folder.
func (m machine) configRoot() string { return filepath.Join(m.ruki, "config", "root") }

// putDecl writes a declaration in m's config root, older than a cycle's
// racy window.
func (m machine) putDecl(t *testing.T, rel, text string) {
	t.Helper()
	full := filepath.Join(m.configRoot(), filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	back := time.Now().Add(-time.Minute)
	if err := os.Chtimes(full, back, back); err != nil {
		t.Fatal(err)
	}
}

// approveConfig previews m's next config cycle and approves it, running it.
func approveConfig(t *testing.T, m machine) string {
	t.Helper()
	out, errs, code := m.cli(t, "config", "preview")
	if code != 0 {
		t.Fatalf("config preview: %d %s", code, errs)
	}
	code1 := field(t, out, `config sync --approve (\S+)`)
	out, errs, code = m.cli(t, "config", "sync", "--approve", code1)
	if code != 0 {
		t.Fatalf("config sync --approve: %d %s\n%s", code, errs, out)
	}
	return out
}

// The config group through the command line, beside the other two, as a
// person does it on two screens: no root named anywhere, a declaration
// made on the laptop reaching the PC, both machines changing one setting
// apart kept as a conflict and said, each status saying the other groups,
// and a leave that moves the root aside.
func TestTheConfigGroupThroughTheCommandLine(t *testing.T) {
	laptop, pc := newMachine(t), newMachine(t)
	memoryRemote, workRemote, confRemote := t.TempDir(), t.TempDir(), t.TempDir()
	if _, errs, code := laptop.cli(t, "init", "--remote", memoryRemote); code != 0 {
		t.Fatalf("memory init: %d %s", code, errs)
	}
	if _, errs, code := laptop.cli(t, "workspace", "init", "--remote", workRemote, "--root", laptop.root(t)); code != 0 {
		t.Fatalf("workspace init: %d %s", code, errs)
	}
	if _, errs, code := laptop.cli(t, "config", "init", "--remote", confRemote, "--root", laptop.root(t)); code != 2 || !strings.Contains(errs, "-root") {
		t.Errorf("config init with a root named: %d %s", code, errs)
	}
	if _, errs, code := laptop.cli(t, "config", "init", "--remote", workRemote); code == 0 || !strings.Contains(errs, "remote of its own") {
		t.Errorf("a config group at the workspace's remote: %d %s", code, errs)
	}
	out, errs, code := laptop.cli(t, "config", "init", "--remote", confRemote)
	if code != 0 {
		t.Fatalf("config init: %d %s", code, errs)
	}
	laptopFP, group := field(t, out, `Fingerprint: (\S+)`), field(t, out, `Group code:  (\S+)`)
	if !strings.Contains(out, "first member of the config group") || !strings.Contains(out, laptop.configRoot()) ||
		!strings.Contains(out, "ruki-station config request --remote "+confRemote+"\n") || strings.Contains(out, "--root") ||
		!strings.Contains(out, "ruki-station config preview") {
		t.Errorf("config init says:\n%s", out)
	}
	out, errs, code = pc.cli(t, "config", "request", "--remote", confRemote)
	if code != 0 {
		t.Fatalf("config request: %d %s", code, errs)
	}
	if !strings.Contains(out, pc.configRoot()) {
		t.Errorf("config request says:\n%s", out)
	}
	pcID, pcFP := field(t, out, `Machine:     (\S+)`), field(t, out, `Fingerprint: (\S+)`)
	if _, errs, code := laptop.cli(t, "config", "enroll", pcID, "--fingerprint", pcFP); code != 0 {
		t.Fatalf("config enroll: %d %s", code, errs)
	}
	if out, errs, code := pc.cli(t, "config", "join", "--fingerprint", laptopFP, "--group", group); code != 0 || !strings.Contains(out, "joined the config group") {
		t.Fatalf("config join: %d %s\n%s", code, errs, out)
	}

	settings := "profiles/work/settings.json"
	base, err := decl.Normal(settings, []byte(`{"language":"es","model":"haiku"}`))
	if err != nil {
		t.Fatal(err)
	}
	laptop.putDecl(t, settings, string(base))
	// A declaration that holds no conflict, which no list names (found by
	// the mutations of step 14c3).
	shared, err := decl.Normal("shared/settings.json", []byte(`{"cleanupPeriodDays":30}`))
	if err != nil {
		t.Fatal(err)
	}
	laptop.putDecl(t, "shared/settings.json", string(shared))
	approveConfig(t, laptop)
	approveConfig(t, pc)
	got, err := os.ReadFile(filepath.Join(pc.configRoot(), filepath.FromSlash(settings)))
	if err != nil || !bytes.Equal(got, base) {
		t.Fatalf("the PC's declaration: %q, %v", got, err)
	}

	laptop.putDecl(t, settings, strings.Replace(string(base), "haiku", "opus", 1))
	pc.putDecl(t, settings, strings.Replace(string(base), "haiku", "sonnet", 1))
	for _, m := range []machine{laptop, pc, laptop} {
		if _, errs, code := m.cli(t, "config", "sync"); code != 0 {
			t.Fatalf("config sync: %d %s", code, errs)
		}
	}
	out, errs, code = pc.cli(t, "config", "sync")
	if code != 0 || !strings.Contains(out, "Declarations holding settings in conflict, applied nowhere until resolved (1):\n  "+settings+" (1)") {
		t.Errorf("a cycle with a conflict says: %d %s\n%s", code, errs, out)
	}
	l, _ := os.ReadFile(filepath.Join(laptop.configRoot(), filepath.FromSlash(settings)))
	p, _ := os.ReadFile(filepath.Join(pc.configRoot(), filepath.FromSlash(settings)))
	if !bytes.Equal(l, p) || !strings.Contains(string(p), `"opus"`) || !strings.Contains(string(p), `"sonnet"`) {
		t.Errorf("the conflict:\n%s\n%s", l, p)
	}

	out, _, code = pc.cli(t, "config", "status")
	if code != 0 || !strings.Contains(out, "Root:        "+pc.configRoot()) || !strings.Contains(out, "\nMemory's group: none here") ||
		!strings.Contains(out, "\nWorkspace group: none here") || strings.Contains(out, "\nConfig group:") ||
		!regexp.MustCompile(`Settings in conflict, applied nowhere until resolved \(1\); .*\n  `+regexp.QuoteMeta(settings)+` /model: [0-9a-f]{8}, [0-9a-f]{8}\n`).MatchString(out) {
		t.Errorf("config status:\n%s", out)
	}
	out, _, _ = laptop.cli(t, "status")
	if !strings.Contains(out, "\nWorkspace group: ") || !strings.Contains(out, "\nConfig group: "+confRemote+", for the files under "+laptop.configRoot()) ||
		!strings.Contains(out, "; 1 to resolve (config status lists them)") {
		t.Errorf("memory's status:\n%s", out)
	}
	out, _, _ = laptop.cli(t, "workspace", "status")
	if !strings.Contains(out, "\nMemory's group: ") || !strings.Contains(out, "\nConfig group: ") {
		t.Errorf("workspace status:\n%s", out)
	}

	out, errs, code = pc.cli(t, "config", "leave")
	if code != 0 || !strings.Contains(out, "left the config group") || !strings.Contains(out, "its root, whole, are kept in") ||
		!strings.Contains(out, "ruki-station config init --remote <new remote>\n") || strings.Contains(out, "--root") ||
		!strings.Contains(out, "'ruki-station config sync'") {
		t.Errorf("config leave: %d %s\n%s", code, errs, out)
	}
	if _, err := os.Stat(pc.configRoot()); !os.IsNotExist(err) {
		t.Errorf("the PC's config root after leave: %v", err)
	}
	if _, errs, code := pc.cli(t, "config", "status"); code != 1 || !strings.Contains(errs, "not in a config group: run config init") {
		t.Errorf("config status after leave: %d %s", code, errs)
	}
}

// config's help names the group's commands and inspect, and preview takes
// no root.
func TestTheConfigNounShowsItsHelp(t *testing.T) {
	m := newMachine(t)
	_, errs, code := m.cli(t, "config")
	for _, want := range []string{"ruki-station config inspect [--json]", "ruki-station config init    --remote <remote>", "ruki-station config sync ",
		"ruki-station config restore ", "the root folder in this program's config folder", "Files\ncarried as files, under files/, travel as they are"} {
		if code != 2 || !strings.Contains(errs, want) {
			t.Errorf("config's help lacks %q: %d\n%s", want, code, errs)
		}
	}
	if _, errs, code := m.cli(t, "config", "preview", "--root", m.root(t)); code != 2 || !strings.Contains(errs, "usage: ruki-station config preview [--verbose]") {
		t.Errorf("a config preview of a root: %d %s", code, errs)
	}
	if _, errs, code := m.cli(t, "config", "status"); code != 1 || !strings.Contains(errs, "not in a config group") {
		t.Errorf("config status before any group: %d %s", code, errs)
	}
}

// A leave of the workspace group that takes a machine away says that the
// config group, and memory's, still have it, and how to take it away there,
// with the access key's line once (found by the independent review of step
// 14c3: no test said the config group's line).
func TestALeaveSaysTheConfigGroupStillHasTheMachine(t *testing.T) {
	laptop, pc := newMachine(t), newMachine(t)
	memoryRemote, workRemote, confRemote := t.TempDir(), t.TempDir(), t.TempDir()
	out, _, _ := laptop.cli(t, "init", "--remote", memoryRemote)
	laptopFP := field(t, out, `Fingerprint: (\S+)`)
	out, _, _ = laptop.cli(t, "workspace", "init", "--remote", workRemote, "--root", laptop.root(t))
	workGroup := field(t, out, `Group code:  (\S+)`)
	out, _, _ = laptop.cli(t, "config", "init", "--remote", confRemote)
	confGroup := field(t, out, `Group code:  (\S+)`)
	out, _, _ = pc.cli(t, "request", "--remote", memoryRemote)
	pcID, pcFP := field(t, out, `Machine:     (\S+)`), field(t, out, `Fingerprint: (\S+)`)
	for _, step := range [][]string{
		{"workspace", "request", "--remote", workRemote, "--root", pc.root(t)},
		{"config", "request", "--remote", confRemote},
	} {
		if _, errs, code := pc.cli(t, step...); code != 0 {
			t.Fatalf("%v: %s", step, errs)
		}
	}
	for _, step := range [][]string{
		{"enroll", pcID, "--fingerprint", pcFP},
		{"workspace", "enroll", pcID, "--fingerprint", pcFP},
		{"config", "enroll", pcID, "--fingerprint", pcFP},
	} {
		if _, errs, code := laptop.cli(t, step...); code != 0 {
			t.Fatalf("%v: %s", step, errs)
		}
	}
	for _, step := range [][]string{
		{"join", "--fingerprint", laptopFP},
		{"workspace", "join", "--fingerprint", laptopFP, "--group", workGroup},
		{"config", "join", "--fingerprint", laptopFP, "--group", confGroup},
	} {
		if _, errs, code := pc.cli(t, step...); code != 0 {
			t.Fatalf("%v: %s", step, errs)
		}
	}
	out, errs, code := laptop.cli(t, "workspace", "leave", "--remove", pcID)
	if code != 0 {
		t.Fatalf("leave: %s", errs)
	}
	for _, want := range []string{"The memory group still has " + pcID, "ruki-station leave --remove " + pcID,
		"The config group still has " + pcID, "ruki-station config leave --remove " + pcID} {
		if !strings.Contains(out, want) {
			t.Errorf("the workspace's leave lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "cuts it from every group") != 1 {
		t.Errorf("the access key's line, not once:\n%s", out)
	}
	// What the machine taken away keeps is said, by the servers' names alone.
	writeFile(t, filepath.Join(laptop.configRoot(), "profiles", "work", "mcp.json"),
		`{"plain":{"command":"p"},"web":{"headers":{"x-api-key":{"$ruki":{"secret":"0123456789abcdef"}}},"type":"http","url":"https://h.example/mcp"}}`)
	out, errs, code = laptop.cli(t, "config", "leave", "--remove", pcID)
	if code != 0 || !strings.Contains(out, "keeps the keys that it had of these MCP servers; to leave it without them, make each anew at its service: web\n") || strings.Contains(out, "0123456789abcdef") {
		t.Errorf("the config group's leave: %d %s\n%s", code, errs, out)
	}
}

// Adoption through the command line, as the design's proof for 14c4 asks:
// the laptop adopts and publishes, the PC receives; both change one setting
// apart; status lists it with its values' digests; the PC resolves it by a
// digest, and the laptop takes the resolution.
func TestAdoptionAndResolutionThroughTheCommandLine(t *testing.T) {
	laptop, pc := newMachine(t), newMachine(t)
	for _, m := range []machine{laptop, pc} {
		if err := os.WriteFile(filepath.Join(m.home, ".claude", "settings.json"), []byte(`{"language": "es", "model": "opus"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	remote := t.TempDir()
	out, errs, code := laptop.cli(t, "config", "init", "--remote", remote)
	if code != 0 {
		t.Fatalf("config init: %d %s", code, errs)
	}
	laptopFP, group := field(t, out, `Fingerprint: (\S+)`), field(t, out, `Group code:  (\S+)`)
	out, _, _ = pc.cli(t, "config", "request", "--remote", remote)
	pcID, pcFP := field(t, out, `Machine:     (\S+)`), field(t, out, `Fingerprint: (\S+)`)
	if _, errs, code := laptop.cli(t, "config", "enroll", pcID, "--fingerprint", pcFP); code != 0 {
		t.Fatal(errs)
	}
	if _, errs, code := pc.cli(t, "config", "join", "--fingerprint", laptopFP, "--group", group); code != 0 {
		t.Fatal(errs)
	}
	// What blocks an adoption is said, and nothing is written.
	if err := os.MkdirAll(filepath.Join(laptop.home, ".claude-x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(laptop.home, ".claude-x", "settings.json"), []byte(`{"permissions": {"deny": ["Bash(curl -H 'x-api-key: Ab3dEf9hIjKlMn' x)"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errs, code := laptop.cli(t, "config", "adopt"); code != 1 || !strings.Contains(errs, "Nothing was written") || !strings.Contains(errs, "permissions.deny") {
		t.Errorf("a blocked adoption: %d %s", code, errs)
	}
	if err := os.RemoveAll(filepath.Join(laptop.home, ".claude-x")); err != nil {
		t.Fatal(err)
	}
	// Every warning is said.
	if err := os.WriteFile(filepath.Join(laptop.home, ".claude", "CLAUDE.md"), []byte("@C:/elsewhere/notes.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errs, code = laptop.cli(t, "config", "adopt")
	if code != 0 || !strings.Contains(out, "Adopted this machine's 1 Claude Code profiles") || !strings.Contains(out, "ruki-station config preview") ||
		!strings.Contains(out, "warning: .claude: CLAUDE.md imports") {
		t.Fatalf("config adopt: %d %s\n%s", code, errs, out)
	}
	if _, errs, code := pc.cli(t, "config", "adopt"); code != 1 || !strings.Contains(errs, "made the config group") {
		t.Errorf("the PC's whole adoption: %d %s", code, errs)
	}
	if _, errs, code := pc.cli(t, "config", "adopt", "--machine-only"); code != 0 {
		t.Errorf("the PC's machine layers: %d %s", code, errs)
	}
	approveConfig(t, laptop)
	approveConfig(t, pc)
	settings := "profiles/default/settings.json"
	l, _ := os.ReadFile(filepath.Join(laptop.configRoot(), filepath.FromSlash(settings)))
	p, _ := os.ReadFile(filepath.Join(pc.configRoot(), filepath.FromSlash(settings)))
	if len(l) == 0 || !bytes.Equal(l, p) {
		t.Fatalf("the PC received:\n%s\nthe laptop has:\n%s", p, l)
	}

	laptop.putDecl(t, settings, strings.Replace(string(l), `"es"`, `"en"`, 1))
	pc.putDecl(t, settings, strings.Replace(string(l), `"es"`, `"pt"`, 1))
	for _, m := range []machine{laptop, pc, laptop} {
		if _, errs, code := m.cli(t, "config", "sync"); code != 0 {
			t.Fatalf("config sync: %d %s", code, errs)
		}
	}
	out, _, _ = pc.cli(t, "config", "status")
	d := regexp.MustCompile(`  ` + regexp.QuoteMeta(settings) + ` /language: ([0-9a-f]{8}), ([0-9a-f]{8})\n`).FindStringSubmatch(out)
	if d == nil {
		t.Fatalf("config status:\n%s", out)
	}
	out, errs, code = pc.cli(t, "config", "resolve", settings, "/language", "--show")
	if code != 0 || !strings.Contains(out, `"en"`) || !strings.Contains(out, `"pt"`) {
		t.Fatalf("resolve --show: %d %s\n%s", code, errs, out)
	}
	pt := regexp.MustCompile(`  ([0-9a-f]{8})  "pt"`).FindStringSubmatch(out)
	if _, errs, code := pc.cli(t, "config", "resolve", settings, "/language", "--take", "zzzz"); code != 1 {
		t.Errorf("a digest of no value: %d %s", code, errs)
	}
	if out, errs, code := pc.cli(t, "config", "resolve", settings, "/language", "--take", pt[1]); code != 0 || !strings.Contains(out, "is resolved here") {
		t.Fatalf("resolve --take: %d %s\n%s", code, errs, out)
	}
	for _, m := range []machine{pc, laptop} {
		if _, errs, code := m.cli(t, "config", "sync"); code != 0 {
			t.Fatalf("config sync: %d %s", code, errs)
		}
	}
	l, _ = os.ReadFile(filepath.Join(laptop.configRoot(), filepath.FromSlash(settings)))
	if !strings.Contains(string(l), `"pt"`) || strings.Contains(string(l), "conflicts") {
		t.Errorf("the laptop after the resolution:\n%s", l)
	}
	if out, _, _ := laptop.cli(t, "config", "status"); strings.Contains(out, "Settings in conflict") {
		t.Errorf("still in conflict:\n%s", out)
	}
}
