package apply

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/plugins"
	"github.com/Danielrp551/ruki-station/internal/render"
)

const (
	market    = `"extraKnownMarketplaces":{"m":{"source":{"repo":"o/m","source":"github"}}}`
	withNone  = `{` + market + `}`
	withOne   = `{"enabledPlugins":{"a@m":true},` + market + `}`
	noRecords = `{"version":2,"plugins":{}}`
)

// keeps writes the profile's records as Claude Code does: one for each id.
func (p *place) keeps(installed string, at string, ids ...string) {
	p.t.Helper()
	if installed == "" {
		var each []string
		for _, id := range ids {
			each = append(each, fmt.Sprintf(`%q:[{"scope":"user","version":"1.0.0","installedAt":%q}]`, id, at))
		}
		installed = `{"version":2,"plugins":{` + strings.Join(each, ",") + `}}`
	}
	dir := filepath.Join(filepath.Dir(p.run.File), "plugins")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		p.t.Fatal(err)
	}
	for name, text := range map[string]string{"installed_plugins.json": installed, "known_marketplaces.json": `{"m":{"source":{"source":"github","repo":"o/m"}}}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			p.t.Fatal(err)
		}
	}
}

// newPluginPlace is a profile that has the marketplace m, and no plugin.
func newPluginPlace(t *testing.T) *place {
	p := newPlace(t, withNone, "{}", "")
	p.run.Plugins = func() (*render.Plugins, error) {
		r, err := plugins.Read(filepath.Dir(p.run.File))
		if err != nil {
			return nil, err
		}
		return r.ForLook(""), nil
	}
	p.keeps(noRecords, "")
	p.app(withNone)
	p.applies()
	return p
}

func (p *place) applies() Result {
	p.t.Helper()
	out, err := p.run.Apply(p.t.Context())
	if err != nil {
		p.t.Fatal(err)
	}
	return out
}

func (p *place) shared() string {
	p.t.Helper()
	data, err := os.ReadFile(p.layer(render.Shared))
	if err != nil {
		p.t.Fatal(err)
	}
	return string(data)
}

func TestAnInstallGoesToTheSharedLayer(t *testing.T) {
	p := newPluginPlace(t)
	p.keeps("", "1", "a@m")
	p.app(withOne)
	out := p.applies()
	if len(out.Captured) != 1 || out.Captured[0].Layer != "shared/settings.json" || !strings.Contains(p.shared(), `"a@m": true`) {
		t.Fatalf("captured %+v, shared %s", out.Captured, p.shared())
	}
	// And is taken back from there.
	if _, err := p.run.Undo(t.Context(), out.Captured[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.shared(), "a@m") {
		t.Errorf("not taken back: %s", p.shared())
	}
	p.applies()
	if data, _ := os.ReadFile(p.run.File); strings.Contains(string(data), "a@m") {
		t.Errorf("the file has it: %s", data)
	}
}

// An install writes the settings and then its record: one that ends between
// the two being read is found whole by the next pass, and one that ends as a
// capture is about to be made is looked at again.
func TestAnInstallThatEndsMeanwhile(t *testing.T) {
	p := newPluginPlace(t)
	read := p.run.Plugins
	n := 0
	p.run.Plugins = func() (*render.Plugins, error) {
		r, err := read()
		if n++; n == 1 {
			p.keeps("", "1", "a@m") // right after the records were read
			p.app(withOne)
		}
		return r, err
	}
	p.applies()
	if !strings.Contains(p.shared(), `"a@m": true`) {
		t.Errorf("shared %s", p.shared())
	}

	p = newPluginPlace(t)
	p.app(`{"language":"es",` + withNone[1:])
	asks := 0
	p.doctor.then = func() { asks++ }
	read = p.run.Plugins
	n = 0
	p.run.Plugins = func() (*render.Plugins, error) {
		if n++; n == 2 { // asked again before the capture
			p.keeps("", "1", "b@m")
		}
		return read()
	}
	p.applies()
	if n < 4 {
		t.Errorf("the records changed, and nothing was looked at again: %d readings", n)
	}
}

func TestRecordsThatDoNotReadLeaveThePlugins(t *testing.T) {
	p := newPluginPlace(t)
	p.keeps("not json", "")
	p.declare(render.Shared, `{"enabledPlugins":{"z@m":true},"language":"es",`+market+`}`)
	out := p.applies()
	data, _ := os.ReadFile(p.run.File)
	if !errors.Is(out.NoRecords, plugins.ErrRecords) || strings.Contains(string(data), "z@m") || !strings.Contains(string(data), `"es"`) {
		t.Errorf("%v, the file %s", out.NoRecords, data)
	}
	if st, err := p.run.Stand(); err != nil || !errors.Is(st.NoRecords, plugins.ErrRecords) {
		t.Errorf("it stands with %v, %v", st.NoRecords, err)
	}
	p.keeps(noRecords, "")
	out = p.applies()
	if data, _ = os.ReadFile(p.run.File); out.NoRecords != nil || !strings.Contains(string(data), "z@m") {
		t.Errorf("%v, the file %s", out.NoRecords, data)
	}
}

// Claude Code puts aside records it cannot read, and begins again: what is
// not in the new ones was not uninstalled.
func TestRecordsMadeAgainAreNoUninstall(t *testing.T) {
	p := newPluginPlace(t)
	p.keeps("", "1", "a@m", "b@m")
	p.app(`{"enabledPlugins":{"a@m":true,"b@m":true},` + market + `}`)
	p.applies()
	p.keeps("", "2", "b@m")
	aside := filepath.Join(filepath.Dir(p.run.File), "plugins", "installed_plugins.unreadable.1.kept")
	if err := os.WriteFile(aside, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p.app(`{"enabledPlugins":{"b@m":true},` + market + `}`)
	out := p.applies()
	if len(out.Captured) != 0 || len(out.Plan.Held) != 1 || out.Plan.Held[0].Why != render.GoneAgain {
		t.Errorf("captured %+v, held %+v", out.Captured, out.Plan.Held)
	}
}

// `notices --install` is for a profile no run is over too: that it has not the
// plugins the group declares is no loss, and nothing 14e counted.
func TestTheNoticesEntryOfAProfileWithNoPluginsYet(t *testing.T) {
	var on, from []string
	for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
		on = append(on, `"`+id+`@`+id+`":true`)
		from = append(from, `"`+id+`":{"source":{"source":"github","repo":"o/`+id+`"}}`)
	}
	p := newPlace(t, `{"enabledPlugins":{`+strings.Join(on, ",")+`},"extraKnownMarketplaces":{`+strings.Join(from, ",")+`},"language":"es","theme":"dark"}`, `{"verbose":true}`, "")
	entry := `{"type":"command","command":"C:\\x\\ruki-station.exe notices"}`
	p.run.Entry = &entry
	p.run.Policy.Ours = func(h string) bool { return strings.Contains(h, "ruki-station.exe") }
	p.app(`{"language":"es","theme":"dark","verbose":true}`) // whole, by all it ever had
	if _, err := p.run.PutEntry(t.Context(), true, nil); errors.Is(err, ErrBare) {
		t.Errorf("%v", err)
	}
}

// An install went to the shared layer; then the profile it was made in has it
// uninstalled. The capture is still what gives it to every other profile, and
// can be undone.
func TestUndoOfASharedCaptureFromAProfileThatHasItNot(t *testing.T) {
	p := newPluginPlace(t)
	p.keeps("", "1", "a@m")
	p.app(withOne)
	id := p.applies().Captured[0].ID
	p.keeps(noRecords, "")
	p.app(withNone)
	p.applies()
	if !strings.Contains(p.shared(), `"a@m": true`) {
		t.Fatal(p.shared())
	}
	if _, err := p.run.Undo(t.Context(), id, false); err != nil || strings.Contains(p.shared(), `"a@m"`) {
		t.Errorf("%v, shared %s", err, p.shared())
	}
	if _, err := p.run.Undo(t.Context(), id, false); !errors.Is(err, ErrUndone) {
		t.Errorf("undone twice: %v", err)
	}
}
