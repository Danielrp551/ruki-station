// Package mcptest stands for Claude Code's own commands over a profile's MCP
// servers, in tests.
package mcptest

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// HomeVar names the folder that the default profile's file is in, as Claude Code
// finds it by the user's home.
const HomeVar = "FAKE_MCP_HOME"

// Claude is claude mcp remove and add-json, as 2.1.353 does them: args are what
// comes after "mcp". never is a text that no entry may have in it, "" for none.
// It returns the code that it ends with.
func Claude(args []string, in io.Reader, never string) int {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		dir = os.Getenv(HomeVar)
	}
	path := filepath.Join(dir, ".claude.json")
	file := map[string]any{}
	if data, err := os.ReadFile(path); err != nil { //nolint:gosec // G304: a test's
		file["firstStartTime"] = "made by a command"
	} else if json.Unmarshal(data, &file) != nil {
		return 1
	}
	servers, _ := file["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	i := slices.Index(args, "--")
	if i < 1 || !slices.Equal(args[1:i], []string{"--scope", "user"}) || len(args) < i+2 {
		return 1
	}
	name := args[i+1]
	if _, there := servers[name]; there != (args[0] == "remove") {
		return 1
	}
	if args[0] == "remove" {
		delete(servers, name)
	} else {
		data, err := io.ReadAll(in)
		var e any
		if err != nil || json.Unmarshal(data, &e) != nil || never != "" && strings.Contains(string(data), never) {
			return 1
		}
		servers[name] = e
	}
	file["mcpServers"] = servers
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil || os.WriteFile(path, data, 0o600) != nil { //nolint:gosec // G703: a test's
		return 1
	}
	return 0
}
