package station

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/mcp"
	"github.com/Danielrp551/ruki-station/internal/mcpkey"
)

// What the first trial of this step on two real machines found (research 57).

// stepOf is what r does of the server name.
func stepOf(t *testing.T, r mcp.Result, name string) mcp.Done {
	t.Helper()
	i := slices.IndexFunc(r.Steps, func(d mcp.Done) bool { return d.Name == name })
	if i < 0 {
		t.Fatalf("nothing of %s: %+v", name, r.Steps)
	}
	return r.Steps[i]
}

// A machine keeps the keys of the profiles somebody said yes to on it, and no
// other's: what came of those stays sealed. A look before a yes tells what the
// yes would do, its key included, and keeps none.
func TestNoKeyIsKeptBeforeAYes(t *testing.T) {
	laptop, pc := serverMachines(t)
	setServers(t, laptop, "work", webServer)
	serve(t, laptop, "work")
	place, err := mcpkey.Origin("https://h.example/mcp")
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := mcpkey.New(mcpkey.HeaderField("x-api-key"), place, serverKey+"-of-default")
	if err != nil {
		t.Fatal(err)
	}
	another := mcpkey.NewID()
	if err := laptop.Kept().Save(another, theirs); err != nil {
		t.Fatal(err)
	}
	from, err := laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(from, filepath.FromSlash(serversList("default"))), `{"web":{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":{"$ruki":{"secret":"`+another+`"}}}}}`)
	if m, err := laptop.SealKeys(ctx); err != nil || !slices.Equal(m.Sealed, []string{another}) {
		t.Fatalf("%+v, %v", m, err)
	}
	cycleOf(t, laptop) // which writes a list changed by hand as the group has them
	cycleOf(t, laptop)
	cycleOf(t, pc)
	kept := func() []string {
		t.Helper()
		ids, err := pc.Kept().IDs()
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}
	preview := func() mcp.Done {
		t.Helper()
		now, err := pc.ServersNow(ctx)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(now, func(n ServersNow) bool { return n.ID == "work" })
		return stepOf(t, now[i].Result, "web")
	}
	moved, err := pc.ServersLoop(ctx, time.Now(), func(context.Context) error { return nil }, func(s Servers) { t.Errorf("done: %+v", s) })
	if err != nil || len(moved.Came)+len(moved.Shut)+len(moved.Sealed) != 0 {
		t.Errorf("a cycle before a yes: %+v, %v", moved, err)
	}
	if d := preview(); d.What != mcp.Write || len(kept()) != 0 {
		t.Errorf("a look before a yes: %v (%s), and keeps %v", d.What, d.Why, kept())
	}

	// One that does not open is said to be away, as the yes would find it.
	root, err := pc.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"work", "default"} {
		list, err := declaredList(root, serversList(at))
		if err != nil {
			t.Fatal(err)
		}
		id := mcp.Named(list)[0]
		path := filepath.Join(root, "sealed", id+".json")
		good, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		writeAt(t, path, strings.Replace(string(good), `"sealed": "A`, `"sealed": "B`, 1))
		want := mcp.Wait
		if at != "work" {
			want = mcp.Write
		}
		if d := preview(); d.What != want || (want == mcp.Wait && d.Why != mcp.NoKeyYet) {
			t.Errorf("with the key of %s altered: %v (%s)", at, d.What, d.Why)
		}
		writeAt(t, path, string(good))
	}

	// A yes to one that the group has no list for brings no other's.
	list := filepath.Join(root, filepath.FromSlash(serversList("work")))
	had, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(list); err != nil {
		t.Fatal(err)
	}
	if m, err := pc.SealKeys(ctx, "work"); err != nil || len(m.Came) != 0 {
		t.Errorf("with no list: %+v, %v", m, err)
	}
	writeAt(t, list, string(had))

	if _, err := pc.RunServers(ctx, "work", mcp.Options{Yes: true}); err != nil {
		t.Fatal(err)
	}
	id := onlyKey(t, pc)
	if k, err := pc.Kept().Load(id); err != nil || k.Value != serverKey {
		t.Errorf("the key of the one said yes to: %v, %v", k, err)
	}
	// From then on what comes of it is kept by the cycle, and nothing of the other.
	setServers(t, laptop, "work", strings.Replace(webServer, serverKey, serverKey+"-anew", 1))
	serve(t, laptop, "work")
	cycleOf(t, laptop)
	cycleOf(t, pc)
	if moved, err := pc.ServersLoop(ctx, time.Now(), func(context.Context) error { return nil }, func(Servers) {}); err != nil || len(moved.Came) != 1 {
		t.Errorf("a cycle after the yes: %+v, %v", moved, err)
	}
	values := map[string]bool{}
	for _, id := range kept() {
		k, err := pc.Kept().Load(id)
		if err != nil {
			t.Fatal(err)
		}
		values[k.Value] = true
	}
	if len(values) != 2 || !values[serverKey] || !values[serverKey+"-anew"] {
		t.Errorf("%d keys kept, the other profile's among them: %v", len(values), values[serverKey+"-of-default"])
	}
}

// A machine that enables no profile keeps no key, and its cycle goes on.
func TestNoKeyOfAMachineWithNoProfile(t *testing.T) {
	laptop, pc := serverMachines(t)
	setServers(t, laptop, "work", webServer)
	serve(t, laptop, "work")
	cycleOf(t, laptop)
	cycleOf(t, pc)
	root, machine, err := pc.ConfigDeclarations()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(profilesFile(machine)))); err != nil {
		t.Fatal(err)
	}
	if m, err := pc.MoveKeys(root); err != nil || len(m.Came)+len(m.Shut)+len(m.Sealed) != 0 {
		t.Errorf("%+v, %v", m, err)
	}
	id := mcp.Named([]byte(rootFiles(t, pc)[serversList("work")]))[0]
	if _, err := pc.Kept().Load(id); !errors.Is(err, mcpkey.ErrNotKept) {
		t.Errorf("kept: %v", err)
	}
}

// Where the group has no list of a profile, a look tells what the first yes does
// with each server that it has, and begins none.
func TestTheFirstYesToAListIsToldWhole(t *testing.T) {
	laptop, _ := serverMachines(t)
	setServers(t, laptop, "work", webServer)
	root, err := laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(serversList("work")))); err != nil {
		t.Fatal(err)
	}
	r, err := laptop.ServersFirst(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	if d := stepOf(t, r, "web"); r.NoList || d.What != mcp.Capture || !d.Live.Open {
		t.Errorf("%+v", r)
	}
	if rootFiles(t, laptop)[serversList("work")] != "" {
		t.Error("a look began the list")
	}
	done, err := laptop.RunServers(ctx, "work", mcp.Options{Yes: true})
	if d := stepOf(t, done, "web"); err != nil || d.What != mcp.Capture || !d.Did || d.Sealed != 1 {
		t.Errorf("%+v, %v", done, err)
	}
}

// A server that came and was taken out where it came from, before its owner was
// told either, is told as that: not as one that is here.
func TestAServerThatPassedIsTold(t *testing.T) {
	laptop, pc := serverMachines(t)
	setServers(t, laptop, "work", webServer)
	serve(t, laptop, "work")
	if _, err := serversTold(t, laptop); err != nil {
		t.Fatal(err)
	}
	cycleOf(t, laptop)
	cycleOf(t, pc)
	serve(t, pc, "work")
	if len(serversOn(t, pc, "work")) != 1 {
		t.Fatal("it did not come")
	}
	setServers(t, laptop, "work", `{}`)
	now, err := laptop.ServersNow(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range now {
		for _, d := range n.Result.Steps {
			if d.What == mcp.Wait { // the only one that goes asks
				if _, _, err := laptop.AnswerServer(ctx, d.Code(n.ID), mcp.TakeLive); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	cycleOf(t, laptop)
	cycleOf(t, pc)
	serve(t, pc, "work")
	if len(serversOn(t, pc, "work")) != 0 {
		t.Fatal("it did not go")
	}
	told, err := serversTold(t, pc)
	if err != nil || !slices.Equal(told.Passed, []string{"web"}) || len(told.Came)+len(told.Starts)+len(told.Went)+len(told.Asks) != 0 {
		t.Errorf("on the other machine: %+v, %v", told, err)
	}
	if told, err := serversTold(t, laptop); err != nil || !slices.Equal(told.Gone, []string{"web"}) || len(told.Sent) != 0 {
		t.Errorf("on the one it was taken out of: %+v, %v", told, err)
	}
}

// A profile whose servers no cycle brought together for a day is told of, by the
// time of its last turn, once a session saw the same before. One with no yes, or
// done since, is not.
func TestServersThatNoCycleBringsTogether(t *testing.T) {
	laptop, _ := serverMachines(t)
	setServers(t, laptop, "work", webServer)
	if err := laptop.BeginServers(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	serve(t, laptop, "work")
	stopped := func(at time.Time) []string {
		t.Helper()
		saw := laptop.readSeen()
		out := laptop.serversStopped(saw, at)
		saw.keep()
		return out
	}
	day := began.Add(staleAfter + time.Hour)
	if got := stopped(began.Add(time.Hour)); len(got) != 0 {
		t.Errorf("within the day: %v", got)
	}
	if got := stopped(day); len(got) != 0 {
		t.Errorf("seen for the first time, as after a night off: %v", got)
	}
	if got := stopped(day.Add(seenAgain + time.Minute)); !slices.Equal(got, []string{"work"}) {
		t.Errorf("seen again in a while: %v", got)
	}
	turn, err := laptop.ServersTurn("work", nil)
	if err != nil {
		t.Fatal(err)
	}
	turn.Finds, turn.Now = nil, func() time.Time { return day.Add(2 * seenAgain) }
	if _, err := turn.Run(ctx, mcp.Options{}); err != nil {
		t.Fatal(err)
	}
	if got := stopped(day.Add(3 * seenAgain)); len(got) != 0 {
		t.Errorf("done since: %v", got)
	}
}

// And it reaches what a session says as it starts. One whose turns never ended
// whole counts from its yes, and not from the beginning of time.
func TestServersThatNoCycleBringsTogetherAreSaid(t *testing.T) {
	laptop, _ := serverMachines(t)
	now := time.Now()
	for id, at := range map[string]time.Time{"work": now.Add(-staleAfter - time.Hour), "default": now.Add(-time.Hour)} {
		setServers(t, laptop, id, webServer)
		turn, err := laptop.ServersTurn(id, nil)
		if err != nil {
			t.Fatal(err)
		}
		turn.Finds, turn.Claude, turn.Now = nil, takesServers{}, func() time.Time { return at }
		if id == "default" {
			turn.Claude = failing{}
		}
		if _, err := turn.Run(ctx, mcp.Options{Yes: true}); err != nil {
			t.Fatal(err)
		}
		if told, err := turn.Told(); err != nil || told.Ended.IsZero() != (id == "default") {
			t.Fatalf("%s ended at %v, %v", id, told.Ended, err)
		}
	}
	cycleOf(t, laptop) // the group itself is well
	if w := laptop.WhatWaits(ctx, "x", now); len(w.ServersStopped) != 0 {
		t.Errorf("seen for the first time: %v", w.ServersStopped)
	}
	if w := laptop.WhatWaits(ctx, "x", now.Add(seenAgain+time.Minute)); !slices.Equal(w.ServersStopped, []string{"work"}) || len(w.Unread) != 0 {
		t.Errorf("seen again: %v, unread %v", w.ServersStopped, w.Unread)
	}
}

// A turn that could not do something is no turn that ended whole: its profile is
// told of when it goes on so, and a key that is in the file still is not said to
// be kept apart.
func TestAServerThatCannotBeWritten(t *testing.T) {
	laptop, _ := serverMachines(t)
	setServers(t, laptop, "work", `{}`)
	serve(t, laptop, "work")
	setServers(t, laptop, "work", webServer)
	began := time.Now()
	turn, err := laptop.ServersTurn("work", nil)
	if err != nil {
		t.Fatal(err)
	}
	turn.Finds, turn.Claude, turn.Now = nil, failing{}, func() time.Time { return began.Add(48 * time.Hour) }
	r, err := turn.Run(ctx, mcp.Options{})
	if d := stepOf(t, r, "web"); err != nil || d.Err == nil {
		t.Fatalf("%+v, %v", d, err)
	}
	told, err := turn.Told()
	if err != nil || told.Ended.After(began.Add(time.Hour)) || slices.ContainsFunc(told.News, func(n mcp.News) bool { return n.Kind == mcp.Sealed }) {
		t.Errorf("ended %v, told %+v, %v", told.Ended, told.News, err)
	}
	turn.Claude = mcp.CLI{Exe: laptop.ClaudeCode(), Profile: filepath.Dir(serversFile(laptop, "work")), Dir: laptop.PluginCalls()}
	if _, err := turn.Run(ctx, mcp.Options{}); err != nil {
		t.Fatal(err)
	}
	if told, err = turn.Told(); err != nil || told.Ended.Before(began.Add(47*time.Hour)) || !slices.ContainsFunc(told.News, func(n mcp.News) bool { return n.Kind == mcp.Sealed && n.Name == "web" }) {
		t.Errorf("once it can: ended %v, told %+v, %v", told.Ended, told.News, err)
	}
}

// A key that two profiles have leaves the file of each, and each says so: that it
// was kept already, for the first, is no reason to say nothing of the second.
func TestAKeyOfTwoProfilesLeavesBothFiles(t *testing.T) {
	laptop, _ := serverMachines(t)
	for _, id := range []string{"work", "default"} {
		setServers(t, laptop, id, webServer)
	}
	serve(t, laptop, "work")
	turn, err := laptop.ServersTurn("default", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.SealKeys(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	if err := laptop.BeginServers(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	turn.Finds, turn.Claude = nil, takesServers{}
	r, err := turn.Run(ctx, mcp.Options{Yes: true})
	if d := stepOf(t, r, "web"); err != nil || d.Err != nil || d.Sealed != 1 {
		t.Errorf("%+v, %v", d, err)
	}
	if ids, err := laptop.Kept().IDs(); err != nil || len(ids) != 1 {
		t.Errorf("kept %d times, %v", len(ids), err)
	}
}

// takesServers is a Claude Code whose commands say that they did it.
type takesServers struct{}

func (takesServers) Remove(context.Context, string) error               { return nil }
func (takesServers) Add(context.Context, string, json.RawMessage) error { return nil }

// failing is a Claude Code whose commands fail.
type failing struct{}

func (failing) Remove(context.Context, string) error { return errors.New("unknown command") }
func (failing) Add(context.Context, string, json.RawMessage) error {
	return errors.New("unknown command")
}
