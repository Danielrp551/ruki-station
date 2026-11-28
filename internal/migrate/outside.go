package migrate

import (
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
				p.countTree(real, func(string) string { return KindInstructions })
			}
		}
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
