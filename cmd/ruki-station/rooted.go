package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/station"
)

// rootedCmd is a group with a root as its commands say it (design 28): the
// workspace's and the config group's commands run one body each, the
// workspace's words being the body's own.
type rootedCmd struct {
	// name is the group's, as typed after ruki-station.
	name string
	// of returns this machine's station for the group.
	of func(station.Station) station.Station
	// fixed tells a group whose root is fixed: never named.
	fixed bool
}

var (
	workspaceCmd = rootedCmd{name: "workspace", of: station.Station.Workspace}
	configCmd    = rootedCmd{name: "config", of: station.Station.Config, fixed: true}
	// rootedCmds are the groups with a root, as a status says them.
	rootedCmds = []rootedCmd{workspaceCmd, configCmd, talkCmd}
)

// say returns text, written in the workspace's words, in g's.
func (g rootedCmd) say(text string) string {
	if g.name == workspaceCmd.name {
		return text
	}
	title := strings.ToUpper(g.name[:1]) + g.name[1:]
	return strings.NewReplacer("a file of the workspace", "a file of the "+g.name+" group", "workspace", g.name, "Workspace", title).Replace(text)
}

// rootedRun runs the verb args name of g.
func rootedRun(g rootedCmd, args []string, stdout, stderr io.Writer) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "init":
		return workspaceInit(g, args[1:], stdout, stderr), true
	case "request":
		return workspaceRequest(g, args[1:], stdout, stderr), true
	case "enroll":
		return workspaceEnroll(g, args[1:], stdout, stderr), true
	case "join":
		return workspaceJoin(g, args[1:], stdout, stderr), true
	case "status":
		return workspaceStatus(g, args[1:], stdout, stderr), true
	case "mark":
		return workspaceMark(g, args[1:], stdout, stderr), true
	case "leave":
		return workspaceLeave(g, args[1:], stdout, stderr), true
	case "versions":
		return workspaceVersions(g, args[1:], stdout, stderr), true
	case "restore":
		return workspaceRestore(g, args[1:], stdout, stderr), true
	case "preview":
		return workspacePreview(g, args[1:], stdout, stderr), true
	case "sync":
		return workspaceSync(g, args[1:], stdout, stderr), true
	}
	return 0, false
}

// sayOtherGroups says, after a group's status, every other group's: memory's
// unless it is memory's, and each group with a root but g.
func sayOtherGroups(w io.Writer, st station.Station, g *rootedCmd) {
	if g != nil {
		sayMemoryGroup(w, st)
	}
	for _, o := range rootedCmds {
		if g == nil || o.name != g.name {
			sayRootedGroup(o, w, st)
		}
	}
}

// printKeyConflicts lists the config root's settings in conflict, each by
// its file and pointer, with its values' digests (design 28, R12): every
// one is a person's to resolve, so none is left out.
func printKeyConflicts(w io.Writer, ks []station.KeyConflict) {
	if len(ks) == 0 {
		return
	}
	fmt.Fprintf(w, "Settings in conflict, applied nowhere until resolved (%d); see the values with ruki-station config resolve <file> <pointer> --show, take one with --take <digest>, or none with --take absent:\n", len(ks))
	for _, k := range ks {
		var vs []string
		for _, v := range k.Values {
			if v.Absent {
				vs = append(vs, v.Digest+" (no value)")
			} else {
				vs = append(vs, v.Digest)
			}
		}
		fmt.Fprintf(w, "  %s %s: %s\n", k.File, k.Pointer, strings.Join(vs, ", "))
	}
}
