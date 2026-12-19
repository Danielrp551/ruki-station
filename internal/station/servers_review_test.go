package station

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/mcp"
	"github.com/Danielrp551/ruki-station/internal/mcp/mcptest"
	"github.com/Danielrp551/ruki-station/internal/mcpkey"
	"github.com/Danielrp551/ruki-station/internal/notices"
)

// What the independent review of this step's code found of the station (research
// 56), and what its mutations asked for.

const webServer = `{"web":{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"` + serverKey + `"}}}`

// onlyKey is the one key kept on s.
func onlyKey(t *testing.T, s Station) string {
	t.Helper()
	ids, err := s.Kept().IDs()
	if err != nil || len(ids) != 1 {
		t.Fatalf("%v, %v", ids, err)
	}
	return ids[0]
}

// serversTold is what the start of a session says of the servers, remembered.
func serversTold(t *testing.T, s Station) (notices.Servers, error) {
	t.Helper()
	add, remember, err := s.serversWait(ctx)
	var w notices.Waiting
	if add != nil {
		add(&w)
	}
	if remember != nil {
		if err := remember(); err != nil {
			t.Fatal(err)
		}
	}
	return w.Servers, err
}

// 7: a copy of a key that is damaged is made again from the other.
func TestAKeyWithOneGoodCopy(t *testing.T) {
	laptop, pc := serverMachines(t)
	setServers(t, laptop, "work", webServer)
	serve(t, laptop, "work")
	cycleOf(t, laptop)
	cycleOf(t, pc)
	// A person's turn opens what came before it, so the server has its key.
	if _, err := pc.RunServers(ctx, "work", mcp.Options{Yes: true}); err != nil {
		t.Fatal(err)
	}
	if h, _ := serversOn(t, pc, "work")["web"].(map[string]any)["headersHelper"].(string); !strings.Contains(h, "ruki-mcp.exe") {
		t.Fatalf("the first turn did not write it: %v", serversOn(t, pc, "work"))
	}
	id := onlyKey(t, pc)
	root, err := pc.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	kept, sealed := filepath.Join(pc.Home, "config", "kept", id+".json"), filepath.Join(root, "sealed", id+".json")
	read := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	good := read(sealed)
	zeros := string(make([]byte, 200))

	writeAt(t, kept, zeros)
	if m, err := pc.MoveKeys(root); err != nil || !slices.Equal(m.Came, []string{id}) || len(m.Shut) != 0 {
		t.Errorf("the kept one in zeros: %+v, %v", m, err)
	}
	if k, err := pc.Kept().Load(id); err != nil || k.Value != serverKey {
		t.Errorf("%v, %v", k, err)
	}
	for _, bad := range []string{zeros, "{}", strings.Replace(good, `"sealed": "A`, `"sealed": "B`, 1)} {
		writeAt(t, sealed, bad)
		if m, err := pc.MoveKeys(root); err != nil || !slices.Equal(m.Sealed, []string{id}) || read(sealed) != good {
			t.Errorf("the sealed one damaged: %+v, %v", m, err)
		}
	}
	// One that a later release wrote is not damaged, and this one leaves it.
	later := strings.Replace(good, `"format": 1`, `"format": 2`, 1)
	writeAt(t, sealed, later)
	if m, err := pc.MoveKeys(root); err != nil || len(m.Sealed)+len(m.Came)+len(m.Shut) != 0 || read(sealed) != later {
		t.Errorf("a later release's: %+v, %v", m, err)
	}
	// One that is in neither has still to come: there is nothing to say of it.
	for _, path := range []string{kept, sealed} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if m, err := pc.MoveKeys(root); err != nil || len(m.Sealed)+len(m.Came)+len(m.Shut) != 0 {
		t.Errorf("in neither: %+v, %v", m, err)
	}
	writeAt(t, sealed, later)
	// With none good, both stay as they are, and it is said.
	writeAt(t, kept, zeros)
	if m, err := pc.MoveKeys(root); err != nil || !slices.Equal(m.Shut, []string{id}) || read(sealed) != later || read(kept) != zeros {
		t.Errorf("none good: %+v, %v", m, err)
	}
}

// 12: until somebody says yes to a profile, neither the cycle nor a session's
// start looks into it, nor starts Claude Code.
func TestNothingIsAskedBeforeAYes(t *testing.T) {
	laptop, _ := serverMachines(t)
	setServers(t, laptop, "work", webServer)
	if err := laptop.BeginServers(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	asked := 0
	if out, ok := laptop.serversOf(ctx, "work", func() error { asked++; return errors.New("cannot be asked") }); ok || asked != 0 {
		t.Errorf("asked %d times, and said: %+v", asked, out)
	}
	writeAt(t, serversFile(laptop, "work"), "{")
	if told, err := serversTold(t, laptop); err != nil || len(told.Asks)+len(told.Left) != 0 {
		t.Errorf("%+v, %v", told, err)
	}
	// Nor is Claude Code asked of at rest, and it is once there is a server to bring.
	setServers(t, laptop, "work", webServer)
	serve(t, laptop, "work")
	for _, want := range []int{0, 1} {
		asked = 0
		if _, ok := laptop.serversOf(ctx, "work", func() error { asked++; return errors.New("cannot be asked") }); !ok || asked != want {
			t.Errorf("asked %d times, want %d", asked, want)
		}
		servers := serversOn(t, laptop, "work")
		servers["more"] = map[string]any{"type": "http", "url": "https://m.example/mcp"}
		data, err := json.Marshal(servers)
		if err != nil {
			t.Fatal(err)
		}
		setServers(t, laptop, "work", string(data))
	}
	if _, err := laptop.GiveServersBack(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	if told, err := serversTold(t, laptop); err != nil || len(told.Sealed)+len(told.Sent) != 0 {
		t.Errorf("given back: %+v, %v", told, err)
	}
}

// 9: what is told once is not told again for a file that did not read once.
func TestWhatWasToldStaysTold(t *testing.T) {
	laptop, _ := serverMachines(t)
	setServers(t, laptop, "work", `{"web":`+webServer[len(`{"web":`):len(webServer)-1]+`,"odd":{"type":"http","url":"https://o.example/mcp?api_key=`+serverKey+`"}}`)
	serve(t, laptop, "work")
	first, err := serversTold(t, laptop)
	if err != nil || !slices.Equal(first.Sealed, []string{"web"}) || !slices.Equal(first.Sent, []string{"web"}) || !slices.Equal(first.Left, []string{"odd"}) {
		t.Errorf("%+v, %v", first, err)
	}
	none := func(when string) {
		t.Helper()
		if told, err := serversTold(t, laptop); err != nil || len(told.Sealed)+len(told.Sent)+len(told.Left) != 0 {
			t.Errorf("%s: %+v, %v", when, told, err)
		}
	}
	none("again")
	data, err := os.ReadFile(serversFile(laptop, "work"))
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, serversFile(laptop, "work"), "{")
	if _, err := serversTold(t, laptop); err == nil {
		t.Error("a file that does not read is not said")
	}
	writeAt(t, serversFile(laptop, "work"), string(data))
	none("after a file that did not read")
}

// 9: two accounts of one service are right, and asked of once.
func TestTwoAccountsOfOneService(t *testing.T) {
	laptop, _ := serverMachines(t)
	t.Setenv(mcptest.HomeVar, laptop.UserHome)
	for _, id := range []string{"work", "default"} {
		setServers(t, laptop, id, webServer)
		serve(t, laptop, id)
	}
	for _, next := range []string{"-of-work", "-of-work-since"} {
		setServers(t, laptop, "work", strings.Replace(webServer, serverKey, serverKey+next, 1))
		serve(t, laptop, "work")
	}
	behind, err := laptop.KeysBehind(ctx)
	if err != nil || len(behind) != 1 {
		t.Fatalf("%+v, %v", behind, err)
	}
	if _, err := laptop.KeysApart(ctx, "00000000"); !errors.Is(err, ErrNoCode) {
		t.Errorf("%v", err)
	}
	if b, err := laptop.KeysApart(ctx, behind[0].Code()); err != nil || !slices.Equal(b.Profiles, []string{"default"}) {
		t.Errorf("%+v, %v", b, err)
	}
	if told, err := serversTold(t, laptop); err != nil || len(told.Behind) != 0 {
		t.Errorf("asked of still: %+v, %v", told, err)
	}
	// The account of work has a new key: the other's is another's still.
	setServers(t, laptop, "work", strings.Replace(webServer, serverKey, serverKey+"-of-work-anew", 1))
	serve(t, laptop, "work")
	if b, err := laptop.KeysBehind(ctx); err != nil || len(b) != 0 {
		t.Errorf("%+v, %v", b, err)
	}
	// A key for another address is another server's, and behind nothing.
	setServers(t, laptop, "default", strings.NewReplacer("h.example", "g.example", serverKey, serverKey+"-there").Replace(webServer))
	setServers(t, laptop, "work", strings.Replace(webServer, serverKey, serverKey+"-of-work-anew", 1))
	serve(t, laptop, "default")
	if b, err := laptop.KeysBehind(ctx); err != nil || len(b) != 0 {
		t.Errorf("of another address: %+v, %v", b, err)
	}
}

// A key changed together with the address is no later one of the earlier.
func TestAKeyForAnotherAddressIsNoLaterOne(t *testing.T) {
	laptop, _ := serverMachines(t)
	t.Setenv(mcptest.HomeVar, laptop.UserHome)
	for _, id := range []string{"work", "default"} {
		setServers(t, laptop, id, webServer)
		serve(t, laptop, id)
	}
	setServers(t, laptop, "work", strings.NewReplacer("h.example", "g.example", serverKey, serverKey+"-there").Replace(webServer))
	serve(t, laptop, "work")
	if b, err := laptop.KeysBehind(ctx); err != nil || len(b) != 0 {
		t.Errorf("%+v, %v", b, err)
	}
}

// 9 and 17: a key that does not open is asked for until it is typed, and one
// typed for a server that has another by then is said to be left.
func TestAKeyThatIsTypedAgain(t *testing.T) {
	laptop, _ := serverMachines(t)
	setServers(t, laptop, "work", webServer)
	serve(t, laptop, "work")
	id := onlyKey(t, laptop)
	root, err := laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(laptop.Home, "config", "kept", id+".json"), "{}")
	if err := os.Remove(filepath.Join(root, "sealed", id+".json")); err != nil {
		t.Fatal(err)
	}
	if told, err := serversTold(t, laptop); err != nil || !told.Shut {
		t.Errorf("%+v, %v", told, err)
	}
	places, err := laptop.KeyPlaces("web", nil)
	if err != nil || len(places) != 1 {
		t.Fatalf("%+v, %v", places, err)
	}
	if given, err := laptop.GiveKey(ctx, places[0], serverKey+"-again"); err != nil || !slices.Equal(given, []string{"work"}) {
		t.Errorf("%v, %v", given, err)
	}
	serve(t, laptop, "work")
	if told, err := serversTold(t, laptop); err != nil || told.Shut {
		t.Errorf("asked for still: %+v, %v", told, err)
	}
	list := readRoot(t, laptop, "profiles/work/mcp.json")
	if given, err := laptop.GiveKey(ctx, places[0], serverKey+"-late"); err != nil || len(given) != 0 || readRoot(t, laptop, "profiles/work/mcp.json") != list {
		t.Errorf("over one that came meanwhile: %v, %v", given, err)
	}
}

// 8: the key of a server that is this machine's own is in no list, and is not
// forgotten while its entry names it.
func TestAKeyOfThisMachineAlone(t *testing.T) {
	laptop, pc := serverMachines(t)
	setServers(t, laptop, "work", webServer)
	serve(t, laptop, "work")
	cycleOf(t, laptop)
	cycleOf(t, pc)
	own := strings.NewReplacer("/mcp", "/own", serverKey, serverKey+"-own").Replace(webServer)
	setServers(t, pc, "work", own)
	r, err := pc.RunServers(ctx, "work", mcp.Options{Yes: true})
	if err != nil || len(r.Steps) != 1 || r.Steps[0].Why != mcp.TwoOfOneName {
		t.Fatalf("%+v, %v", r, err)
	}
	if _, _, err := pc.AnswerServer(ctx, r.Steps[0].Code("work"), mcp.TakeHere); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.RunServers(ctx, "work", mcp.Options{}); err != nil {
		t.Fatal(err)
	}
	h := strings.Fields(serversOn(t, pc, "work")["web"].(map[string]any)["headersHelper"].(string))
	id := h[len(h)-1]
	if k, err := pc.Kept().Load(id); err != nil || k.Value != serverKey+"-own" {
		t.Errorf("%v, %v", k, err)
	}
	if left, err := pc.KeysUnnamed(); err != nil || len(left) != 0 {
		t.Errorf("%v, %v", left, err)
	}
	if err := pc.ForgetKey(ctx, id); !errors.Is(err, ErrNamed) {
		t.Errorf("%v", err)
	}
	if rootFiles(t, pc)["sealed/"+id+".json"] != "" || strings.Contains(readRoot(t, pc, "profiles/work/mcp.json"), "/own") {
		t.Error("it went to the group")
	}
}

// A code is for what waits in its own profile.
func TestACodeIsOfOneProfile(t *testing.T) {
	laptop, _ := serverMachines(t)
	t.Setenv(mcptest.HomeVar, laptop.UserHome)
	other := strings.Replace(webServer, "/mcp", "/other", 1)
	for _, id := range []string{"work", "default"} {
		setServers(t, laptop, id, webServer)
		serve(t, laptop, id)
		list := filepath.FromSlash(serversList(id))
		root, err := laptop.Config().Root()
		if err != nil {
			t.Fatal(err)
		}
		writeAt(t, filepath.Join(root, list), strings.Replace(readRoot(t, laptop, serversList(id)), "h.example/mcp", "h.example/there", 1))
		setServers(t, laptop, id, other)
	}
	waits := func() map[string]string {
		now, err := laptop.ServersNow(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, n := range now {
			for _, d := range n.Result.Steps {
				if d.What == mcp.Wait {
					out[n.ID] = d.Code(n.ID)
				}
			}
		}
		return out
	}
	codes := waits()
	if len(codes) != 2 {
		t.Fatalf("%v", codes)
	}
	for _, id := range []string{"work", "default"} {
		if got, _, err := laptop.AnswerServer(ctx, codes[id], mcp.TakeHere); err != nil || got != id {
			t.Errorf("%s: %s, %v", id, got, err)
		}
	}
}

// 10: an entry of this program's own that was changed by hand is proposed for no
// new group, and is said.
func TestAnEntryChangedByHandIsNotAdopted(t *testing.T) {
	laptop, _ := serverMachines(t)
	setServers(t, laptop, "work", webServer[:len(webServer)-1]+`,"prog":{"command":"zotero-mcp","args":["serve"],"env":{"A_KEY":"`+serverKey+`"}}}`)
	serve(t, laptop, "work")
	all := serversOn(t, laptop, "work")
	delete(all["prog"].(map[string]any), "env")
	web := all["web"].(map[string]any)
	web["headersHelper"] = strings.Replace(web["headersHelper"].(string), " headers ", " headers -v ", 1)
	data, err := json.Marshal(all)
	if err != nil {
		t.Fatal(err)
	}
	setServers(t, laptop, "work", string(data))
	d, err := laptop.Proposed()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(d.Profiles, func(p aiconfig.ProfileDecl) bool { return p.Name == ".claude-work" })
	if p := d.Profiles[i]; len(p.MCP) != 0 || len(p.Secrets) != 0 {
		t.Errorf("%v, %v", p.MCP, p.Secrets)
	}
	said := strings.Join(d.Warnings, "\n")
	for _, name := range []string{"prog", "web"} {
		if !strings.Contains(said, "the MCP server "+name+" was changed by hand") {
			t.Errorf("%s is not said: %s", name, said)
		}
	}
}

// 15: what leaves a group waits for a turn over a profile's servers.
func TestALeaveWaitsForATurn(t *testing.T) {
	laptop, _ := serverMachines(t)
	setServers(t, laptop, "work", webServer)
	serve(t, laptop, "work")
	turn, err := laptop.ServersTurn("work", nil)
	if err != nil {
		t.Fatal(err)
	}
	l, err := lockfile.Acquire(filepath.Join(turn.Dir, "servers.lock"))
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan time.Time, 1)
	go func() {
		time.Sleep(time.Second)
		ended <- time.Now()
		_ = l.Release()
	}()
	laptop.Config().letRunsEnd()
	select {
	case <-ended:
	default:
		t.Error("it did not wait")
	}
}

// 16: a key with a sign that Go's JSON escapes is found in a copy of Claude
// Code's, which does not; and copies that two profiles share are counted once.
func TestCopiesWithAKeyAreCounted(t *testing.T) {
	laptop, _ := serverMachines(t)
	const odd = "Zk4Tq9Lw2&Xc7<Vb1>N-made-up"
	setServers(t, laptop, "work", strings.Replace(webServer, serverKey, odd, 1))
	serve(t, laptop, "work")
	if k, err := laptop.Kept().Load(onlyKey(t, laptop)); err != nil || k.Value != odd {
		t.Fatalf("%v, %v", k, err)
	}
	copies := filepath.Join(laptop.UserHome, ".claude-work", "backups")
	writeAt(t, filepath.Join(copies, ".claude.json.backup.1"), `{"x":"`+odd+`"}`)
	writeAt(t, filepath.Join(copies, ".claude.json.backup.2"), `{"x":"another"}`)
	if n, err := laptop.PlainCopies(); err != nil || n != 1 {
		t.Errorf("%d, %v", n, err)
	}
	folderLink(t, filepath.Join(laptop.UserHome, ".claude", "backups"), copies)
	if n, err := laptop.PlainCopies(); err != nil || n != 1 {
		t.Errorf("shared by two: %d, %v", n, err)
	}
	if _, err := laptop.Kept().Load(mcpkey.NewID()); !errors.Is(err, mcpkey.ErrNotKept) {
		t.Errorf("%v", err)
	}
}

// 19: the cycle's time for the servers is its own, and no more than what is left
// of the task's; and a person's command that asks for the group goes before it.
func TestTheServersOfACycleHaveAnEnd(t *testing.T) {
	laptop, _ := serverMachines(t)
	setServers(t, laptop, "work", `{"one":{"type":"http","url":"https://o.example/mcp"}}`)
	serve(t, laptop, "work")
	setServers(t, laptop, "work", webServer)
	writeAt(t, filepath.Join(laptop.Config().appliedPath(), "work", "state.json"), `{"version":1,"state":{},"applied":"2026-12-13T00:00:00Z"}`)
	if _, err := laptop.SetLoop(ctx, "work", true); err != nil {
		t.Fatal(err)
	}
	// A profile whose settings the cycle never applied is in none: it is said so.
	state := filepath.Join(laptop.Config().appliedPath(), "work", "state.json")
	for _, want := range []bool{true, false} {
		now, err := laptop.ServersNow(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range now {
			if n.Looped != (want && n.ID == "work") {
				t.Errorf("%s in the cycle: %v, with it applied %v", n.ID, n.Looped, want)
			}
		}
		writeAt(t, state, `{"version":1,"state":{}}`)
	}
	writeAt(t, state, `{"version":1,"state":{},"applied":"2026-12-13T00:00:00Z"}`)
	cycle := func(began time.Time) (over []string) {
		t.Helper()
		if _, err := laptop.ServersLoop(ctx, began, func(context.Context) error { return errors.New("cannot be asked") }, func(s Servers) { over = append(over, s.ID) }); err != nil {
			t.Fatal(err)
		}
		return over
	}
	if over := cycle(time.Now()); !slices.Equal(over, []string{"work"}) {
		t.Fatalf("the cycle goes over %v", over)
	}
	if over := cycle(time.Now().Add(-taskTime)); len(over) != 0 {
		t.Errorf("at the task's end it goes over %v", over)
	}
	was := serversTime
	serversTime = 0
	over := cycle(time.Now())
	if serversTime = was; len(over) != 0 {
		t.Errorf("with its time out it goes over %v", over)
	}
	// Its own request is none to a process: this is another's.
	writeAt(t, laptop.Config().stopPath(), fmt.Sprintf(`{"pid":%d,"at":%d}`, os.Getpid()+1, time.Now().Unix()))
	if over := cycle(time.Now()); len(over) != 0 {
		t.Errorf("with a person waiting it goes over %v", over)
	}
}

// 19: a server that two machines changed apart is said.
func TestAConflictIsSaid(t *testing.T) {
	laptop, _ := serverMachines(t)
	setServers(t, laptop, "work", `{"web":{"type":"http","url":"https://h.example/mcp"}}`)
	serve(t, laptop, "work")
	root, err := laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(root, filepath.FromSlash(serversList("work"))),
		`{"$ruki":{"conflicts":{"/web":{"generation":1,"values":[{"value":{"type":"http","url":"https://a.example/mcp"}},{"value":{"type":"http","url":"https://b.example/mcp"}}]}}}}`)
	if told, err := serversTold(t, laptop); err != nil || !slices.Equal(told.Asks, []string{"web"}) {
		t.Errorf("%+v, %v", told, err)
	}
}
