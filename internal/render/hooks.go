package render

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/decl"
)

// An event's hooks are one setting to a declaration, a list of matcher
// groups, but parts of it may have to stay on this machine: a handler that
// looks like it holds a credential, and Ruki's own. They are taken out before
// the list is compared, and put back when it is written. Where they go does
// not matter: "its matching hooks run in parallel" (Claude Code's
// documentation, "Hooks").

// group is one matcher group taken apart.
type group struct {
	rest     string // its canonical JSON without the handlers
	handlers []string
	bare     bool   // it has no handler of its own
	whole    string // the group itself, when it is not of that shape
}

// leftOut is a part of an event's hooks kept out of what is compared: a
// handler, with the rest of its matcher group, or a whole group that is not
// of that shape.
type leftOut struct {
	rest    string
	handler string
	whole   string
	found   []string
	ours    bool
}

// id names the part wherever it is put back.
func (l leftOut) id() string { return digest(l.rest + l.handler + l.whole) }

// groupsOf takes a canonical list of matcher groups apart; ok is false when
// the value is no list.
func groupsOf(value string) (out []group, ok bool) {
	var raw []json.RawMessage
	if json.Unmarshal([]byte(value), &raw) != nil {
		return nil, false
	}
	for _, r := range raw {
		var members map[string]json.RawMessage
		var handlers []json.RawMessage
		if json.Unmarshal(r, &members) != nil || members["hooks"] == nil || json.Unmarshal(members["hooks"], &handlers) != nil {
			out = append(out, group{whole: string(r)})
			continue
		}
		g := group{bare: len(handlers) == 0}
		for _, h := range handlers {
			g.handlers = append(g.handlers, string(h))
		}
		delete(members, "hooks")
		rest, _ := json.Marshal(members) // members of a value that read
		g.rest, _ = decl.Canonical("/hooks/x", rest)
		out = append(out, g)
	}
	return out, true
}

// joined writes groups back as a canonical list, without those left with no
// handler; "" for none.
func joined(groups []group) string {
	var parts []string
	for _, g := range groups {
		if g.whole != "" {
			parts = append(parts, g.whole)
			continue
		}
		if len(g.handlers) == 0 && !g.bare {
			continue
		}
		hooks := `"hooks":[` + strings.Join(g.handlers, ",") + `]`
		if rest := strings.TrimSuffix(strings.TrimPrefix(g.rest, "{"), "}"); rest != "" {
			hooks += "," + rest
		}
		parts = append(parts, "{"+hooks+"}")
	}
	out, err := decl.Canonical("/hooks/x", []byte("["+strings.Join(parts, ",")+"]"))
	if err != nil {
		return ""
	}
	return out
}

// split takes out of value, an event's hooks, what is not compared. A part
// that known names, or is in one of its values, is compared whatever it
// looks like: it is declared, or was applied, already. odd is set for a value
// that is no list of groups and looks like it holds a credential: there is
// nothing to take it apart into.
func split(value string, ours func(string) bool, known ...string) (kept string, left []leftOut, odd bool, err error) {
	groups, ok := groupsOf(value)
	if ok && ours != nil {
		for i, g := range groups {
			groups[i].handlers = slices.DeleteFunc(slices.Clone(g.handlers), func(h string) bool {
				if !ours(h) {
					return false
				}
				left = append(left, leftOut{rest: g.rest, handler: h, ours: true})
				return true
			})
		}
		if len(left) > 0 {
			value = joined(groups)
		}
	}
	if value == "" {
		return "", left, false, nil
	}
	parts := map[string]bool{}
	for _, v := range known {
		parts[v] = true
		groups, _ := groupsOf(v)
		for _, g := range groups {
			parts[g.rest], parts[g.whole] = true, true
			for _, h := range g.handlers {
				parts[h] = true
			}
		}
	}
	kept, out, err := aiconfig.SplitHooks(value, func(part string) bool { return parts[part] })
	if err != nil {
		return "", nil, false, err
	}
	groups, _ = groupsOf(value)
	for _, o := range out {
		if o.Group < 0 {
			return "", nil, true, nil
		}
		g := groups[o.Group]
		switch {
		case g.whole != "":
			left = append(left, leftOut{whole: g.whole, found: o.Found})
		case o.Handler >= 0:
			left = append(left, leftOut{rest: g.rest, handler: g.handlers[o.Handler], found: o.Found})
		default:
			// Every handler of it: each is what it is beside others too, so
			// what is kept has one name wherever it is put back.
			for _, h := range g.handlers {
				left = append(left, leftOut{rest: g.rest, handler: h, found: o.Found})
			}
		}
	}
	if kept != "" {
		if kept, err = decl.Canonical("/hooks/x", []byte(kept)); err != nil {
			return "", nil, false, err
		}
	}
	return kept, left, false, nil
}

// putBack returns value, an event's hooks, with parts left out of it: a
// handler in the group that matches what its own did, or in one of its own.
// A group with no handlers is one of the event's as it is, and gets none.
func putBack(value string, left []leftOut) string {
	if len(left) == 0 {
		return value
	}
	groups, _ := groupsOf(value)
	for _, l := range left {
		if l.whole != "" {
			groups = append(groups, group{whole: l.whole})
			continue
		}
		if i := slices.IndexFunc(groups, func(g group) bool { return g.whole == "" && !g.bare && g.rest == l.rest }); i >= 0 {
			groups[i].handlers = append(slices.Clone(groups[i].handlers), l.handler)
		} else {
			groups = append(groups, group{rest: l.rest, handlers: []string{l.handler}})
		}
	}
	return joined(groups)
}
