package main

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"

	"github.com/Danielrp551/ruki-station/internal/launchers"
)

// searchesOS are the PATH new terminals get, the machine's then the user's
// as the registry keeps them, and this shell's own, which a profile script
// may have changed (design 33, L12).
func searchesOS() []launchers.Search {
	machine := registryPath(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`)
	user := registryPath(registry.CURRENT_USER, `Environment`)
	return []launchers.Search{
		{Label: "new terminals", Dirs: append(machine, user...), Fixed: len(machine), User: true},
		{Label: "this shell", Dirs: filepath.SplitList(os.Getenv("PATH"))},
	}
}

// registryPath reads the Path value of the key at path under root, its
// variables expanded; none when it does not read.
func registryPath(root registry.Key, path string) []string {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer func() { _ = k.Close() }()
	v, kind, err := k.GetStringValue("Path")
	if err != nil {
		return nil
	}
	if kind == registry.EXPAND_SZ {
		if x, err := registry.ExpandString(v); err == nil {
			v = x
		}
	}
	return filepath.SplitList(v)
}
