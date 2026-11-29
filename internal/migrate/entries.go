package migrate

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// Drop is a set of project entries to cut out of a Claude Code state file
// before it is rewritten, because the rewrite would make their keys name the
// same folder as an entry the owner chose to keep.
type Drop struct {
	Path string
	Keys []string
}

// foldKey is what makes two project keys name the same folder: separators of
// either kind, a trailing one or not, and, on the systems whose file systems
// ignore case by default, letter case.
func foldKey(k string) string {
	k = strings.TrimRight(strings.ReplaceAll(k, `\`, "/"), "/")
	if runtime.GOOS != "linux" {
		k = asciiFold(k)
	}
	return k
}

func asciiFold(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// checkEntries looks at every Claude Code state file the plan rewrites for
// project entries that the rewrite would make name one folder: two spellings
// of the old folder, such as .../BILLING/REPOS and .../BILLING/repos, or an old
// entry and one Claude Code already made for the new folder. Claude Code keeps
// only one of them, whichever it reads last, so the plan does not guess: it
// cuts the others when the owner named the one to keep with --keep-entry, and
// reports the collision otherwise.
func (p *Plan) checkEntries(keep []string) {
	wanted := map[string]bool{}
	for _, k := range keep {
		wanted[k] = true
	}
	used := map[string]bool{}
	for _, r := range p.Rewrites {
		if r.Kind != KindState {
			continue
		}
		data, err := os.ReadFile(r.Path)
		if err != nil {
			continue
		}
		members, ok := projectsObject(data)
		if !ok {
			continue
		}
		groups := map[string][]jsonMember{}
		changed := map[string]bool{}
		var order []string
		for _, m := range members {
			rewritten, counts := pathspell.Rewrite(m.Key, p.From, p.To)
			f := foldKey(rewritten)
			if _, seen := groups[f]; !seen {
				order = append(order, f)
			}
			groups[f] = append(groups[f], m)
			if counts.Total() > 0 {
				changed[f] = true
			}
		}
		for _, f := range order {
			g := groups[f]
			if len(g) < 2 || !changed[f] {
				continue
			}
			var kept []string
			for _, m := range g {
				if wanted[m.Key] {
					kept = append(kept, m.Key)
					used[m.Key] = true
				}
			}
			if len(kept) != 1 {
				p.Problems = append(p.Problems, collision(r.Path, data, g, kept))
				continue
			}
			drop := Drop{Path: r.Path}
			for _, m := range g {
				if m.Key != kept[0] {
					drop.Keys = append(drop.Keys, m.Key)
				}
			}
			p.Drops = append(p.Drops, drop)
		}
	}
	var unused []string
	for k := range wanted {
		if !used[k] {
			unused = append(unused, fmt.Sprintf("--keep-entry %q matched no project entry that the move would make collide", k))
		}
	}
	sort.Strings(unused)
	p.Problems = append(p.Problems, unused...)
}

// collision describes a group of entries that would name one folder, with
// what tells them apart, so the owner can choose which to keep.
func collision(path string, data []byte, g []jsonMember, kept []string) string {
	var parts []string
	for _, m := range g {
		parts = append(parts, fmt.Sprintf("%q (%s)", m.Key, describeEntry(data[m.Start:m.End])))
	}
	msg := fmt.Sprintf("%s: %d project entries would name the same folder, and Claude Code keeps only one: %s. ",
		path, len(g), strings.Join(parts, ", "))
	if len(kept) > 1 {
		return msg + "More than one was named with --keep-entry; name exactly one"
	}
	return msg + "Keep one with --keep-entry \"<key>\"; the others are cut out, and the journal keeps the original file"
}

// describeEntry summarises one "key": {...} member of the projects object.
func describeEntry(member []byte) string {
	colon := strings.IndexByte(string(member), ':')
	var v struct {
		Trusted      bool              `json:"hasTrustDialogAccepted"`
		AllowedTools []json.RawMessage `json:"allowedTools"`
		MCPServers   map[string]any    `json:"mcpServers"`
	}
	size := len(member)
	if colon < 0 || json.Unmarshal(member[colon+1:], &v) != nil {
		return fmt.Sprintf("%d bytes", size)
	}
	trusted := "not trusted"
	if v.Trusted {
		trusted = "trusted"
	}
	return fmt.Sprintf("%d bytes, %s, %d allowed tools, %d MCP servers", size, trusted, len(v.AllowedTools), len(v.MCPServers))
}

// dropsFor returns the project entries to cut out of path.
func (p *Plan) dropsFor(path string) []string {
	var keys []string
	for _, d := range p.Drops {
		if strings.EqualFold(d.Path, path) {
			keys = append(keys, d.Keys...)
		}
	}
	return keys
}

// newCollisions reports project keys that name one folder in after but did
// not in before. It is the last guard before a rewritten state file replaces
// the original: whatever the plan saw, a file Claude Code changed since must
// not end up with two entries for one folder.
func newCollisions(before, after []byte) []string {
	spelled := map[string]string{}
	dupes := func(data []byte) map[string]int {
		out := map[string]int{}
		if members, ok := projectsObject(data); ok {
			for _, m := range members {
				f := foldKey(m.Key)
				out[f]++
				if _, seen := spelled[f]; !seen {
					spelled[f] = m.Key
				}
			}
		}
		return out
	}
	was := dupes(before)
	spelled = map[string]string{} // name each folder as the new file spells it
	now := dupes(after)
	var out []string
	for k, n := range now {
		if n > 1 && was[k] < n {
			out = append(out, spelled[k])
		}
	}
	sort.Strings(out)
	return out
}

// kindOf is the kind the plan gave the file at path, or "" for one it did not
// plan.
func (p *Plan) kindOf(path string) string {
	for _, r := range p.Rewrites {
		if strings.EqualFold(r.Path, path) {
			return r.Kind
		}
	}
	return ""
}
