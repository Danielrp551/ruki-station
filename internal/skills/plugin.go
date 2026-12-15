package skills

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// pluginFile makes a skill's folder a plugin of Claude Code's, which is loaded
// with no question where skills are.
const pluginFile = ".claude-plugin/plugin.json"

// maxManifest is the most that is read of a manifest.
const maxManifest = 1 << 20

// What a plugin runs by itself is in these, when its manifest does not say
// otherwise: its hooks, its monitors, and the language servers that it starts.
// A .mcp.json, of servers too, travels from no machine (workspace.Rules).
var starts = []string{"hooks/", "monitors/", ".lsp.json"}

// quiet are the members of a manifest that make Claude Code run nothing by
// itself (code.claude.com/docs/en/plugins-reference, on 2026-12-14). One that is
// not here, as one that a later version adds, is taken for one that may.
var quiet = map[string]bool{
	"$schema": true, "name": true, "displayName": true, "version": true, "description": true, "author": true, "homepage": true, "repository": true, "license": true,
	"keywords": true, "metadata": true, "icon": true, "documentationUrl": true, "supportUrl": true, "privacyPolicyUrl": true, "termsOfServiceUrl": true,
	"defaultEnabled": true, "engines": true, "network": true, "userConfig": true, "skills": true, "commands": true, "agents": true, "outputStyles": true, "workflows": true,
	"themes": true,
}

func hasFile(l List, path string) bool {
	_, ok := l.byFold()[workspace.Fold(path)]
	return ok
}

// runs tells whether a skill with the files l may run programs with no
// question: by what its SKILL.md says (features), or as a plugin. A file that
// does not read is taken for one that does. open opens a file of the list.
func runs(l List, open func(File) (io.ReadCloser, error)) bool {
	if m, ok := l.byFold()[workspace.Fold(Main)]; ok {
		r, err := open(m)
		if err != nil {
			return true
		}
		data, err := io.ReadAll(io.LimitReader(r, maxManifest))
		_ = r.Close()
		if err != nil || featuresOf(data).runs() {
			return true
		}
	}
	f, ok := l.byFold()[workspace.Fold(pluginFile)]
	if !ok {
		return false
	}
	for _, o := range l {
		key := workspace.Fold(o.Path)
		if slices.ContainsFunc(starts, func(p string) bool { return strings.HasPrefix(key, workspace.Fold(p)) }) {
			return true
		}
	}
	r, err := open(f)
	if err != nil {
		return true
	}
	defer func() { _ = r.Close() }()
	data, err := io.ReadAll(io.LimitReader(r, maxManifest))
	var members map[string]json.RawMessage
	if err != nil || json.Unmarshal(data, &members) != nil {
		return true
	}
	for m := range members {
		if !quiet[m] {
			return true
		}
	}
	return false
}

// openIn opens files of the folder dir.
func openIn(dir string) func(File) (io.ReadCloser, error) {
	return func(f File) (io.ReadCloser, error) { return os.Open(filepath.Join(dir, filepath.FromSlash(f.Path))) }
}
