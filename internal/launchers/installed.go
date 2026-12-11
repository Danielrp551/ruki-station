package launchers

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/launch"
)

// Found is one launcher in the launchers' folder, as config inspect says it
// (design 33, L11; finding 18).
type Found struct {
	Name string
	// Exe is its program, "" when there is none; Current is set when it is
	// the installed launcher program's bytes.
	Exe     string
	Current bool
	// Launch is its .launch, "" when there is none; File what it says, or
	// Err why it does not read.
	Launch string
	File   launch.File
	Err    string
	// Foreign is a program beside its .launch that is no build of
	// ruki-launch: config launchers --apply refuses while it is there.
	Foreign string
}

// Installed reads the launchers in dir: each name with a build of
// ruki-launch or a .launch. source is the installed ruki-launch.exe, each
// program compared with it; compared is false when it does not read as one,
// and then no program is Current. Leftovers, the lock and files that are not
// Ruki's are not said here, but a program beside a .launch; config launchers
// --preview says them.
func Installed(dir, source string) (found []Found, compared bool, err error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("launchers: %w", err)
	}
	src, err := os.ReadFile(source)
	if err != nil || !IsLauncher(source) {
		src = nil
	}
	byName := map[string]*Found{}
	get := func(base string) *Found {
		k := strings.ToLower(base)
		if byName[k] == nil {
			byName[k] = &Found{Name: base}
		}
		return byName[k]
	}
	foreign := map[string]string{}
	for _, e := range entries {
		name := e.Name()
		path := filepath.Join(dir, name)
		lower := strings.ToLower(name)
		switch {
		case !e.Type().IsRegular(), name == LockName, strings.HasPrefix(name, atomicfile.TempPrefix), leftover.MatchString(name):
		case strings.HasSuffix(lower, launch.Ext):
			f := get(name[:len(name)-len(launch.Ext)])
			f.Launch = path
			if f.File, err = launch.Read(path); err != nil {
				f.Err = err.Error()
			}
		case strings.HasSuffix(lower, ".exe") && IsLauncher(path):
			f := get(name[:len(name)-len(".exe")])
			f.Exe = path
			f.Current = src != nil && sameBytes(path, src)
		case strings.HasSuffix(lower, ".exe"):
			foreign[strings.ToLower(name[:len(name)-len(".exe")])] = path
		}
	}
	for k, path := range foreign {
		if f := byName[k]; f != nil {
			f.Foreign = path
		}
	}
	for _, k := range slices.Sorted(maps.Keys(byName)) {
		found = append(found, *byName[k])
	}
	return found, src != nil, nil
}
