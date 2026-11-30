// Package memory is what Claude Code's auto memory is to synchronization:
// which files are memory, the rules its frontmatter merges by, and the
// guards a file must pass before it is published.
//
// A memory file is known on every machine by its path,
// "<project key>/memory/<name>". Project keys are the same on every machine
// because project paths are, so the path needs no rewriting; each machine
// finds the folder the key names on its own disk, links followed.
package memory

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Danielrp551/ruki-station/internal/merge"
)

// Rules returns how memory frontmatter merges. Claude Code stamps every
// write with the time, metadata.modified, and the session that made it,
// metadata.originSessionId (found in 1,056 and 1,182 of 1,364 files on the
// machine measured): the later write's time wins, and its session with it.
// Merged as any other field, the two would conflict whenever both machines
// wrote a file.
func Rules() merge.FrontmatterRules {
	return merge.FrontmatterRules{
		Latest:  []string{"metadata.modified"},
		Follows: map[string]string{"metadata.originSessionId": "metadata.modified"},
	}
}

// folder is the folder below a project key that holds its memory.
const folder = "memory"

// maxName is the longest file name NTFS, APFS and ext4 all store.
const maxName = 255

var (
	projectKey = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	// Device names Windows reserves, also with an extension and in any case.
	reservedDevice = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9¹²³]|lpt[0-9¹²³]|conin\$|conout\$)$`)
)

// ErrPath reports a path that is not a memory file's.
var ErrPath = errors.New("memory: not the path of a memory file")

// Path returns the path every machine knows a memory file by.
func Path(key, name string) string { return key + "/" + folder + "/" + name }

// ParsePath returns the project key and file name of a memory path. Paths
// arrive in other machines' records, so it refuses any that could name a
// file outside that project's memory folder, or one that some system cannot
// store: a name with a separator or "..", a colon (on NTFS it would write a
// hidden stream of another file), a character Windows forbids or a control
// character, a trailing dot or space, a device name, or text that is not
// UTF-8. Names otherwise may hold any letter, in any case, as real ones do.
func ParsePath(path string) (key, name string, err error) {
	parts := strings.Split(path, "/")
	if len(parts) != 3 || parts[1] != folder {
		return "", "", fmt.Errorf("%w: %q is not <project key>/memory/<name>", ErrPath, path)
	}
	key, name = parts[0], parts[2]
	if !IsKey(key) {
		return "", "", fmt.Errorf("%w: %q is not a project key", ErrPath, key)
	}
	if problem := nameProblem(name); problem != "" {
		return "", "", fmt.Errorf("%w: %q %s", ErrPath, name, problem)
	}
	return key, name, nil
}

// IsKey tells whether name is a project key, the name of a project's folder
// as ParsePath takes it.
func IsKey(name string) bool {
	return len(name) <= maxName && projectKey.MatchString(name) && !reservedDevice.MatchString(name)
}

func nameProblem(name string) string {
	stem, _, _ := strings.Cut(name, ".")
	switch {
	case name == "", name == ".", name == "..":
		return "is not a file name"
	case len(name) > maxName:
		return fmt.Sprintf("is longer than %d bytes", maxName)
	case !utf8.ValidString(name):
		return "is not UTF-8"
	case strings.HasPrefix(name, "."):
		return "is hidden, and Claude Code does not keep memory in hidden files"
	case strings.ContainsAny(name, `/\:*?"<>|`):
		return `holds a character some system forbids in a file name (/ \ : * ? " < > |)`
	case strings.IndexFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0:
		return "holds a control character"
	case strings.HasSuffix(name, ".") || strings.HasSuffix(name, " "):
		return "ends with a dot or a space, which Windows drops"
	case reservedDevice.MatchString(strings.TrimRight(stem, " ")):
		return "is a device name Windows reserves"
	}
	return ""
}
