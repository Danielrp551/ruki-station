package station

import (
	"slices"
	"strings"
	"testing"
)

// Every other group's folder remote is one a root keeps clear of, and a
// group with a root is joined with its code alone: found by the mutations of
// step 14c1, nothing held either.
func TestEachGroupSeesTheOthersRemotes(t *testing.T) {
	t.Parallel()
	laptop := machineAt(t)
	memoryRemote := t.TempDir()
	if _, err := laptop.Init(ctx, Folder(memoryRemote)); err != nil {
		t.Fatal(err)
	}
	ws := laptop.Workspace()
	if got := ws.recordedFolders(); !slices.Contains(got, memoryRemote) {
		t.Errorf("the workspace's recorded folders %v leave memory's remote out", got)
	}
	other := t.TempDir()
	if got := ws.folders(Folder(other)); !slices.Contains(got, memoryRemote) || !slices.Contains(got, other) {
		t.Errorf("the folders a workspace root keeps clear of: %v", got)
	}
	if err := ws.Join(ctx, "fingerprint"); err == nil || !strings.Contains(err.Error(), "group code") {
		t.Errorf("a workspace group joined as memory's: %v", err)
	}
}

// Every group has a description of its own: a group left out of the table
// would keep its remote and state in the program's folder itself (found by
// the independent review of step 14c1).
func TestEveryGroupHasADescription(t *testing.T) {
	dirs := map[string]bool{}
	for g, info := range groups {
		if info.name == "" || info.dir == "" || dirs[info.dir] || !info.class.Valid() || info.rooted != info.class.Stored() ||
			!strings.HasSuffix(info.prefix, " ") {
			t.Errorf("group %d: %+v", g, info)
		}
		dirs[info.dir] = true
	}
}
