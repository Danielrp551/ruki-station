package migrate

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
)

// KindWorkspace is a file of another workspace, outside the move, that
// mentions the folder being moved.
const KindWorkspace = "workspace"

// Workspaces refer to each other. Moving the clinics workspace left its old
// path in BILLING's documentation and in the company notes of another folder,
// and moving a company folder left scripts in the clinics workspace reading
// credentials from a path that was gone once its bridge was removed. Nothing
// in Claude Code's own state pointed at those files, so the plan never saw
// them.
//
// The folders worth searching are the ones the owner works in, and Claude
// Code records them: the working directory of every project's transcripts,
// the keys of every profile's projects entries (which exist without any
// transcript), and the folders of githubRepoPaths. Each is searched once, at
// its outermost, and the folder being moved is never entered: its own files
// are rewritten as part of the tree.

// workspaceRoots lists the folders Claude Code has worked in that a move from
// skip may leave references in, outermost first and each once. The home
// folder, the folders above it and the drive roots are left out: searching
// them would mean reading every file the user has. So are the profiles'
// folders, which the plan reads as Claude Code state.
func workspaceRoots(profiles []claudestate.Profile, home string, skip ...string) []string {
	var found []string
	add := func(path string) {
		if path == "" || !filepath.IsAbs(filepath.FromSlash(path)) {
			return
		}
		found = append(found, filepath.Clean(filepath.FromSlash(path)))
	}
	for _, projects := range claudestate.ProjectsDirs(profiles) {
		entries, err := os.ReadDir(projects)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				if cwd, err := recordedCwd(filepath.Join(projects, e.Name())); err == nil {
					add(cwd)
				}
			}
		}
	}
	for _, pr := range profiles {
		for _, path := range stateFolders(pr.StateFile) {
			add(path)
		}
	}

	excluded := func(dir string) bool {
		if filepath.Dir(dir) == dir || strings.EqualFold(dir, filepath.Clean(home)) || within(home, dir) {
			return true
		}
		for _, pr := range profiles {
			if strings.EqualFold(dir, pr.ConfigDir) || within(dir, pr.ConfigDir) {
				return true
			}
		}
		for _, s := range skip {
			if strings.EqualFold(dir, s) || within(dir, s) {
				return true
			}
		}
		info, err := os.Stat(dir)
		return err != nil || !info.IsDir()
	}
	sort.Slice(found, func(i, j int) bool { return len(found[i]) < len(found[j]) })
	var out []string
	for _, dir := range found {
		if excluded(dir) {
			continue
		}
		covered := false
		for _, o := range out {
			if strings.EqualFold(dir, o) || within(dir, o) {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, dir)
		}
	}
	sort.Strings(out)
	return out
}

// stateFolders reads the folders a Claude Code state file names: the keys of
// its projects entries and the folders of githubRepoPaths.
func stateFolders(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var state struct {
		Projects        map[string]json.RawMessage `json:"projects"`
		GitHubRepoPaths map[string][]string        `json:"githubRepoPaths"`
	}
	if json.Unmarshal(data, &state) != nil {
		return nil
	}
	var out []string
	for k := range state.Projects {
		out = append(out, k)
	}
	for _, paths := range state.GitHubRepoPaths {
		out = append(out, paths...)
	}
	return out
}

// planWorkspaces counts references to the moved folder in the other
// workspaces Claude Code knows, and records which were searched.
func (p *Plan) planWorkspaces(profiles []claudestate.Profile, home string) {
	skip := []string{p.From}
	if p.sweep {
		skip = append(skip, p.To)
	}
	p.Workspaces = workspaceRoots(profiles, home, skip...)
	planned := p.plannedSet()
	for _, root := range p.Workspaces {
		before := len(p.Rewrites)
		p.walkReferences(root, KindWorkspace, planned)
		classifyByRepo(root, p.Rewrites[before:])
	}
}

// plannedSet holds the lowered paths of every file the plan already counts.
func (p *Plan) plannedSet() map[string]bool {
	planned := map[string]bool{}
	for _, r := range p.Rewrites {
		planned[strings.ToLower(filepath.Clean(r.Path))] = true
	}
	return planned
}

// walkReferences counts references in every text file under root, once each,
// without following links, without entering derived folders or Claude Code's
// state, and without entering the folder being moved, or, in a sweep, the
// folder it moved to: both are scanned as the tree.
func (p *Plan) walkReferences(root, kind string, planned map[string]bool) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // an unreadable entry is skipped
		}
		if d.IsDir() {
			if path != root && isVirtualEnv(path) {
				// Outside the move an environment stays where it is; only its
				// editable installs of projects inside the moved folder break.
				if e := venvEditables(path, p.From); len(e) > 0 {
					p.VirtualEnvs = append(p.VirtualEnvs, VirtualEnv{Path: path, Python: venvPython(path), Editable: e, Outside: true})
				}
				return filepath.SkipDir
			}
			if path != root && (skipDir(d.Name()) || isLink(path)) {
				return filepath.SkipDir
			}
			c := filepath.Clean(path)
			if strings.EqualFold(c, p.From) || p.sweep && strings.EqualFold(c, p.To) {
				return filepath.SkipDir
			}
			for _, s := range p.stateDirs {
				if strings.EqualFold(c, s) {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !d.Type().IsRegular() || d.Name() == ".git" {
			return nil
		}
		k := strings.ToLower(filepath.Clean(path))
		if planned[k] {
			return nil
		}
		planned[k] = true
		if info, err := d.Info(); err == nil && info.Size() > maxInMemory {
			if isText(path) {
				p.Unscanned = append(p.Unscanned, path)
			}
			return nil
		}
		p.countFile(path, kind)
		return nil
	})
}
