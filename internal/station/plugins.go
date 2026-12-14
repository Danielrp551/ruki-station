package station

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/plugins"
	"github.com/Danielrp551/ruki-station/internal/profiles"
	"github.com/Danielrp551/ruki-station/internal/render"
)

// PluginUse is how a plugin stands in one Claude profile of this machine.
type PluginUse struct {
	Profile string `json:"profile"`
	// File is what its settings file says of it, and Layers what the config
	// group does: on, off, or "" for nothing; conflict, of the second.
	File   string `json:"file"`
	Layers string `json:"layers"`
	// User is its record for every project, nil for none, and Elsewhere how
	// many it has for one project each.
	User      *plugins.Install `json:"user,omitempty"`
	Elsewhere int              `json:"elsewhere,omitempty"`
	// Waits is why a change of it waits for a word, "" for none.
	Waits render.Why `json:"waits,omitempty"`
	// NoFiles is set when that record's files are not where it says, and
	// Missing is what is known of one that is on and not installed.
	NoFiles bool     `json:"filesMissing,omitempty"`
	Missing *Absence `json:"missing,omitempty"`
	// Needs are what it needs and is not on there, so that it is not loaded, as
	// far as this program saw it when it installed it.
	Needs []string `json:"needsOff,omitempty"`
}

// Absence is a plugin that is on in a profile and not installed there: what is
// in the way, and whether the scheduled cycle installs it, or may be told to,
// as it was over the profile, with its tries.
type Absence struct {
	Hurdle Hurdle `json:"hurdle,omitempty"`
	// Stale is Missing's.
	Stale   bool `json:"copyBehind,omitempty"`
	Cycle   bool `json:"byTheCycle"`
	Applied bool `json:"applied"`
	Try
}

// PluginStand is a plugin over this machine's profiles.
type PluginStand struct {
	ID     string `json:"id"`
	Market string `json:"marketplace,omitempty"`
	// Levels tells whether Claude Code brings it up to date by itself, and
	// Folder whether it is loaded from a folder of this machine, as it is
	// there: neither is ever behind for long.
	Levels bool        `json:"updatesItself"`
	Folder bool        `json:"folder,omitempty"`
	Uses   []PluginUse `json:"profiles"`
	// Differs tells whether the profiles that have it installed have it at
	// more than one version, and Edited whether at one version with more than
	// one commit, which no command brings together.
	Differs bool `json:"differs"`
	Edited  bool `json:"edited,omitempty"`
}

// MarketStand is a marketplace the config group declares.
type MarketStand struct {
	Name string `json:"name"`
	// Levels tells whether its plugins update themselves, where the layers
	// that give it agree; Shared whether the shared layer gives it, and
	// Profiles which profiles' do.
	Levels   bool     `json:"updatesItself"`
	Shared   bool     `json:"shared"`
	Profiles []string `json:"profiles,omitempty"`
	// Here is set when this machine's own layer gives it, for this machine
	// alone, and Waits, by profile, is why a change of it waits for a word.
	Here  bool                  `json:"thisMachineOnly,omitempty"`
	Waits map[string]render.Why `json:"waits,omitempty"`
}

// PluginsReport is how the plugins stand on this machine.
type PluginsReport struct {
	Plugins []PluginStand `json:"plugins"`
	Markets []MarketStand `json:"marketplaces"`
	// Unread are the profiles of which something did not read, with why.
	Unread map[string]error `json:"-"`
}

// claudeRuns are the runs over the Claude profiles this machine enables:
// codex's is none.
func (s Station) claudeRuns() ([]apply.Run, error) {
	root, machine, err := s.ConfigDeclarations()
	if err != nil {
		return nil, err
	}
	declared, err := profiles.Declared(root, machine)
	if err != nil {
		return nil, err
	}
	var out []apply.Run
	for _, p := range declared {
		r, err := s.ProfileRun(p.ID, s.ClaudeCode())
		if errors.Is(err, ErrNotApplied) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// Plugins says how the plugins stand in this machine's Claude profiles. It
// starts nothing, reaches no network and changes nothing.
func (s Station) Plugins() (PluginsReport, error) { return s.pluginsOf(true) }

// pluginsOf is Plugins, without what waits, which takes a look at each
// profile, when it is not asked for.
func (s Station) pluginsOf(waiting bool) (PluginsReport, error) {
	runs, err := s.claudeRuns()
	if err != nil {
		return PluginsReport{}, err
	}
	loop, err := s.Looping()
	if err != nil {
		return PluginsReport{}, err
	}
	out := PluginsReport{Plugins: []PluginStand{}, Markets: []MarketStand{}, Unread: map[string]error{}}
	uses, markets := map[string][]PluginUse{}, map[string]string{}
	asks := map[string]map[string]render.Why{}
	for _, r := range runs {
		file, says, conflict, err := r.Members()
		if err != nil {
			out.Unread[r.ID] = err
			continue
		}
		records, err := plugins.Read(filepath.Dir(r.File))
		if err != nil {
			out.Unread[r.ID] = err // what is on is said still
		}
		waits := map[string]render.Why{}
		if waiting && r.Known() {
			if st, err := r.Stand(); err == nil {
				for _, h := range st.Plan.Held {
					waits[h.Pointer] = h.Why
					if name := render.Market(h.Pointer); name != "" {
						if asks[name] == nil {
							asks[name] = map[string]render.Why{}
						}
						asks[name][r.ID] = h.Why
					}
				}
			}
		}
		absent, needs := map[string]*Absence{}, map[string][]string{}
		if waiting {
			if list, err := missing(r); err == nil {
				n, err := notedOf(r)
				if err != nil {
					out.Unread[r.ID] = err
				}
				for _, u := range n.unloaded(file, records.ForAll()) {
					needs[u.ID] = u.Needs
				}
				for _, m := range list {
					absent[m.ID] = &Absence{Hurdle: m.Hurdle, Stale: m.Stale, Cycle: r.Known() && slices.Contains(loop, r.ID), Applied: r.Known(), Try: n.Tries[m.ID]}
				}
			}
		}
		ids := map[string]bool{}
		for id := range records.Installed {
			ids[id] = true
		}
		for _, members := range []render.Values{file, says} {
			for ptr, v := range members {
				if id, _ := render.Plugin(ptr); id != "" {
					ids[id] = true
				} else if markets[render.Market(ptr)] == "" {
					markets[render.Market(ptr)] = v
				}
			}
		}
		for ptr := range conflict {
			if id, _ := render.Plugin(ptr); id != "" {
				ids[id] = true
			}
		}
		for id := range ids {
			ptr := render.PluginAt(id)
			u := PluginUse{Profile: r.ID, File: switched(file[ptr]), Layers: switched(says[ptr]), Waits: waits[ptr], Elsewhere: len(records.Installed[id])}
			if conflict[ptr] {
				u.Layers = "conflict"
			}
			if i, ok := records.User(id); ok {
				u.User = &i
				u.Elsewhere--
			}
			if u.Missing = absent[id]; u.Missing != nil {
				u.NoFiles = u.User != nil
			}
			u.Needs = needs[id]
			uses[id] = append(uses[id], u)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(uses)) {
		_, market := render.Plugin(render.PluginAt(id))
		p := PluginStand{ID: id, Market: market, Uses: uses[id], Levels: market != "" && render.UpdatesItself(market, markets[market]),
			Folder: render.MarketFolder(markets[market]) != ""}
		p.Differs, p.Edited = differ(p)
		out.Plugins = append(out.Plugins, p)
	}
	if out.Markets, err = s.markets(); err != nil {
		return out, err
	}
	for i, m := range out.Markets {
		out.Markets[i].Waits = asks[m.Name]
		delete(asks, m.Name)
	}
	for _, name := range slices.Sorted(maps.Keys(asks)) { // no layer gives it yet
		out.Markets = append(out.Markets, MarketStand{Name: name, Waits: asks[name]})
	}
	return out, nil
}

func switched(member string) string {
	switch {
	case member == "":
		return ""
	case render.TurnsOn(member):
		return "on"
	}
	return "off"
}

// differ tells whether the profiles that have a plugin on, and installed,
// have more than one version of it, or one version of more than one commit.
// One that is a folder's is loaded as the folder has it.
func differ(p PluginStand) (versions, commits bool) {
	if p.Folder || p.Market == "" {
		return false, false
	}
	v, c := map[string]bool{}, map[string]bool{}
	for _, u := range p.Uses {
		if u.User == nil || u.File != "on" {
			continue
		}
		v[u.User.Version] = true
		if u.User.Commit != "" {
			c[u.User.Commit] = true
		}
	}
	return len(v) > 1, len(v) == 1 && len(c) > 1
}

// pluginLayers are the files of the config root that may say something of a
// plugin: the shared layer, that of each Claude profile the group declares,
// though it is not there, and, with machines, each machine's.
func pluginLayers(root string, machines bool) ([]string, error) {
	out := []string{"shared/settings.json"}
	patterns := []string{"profiles/*/settings.json", "profiles/*/profile.json"}
	if machines {
		patterns = append(patterns, "machines/*/*/settings.json")
	}
	for _, pattern := range patterns {
		found, err := fs.Glob(os.DirFS(root), pattern)
		if err != nil {
			return nil, fmt.Errorf("station: %w", err)
		}
		for _, rel := range found {
			rel = path.Join(path.Dir(rel), "settings.json")
			if path.Base(path.Dir(rel)) != "codex" && !slices.Contains(out, rel) {
				out = append(out, rel)
			}
		}
	}
	return out, nil
}

// readLayer reads one of them, with nothing in it when it is not there.
func readLayer(root, rel string) (decl.Layer, error) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(root, filepath.FromSlash(rel)), maxDeclaration)
	if errors.Is(err, fs.ErrNotExist) {
		data = []byte("{}")
	} else if err != nil {
		return decl.Layer{}, fmt.Errorf("station: %w", err)
	}
	l, err := decl.Read(rel, data)
	if err != nil {
		return decl.Layer{}, fmt.Errorf("station: %s: %w", rel, err)
	}
	return l, nil
}

// says tells whether a layer says anything of the setting at ptr.
func says(l decl.Layer, ptr string) bool {
	_, ok := l.Units[ptr]
	return ok || l.Undecided[ptr] || l.RemovedUnits[ptr]
}

// markets are the marketplaces the group's layers declare.
func (s Station) markets() ([]MarketStand, error) {
	root, machine, err := s.ConfigDeclarations()
	if err != nil {
		return nil, err
	}
	rels, err := pluginLayers(root, true)
	if err != nil {
		return nil, err
	}
	rels = slices.DeleteFunc(rels, func(rel string) bool {
		return strings.HasPrefix(rel, "machines/") && !strings.HasPrefix(rel, "machines/"+machine+"/")
	})
	found, itself := map[string]*MarketStand{}, map[string]bool{}
	for i, rel := range rels {
		l, err := readLayer(root, rel)
		if err != nil {
			return nil, err
		}
		for ptr, v := range l.Units {
			name := render.Market(ptr)
			if name == "" {
				continue
			}
			m := found[name]
			if m == nil {
				m = &MarketStand{Name: name}
				found[name], itself[name] = m, true
			}
			itself[name] = itself[name] && render.UpdatesItself(name, v)
			switch {
			case i == 0:
				m.Shared = true
			case strings.HasPrefix(rel, "machines/"):
				m.Here = true
			default:
				m.Profiles = append(m.Profiles, path.Base(path.Dir(rel)))
			}
		}
	}
	out := []MarketStand{}
	for _, name := range slices.Sorted(maps.Keys(found)) {
		m := *found[name]
		m.Levels = itself[name]
		out = append(out, m)
	}
	return out, nil
}

// Stays is a plugin or a marketplace --share leaves where it is, and why.
type Stays struct{ Pointer, Why string }

// PluginsShared is what SharePlugins did, or would.
type PluginsShared struct {
	// Moved are the pointers that went into the shared layer, out of the
	// profiles'; Profiles the ids of those.
	Moved    []string
	Profiles []string
	Stays    []Stays
}

// SharePlugins moves the plugins that are on in every Claude profile's layer
// to the shared one, and each marketplace that those which declare it have
// alike (design 38): what adoption wrote in each profile's is said once, and a
// profile made later has it. What is not so in every one stays, so that it is
// safe to run again.
func (s Station) SharePlugins(ctx context.Context, preview bool) (PluginsShared, error) {
	var out PluginsShared
	workspace, err := s.Workspace().Root()
	if err != nil {
		workspace = ""
	}
	err = s.asPersonLocked(ctx, func(root string) error {
		rels, err := pluginLayers(root, false)
		if err != nil {
			return err
		}
		layers := make([]decl.Layer, len(rels))
		for i, rel := range rels {
			if layers[i], err = readLayer(root, rel); err != nil {
				return err
			}
		}
		if len(rels) < 3 {
			return errors.New("station: the config root declares fewer than two Claude profiles: there is nothing they share")
		}
		home := aiconfig.HomeOf(s.UserHome)
		place := func(member string) render.Folder {
			if folder := render.MarketFolder(home.Render(member)); folder != "" {
				return plugins.Place(folder, workspace)
			}
			return render.Everywhere
		}
		moved, stays := sharing(rels, layers, place)
		out.Stays = stays
		out.Moved = slices.Sorted(maps.Keys(moved))
		for i, rel := range rels[1:] {
			if slices.ContainsFunc(out.Moved, func(ptr string) bool { return says(layers[i+1], ptr) }) {
				out.Profiles = append(out.Profiles, path.Base(path.Dir(rel)))
			}
		}
		if preview {
			return nil
		}
		// The shared layer first: a stop leaves a plugin said twice, and not by
		// nobody.
		in := slices.DeleteFunc(slices.Clone(rels), func(rel string) bool {
			return len(out.Moved) == 0 || rel != rels[0] && !slices.Contains(out.Profiles, path.Base(path.Dir(rel)))
		})
		return editEach(root, in, func(rel string, e *decl.Editor) error {
			for _, ptr := range out.Moved {
				var value json.RawMessage
				if rel == rels[0] {
					value = json.RawMessage(moved[ptr])
				}
				if err := e.Set(ptr, value); err != nil {
					return err
				}
			}
			return nil
		})
	})
	return out, err
}

// sharing says what moves, with its value, and what stays. The first layer is
// the shared one.
func sharing(rels []string, layers []decl.Layer, place func(string) render.Folder) (map[string]string, []Stays) {
	moved := map[string]string{}
	var stays []Stays
	shared, each := layers[0], layers[1:]
	ptrs := map[string]bool{}
	for _, l := range each {
		for ptr := range l.Units {
			if id, _ := render.Plugin(ptr); id != "" || render.Market(ptr) != "" {
				ptrs[ptr] = true
			}
		}
	}
	stay := func(ptr, why string) { stays = append(stays, Stays{ptr, why}) }
	name := func(i int) string { return path.Base(path.Dir(rels[i+1])) }
	// Marketplaces first: a plugin goes where its own is.
	sorted := slices.SortedFunc(maps.Keys(ptrs), func(a, b string) int {
		return cmp.Or(strings.Compare(render.Market(b), render.Market(a)), strings.Compare(a, b))
	})
	for _, ptr := range sorted {
		market := render.Market(ptr) != ""
		value, why := shared.Units[ptr], ""
		if shared.Undecided[ptr] {
			why = "in conflict between the machines"
		}
		for i, l := range each {
			v, ok := l.Units[ptr]
			switch {
			case why != "":
			case l.Undecided[ptr]:
				why = "in conflict between the machines in " + name(i)
			case l.RemovedUnits[ptr]:
				why = name(i) + " has it taken out"
			case !ok && !market && shared.Units[ptr] == "":
				why = name(i) + " has not got it"
			case ok && value != "" && v != value:
				why = "not the same in every profile"
			case ok:
				value = v
			}
		}
		_, from := render.Plugin(ptr)
		switch {
		case why != "":
		case market && place(value) != render.Everywhere:
			why = "a folder that is not the same on every machine"
		case !market && from == "":
			why = "not installed from a marketplace"
		case !market && !render.TurnsOn(value):
			why = "off"
		case !market && from != render.Official && moved[render.MarketAt(from)] == "" && shared.Units[render.MarketAt(from)] == "":
			why = "its marketplace stays in the profiles"
		}
		if why != "" {
			stay(ptr, why)
			continue
		}
		moved[ptr] = value
	}
	slices.SortFunc(stays, func(a, b Stays) int { return strings.Compare(a.Pointer, b.Pointer) })
	return moved, stays
}

// editEach edits each of the layers rels, those that are there.
func editEach(root string, rels []string, edit func(rel string, e *decl.Editor) error) error {
	for _, rel := range rels {
		if err := editLocked(root, rel, func(data []byte) ([]byte, error) {
			if data == nil {
				data = []byte("{}")
			}
			e, err := decl.Open(rel, data)
			if err != nil {
				return nil, fmt.Errorf("station: %s: %w", rel, err)
			}
			if err := edit(rel, e); err != nil {
				return nil, fmt.Errorf("station: %s: %w", rel, err)
			}
			return e.Bytes()
		}); err != nil {
			return err
		}
	}
	return nil
}

var (
	// ErrNoMarket reports a marketplace no layer declares.
	ErrNoMarket = errors.New("station: the config group declares no marketplace of that name")
	// ErrNoPlugin reports a plugin nothing here says anything of.
	ErrNoPlugin = errors.New("station: no profile has that plugin")
)

// TrustMarket says, in each layer that declares the marketplace name, whether
// Claude Code brings its plugins up to date by itself in every profile: what
// its author publishes then runs with nobody asked. Off is said, not left
// out: Claude Code keeps what it was told before.
func (s Station) TrustMarket(ctx context.Context, name string, on bool) error {
	return s.asPersonLocked(ctx, func(root string) error {
		rels, err := pluginLayers(root, true)
		if err != nil {
			return err
		}
		ptr, in := render.MarketAt(name), []string(nil)
		for _, rel := range rels {
			l, err := readLayer(root, rel)
			if err != nil {
				return err
			}
			if l.Undecided[ptr] {
				return fmt.Errorf("station: %s holds it in conflict between the machines: config resolve settles it first", rel)
			}
			if l.Units[ptr] != "" {
				in = append(in, rel)
			}
		}
		if len(in) == 0 {
			return ErrNoMarket
		}
		return editEach(root, in, func(rel string, e *decl.Editor) error {
			l, err := readLayer(root, rel)
			if err != nil {
				return err
			}
			var m map[string]json.RawMessage
			if err := json.Unmarshal([]byte(l.Units[ptr]), &m); err != nil {
				return err
			}
			m["autoUpdate"] = json.RawMessage(fmt.Sprint(on))
			value, err := json.Marshal(m)
			if err != nil {
				return err
			}
			return e.Set(ptr, value)
		})
	})
}

// RemovePlugin takes every word about the plugin id out of the group's
// layers: each profile's file loses it as it is next brought together, and
// what is installed stays, not loaded. It returns the layers that had one.
func (s Station) RemovePlugin(ctx context.Context, id string) ([]string, error) {
	var had []string
	err := s.asPersonLocked(ctx, func(root string) error {
		rels, err := pluginLayers(root, true)
		if err != nil {
			return err
		}
		ptr := render.PluginAt(id)
		for _, rel := range rels {
			l, err := readLayer(root, rel)
			if err != nil {
				return err
			}
			if says(l, ptr) {
				had = append(had, rel)
			}
		}
		if len(had) == 0 {
			return ErrNoPlugin
		}
		return editEach(root, had, func(_ string, e *decl.Editor) error {
			if err := e.Set(ptr, nil); err != nil {
				return err
			}
			e.DropRemoval(ptr)
			return nil
		})
	})
	return had, err
}

// Leveled is what became of a plugin in one profile.
type Leveled struct {
	Profile       string
	Before, After plugins.Install
	// Besides are the plugins that are on in its settings file since: those
	// the new version needs.
	Besides []string
	// Behind is how many records of it, for one project each, stayed at
	// another version: sessions started there load that one.
	Behind int
	Err    error
}

// LevelPlugin brings the plugin id, in each Claude profile of this machine
// that has it installed, to what its author has now, one after the other, and
// tells each as it ends. It is the owner's word that runs it.
func (s Station) LevelPlugin(ctx context.Context, claude plugins.Claude, id string, each func(Leveled)) error {
	runs, err := s.claudeRuns()
	if err != nil {
		return err
	}
	found := false
	for _, r := range runs {
		dir := filepath.Dir(r.File)
		before, err := plugins.Read(dir)
		if err != nil {
			each(Leveled{Profile: r.ID, Err: err})
			continue
		}
		l := Leveled{Profile: r.ID}
		var ok bool
		if l.Before, ok = before.User(id); !ok {
			continue
		}
		found = true
		if err := ctx.Err(); err != nil {
			return err
		}
		was, _, _, _ := r.Members()
		named := dir
		if r.ID == "default" {
			named = "" // the one no variable names
		}
		l.Err = claude.Update(ctx, named, id)
		if after, err := plugins.Read(dir); err == nil {
			l.After, _ = after.User(id)
			for _, i := range after.Installed[id] {
				if i.Scope != plugins.UserScope && i.Version != l.After.Version {
					l.Behind++
				}
			}
		} else if l.Err == nil {
			l.Err = err
		}
		if is, _, _, err := r.Members(); err == nil && was != nil {
			for _, ptr := range slices.Sorted(maps.Keys(is)) {
				if other, _ := render.Plugin(ptr); other != "" && render.TurnsOn(is[ptr]) && !render.TurnsOn(was[ptr]) {
					l.Besides = append(l.Besides, other)
				}
			}
		}
		each(l)
	}
	if !found {
		return ErrNoPlugin
	}
	return nil
}

// PluginCalls is where what a plugin command of Claude Code needs is kept: out
// of what a leave moves, as one may be running still.
func (s Station) PluginCalls() string {
	return filepath.Join(s.Config().syncDir(), "calls")
}
