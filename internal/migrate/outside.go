package migrate

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
)

// instructionDirs are the folders of a profile that Claude Code reads as
// instructions or runs, and that may name a project folder by path.
var instructionDirs = []string{"agents", "commands", "skills", "output-styles", "hooks"}

// planOutside counts references to From that live outside the projects being
// moved: the memory of every other project, which sessions there load, and
// each profile's own CLAUDE.md and instruction folders. A folder or file
// reached twice, through a junction or a folder profiles share, is counted
// once, at its real path. Backups of the projects folder are not projects
// folders and are never visited.
func (p *Plan) planOutside(profiles []claudestate.Profile, seenMemory map[string]bool) {
	seen := map[string]bool{}
	for _, projects := range claudestate.ProjectsDirs(profiles) {
		entries, err := os.ReadDir(projects)
		if err != nil {
			continue
		}
		for _, e := range entries {
			dir := filepath.Join(projects, e.Name())
			if !e.IsDir() || p.own[strings.ToLower(filepath.Clean(dir))] {
				continue
			}
			real, ok := realOnce(filepath.Join(dir, "memory"), seenMemory)
			if ok {
				p.countTree(real, func(string) string { return KindOtherMemory })
			}
		}
	}
	for _, pr := range profiles {
		if real, ok := realOnce(filepath.Join(pr.ConfigDir, "CLAUDE.md"), seen); ok {
			p.countFile(real, KindInstructions)
		}
		for _, d := range instructionDirs {
			if real, ok := realOnce(filepath.Join(pr.ConfigDir, d), seen); ok {
				p.countInstructions(real, seen)
			}
		}
	}
}

// countInstructions counts references in an instruction folder of a profile
// and in everything a link inside it leads to. Skills are often links into a
// folder a skills manager keeps: on one machine 47 of them led to
// ~/.agents/skills, where a skill's own code named a project folder by path,
// and no other part of the plan ever looks there. Each real folder and file
// is visited once, so links that lead back up cannot loop, and dependencies
// and build output inside a skill are left to the tools that make them.
//
// A link that leads into the folder being moved is not followed: its files
// are rewritten with the rest of the tree. The link itself still names the
// old path, so the owner is told to point it again.
func (p *Plan) countInstructions(root string, seen map[string]bool) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // an unreadable entry is skipped, not fatal to planning
		}
		if path != root && (d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 || d.IsDir() && isLink(path)) {
			p.followLink(path, seen)
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path != root && (skipDir(d.Name()) || isVirtualEnv(path) || p.excludedFromInstructions(path)) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && d.Name() != ".git" {
			if k := strings.ToLower(filepath.Clean(path)); !seen[k] {
				seen[k] = true
				if info, err := d.Info(); err == nil && info.Size() > maxInMemory {
					if isText(path) {
						p.Unscanned = append(p.Unscanned, path)
					}
					return nil
				}
				p.countFile(path, KindInstructions)
			}
		}
		return nil
	})
}

// excludedFromInstructions reports whether a folder reached from an
// instruction folder is one the other parts of the plan own: the folder
// being moved (rewritten as the tree), a whole profile, a projects folder,
// or the journals. Found by an independent review: a link to a folder above
// the moved one, or to a profile, would otherwise walk them as instructions.
func (p *Plan) excludedFromInstructions(dir string) bool {
	if p.inMove(dir) || p.inHistory(dir) {
		return true
	}
	c := filepath.Clean(dir)
	for _, s := range p.stateDirs {
		if strings.EqualFold(c, s) {
			return true
		}
	}
	return false
}

// followLink counts what a link inside an instruction folder leads to.
func (p *Plan) followLink(path string, seen map[string]bool) {
	real, err := claudestate.RealPath(path)
	if err != nil {
		return
	}
	if c := filepath.Clean(real); strings.EqualFold(c, p.From) || within(c, p.From) {
		p.Warnings = append(p.Warnings, fmt.Sprintf("%s is a link into the folder being moved; after the move, point it to %s", path, mapPath(c, p.From, p.To)))
		return
	}
	if p.excludedFromInstructions(real) {
		return
	}
	real, ok := realOnce(real, seen)
	if !ok {
		return
	}
	info, err := os.Stat(real)
	switch {
	case err != nil:
	case info.IsDir():
		p.countInstructions(real, seen)
	case info.Mode().IsRegular():
		p.countFile(real, KindInstructions)
	}
}

// realOnce resolves path to its real location and reports whether it exists
// and has not been seen before, marking it seen.
func realOnce(path string, seen map[string]bool) (string, bool) {
	if _, err := os.Stat(path); err != nil {
		return "", false
	}
	real, err := claudestate.RealPath(path)
	if err != nil {
		return "", false
	}
	k := strings.ToLower(filepath.Clean(real))
	if seen[k] {
		return "", false
	}
	seen[k] = true
	return real, true
}
