package station

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/memory"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// memoryTree is Claude Code's memory on this machine, below every projects
// folder its profiles use. Profiles often share one; where they do not, a
// project's memory is found in the folder that holds it.
type memoryTree struct {
	folders []string
	// fallback is where the memory of a project new to this machine goes:
	// the default profile's projects folder.
	fallback string
	// where is, for each project key found by the last scan, its folder.
	where map[string]string
}

func newMemoryTree(userHome string) (*memoryTree, error) {
	profiles, err := claudestate.Profiles(userHome)
	if err != nil {
		return nil, err
	}
	t := &memoryTree{folders: claudestate.ProjectsDirs(profiles), where: map[string]string{}}
	for _, p := range profiles {
		if p.Name == ".claude" && p.ProjectsDir != "" {
			t.fallback = p.ProjectsDir
		}
	}
	switch {
	case t.fallback != "":
	case len(t.folders) > 0:
		t.fallback = t.folders[0]
	default:
		// Claude Code has not made its projects folder yet; memory that
		// arrives first makes it, where Claude Code will look.
		t.fallback = filepath.Join(userHome, ".claude", "projects")
		if err := os.MkdirAll(t.fallback, 0o700); err != nil {
			return nil, fmt.Errorf("station: %w", err)
		}
		t.folders = []string{t.fallback}
	}
	return t, nil
}

// Scan reads the memory of every projects folder. A project key found in
// two folders that are not the same is ambiguous: which one is the project's
// memory cannot be told, so neither is synchronized, and the key is reported
// as unknown, not as absent.
func (t *memoryTree) Scan() (reconcile.Found, error) {
	var out reconcile.Found
	files := map[string][]memory.File{}
	found := map[string][]string{}
	for _, folder := range t.folders {
		got, skipped, err := memory.Scan(folder)
		if err != nil {
			return reconcile.Found{}, err
		}
		for _, s := range skipped {
			out.Notes = append(out.Notes, s.Disk+": "+s.Reason)
			if s.Unknown {
				out.Unknown = append(out.Unknown, s.Path)
			}
		}
		keys := map[string]bool{}
		for _, f := range got {
			key, _, _ := strings.Cut(f.Path, "/")
			files[key] = append(files[key], f)
			keys[key] = true
		}
		for key := range keys {
			found[key] = append(found[key], folder)
		}
	}
	t.where = map[string]string{}
	for key, folders := range found {
		if len(folders) > 1 {
			out.Notes = append(out.Notes, fmt.Sprintf("%s has memory in more than one projects folder (%s); it is not synchronized until one is left", key, strings.Join(folders, ", ")))
			out.Unknown = append(out.Unknown, key+"/memory/")
			continue
		}
		t.where[key] = folders[0]
		for _, f := range files[key] {
			out.Files = append(out.Files, reconcile.File{Path: f.Path, Disk: f.Disk, Content: f.Content})
		}
	}
	return out, nil
}

// Locate returns where path is on this machine: in the folder that holds the
// project's memory, or the default profile's for a project new here.
func (t *memoryTree) Locate(path string) (string, error) {
	key, _, err := memory.ParsePath(path)
	if err != nil {
		return "", err
	}
	folder := t.fallback
	if f, ok := t.where[key]; ok {
		folder = f
	}
	return memory.Locate(folder, path)
}
