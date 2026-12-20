package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What the independent review of this step's code found of what is said
// (research 56).

// 3, as design 58 has it: the cycle is over the servers of a profile by the yes
// that they were given, whatever is done of its settings, and goes on with them
// when the settings are left, or their list does not read.
func TestServersGoByAYesOfTheirOwn(t *testing.T) {
	p := served{newLooped(t), t}
	t.Setenv("RUKI_FAKE_CLAUDE", "version")
	for _, name := range []string{"ruki-station.exe", "ruki-mcp.exe"} {
		writeFile(t, filepath.Join(p.home, "AppData", "Local", "Programs", "ruki-station", name), "a program")
	}
	one := func(name string) string {
		return `"` + name + `":{"type":"http","url":"https://` + name + `.example/mcp"}`
	}
	const web = `"web":{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"` + serverKey + `"}}`
	p.servers(`{` + one("rest") + `}`)
	if logged := p.scheduled(); strings.Contains(logged, "MCP") {
		t.Errorf("before any yes: %s", logged)
	}
	// With no yes nothing is said to come by itself.
	first := filepath.Join(p.ruki, "config", "root", "profiles", "test", "mcp.json")
	writeFile(t, first, `{"far":{"type":"http","url":"https://far.example/mcp"}}`)
	has(t, "--check before a yes", p.mcp(0, "--check", "far"), "the group's comes here with config mcp --apply test")
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	has(t, "the first preview", p.mcp(0, "--preview", "test"), "from now on and in every cycle: config mcp --apply test")
	has(t, "--apply", p.mcp(0, "--apply", "test"), "kept alike with the group's from now on, by each scheduled cycle")
	if out := p.mcp(0, "--preview", "test"); strings.Contains(out, "--apply") || strings.Contains(out, "--enable") {
		t.Errorf("a word is asked for with nothing to do: %s", out)
	}
	p.servers(`{` + one("rest") + `,` + web + `}`)
	out := p.mcp(0)
	has(t, "how they stand", out, "web: goes to the group in the next cycle, its key in the file still")
	has(t, "the log", p.scheduled(), "sent to the group: web, its key kept apart and out of the file")

	// One whose program is not here says the one thing to do of it.
	list := filepath.Join(p.ruki, "config", "root", "profiles", "test", "mcp.json")
	writeFile(t, list, strings.Replace(readAll(t, list), "{", `{"lack":{"type":"stdio","command":"no-such-program-of-ours"},`, 1))
	const lacks = "lack: its program is not found on the PATH of this machine. Once it is installed, it comes in the next cycle. When a terminal of yours finds the program and the cycle does not, run it there: config mcp --apply test\n"
	has(t, "a program that is not here", p.mcp(0), lacks)
	has(t, "its preview", p.mcp(0, "--preview", "test"), "  "+lacks)

	// The settings are put in the cycle and left again: the servers go on, said.
	p.enable()
	said, errs, code := p.cli(t, "config", "apply", "--disable", "test")
	if code != 0 {
		t.Fatalf("--disable: %d %s", code, errs)
	}
	has(t, "--disable", said, "are left to", "Its MCP servers go on being kept alike", "config mcp --give-back test")
	add := func(name string) {
		t.Helper()
		var f map[string]any
		if err := json.Unmarshal([]byte(readAll(t, p.stateFile())), &f); err != nil {
			t.Fatal(err)
		}
		f["mcpServers"].(map[string]any)[name] = map[string]any{"type": "http", "url": "https://" + name + ".example/mcp"}
		data, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, p.stateFile(), string(data))
	}
	add("left")
	has(t, "with the settings left", p.scheduled(), "sent to the group: left")

	// And when what says which settings to bring together does not read.
	all, err := filepath.Glob(filepath.Join(p.ruki, "config", "root", "machines", "*", "apply.json"))
	if err != nil || len(all) != 1 {
		t.Fatalf("%v, %v", all, err)
	}
	writeFile(t, all[0], "{")
	add("unread")
	has(t, "with their list unread", p.scheduled(), "which to bring together is not known", "sent to the group: unread")

	// Given back, they are nobody's, and leaving the settings says nothing of them.
	ownerTypes(t, "")
	p.cliSaid("--give-back", "test")
	add("after")
	if logged := p.scheduled(); strings.Contains(logged, "MCP") {
		t.Errorf("given back, and the cycle goes on: %s", logged)
	}
}

// 5 and 8: --check says when the entry gives no key here, and when its key is for
// another place.
func TestCheckingAServersKey(t *testing.T) {
	p := newServed(t)
	p.servers(`{"web":{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"` + serverKey + `"}}}`)
	p.mcp(0, "--apply", "test")
	entry := func() string {
		data, err := json.Marshal(map[string]any{"web": p.server("web")})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	good := entry()
	here, err := json.Marshal(filepath.Join(p.home, "AppData"))
	if err != nil {
		t.Fatal(err)
	}
	p.servers(strings.ReplaceAll(good, strings.Trim(string(here), `"`), `C:\\Users\\another\\AppData`))
	if entry() == good {
		t.Fatal("the entry is as it was")
	}
	has(t, "--check of another machine's", p.mcp(1, "--check", "web"), "names ruki-mcp as another machine has it", "in the next cycle")
	has(t, "how it stands", p.mcp(0), "web: it names ruki-mcp as another machine has it, and has no key here")
	has(t, "the log", p.scheduled(), "written again, with its key given here: web")
	if entry() != good {
		t.Errorf("%s, and it was %s", entry(), good)
	}
	p.mcp(0, "--check", "web")
	p.servers(strings.Replace(good, "https://h.example/mcp", "https://g.example/mcp", 1))
	has(t, "--check of another address", p.mcp(1, "--check", "web"), "is for another place: https://h.example:443")
}

// 9: two accounts of one service, at the owner's word.
func TestKeepingTwoKeysApart(t *testing.T) {
	p := newServed(t)
	p.second()
	web := `{"web":{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"` + serverKey + `"}}}`
	zeta := filepath.Join(p.home, ".claude-zeta", ".claude.json")
	write := func(key string) {
		writeFile(t, zeta, `{"firstStartTime":"first","mcpServers":`+strings.Replace(web, serverKey, key, 1)+`}`)
	}
	p.servers(web)
	write(serverKey)
	p.mcp(0, "--apply", "test")
	p.mcp(0, "--apply", "zeta")
	write(serverKey + "-of-zeta")
	p.mcp(0, "--apply", "zeta")
	out := p.mcp(0)
	has(t, "two keys", out, "The key of web was changed in zeta, and test still has the earlier one", "--apart ")
	_, offered, _ := strings.Cut(out, "still has the earlier one")
	code := aCode.FindStringSubmatch(offered)[1]
	has(t, "--apart of none", p.mcp(1, "--apart", "00000000"), "nothing waits with that code")
	has(t, "--apart", p.mcp(0, "--apart", code), "web keeps a key in test and another in zeta")
	if out := p.mcp(0); strings.Contains(out, "earlier one") {
		t.Errorf("asked again: %s", out)
	}
}

// Who can have a key is said before the yes that sends it, also where the group
// has the server already, as an adopted list has, and not its key; and it is not
// said of a key that goes nowhere.
func TestAPreviewSaysWhereAKeyGoes(t *testing.T) {
	p := newServed(t)
	const sealed = "goes sealed to the group: each of its machines can open it"
	web := func(path, key string) string {
		return `{"web":{"type":"http","url":"https://h.example/` + path + `","headers":{"x-api-key":"` + key + `"}}}`
	}
	list := filepath.Join(p.ruki, "config", "root", "profiles", "test", "mcp.json")
	writeFile(t, list, web("mcp", "${RUKI_MCP_WEB_X_API_KEY}"))
	p.servers(web("mcp", serverKey))
	has(t, "an adopted list", p.mcp(0, "--preview", "test"), "  web: is alike, and its key goes out of the file\n", sealed)
	p.mcp(0, "--apply", "test")
	out := p.mcp(0, "--preview", "test")
	has(t, "once done", out, "  web: is alike\n")
	if strings.Contains(out, sealed) {
		t.Errorf("a key that went is said to go: %s", out)
	}

	writeFile(t, list, strings.Replace(readAll(t, list), "/mcp", "/there", 1))
	p.servers(web("here", serverKey))
	code := aCode.FindStringSubmatch(p.mcp(0))[1]
	p.mcp(0, "--take", code+"=here")
	out = p.mcp(0, "--preview", "test")
	has(t, "this machine's own", out, "  web: is this machine's own, and its key goes out of the file\n")
	if strings.Contains(out, sealed) {
		t.Errorf("a key that goes nowhere is said to go: %s", out)
	}
}

// What is offered for a server that waits can be done, and says what comes of it:
// several that are gone are taken out of the group, or put back.
func TestWhatIsOfferedForServersThatAreGone(t *testing.T) {
	p := newServed(t)
	one := func(name string) string {
		return `"` + name + `":{"type":"http","url":"https://` + name + `.example/mcp"}`
	}
	p.servers(`{` + one("a") + `,` + one("b") + `,` + one("c") + `}`)
	p.mcp(0, "--apply", "test")
	p.servers(`{` + one("c") + `}`)
	out := p.mcp(0)
	const offer = "waits: it is gone from here: several went at once, or the only one. At the owner's word: config mcp --take "
	has(t, "two that are gone", out, "  a: "+offer, "  b: "+offer, "=live, to take it out of the group too, or =declared, to put it back here")
	if strings.Contains(out, "=here") {
		t.Errorf("what cannot be done is offered: %s", out)
	}
	codes := aCode.FindAllStringSubmatch(out, -1)
	p.mcp(1, "--take", codes[0][1]+"=here")
	has(t, "a, =live", p.mcp(0, "--take", codes[0][1]+"=live"), "gone from here, and so from the group: a")
	has(t, "b, =declared", p.mcp(0, "--take", codes[1][1]+"=declared"), "written as the group has it: b")
	if p.server("a") != nil || p.server("b") == nil {
		t.Errorf("a %v, b %v", p.server("a"), p.server("b"))
	}
	has(t, "how they stand", p.mcp(0), "test: kept alike with the group's, 2:", "  b: alike", "  c: alike")

	// One that the group has not, in a file that was made again.
	writeFile(t, p.stateFile(), `{"firstStartTime":"second","mcpServers":{`+one("b")+`,`+one("c")+`,`+one("new")+`}}`)
	out = p.mcp(0)
	has(t, "one that is here alone", out, "  new: waits: it is here, and not in the group: the file was made again since it was last looked at. At the owner's word: config mcp --take ",
		"=live, to give it to the group, =declared, to take it out here too, or =here, for this machine alone")
	has(t, "new, =declared", p.mcp(0, "--take", aCode.FindStringSubmatch(out)[1]+"=declared"), "taken out, as the group has it no more: new")
}
