// Package notices is what tells the owner, as a Claude Code session starts,
// what waits for them (design 35, "Notices"). So far it only knows its own
// entry in a profile's hooks.
package notices

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// programs are where this program is installed, below the folder of programs
// of the user's own, whatever that one is: the second is the workspace
// cycle's copy.
var programs = []string{"/programs/ruki-station/ruki-station.exe", "/programs/ruki-station-workspace/ruki-station.exe"}

// hookTimeout is how long Claude Code lets the entry run, in seconds: it ends
// by itself long before.
const hookTimeout = 10

// Entry is the entry of the program installed at program, whose folder is
// home: in exec form, so that no shell reads its paths.
func Entry(program, home string) (string, error) {
	data, err := json.Marshal(map[string]any{"type": "command", "command": program, "args": []string{"notices", "--hook", "--home", home}, "timeout": hookTimeout})
	if err != nil {
		return "", fmt.Errorf("notices: %w", err)
	}
	if !Ours(string(data)) {
		return "", fmt.Errorf("notices: %s is not where this program is installed", program)
	}
	return string(data), nil
}

// TalkEntry is the entry of the conversations' hooks (research 79): the same
// program, asked also --talk, which a release that does not know it ends at
// once, well and silent (R5). It is put in the hooks of a prompt, of a
// /compact asked for, and of a session's end, where Ours knows it too.
func TalkEntry(program, home string) (string, error) {
	data, err := json.Marshal(map[string]any{"type": "command", "command": program, "args": []string{"notices", "--hook", "--home", home, "--talk"}, "timeout": hookTimeout})
	if err != nil {
		return "", fmt.Errorf("notices: %w", err)
	}
	if !Ours(string(data)) {
		return "", fmt.Errorf("notices: %s is not where this program is installed", program)
	}
	return string(data), nil
}

// OursTalking tells whether a handler is this program's conversations'
// entry: Ours, asked --talk.
func OursTalking(handler string) bool {
	var h struct {
		Args []string `json:"args"`
	}
	return Ours(handler) && json.Unmarshal([]byte(handler), &h) == nil && slices.Contains(h.Args, "--talk")
}

// Ours tells whether a handler of an event's hooks, by its JSON, is the entry
// this program puts there: its installed program, started without a shell,
// with "notices --hook" first. It is the machine's, as its path is, so it is
// never compared, captured nor published; whatever else it holds, it is
// written again as it should be.
func Ours(handler string) bool {
	var h struct {
		Type    string   `json:"type"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	if json.Unmarshal([]byte(handler), &h) != nil || h.Type != "command" || len(h.Args) < 2 || !slices.Equal(h.Args[:2], []string{"notices", "--hook"}) {
		return false
	}
	program := strings.ToLower(strings.ReplaceAll(h.Command, `\`, "/"))
	return slices.ContainsFunc(programs, func(p string) bool { return strings.HasSuffix(program, p) })
}
