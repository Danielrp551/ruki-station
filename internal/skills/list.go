// Package skills keeps the skills folder of a machine, which its Claude Code
// profiles read, and the config group alike (design 46): a skill, with all
// that travels of it, is one zip in the group's root, so that the group and
// the owner decide of the same thing.
package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Main is the file that makes a folder a skill, at its top.
const Main = "SKILL.md"

// File is a file of a skill that travels.
type File struct {
	// Path is below the skill's folder, with "/".
	Path string `json:"path"`
	// Hash is the SHA-256 of what it holds, in hex.
	Hash string `json:"hash"`
	// Zone is the Mark of the Web that it has, 0 for none. It travels, and
	// two files that differ by it alone are alike.
	Zone int `json:"zone,omitempty"`
}

// List are the files of a skill that travel, by path, none twice by its fold.
type List []File

// NewList returns files as a list, or an error when two are one file to some
// machine.
func NewList(files []File) (List, error) {
	l := slices.Clone(List(files))
	slices.SortFunc(l, func(a, b File) int {
		if n := strings.Compare(workspace.Fold(a.Path), workspace.Fold(b.Path)); n != 0 {
			return n
		}
		return strings.Compare(a.Path, b.Path)
	})
	for i := 1; i < len(l); i++ {
		if workspace.Fold(l[i-1].Path) == workspace.Fold(l[i].Path) {
			return nil, fmt.Errorf("skills: %q and %q are one file to some machine", l[i-1].Path, l[i].Path)
		}
	}
	return l, nil
}

// Sum names what the list says: the same for two lists of the same files
// holding the same, "" for an empty one. A name that differs by its case
// alone is the same, as it is to Windows.
func (l List) Sum() string {
	if len(l) == 0 {
		return ""
	}
	h := sha256.New()
	for _, f := range l {
		fmt.Fprintf(h, "%q %s\n", workspace.Fold(f.Path), f.Hash)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// byFold are the files of the list by the fold of their paths.
func (l List) byFold() map[string]File {
	out := make(map[string]File, len(l))
	for _, f := range l {
		out[workspace.Fold(f.Path)] = f
	}
	return out
}

// HasMain tells whether the list has what makes it a skill.
func (l List) HasMain() bool {
	return slices.ContainsFunc(l, func(f File) bool { return isMain(f.Path) })
}

func isMain(path string) bool { return workspace.Fold(path) == workspace.Fold(Main) }
