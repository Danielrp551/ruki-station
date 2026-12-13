package render

import (
	"strings"
	"testing"
	"time"
)

// step is one look done whole, with no claim that the next finds nothing.
func (b *desk) step() Plan {
	b.t.Helper()
	p, err := Look(b.input())
	if err != nil {
		b.t.Fatal(err)
	}
	b.do(p, all)
	b.now = b.now.Add(5 * time.Minute)
	return p
}

const review4 = `{"enabledPlugins":{"a@m":true,"b@m":true,"c@m":true,"d@m":true},"extraKnownMarketplaces":{` + mkt + `},"language":"es","theme":"dark"}`

// The owner's answer to a file that lost most of what it held is that it was
// for good: each setting goes from the layers, and so do the plugins and their
// marketplace.
func TestPluginsLostForGood(t *testing.T) {
	b := newDesk(t, review4, "{}", "", review4)
	b.disk.Known["m"] = true
	for _, id := range []string{"a@m", "b@m", "c@m", "d@m"} {
		b.record(id)
	}
	b.look()
	b.live = []byte(`{"model":"opus"}`)
	p := b.look()
	if !p.Lost() {
		t.Fatalf("held %v", p.Held)
	}
	b.take(p, TakeLive)
	p = b.step()
	if strings.Contains(string(b.live), "@m") {
		t.Errorf("the owner said it lost them for good, and it has them again: wrote %v, captured %v, untaken %v", p.Wrote, p.Captures, p.Untaken)
	}
}

// What came to a profile is installed by a session's start, and uninstalled by
// the owner who read that it came, before the next look: that is heard, by the
// mark Claude Code left when it was uninstalled.
func TestUninstalledBeforeItsRecordWasSeen(t *testing.T) {
	b := ready(t)
	b.declare(Shared, withA)
	b.look()
	b.start() // two sessions, and the notice of what came
	b.uninstall("a@m")
	p := b.step()
	if strings.Contains(string(b.live), "a@m") && len(p.Held) == 0 {
		t.Errorf("the owner's uninstall is undone and unsaid: wrote %v", p.Wrote)
	}
}

// Nothing was put back: what was to be waits for its marketplace, and the next
// look does not say that it went again after it was put back.
func TestGoneAgainThatWasNeverPutBack(t *testing.T) {
	b := with(t)
	b.declare(Shared, `{"enabledPlugins":{"a@m":true},"extraKnownMarketplaces":{"m":{"source":{"repo":"o/other","source":"github"}}}}`)
	b.look()
	b.now = b.now.Add(2 * time.Hour)
	b.edit("enabledPlugins", "a@m", nil)
	if p := b.step(); held(p)[ptrA] != NoMarket {
		t.Fatalf("held %v", held(p))
	}
	if p := b.step(); held(p)[ptrA] == GoneAgain {
		t.Errorf("%q, and it was never put back", GoneAgain)
	}
}

// A plugin of a folder of this machine's alone reaches no other machine, where
// it would wait for ever for a marketplace that no layer gives there.
func TestAPluginOfThisMachinesFolder(t *testing.T) {
	b := newDesk(t, "{}", "{}", "", "{}")
	b.disk.Folder = func(string) Folder { return Here }
	b.look()
	b.edit("extraKnownMarketplaces", "d", map[string]any{"source": map[string]any{"source": "directory", "path": `D:\mine`}})
	b.disk.Known["d"] = true
	b.install("a@d")
	b.look()
	o := newDesk(t, b.layer(Shared), b.layer(Profile), "", "{}") // the other machine, which has not this one's layer
	o.look()
	for range 3 {
		o.now = o.now.Add(48 * time.Hour)
		if p := o.step(); len(p.Held) > 0 {
			t.Fatalf("on the other machine: %v", held(p))
		}
	}
}

// "A path of the network, or of a device, is never captured nor written."
func TestAnAnswerSharesAPathOfTheNetwork(t *testing.T) {
	b := newDesk(t, "{}", "{}", "", "{}")
	b.disk.Folder = func(string) Folder { return Never }
	b.look()
	b.edit("extraKnownMarketplaces", "d", map[string]any{"source": map[string]any{"source": "directory", "path": `\\host\share`}})
	b.disk.Known["d"] = true
	p := b.look()
	b.take(p, TakeLive)
	b.step()
	if s := b.layer(Shared) + b.layer(Profile) + b.layer(Machine); strings.Contains(s, "host") {
		t.Errorf("it went into a layer: %s", s)
	}
}

// One that was off before records were ever looked at, and that an old copy
// turns on, was installed by nobody now: it goes to no other profile.
func TestAnOldCopyFromBeforeThisRelease(t *testing.T) {
	const off = `{"enabledPlugins":{"a@m":false},"extraKnownMarketplaces":{` + mkt + `}}`
	b := newDesk(t, onlyM, "{}", "", off) // a@m, turned off by the owner, with an old session about
	b.disk.Known["m"] = true
	b.record("a@m")
	b.plugins = nil
	b.look() // the release before
	b.plugins = &b.disk
	b.look()
	b.now = b.now.Add(time.Hour)
	b.edit("enabledPlugins", "a@m", true) // that session's copy
	p := b.step()
	if strings.Contains(b.layer(Shared), "a@m") {
		t.Errorf("published to every profile: %+v", p.Captures)
	}
}

// The owner takes a plugin out of every profile; a session saves an old copy,
// and two others start before the next look (one that a closed lid, a stopped
// cycle, or a file that is never still puts off). The record is Claude Code's
// own, and nobody's install.
func TestAnOldCopyAndStartsBetweenTwoLooks(t *testing.T) {
	b := with(t)
	b.declare(Shared, onlyM) // config plugins --remove a@m
	delete(b.disk.Installed, "a@m")
	b.look()
	b.now = b.now.Add(time.Hour)
	b.edit("enabledPlugins", "a@m", true)
	b.start()
	p := b.step()
	if strings.Contains(b.layer(Shared), "a@m") {
		t.Errorf("published to every profile, and nobody installed it: %+v", p.Captures)
	}
}

// What the owner keeps on this machine stays kept while the records do not
// read, and so does what a pattern of one save left waiting.
func TestWithNoRecordsNothingOfThemIsForgotten(t *testing.T) {
	b := with(t)
	b.uninstall("a@m")
	b.look()
	b.edit("enabledPlugins", "a@m", true)
	b.take(b.look(), TakeKeep)
	b.look()
	b.plugins = nil
	b.look()
	b.plugins = &b.disk
	if p := b.look(); len(p.Held) > 0 || len(p.Captures) > 0 {
		t.Errorf("kept, and asked again: held %v, captured %v", held(p), p.Captures)
	}

	two := `{"enabledPlugins":{"a@m":true,"b@m":true},"extraKnownMarketplaces":{` + mkt + `}}`
	b = newDesk(t, two, "{}", "", two)
	b.disk.Known["m"] = true
	b.record("a@m")
	b.record("b@m")
	b.look()
	b.edit("enabledPlugins", "a@m", false)
	b.edit("enabledPlugins", "b@m", false)
	b.look()
	b.plugins = nil
	b.look()
	b.plugins = &b.disk
	if p := b.look(); held(p)[ptrA] != ManyOff || len(p.Captures) > 0 {
		t.Errorf("two turned off at once waited, and after a run with no records: held %v, captured %v", held(p), p.Captures)
	}
}

// An uninstall beside a setting put back by hand is no stale save.
func TestAnUninstallIsNoPartOfAStaleSave(t *testing.T) {
	b := newDesk(t, onlyM, "{}", "", `{"extraKnownMarketplaces":{`+mkt+`},"verbose":true}`)
	b.declare(Shared, `{"extraKnownMarketplaces":{`+mkt+`},"verbose":true}`)
	b.disk.Known["m"] = true
	b.look()
	b.install("a@m")
	b.look()
	b.app(func(m map[string]any) { m["verbose"] = false })
	b.look()
	b.now = b.now.Add(3 * time.Hour)
	b.app(func(m map[string]any) { m["verbose"] = true })
	b.uninstall("a@m")
	if p := b.look(); len(p.Held) > 0 {
		t.Errorf("held %v", held(p))
	}
}
