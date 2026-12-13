package station

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/render"
)

// pluginsSaid is what was last said of the plugins, so that it is said once:
// by profile, those its settings file had, on or off; and by plugin, the
// versions its profiles had when they differed.
type pluginsSaid struct {
	There  map[string][]string `json:"there"`
	Differ map[string]string   `json:"differ"`
}

func (s Station) pluginsSaidPath() string {
	return filepath.Join(s.Config().syncDir(), "notices-plugins.json")
}

// absentPath is where it is remembered since when each plugin was seen on and
// not installed.
func (s Station) absentPath() string {
	return filepath.Join(s.Config().syncDir(), "notices-absent.json")
}

// pluginsWait reads what is to be said of the plugins: those that came to the
// profiles applied here, and those uninstalled in one, since it was last said;
// those at more than one version that wait for a word; and those on in the
// profile whose folder is dir, with no record since a day. The first time,
// nothing came: what there is was there.
func (s Station) pluginsWait(dir string, now time.Time) (add func(*notices.Waiting), remember func() error, err error) {
	var was pluginsSaid
	data, err := atomicfile.ReadFileLimit(s.pluginsSaidPath(), maxDeclaration)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, nil, fmt.Errorf("station: %w", err)
	case json.Unmarshal(data, &was) != nil:
		was = pluginsSaid{} // begun again
	}
	ids, err := s.Applied()
	if err != nil {
		return nil, nil, err
	}
	is := pluginsSaid{There: maps.Clone(was.There), Differ: map[string]string{}}
	if is.There == nil {
		is.There = map[string][]string{}
	}
	came, went := map[string][]string{}, map[string][]string{} // by plugin, the profiles
	var absent []string
	for _, id := range ids {
		r, err := s.ProfileRun(id, s.ClaudeCode())
		if err != nil {
			continue // said of the profile (profilesWait)
		}
		file, says, conflict, err := r.Members()
		if err != nil {
			continue
		}
		before, had := was.There[id]
		there, in, out := since(before, file, says, conflict)
		if had {
			for _, p := range in {
				came[p] = append(came[p], id)
			}
			for _, p := range out {
				went[p] = append(went[p], id)
			}
		}
		is.There[id] = there
		if sameFolder(filepath.Dir(r.File), dir) {
			absent = s.absent(r, now)
		}
	}
	// What differs is of every Claude profile here, applied or not: each is
	// the owner's to level.
	var differ []string
	last := map[string][]string{}
	if report, err := s.pluginsOf(false); err == nil {
		has := map[string]bool{}
		for _, p := range report.Plugins {
			has[p.ID] = slices.ContainsFunc(p.Uses, func(u PluginUse) bool { return u.File == "on" || u.Layers == "on" })
		}
		went, last = parted(went, has)
		for _, p := range report.Plugins {
			if !p.Differs || p.Levels {
				continue
			}
			is.Differ[p.ID] = versionsOf(p)
			if was.Differ[p.ID] != is.Differ[p.ID] {
				differ = append(differ, p.ID)
			}
		}
	} else {
		is.Differ = was.Differ
	}
	return func(w *notices.Waiting) {
			w.Came, w.Went, w.Last, w.Differ, w.Absent = byProfiles(came), byProfiles(went), byProfiles(last), differ, absent
		}, func() error {
			if data == nil && len(is.There)+len(is.Differ) == 0 {
				return nil // nothing is applied here: no folder is made for it
			}
			now, err := json.Marshal(is)
			if err != nil {
				return fmt.Errorf("station: %w", err)
			}
			if string(now)+"\n" == string(data) {
				return nil
			}
			return s.keepSaid(s.pluginsSaidPath(), now)
		}, nil
}

// since compares the plugins of a profile's settings file with those it had
// when they were last said, before: those there now, and, of them, those that
// came and are on; and those that went. One that the layers still have, or
// hold in conflict, is on its way or waits: it did not go.
func since(before []string, file, says render.Values, conflict map[string]bool) (there, came, went []string) {
	there = []string{}
	for ptr, v := range file {
		p, from := render.Plugin(ptr)
		if from == "" {
			continue
		}
		there = append(there, p)
		if !slices.Contains(before, p) && render.TurnsOn(v) && render.TurnsOn(says[ptr]) {
			came = append(came, p)
		}
	}
	for _, p := range before {
		switch ptr := render.PluginAt(p); {
		case file[ptr] != "":
		case says[ptr] != "", conflict[ptr]:
			there = append(there, p)
		default:
			went = append(went, p)
		}
	}
	slices.Sort(there)
	return there, came, went
}

// parted tells apart the plugins that went, by profile: those that a profile
// here still has on (has), and those uninstalled in the last one. One that
// went from several, and that none has, was taken out of all at the owner's
// word, and is not said.
func parted(went map[string][]string, has map[string]bool) (some, last map[string][]string) {
	some, last = map[string][]string{}, map[string][]string{}
	for id, from := range went {
		switch {
		case has[id]:
			some[id] = from
		case len(from) == 1:
			last[id] = from
		}
	}
	return some, last
}

func (s Station) keepSaid(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	if err := atomicfile.Replace(path, append(data, '\n')); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	return nil
}

// versionsOf names the versions a plugin's profiles have, by profile.
func versionsOf(p PluginStand) string {
	var out []string
	for _, u := range p.Uses {
		if u.User != nil {
			out = append(out, u.Profile+" "+u.User.Version)
		}
	}
	return strings.Join(out, "\n")
}

// byProfiles groups plugins by the profiles something is said of them in.
func byProfiles(plugins map[string][]string) []notices.Plugins {
	by := map[string]*notices.Plugins{}
	for _, id := range slices.Sorted(maps.Keys(plugins)) {
		profiles := plugins[id]
		key := strings.Join(profiles, "\n")
		if by[key] == nil {
			by[key] = &notices.Plugins{Profiles: profiles}
		}
		by[key].IDs = append(by[key].IDs, id)
	}
	var out []notices.Plugins
	for _, key := range slices.Sorted(maps.Keys(by)) {
		out = append(out, *by[key])
	}
	return out
}

// absent are the plugins on in the profile of r that no session of it has
// installed for a day: seen so by one, and by another a day later.
func (s Station) absent(r apply.Run, now time.Time) []string {
	records, err := r.Installed()
	if err != nil {
		return nil // said of the profile
	}
	file, says, _, err := r.Members()
	if err != nil {
		return nil
	}
	var was map[string]time.Time
	if data, err := atomicfile.ReadFileLimit(s.absentPath(), maxDeclaration); err == nil {
		_ = json.Unmarshal(data, &was) // one that does not read is begun again
	}
	is := map[string]time.Time{}
	for key, at := range was {
		if !strings.HasPrefix(key, r.ID+" ") {
			is[key] = at // another profile's
		}
	}
	var out []string
	for ptr, v := range file {
		id, market := render.Plugin(ptr)
		if market == "" || !render.TurnsOn(v) || !render.TurnsOn(says[ptr]) || records[id] {
			continue
		}
		at, ok := was[r.ID+" "+id]
		if !ok || at.After(now) {
			at = now.UTC()
		}
		if is[r.ID+" "+id] = at; now.Sub(at) >= staleAfter {
			out = append(out, id)
		}
	}
	if !maps.EqualFunc(was, is, time.Time.Equal) {
		if data, err := json.Marshal(is); err == nil {
			_ = s.keepSaid(s.absentPath(), data) // the next session tries again
		}
	}
	slices.Sort(out)
	return out
}
