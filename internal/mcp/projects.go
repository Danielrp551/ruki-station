package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// Project is a folder that a profile's file has servers for, of its own: they are
// of that folder on this machine, and are not touched.
type Project struct {
	Folder string
	// Names are its servers, and Keyed those that have a key in the file.
	Names, Keyed []string
}

// Projects are those of the profile's file, by folder.
func (t Turn) Projects() ([]Project, error) {
	data, err := atomicfile.ReadFileLimit(t.File, maxFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("mcp: %w", err)
	}
	var file struct {
		Projects map[string]struct {
			Servers map[string]json.RawMessage `json:"mcpServers"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &file); err != nil {
		return nil, ErrFile
	}
	var out []Project
	for _, folder := range slices.Sorted(maps.Keys(file.Projects)) {
		p := Project{Folder: folder}
		servers := file.Projects[folder].Servers
		for _, name := range slices.Sorted(maps.Keys(servers)) {
			p.Names = append(p.Names, name)
			// Why one cannot be told its key is that it has one where none is
			// looked for, as in its address.
			if headers, env, why := aiconfig.ServerKeys(servers[name]); len(headers)+len(env) > 0 || why != "" {
				p.Keyed = append(p.Keyed, name)
			}
		}
		if len(p.Names) > 0 {
			out = append(out, p)
		}
	}
	return out, nil
}
