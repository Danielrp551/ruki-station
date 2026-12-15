package skills

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// The skills CLI's lock (design 50, D14g-6, and 51, 10): the CLI takes any
// error of reading it for an empty lock and writes that back whole, so Ruki
// reads it whole or not at all, and writes two values of one entry in its
// bytes, the rest byte for byte, only when nobody is at it.

// ErrCLIBusy reports a lock that is not to be written now.
var ErrCLIBusy = errors.New("skills: the skills CLI's lock is not to be written now")

// CLILockPath is where the skills CLI keeps its lock, by its own rule.
func CLILockPath(home string) string {
	if xdg := os.Getenv("XDG_STATE_HOME"); xdg != "" {
		return filepath.Join(xdg, "skills", ".skill-lock.json")
	}
	return filepath.Join(home, ".agents", ".skill-lock.json")
}

// cliEntry is what Ruki reads of an entry of the lock.
type cliEntry struct {
	Source          string `json:"source"`
	SourceType      string `json:"sourceType"`
	Ref             string `json:"ref"`
	SkillPath       string `json:"skillPath"`
	SkillFolderHash string `json:"skillFolderHash"`
}

const cliLockFormat = 3

// readCLILock reads the lock's entries, by skill.
func readCLILock(path string) (map[string]cliEntry, error) {
	data, err := atomicfile.ReadFileLimit(path, 16<<20)
	if err != nil {
		return nil, fmt.Errorf("skills: %w", err)
	}
	var lock struct {
		Version int                 `json:"version"`
		Skills  map[string]cliEntry `json:"skills"`
	}
	if bytes.HasPrefix(data, []byte("\xef\xbb\xbf")) || json.Unmarshal(data, &lock) != nil || lock.Version != cliLockFormat || lock.Skills == nil {
		return nil, fmt.Errorf("%w: it is not of the form known", ErrCLIBusy)
	}
	return lock.Skills, nil
}

var (
	folderHash = regexp.MustCompile(`("skillFolderHash"\s*:\s*)"[0-9a-f]{40}"`)
	updatedAt  = regexp.MustCompile(`("updatedAt"\s*:\s*)"[^"\\]*"`)
)

// cliAtWork tells whether the skills CLI may be at work: one of its folders of
// a clone is younger than ten minutes.
func cliAtWork() bool {
	found, _ := filepath.Glob(filepath.Join(os.TempDir(), "skills-*"))
	for _, p := range found {
		if info, err := os.Stat(p); err == nil && time.Since(info.ModTime()) < 10*time.Minute {
			return true
		}
	}
	return false
}

// setCLILock writes in the lock at path that the skill name is at the tree
// hash, brought now.
func setCLILock(path, name, hash string, now time.Time) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	if time.Since(info.ModTime()) < time.Minute || cliAtWork() {
		return ErrCLIBusy
	}
	data, err := atomicfile.ReadFileLimit(path, 16<<20)
	if err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	if _, err := readCLILock(path); err != nil {
		return err
	}
	out, err := editCLILock(data, name, hash, now)
	if err != nil {
		return err
	}
	again, err := atomicfile.ReadFileLimit(path, 16<<20)
	if err != nil || !bytes.Equal(again, data) {
		return ErrCLIBusy // written meanwhile
	}
	if err := atomicfile.Replace(path, out); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	return nil
}

// editCLILock returns data, a lock, with the entry of name at hash and brought
// at now: the two values edited in its bytes, the rest as it was.
func editCLILock(data []byte, name, hash string, now time.Time) ([]byte, error) {
	if !validHash(hash) {
		return nil, fmt.Errorf("skills: %q is no tree", hash)
	}
	start, end, err := entryAt(data, name)
	if err != nil {
		return nil, err
	}
	entry := data[start:end]
	if len(folderHash.FindAllIndex(entry, -1)) != 1 || len(updatedAt.FindAllIndex(entry, -1)) != 1 {
		return nil, fmt.Errorf("%w: its entry of %s is not of the form known", ErrCLIBusy, SaidName(name))
	}
	entry = folderHash.ReplaceAll(entry, []byte(`${1}"`+hash+`"`))
	entry = updatedAt.ReplaceAll(entry, []byte(`${1}"`+now.UTC().Format("2006-01-02T15:04:05.000Z")+`"`))
	out := bytes.Join([][]byte{data[:start], entry, data[end:]}, nil)
	var check struct {
		Version int                        `json:"version"`
		Skills  map[string]json.RawMessage `json:"skills"`
	}
	if json.Unmarshal(out, &check) != nil || check.Version != cliLockFormat {
		return nil, fmt.Errorf("%w: it would not read", ErrCLIBusy)
	}
	return out, nil
}

// entryAt returns where the value of skills.name is in data.
func entryAt(data []byte, name string) (start, end int, err error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	bad := fmt.Errorf("%w: it is not of the form known", ErrCLIBusy)
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return 0, 0, bad
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return 0, 0, bad
		}
		if key != "skills" {
			var skip json.RawMessage
			if dec.Decode(&skip) != nil {
				return 0, 0, bad
			}
			continue
		}
		if t, err := dec.Token(); err != nil || t != json.Delim('{') {
			return 0, 0, bad
		}
		for dec.More() {
			k, err := dec.Token()
			if err != nil {
				return 0, 0, bad
			}
			var raw json.RawMessage
			if dec.Decode(&raw) != nil {
				return 0, 0, bad
			}
			if k == name {
				end := int(dec.InputOffset())
				return end - len(raw), end, nil
			}
		}
		return 0, 0, fmt.Errorf("%w: it has no entry of %s", ErrCLIBusy, SaidName(name))
	}
	return 0, 0, bad
}
