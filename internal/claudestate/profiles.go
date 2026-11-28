// Package claudestate knows where Claude Code keeps its state on a machine:
// which configuration directories are profiles, which file holds each
// profile's state, and which projects folders they really use.
//
// Everything here reads. Nothing writes.
package claudestate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Profile is one Claude Code configuration directory, the thing CLAUDE_CONFIG_DIR
// selects.
type Profile struct {
	// Name is the directory name, ".claude" for the default profile.
	Name string
	// ConfigDir is the configuration directory.
	ConfigDir string
	// StateFile holds the profile's global state: ~/.claude.json for the
	// default profile, and <ConfigDir>/.claude.json for every other one.
	StateFile string
	// ProjectsDir is the folder the profile's projects entry really refers to,
	// after following junctions. Several profiles often share one.
	ProjectsDir string
}

// Profiles finds every Claude Code profile under home.
//
// A profile is the default ~/.claude, or a ~/.claude-<name> directory holding
// its own settings.json or .claude.json. Directories shared between profiles,
// such as ~/.claude-shared-sessions, hold neither and are not profiles.
func Profiles(home string) ([]Profile, error) {
	entries, err := os.ReadDir(home)
	if err != nil {
		return nil, fmt.Errorf("claudestate: reading %s: %w", home, err)
	}
	var out []Profile
	for _, e := range entries {
		name := e.Name()
		if name != ".claude" && !strings.HasPrefix(name, ".claude-") {
			continue
		}
		dir := filepath.Join(home, name)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		p := Profile{Name: name, ConfigDir: dir}
		if name == ".claude" {
			p.StateFile = filepath.Join(home, ".claude.json")
		} else {
			p.StateFile = filepath.Join(dir, ".claude.json")
			if !exists(p.StateFile) && !exists(filepath.Join(dir, "settings.json")) {
				continue
			}
		}
		if projects := filepath.Join(dir, "projects"); exists(projects) {
			real, err := RealPath(projects)
			if err != nil {
				return nil, err
			}
			p.ProjectsDir = real
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// ProjectsDirs is the distinct set of projects folders the profiles use. On a
// machine where every profile shares one folder it has one entry, and treating
// it as one is what keeps a migration from renaming the same folder twice.
func ProjectsDirs(profiles []Profile) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range profiles {
		if p.ProjectsDir == "" {
			continue
		}
		k := strings.ToLower(filepath.Clean(p.ProjectsDir))
		if !seen[k] {
			seen[k] = true
			out = append(out, p.ProjectsDir)
		}
	}
	sort.Strings(out)
	return out
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil || !errors.Is(err, fs.ErrNotExist)
}
