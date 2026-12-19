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
// server"). Each field with a key holds noKey, and ruki-mcp is named with the
// ids of the keys in the order of the fields' names: an entry says by itself
// which fields have one, on a machine too where the key is not.

// noKey stands in a field whose key ruki-mcp gives. When it gives none, the
// server is given this, and refuses it: a failure that is seen.
const noKey = "ruki-gave-no-key"

// bearer is put before it where a server may look at the form alone.
const bearer = "Bearer "

func standsForAKey(v any) bool {
	text, _ := v.(string)
	return strings.TrimPrefix(text, bearer) == noKey
}

// program is ruki-mcp by its file's name, wherever it is: an entry may come
// from another folder, or from a copy of another machine's file.
var program = regexp.MustCompile(`(?i)(?:^|[\\/])ruki-mcp(?:\.exe)?$`)

// helper is the command of a remote server's headers, its program and folder
// within either kind of quotes.
var helper = regexp.MustCompile(`^(?:"([^"]+)"|'([^']+)') headers --home (?:"[^"]+"|'[^']+')((?: [0-9a-f]{16})+)$`)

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
		stand := noKey
		if kind, name := split(field); kind == "headers" && strings.EqualFold(name, "Authorization") {
			stand = bearer + noKey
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

// unwrap takes this program's own form off s, and gives the ids of its keys by
// field, whatever release and machine wrote it. An entry that was changed so
// that they are no more one for each is left.
func unwrap(s map[string]any) (ids map[string]string, wrapped bool, err error) {
	var named []string
	if command, _ := s["headersHelper"].(string); command != "" {
		if m := helper.FindStringSubmatch(command); len(m) == 4 && program.MatchString(m[1]+m[2]) {
			named, wrapped = strings.Fields(m[3]), true
			delete(s, "headersHelper")
		} else if strings.Contains(command, "ruki-mcp") {
			return nil, false, left("its entry was changed by hand where this program gives its key")
		}
	}
	if command, _ := s["command"].(string); program.MatchString(command) {
		_, args, err := commandOf(s)
		end := slices.Index(args, "--")
		if err != nil || len(args) < 5 || args[0] != "run" || args[1] != "--home" || end < 4 || end == len(args)-1 {
			return nil, false, left("its entry was changed by hand where this program gives its key")
		}
		named, wrapped = args[3:end], true
		s["command"], s["args"] = args[end+1], listOf(args[end+2:])
	}
	var held []string
	for kind, field := range fields {
		in, _ := s[kind].(map[string]any)
		for k, v := range in {
			if standsForAKey(v) {
				held = append(held, field(k))
			}
		}
	}
	slices.Sort(held)
	if len(held) != len(named) || slices.ContainsFunc(named, func(id string) bool { return !mcpkey.ValidID(id) }) {
		return nil, false, left("its entry was changed by hand where this program gives its key")
	}
	for i, field := range held {
		if ids == nil {
			ids = map[string]string{}
		}
		ids[field] = named[i]
	}
	return ids, wrapped, nil
}

func listOf(args []string) []any {
	out := make([]any, 0, len(args))
	for _, a := range args {
		out = append(out, a)
	}
	return out
}
