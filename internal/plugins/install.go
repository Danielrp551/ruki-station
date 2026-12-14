package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// Wanted is a plugin as a call apart is told of it: its id, and the member of
// its marketplace in the profile's settings, "" when they do not declare it.
type Wanted struct{ ID, Market string }

// Install installs a plugin at user scope in the profile whose folder is dir,
// from the copy of its marketplace that the profile has.
//
// It runs apart (design 43): Claude Code installs all that the settings it is
// run with have on and is missing, and turns on what each needs, though the
// owner turned that off. So it is given settings of the call's own, with this
// plugin and nothing more, over the plugins folder of the profile, whose own
// settings it never sees.
func (c Claude) Install(ctx context.Context, dir string, w Wanted) error {
	return c.apart(ctx, dir, w, map[string]bool{w.ID: true}, "install", "install", w.ID, "--scope", UserScope)
}

// Refresh fetches the marketplace of a plugin again, apart too: its copy in
// the profile whose folder is dir, and nothing else of it.
func (c Claude) Refresh(ctx context.Context, dir string, w Wanted) error {
	_, market, _ := strings.Cut(w.ID, "@")
	return c.apart(ctx, dir, w, map[string]bool{}, "marketplace update", "marketplace", "update", market)
}

// TakeOut takes out the record of the plugin id, apart, with its files marked
// as nobody's, as the uninstall of a person leaves them, and with its data
// kept. Nothing is on in its settings: it would be fetched first.
func (c Claude) TakeOut(ctx context.Context, dir, id string) error {
	return c.apart(ctx, dir, Wanted{ID: id}, map[string]bool{}, "uninstall", "uninstall", id, "--scope", UserScope, "--keep-data")
}

func (c Claude) apart(ctx context.Context, dir string, w Wanted, on map[string]bool, what string, args ...string) error {
	if !ID.MatchString(w.ID) {
		return ErrID
	}
	_, market, _ := strings.Cut(w.ID, "@")
	settings := struct {
		Plugins map[string]bool            `json:"enabledPlugins"`
		Markets map[string]json.RawMessage `json:"extraKnownMarketplaces,omitempty"`
	}{Plugins: on}
	if w.Market != "" {
		settings.Markets = map[string]json.RawMessage{market: json.RawMessage(w.Market)}
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("plugins: %w", err)
	}
	return c.call(ctx, over{dir: dir, settings: data}, what, args...)
}

// Here tells whether the files of a record are where it says. A session of
// Claude Code writes the record of a plugin that it did not install (design
// 42, T1). What cannot be told is taken as there.
func (i Install) Here() bool {
	if i.Path == "" {
		return true
	}
	_, err := os.Stat(i.Path)
	return !errors.Is(err, fs.ErrNotExist)
}

// Offers tells whether the copy that the profile has of a plugin's marketplace
// names it. known is false when that cannot be told: the copy is not where
// Claude Code keeps them, does not read, or says that the name was changed.
func (r Records) Offers(id string) (offers, known bool) {
	name, market, ok := strings.Cut(id, "@")
	copied := r.Copies[market]
	if !ok || copied == "" || r.copies == "" {
		return false, false
	}
	if rel, err := filepath.Rel(r.copies, copied); err != nil || !filepath.IsLocal(rel) || rel == "." {
		return false, false
	}
	if info, err := os.Stat(copied); err != nil {
		return false, false
	} else if info.IsDir() {
		copied = filepath.Join(copied, ".claude-plugin", "marketplace.json")
	}
	data, err := atomicfile.ReadFileLimit(copied, most)
	var catalogue struct {
		Plugins []struct {
			Name string `json:"name"`
		} `json:"plugins"`
		Renames map[string]json.RawMessage `json:"renames"`
	}
	if err != nil || json.Unmarshal(data, &catalogue) != nil || catalogue.Plugins == nil {
		return false, false
	}
	for _, p := range catalogue.Plugins {
		if p.Name == name {
			return true, true
		}
	}
	_, renamed := catalogue.Renames[name]
	return false, !renamed
}
