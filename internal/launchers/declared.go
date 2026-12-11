// Package launchers makes the launchers that start this machine's Claude
// Code profiles (design 33, step 14d): a copy of ruki-launch per profile,
// named for it, with its .launch beside it, all in one folder of their own,
// for the profiles the config group declares this machine enables. Preview
// reads and changes nothing; Apply does what a preview says, or refuses one
// that has a problem before changing anything.
package launchers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
)

// maxDecl is the most bytes read of a declaration.
const maxDecl = 1 << 20

// Profile is one profile this machine enables, as its config root declares
// it.
type Profile struct {
	ID string
	// Folder is its folder's name in the home: .claude, .claude-work.
	Folder  string
	Default bool
	// Launcher is its launcher's name, without .exe.
	Launcher string
	// Problem says why no launcher can be made for it as declared, "" when
	// one can.
	Problem string
}

// ErrNoProfiles reports a config root that declares no profile this machine
// enables.
var ErrNoProfiles = errors.New("launchers: the config root declares no profile for this machine")

// Declared reads the profiles the config root at root declares machine
// enables: machines/<machine>/profiles.json, and for each its
// profiles/<id>/profile.json. A unit they need that is in conflict, or a
// declaration that does not agree with another, is the profile's problem.
func Declared(root, machine string) ([]Profile, error) {
	rel := "machines/" + machine + "/profiles.json"
	enabled, conflicted, err := readDecl(root, rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s is not in the config root (config adopt --machine-only writes it)", ErrNoProfiles, rel)
	}
	if err != nil {
		return nil, err
	}
	ids := slices.Sorted(maps.Keys(enabled))
	for id := range conflicted {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	var out []Profile
	for _, id := range ids {
		p := Profile{ID: id}
		var folder string
		switch {
		case id != "default" && aiconfig.ProfileID(".claude-"+id) != id:
			// Checked before the id names a path (found by the independent
			// review of the second commit: "../.." read outside the root).
			p.Problem = fmt.Sprintf("%s names %q, which is no profile's id", rel, id)
		case conflicted[id]:
			p.Problem = rel + " holds its folder in conflict: config resolve settles it"
		case json.Unmarshal(enabled[id], &folder) != nil || folder == "":
			p.Problem = rel + " names no folder for it"
		default:
			p.Folder = folder
			p.Problem = readProfile(root, rel, &p)
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %s enables none", ErrNoProfiles, rel)
	}
	return out, nil
}

// readProfile reads p's profile.json into p, and says what keeps a launcher
// from being made for it, "" for nothing. enabledIn is the file that enables
// it, which names its folder too.
func readProfile(root, enabledIn string, p *Profile) string {
	rel := "profiles/" + p.ID + "/profile.json"
	members, conflicted, err := readDecl(root, rel)
	if errors.Is(err, fs.ErrNotExist) {
		return rel + " is not in the config root"
	}
	if err != nil {
		return err.Error()
	}
	for _, name := range []string{"folder", "default", "launcher"} {
		if conflicted[name] {
			return fmt.Sprintf("%s holds its %s in conflict: config resolve settles it", rel, name)
		}
	}
	var folder string
	if json.Unmarshal(members["folder"], &folder) != nil {
		return rel + " names no folder"
	}
	if raw, ok := members["default"]; ok && json.Unmarshal(raw, &p.Default) != nil {
		return rel + " says default as no true or false"
	}
	if json.Unmarshal(members["launcher"], &p.Launcher) != nil || p.Launcher == "" {
		return rel + " names no launcher"
	}
	switch {
	case folder != p.Folder:
		return fmt.Sprintf("%s names the folder %s, %s names %s", enabledIn, p.Folder, rel, folder)
	case aiconfig.ProfileID(folder) != p.ID:
		return fmt.Sprintf("its folder %s is not the folder of the id %s", folder, p.ID)
	case p.Default != (folder == ".claude"):
		return fmt.Sprintf("%s says default is %v for the folder %s", rel, p.Default, folder)
	}
	if err := checkName(p.Launcher); err != nil {
		return fmt.Sprintf("%s: the launcher's name %q %v", rel, p.Launcher, err)
	}
	return ""
}

// readDecl reads the declaration at rel, a path in the config root with
// forward slashes: its members agreed on, by name, and the names of those
// with a unit in conflict.
func readDecl(root, rel string) (map[string]json.RawMessage, map[string]bool, error) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(root, filepath.FromSlash(rel)), maxDecl)
	if err != nil {
		return nil, nil, err
	}
	// A person's edit may begin with a byte order mark, which the next
	// cycle drops (decl.Edited).
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	conflicts, err := decl.Conflicts(rel, data)
	if err != nil {
		// As a person may leave it, resolving a conflict by hand: the next
		// config cycle writes it as the group does.
		return nil, nil, fmt.Errorf("launchers: %s does not read as the config group writes it (%w): if a conflict in it was resolved by hand, the next config sync settles that; then preview again", rel, err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return nil, nil, fmt.Errorf("launchers: %s: %w", rel, err)
	}
	delete(members, decl.Reserved)
	conflicted := map[string]bool{}
	for _, c := range conflicts {
		name, _, _ := strings.Cut(strings.TrimPrefix(c.Pointer, "/"), "/")
		conflicted[strings.ReplaceAll(strings.ReplaceAll(name, "~1", "/"), "~0", "~")] = true
	}
	return members, conflicted, nil
}

var (
	// nameShape is a launcher's name: letters, digits, '-', '_' and '.',
	// beginning with a letter or a digit and not ending with a dot, which
	// Windows drops from a file's name.
	nameShape = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9_.-]{0,62}[A-Za-z0-9_-])?$`)
	// device are the names Windows keeps for devices, whatever follows a
	// dot.
	device = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\.|$)`)
)

// checkName refuses a launcher's name that is no file name of its own on
// Windows, or that could be read as another of this folder's files.
func checkName(name string) error {
	lower := strings.ToLower(name)
	switch {
	case !nameShape.MatchString(name):
		return errors.New("is not letters, digits, '-', '_' and '.', beginning with a letter or a digit")
	case device.MatchString(name):
		return errors.New("is a device's name on Windows")
	case strings.Contains(lower, ".exe") || strings.Contains(lower, ".launch"):
		return errors.New("holds .exe or .launch, which this folder's files end with")
	}
	return nil
}
