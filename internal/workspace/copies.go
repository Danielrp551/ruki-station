package workspace

import (
	"path"
	"regexp"
	"strings"
)

// Conflict copies (design, step 10, decision 6 and revision item 8): when
// two machines changed a file apart and the changes cannot be merged, the
// content that loses goes beside the file as a copy, named from the file
// and the copy's content, so every machine names it alike.

// copyTag starts a conflict copy's suffix; eight lower hex characters of
// its content's name follow (conflictRoom in all).
const copyTag = ".conflict-"

// copyMark finds a conflict copy's suffix in a name: before the extension,
// or at its end.
var copyMark = regexp.MustCompile(`\.conflict-[0-9a-f]{8}(\.|$)`)

// CopyName returns the path of the conflict copy of p that holds the
// content named content (lower hex, at least eight characters): the suffix
// goes before the name's extension, the extension last so the copy opens as
// its type, or at the end of a name with none, or of a dotfile with no
// other dot (.gitignore).
func CopyName(p, content string) string {
	dir, name := path.Split(p)
	tag := copyTag + content[:8]
	i := strings.LastIndexByte(name, '.')
	if i <= 0 {
		return dir + name + tag
	}
	return dir + name[:i] + tag + name[i:]
}

// CopyOf returns the path p names a conflict copy of, if its name holds a
// copy's suffix: the name with its last suffix taken out, the one CopyName
// put last, so a copy of a copy names the copy it was made from (found by
// the independent review of step 10a: the first suffix was taken out, and a
// copy of a copy named another copy).
func CopyOf(p string) (string, bool) {
	dir, name := path.Split(p)
	for limit := len(name); ; {
		start := strings.LastIndex(name[:limit], copyTag)
		if start < 0 {
			return "", false
		}
		// Two suffixes share the dot between them, which a regular
		// expression's matches cannot: each is told here alone.
		end := start + len(copyTag) + 8
		if copyMark.MatchString(name[start:min(end+1, len(name))]) {
			return dir + name[:start] + name[end:], true
		}
		limit = start
	}
}

// copyRoom is how much more than the limits a name, and the path it is in,
// may hold for the copy's suffix one of its names carries: room step 2
// kept below MaxPath and maxComponent for it.
func copyRoom(name string) int {
	if copyMark.MatchString(name) {
		return conflictRoom
	}
	return 0
}
