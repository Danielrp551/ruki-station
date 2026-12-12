package aiconfig

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The config root's layout (design 28, "The config group's root"; R4, R8,
// R11): what adoption publishes, each declaration in normal form.
//
//	shared/settings.json                      the shared layer
//	global/files/<rel>                        the default profile's CLAUDE.md and rules/
//	profiles/<id>/profile.json                folder, default, shared, links, launcher
//	profiles/<id>/settings.json, local.json   the profile's layers
//	profiles/<id>/mcp.json                    its user-scope servers
//	profiles/<id>/launch-env.json             {"VAR": "where it was"}, no value
//	profiles/<id>/files/<rel>                 its files carried as files
//	machines/<machine>/<id>/settings.json, local.json   this machine's keys
//	machines/<machine>/profiles.json          {"<id>": "<folder>"}
//	skills/locked.json, skills/clones.json    the skills to reinstall
//
// Not published: warnings, the blocking list, the candidates, the skills
// made by hand (R11: they live under C:\src, which the workspace carries).

// ProfileID is the id of the profile in folder, as the layout names it: the
// folder without its leading dot and "claude-", lower case; "default" for
// .claude. "" for a folder that gives none: an id is letters, digits, '-',
// '_' and '.', and begins with a letter or a digit, so that it names one
// folder of the layout on every system.
func ProfileID(folder string) string {
	if folder == ".claude" {
		return "default"
	}
	rest, ok := strings.CutPrefix(folder, ".claude-")
	if !ok || rest == "" {
		return ""
	}
	id := strings.ToLower(rest)
	for i, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case i > 0 && (r == '-' || r == '_' || r == '.'):
		default:
			return ""
		}
	}
	return id
}

// Promotable tells whether key may be moved into the shared layer: adoption
// never proposes there what would widen what a profile may do, nor what
// names a program a profile runs (design 28, R4).
func Promotable(key string) bool { return !neverShared[key] }

// Layout returns d's layout as the paths below the config root, with "/",
// and their bytes; home is where the profiles' folders are, read for the
// files carried as files, and machine this machine's id, whose layers it
// writes. machineOnly writes this machine's layers alone (design 28,
// "Publishing adoption"); profile, when set, the layout of that one profile
// and this machine's layers for it (R5). machines/<machine>/profiles.json
// names the profiles laid out, every one or that one.
//
// Blocking gets what the layout cannot publish as it is (R8), and the path
// is left out: profile ids that are not one to one; a layer the
// declaration's shapes refuse; a carried file too large; and every path the
// config cycle's own scan would hold, by its name, its folder or its
// content.
func Layout(d *Declarations, home, machine string, machineOnly bool, profile string) (map[string][]byte, error) {
	out := map[string][]byte{}
	put := func(rel string, v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if string(raw) == "null" {
			raw = []byte("{}")
		}
		// A live setting named as the group's own record would be read as
		// one: the cycle would hold the file for good.
		var top map[string]json.RawMessage
		if json.Unmarshal(raw, &top) == nil {
			if _, ok := top[decl.Reserved]; ok {
				d.Blocking = append(d.Blocking, fmt.Sprintf("%s holds a setting named %s, the config group's own: rename it in its profile", rel, decl.Reserved))
				return nil
			}
		}
		// A value the declaration's shapes refuse (a rule list that is no
		// list of strings) is the person's to mend: it blocks, said.
		n, err := decl.Normal(rel, raw)
		if err != nil {
			d.Blocking = append(d.Blocking, fmt.Sprintf("%s is no declaration as adopted: %v", rel, err))
			return nil
		}
		out[rel] = n
		return nil
	}
	carry := func(rel, from string) error {
		if info, err := os.Stat(from); err == nil && info.Size() > maxFile {
			d.Blocking = append(d.Blocking, fmt.Sprintf("%s is %d bytes, more than a carried file may be (%d): move it out of its profile", from, info.Size(), maxFile))
			return nil
		}
		data, err := readLimited(from, maxFile)
		if err != nil {
			return fmt.Errorf("aiconfig: %s: %w", from, err)
		}
		out[rel] = data
		return nil
	}
	ids := map[string]string{}
	byID := map[string][]string{}
	for _, p := range d.Profiles {
		id := ProfileID(p.Folder)
		ids[p.Folder] = id
		byID[id] = append(byID[id], p.Folder)
	}
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		switch folders := byID[id]; {
		case id == "":
			d.Blocking = append(d.Blocking, fmt.Sprintf("profiles %s give no id: rename the folder as .claude-<name>, of letters, digits and '-'", strings.Join(folders, ", ")))
		case len(folders) > 1:
			d.Blocking = append(d.Blocking, fmt.Sprintf("profiles %s give one id, %s: rename all but one", strings.Join(folders, ", "), id))
		}
	}
	if profile != "" && len(byID[profile]) == 0 {
		return nil, fmt.Errorf("aiconfig: no profile of this machine has the id %s", profile)
	}
	whole := !machineOnly && profile == ""
	if whole {
		if err := put("shared/settings.json", d.Shared); err != nil {
			return nil, err
		}
		if err := put("skills/locked.json", d.Skills.Locked); err != nil {
			return nil, err
		}
		if err := put("skills/clones.json", d.Skills.Clones); err != nil {
			return nil, err
		}
		for _, p := range d.Profiles {
			if p.Default {
				for _, f := range d.Global {
					if err := carry("global/files/"+f.Path, filepath.Join(home, p.Folder, filepath.FromSlash(f.Path))); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	enabled := map[string]string{}
	for _, p := range d.Profiles {
		id := ids[p.Folder]
		if id == "" || len(byID[id]) > 1 || (profile != "" && id != profile) {
			continue
		}
		enabled[id] = p.Folder
		mine := "machines/" + machine + "/" + id + "/"
		if err := put(mine+"settings.json", p.Machine); err != nil {
			return nil, err
		}
		if err := put(mine+"local.json", p.LocalMachine); err != nil {
			return nil, err
		}
		if machineOnly {
			continue
		}
		base := "profiles/" + id + "/"
		if err := put(base+"profile.json", map[string]any{"folder": p.Folder, "default": p.Default, "shared": p.Shared,
			"links": p.Links, "launcher": p.Launcher}); err != nil {
			return nil, err
		}
		env := map[string]string{}
		for _, s := range p.Secrets {
			env[s.Var] = s.Where
		}
		for rel, v := range map[string]any{"settings.json": p.Settings, "local.json": p.Local, "mcp.json": p.MCP, "launch-env.json": env} {
			if err := put(base+rel, v); err != nil {
				return nil, err
			}
		}
		for _, f := range p.Files {
			if err := carry(base+"files/"+f.Path, filepath.Join(home, p.Folder, filepath.FromSlash(f.Path))); err != nil {
				return nil, err
			}
		}
	}
	if err := put("machines/"+machine+"/profiles.json", enabled); err != nil {
		return nil, err
	}
	if err := held(d, out); err != nil {
		return nil, err
	}
	return out, nil
}

// Held judges out as Layout does (R8): it takes out of out every path the
// config cycle's scan would hold, and returns why each is held. A profile
// made by config profiles --create is declared through it, as adoption's
// are (design 35, E17).
func Held(out map[string][]byte) ([]string, error) {
	var d Declarations
	err := held(&d, out)
	return d.Blocking, err
}

// held judges out as the config cycle's scan would: written into a folder of
// its own and scanned there, every path the scan would not keep (by its
// name, its folder's markers or ignore files, or as a credential by its
// content) is added to d's Blocking and taken out of out, so that nothing
// the cycle would hold is published, nor copied (R8; found by the
// independent review of step 14c4: names alone let a folder with a
// .gitignore of "*" through, its files never sent).
func held(d *Declarations, out map[string][]byte) error {
	tmp, err := os.MkdirTemp("", "ruki-layout-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	for rel, data := range out {
		path := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return err
		}
	}
	scan, err := workspace.Scanner{Root: tmp, MaxSize: 64 << 20}.Scan(context.Background(), workspace.Scan{})
	if err != nil {
		return err
	}
	kept := map[string]bool{}
	for _, f := range scan.Files {
		kept[f.Path] = true
	}
	for _, rel := range slices.Sorted(maps.Keys(out)) {
		if kept[rel] {
			continue
		}
		why := "the config cycle would hold it"
		for _, h := range scan.Held {
			if h.Path == rel || strings.HasPrefix(rel, h.Path+"/") {
				why = fmt.Sprintf("the config cycle would hold it (%s: %v)", h.Path, h.Why)
				break
			}
		}
		d.Blocking = append(d.Blocking, fmt.Sprintf("%s: %s; rename or remove it in its profile", rel, why))
		delete(out, rel)
	}
	return nil
}
