// Package notices is what tells the owner, as a Claude Code session starts,
// what waits for them (design 35, "Notices"). So far it only knows its own
// entry in a profile's hooks.
package notices

import (
	"encoding/json"
	"slices"
	"strings"
)

// programs are where this program is installed, below the folder of programs
// of the user's own, whatever that one is: the second is the workspace
// cycle's copy.
var programs = []string{"/programs/ruki-station/ruki-station.exe", "/programs/ruki-station-workspace/ruki-station.exe"}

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
