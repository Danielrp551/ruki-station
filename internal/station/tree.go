package station

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/memory"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// memoryTree is Claude Code's memory on this machine, below every projects
// folder its profiles use. Profiles often share one; where they do not, a
// project's memory is found in the folder that holds it.
//
// Every Scan learns again what is where. It makes nothing: a projects folder
// Claude Code has not made yet is made by the first memory written into it,
// so a dry run leaves the disk as it was.
type memoryTree struct {
	home    string
	scanned bool
	// fallback is where the memory of a project new to this machine goes:
	// the default profile's projects folder.
	fallback string
	// memory is, for each project key whose memory the last scan read, the
	// projects folder it was read in.
	memory map[string]string
	// projects is, for each project key, the projects folders that hold a
	// folder for it, with memory or without.
	projects map[string][]string
}

func newMemoryTree(userHome string) *memoryTree { return &memoryTree{home: userHome} }

// ErrOutOfReach reports a profile, or a profile's projects folder, that is
// there but cannot be reached, as a link to a drive not mounted. What is
// behind it cannot be told from deleted, so no cycle runs until it can.
var ErrOutOfReach = errors.New("station: part of Claude Code's folders cannot be reached; nothing is synchronized until it can, or it is removed")

// Scan reads the memory of every projects folder.
//
// A project key with memory in two folders that are not the same is
// ambiguous: which one is the project's memory cannot be told, so neither is
// synchronized, and the key is reported as unknown, not as absent. Two
// folders that are one, as a memory folder shared between profiles through a
// link, are one memory. Two keys whose memory is one folder are synchronized
// once, as the first key, as within one projects folder.
//
// Found by the independent review: a profile, or a profile's projects folder,
// that is a link leading nowhere dropped out of the profiles silently, and
// every memory file behind it was published as deleted. Scan now stops
// instead.
func (t *memoryTree) Scan() (reconcile.Found, error) {
	profiles, err := claudestate.Profiles(t.home)
	if err != nil {
		return reconcile.Found{}, err
	}
	if err := reachable(t.home, profiles); err != nil {
		return reconcile.Found{}, err
	}
	folders := claudestate.ProjectsDirs(profiles)
	t.fallback = filepath.Join(t.home, ".claude", "projects")
	if len(folders) > 0 {
		t.fallback = folders[0]
	}
	for _, p := range profiles {
		if p.Name == ".claude" && p.ProjectsDir != "" {
			t.fallback = p.ProjectsDir
		}
	}

	// place is a project's memory as read in one projects folder.
	type place struct {
		folder string
		files  []memory.File
		dir    os.FileInfo
	}
	var out reconcile.Found
	byKey := map[string][]place{}
	t.projects = map[string][]string{}
	for _, folder := range folders {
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
		keys, err := memory.Projects(folder)
		if err != nil {
			return reconcile.Found{}, err
		}
		for _, key := range keys {
			t.projects[key] = append(t.projects[key], folder)
		}
		files := map[string][]memory.File{}
		for _, f := range got {
			key, _, _ := strings.Cut(f.Path, "/")
			files[key] = append(files[key], f)
		}
		for _, key := range slices.Sorted(maps.Keys(files)) {
			dir := filepath.Join(folder, key, "memory")
			info, err := os.Stat(dir)
			if err != nil {
				// Read a moment ago, gone now: unknown, never absent.
				out.Notes = append(out.Notes, dir+": it cannot be reached: "+err.Error())
				out.Unknown = append(out.Unknown, key+"/memory/")
				continue
			}
			byKey[key] = append(byKey[key], place{folder: folder, files: files[key], dir: info})
		}
	}

	t.memory = map[string]string{}
	type claim struct {
		key string
		dir os.FileInfo
	}
	var claimed []claim
	for _, key := range slices.Sorted(maps.Keys(byKey)) {
		places := byKey[key]
		first := places[0]
		var where []string
		one := true
		for _, p := range places {
			where = append(where, p.folder)
			one = one && os.SameFile(first.dir, p.dir)
		}
		if !one {
			out.Notes = append(out.Notes, fmt.Sprintf("%s has memory in more than one projects folder (%s); it is not synchronized until one is left", key, strings.Join(where, ", ")))
			out.Unknown = append(out.Unknown, key+"/memory/")
			continue
		}
		if i := slices.IndexFunc(claimed, func(c claim) bool { return os.SameFile(c.dir, first.dir) }); i >= 0 {
			out.Notes = append(out.Notes, filepath.Join(first.folder, key, "memory")+": it is the same folder as the memory of "+claimed[i].key+", synchronized as that")
			out.Unknown = append(out.Unknown, key+"/memory/")
			continue
		}
		claimed = append(claimed, claim{key: key, dir: first.dir})
		t.memory[key] = first.folder
		for _, f := range first.files {
			out.Files = append(out.Files, reconcile.File{Path: f.Path, Disk: f.Disk, Content: f.Content})
		}
	}
	t.scanned = true
	return out, nil
}

// reachable refuses a profile, or a profile's projects folder, that is there
// but cannot be reached. A ~/.claude-<name> folder is checked whether or not
// it is a profile: one that cannot be reached cannot be told not to be. So
// are the files that make a folder a profile, settings.json and .claude.json:
// found by the second independent review, a settings.json that is a link to
// a drive not mounted made its profile drop out, and its memory look deleted.
func reachable(home string, profiles []claudestate.Profile) error {
	entries, err := os.ReadDir(home)
	if err != nil {
		return fmt.Errorf("station: %w", err)
	}
	there := func(path string) error {
		_, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil {
			_, err = os.Stat(path)
		}
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrOutOfReach, path, err)
		}
		return nil
	}
	for _, e := range entries {
		name := e.Name()
		if name != ".claude" && !strings.HasPrefix(name, ".claude-") {
			continue
		}
		dir := filepath.Join(home, name)
		info, err := os.Stat(dir)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrOutOfReach, dir, err)
		}
		if !info.IsDir() {
			continue
		}
		for _, marker := range []string{"settings.json", ".claude.json"} {
			if err := there(filepath.Join(dir, marker)); err != nil {
				return err
			}
		}
	}
	for _, p := range profiles {
		if p.ProjectsDir != "" {
			continue
		}
		projects := filepath.Join(p.ConfigDir, "projects")
		_, err := os.Lstat(projects)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			if _, err = os.Stat(projects); err == nil {
				err = errors.New("it came within reach while it was read; the next cycle reads it")
			}
		}
		return fmt.Errorf("%w: %s: %w", ErrOutOfReach, projects, err)
	}
	return nil
}

// Locate returns where path is on this machine: in the folder that holds the
// project's memory; for a project with no memory yet, beside the project's
// folder, in the profile that uses it; for a project new here, in the default
// profile's folder.
//
// Found by the independent review: memory of a project that had no memory
// yet went to the default profile's folder, where the profile using the
// project never looks.
func (t *memoryTree) Locate(path string) (string, error) {
	key, _, err := memory.ParsePath(path)
	if err != nil {
		return "", err
	}
	if !t.scanned {
		return "", errors.New("station: the memory tree is located before it is scanned")
	}
	if folder, ok := t.memory[key]; ok {
		return memory.Locate(folder, path)
	}
	switch holders := t.projects[key]; {
	case len(holders) == 1:
		return memory.Locate(holders[0], path)
	case slices.Contains(holders, t.fallback):
		return memory.Locate(t.fallback, path)
	case len(holders) > 1:
		return "", fmt.Errorf("%s is a project in more than one projects folder (%s), and which profile's memory this is cannot be told", key, strings.Join(holders, ", "))
	}
	return memory.Locate(t.fallback, path)
}
