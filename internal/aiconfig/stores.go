package aiconfig

import (
	"maps"
	"path/filepath"
	"slices"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
)

// Store is one folder of Shared on this machine: the real folder most of its
// profiles use, which is the machine's store of it, and the real folder each
// profile's entry is (design 33, L7).
type Store struct {
	Name string
	// Folder is the store, "" when no profile has the folder.
	Folder string
	// Real maps each profile, by its folder's name (".claude-work"), to the
	// real folder its entry is: "" when it has none, or a link to a folder
	// that is gone.
	Real map[string]string
}

// Stores returns this machine's store of each folder of Shared, judged as
// adoption judges what a profile does not share (notShared).
func Stores(home string) ([]Store, error) {
	found, err := claudestate.Profiles(home)
	if err != nil {
		return nil, err
	}
	var out []Store
	for _, name := range Shared {
		most, real := majority(found, name)
		s := Store{Name: name, Folder: most, Real: map[string]string{}}
		for i, p := range found {
			s.Real[p.Name] = real[i]
		}
		out = append(out, s)
	}
	return out, nil
}

// majority returns the real folder each of found uses for name, a folder of
// Shared ("" for none), and the one most of them use: on a tie the default
// profile's, and past that the first by name.
func majority(found []claudestate.Profile, name string) (string, []string) {
	real := make([]string, len(found))
	count := map[string]int{}
	def := ""
	for i, p := range found {
		if r, err := claudestate.RealPath(filepath.Join(p.ConfigDir, name)); err == nil {
			real[i] = filepath.Clean(r)
			count[real[i]]++
			if p.Name == ".claude" {
				def = real[i]
			}
		}
	}
	most := ""
	for _, folder := range slices.Sorted(maps.Keys(count)) {
		if count[folder] > count[most] || count[folder] == count[most] && folder == def {
			most = folder
		}
	}
	return most, real
}
