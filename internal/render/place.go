package render

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// place writes the captures into the layers, then combines them again: each
// must come out as the file has it, and nothing else move. One the layers
// cannot say is held, and the others go without it.
func (k *look) place() {
	k.marketless()
	var parts [][]Capture
	lists := map[string]int{}
	for _, c := range k.captures {
		// The rules of one of autoMode's lists go with the list.
		list := listKey(c.Pointer)
		if i, ok := lists[list]; ok {
			parts[i] = append(parts[i], c)
			continue
		}
		if list != "" {
			lists[list] = len(parts)
		}
		parts = append(parts, []Capture{c})
	}
	k.captures = nil
	slices.SortStableFunc(parts, func(a, b []Capture) int { return marketFirst(a[0], b[0]) })
	k.placeParts(parts)
}

// placeParts places the captures all at once, or, when they do not come out,
// half and half until the one that does not is alone.
func (k *look) placeParts(parts [][]Capture) {
	if len(parts) == 0 {
		return
	}
	captures := slices.Concat(parts...)
	src, cur, err := k.edited(captures)
	switch {
	case err == nil:
		k.src = src
		k.setLayers(cur)
		k.taken(captures)
	case len(parts) > 1:
		k.placeParts(parts[:len(parts)/2])
		k.placeParts(parts[len(parts)/2:])
	default:
		for _, c := range captures {
			if _, ok := k.answered[c.Pointer]; ok {
				k.untake(c.Pointer, whyNot(err))
			} else {
				k.hold(c.Pointer, whyNot(err))
				k.unplaced = append(k.unplaced, c)
			}
		}
	}
}

// whyNot is the reason the layers cannot have a capture, by its error.
func whyNot(err error) Why {
	switch {
	case errors.Is(err, errRefused):
		return Refused
	case errors.Is(err, errEmpty):
		return NotYet
	}
	return NoWay
}

// taken makes the base of what was captured what the file holds.
func (k *look) taken(captures []Capture) {
	for _, c := range captures {
		name, is := nameOf(c.Pointer), digest(c.New)
		k.settle(c.Pointer, c.New)
		delete(k.next.Came, name)
		if _, seen := k.next.Seen[name][is]; seen && k.next.Last[name] != is {
			k.next.returned(name, k.now)
		}
		if i := slices.IndexFunc(k.placed, func(p Capture) bool { return p.Pointer == c.Pointer }); i >= 0 {
			k.placed[i].Level, k.placed[i].New, k.placed[i].Both = c.Level, c.New, c.Both
			continue
		}
		k.placed = append(k.placed, c)
	}
}

var (
	// errMoved reports captures that do not come out of the layers.
	errMoved = errors.New("render: the captures do not come out of the layers")
	// errRefused reports a layer the config group's scan would hold whole.
	errRefused = errors.New("render: the group's scan takes the layer for one with a credential")
	// errEmpty reports a layer left with something empty in it that an older
	// release of the group's drops: a part of a value, or a list of autoMode's.
	errEmpty = errors.New("render: a machine of the group would drop what is empty in the layer")
)

// edited returns the layers with the captures in them, and what they combine
// to: an error when a capture does not come out of it, or anything else
// changed, or the group would not publish it.
func (k *look) edited(captures []Capture) (Sources, Desired, error) {
	e := editors{src: k.src}
	for i := range captures {
		if err := k.edit(&e, &captures[i], captures[:i]); err != nil {
			return Sources{}, Desired{}, err
		}
	}
	src, err := e.done()
	if err != nil {
		return Sources{}, Desired{}, err
	}
	cur, err := Combine(src)
	if err != nil {
		return Sources{}, Desired{}, err
	}
	was, _ := compared(k.cur.values(), k.in.Home)
	is, _ := compared(cur.values(), k.in.Home)
	captured := map[string]bool{}
	for _, c := range captures {
		captured[c.Pointer] = true
		// A list is left with no rule, or given its first, with its rules;
		// while the file has one, it says nothing itself.
		list := listKey(c.Pointer)
		if list != "" && (is[list] == "" || is[list] == k.live.values[list] || k.ruled(k.live.values, list)) {
			captured[list] = true
		}
		switch {
		case !same(is[c.Pointer], c.New) || cur.Undecided[c.Pointer]:
			return Sources{}, Desired{}, errMoved
		case !k.in.Policy.EmptyParts && !machineKey(c.Pointer) && (holdsEmpty(c.New) || cur.emptied(k.cur, list)):
			return Sources{}, Desired{}, errEmpty // a machine's own layer is written by its own release
		}
	}
	for _, ptr := range keys(was, is) {
		if !captured[ptr] && !same(was[ptr], is[ptr]) {
			return Sources{}, Desired{}, errMoved
		}
	}
	for ptr := range k.cur.Undecided {
		if !captured[ptr] && !cur.Undecided[ptr] {
			return Sources{}, Desired{}, errMoved
		}
	}
	return src, cur, nil
}

// Says are what the layers say together, as a look on the machine whose home
// is home compares it, and the settings they hold in conflict.
func Says(layers Sources, home Home) (Values, map[string]bool, error) {
	d, err := Combine(layers)
	if err != nil {
		return nil, nil, err
	}
	v, _ := compared(d.values(), home)
	return v, d.Undecided, nil
}

// Empty tells whether pointer is a rule of one of autoMode's lists that v has
// with no rule: what it says is lost when the rule goes again, unless it is
// put back (Back.List).
func Empty(v Values, pointer string) bool {
	list := listKey(pointer)
	return list != "" && list != pointer && v[list] == emptyList
}

// Back is a value to put back in the layers, where it was.
type Back struct {
	Pointer, Value string // "" for none
	Level          Level
	// List is set for a rule that was the first of one of autoMode's lists:
	// the list was there before it, with none.
	List bool
}

// PutBack returns the layers saying b: what takes a capture back. An error
// says why they cannot (NoWay, Refused, NotYet), or matches ErrUndecided.
func PutBack(layers Sources, b Back, home Home, policy Policy) (Sources, error) {
	d, err := Combine(layers)
	if err != nil {
		return Sources{}, err
	}
	pointer := b.Pointer
	says, _ := compared(d.values(), home)
	c := []Capture{{Pointer: pointer, Old: says[pointer], New: b.Value}}
	if b.Value == "" {
		delete(says, pointer)
	} else {
		says[pointer] = b.Value
	}
	if list := listKey(pointer); b.List && b.Value == "" && !says.rule(list) {
		says[list] = emptyList
	}
	k := &look{in: Input{Layers: layers, Home: home, Policy: policy}, src: layers, live: live{values: says}, level: &b.Level}
	k.setLayers(d)
	out, _, err := k.edited(c)
	if err != nil {
		return Sources{}, fmt.Errorf("render: %s %s", Name(pointer), whyNot(err))
	}
	return out, nil
}

// editors edit the layers, each read and written once.
type editors struct {
	src  Sources
	open [levels]*decl.Editor
}

func (e *editors) at(l Level) (*decl.Editor, error) {
	if e.open[l] == nil {
		var err error
		if e.open[l], err = decl.Open(e.src[l].Path, e.src[l].Data); err != nil {
			return nil, err
		}
	}
	return e.open[l], nil
}

func (e *editors) done() (Sources, error) {
	out := e.src
	for l, d := range e.open {
		if d == nil {
			continue
		}
		data, err := d.Bytes()
		if err != nil {
			return Sources{}, err
		}
		if workspace.Sniff(data) && !workspace.Sniff(out[l].Data) {
			return Sources{}, errRefused
		}
		out[l].Data = data
	}
	return out, nil
}

// levelOf is the layer a change of the setting at ptr goes into: a machine
// key's, this machine's; any other's, the one that decides it, but for the
// shared layer, which a capture writes for a plugin or a marketplace alone
// (pluginLevel): the profile's says otherwise above it (D14e-3). value is what
// goes into it, and beside the captures placed before it.
func (k *look) levelOf(ptr, value string, beside []Capture) Level {
	if k.level != nil {
		return *k.level
	}
	l := k.cur.layers[Machine]
	if _, ok := l.Units[ptr]; ok || machineKey(ptr) || l.Undecided[ptr] || l.RemovedUnits[ptr] {
		return Machine
	}
	if l, ok := k.pluginLevel(ptr, value, beside); ok {
		return l
	}
	return Profile
}

// says tells whether a layer says anything of the setting at ptr.
func (l layer) says(ptr string) bool {
	_, ok := l.Units[ptr]
	return ok || l.Undecided[ptr] || l.RemovedUnits[ptr]
}

// edit writes one capture into the layers, after those in beside.
func (k *look) edit(e *editors, c *Capture, beside []Capture) error {
	ptr := c.Pointer
	c.Level = k.levelOf(ptr, c.New, beside)
	if set, element, ok := listOf(ptr); ok {
		return k.editRule(e, c, set, element)
	}
	at, err := e.at(c.Level)
	if err != nil {
		return err
	}
	if emptyLists[ptr] {
		if c.New != "" {
			return at.DeclareSet(ptr)
		}
		return k.dropEmpty(e, ptr)
	}
	if below := k.cur.below(c.Level, ptr); c.New != "" && below != "" && !isHooks(ptr) && same(below, c.New) {
		// What the layers below give already is theirs to change.
		if err := at.Set(ptr, nil); err != nil {
			return err
		}
		at.DropRemoval(ptr)
		return nil
	}
	var value []byte
	if c.New != "" {
		value = []byte(c.New)
	}
	if err := at.Set(ptr, value); err != nil {
		return err
	}
	// What the layers below give shows through a setting taken away, and
	// beside an event's own hooks: it is taken away too. Over any other
	// value it does not show, and needs no removal.
	if (value == nil || isHooks(ptr)) && k.cur.gives(c.Level, ptr) {
		return at.AddRemoval(ptr)
	}
	at.DropRemoval(ptr)
	return nil
}

// dropEmpty takes the list at set away from each layer that holds it with no
// element, but the shared one.
func (k *look) dropEmpty(e *editors, set string) error {
	for _, l := range []Level{Profile, Machine} {
		if _, ok := k.cur.layers[l].Sets[set]; !ok {
			continue
		}
		at, err := e.at(l)
		if err != nil {
			return err
		}
		at.DropEmpty(set)
	}
	return nil
}

// editRule writes a rule added or taken away.
func (k *look) editRule(e *editors, c *Capture, set, element string) error {
	if c.New == "" {
		in := map[Level]bool{}
		// The layers may write it otherwise than this machine does: with its
		// home as another machine, whose home it is not, has it.
		for _, ptr := range append([]string{c.Pointer}, k.spelled[c.Pointer]...) {
			_, as, _ := listOf(ptr)
			for _, l := range k.cur.Sets[set][as] {
				c.Level = max(l, Profile)
				in[c.Level] = true
				at, err := e.at(c.Level)
				if err != nil {
					return err
				}
				if l == Shared {
					err = at.AddRemoval(ptr)
				} else {
					err = at.RemoveElement(set, as)
				}
				if err != nil {
					return err
				}
			}
		}
		if c.Both = len(in) > 1; c.Both {
			c.Level = Profile
		}
		if !emptyLists[set] || k.emptyHere(set) {
			return nil
		}
		// The file has no such list at all, or has others' rules in it: one
		// left empty would say more.
		return k.dropEmpty(e, set)
	}
	c.Level = Profile
	for l := Machine; l >= Profile; l-- {
		if slices.Contains(k.cur.layers[l].RemovedElements[set], element) {
			at, err := e.at(l)
			if err != nil {
				return err
			}
			at.DropRemoval(c.Pointer)
		}
	}
	if slices.Contains(k.cur.layers[Shared].Sets[set], element) {
		return nil // the shared layer gives it, and nothing above takes it away now
	}
	if k.level != nil {
		c.Level = max(*k.level, Profile)
	}
	at, err := e.at(c.Level)
	if err != nil {
		return err
	}
	return at.AddElement(set, element)
}

// emptied tells whether a layer of d holds the list with no rule in it, and
// was has it not so.
func (d Desired) emptied(was Desired, list string) bool {
	for l := range d.layers {
		rules, ok := d.layers[l].Sets[list]
		old, had := was.layers[l].Sets[list]
		if ok && len(rules) == 0 && (!had || len(old) > 0) {
			return true
		}
	}
	return false
}

// ruled tells whether values, the file's or what it will be, have a rule in
// one of autoMode's lists, one that is not compared counted.
func (k *look) ruled(values Values, list string) bool {
	return values.rule(list) || k.live.apart.rule(list)
}

// emptyHere tells whether the file, once this look is done, has the list with
// no rule the layers can say.
func (k *look) emptyHere(list string) bool {
	return (k.live.values[list] == emptyList || k.live.apart.rule(list)) && !k.after(slices.Collect(maps.Keys(k.write))).rule(list)
}

// below is the value the layers below level give the setting at ptr, "" for
// none or one in conflict.
func (d Desired) below(level Level, ptr string) string {
	given := ""
	for _, l := range d.layers[:level] {
		if l.RemovedUnits[ptr] || l.Undecided[ptr] {
			given = ""
		}
		if v, ok := l.Units[ptr]; ok {
			given = v
		}
	}
	return given
}

// gives tells whether a layer below level gives the setting at ptr, or holds
// it in conflict, and none between takes it away.
func (d Desired) gives(below Level, ptr string) bool {
	given := false
	for _, l := range d.layers[:below] {
		if l.RemovedUnits[ptr] {
			given = false
		}
		if _, ok := l.Units[ptr]; ok || l.Undecided[ptr] {
			given = true
		}
	}
	return given
}

// fit holds what would be written and this machine's file cannot hold as it
// is declared: the others go without it.
func (k *look) fit() {
	k.unputAll(k.in.Policy.Unfit)
	k.fitPlugins()
	bad := map[string]Why{}
	for _, ptr := range k.unfit(slices.Sorted(maps.Keys(k.write))) {
		bad[ptr] = NotHere
	}
	k.unputAll(bad)
}

// unputAll holds what would be written at the pointers of bad. One of
// autoMode's lists is left with no rule only once its last one goes: when
// that waits, the list does with it, unsaid.
func (k *look) unputAll(bad map[string]Why) {
	for _, ptr := range slices.Sorted(maps.Keys(bad)) {
		if _, ok := k.write[ptr]; ok && !emptyLists[ptr] {
			k.unput(ptr, bad[ptr])
		}
	}
	for _, list := range slices.Sorted(maps.Keys(emptyLists)) {
		base, ok := k.write[list]
		switch why, is := bad[list]; {
		case !ok:
		case k.ruled(k.after(slices.Collect(maps.Keys(k.write))), list):
			k.settle(list, base)
			delete(k.write, list)
		case is:
			k.unput(list, why)
		}
	}
}

// unput leaves what was to be written at ptr waiting, as it was.
func (k *look) unput(ptr string, why Why) {
	name := nameOf(ptr)
	k.settle(ptr, k.write[ptr])
	delete(k.write, ptr)
	if to, ok := k.mended[ptr]; ok {
		delete(k.next.Healed, to) // it was not put back
	}
	delete(k.arrived, name)
	k.next.arrivedAs(name, k.begin) // as it was: nothing arrived
	if _, ok := k.answered[ptr]; ok {
		k.untake(ptr, why)
	} else {
		k.hold(ptr, why)
	}
}

// unfit returns the settings of ptrs that the file cannot be made to hold.
func (k *look) unfit(ptrs []string) []string {
	if _, ok := k.made(ptrs); ok {
		return nil
	}
	if len(ptrs) == 1 {
		return ptrs
	}
	half := len(ptrs) / 2
	bad := append(k.unfit(ptrs[:half]), k.unfit(ptrs[half:])...)
	rest := slices.DeleteFunc(slices.Clone(ptrs), func(ptr string) bool { return slices.Contains(bad, ptr) })
	if _, ok := k.made(rest); !ok {
		return ptrs // each alone, but not together
	}
	return bad
}

// made makes the settings file with what is declared at ptrs in it, nil when
// nothing changes, and reads it again: ok when it holds what was meant, and
// no more.
func (k *look) made(ptrs []string) (out []byte, ok bool) {
	if len(ptrs) == 0 {
		return nil, true
	}
	want := k.after(ptrs)
	e := Edit{Units: map[string]string{}, Lists: map[string]ListEdit{}}
	written := map[string]bool{}
	for _, ptr := range ptrs {
		written[ptr] = true
		v := k.declared[ptr]
		set, element, isElement := listOf(ptr)
		switch {
		case isElement && v == "":
			l := e.Lists[set]
			l.Remove = append(l.Remove, element)
			e.Lists[set] = l
		case isElement:
			l := e.Lists[set]
			l.Add = append(l.Add, element)
			e.Lists[set] = l
		case emptyLists[ptr]:
			l := e.Lists[ptr] // kept empty, or gone, below
			e.Lists[ptr] = l
		case isHooks(ptr):
			e.Units[ptr] = putBack(v, k.live.left[ptr])
		default:
			e.Units[ptr] = v
		}
	}
	for set, l := range e.Lists {
		l.Keep = want[set] == emptyList
		e.Lists[set] = l
	}
	out, err := Patch(k.in.Live, e, k.in.Home)
	if err != nil {
		return nil, false
	}
	now, _ := compared(k.cur.values(), k.in.Home)
	got, err := readFile(out, k.in.Home, k.in.Policy.Ours, k.plugins(), append(slices.Clone(k.known), now)...)
	if err != nil || !maps.Equal(got.apart, k.live.apart) {
		return nil, false
	}
	for _, ptr := range keys(want, got.values) {
		if (!isHooks(ptr) || written[ptr]) && !same(want[ptr], got.values[ptr]) {
			return nil, false
		}
	}
	for _, ptr := range keys(k.live.hooks, got.hooks) {
		if written[ptr] && !slices.Equal(ids(k.live.left[ptr]), ids(got.left[ptr])) || !written[ptr] && k.live.hooks[ptr] != got.hooks[ptr] {
			return nil, false
		}
	}
	if bytes.Equal(out, k.in.Live) {
		return nil, true
	}
	return out, true
}

// ids are the names of what was left out of an event's hooks, sorted.
func ids(left []leftOut) []string {
	var out []string
	for _, l := range left {
		out = append(out, l.id())
	}
	slices.Sort(out)
	return out
}

// holdsEmpty tells whether a canonical value has an empty list or object in
// it, which a release before this one drops.
func holdsEmpty(v string) bool {
	for i := 0; i < len(v); i++ {
		switch {
		case v[i] == '"':
			i = skip([]byte(v), i) - 1
		case strings.HasPrefix(v[i:], "[]"), strings.HasPrefix(v[i:], "{}"):
			return true
		}
	}
	return false
}

// wideSettings are the settings whose every new value may widen a profile:
// those adoption never shares because they run or name what a profile may
// run, reach or log in as, and what reads files by a command.
var wideSettings = map[string]bool{"apiKeyHelper": true, "statusLine": true, "fileSuggestion": true, "otelHeadersHelper": true,
	"awsAuthRefresh": true, "awsCredentialExport": true, "gcpAuthRefresh": true, "customHeadersHelper": true, "proxyAuthHelper": true,
	"processWrapper": true, "sandbox": true, "enableAllProjectMcpServers": true, "enabledMcpjsonServers": true,
	"disabledMcpjsonServers": true, "allowedMcpServers": true, "deniedMcpServers": true, "forceLoginMethod": true,
	"forceLoginOrgUUID": true, "allowedHttpHookUrls": true, "httpHookAllowedEnvVars": true}

// wideEnv are the variables that say where a session's requests go, or what
// it runs.
var wideEnv = []string{"ANTHROPIC_*", "*_PROXY", "NODE_OPTIONS", "BASH_ENV", "PATH", "CLAUDE_CODE_*", "RUKI_*", "NODE_EXTRA_CA_CERTS"}

var bypass = regexp.MustCompile(`^"(?:bypassPermissions|auto|dontAsk|acceptEdits)"$`)

// Widens tells whether a change of the setting at ptr, from was to is, gives
// a profile more than it had: what it may do unasked, run, reach, or where
// its work goes (D14e-23).
func Widens(ptr, was, is string) bool {
	if same(was, is) {
		return false
	}
	if set, _, ok := listOf(ptr); ok {
		switch set {
		case "/permissions/allow", "/permissions/additionalDirectories", "/autoMode/allow", "/autoMode/environment":
			return is != ""
		case "/permissions/deny", "/permissions/ask":
			return is == ""
		case "/autoMode/soft_deny", "/autoMode/hard_deny":
			return true // a rule taken away, or one that takes the place of the built-in ones
		}
		return false
	}
	parts, err := decl.Tokens(ptr)
	if err != nil {
		return false
	}
	switch {
	case isHooks(ptr):
		return is != ""
	case ptr == "/permissions/defaultMode":
		return bypass.MatchString(is)
	case ptr == "/skipDangerousModePermissionPrompt", ptr == "/disableAllHooks":
		return is == "true"
	case parts[0] == "permissions", parts[0] == "autoMode":
		// A list gone empty, or a guard taken off.
		return emptyLists[ptr] || strings.HasPrefix(parts[len(parts)-1], "disable") || strings.HasPrefix(parts[len(parts)-1], "block") ||
			strings.HasPrefix(parts[len(parts)-1], "deny")
	case parts[0] == "env" && len(parts) == 2:
		return slices.ContainsFunc(wideEnv, func(pattern string) bool {
			ok, _ := path.Match(pattern, strings.ToUpper(parts[1]))
			return ok
		})
	}
	if _, from := pluginOf(ptr); from != "" {
		return isOn(is) && !isOn(was)
	}
	if marketOf(ptr) != "" && is != "" {
		return was == "" || !sameSource(was, is) || readMarket(is).auto == "true" && readMarket(was).auto != "true"
	}
	return is != "" && wideSettings[parts[0]]
}
