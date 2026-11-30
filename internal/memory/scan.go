package memory

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/link"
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
	// Path is the memory path the skipped thing would have, or the folder
	// "<key>/memory/" when a whole memory folder is skipped; "" when it has
	// none, as a folder inside memory or a name outside the rule.
	Path string
	// Unknown says that what is at Path here could not be told: a file that
	// would not open, a memory folder behind a link that leads nowhere. It is
	// not absent, and must not be taken for deleted.
	Unknown bool
}

// Scan reads every memory file below projects, Claude Code's projects
// folder, sorted by path, and says what it left out.
//
// A memory folder may be a link, as one shared between profiles is; it is
// followed. Two project keys whose memory is the same folder are synchronized
// once, as the first key: copying one folder under two names would make
// every change to it two changes, and the second key's folder is reported as
// unknown, so nothing is written into it under its own name.
//
// What could not be read is reported as unknown, never left out silently:
// left out, it would look deleted, and the deletion would reach every other
// machine. That holds for a project's folder too, which may be a link.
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
		project := filepath.Join(projects, key)
		dir := filepath.Join(project, folder)
		whole := key + "/" + folder + "/"
		// Found by the independent review: a project's folder that is a link
		// leading nowhere hid its memory folder, which looked absent, and its
		// files deleted. A project's folder that cannot be reached is unknown.
		switch info, err := os.Stat(project); {
		case err != nil && IsKey(key):
			skipped = append(skipped, Skipped{Disk: project, Reason: "the project's folder cannot be reached: " + err.Error(), Path: whole, Unknown: true})
			continue
		case err != nil || !info.IsDir():
			continue
		}
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			reason := "it is not a folder"
			if err != nil {
				reason = "it cannot be reached: " + err.Error()
			}
			skipped = append(skipped, Skipped{Disk: dir, Reason: reason, Path: whole, Unknown: true})
			continue
		}
		if !IsKey(key) {
			skipped = append(skipped, Skipped{Disk: dir, Reason: "the project folder's name is not a project key"})
			continue
		}
		real, err := claudestate.RealPath(dir)
		if err != nil {
			real = dir
		}
		if first, ok := claimed[real]; ok {
			skipped = append(skipped, Skipped{Disk: dir, Reason: "it is the same folder as the memory of " + first + ", synchronized as that", Path: whole, Unknown: true})
			continue
		}
		claimed[real] = key
		entries, err := os.ReadDir(dir)
		if err != nil {
			skipped = append(skipped, Skipped{Disk: dir, Reason: err.Error(), Path: whole, Unknown: true})
			continue
		}
		for _, e := range entries {
			disk := filepath.Join(dir, e.Name())
			path := Path(key, e.Name())
			switch {
			case strings.HasPrefix(e.Name(), "."):
				continue
			case e.IsDir():
				skipped = append(skipped, Skipped{Disk: disk, Reason: "Claude Code keeps no memory in folders inside memory"})
				continue
			}
			if _, _, err := ParsePath(path); err != nil {
				skipped = append(skipped, Skipped{Disk: disk, Reason: err.Error()})
				continue
			}
			if !readable(e.Type(), disk) {
				skipped = append(skipped, Skipped{Disk: disk, Reason: "it is not a regular file", Path: path, Unknown: true})
				continue
			}
			content, err := atomicfile.ReadFile(disk)
			if err != nil {
				skipped = append(skipped, Skipped{Disk: disk, Reason: err.Error(), Path: path, Unknown: true})
				continue
			}
			files = append(files, File{Path: path, Disk: disk, Content: content})
		}
	}
	return files, skipped, nil
}

// Projects returns the project keys below projects whose folder is there and
// can be reached, with memory or without. A project's memory belongs beside
// its folder, in the profile that uses it.
func Projects(projects string) ([]string, error) {
	entries, err := os.ReadDir(projects)
	if err != nil {
		return nil, fmt.Errorf("memory: %w", err)
	}
	var keys []string
	for _, e := range entries {
		if !IsKey(e.Name()) {
			continue
		}
		if info, err := os.Stat(filepath.Join(projects, e.Name())); err == nil && info.IsDir() {
			keys = append(keys, e.Name())
		}
	}
	return keys, nil
}

// readable tells whether a file of this type is read as memory: a regular
// file, or one Windows reports as irregular because a reparse point other
// than a link is on it, as on the files cloud-sync clients keep.
func readable(t fs.FileMode, path string) bool {
	switch t {
	case 0:
		return true
	case fs.ModeIrregular:
		_, isLink := link.Target(path)
		return !isLink
	}
	return false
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
