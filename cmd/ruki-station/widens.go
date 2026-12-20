package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/url"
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

// widenSaid is one of them.
type widenSaid struct {
	Of string `json:"of"`
	// Name is a setting's or a variable's, and Text what it says, or the rule:
	// empty for one that looks like a credential, which is Hidden.
	Name   string `json:"name,omitempty"`
	Text   string `json:"text,omitempty"`
	Hidden bool   `json:"looksSecret,omitempty"`
	// Program is what a rule lets run. Open is a rule with a wildcard in it, or
	// of a whole tool, and Several one that runs more than one command.
	Program string `json:"program,omitempty"`
	Open    bool   `json:"open,omitempty"`
	Several bool   `json:"several,omitempty"`
	// Missing is a folder that is not on this machine.
	Missing bool `json:"notHere,omitempty"`
}

var (
	ruleShape = regexp.MustCompile(`(?s)^([A-Za-z_][\w-]*)(?:\((.*)\))?$`)
	// moreThanOne tells a command that goes on to another.
	moreThanOne = regexp.MustCompile("&&|\\|\\||[;|\n\r`]|\\$\\(")
	// runsFor are the settings that name a program which gives a credential, or
	// asks for one: what they say may have it.
	runsFor = regexp.MustCompile(`(?i)(Helper|Refresh|Export)$`)
)

// ruleSaid reads an allow rule: the program that it lets run, or its tool;
// whether it is open, as Claude Code takes a wildcard anywhere in it, and a tool
// with nothing in it for all that it does; and whether it runs several commands.
func ruleSaid(rule string) (program string, open, several bool) {
	m := ruleShape.FindStringSubmatch(rule)
	if m == nil {
		return rule, true, false
	}
	tool, inside := m[1], strings.TrimSpace(m[2])
	open = inside == "" || strings.Contains(inside, "*")
	if inside == "" || tool != "Bash" && tool != "PowerShell" {
		return tool, open, false
	}
	several = moreThanOne.MatchString(inside)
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
		return cmp.Or(strings.TrimSuffix(strings.ToLower(word), ".exe"), tool), open, several
	}
	return tool, open, several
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

// widensOf are those of r, in the order of what they are, with this machine's
// home in them.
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
		value := r.Home.Render(w.Value)
		s := widenSaid{Of: parts[0], Hidden: core.LooksSecretAt(w.Pointer, w.Value)}
		switch {
		case len(parts) == 3 && (parts[0] == "permissions" || parts[0] == "autoMode"):
			s.Of, s.Text = parts[0]+"."+parts[1], r.Home.Render(parts[2])
		case len(parts) == 1:
			s.Name, s.Text = parts[0], value
		case parts[0] == "enabledPlugins": // its name is all there is
			s.Name = strings.Join(parts[1:], ".")
		case parts[0] == "hooks":
			s.Name, s.Text = strings.Join(parts[1:], "."), strings.Join(commandsOf(value), "; ")
		default:
			s.Name, s.Text = strings.Join(parts[1:], "."), strings.Trim(value, `"`)
		}
		if s.Hidden {
			s.Text = ""
			out = append(out, s)
			continue
		}
		switch s.Of {
		case "permissions.allow":
			s.Program, s.Open, s.Several = ruleSaid(s.Text)
		case "permissions.additionalDirectories":
			if filepath.IsAbs(s.Text) {
				_, err := os.Stat(s.Text)
				s.Missing = err != nil
			}
		}
		out = append(out, s)
	}
	slices.SortStableFunc(out, func(a, b widenSaid) int {
		return cmp.Or(cmp.Compare(a.Of, b.Of), cmp.Compare(a.Program, b.Program), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Text, b.Text))
	})
	return out, nil
}

// line is one of them as it is said: whole, and with nothing that a terminal
// acts on. What may hold a credential with no look of one, as an address with a
// path has, or a program that gives one, is named alone.
func (s widenSaid) line() string {
	if s.Hidden {
		return strings.TrimSpace(printable(s.Name) + " (not shown: it looks like a secret)")
	}
	if s.Name == "" {
		return printable(s.Text)
	}
	text := printable(s.Text)
	if u, err := url.Parse(s.Text); err == nil && u.Host != "" && (u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "") {
		text = u.Scheme + "://" + printable(u.Host) + "/... (whole with --json, in your own terminal)"
	} else if runsFor.MatchString(s.Name) {
		text = "(said with --json, in your own terminal)"
	}
	switch {
	case s.Text == "":
		return printable(s.Name)
	case s.Of == "hooks":
		return printable(s.Name) + ": " + text
	}
	return printable(s.Name) + "=" + text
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
	lines := func(some []widenSaid) {
		for _, s := range some {
			here := ""
			if s.Missing {
				here = "  (a folder that is not on this machine)"
			}
			fmt.Fprintf(stdout, "  %s%s\n", s.line(), here)
		}
	}
	for of, some := range groupedBy(all, func(s widenSaid) string { return s.Of }) {
		if of != "permissions.allow" {
			fmt.Fprintf(stdout, "\n%s (%d):\n", of, len(some))
			lines(some)
			continue
		}
		var open, several, exact []widenSaid
		for _, s := range some {
			switch {
			case s.Open || s.Hidden:
				open = append(open, s)
			case s.Several:
				several = append(several, s)
			default:
				exact = append(exact, s)
			}
		}
		fmt.Fprintf(stdout, "\npermissions.allow, done with no question (%d).\n", len(some))
		if len(open) > 0 {
			fmt.Fprintf(stdout, "Those with a wildcard, or of a whole tool, which take in more than they name (%d):\n", len(open))
			lines(open)
		}
		if len(several) > 0 {
			fmt.Fprintf(stdout, "Those of several commands in one, each as it is written (%d):\n", len(several))
			lines(several)
		}
		if len(exact) > 0 {
			fmt.Fprintf(stdout, "Those of one command exactly, by the program that it begins with (%d; --json has each):\n", len(exact))
			var counts []string
			for program, some := range groupedBy(exact, func(s widenSaid) string { return s.Program }) {
				counts = append(counts, fmt.Sprintf("%s %d", printable(program), len(some)))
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
