// Package plugins reads what Claude Code's records of a profile say of its
// plugins: what is installed, at which version, and which marketplaces it has
// fetched. It reads the profile's plugins folder, and never writes there.
//
// The records are Claude Code's own and are not documented. Their shape is
// checked, and one that is another, or a file that does not read, is an error
// and not a profile with no plugins: what is told from them (design 38) is
// told from nothing then.
package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/render"
)

// UserScope is the scope of what is installed for every project.
const UserScope = "user"

// Install is one record of a plugin.
type Install struct {
	Scope string `json:"scope"`
	// Project is the folder it is for, at another scope.
	Project string `json:"projectPath,omitempty"`
	// Version is the one Claude Code computed, and Commit its source's, when
	// the record has it.
	Version string `json:"version,omitempty"`
	Commit  string `json:"gitCommitSha,omitempty"`
	// At is when it was installed, as written: another each time that it is.
	At string `json:"installedAt,omitempty"`
	// Path is the folder of its files.
	Path string `json:"installPath,omitempty"`
	// Auto is set on one that came because another needs it.
	Auto bool `json:"auto,omitempty"`
}

// Records are a profile's.
type Records struct {
	// Installed are the records by the plugin's id, one for each scope and
	// project.
	Installed map[string][]Install
	// Known are the marketplaces fetched, by name, each with its source as
	// written.
	Known map[string]json.RawMessage
	// Copies are the folders, or files, of the copies of those, as written,
	// and copies the folder that Claude Code keeps them in.
	Copies map[string]string
	copies string
	// Aside names the records that Claude Code put aside, as it could not read
	// them, and made again: what was in them is gone.
	Aside []string
	// Left is when it marked the files of a plugin that has no record as
	// nobody's, by the plugin's id.
	Left map[string]time.Time
}

// User is the record of a plugin for every project, if it has one.
func (r Records) User(id string) (Install, bool) {
	for _, i := range r.Installed[id] {
		if i.Scope == UserScope {
			return i, true
		}
	}
	return Install{}, false
}

// ErrRecords reports records that do not read, or are not of the shape this
// knows. ErrNoMarkets is that of the marketplaces empty, with which Claude
// Code loads no plugin and says nothing: moved aside, it makes it again from
// the settings.
var (
	ErrRecords   = errors.New("plugins: the records do not read")
	ErrNoMarkets = fmt.Errorf("%w: known_marketplaces.json is empty", ErrRecords)
)

// format is the records' that this reads, and most how many bytes of a file.
const (
	format = 2
	most   = 8 << 20
)

// Read reads the records of the profile whose folder is dir. A file that is
// not there is one with nothing in it.
func Read(dir string) (Records, error) {
	out := Records{Installed: map[string][]Install{}, Known: map[string]json.RawMessage{}, Copies: map[string]string{}}
	dir = filepath.Join(dir, "plugins")
	out.copies = filepath.Join(dir, "marketplaces")
	installed, err := installedIn(dir)
	if err != nil {
		return Records{}, err
	}
	if installed != nil {
		out.Installed = installed
	}
	var known map[string]struct {
		Source json.RawMessage `json:"source"`
		Copy   string          `json:"installLocation"`
	}
	switch data, err := read(dir, "known_marketplaces.json"); {
	case err != nil:
		return Records{}, err
	case data == nil:
	case json.Unmarshal(data, &known) != nil:
		return Records{}, fmt.Errorf("%w: known_marketplaces.json is not of the shape this knows", ErrRecords)
	}
	for name, m := range known {
		out.Known[name], out.Copies[name] = m.Source, m.Copy
	}
	files, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Records{}, fmt.Errorf("%w: %w", ErrRecords, err)
	}
	for _, f := range files {
		if strings.HasPrefix(f.Name(), "installed_plugins.unreadable.") {
			out.Aside = append(out.Aside, f.Name())
		}
	}
	out.Left = out.left(filepath.Join(dir, "cache"))
	return out, nil
}

// installedIn reads the records of a plugins folder, nil when it has no file of
// them.
func installedIn(dir string) (map[string][]Install, error) {
	var installed struct {
		Version int                  `json:"version"`
		Plugins map[string][]Install `json:"plugins"`
	}
	switch data, err := read(dir, "installed_plugins.json"); {
	case err != nil:
		return nil, err
	case data == nil:
		return nil, nil //nolint:nilnil // none, which is not the same as an empty one
	case json.Unmarshal(data, &installed) != nil:
		return nil, fmt.Errorf("%w: installed_plugins.json is not of the shape this knows", ErrRecords)
	case installed.Version != format:
		return nil, fmt.Errorf("%w: installed_plugins.json is of format %d, not %d", ErrRecords, installed.Version, format)
	case installed.Plugins != nil:
		return installed.Plugins, nil
	}
	return map[string][]Install{}, nil
}

// Recorded are the records for every project of the profile whose folder is
// dir, by the plugin's id, and nothing else of what Read does: it is read many
// times while a call runs. It is nil when there is no file of them.
func Recorded(dir string) (map[string]Install, error) {
	installed, err := installedIn(filepath.Join(dir, "plugins"))
	if err != nil || installed == nil {
		return nil, err
	}
	return Records{Installed: installed}.ForAll(), nil
}

// ForAll are the records for every project, by the plugin's id.
func (r Records) ForAll() map[string]Install {
	out := map[string]Install{}
	for id := range r.Installed {
		if i, ok := r.User(id); ok {
			out[id] = i
		}
	}
	return out
}

// left reads when the files of each plugin with no record were marked, from
// the folder that holds them by marketplace, plugin and version. What does not
// read is no mark.
func (r Records) left(cache string) map[string]time.Time {
	out := map[string]time.Time{}
	below := func(dir string) (names []string) {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.IsDir() {
				names = append(names, e.Name())
			}
		}
		return names
	}
	for _, market := range below(cache) {
		for _, name := range below(filepath.Join(cache, market)) {
			id := name + "@" + market
			if len(r.Installed[id]) > 0 {
				continue
			}
			for _, version := range below(filepath.Join(cache, market, name)) {
				if at, ok := marked(filepath.Join(cache, market, name, version, ".orphaned_at")); ok && at.After(out[id]) {
					out[id] = at
				}
			}
		}
	}
	return out
}

// marked reads one mark: the time in it, in milliseconds, or the file's own.
func marked(path string) (time.Time, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return time.Time{}, false
	}
	data, err := atomicfile.ReadFileLimit(path, 64)
	if ms, bad := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil && bad == nil {
		return time.UnixMilli(ms), true
	}
	return info.ModTime(), true
}

// read reads one of the files, nil when it is not there.
func read(dir, name string) ([]byte, error) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(dir, name), most)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("%w: %s: %w", ErrRecords, name, err)
	case len(bytes.Trim(data, "\x00 \t\r\n")) > 0:
		return data, nil
	case name == "known_marketplaces.json":
		return nil, ErrNoMarkets
	}
	return nil, fmt.Errorf("%w: %s is empty, or all zero bytes", ErrRecords, name)
}

// ForLook is what a look is given of the records (render.Input.Plugins);
// workspace is the folder that is the same on every machine, "" for none.
func (r Records) ForLook(workspace string) *render.Plugins {
	p := &render.Plugins{Installed: map[string]string{}, Known: map[string]bool{}, Aside: r.Aside, Left: r.Left,
		Folder: func(path string) render.Folder { return Place(path, workspace) }}
	for id := range r.Installed {
		if i, ok := r.User(id); ok {
			p.Installed[id] = "at " + i.At // one with no date is there still
		}
	}
	for name := range r.Known {
		p.Known[name] = true
	}
	return p
}

// Place tells where the folder, or the file, at path is, that a marketplace
// is taken from. A path of the network, of a device, or that is no whole path,
// is never used: Claude Code would open it as the owner, for whoever declared
// it.
func Place(path, workspace string) render.Folder {
	clean := filepath.Clean(path)
	volume := filepath.VolumeName(clean)
	below := strings.TrimLeft(clean[len(volume):], `\/`)
	if !filepath.IsAbs(clean) || strings.HasPrefix(filepath.ToSlash(path), "//") || len(volume) > 2 ||
		below != "" && !filepath.IsLocal(below) || far(volume) { // not local: a device's name in it
		return render.Never
	}
	if _, err := os.Stat(clean); err != nil {
		return render.Missing
	}
	if workspace == "" {
		return render.Here
	}
	rel, err := filepath.Rel(workspace, clean)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return render.Here
	}
	return render.Everywhere
}
