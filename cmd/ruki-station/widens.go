package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/decl"
	core "github.com/Danielrp551/ruki-station/internal/render"
)

// What the group gives a profile that widens what it may do, with its text: what
// a yes to it on a machine that joins is a yes to. The preview says how many.

// widenSaid is one of them. Text is empty for one that looks like a credential.
type widenSaid struct {
	Of   string `json:"of"`
	Text string `json:"text,omitempty"`
	// Program is what a rule lets run, and Open whether it goes on to anything
	// after what it names.
	Program string `json:"program,omitempty"`
	Open    bool   `json:"open,omitempty"`
	// Missing is a folder that is not on this machine.
	Missing bool `json:"notHere,omitempty"`
}

var ruleShape = regexp.MustCompile(`(?s)^([A-Za-z_][\w-]*)(?:\((.*)\))?$`)

// ruleSaid reads an allow rule: the program that it lets run, or its tool, and
// whether it is open at its end.
func ruleSaid(rule string) (program string, open bool) {
	m := ruleShape.FindStringSubmatch(rule)
	if m == nil {
		return rule, true
	}
	tool, inside := m[1], strings.TrimSpace(m[2])
	if inside == "" || inside == "*" {
		return tool, true
	}
	open = strings.HasSuffix(inside, "*")
	if tool != "Bash" && tool != "PowerShell" {
		return tool, open
	}
	rest := strings.TrimLeft(strings.TrimSuffix(inside, ":*"), " \t\r\n&(")
	for rest != "" {
		var word string
		if q := rest[0]; (q == '"' || q == '\'') && strings.IndexByte(rest[1:], q) > 0 {
			end := 1 + strings.IndexByte(rest[1:], q)
			word, rest = rest[1:end], rest[end+1:]
		} else if end := strings.IndexAny(rest, " \t\r\n;|&()"); end >= 0 {
			word, rest = rest[:end], rest[end+1:]
		} else {
			word, rest = rest, ""
		}
		rest = strings.TrimLeft(rest, " \t\r\n;|&()")
		if name, _, set := strings.Cut(word, "="); word == "" || set && !strings.ContainsAny(name, `/\`) {
			continue // a variable set before the program
		}
		word = strings.Trim(word[strings.LastIndexAny(word, `/\`)+1:], `"'`)
		return cmp.Or(strings.TrimSuffix(strings.ToLower(word), ".exe"), tool), open
	}
	return tool, open
}

// commandsOf are what an event's hooks run, as they are written.
func commandsOf(value string) []string {
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			said := false
			for _, member := range []string{"command", "url", "prompt"} {
				if text, ok := x[member].(string); ok {
					out, said = append(out, text), true
				}
			}
			if args, ok := x["args"].([]any); ok && said {
				out[len(out)-1] += " " + strings.Trim(fmt.Sprint(args), "[]")
			}
			for _, k := range slices.Sorted(maps.Keys(x)) {
				walk(x[k])
			}
		case []any:
			for _, in := range x {
				walk(in)
			}
		}
	}
	var v any
	if json.Unmarshal([]byte(value), &v) == nil {
		walk(v)
	}
	if len(out) == 0 {
		return []string{"what it runs is not read here"}
	}
	return out
}

// widensOf are those of r, in the order of what they are.
func widensOf(r apply.Run) ([]widenSaid, error) {
	wide, err := r.Widens()
	if err != nil {
		return nil, err
	}
	var out []widenSaid
	for _, w := range wide {
		if w.Guard {
			continue
		}
		parts, err := decl.Tokens(w.Pointer)
		if err != nil || len(parts) == 0 {
			continue
		}
		s := widenSaid{Of: parts[0], Text: w.Value}
		switch {
		case len(parts) == 3 && (parts[0] == "permissions" || parts[0] == "autoMode"):
			s.Of, s.Text = parts[0]+"."+parts[1], parts[2]
		case len(parts) > 1:
			s.Text = strings.Join(parts[1:], ".")
			switch parts[0] {
			case "enabledPlugins": // its name is all there is
			case "hooks":
				s.Text += ": " + strings.Join(commandsOf(w.Value), "; ")
			default:
				s.Text += "=" + strings.Trim(w.Value, `"`)
			}
		}
		if core.LooksSecretAt(w.Pointer, w.Value) {
			s.Text = ""
		}
		switch s.Of {
		case "permissions.allow":
			if s.Text != "" {
				s.Program, s.Open = ruleSaid(s.Text)
			}
		case "permissions.additionalDirectories":
			if s.Text != "" && filepath.IsAbs(s.Text) {
				_, err := os.Stat(s.Text)
				s.Missing = err != nil
			}
		}
		out = append(out, s)
	}
	slices.SortStableFunc(out, func(a, b widenSaid) int {
		return cmp.Or(cmp.Compare(a.Of, b.Of), cmp.Compare(a.Program, b.Program), cmp.Compare(a.Text, b.Text))
	})
	return out, nil
}

func applyWidens(r apply.Run, asJSON bool, stdout, stderr io.Writer) int {
	all, err := widensOf(r)
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	if asJSON {
		if all == nil {
			all = []widenSaid{}
		}
		return sayJSON(stdout, stderr, all)
	}
	if len(all) == 0 {
		fmt.Fprintf(stdout, "The group gives the profile %s nothing that widens what it may do.\n", r.ID)
		return 0
	}
	fmt.Fprintf(stdout, "What the group gives the profile %s that widens what it may do:\n", r.ID)
	text := func(s widenSaid) string {
		if s.Text == "" {
			return "(not shown: it looks like a secret)"
		}
		return reasonSaid(s.Text)
	}
	var exact []widenSaid
	for of, some := range groupedBy(all, func(s widenSaid) string { return s.Of }) {
		if of != "permissions.allow" {
			fmt.Fprintf(stdout, "\n%s (%d):\n", of, len(some))
			for _, s := range some {
				here := ""
				if s.Missing {
					here = "  (a folder that is not on this machine)"
				}
				fmt.Fprintf(stdout, "  %s%s\n", text(s), here)
			}
			continue
		}
		var open []widenSaid
		for _, s := range some {
			if s.Open || s.Text == "" {
				open = append(open, s)
			} else {
				exact = append(exact, s)
			}
		}
		fmt.Fprintf(stdout, "\npermissions.allow, done with no question (%d).\n", len(some))
		if len(open) > 0 {
			fmt.Fprintf(stdout, "Those open at their end, which go on to anything after it (%d):\n", len(open))
			for _, s := range open {
				fmt.Fprintf(stdout, "  %s\n", text(s))
			}
		}
		if len(exact) > 0 {
			fmt.Fprintf(stdout, "Those of one thing alone, by what they run (%d; --json has each):\n", len(exact))
			var counts []string
			for program, some := range groupedBy(exact, func(s widenSaid) string { return s.Program }) {
				counts = append(counts, fmt.Sprintf("%s %d", reasonSaid(program), len(some)))
			}
			fmt.Fprintf(stdout, "  %s\n", strings.Join(counts, ", "))
		}
	}
	return 0
}

// groupedBy gives the runs of all that are of one key, which it is sorted by.
func groupedBy(all []widenSaid, key func(widenSaid) string) func(yield func(string, []widenSaid) bool) {
	return func(yield func(string, []widenSaid) bool) {
		for len(all) > 0 {
			k, n := key(all[0]), 1
			for n < len(all) && key(all[n]) == k {
				n++
			}
			if !yield(k, all[:n]) {
				return
			}
			all = all[n:]
		}
	}
}
