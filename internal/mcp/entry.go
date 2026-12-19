package mcp

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/mcpkey"
)

// This program's own form of an entry (design 54, "How a key gets to its
// server"). Each field with a key holds mcpkey.NoKey, and ruki-mcp is named with the
// ids of the keys in the order of the fields' names: an entry says by itself
// which fields have one, on a machine too where the key is not.

// program is ruki-mcp by its file's name, wherever it is: an entry may come
// from another folder, or from a copy of another machine's file.
var program = regexp.MustCompile(`(?i)(?:^|[\\/])ruki-mcp(?:\.exe)?$`)

// helper is the command of a remote server's headers, its program and folder
// within either kind of quotes.
var helper = regexp.MustCompile(`^(?:"([^"]+)"|'([^']+)') headers --home (?:"([^"]+)"|'([^']+)')((?: [0-9a-f]{16})+)$`)

// Entry is the server f as it is written in the file of a profile on m.
func Entry(f Form, m Machine) (json.RawMessage, error) {
	s, err := rendered(f.Shape, m)
	if err != nil {
		return nil, err
	}
	if len(f.Keys) == 0 {
		return encode(s)
	}
	if f.Has(Unkept) || f.Has(Old) {
		return nil, left("a key of it is kept under no id here")
	}
	order := slices.Sorted(maps.Keys(f.Keys))
	ids := make([]string, 0, len(order))
	for _, field := range order {
		ids = append(ids, f.Keys[field])
		stand := mcpkey.NoKey
		if kind, name := split(field); kind == "headers" && strings.EqualFold(name, "Authorization") {
			stand = mcpkey.Bearer + mcpkey.NoKey
		}
		put(s, field, stand)
	}
	if _, remote := s["url"]; remote {
		exe, err := quoted(m.Exe, m.Windows)
		if err != nil {
			return nil, err
		}
		folder, err := quoted(m.Ruki, m.Windows)
		if err != nil {
			return nil, err
		}
		s["headersHelper"] = exe + " headers --home " + folder + " " + strings.Join(ids, " ")
		return encode(s)
	}
	started, args, err := commandOf(s)
	if err != nil {
		return nil, err
	}
	s["command"] = m.Exe
	s["args"] = slices.Concat([]string{"run", "--home", m.Ruki}, ids, []string{"--", started}, args)
	return encode(s)
}

// quoted is a path as Claude Code's shell reads it as one word.
func quoted(p string, windows bool) (string, error) {
	q := `'`
	if windows {
		q = `"`
	}
	// Within quotes cmd.exe still reads %, and nothing can be put before it.
	if strings.Contains(p, q) || windows && strings.Contains(p, "%") || strings.ContainsAny(p, "\r\n") || p == "" {
		return "", left("the folder of this program has a name that a command cannot hold")
	}
	return q + p + q, nil
}

// wrap is this program's own form, as it was found in an entry.
type wrap struct {
	// is tells that there is one, and ids are those of its keys by field.
	is  bool
	ids map[string]string
	// exe is the ruki-mcp that it names, and folder this program's there.
	exe, folder string
}

// same tells whether two paths of m are one.
func (m Machine) same(a, b string) bool {
	if !m.Windows {
		return a == b
	}
	return strings.EqualFold(strings.ReplaceAll(a, "/", `\`), strings.ReplaceAll(b, "/", `\`))
}

// unwrap takes this program's own form off s, and gives the ids of its keys by
// field, whatever release and machine wrote it. fieldOf tells the field of a key
// that is kept here: one that a person wrote a new key over is told by it, and
// nil knows none. An entry that was changed so that its ids are no more one for
// each field is left.
func unwrap(s map[string]any, fieldOf func(string) (string, bool)) (w wrap, err error) {
	var named []string
	if command, _ := s["headersHelper"].(string); command != "" {
		if m := helper.FindStringSubmatch(command); len(m) == 6 && program.MatchString(m[1]+m[2]) {
			w.is, w.exe, w.folder, named = true, m[1]+m[2], m[3]+m[4], strings.Fields(m[5])
			delete(s, "headersHelper")
		} else if strings.Contains(command, "ruki-mcp") {
			return wrap{}, errByHand
		}
	}
	if command, _ := s["command"].(string); program.MatchString(command) {
		_, args, err := commandOf(s)
		end := slices.Index(args, "--")
		if err != nil || len(args) < 5 || args[0] != "run" || args[1] != "--home" || end < 4 || end == len(args)-1 {
			return wrap{}, errByHand
		}
		w.is, w.exe, w.folder, named = true, command, args[2], args[3:end]
		s["command"], s["args"] = args[end+1], listOf(args[end+2:])
	}
	var held []string
	for kind, field := range fields {
		in, _ := s[kind].(map[string]any)
		for k, v := range in {
			if text, _ := v.(string); mcpkey.StandsForAKey(text) {
				held = append(held, field(k))
			}
		}
	}
	slices.Sort(held)
	if slices.ContainsFunc(named, func(id string) bool { return !mcpkey.ValidID(id) }) {
		return wrap{}, errByHand
	}
	if len(named) > 0 {
		w.ids = map[string]string{}
	}
	if len(held) == len(named) {
		for i, field := range held {
			w.ids[field] = named[i]
		}
		return w, nil
	}
	// Fewer are held than named where a person wrote a new key in the place of
	// one, which is what is done first by whoever changes it. Each that is held
	// has its own still, and the new one is in the open.
	if len(held) > len(named) || fieldOf == nil {
		return wrap{}, errByHand
	}
	for _, id := range named {
		field, ok := fieldOf(id)
		if !ok {
			return wrap{}, errByHand
		}
		kind, name := split(field)
		in, _ := s[kind].(map[string]any)
		text, there := in[name].(string)
		switch {
		case slices.Contains(held, field):
			w.ids[field] = id
		case !there || text == "":
			return wrap{}, errByHand
		}
	}
	if len(w.ids) != len(held) {
		return wrap{}, errByHand
	}
	return w, nil
}

// Ours tells whether an entry names this program's ruki-mcp, in its form or in
// one that was changed by hand.
func Ours(entry json.RawMessage) bool {
	s, err := object(entry)
	if err != nil {
		return false
	}
	command, _ := s["command"].(string)
	h, _ := s["headersHelper"].(string)
	return program.MatchString(command) || strings.Contains(strings.ToLower(h), "ruki-mcp")
}

// errByHand leaves an entry of this program's own form that it does not
// understand any more.
var errByHand = left("its entry was changed by hand where this program gives its key")

func listOf(args []string) []any {
	out := make([]any, 0, len(args))
	for _, a := range args {
		out = append(out, a)
	}
	return out
}
