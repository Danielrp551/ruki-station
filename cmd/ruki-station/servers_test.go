package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/mcpkey"
)

const serverKey = "Zk4Tq9Lw2Xc7Vb1N-made-up"

// served is a profile in the scheduled cycle, on a machine with this program
// installed. Whatever is said, or logged, has no key in it.
type served struct {
	looped
	t *testing.T
}

func newServed(t *testing.T) served {
	t.Helper()
	p := served{newLooped(t), t}
	p.enable()
	t.Setenv("RUKI_FAKE_CLAUDE", "version")
	for _, name := range []string{"ruki-station.exe", "ruki-mcp.exe"} {
		writeFile(t, filepath.Join(p.home, "AppData", "Local", "Programs", "ruki-station", name), "a program")
	}
	return p
}

func (p served) stateFile() string { return filepath.Join(filepath.Dir(p.file), ".claude.json") }

func (p served) servers(servers string) {
	p.t.Helper()
	writeFile(p.t, p.stateFile(), `{"firstStartTime":"first","mcpServers":`+servers+`}`)
}

func (p served) server(name string) map[string]any {
	p.t.Helper()
	data, err := os.ReadFile(p.stateFile())
	if err != nil {
		p.t.Fatal(err)
	}
	var f struct {
		Servers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		p.t.Fatal(err)
	}
	return f.Servers[name]
}

// mcp is the command, which is to end with code.
func (p served) mcp(code int, args ...string) string {
	p.t.Helper()
	out, errs, got := p.cli(p.t, append([]string{"config", "mcp"}, args...)...)
	if got != code || strings.Contains(out+errs, serverKey) {
		p.t.Fatalf("config mcp %v: %d, want %d\n%s\n%s", args, got, code, out, errs)
	}
	return out + errs
}

func (p served) scheduled() string {
	p.t.Helper()
	out, logged := p.cycle()
	if strings.Contains(out+logged, serverKey) {
		p.t.Errorf("a key is said:\n%s\n%s", out, logged)
	}
	return logged
}

// ownerTypes has the owner type v in a terminal, for the test.
func ownerTypes(t *testing.T, v string) {
	t.Helper()
	was, read := secretIsTerminal, readHiddenSecret
	secretIsTerminal, readHiddenSecret = func() bool { return true }, func() ([]byte, error) { return []byte(v + "\r"), nil }
	t.Cleanup(func() { secretIsTerminal, readHiddenSecret = was, read })
}

var aCode = regexp.MustCompile(`--(?:take|allow|everywhere) ([0-9a-f]{8})`)

// The servers of a profile, from the owner's first yes to their giving back, as
// its commands and the scheduled cycle say it.
func TestTheServersOfAProfile(t *testing.T) {
	p := newServed(t)
	p.servers(`{"web":{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"` + serverKey + `"}},"odd":{"type":"http","url":"https://o.example/mcp?api_key=` + serverKey + `"}}`)

	// Until a person says yes nothing is done of them, nor said by the cycle.
	if logged := p.scheduled(); strings.Contains(logged, "MCP") {
		t.Errorf("the cycle: %s", logged)
	}
	has(t, "how they stand", p.mcp(0), "test: the group has no list", "--preview test")
	has(t, "another profile", p.mcp(1, "--preview", "none"), "no Claude profile none")
	has(t, "--preview", p.mcp(0, "--preview", "test"), "one would be begun", "  web: goes to the group, with its key sealed, which goes out of the file", "  odd: it is left as it is: it has a key in its address",
		"A key that goes out of the file is kept apart on this machine, and goes sealed to the group", "from now on and in every cycle: config mcp --apply test")
	if p.server("web")["headersHelper"] != nil {
		t.Fatal("a preview did it")
	}
	has(t, "--apply", p.mcp(0, "--apply", "test"), "sent to the group: web, its key kept apart and out of the file", "waits, odd: it is left as it is", "from now on")
	if e := p.server("web"); !strings.Contains(e["headersHelper"].(string), "ruki-mcp.exe") || e["headers"].(map[string]any)["x-api-key"] != mcpkey.NoKey {
		t.Errorf("%v", e)
	}
	has(t, "how they stand", p.mcp(0), "test: kept alike", "web: alike, its key kept apart", "odd: it is left as it is: it has a key in its address")
	has(t, "--check", p.mcp(0, "--check", "web"), "test: the key in its header x-api-key is kept, opens, and is for https://h.example:443")
	has(t, "--check of none", p.mcp(1, "--check", "none"), "no profile here has a server none")

	// The cycle does the rest: what the owner adds goes, with its key, and a line
	// in the log says so the once.
	var f map[string]any
	if err := json.Unmarshal([]byte(readAll(t, p.stateFile())), &f); err != nil {
		t.Fatal(err)
	}
	f["mcpServers"].(map[string]any)["prog"] = map[string]any{"command": "cmd", "args": []any{"/c", "x"}, "env": map[string]any{"A_KEY": serverKey}}
	data, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, p.stateFile(), string(data))
	has(t, "the log", p.scheduled(), "MCP servers of test\n  sent to the group: prog, its key kept apart and out of the file\n", "MCP servers of the profiles\n  keys sealed for the group: 1\n")
	if logged := p.scheduled(); strings.Contains(logged, "MCP") {
		t.Errorf("said again: %s", logged)
	}

	// A change that came asks for its key, and the word is for what was shown.
	root := filepath.Join(p.ruki, "config", "root", "profiles", "test", "mcp.json")
	list := readAll(t, root)
	writeFile(t, root, strings.Replace(list, "https://h.example/mcp", "https://other.example/mcp", 1))
	p.scheduled()
	out := p.mcp(0)
	has(t, "a key for another place", out, "web: waits: its key is for another address or command")
	code := aCode.FindStringSubmatch(out)[1]
	p.mcp(1, "--allow", "00000000")
	p.mcp(2, "--take", code+"=mine")
	has(t, "--allow", p.mcp(0, "--allow", code), "written as the group has it: web")
	if e := p.server("web"); e["url"] != "https://other.example/mcp" {
		t.Errorf("%v", e)
	}

	// A new key comes from the owner's terminal, and from nowhere else.
	has(t, "--key with no terminal", p.mcp(1, "--key", "web"), "in a terminal of their own")
	has(t, "--key of none", p.mcp(1, "--key", "none"), "no server none that takes a key")
	ownerTypes(t, serverKey+"-anew")
	has(t, "--key", p.mcp(0, "--key", "web"), "The key of web, in its header x-api-key, of test", "Kept.")
	has(t, "the log", p.scheduled(), "written as the group has it: web")
	id := strings.Fields(p.server("web")["headersHelper"].(string))
	if k, err := mcpkey.KeptIn(p.ruki).Load(id[len(id)-1]); err != nil || k.Value != serverKey+"-anew" {
		t.Errorf("%v, %v", k, err)
	}
	out = p.mcp(0)
	has(t, "what is left of the ones before", out, "Kept keys that nothing names any more")
	old := regexp.MustCompile(`more: ([0-9a-f]{16})`).FindStringSubmatch(out)[1]
	has(t, "--forget of one in use", p.mcp(1, "--forget", id[len(id)-1]), "names that key still")
	has(t, "--forget", p.mcp(0, "--forget", old), "is gone from this machine")

	// What it says for a program has no key either, and says the codes.
	var said struct {
		Profiles []struct {
			ID      string
			Servers []struct{ Name, What, Why, Code string }
		}
	}
	if err := json.Unmarshal([]byte(p.mcp(0, "--json")), &said); err != nil || len(said.Profiles) == 0 {
		t.Errorf("%+v, %v", said, err)
	}

	// One made its own stays so, and is kept alike again at a word.
	writeFile(t, root, strings.Replace(readAll(t, root), `"x"`, `"y"`, 1))
	f["mcpServers"].(map[string]any)["prog"] = map[string]any{"command": "cmd", "args": []any{"/c", "z"}}
	f["mcpServers"].(map[string]any)["web"] = p.server("web")
	if data, err = json.Marshal(f); err != nil {
		t.Fatal(err)
	}
	writeFile(t, p.stateFile(), string(data))
	out = p.mcp(0)
	has(t, "two changes", out, "prog: waits: it changed here, and in the group too")
	has(t, "--take here", p.mcp(0, "--take", aCode.FindStringSubmatch(out)[1]+"=here"), "this machine's own from now on")
	has(t, "how it stands", p.mcp(0), "prog: it is this machine's own")

	// Given back, the keys are in the file as they were, in the owner's terminal.
	has(t, "--give-back", p.cliSaid("--give-back", "test"), "given back, with its key in the file: web", "kept alike no more")
	if e := p.server("web"); e["headersHelper"] != nil || e["headers"].(map[string]any)["x-api-key"] != serverKey+"-anew" {
		t.Errorf("%v", e)
	}
	if logged := p.scheduled(); strings.Contains(logged, "MCP") {
		t.Errorf("the cycle goes on: %s", logged)
	}
}

func (p served) cliSaid(args ...string) string {
	p.t.Helper()
	out, errs, code := p.cli(p.t, append([]string{"config", "mcp"}, args...)...)
	if code != 0 || strings.Contains(out+errs, serverKey) {
		p.t.Fatalf("config mcp %v: %d\n%s\n%s", args, code, out, errs)
	}
	return out
}

func readAll(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestServersUsage(t *testing.T) {
	m := newLooped(t)
	for _, args := range [][]string{{"x"}, {"--preview"}, {"--preview", ""}, {"--preview", "a", "--apply", "b"}, {"--profile", "a"}, {"--json", "--check", "a"}, {"--take", "a"}, {"--take", "a=b"}, {"--key", "a", "--profile", ""}} {
		if out, errs, code := m.cli(t, append([]string{"config", "mcp"}, args...)...); code != 2 || !strings.Contains(errs, "usage: ruki-station config mcp") && !strings.Contains(errs, "flag needs an argument") {
			t.Errorf("%q: %d %s %s", args, code, out, errs)
		}
	}
}

// The servers that a profile has for one project are said with where they are,
// and which has its key in the file, and are left there.
func TestServersOfOneProjectAreSaid(t *testing.T) {
	p := newServed(t)
	writeFile(t, p.stateFile(), `{"firstStartTime":"first","mcpServers":{},"projects":{"C:/x":{"mcpServers":{"far":{"type":"http","url":"https://far.example/mcp"},
		"keyed":{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"`+serverKey+`"}}}}}}`)
	before := readAll(t, p.stateFile())
	has(t, "how they stand", p.mcp(0), "test has servers for one project alone, which Ruki leaves as they are, in C:/x: far, keyed (its key is in the file)")
	if got := readAll(t, p.stateFile()); got != before {
		t.Errorf("the file is %s", got)
	}
}
