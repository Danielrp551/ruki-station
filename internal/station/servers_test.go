package station

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/mcp"
	"github.com/Danielrp551/ruki-station/internal/mcp/mcptest"
	"github.com/Danielrp551/ruki-station/internal/mcpkey"
)

const serverKey = "Zk4Tq9Lw2Xc7Vb1N-made-up"

// serverMachines are two machines of a config group, each with a default profile
// and one named work, a Claude Code of their own, and this program installed.
func serverMachines(t *testing.T) (laptop, pc Station) {
	t.Helper()
	laptop, pc = publishedPair(t)
	t.Setenv("FAKE_MCP", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	programs := t.TempDir()
	for _, name := range []string{"ruki-station.exe", "ruki-mcp.exe"} {
		writeAt(t, filepath.Join(programs, "Programs", "ruki-station", name), "a program")
	}
	was := Installed
	Installed = func() string { return programs }
	t.Cleanup(func() { Installed = was })
	cycleOf(t, laptop)
	approvedIn(t, pc.Config())
	cycleOf(t, pc)
	if _, err := pc.AdoptConfig(ctx, AdoptOptions{MachineOnly: true}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []Station{laptop, pc} {
		approvedIn(t, s.Config())
		cycleOf(t, s)
		if err := os.MkdirAll(filepath.Dir(s.ClaudeCode()), 0o700); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.ClaudeCode(), data, 0o700); err != nil { //nolint:gosec // G306: a program
			t.Fatal(err)
		}
		setServers(t, s, "work", `{}`)
	}
	return laptop, pc
}

func cycleOf(t *testing.T, s Station) {
	t.Helper()
	if _, err := s.Config().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
}

func serversFile(s Station, id string) string {
	if id == "default" {
		return filepath.Join(s.UserHome, ".claude.json")
	}
	return filepath.Join(s.UserHome, ".claude-"+id, ".claude.json")
}

func setServers(t *testing.T, s Station, id, servers string) {
	t.Helper()
	writeAt(t, serversFile(s, id), `{"firstStartTime":"first","mcpServers":`+servers+`}`)
}

func serversOn(t *testing.T, s Station, id string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(serversFile(s, id))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Servers map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f.Servers
}

// serve is a person's turn over a profile, with the keys moved about it.
func serve(t *testing.T, s Station, id string) mcp.Result {
	t.Helper()
	if _, err := s.SealKeys(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := s.BeginServers(ctx, id); err != nil {
		t.Fatal(err)
	}
	turn, err := s.ServersTurn(id, nil)
	if err != nil {
		t.Fatal(err)
	}
	turn.Finds = nil
	r, err := turn.Run(ctx, mcp.Options{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range r.Steps {
		if d.Err != nil {
			t.Fatalf("%s: %v", d.Name, d.Err)
		}
	}
	if _, err := s.SealKeys(ctx); err != nil {
		t.Fatal(err)
	}
	return r
}

// A key goes from one machine to the other through the remote, sealed on every
// disk, and the server that has it works on both.
func TestAServerAndItsKeyTravel(t *testing.T) {
	laptop, pc := serverMachines(t)
	setServers(t, laptop, "work", `{"web":{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"`+serverKey+`"}},"prog":{"command":"uvx","args":["a"],"env":{}}}`)
	serve(t, laptop, "work")
	if got := serversOn(t, laptop, "work"); len(got) != 2 || !strings.Contains(got["web"].(map[string]any)["headersHelper"].(string), "ruki-mcp.exe") {
		t.Fatalf("%v", got)
	}
	cycleOf(t, laptop)
	cycleOf(t, pc)
	serve(t, pc, "work")
	if got := serversOn(t, pc, "work"); len(got) != 2 || !strings.Contains(got["web"].(map[string]any)["headersHelper"].(string), pc.Home) {
		t.Errorf("%v", got)
	}
	ids, err := pc.Kept().IDs()
	if err != nil || len(ids) != 1 {
		t.Fatalf("%v, %v", ids, err)
	}
	if k, err := pc.Kept().Load(ids[0]); err != nil || k.Value != serverKey || k.Field != mcpkey.HeaderField("x-api-key") {
		t.Errorf("%v, %v", k, err)
	}
	for _, s := range []Station{laptop, pc} {
		for rel, data := range rootFiles(t, s) {
			if strings.Contains(data, serverKey) {
				t.Errorf("the key is in %s", rel)
			}
		}
		if rootFiles(t, s)["sealed/"+ids[0]+".json"] == "" {
			t.Errorf("not in the root: %v", rootFiles(t, s))
		}
		_ = filepath.WalkDir(filepath.Dir(s.Home), func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return nil //nolint:nilerr // what is gone meanwhile
			}
			if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), serverKey) && !strings.HasSuffix(path, ".exe") {
				t.Errorf("the key is in %s", path)
			}
			return nil
		})
	}
	if keyed, err := pc.KeyedServers(); err != nil || !slices.Equal(keyed, []string{"web"}) {
		t.Errorf("with a key: %v, %v", keyed, err)
	}
	// Sealed again by the other, it is the same file: nothing is sent.
	root, err := pc.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "sealed", ids[0]+".json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if m, err := pc.SealKeys(ctx); err != nil || !slices.Equal(m.Sealed, ids) {
		t.Errorf("%+v, %v", m, err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
		t.Errorf("sealed to other bytes: %s, %v", after, err)
	}
	// A key that came and is altered is not kept, and is said.
	if err := pc.Kept().Forget(ids[0]); err != nil {
		t.Fatal(err)
	}
	for name, altered := range map[string]string{
		"altered":         strings.Replace(string(before), `"sealed": "A`, `"sealed": "B`, 1),
		"a later release": strings.Replace(string(before), `"format": 1`, `"format": 2`, 1),
		"no file of ours": "{}",
	} {
		writeAt(t, path, altered)
		if m, err := pc.SealKeys(ctx); err != nil || !slices.Equal(m.Shut, ids) || len(m.Came) != 0 || altered == string(before) {
			t.Errorf("%s: %+v, %v", name, m, err)
		}
	}
	if _, err := pc.Kept().Load(ids[0]); !errors.Is(err, mcpkey.ErrNotKept) {
		t.Errorf("kept all the same: %v", err)
	}
}

// What adoption declares of a profile whose servers have this program's own form
// is what they stand for: no path of this machine, and the keys by their ids.
func TestAdoptingServersOfItsOwnForm(t *testing.T) {
	laptop, _ := serverMachines(t)
	setServers(t, laptop, "work", `{"web":{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"`+serverKey+`"}},"prog":{"command":"zotero-mcp","args":["serve"],"env":{"A_KEY":"`+serverKey+`"}}}`)
	// Those that are as a person wrote them are adopted as ever.
	d, err := laptop.Proposed()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(d.Profiles, func(p aiconfig.ProfileDecl) bool { return p.Name == ".claude-work" })
	if len(d.Profiles[i].Secrets) != 2 || !strings.Contains(string(d.Profiles[i].MCP["web"]), "${RUKI_MCP_WEB_X_API_KEY}") {
		t.Errorf("%v, %s", d.Profiles[i].Secrets, d.Profiles[i].MCP["web"])
	}
	serve(t, laptop, "work")
	want := readRoot(t, laptop, "profiles/work/mcp.json")
	if d, err = laptop.Proposed(); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(d.Profiles[i].MCP)
	if err != nil || len(d.Profiles[i].Secrets) != 0 {
		t.Fatalf("%v, %v", d.Profiles[i].Secrets, err)
	}
	if strings.Contains(string(got), "ruki-mcp") || strings.Contains(string(got), "RUKI_MCP") || len(mcp.Named(got)) != 2 || !slices.Equal(mcp.Named(got), mcp.Named([]byte(want))) {
		t.Errorf("%s\nand the group has %s", got, want)
	}
	// One more in the open, which no turn has seen yet, is declared as a key that
	// there is: not its value, nor this machine's path.
	web := serversOn(t, laptop, "work")["web"].(map[string]any)
	web["headers"].(map[string]any)["x-more"] = serverKey
	entry, err := json.Marshal(web)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := laptop.plainServer("web", entry); !ok || strings.Contains(string(got), serverKey) || strings.Contains(string(got), "ruki-mcp") ||
		len(mcp.Named(got)) != 1 || mcp.KeyFields(string(got))["header x-more"] != mcp.Old {
		t.Errorf("%v, %s", ok, got)
	}
	// And a look into the machine counts no key where there is none.
	r, err := aiconfig.Inspect(laptop.UserHome, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range r.Profiles {
		if p.MCPSecrets != 0 {
			t.Errorf("%s: %d keys in the open", p.Name, p.MCPSecrets)
		}
	}
}

// What else there is of them on one machine: each step goes on from the last.
func TestTheServersOfAMachine(t *testing.T) {
	laptop, _ := serverMachines(t)
	entry := `{"web":{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"` + serverKey + `"}}}`
	setServers(t, laptop, "work", entry)

	// Copies that Claude Code keeps of a profile's file have the key still: they
	// are counted once there is a key to look for, and nothing more.
	backups := filepath.Join(laptop.UserHome, ".claude-work", "backups")
	writeAt(t, filepath.Join(backups, ".claude.json.backup.1"), entry)
	writeAt(t, filepath.Join(backups, ".claude.json.backup.2"), `{}`)
	if n, err := laptop.PlainCopies(); err != nil || n != 0 {
		t.Errorf("with none kept: %d, %v", n, err)
	}
	serve(t, laptop, "work")
	if n, err := laptop.PlainCopies(); err != nil || n != 1 {
		t.Errorf("%d, %v", n, err)
	}

	// A root that lost the sealed keys, or a new one, has them again from the
	// copy kept here.
	root, err := laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "sealed")); err != nil {
		t.Fatal(err)
	}
	if m, err := laptop.SealKeys(ctx); err != nil || len(m.Sealed) != 1 {
		t.Errorf("%+v, %v", m, err)
	}
	if m, err := laptop.SealKeys(ctx); err != nil || len(m.Sealed)+len(m.Came)+len(m.Shut) != 0 {
		t.Errorf("and again: %+v, %v", m, err)
	}

	// The default profile's file is beside its folder, and its commands name no
	// profile.
	t.Setenv(mcptest.HomeVar, laptop.UserHome)
	setServers(t, laptop, "default", entry)
	serve(t, laptop, "default")
	if got := serversOn(t, laptop, "default"); got["web"].(map[string]any)["headersHelper"] == nil {
		t.Errorf("%v", got)
	}
	if ids, err := laptop.Kept().IDs(); err != nil || len(ids) != 1 {
		t.Errorf("one key of two profiles is kept as %v, %v", ids, err)
	}

	if err := os.Remove(filepath.Join(Installed(), "Programs", "ruki-station", "ruki-mcp.exe")); err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.ServersTurn("work", nil); !errors.Is(err, ErrNoHelper) {
		t.Errorf("%v", err)
	}
}

// One key of several profiles, changed in one: the others are said, and have the
// later one at the owner's word. The earlier one, which nothing names then, goes
// at another.
func TestAKeyChangedInOneProfile(t *testing.T) {
	laptop, _ := serverMachines(t)
	t.Setenv(mcptest.HomeVar, laptop.UserHome)
	entry := `{"web":{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"` + serverKey + `"}},"prog":{"command":"uvx","args":["a"]}}`
	for _, id := range []string{"work", "default"} {
		setServers(t, laptop, id, entry)
		serve(t, laptop, id)
	}
	if b, err := laptop.KeysBehind(ctx); err != nil || len(b) != 0 {
		t.Errorf("%+v, %v", b, err)
	}
	earlier, err := laptop.Kept().IDs()
	if err != nil || len(earlier) != 1 {
		t.Fatalf("%v, %v", earlier, err)
	}
	if err := laptop.ForgetKey(ctx, earlier[0]); !errors.Is(err, ErrNamed) {
		t.Errorf("forgotten in use: %v", err)
	}
	setServers(t, laptop, "work", strings.Replace(entry, serverKey, serverKey+"-anew", 1))
	serve(t, laptop, "work")
	behind, err := laptop.KeysBehind(ctx)
	if err != nil || len(behind) != 1 || behind[0].Server != "web" || !slices.Equal(behind[0].Profiles, []string{"default"}) || !slices.Equal(behind[0].Changed, []string{"work"}) {
		t.Fatalf("%+v, %v", behind, err)
	}
	w := laptop.WhatWaits(ctx, ".claude-work", time.Now())
	if !slices.Equal(w.Servers.Behind, []string{"web"}) || !slices.Equal(w.Servers.Sealed, []string{"web"}) || len(w.Unread) != 0 {
		t.Errorf("told: %+v, unread %v", w.Servers, w.Unread)
	}
	if err := w.Remember(); err != nil {
		t.Fatal(err)
	}
	if w := laptop.WhatWaits(ctx, ".claude-work", time.Now()); len(w.Servers.Sealed) != 0 || len(w.Servers.Behind) != 1 {
		t.Errorf("told again: %+v", w.Servers)
	}
	if _, err := laptop.KeyEverywhere(ctx, "00000000"); !errors.Is(err, ErrNoCode) {
		t.Errorf("%v", err)
	}
	if _, err := laptop.KeyEverywhere(ctx, behind[0].Code()); err != nil {
		t.Fatal(err)
	}
	serve(t, laptop, "default")
	if b, err := laptop.KeysBehind(ctx); err != nil || len(b) != 0 {
		t.Errorf("still: %+v, %v", b, err)
	}
	for _, id := range []string{"work", "default"} {
		h := strings.Fields(serversOn(t, laptop, id)["web"].(map[string]any)["headersHelper"].(string))
		if k, err := laptop.Kept().Load(h[len(h)-1]); err != nil || k.Value != serverKey+"-anew" {
			t.Errorf("%s: %v, %v", id, k, err)
		}
	}
	if left, err := laptop.KeysUnnamed(); err != nil || !slices.Equal(left, earlier) {
		t.Errorf("unnamed: %v, %v", left, err)
	}
	if err := laptop.ForgetKey(ctx, earlier[0]); err != nil {
		t.Fatal(err)
	}
	if rootFiles(t, laptop)["sealed/"+earlier[0]+".json"] != "" {
		t.Error("it is in the root still")
	}
}
