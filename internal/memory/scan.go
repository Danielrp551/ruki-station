package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/claudestate"
)

// File is one memory file on this machine.
type File struct {
	// Path is how every machine knows the file.
	Path string
	// Disk is where the file is on this machine.
	Disk    string
	Content []byte
}

// Skipped is something in or around a memory folder that is not
// synchronized, and why.
type Skipped struct {
	Disk   string
	Reason string
}

// Scan reads every memory file below projects, Claude Code's projects
// folder, sorted by path, and says what it left out.
//
// A memory folder may be a link, as one shared between profiles is; it is
// followed. Two project keys whose memory is the same folder are synchronized
// once, as the first key: copying one folder under two names would make
// every change to it two changes.
func Scan(projects string) ([]File, []Skipped, error) {
	keys, err := os.ReadDir(projects)
	if err != nil {
		return nil, nil, fmt.Errorf("memory: %w", err)
	}
	claimed := map[string]string{}
	var files []File
	var skipped []Skipped
	for _, k := range keys {
		key := k.Name()
		dir := filepath.Join(projects, key, folder)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		if !projectKey.MatchString(key) {
			skipped = append(skipped, Skipped{dir, "the project folder's name is not a project key"})
			continue
		}
		real, err := claudestate.RealPath(dir)
		if err != nil {
			real = dir
		}
		if first, ok := claimed[real]; ok {
			skipped = append(skipped, Skipped{dir, "it is the same folder as the memory of " + first + ", synchronized as that"})
			continue
		}
		claimed[real] = key
		entries, err := os.ReadDir(dir)
		if err != nil {
			skipped = append(skipped, Skipped{dir, err.Error()})
			continue
		}
		for _, e := range entries {
			disk := filepath.Join(dir, e.Name())
			switch {
			case strings.HasPrefix(e.Name(), "."):
				continue
			case e.IsDir():
				skipped = append(skipped, Skipped{disk, "Claude Code keeps no memory in folders inside memory"})
				continue
			case !e.Type().IsRegular():
				skipped = append(skipped, Skipped{disk, "it is not a regular file"})
				continue
			}
			path := Path(key, e.Name())
			if _, _, err := ParsePath(path); err != nil {
				skipped = append(skipped, Skipped{disk, err.Error()})
				continue
			}
			content, err := atomicfile.ReadFile(disk)
			if err != nil {
				skipped = append(skipped, Skipped{disk, err.Error()})
				continue
			}
			files = append(files, File{Path: path, Disk: disk, Content: content})
		}
	}
	return files, skipped, nil
}

// Locate returns where the memory file known as path is on this machine,
// whether or not it exists yet.
func Locate(projects, path string) (string, error) {
	key, name, err := ParsePath(path)
	if err != nil {
		return "", err
	}
	return filepath.Join(projects, key, folder, name), nil
}
