// Command ruki-mcp gives an MCP server its keys at the moment Claude Code
// connects to it (design 54). It is named in a profile's .claude.json, where
// the key was, in one of two ways:
//
//	ruki-mcp headers --home <folder> <id>...
//	ruki-mcp run --home <folder> <id>... -- <program> [<argument>...]
//
// The first is a remote server's headersHelper: it writes the headers kept
// under the ids, when the server is the one they are for. The second starts a
// server that is a program, with the keys in that program's environment alone.
//
// An entry written by one release is read by every later one: what these take
// only ever grows. It takes no lock, reaches no network, reads the keys it is
// asked for and nothing else, and says no key but to the server it is for.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/Danielrp551/ruki-station/internal/mcpkey"
)

var version = "dev"

// Exit codes of a run that starts nothing.
const (
	failed = 1
	misuse = 2
	// refused is a launcher's too, which no server's own code is likely to be.
	refused = 127
)

// addressVar is where Claude Code gives a headers' helper the server's address,
// with what it has of ${VAR} expanded.
const addressVar = "CLAUDE_CODE_MCP_SERVER_URL"

func main() {
	os.Exit(do(os.Args[1:], os.Stdout, os.Stderr))
}

func do(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "version" {
		fmt.Fprintln(stdout, version)
		return 0
	}
	a, err := parse(args)
	if err != nil {
		fmt.Fprintf(stderr, "ruki-mcp: %v\n%s", err, usage)
		return misuse
	}
	if a.run {
		code, err := start(a)
		if err != nil {
			fmt.Fprintf(stderr, "ruki-mcp: %v\n", err)
			return refused
		}
		return code
	}
	headers, err := headersFor(a, os.Getenv(addressVar), byHand())
	if err != nil {
		fmt.Fprintf(stderr, "ruki-mcp: %v\n", err)
		return failed
	}
	if err := json.NewEncoder(stdout).Encode(headers); err != nil {
		return failed
	}
	return 0
}

const usage = `usage: ruki-mcp headers --home <folder> <id>...
       ruki-mcp run --home <folder> <id>... -- <program> [<argument>...]
It is Claude Code that runs these, to connect to a server.
To see how a server's key stands: ruki-station config mcp --check <server>
`

// asked is what the program was asked.
type asked struct {
	run     bool
	home    string
	ids     []string
	command []string
}

func parse(args []string) (asked, error) {
	var a asked
	if len(args) == 0 || args[0] != "headers" && args[0] != "run" {
		return a, errors.New("what to do is not said")
	}
	a.run = args[0] == "run"
	args = args[1:]
	if len(args) < 2 || args[0] != "--home" || args[1] == "" {
		return a, errors.New("--home <folder> comes first")
	}
	a.home, args = args[1], args[2:]
	if i := slices.Index(args, "--"); i >= 0 {
		args, a.command = args[:i], args[i+1:]
	}
	a.ids = args
	switch {
	case len(a.ids) == 0:
		return a, errors.New("no key is named")
	case slices.ContainsFunc(a.ids, func(id string) bool { return !mcpkey.ValidID(id) }):
		return a, errors.New("what is named is no key's id")
	case a.run && (len(a.command) == 0 || a.command[0] == ""):
		return a, errors.New("no program is named")
	case !a.run && a.command != nil:
		return a, errors.New("headers start no program")
	}
	return a, nil
}

// errByHand is said to whoever looks into a server that fails by running its
// helper: in a session, what it wrote would be in the conversation.
var errByHand = errors.New("this writes a key, and it was not Claude Code that ran it: nothing is written. To see how it stands: ruki-station config mcp --check <server>")

// headersFor returns the headers kept for the server at address.
func headersFor(a asked, address string, byHand bool) (map[string]string, error) {
	if byHand {
		return nil, errByHand
	}
	if address == "" {
		return nil, errors.New("Claude Code did not say which server this is for") //nolint:staticcheck // ST1005: its name
	}
	place, err := mcpkey.Origin(address)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	err = keysFor(a, place, func(k mcpkey.Key) bool {
		name, ok := k.Header()
		out[name] = k.Value
		return ok
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// envFor returns the variables kept for the command that a is to start.
func envFor(a asked, userHome string) ([]string, error) {
	place, err := mcpkey.Command(a.command[0], a.command[1:], userHome)
	if err != nil {
		return nil, err
	}
	var out []string
	err = keysFor(a, place, func(k mcpkey.Key) bool {
		name, ok := k.Env()
		out = append(out, name+"="+k.Value)
		return ok
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// keysFor gives each key that a names, when all are for place: a server gets
// all it needs or none.
func keysFor(a asked, place mcpkey.Place, give func(mcpkey.Key) bool) error {
	kept := mcpkey.KeptIn(a.home)
	keys := make([]mcpkey.Key, 0, len(a.ids))
	for _, id := range a.ids {
		k, err := kept.Load(id)
		if err != nil {
			return fmt.Errorf("the key %s: %w", id, err)
		}
		if k.Place != place {
			return fmt.Errorf("the key %s is for another server (%s): the owner's word lets it go to this one: ruki-station config mcp", id, k.Place)
		}
		keys = append(keys, k)
	}
	for _, k := range keys {
		if !give(k) {
			return errors.New("a key is for another kind of server")
		}
	}
	return nil
}
