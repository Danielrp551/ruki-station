package notices

import (
	"fmt"
	"regexp"
	"strings"
)

// Servers are some MCP servers, by name, and what is said of them.
type Servers struct {
	// Asks wait for the owner's word. Behind have an earlier key in some
	// profiles than in another.
	Asks, Behind []string
	// Came are remote ones that came from another machine since it was last
	// said, Starts those that start a program, Changed those that start another
	// for a change made there, Went those taken out here as they were on another,
	// and Passed those that came and were taken out since. Sent and Gone are those
	// that went to the others from here, and that were taken out of them. Sealed
	// had a key that left their file, and SignIn may have to be signed in to again.
	Came, Starts, Changed, Went, Passed, Sent, Gone, Sealed, SignIn []string
	// NoProgram are not here as their program is not, and Left are kept alike
	// with no other machine's, as they cannot be: each said once.
	NoProgram, Left []string
	// Shut is set when a key kept here does not open.
	Shut bool
}

// waiting is what is said of the MCP servers until it is settled.
func (s Servers) waiting() []string {
	var out []string
	say := func(names []string, one, more string) {
		if len(names) > 0 {
			out = append(out, serversAre(names, one, more))
		}
	}
	say(s.Asks, "waits for a word before anything more is done of it", "wait for a word before anything more is done of them")
	say(s.Behind, "has an earlier key in some profiles than in another, until you say whether the later is for all or each keeps its own",
		"have an earlier key in some profiles than in another, until you say whether the later is for all or each keeps its own")
	if s.Shut {
		out = append(out, "a key of an MCP server does not open on this machine, and has to be typed again")
	}
	return out
}

// told is what is said of them once.
func (s Servers) told() []string {
	var out []string
	say := func(names []string, one, more string) {
		if len(names) > 0 {
			out = append(out, serversAre(names, one, more))
		}
	}
	say(s.Starts, "came from another machine, and starts a program on this one", "came from another machine, and start programs on this one")
	say(s.Came, "came from another machine", "came from another machine")
	say(s.Changed, "was changed on another machine, and what it starts on this one is another", "were changed on another machine, and what they start on this one is another")
	say(s.Went, "was taken out here, as on another machine", "were taken out here, as on another machine")
	say(s.Passed, "came from another machine, and was taken out again, as on that one", "came from another machine, and were taken out again, as on that one")
	say(s.Sent, "goes to your other machines, as it is here", "go to your other machines, as they are here")
	say(s.Gone, "goes from your other machines, as it was taken out here", "go from your other machines, as they were taken out here")
	say(s.Sealed, "had a key in a file, which is kept apart now (one that was in a file for long is best made anew at its service)",
		"had a key in a file, which is kept apart now (one that was in a file for long is best made anew at its service)")
	say(s.SignIn, "changed, and may have to be signed in to again, with /mcp", "changed, and may have to be signed in to again, with /mcp")
	say(s.NoProgram, "of the group is not here, as the program that it starts is not on this machine", "of the group are not here, as the programs that they start are not on this machine")
	say(s.Left, "is left as it is here, and kept alike with no other machine's", "are left as they are here, and kept alike with no other machine's")
	return out
}

func serversAre(names []string, one, more string) string {
	if len(names) == 1 {
		return fmt.Sprintf("an MCP server %s: %s", one, serverNames(names))
	}
	return fmt.Sprintf("%d MCP servers %s: %s", len(names), more, serverNames(names))
}

// server is what Claude Code takes for a server's name: any other is somebody's
// text, and is not said.
var server = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func serverNames(all []string) string {
	const most = 5
	var said []string
	for _, n := range all {
		if server.MatchString(n) && len(said) < most {
			said = append(said, n)
		}
	}
	if more := len(all) - len(said); more > 0 && len(said) > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(said, ", "), more)
	} else if more > 0 {
		return "with names that are not plain"
	}
	return strings.Join(said, ", ")
}
