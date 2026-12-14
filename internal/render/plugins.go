package render

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/decl"
)

// Plugins is what Claude Code's own records of a profile say, beside its
// settings file (design 38): the file says what is on, whoever wrote it, and
// the records what was done. A plugin installed, or uninstalled, by a person
// changes them; a session that saves an old copy of the settings does not.
type Plugins struct {
	// Installed are the plugins with a record at user scope, by id, each with
	// when it was installed, as the record has it.
	Installed map[string]string
	// Known are the marketplaces Claude Code has fetched, by name.
	Known map[string]bool
	// Aside names the records Claude Code put aside, as it could not read
	// them, and made again: what is not in the new ones was not uninstalled.
	Aside []string
	// Left is when Claude Code last marked the files of a plugin that has no
	// record as nobody's, by id: as it was uninstalled, or at the next start
	// after its record was lost. Installed again, it has no mark.
	Left map[string]time.Time
	// Folder tells where a marketplace that is a folder is found. Nil takes
	// each as being on every machine.
	Folder func(path string) Folder
}

// Folder is where the folder of a marketplace is.
type Folder int

// The places of a folder: on every machine, as the workspace's are; on this
// one; not on this one; and one never to be used, on the network or a device.
const (
	Everywhere Folder = iota
	Here
	Missing
	Never
)

// Settled are the records as the last look had them, and what they vouched for
// then that did not go yet where it is to: the next look finds the same news.
type Settled struct {
	Installed map[string]string `json:"installed,omitempty"`
	Known     map[string]bool   `json:"known,omitempty"`
	// Pending are the plugins and marketplaces, by pointer, that are in the
	// file by a person's doing, with the rest to come: the layer they wait to
	// go into, each with its record; or that record, "" for one.
	Pending map[string]string `json:"pending,omitempty"`
	// Back are those of Pending that had been here before.
	Back map[string]bool `json:"back,omitempty"`
	// Gone are those a person took away, whose going waits.
	Gone map[string]bool `json:"gone,omitempty"`
	// Left is when the files of each with no record had been marked.
	Left map[string]int64 `json:"left,omitempty"`
	// Aside are the records that had been put aside.
	Aside []string `json:"aside,omitempty"`
}

func (s *Settled) clone() *Settled {
	if s == nil {
		return nil
	}
	return &Settled{Installed: filled(s.Installed), Known: filled(s.Known), Pending: filled(s.Pending), Back: filled(s.Back), Gone: filled(s.Gone), Left: filled(s.Left), Aside: slices.Clone(s.Aside)}
}

const (
	pluginsMember = "enabledPlugins"
	marketsMember = "extraKnownMarketplaces"
	// official is the marketplace Claude Code knows with no declaration.
	official  = "claude-plugins-official"
	turnedOff = "false"
)

// outside tells whether a pointer, or the name a state has of one, is of the
// two maps that are compared only beside the records.
func outside(ptr string) bool {
	return strings.HasPrefix(ptr, "/"+pluginsMember+"/") || strings.HasPrefix(ptr, "/"+marketsMember+"/") ||
		ptr == "/"+pluginsMember || ptr == "/"+marketsMember
}

// pluginOf returns the id of the plugin whose member ptr is, "" for any other
// pointer, and the marketplace it comes from: "" for one that comes from none,
// as those built in, or an account's own, do, which is a switch and no more.
func pluginOf(ptr string) (id, market string) {
	parts, err := decl.Tokens(ptr)
	if err != nil || len(parts) != 2 || parts[0] != pluginsMember {
		return "", ""
	}
	at := strings.LastIndex(parts[1], "@")
	switch market = parts[1][at+1:]; {
	case at < 1, market == "builtin", market == "synced", market == "inline", market == "skills-dir":
		return parts[1], ""
	}
	return parts[1], market
}

// marketOf returns the name of the marketplace whose member ptr is, "" for
// any other pointer.
func marketOf(ptr string) string {
	if parts, err := decl.Tokens(ptr); err == nil && len(parts) == 2 && parts[0] == marketsMember {
		return parts[1]
	}
	return ""
}

func marketPointer(name string) string { return decl.Pointer(marketsMember, name) }

// isOn tells whether a plugin's member turns it on: true, or a list of
// versions, an older form.
func isOn(v string) bool { return v != "" && v != turnedOff && v != "null" }

// market is a marketplace's member, as far as it is told apart.
type market struct {
	source string // canonical
	folder string // of one that is a folder, or a file
	auto   string // autoUpdate, "" for none
}

func readMarket(v string) market {
	var m struct {
		Source     json.RawMessage `json:"source"`
		AutoUpdate json.RawMessage `json:"autoUpdate"`
	}
	if json.Unmarshal([]byte(v), &m) != nil {
		return market{source: v}
	}
	out := market{source: string(m.Source), auto: string(m.AutoUpdate)}
	var s struct {
		Source string `json:"source"`
		Path   string `json:"path"`
	}
	if json.Unmarshal(m.Source, &s) == nil && (s.Source == "directory" || s.Source == "file") {
		out.folder = s.Path
	}
	return out
}

// sameSource tells whether two members take a marketplace from one place.
func sameSource(a, b string) bool { return same(readMarket(a).source, readMarket(b).source) }

// plugins tells whether the two maps are compared in this look: there are
// records to compare them beside.
func (k *look) plugins() bool { return k.in.Plugins != nil }

// pointers are those the base, the file or the layers say something of, but
// for what this look does not compare.
func (k *look) pointers() []string {
	ptrs := keys(k.next.Base, k.live.values, k.declared)
	if !k.plugins() {
		ptrs = slices.DeleteFunc(ptrs, outside)
	}
	return ptrs
}

// without are v but for the two maps, when they are not compared.
func (k *look) without(v Values) Values {
	if !k.plugins() {
		maps.DeleteFunc(v, func(ptr, _ string) bool { return outside(ptr) })
	}
	return v
}

// split takes apart what a plan that stopped was doing: what this look takes
// up, and, when it does not compare the two maps, what of them is left for
// the one that does; nil for none.
func (k *look) split(v Values) (now, later Values) {
	if k.plugins() {
		return v, nil
	}
	now = Values{}
	for ptr, value := range v {
		switch {
		case !outside(ptr):
			now[ptr] = value
		case later == nil:
			later = Values{ptr: value}
		default:
			later[ptr] = value
		}
	}
	return now, later
}

// record is what the records say now of what ptr is the member of, and what
// they said at the last look, "" for nothing.
func (k *look) record(ptr string) (now, was string) {
	var old Settled
	if k.in.State.Plugins != nil {
		old = *k.in.State.Plugins
	}
	if name := marketOf(ptr); name != "" {
		known := map[bool]string{true: "known"}
		return known[k.in.Plugins.Known[name]], known[old.Known[name]]
	}
	id, _ := pluginOf(ptr)
	return k.in.Plugins.Installed[id], old.Installed[id]
}

// markedAt is the time of a mark, as it is kept, 0 for none.
func markedAt(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.UnixMilli()
}

// mute tells whether the records vouch for nothing: none were kept yet, or
// they were made again, or all that were kept went at once while the
// marketplaces they came from stay, which is a loss: but for when each is out
// of the file too, and its files marked, as an uninstall does.
func (k *look) mute() bool {
	old := k.in.State.Plugins
	if old == nil || slices.ContainsFunc(k.in.Plugins.Aside, func(name string) bool { return !slices.Contains(old.Aside, name) }) {
		return true
	}
	if len(old.Installed) < 2 || len(k.in.Plugins.Installed) > 0 {
		return false
	}
	for id := range old.Installed {
		_, marked := k.in.Plugins.Left[id]
		if k.in.Plugins.Known[id[strings.LastIndex(id, "@")+1:]] && (!marked || k.live.values[PluginAt(id)] != "") {
			return true
		}
	}
	return false
}

// wasHere tells whether the file was seen to have the member, on or off, or
// the layers to say it (seePlugins), at an earlier look: an old copy of the
// file can bring back only that.
func (k *look) wasHere(ptr string) bool {
	for d := range k.in.State.Seen[nameOf(ptr)] {
		if d != "" {
			return true
		}
	}
	return false
}

// installed tells whether the records vouch that a person put in the file
// what ptr is the member of: it is on, has its record, and either was never on
// here before, or came since the last look with a record that is new.
func (k *look) installed(ptr string) bool {
	now, was := k.record(ptr)
	switch {
	case k.mute(), now == "", !isOn(k.live.values[ptr]):
		return false
	case k.pending(ptr), !k.wasHere(ptr):
		return true
	}
	return now != was && k.in.State.Last[nameOf(ptr)] != digest(k.live.values[ptr])
}

// pending tells whether what is at ptr was put there by a person and is to go
// further: not one whose record went since.
func (k *look) pending(ptr string) bool {
	if k.in.State.Plugins == nil {
		return false
	}
	was, ok := k.in.State.Plugins.Pending[ptr]
	now, _ := k.record(ptr)
	return ok && (was == "" || now != "")
}

// uninstalled tells whether they vouch that a person took it away: its record
// went since the last look, that of one a stopped look was publishing too, or
// before one saw that it had it, as it does when a plugin is installed and
// uninstalled between two: its files were marked since.
func (k *look) uninstalled(ptr string) bool {
	now, was := k.record(ptr)
	old := k.in.State.Plugins
	if now != "" || k.live.values[ptr] != "" || old == nil {
		return false
	}
	if old.Gone[ptr] || (was != "" || old.Pending[ptr] != "") && !k.mute() {
		return true
	}
	id, _ := pluginOf(ptr)
	at := markedAt(k.in.Plugins.Left[id])
	return at != 0 && at != old.Left[id] && !k.mute()
}

// cameBack tells whether what the records vouch was installed had been here
// before, and is in no layer now: somebody took it out of them, and an old
// copy of the file may be what Claude Code installed it by.
func (k *look) cameBack(ptr string) bool {
	now, _ := k.record(ptr) // none, of a switch of what nobody installs
	if now == "" || !isOn(k.live.values[ptr]) || !k.wasHere(ptr) || k.pending(ptr) && !k.in.State.Plugins.Back[ptr] {
		return false
	}
	return !slices.ContainsFunc(k.cur.layers[:], func(l layer) bool { return l.says(ptr) })
}

// stands tells whether the records still go with a capture of v at ptr that a
// stopped plan left undone: one installed again since it was uninstalled, or
// the other way, is judged anew, whatever an old copy made of the file; and so
// is one that the group took out meanwhile.
func (k *look) stands(ptr, v string) bool {
	_, from := pluginOf(ptr)
	if !k.plugins() || from == "" && marketOf(ptr) == "" || v == turnedOff {
		return true
	}
	now, _ := k.record(ptr)
	return (v != "") == (now != "") && !k.cameBack(ptr)
}

// witnessed decides a plugin, or a marketplace, that the file and the layers
// do not say the same of (design 38, "Units, and who may say something
// happened"). b, l and d are what the base, the file and the layers have, and
// pattern the one it is part of.
func (k *look) witnessed(ptr, b, l, d string, pattern Why) (verdict, Why) {
	_, from := pluginOf(ptr)
	isMarket := marketOf(ptr) != ""
	in, out := k.installed(ptr), k.uninstalled(ptr)
	if (in || k.in.State.Held[nameOf(ptr)].Why == TakenOut) && k.cameBack(ptr) {
		return waits, TakenOut
	}
	if in { // until it is where it is to go
		if k.wasHere(ptr) && !k.pending(ptr) {
			k.next.Plugins.Back[ptr] = true
		}
		k.next.Plugins.Pending[ptr], _ = k.record(ptr)
	}
	switch {
	case !isMarket && from == "":
		// A switch, of what nobody installs: as any setting.
		return k.ordinary(ptr, b, l, d, pattern)
	case !isMarket && l == turnedOff && d == "":
		k.settle(ptr, "") // off, and nobody else's matter
		return leave, ""
	case same(l, b):
		return k.given(ptr, l, d)
	case !isMarket && l == turnedOff && b == "":
		return capture, "" // it came while it was off here: off it stays
	case !same(d, b):
		return waits, BothChanged
	case k.folder(l) == Never:
		return waits, NoFolder
	case k.meant && l == "":
		return capture, "" // the owner said that what the file lost, it lost for good
	case in, out:
		return k.vouched(ptr, l, d)
	case pattern != "":
		return waits, pattern
	case k.back[ptr]:
		return heal, ""
	case l == "", isMarket && sameSource(l, d) && readMarket(l).auto == "" && readMarket(d).auto != "":
		// Gone with nobody taking it away, or a marketplace added again, which
		// drops what was said of it.
		return k.again(ptr)
	case d == "" && !k.mute() && (k.pending(ptr) || !k.wasHere(ptr)):
		k.next.Plugins.Pending[ptr] = "" // its record is to come
		return leave, ""
	case d == "":
		return waits, OnAgain
	}
	return k.changed(ptr, l, d)
}

// ordinary is decide's own end.
func (k *look) ordinary(ptr, b, l, d string, pattern Why) (verdict, Why) {
	switch {
	case pattern != "" && same(d, b):
		return waits, pattern
	case pattern != "":
		return waits, BothChanged
	case k.back[ptr]:
		return heal, ""
	case same(l, b):
		return k.given(ptr, l, d)
	case !same(d, b):
		return waits, BothChanged
	}
	return k.changed(ptr, l, d)
}

// vouched is what becomes of what the records say was done.
func (k *look) vouched(ptr, l, d string) (verdict, Why) {
	switch {
	case len(secretsOf(ptr, l)) > 0:
		return waits, LooksSecret
	case k.in.Policy.HoldWidening && Widens(ptr, d, l):
		return waits, Widening
	}
	return capture, ""
}

// again writes what went away once more, once a day, and asks the next time.
func (k *look) again(ptr string) (verdict, Why) {
	to := nameOf(ptr) + " " + digest(k.live.values[ptr])
	_, done := k.next.Healed[to]
	if done || k.mute() {
		k.next.Healed[to] = k.now // asked about until a day after it is as the layers have it
		return waits, GoneAgain
	}
	k.next.Healed[to], k.mended[ptr] = k.now, to
	return heal, ""
}

// folder is where the folder of a marketplace is, by its member.
func (k *look) folder(member string) Folder {
	path := readMarket(k.in.Home.Render(member)).folder
	if path == "" || k.in.Plugins == nil || k.in.Plugins.Folder == nil {
		return Everywhere
	}
	return k.in.Plugins.Folder(path)
}

// pluginLevel is the layer a change of a plugin, or of a marketplace, to value
// goes into, placed beside captures, when it is not the profile's as any
// setting's: ok is false then (D14f-1).
//
//   - One that no layer says anything of, and a person put there, is every
//     profile's, when every machine can have it: a marketplace that is no
//     folder of this machine's alone, and a plugin of one that is shared.
//   - A marketplace that the shared layer gives is changed there.
//   - What only this machine can have is this machine's: such a folder, and a
//     plugin whose marketplace no layer that others read gives.
func (k *look) pluginLevel(ptr, value string, beside []Capture) (l Level, ok bool) {
	if !k.plugins() || value == "" || !outside(ptr) || k.cur.layers[Profile].says(ptr) {
		return 0, false
	}
	isMarket, shared := marketOf(ptr) != "", k.cur.layers[Shared].says(ptr)
	now, _ := k.record(ptr)
	_, answered := k.answered[ptr]
	done := k.installed(ptr) || answered && now != ""
	switch _, from := pluginOf(ptr); {
	case isMarket && shared:
		return Shared, true
	case isMarket && k.folder(value) == Here:
		return Machine, true
	case isMarket:
		return Shared, done
	case shared, from == "":
		return 0, false
	case from == official, k.gives(Shared, marketPointer(from), beside):
		return Shared, done
	case k.gives(Profile, marketPointer(from), beside):
		return 0, false
	}
	return Machine, true
}

// gives tells whether the layer at l has the setting at ptr, with the
// captures beside in it.
func (k *look) gives(l Level, ptr string, beside []Capture) bool {
	_, ok := k.cur.layers[l].Units[ptr]
	return ok || slices.ContainsFunc(beside, func(c Capture) bool { return c.Pointer == ptr && c.Level == l && c.New != "" })
}

// marketless are the captures of plugins that the file takes from a
// marketplace that waits itself: they wait for it.
func (k *look) marketless() {
	goes := slices.Clone(k.captures)
	k.captures = slices.DeleteFunc(k.captures, func(c Capture) bool {
		_, from := pluginOf(c.Pointer)
		at := marketPointer(from)
		if from == "" || from == official || !isOn(c.New) || k.live.values[at] == "" ||
			slices.ContainsFunc(k.cur.layers[:], func(l layer) bool { return l.Units[at] != "" }) ||
			slices.ContainsFunc(goes, func(m Capture) bool { return m.Pointer == at && m.New != "" }) {
			return false
		}
		if _, ok := k.answered[c.Pointer]; ok {
			k.untake(c.Pointer, NoMarket)
		} else {
			k.hold(c.Pointer, NoMarket)
		}
		return true
	})
}

// marketFirst orders captures: a plugin goes where its marketplace went.
func marketFirst(a, b Capture) int {
	switch first, second := marketOf(a.Pointer) != "", marketOf(b.Pointer) != ""; {
	case first == second:
		return 0
	case first:
		return -1
	}
	return 1
}

// fitPlugins holds what is of no use in the file as it would be: a marketplace
// whose folder is not here, and a plugin whose marketplace the file has not,
// or has from another place than the layers say.
func (k *look) fitPlugins() {
	if !k.plugins() {
		return
	}
	for _, ptr := range slices.Sorted(maps.Keys(k.write)) {
		if marketOf(ptr) != "" && k.declared[ptr] != "" && k.folder(k.declared[ptr]) >= Missing {
			k.unput(ptr, NoFolder)
		}
	}
	file := k.after(slices.Collect(maps.Keys(k.write)))
	for _, ptr := range slices.Sorted(maps.Keys(k.write)) {
		_, from := pluginOf(ptr)
		if from == "" || from == official || !isOn(k.declared[ptr]) {
			continue
		}
		switch at := marketPointer(from); {
		case k.declared[at] != "" && k.folder(k.declared[at]) >= Missing:
			k.unput(ptr, NoFolder)
		case k.declared[at] == "" || !sameSource(file[at], k.declared[at]): // one in conflict is declared by none
			k.unput(ptr, NoMarket)
		}
	}
}

// seePlugins remembers as having been here what the layers say, whether a look
// found it in the file or not: an old copy of it may have it on.
func (k *look) seePlugins() {
	if !k.plugins() {
		return
	}
	for _, ptr := range keys(k.declared) {
		if outside(ptr) {
			k.next.see(nameOf(ptr), digest("true"), k.now)
		}
	}
}

// went remembers in s that what the records vouched for at ptr is in the
// layers: taken out of them since, nothing of it is still to go there.
func (k *look) went(s *Settled, ptr string) {
	if !k.plugins() || !outside(ptr) {
		return
	}
	delete(s.Pending, ptr)
	delete(s.Back, ptr)
	delete(s.Gone, ptr)
	now, _ := k.record(ptr)
	switch id, _ := pluginOf(ptr); {
	case id != "" && now != "":
		s.Installed[id] = now
		delete(s.Left, id)
	case id != "":
		delete(s.Installed, id)
		if at := markedAt(k.in.Plugins.Left[id]); at != 0 {
			s.Left[id] = at
		}
	case now != "":
		s.Known[marketOf(ptr)] = true
	default:
		delete(s.Known, marketOf(ptr))
	}
}

// settlePlugins remembers the records, once the plan is done: wrote are the
// pointers it writes. What they vouch for that is not yet where it is to go is
// remembered beside them.
func (k *look) settlePlugins(wrote []string) {
	if !k.plugins() {
		return
	}
	next := (&Settled{Installed: k.in.Plugins.Installed, Known: k.in.Plugins.Known, Aside: k.in.Plugins.Aside}).clone()
	for id, at := range k.in.Plugins.Left {
		next.Left[id] = markedAt(at)
	}
	file := k.after(wrote)
	layers, _ := compared(k.cur.values(), k.in.Home)
	for ptr, record := range k.next.Plugins.Pending {
		// Turned off meanwhile, it goes no further.
		if now, _ := k.record(ptr); isOn(file[ptr]) && !same(file[ptr], layers[ptr]) && (record == "" || now != "") {
			next.Pending[ptr] = record
			if k.next.Plugins.Back[ptr] {
				next.Back[ptr] = true
			}
		}
	}
	for _, ptr := range k.pointers() {
		if outside(ptr) && !same(file[ptr], layers[ptr]) && k.uninstalled(ptr) {
			next.Gone[ptr] = true
		}
	}
	k.next.Plugins = next
}

// PluginMembers are the plugins and the marketplaces a settings file names, by
// pointer, as they are compared. An error matches ErrDamaged or ErrUnreadable.
func PluginMembers(raw []byte, home Home) (Values, error) {
	if raw == nil {
		return Values{}, nil
	}
	v, _, _, err := readLive(raw, home, true)
	if err != nil {
		return nil, err
	}
	maps.DeleteFunc(v, func(ptr, _ string) bool { return !outside(ptr) })
	return v, nil
}

// Plugin returns the id of the plugin whose member ptr is, "" for any other
// pointer, and the marketplace it is installed from, "" for none.
func Plugin(ptr string) (id, market string) { return pluginOf(ptr) }

// PluginAt is the pointer of a plugin's member.
func PluginAt(id string) string { return decl.Pointer(pluginsMember, id) }

// MarketAt is the pointer of a marketplace's member.
func MarketAt(name string) string { return marketPointer(name) }

// Market returns the name of the marketplace whose member ptr is, "" for any
// other pointer.
func Market(ptr string) string { return marketOf(ptr) }

// Official is the marketplace Claude Code knows with no declaration, and
// updates by itself unless it is told not to.
const Official = official

// TurnsOn tells whether a plugin's member turns it on.
func TurnsOn(member string) bool { return isOn(member) }

// UpdatesItself tells whether Claude Code updates the plugins of a marketplace
// by itself, by its name and its member.
func UpdatesItself(name, member string) bool {
	switch readMarket(member).auto {
	case "true":
		return true
	case "false":
		return false
	}
	return name == official
}

// SameSource tells whether two marketplaces' members take it from one place.
func SameSource(a, b string) bool { return sameSource(a, b) }

// MarketFolder is the path of a marketplace that is a folder, or a file, by
// its member, "" for any other.
func MarketFolder(member string) string { return readMarket(member).folder }
