package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/decl"
)

// A model of one profile over time on two machines (design 35, "The
// randomized model"): on each, the app as it is reported to write its
// settings, several sessions with a copy of their own that each writes whole;
// the owner, who changes settings in any of them, and answers now and then
// what waits; Ruki's own hook; and Ruki, which looks now and then and may
// stop half way. The group changes the layers both share. What must hold
// whatever happens is checked at every look.

// session is one running Claude Code: its copy of the settings, nil when the
// next save reads the file, and when it last wrote it.
type session struct {
	copy  map[string]any
	wrote time.Time
}

// box is one machine.
type box struct {
	*world
	name     string
	sessions [3]session
	touched  time.Time
	good     []byte // the file as the last look left it
	last     Plan   // the last look's
	// recorded is the file as what is remembered has it, copies the file at each
	// look that could be one to go back to, the newest first, and owed the
	// answers of a plan that stopped, for what it was to do.
	recorded []byte
	copies   [][]byte
	owed     map[string]Take
	// since the last look: the settings changed, by a session that had read
	// the file or not; whether the group changed a layer, or Ruki stopped.
	edits                 map[string]bool
	stale, group, stopped bool
	// agreed is the last value both the file and the layers had of a setting
	// or a rule as a look ended, and gave what a look wrote of the group's:
	// the model's own record of whose a change is. unsure are the values a
	// plan was to put in the layers when it stopped before it could say that
	// they have them, and written whether they do: another machine's change to
	// the same, or back, is not told from its own. meant are those it was to
	// put in the file when it stopped before it could say so: nor is the
	// owner's change to the same from its own.
	agreed, unsure, meant Values
	gave, written         map[string]bool
	// seen are the values each look found or left, and known those of looks
	// done whole, which Ruki remembers; reverted what an old copy put back
	// since the last look.
	seen     map[string]map[string]bool
	known    map[string]map[string]bool
	reverted map[string]bool
}

type model struct {
	t     *testing.T
	r     *rand.Rand
	now   time.Time
	boxes [2]*box
	// named are the settings and rules any layer ever gave, or the owner said
	// are the group's to say. released are the credentials they said may go.
	named    map[string]bool
	released map[string]bool
	secrets  int
	resting  bool // nobody changes or answers anything, and Ruki is let finish
	restless bool // the owner keeps going back on one setting
	log      []string
	// What happened, so that the test shows it tried.
	counts map[string]int
}

// mark is in every credential the owner writes here, each with its number:
// none may reach a layer that the owner did not release.
var mark = regexp.MustCompile(`(?:hunter|Zx9Kq2Lm7Pw)\d+`)

// conflicts are the settings the group may have in conflict, with two values.
var conflicts = map[string][2]string{"/language": {`"it"`, `"pt"`}, "/env/EDITOR": {`"5"`, `"6"`},
	"/hooks/Stop": {`[{"hooks":[{"command":"e.exe","type":"command"}]}]`, `[{"hooks":[{"command":"f.exe","type":"command"}]}]`}}

const rukis = "ruki.exe"

func (m *model) pick(list ...string) string { return list[m.r.IntN(len(list))] }

func (m *model) say(format string, args ...any) { m.log = append(m.log, fmt.Sprintf(format, args...)) }

func (m *model) fail(b *box, format string, args ...any) {
	m.t.Helper()
	m.t.Fatalf("on %s: %s\n%s\nfile %s\nlayers\n%s%s%s", b.name, fmt.Sprintf(format, args...), strings.Join(m.log[max(0, len(m.log)-40):], "\n"),
		b.live, b.layers[0].Data, b.layers[1].Data, b.layers[2].Data)
}

// changed tells the sessions the file changed: each reads it again, but for
// one that takes the change for the echo of its own write, five seconds
// after it, and one that has not read it yet.
func (m *model) changed(b *box, by int) {
	b.touched = m.now
	for i := range b.sessions {
		s := &b.sessions[i]
		if i != by && m.now.Sub(s.wrote) > 5*time.Second && m.r.IntN(10) > 0 {
			s.copy = nil
		}
	}
}

// raw is the file's every setting, rule and handler, none kept out.
func (b *box) raw(file []byte) Values {
	v := b.values(file)
	for ptr, value := range maps.Clone(v) {
		if isHooks(ptr) {
			delete(v, ptr)
			groups, _ := groupsOf(value)
			for _, g := range groups {
				for _, h := range g.handlers {
					v[ptr+" "+g.rest+h] = inList
				}
			}
		}
	}
	return v
}

// values are the file's as they are compared, hooks whole.
func (b *box) values(file []byte) Values {
	if file == nil {
		return Values{}
	}
	v, _, _, err := readLive(file, b.home, false)
	if err != nil {
		return Values{}
	}
	return v
}

// save is a session's save of one change: its whole copy.
func (m *model) save(b *box, i int, what string, change func(x map[string]any)) {
	s := &b.sessions[i]
	if s.copy == nil {
		s.copy = parsed(m.t, string(b.live))
	}
	text := func() []byte {
		data, err := json.MarshalIndent(s.copy, "", "  ")
		if err != nil {
			m.t.Fatal(err)
		}
		return data
	}
	old, now := b.values(text()), b.values(b.live)
	for _, ptr := range keys(old, now) {
		if !same(old[ptr], now[ptr]) {
			b.reverted[ptr], b.stale = true, true
		}
	}
	if len(b.reverted) > 1 {
		m.counts["saves of an old copy"]++
	}
	change(s.copy)
	b.live = text()
	after := b.values(b.live)
	for _, ptr := range keys(now, after) {
		if !same(now[ptr], after[ptr]) {
			b.edits[ptr] = true
		}
	}
	s.copy = parsed(m.t, string(b.live))
	s.wrote = m.now
	m.say("%s, session %d: %s", b.name, i, what)
	m.changed(b, i)
}

// secret is a new credential.
func (m *model) secret(kind string) string {
	m.secrets++
	return kind + strconv.Itoa(m.secrets)
}

// owner is one thing the owner, or an agent, does in a session.
func (m *model) owner(b *box) {
	i := m.r.IntN(len(b.sessions))
	toggle := func(x map[string]any, key, list, rule string) {
		l := rules(x, key, list)
		if j := slices.Index(l, any(rule)); j >= 0 {
			l = slices.Delete(slices.Clone(l), j, j+1)
		} else {
			l = append(slices.Clone(l), rule)
		}
		x[key].(map[string]any)[list] = l
	}
	env := func(x map[string]any, name, v string) {
		e, _ := x["env"].(map[string]any)
		if e == nil {
			e = map[string]any{}
		}
		e[name] = v
		x["env"] = e
	}
	hook := func(x map[string]any, command string, extra map[string]any) {
		hooks, _ := x["hooks"].(map[string]any)
		if hooks == nil {
			hooks = map[string]any{}
			x["hooks"] = hooks
		}
		stop, _ := hooks["Stop"].([]any)
		h := map[string]any{"type": "command", "command": command}
		maps.Copy(h, extra)
		hooks["Stop"] = append(slices.Clone(stop), map[string]any{"matcher": m.pick("", "Bash"), "hooks": []any{h}})
	}
	if m.restless && m.r.IntN(2) == 0 {
		m.save(b, i, "verbose, or not", func(x map[string]any) { v, _ := x["verbose"].(bool); x["verbose"] = !v })
		return
	}
	switch n := m.r.IntN(26); {
	case n < 4:
		v := m.pick("opus", "sonnet", "haiku")
		m.save(b, i, "model "+v, func(x map[string]any) { x["model"] = v })
	case n < 5:
		m.save(b, i, "fast mode", func(x map[string]any) {
			if _, ok := x["fastMode"]; ok {
				delete(x, "fastMode")
			} else {
				x["fastMode"] = true
			}
		})
	case n < 8:
		v := m.pick("es", "en", "fr")
		m.save(b, i, "language "+v, func(x map[string]any) { x["language"] = v })
	case n < 9:
		m.save(b, i, "no language", func(x map[string]any) { delete(x, "language") })
	case n < 13:
		list, rule := m.pick("allow", "deny"), m.pick("Bash(a)", "Bash(b)", `Read(C:\Users\Person\x)`, `Read(D:\Homes\Other\x)`, "Bash(c/d~e)", "Bash(ruki-home)")
		m.save(b, i, "rule "+list+" "+rule, func(x map[string]any) { toggle(x, "permissions", list, rule) })
	case n < 15:
		list := m.pick("allow", "hard_deny")
		if m.r.IntN(4) == 0 {
			m.save(b, i, "autoMode, no "+list, func(x map[string]any) {
				if a, ok := x["autoMode"].(map[string]any); ok {
					delete(a, list)
				}
			})
			return
		}
		m.save(b, i, "autoMode "+list, func(x map[string]any) { toggle(x, "autoMode", list, m.pick("x", "$defaults")) })
	case n < 16:
		name, v := m.pick("EDITOR", "ANTHROPIC_BASE_URL"), m.pick("1", "2")
		m.save(b, i, "env "+name+" "+v, func(x map[string]any) { env(x, name, v) })
	case n < 17:
		m.save(b, i, "a hook", func(x map[string]any) {
			hook(x, m.pick("a.exe", `C:\Users\Person\b.exe`), map[string]any{"args": []any{}})
		})
	case n < 18:
		m.save(b, i, "no hooks", func(x map[string]any) { delete(x, "hooks") })
	case n < 19:
		m.save(b, i, "a secret rule", func(x map[string]any) {
			toggle(x, "permissions", "allow", "Bash(x --password "+m.secret("hunter")+")")
		})
	case n < 20:
		m.save(b, i, "a secret variable", func(x map[string]any) {
			env(x, m.pick("MY_TOKEN", "X_API_KEY", "URL"), "postgres://u:"+m.secret("Zx9Kq2Lm7Pw")+"@h/d")
		})
	case n < 23 && n >= 22:
		m.save(b, i, "a secret under a setting's name", func(x map[string]any) {
			env(x, m.pick("MS_CLIENT_SECRET", "MAX_API_KEY", "USE_AUTH_TOKEN"), m.secret("hunter")+"hunter")
		})
	case n < 24 && n >= 23:
		m.save(b, i, "a secret in exec form", func(x map[string]any) {
			hook(x, "docker", map[string]any{"args": []any{"login", "-p", m.secret("hunter")}})
		})
	case n < 25 && n >= 24:
		m.save(b, i, "a secret header", func(x map[string]any) {
			hook(x, "a.exe", map[string]any{"headers": map[string]any{"Authorization": "Bearer " + m.secret("hunter")}})
		})
	case n < 21:
		m.save(b, i, "a secret model", func(x map[string]any) { x["model"] = "https://u:" + m.secret("hunter") + "@h/m" })
	case n < 22:
		m.save(b, i, "a variable named a secret", func(x map[string]any) { env(x, "ghp_"+m.secret("Zx9Kq2Lm7Pw")+strings.Repeat("a1B2", 7), "1") })
	default:
		m.save(b, i, "a secret hook", func(x map[string]any) {
			command := "x --password " + m.secret("hunter")
			for range 1 + m.r.IntN(3) { // of both matchers, perhaps
				hook(x, command, nil)
			}
		})
	}
}

// notices puts Ruki's own hook in the file, or takes it out, as a command of
// hers does, beside what is there.
func (m *model) notices(b *box) {
	x := parsed(m.t, string(b.live))
	hooks, _ := x["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
		x["hooks"] = hooks
	}
	event := m.pick("SessionStart", "Stop")
	groups, _ := hooks[event].([]any)
	out := false
	for _, g := range groups {
		// Ruki's may be in a group with others, where a look put it back.
		group := g.(map[string]any)
		handlers, _ := group["hooks"].([]any)
		group["hooks"] = slices.DeleteFunc(handlers, func(h any) bool {
			ours := h.(map[string]any)["command"] == rukis
			out = out || ours
			return ours
		})
	}
	hooks[event] = slices.DeleteFunc(groups, func(g any) bool { return len(g.(map[string]any)["hooks"].([]any)) == 0 })
	if !out {
		hooks[event] = append(groups, map[string]any{"hooks": []any{map[string]any{"type": "command", "command": rukis}}})
	}
	data, err := json.MarshalIndent(x, "", "  ")
	if err != nil {
		m.t.Fatal(err)
	}
	b.live = data
	m.say("%s: Ruki's hook in %s, in or out", b.name, event)
	m.changed(b, -1)
}

// groups is one change of the layers both share: a person's edit, or what a
// third machine captured.
func (m *model) groups() {
	b := m.boxes[0]
	edit := func(l Level, op func(p string, data []byte) ([]byte, error)) {
		out, err := op(b.layers[l].Path, b.layers[l].Data)
		if err != nil || bytes.Equal(out, b.layers[l].Data) {
			return
		}
		for _, b := range m.boxes {
			b.layers[l].Data, b.group = out, true
		}
	}
	level := []Level{Profile, Profile, Shared}[m.r.IntN(3)]
	list := m.pick("/permissions/allow", "/permissions/deny", "/autoMode/allow")
	rule := m.pick("Bash(a)", "Bash(b)", `Read(Z:\RUKI-HOME\x)`, `Read(D:\Homes\Other\x)`, "Bash(g)", "Bash(h)")
	if m.r.IntN(12) == 0 {
		rule = "Bash(RUKI-HOME)"
	}
	if list == "/autoMode/allow" {
		rule = m.pick("x", "y")
	}
	switch n := m.r.IntN(13); {
	case n < 3:
		v := m.pick(`"es"`, `"en"`, `"de"`)
		m.say("group: %s language %s", level, v)
		edit(level, func(p string, data []byte) ([]byte, error) { return decl.Set(p, data, "/language", []byte(v)) })
	case n < 4:
		m.say("group: %s no language", level)
		edit(level, func(p string, data []byte) ([]byte, error) { return decl.Set(p, data, "/language", nil) })
	case n < 6:
		m.say("group: %s %s with %s", level, list, rule)
		edit(level, func(p string, data []byte) ([]byte, error) { return decl.AddElement(p, data, list, rule) })
	case n < 8:
		m.say("group: %s %s without %s", level, list, rule)
		edit(level, func(p string, data []byte) ([]byte, error) { return decl.RemoveElement(p, data, list, rule) })
	case n < 9:
		hooks := `[{"hooks":[{"command":"` + m.pick("g.exe", "h.exe") + `","type":"command"}]}]`
		m.say("group: %s hooks %s", level, hooks)
		edit(level, func(p string, data []byte) ([]byte, error) { return decl.Set(p, data, "/hooks/Stop", []byte(hooks)) })
	case n < 10:
		ptr := m.pick("/language", list+decl.Pointer(rule), "/hooks/Stop")
		m.say("group: profile takes %s away", ptr)
		edit(Profile, func(p string, data []byte) ([]byte, error) { return decl.AddRemoval(p, data, ptr) })
	case n < 11:
		ptr := m.pick("/language", "/env/EDITOR", "/hooks/Stop")
		m.say("group: a conflict in %s, of %s", level, ptr)
		edit(level, func(p string, data []byte) ([]byte, error) {
			if data == nil {
				data = []byte("{}\n")
			}
			a, _ := decl.Set(p, data, ptr, []byte(conflicts[ptr][0]))
			b, _ := decl.Set(p, data, ptr, []byte(conflicts[ptr][1]))
			return decl.Merge(p, data, a, b)
		})
	case n < 12:
		m.say("group: the list %s of %s gone", list, level)
		edit(level, func(p string, data []byte) ([]byte, error) { return decl.DropSet(p, data, list) })
	default:
		// On one of its values, on what it was before, or on none.
		ptr := m.pick("/language", "/env/EDITOR", "/hooks/Stop")
		value := []byte(conflicts[ptr][m.r.IntN(2)])
		switch v := m.boxes[0].agreed[ptr]; {
		case m.r.IntN(3) == 0:
			value = nil
		case v != "" && !isHooks(ptr) && m.r.IntN(2) == 0:
			value = []byte(v)
		}
		m.say("group: a conflict of %s settled on %s", ptr, value)
		for _, l := range []Level{Shared, Profile} {
			edit(l, func(p string, data []byte) ([]byte, error) {
				if d, err := decl.Read(p, data); err != nil || !d.Undecided[ptr] {
					return data, err
				}
				return decl.Set(p, data, ptr, value)
			})
		}
	}
}

// answers are what the owner says of what the last look held or kept.
func (m *model) answers(b *box) map[string]Take {
	out := map[string]Take{}
	if b.last.Lost() {
		return out // lost has them
	}
	for _, h := range slices.Concat(b.last.Held, b.last.Kept) {
		if m.r.IntN(2) == 0 {
			out[h.ID()] = Take(1 + m.r.IntN(int(TakeKeep)))
		}
	}
	return out
}

// release remembers the credentials in what the owner lets go, by what is
// there now.
func (m *model) release(b *box, h Held) {
	v := b.values(b.live)[h.Pointer]
	text := h.Pointer + v
	if isHooks(h.Pointer) {
		text = ""
		groups, _ := groupsOf(v)
		for _, g := range groups {
			for _, x := range g.handlers {
				if (leftOut{rest: g.rest, handler: x}).id() == h.Part {
					text = x
				}
			}
		}
	}
	for _, s := range mark.FindAllString(text, -1) {
		m.released[s] = true
		m.counts["credentials released"]++
	}
}

// look is one look of a machine, and what must hold of it.
func (m *model) look(b *box) {
	m.t.Helper()
	if m.now.Sub(b.touched) < 10*time.Second {
		return // the quiet rule (D14e-8)
	}
	b.now = m.now
	before, layers, state := b.live, b.layers, b.state
	taken := map[string]Take{}
	answers := map[string]Take{}
	if !m.resting && m.r.IntN(5) == 0 {
		b.policy.Take = m.answers(b)
	}
	defer m.refused(b)()
	p, err := Look(b.input())
	switch {
	case errors.Is(err, ErrTake):
		if len(b.edits) == 0 && !b.group && !b.stopped {
			b.policy.Take = nil
			now, err := Look(b.input())
			m.fail(b, "an answer for what is held was refused, with nothing changed: %v were there, and are %v, %v", missing(b.last, now), missing(now, b.last), err)
		}
		m.counts["answers come late"]++
		b.policy.Take = nil
		p, err = Look(b.input())
	case err == nil && len(b.policy.Take) > 0:
		for _, h := range slices.Concat(b.last.Held, b.last.Kept) {
			if t, ok := b.policy.Take[h.ID()]; ok {
				m.say("%s, the owner: %s %s, %s: %d", b.name, h.Pointer, h.Part, h.Why, t)
				switch {
				case t == TakeLive, h.Part == "" && taken[h.Pointer] != TakeLive: // an event's handlers are answered one by one
					taken[h.Pointer] = t
				}
				if h.Part == "" && t == TakeDeclared && len(h.Found) == 0 && h.Why != HereOnly {
					m.named[h.Pointer] = true // the owner said it is the group's
				}
				if t == TakeLive {
					m.release(b, h)
				}
				m.counts["answers"]++
				answers[h.ID()] = t
			}
		}
	}
	b.policy.Take = nil
	if errors.Is(err, ErrDamaged) {
		if b.live != nil {
			m.fail(b, "a file that is there is damaged: %v", err)
		}
		m.counts["files gone"]++
		m.say("%s, ruki: %v", b.name, err)
		m.repair(b, false)
		return
	}
	if err != nil {
		m.fail(b, "look: %v", err)
	}
	if p.Lost() {
		m.lost(b, p)
		return
	}
	d, err := Combine(layers)
	if err != nil {
		m.fail(b, "combine: %v", err)
	}
	m.say("%s, ruki: wrote %v, captured %v, held %v", b.name, p.Wrote, captured(p), whys(p))
	parts := all
	if !m.resting && m.r.IntN(8) == 0 {
		parts = 1 + m.r.IntN(all-1)
		m.say("%s, ruki: stopped after %d parts", b.name, parts)
		m.counts["stops"]++
	}
	for ptr, t := range b.owed {
		if taken[ptr] == 0 {
			taken[ptr] = t
		}
	}
	m.whose(b, p, state, layers, taken)
	asked := b.last
	b.do(p, parts)
	for l := Shared; l <= Profile; l++ {
		for _, o := range m.boxes {
			if o != b && !bytes.Equal(o.layers[l].Data, b.layers[l].Data) {
				o.layers[l].Data, o.group = b.layers[l].Data, true
			}
		}
	}
	if parts > 3 && p.Live != nil {
		m.changed(b, -1)
		m.counts["writes"]++
	}
	m.counts["captures"] += len(p.Captures)
	for _, h := range p.Untaken {
		m.counts["not done: "+string(h.Why)]++
		if taken[h.Pointer] == 0 && h.Part == "" {
			m.fail(b, "%s was not answered, and is said not to be done: %s", h.Pointer, h.Why)
		}
	}
	for _, h := range p.Held {
		m.counts["held: "+string(h.Why)]++
	}
	m.agree(b, p, parts, state)
	if parts == all {
		m.check(b, p, before, layers, state, d, taken)
		m.undoes(b, p, layers)
		m.done(b, p, asked, answers)
		// Done, there is nothing more to do.
		again, err := Look(b.input())
		if err != nil || !quiet(again, p) {
			m.fail(b, "a second look is not still: %v; wrote %v, captured %v, now held or kept %v, and no more %v", err, again.Wrote, captured(again),
				missing(again, p), missing(p, again))
		}
	} else {
		m.secretsStay(b)
	}
	b.good, b.last = b.live, p
	switch {
	case parts == all:
		b.recorded = b.live
	case p.Begin != nil || p.Middle != nil && parts > 2:
		b.recorded = before
	}
	b.copies = append([][]byte{before}, b.copies[:min(len(b.copies), 4)]...)
	b.owed = taken
	if parts == all { // what Claude Code did not take waits for it, and no more for the owner
		maps.DeleteFunc(b.owed, func(ptr string, _ Take) bool {
			return !slices.ContainsFunc(p.Held, func(h Held) bool { return h.Pointer == ptr && (h.Why == NotHere || h.Why == Unchecked) })
		})
	}
	m.restores(b, p, parts)
	for _, file := range [][]byte{before, b.live} {
		if file == nil {
			continue
		}
		v := b.values(file)
		saw(b.seen, v)
		if parts == all {
			saw(b.known, v)
		}
	}
	b.reverted, b.edits, b.stale, b.group, b.stopped = map[string]bool{}, map[string]bool{}, false, false, parts < all
}

// recorded tells whether the model's record is kept of the setting at ptr: not
// of an event, which holds what is kept here, nor of a list itself.
func recorded(ptr string) bool { return !isHooks(ptr) && !emptyLists[ptr] }

// whose: what is written over was not changed here since both sides agreed,
// and what is captured over not by the group, whenever Ruki stopped before;
// but for what was answered, and what an old copy wrote of the group's.
func (m *model) whose(b *box, p Plan, state State, layers Sources, taken map[string]Take) {
	m.t.Helper()
	d, err := Combine(layers)
	if err != nil {
		m.fail(b, "combine: %v", err)
	}
	declared, _ := compared(d.values(), b.home)
	found := b.values(b.live)
	for _, ptr := range p.Wrote {
		_, own := state.Kept[nameOf(ptr)]
		if !recorded(ptr) || taken[ptr] == TakeDeclared || own || same(found[ptr], b.agreed[ptr]) ||
			b.meant.is(ptr, found[ptr]) {
			continue
		}
		if !b.gave[ptr] || found[ptr] != "" && !b.seen[ptr][digest(found[ptr])] {
			m.fail(b, "%s is %q here, was %q when both sides agreed, and is written over with %q", ptr, found[ptr], b.agreed[ptr], declared[ptr])
		}
	}
	for _, c := range p.Captures {
		ptr := c.Pointer
		_, own := state.Kept[nameOf(ptr)] // what was the file's own is new to both
		if !recorded(ptr) || machineKey(ptr) || own || taken[ptr] == TakeLive || same(declared[ptr], b.agreed[ptr]) {
			continue
		}
		if b.written[ptr] || b.unsure.is(ptr, declared[ptr]) {
			b.agreed[ptr] = declared[ptr] // taken for its own, whoever put it there
			continue
		}
		m.fail(b, "%s is %q in the layers, was %q when both sides agreed, and is captured over with %q", ptr, declared[ptr], b.agreed[ptr], c.New)
	}
}

// is tells whether v has ptr, and as value, none being one too.
func (v Values) is(ptr, value string) bool {
	had, ok := v[ptr]
	return ok && same(had, value)
}

// agree records what both sides have after the parts of a plan that were
// done.
func (m *model) agree(b *box, p Plan, parts int, state State) {
	m.t.Helper()
	d, err := Combine(b.layers)
	if err != nil {
		m.fail(b, "the layers do not read: %v", err)
	}
	declared, _ := compared(d.values(), b.home)
	for ptr := range declared {
		m.named[ptr] = true
	}
	if parts < all && p.Begin == nil && (p.Middle == nil || parts < 3) {
		return // nothing was done, nor remembered: as if there had been no look
	}
	now := b.values(b.live)
	for _, ptr := range keys(declared, now, b.agreed) {
		if same(declared[ptr], now[ptr]) && !d.Undecided[ptr] {
			b.agreed[ptr] = now[ptr]
			delete(b.unsure, ptr)
			delete(b.written, ptr)
			delete(b.meant, ptr)
			continue
		}
		_, was := state.Kept[nameOf(ptr)]
		if _, is := b.state.Kept[nameOf(ptr)]; was && !is {
			b.agreed[ptr] = "" // the file's own no more: both sides start again
		}
	}
	for _, ptr := range p.Wrote {
		if parts > 2 {
			b.gave[ptr] = true
		}
		if parts < all {
			b.meant[ptr] = p.Middle.Giving[ptr]
		}
	}
	for _, c := range p.Captures {
		if parts > 1 {
			delete(b.gave, c.Pointer)
		}
		if parts < 3 {
			b.unsure[c.Pointer], b.written[c.Pointer] = c.New, parts == 2
		}
	}
}

// done: an answer that is not said to have been impossible was done.
func (m *model) done(b *box, p Plan, asked Plan, answers map[string]Take) {
	m.t.Helper()
	d, err := Combine(b.layers)
	if err != nil {
		m.fail(b, "the layers do not read: %v", err)
	}
	declared, _ := compared(d.values(), b.home)
	now := b.values(b.live)
	for _, h := range slices.Concat(asked.Held, asked.Kept) {
		t, ok := answers[h.ID()]
		if !ok || slices.ContainsFunc(p.Untaken, func(u Held) bool { return u.Pointer == h.Pointer && u.Part == h.Part }) {
			continue
		}
		has := func(list []Held) bool {
			return slices.ContainsFunc(list, func(o Held) bool { return o.Pointer == h.Pointer && o.Part == h.Part })
		}
		switch {
		case has(p.Held):
			m.fail(b, "%s was answered %d, waits still, and it is not said why", h.Pointer, t)
		case t == TakeKeep && !has(p.Kept) && (!machineKey(h.Pointer) || len(h.Found) > 0):
			m.fail(b, "%s was to be kept, and is not", h.Pointer)
		case t == TakeKeep || h.Part != "" || has(p.Kept) || isHooks(h.Pointer):
		case !same(declared[h.Pointer], now[h.Pointer]) && !emptyLists[h.Pointer]:
			m.fail(b, "%s was answered %d, and is %q here and %q in the layers", h.Pointer, t, now[h.Pointer], declared[h.Pointer])
		}
	}
}

// missing are the things p holds or keeps that q does not.
func missing(p, q Plan) []string {
	var out []string
	for _, h := range slices.Concat(p.Held, p.Kept) {
		if !slices.ContainsFunc(slices.Concat(q.Held, q.Kept), func(o Held) bool { return o.ID() == h.ID() }) {
			out = append(out, h.Pointer+": "+string(h.Why))
		}
	}
	return out
}

// saw adds the values of v to those seen, none being one too.
func saw(seen map[string]map[string]bool, v Values) {
	for ptr := range v {
		if seen[ptr] == nil {
			seen[ptr] = map[string]bool{}
		}
	}
	for ptr := range seen {
		seen[ptr][digest(v[ptr])] = true
	}
}

// secretsStay: no credential leaves that the owner did not let go, and none
// of Ruki's own hook.
func (m *model) secretsStay(b *box) {
	m.t.Helper()
	for _, l := range b.layers {
		for _, s := range mark.FindAllString(string(l.Data), -1) {
			if !m.released[s] {
				m.fail(b, "the credential %s is in the layer %s", s, l.Path)
			}
		}
		if bytes.Contains(l.Data, []byte(rukis)) {
			m.fail(b, "Ruki's own hook is in the layer %s", l.Path)
		}
	}
}

func (m *model) check(b *box, p Plan, before []byte, layers Sources, state State, d Desired, taken map[string]Take) {
	m.t.Helper()
	m.secretsStay(b)
	declared, _ := compared(d.values(), b.home)
	for ptr := range declared {
		m.named[ptr] = true
	}
	was, is := b.raw(before), b.raw(b.live)
	for ptr, v := range was {
		if emptyLists[ptr] && slices.ContainsFunc(keys(is), func(p string) bool { return p != ptr && listKey(p) == ptr }) {
			continue // a list given a rule is no empty one
		}
		// What no layer names, and Ruki never applied, stays as it is: a
		// handler with a credential, and Ruki's own, among others of their
		// event, too.
		base, _, _ := strings.Cut(ptr, " {")
		own := strings.Contains(ptr, rukis)
		for _, s := range mark.FindAllString(ptr, -1) {
			own = own || !m.released[s]
		}
		if (!m.named[base] || isHooks(base) && own) && !same(v, is[ptr]) {
			m.fail(b, "%s was the file's own, and is %q", ptr, is[ptr])
		}
	}
	// What waits is said for what it looks like, whatever it waits for.
	live := b.values(b.live)
	for _, h := range slices.Concat(p.Held, p.Kept) {
		hidden := h.Part != ""
		for _, s := range mark.FindAllString(live[h.Pointer]+h.Pointer, -1) {
			hidden = hidden || !isHooks(h.Pointer) && !m.released[s]
		}
		if hidden && len(h.Found) == 0 {
			m.fail(b, "%s waits, %s, and nothing is said of the credential in it", h.Pointer, h.Why)
		}
		for _, s := range append(slices.Clone(h.Found), h.Name()) {
			if mark.MatchString(s) {
				m.fail(b, "%s is said: %s", h.Pointer, s)
			}
		}
	}
	if data, err := json.Marshal(b.state); err != nil || bytes.Contains(data, []byte("hunter")) && len(m.released) == 0 {
		m.fail(b, "a credential is remembered: %s, %v", data, err)
	}
	// What is the file's own is in it, or kept out of it.
	names := map[string]bool{}
	for _, ptr := range keys(live, declared) {
		names[nameOf(ptr)] = true
	}
	for ptr := range d.Undecided {
		names[nameOf(ptr)] = true
	}
	for name := range b.state.Kept {
		if !names[name] {
			m.fail(b, "%s is remembered as the file's own, and is nowhere", name)
		}
	}
	// The shared layer is never written, and a machine's own settings go to
	// its layer alone.
	if !bytes.Equal(layers[Shared].Data, b.layers[Shared].Data) {
		m.fail(b, "the shared layer was written")
	}
	removals, backs := 0, 0
	found := b.values(before)
	for ptr := range b.reverted {
		if _, own := state.Kept[nameOf(ptr)]; own {
			continue
		}
		if !machineKey(ptr) && listKey(ptr) == "" && b.known[ptr][digest(found[ptr])] &&
			state.Last[nameOf(ptr)] != digest(found[ptr]) && !same(found[ptr], declared[ptr]) && !isHooks(ptr) {
			backs++
		}
	}
	for _, c := range p.Captures {
		if (c.Level == Machine) != machineKey(c.Pointer) {
			m.fail(b, "%s went to the %s layer", c.Pointer, c.Level)
		}
		if taken[c.Pointer] == TakeLive {
			continue
		}
		if !b.policy.EmptyParts && holdsEmpty(c.New) && !machineKey(c.Pointer) {
			m.fail(b, "%s has an empty part an older release drops, and was captured", c.Pointer)
		}
		if machineKey(c.Pointer) || emptyLists[c.Pointer] {
			continue
		}
		if c.New == "" {
			if h, ok := state.Held[nameOf(c.Pointer)]; ok && h.since() != "" && h.Live == "" {
				m.fail(b, "%s waited, %s, and its removal was captured unasked", c.Pointer, h.since())
			}
			if state.Last[nameOf(c.Pointer)] != "" && !state.Doing.is(c.Pointer, "") { // one a stopped plan took was judged then
				removals++
			}
		}
		// Nothing of a stale save's pattern is captured.
		if backs >= 2 && b.reverted[c.Pointer] && b.known[c.Pointer][digest(c.New)] {
			m.fail(b, "%s was captured from an old copy with %d more", c.Pointer, backs-1)
		}
		if b.policy.HoldWidening && Widens(c.Pointer, c.Old, c.New) {
			m.fail(b, "%s widens, and was captured unasked", c.Pointer)
		}
	}
	if removals > 1 {
		m.fail(b, "%d removals captured at once", removals)
	}
	for _, ptr := range p.Wrote {
		if d.Undecided[ptr] {
			m.fail(b, "%s is in conflict, and was written", ptr)
		}
		last := emptyLists[ptr] && slices.ContainsFunc(p.Wrote, func(r string) bool { return r != ptr && listKey(r) == ptr }) // it goes with its rule
		if !last && taken[ptr] == 0 && b.policy.HoldReceived && !p.Met && !same(state.Base[ptr], declared[ptr]) && Widens(ptr, found[ptr], declared[ptr]) {
			m.fail(b, "%s widens, and was written unasked", ptr)
		}
	}
	m.alone(b, p, state, declared, d, found)
	after, err := Combine(b.layers)
	if err != nil {
		m.fail(b, "the layers do not read: %v", err)
	}
	for list := range emptyLists {
		elements, is := after.layers[Profile].Sets[list]
		before, was := d.layers[Profile].Sets[list]
		if !b.policy.EmptyParts && is && len(elements) == 0 && (!was || len(before) > 0) {
			m.fail(b, "%s is left empty in the profile's layer, where an older release drops it", list)
		}
	}
	values, _ := compared(after.values(), b.home)
	for ptr := range values {
		m.named[ptr] = true // a capture names it
	}
	for ptr := range d.Undecided {
		if !after.Undecided[ptr] && taken[ptr] != TakeLive {
			m.fail(b, "%s was settled with nobody asked", ptr)
		}
	}
}

// alone checks a look with one change in it, made by a session that had read
// the file, and none of the group's: it is captured, and waits or is written
// over for few reasons, each of which is there. Holding too much is a defect
// too: what waits is what the owner has to see to.
func (m *model) alone(b *box, p Plan, state State, declared Values, d Desired, found Values) {
	m.t.Helper()
	if len(b.edits) != 1 || b.stale || b.group || b.stopped || p.Met {
		return
	}
	ptr := slices.Collect(maps.Keys(b.edits))[0]
	name, l := nameOf(ptr), found[ptr]
	_, held := state.Held[name]
	_, kept := state.Kept[name]
	if held || kept || d.Undecided[ptr] || isHooks(ptr) || listKey(ptr) != "" || same(l, declared[ptr]) {
		return
	}
	m.counts["changes alone"]++
	if slices.Contains(p.Wrote, ptr) {
		if a, ok := state.Came[name]; !ok || m.now.Unix()-a.At > backWithin || a.Again || !slices.Contains(a.Before, digest(l)) {
			m.fail(b, "%s was changed alone, and is written over", ptr)
		}
		return
	}
	why, waits := whys(p)[ptr]
	switch {
	case !waits:
		if !slices.ContainsFunc(p.Captures, func(c Capture) bool { return c.Pointer == ptr }) && !slices.Contains(p.Apart, ptr) {
			m.fail(b, "%s was changed alone, and neither captured nor held", ptr)
		}
	case why == LooksSecret && mark.MatchString(ptr+l),
		why == Unchecked, why == NotHere && b.policy.Unfit[ptr] != "",
		why == Widening && b.policy.HoldWidening,
		why == NotYet && !b.policy.EmptyParts && holdsEmpty(l),
		why == Flips && b.seen[ptr][digest(l)]:
	default:
		m.fail(b, "%s was changed alone, and waits: %s", ptr, why)
	}
}

func TestTheModel(t *testing.T) {
	t.Parallel()
	trials := 60 // and thousands by hand, RUKI_MODEL_TRIALS set
	if n, err := strconv.Atoi(os.Getenv("RUKI_MODEL_TRIALS")); err == nil {
		trials = n
	}
	counts := map[string]int{}
	var mu sync.Mutex
	worlds := 0
	// Each world is a test of its own: -run TestTheModel/worlds/^437$ plays
	// one again.
	t.Run("worlds", func(t *testing.T) {
		for trial := range trials {
			t.Run(strconv.Itoa(trial), func(t *testing.T) {
				t.Parallel()
				saw := map[string]int{}
				modelRun(t, uint64(trial), saw)
				mu.Lock()
				defer mu.Unlock()
				worlds++
				for what, n := range saw {
					counts[what] += n
				}
			})
		}
	})
	if t.Failed() || worlds < trials {
		return
	}
	often := []string{"saves of an old copy", "writes", "captures", "stops", "answers", "answers come late", "credentials released", "changes alone", "adopted",
		"held: " + string(LooksSecret), "held: " + string(WentBack), "held: " + string(Beside), "held: " + string(ManyGone),
		"lost", "lost, and repaired", "lost, and meant", "made again", "held: " + string(Unchecked), "undone",
		"held: " + string(BothChanged), "held: " + string(InConflict), "held: " + string(WasHere), "held: " + string(Widening), "held: " + string(Arrived),
		"held: " + string(NotYet), "held: " + string(NotHere), "not done: " + string(NotYet), "not done: " + string(ItsEvent), "not done: " + string(InConflict)}
	if trials >= 1000 {
		often = append(often, "files gone", "held: "+string(Flips), "held: "+string(WasOut), "held: "+string(NoWay), "not done: "+string(WentToo),
			"not done: "+string(NotHere), "not done: "+string(NoWay))
	}
	for _, what := range often {
		if counts[what] == 0 {
			t.Errorf("the model never saw: %s", what)
		}
	}
	t.Logf("%v", counts)
}

func modelRun(t *testing.T, seed uint64, counts map[string]int) {
	t.Helper()
	r := rand.New(rand.NewPCG(35, seed))
	m := &model{t: t, r: r, named: map[string]bool{}, released: map[string]bool{}, counts: counts, restless: r.IntN(5) == 0}
	const profile = `{"language":"es","a":1,"b":2,"c":3,"d":4,"permissions":{"allow":["Bash(a)"],"deny":["Bash(g)"]}}`
	for i := range m.boxes {
		w := newWorld(t, "", profile, "")
		w.policy = Policy{EmptyParts: r.IntN(4) > 0, HoldWidening: r.IntN(4) == 0, HoldReceived: r.IntN(4) == 0,
			Ours: func(h string) bool { return strings.Contains(h, rukis) }}
		m.boxes[i] = &box{world: w, name: []string{"a", "b"}[i], seen: map[string]map[string]bool{}, known: map[string]map[string]bool{}, reverted: map[string]bool{}, edits: map[string]bool{},
			agreed: Values{}, gave: map[string]bool{}, unsure: Values{}, meant: Values{}, written: map[string]bool{}}
		m.now = w.now
	}
	m.boxes[1].home, m.boxes[1].layers[Machine].Path = aiconfig.HomeOf(`D:\Homes\Other`), "machines/2c3d/test/settings.json"
	for i, b := range m.boxes {
		switch r.IntN(3) {
		case 0:
			// The profile was here first, with a life of its own.
			b.live = []byte(`{"language":"pt","permissions":{"allow":["Bash(mine)"]},"env":{"MY_TOKEN":"` + m.secret("Zx9Kq2Lm7Pw") + `"},
				"hooks":{"Stop":[{"hooks":[{"type":"command","command":"x --password ` + m.secret("hunter") + `"}]}]}}`)
		case 1:
			if i == 0 {
				// It was adopted here, and went on since.
				first := b.layers
				b.adopted = &first
				b.live = []byte(strings.Replace(profile, `"es"`, `"en"`, 1))
				counts["adopted"]++
				switch r.IntN(6) {
				case 0:
					b.live = nil // and it is gone
				case 1:
					b.live = []byte(`{"env":{}}`)
				case 2:
					b.live = []byte(strings.Replace(profile, `"a":1,"b":2,`, "", 1))
				}
				b.good, b.recorded = []byte(profile), []byte(profile)
				d, err := Combine(first)
				if err != nil {
					t.Fatal(err)
				}
				b.agreed, _ = compared(d.values(), b.home)
				for ptr, v := range b.agreed {
					b.seen[ptr], b.known[ptr] = map[string]bool{digest(v): true}, map[string]bool{digest(v): true}
				}
			}
		}
		if i == 0 && b.live == nil && b.adopted != nil {
			m.look(b) // it is put back
		}
		m.look(b)
	}
	for range 110 {
		m.now = m.now.Add(time.Duration(r.IntN(400)) * time.Second / 10)
		if r.IntN(6) == 0 {
			m.now = m.now.Add(time.Duration(r.IntN(120)) * time.Minute)
		}
		b := m.boxes[r.IntN(2)]
		switch n := r.IntN(100); {
		case b.live == nil:
			m.look(b)
		case n < 45:
			m.owner(b)
		case n < 57:
			m.groups()
		case n < 60:
			m.notices(b)
		case n < 61:
			// A start that wrote before it read.
			i := r.IntN(3)
			b.sessions[i].copy = []map[string]any{{}, {"env": map[string]any{}}}[r.IntN(2)]
			m.save(b, i, "a start's empty copy", func(map[string]any) {})
		case n < 62:
			// Every machine runs the new release now, or one went back.
			b.policy.EmptyParts = !b.policy.EmptyParts
			b.group = true // what waits for it may wait no more, or now
		default:
			m.look(b)
		}
	}
	// Every session ends, and the owner rests: what each file holds is what
	// the layers say, but what waits and what is the file's own, and neither
	// machine has anything more to do.
	for _, b := range m.boxes {
		for i := range b.sessions {
			b.sessions[i].copy = nil
		}
	}
	m.resting = true
	still := 0
	for round := 0; still < 4; round++ {
		if round > 12 {
			m.fail(m.boxes[0], "the machines do not come to rest")
		}
		b := m.boxes[round%2]
		m.now = m.now.Add(time.Hour)
		m.look(b)
		if still++; len(b.last.Wrote)+len(b.last.Captures) > 0 || b.stopped || m.boxes[(round+1)%2].group {
			still = 0
		}
	}
	for _, b := range m.boxes {
		d, err := Combine(b.layers)
		if err != nil {
			t.Fatal(err)
		}
		declared, _ := compared(d.values(), b.home)
		l, err := readFile(b.live, b.home, b.policy.Ours, false, b.state.Base, declared)
		if err != nil {
			t.Fatal(err)
		}
		// A list with a rule in it, or one that waits or is kept out, says
		// nothing itself.
		rule := map[string]bool{}
		for _, ptr := range keys(declared, l.values) {
			_, held := b.state.Held[nameOf(ptr)]
			if _, kept := b.state.Kept[nameOf(ptr)]; ptr != listKey(ptr) && (held || kept || l.values[ptr] != "") {
				rule[listKey(ptr)] = true
			}
		}
		for _, ptr := range keys(declared, l.values) {
			_, held := b.state.Held[nameOf(ptr)]
			_, kept := b.state.Kept[nameOf(ptr)]
			if held || kept || d.Undecided[ptr] || l.apart[ptr] != "" || emptyLists[ptr] && rule[ptr] {
				continue
			}
			if !same(declared[ptr], l.values[ptr]) {
				m.fail(b, "at rest, %s is %q in the file and %q in the layers", ptr, l.values[ptr], declared[ptr])
			}
		}
	}
}

// refused makes a look one at which Claude Code cannot be asked, or refuses
// some of what is to be written, as who carries a plan out then asks of Look;
// what waits for either is left to be answered.
func (m *model) refused(b *box) func() {
	m.t.Helper()
	none := func() {}
	if m.resting || b.state.Base == nil || b.state.Meeting {
		return none
	}
	in := b.input()
	in.Policy.Take, in.Policy.Unfit = nil, map[string]Why{}
	p, err := Look(in)
	if err != nil {
		return none
	}
	for _, ptr := range p.Wrote {
		if why := b.state.Waits(ptr, p); why != "" {
			in.Policy.Unfit[ptr] = why
		}
	}
	if m.r.IntN(6) == 0 {
		why, some := []Why{Unchecked, NotHere}[m.r.IntN(2)], m.r.IntN(2) == 0
		for _, ptr := range p.Wrote {
			if _, was := in.Policy.Unfit[ptr]; !was && (!some || m.r.IntN(2) == 0) {
				in.Policy.Unfit[ptr] = why
			}
		}
	} else if len(b.policy.Take) == 0 && m.r.IntN(2) == 0 {
		in.Policy.Unfit = nil // it takes it all now
	}
	b.policy.Unfit = in.Policy.Unfit
	return func() { b.policy.Unfit = nil }
}

// lost is a look at a file that lost most of what it held: nothing is done.
// The owner repairs it, says that it is as they meant it, or comes later.
func (m *model) lost(b *box, p Plan) {
	m.t.Helper()
	m.counts["lost"]++
	m.say("%s, ruki: the file lost %v", b.name, p.Gone)
	if p.Begin != nil || p.Middle != nil || p.Live != nil || len(p.Captures)+len(p.Wrote) > 0 || !same(digest(string(mustJSON(m.t, p.State))), digest(string(mustJSON(m.t, b.state)))) {
		m.fail(b, "a file that lost most of it, and something is to be done: %+v", p)
	}
	b.last = p
	switch n := m.r.IntN(4); {
	case n == 0 || m.resting:
		m.repair(b, true)
		m.counts["lost, and repaired"]++
	case n == 1:
		// The rest of the look is as any other, and so is what is gone: every
		// change of it is the owner's.
		m.counts["lost, and meant"]++
		m.say("%s, the owner: it is as they meant it", b.name)
		b.policy.Take = map[string]Take{p.Held[0].ID(): TakeLive}
		in := b.input()
		b.policy.Take = nil
		q, err := Look(in)
		if err != nil || q.Lost() {
			m.fail(b, "meant, and still lost: %v", err)
		}
		for _, h := range q.Held {
			if h.Live == "" && h.Part == "" && (h.Why == ManyGone || h.Why == WentBack) && b.state.Held[nameOf(h.Pointer)].since() != h.Why {
				m.fail(b, "%s is gone, which was meant, and waits: %s", h.Pointer, h.Why)
			}
		}
		b.do(q, all)
		for l := Shared; l <= Profile; l++ {
			for _, o := range m.boxes {
				if o != b && !bytes.Equal(o.layers[l].Data, b.layers[l].Data) {
					o.layers[l].Data, o.group = b.layers[l].Data, true
				}
			}
		}
		m.agree(b, q, all, b.state)
		m.secretsStay(b)
		b.good, b.recorded, b.last, b.owed = b.live, b.live, q, nil
		v := b.values(b.live)
		saw(b.seen, v)
		saw(b.known, v)
		b.reverted, b.edits, b.stale, b.group, b.stopped = map[string]bool{}, map[string]bool{}, false, false, true
	}
}

// repair makes a machine's file again, from the copies of it: what the last
// look left in it is there, and what it got since it lost the rest.
func (m *model) repair(b *box, since bool) {
	m.t.Helper()
	m.say("%s, ruki: the file is made again", b.name)
	r, err := Restore(b.input(), slices.Concat([][]byte{b.recorded}, b.copies), false, since)
	if err != nil {
		m.fail(b, "a repair: %v", err)
	}
	was, now, is := b.raw(b.recorded), b.raw(b.live), b.raw(r.Live)
	for _, ptr := range keys(was, now, is) {
		switch {
		case same(is[ptr], was[ptr]) && (!since || now[ptr] == ""), since && now[ptr] != "" && same(is[ptr], now[ptr]):
		case emptyLists[ptr]: // a list given a rule is no empty one
		default:
			m.fail(b, "made again, %s is %q, was %q, and %q since: missing %v", ptr, is[ptr], was[ptr], now[ptr], r.Missing)
		}
	}
	if len(r.Missing)+len(r.Dropped) > 0 {
		m.fail(b, "made again from itself: missing %v, dropped %v, from %s, as %s", r.Missing, r.Dropped, b.recorded, mustJSON(m.t, b.state))
	}
	b.live = r.Live
	b.keep(r.State)
	m.changed(b, -1)
	if b.stopped = true; since {
		b.stale = true
	}
}

// restores: the file can be made again, as it is, from older copies and what
// is remembered of it after any part of a plan; what is in none of them is
// said, and only that.
func (m *model) restores(b *box, p Plan, parts int) {
	m.t.Helper()
	if m.r.IntN(4) > 0 || parts < 3 && p.Begin == nil || parts < all && p.Middle == nil || parts == 4 && p.Live != nil {
		return // not remembered, or not yet
	}
	m.counts["made again"]++
	in := b.input()
	in.Live = nil
	r, err := Restore(in, b.copies, true, false)
	if err != nil {
		m.fail(b, "after %d parts, it cannot be made again: %v", parts, err)
	}
	was, is := b.raw(b.live), b.raw(r.Live)
	said := len(r.Missing) > 0
	for _, ptr := range keys(was, is) {
		if !same(was[ptr], is[ptr]) && !said {
			m.fail(b, "after %d parts, made again from older copies, %s is %q and was %q, and nothing is said of it", parts, ptr, is[ptr], was[ptr])
		}
	}
	if said {
		return
	}
	// The next look is the same over it.
	a, errA := Look(b.input())
	in.Live, in.State = r.Live, r.State
	c, errC := Look(in)
	if errA != nil || errC != nil || !slices.Equal(a.Wrote, c.Wrote) || !slices.Equal(captured(a), captured(c)) || len(missing(a, c))+len(missing(c, a)) > 0 {
		m.fail(b, "after %d parts, a look over the file made again: %v, %v; wrote %v and %v, captured %v and %v, waits %v and %v", parts, errA, errC,
			a.Wrote, c.Wrote, captured(a), captured(c), missing(a, c), missing(c, a))
	}
}

// undoes: the captures of a look, taken back one by one from the last, leave
// the layers saying what they did.
func (m *model) undoes(b *box, p Plan, before Sources) {
	m.t.Helper()
	if len(p.Captures) == 0 || m.r.IntN(4) > 0 {
		return
	}
	was, undecided, err := Says(before, b.home)
	if err != nil {
		m.fail(b, "the layers do not read: %v", err)
	}
	now := b.layers
	for _, c := range slices.Backward(p.Captures) {
		if undecided[c.Pointer] {
			return // it was settled, and that is not taken back
		}
		for _, l := range c.levels() {
			out, err := PutBack(now, Back{Pointer: c.Pointer, Value: c.Old, Level: l, List: Empty(was, c.Pointer)}, b.home, b.policy)
			if err != nil {
				if b.policy.EmptyParts {
					m.fail(b, "%s cannot be taken back: %v", c.Pointer, err)
				}
				return
			}
			now = out
		}
	}
	m.counts["undone"]++
	for _, all := range []bool{true, false} {
		if !all { // and for the other machines
			before[Machine].Data, now[Machine].Data = nil, nil
		}
		a, _, errA := Says(before, b.home)
		c, _, errC := Says(now, b.home)
		if errA != nil || errC != nil {
			m.fail(b, "undone, the layers do not read: %v, %v", errA, errC)
		}
		for _, ptr := range keys(a, c) {
			if !same(a[ptr], c[ptr]) {
				m.fail(b, "undone, %s is %q in the layers, and was %q (with this machine's: %v)", ptr, c[ptr], a[ptr], all)
			}
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
