package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/join"
	"github.com/Danielrp551/ruki-station/internal/plugins"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	core "github.com/Danielrp551/ruki-station/internal/render"
	"github.com/Danielrp551/ruki-station/internal/station"
)

// settingsLoop brings together the settings of the profiles this machine's
// scheduled cycle is over (D14e-7), after a cycle of the config group that
// ended well and whole: one that failed brought nothing, one never approved
// waits for a person, whose preview is to stay what it was, and one cut was
// asked to make room. Each is said and logged as it ends, the cycle itself
// before them: this may be stopped in the middle. Then it installs the plugins
// that are missing in them (design 43); the cycle began at began.
func settingsLoop(ctx context.Context, g rootedCmd, st station.Station, o station.WorkspaceOptions, began time.Time, r reconcile.WorkspaceReport, cycleErr error, logPath string, stdout, stderr io.Writer) {
	if g.name != configCmd.name || !o.Unattended || cycleErr != nil || r.Cut || ctx.Err() != nil {
		return
	}
	say := func(of string, done, notes []string) {
		for _, line := range slices.Concat(done, notes) {
			fmt.Fprintf(stdout, "%s%s: %s\n", strings.ToUpper(of[:1]), of[1:], line)
		}
		if logPath == "" {
			return
		}
		if err := (cycleLog{path: logPath, limit: logLimit}).recordSettings(time.Now(), of, done, notes); err != nil {
			fmt.Fprintln(stderr, "ruki-station: the log could not be kept:", err)
		}
	}
	// First, while none was started by this: the folders that wait for a moment
	// with no Claude Code.
	if w, err := st.JoinWaits(); err != nil || w.Any() {
		var did, notes []string
		var left station.JoinLeft
		if err == nil {
			left, err = st.JoinFolders(ctx, began, func(o join.Outcome) { did = append(did, joinSaid(o, false)...) })
		}
		if left.Running {
			notes = append(notes, "they wait for a moment with no Claude Code open")
		}
		if left.Time || left.Stopped {
			notes = append(notes, "the time ended: the next cycle goes on")
		}
		if err != nil && !errors.Is(err, station.ErrJoining) { // a person's command is at them
			notes = append(notes, "not all could be joined now: "+oneLine(err))
		}
		say("folders of the profiles", did, notes)
	}
	exe := st.ClaudeCode()
	claude := plugins.Claude{Exe: exe, Dir: st.PluginCalls(), Env: pluginEnv()}
	ready := func(context.Context) error { return pluginProgram(exe) }
	_ = st.TakeOutLoop(ctx, claude, ready) // what it could not do is said below
	err := st.ApplyLoop(ctx, func(l station.Looped) {
		done, notes := saidLooped(l)
		say("settings of "+l.ID, done, notes)
	})
	var notes []string
	if err != nil {
		notes = []string{fmt.Sprintf("which to bring together is not known: %v", err)}
	}
	say("settings of the profiles", nil, notes)
	// The servers go by a yes of their own, whatever keeps the settings from it.
	// Their keys come and go with the lists, so before and after them.
	unknown := err != nil
	moved, err := st.ServersLoop(ctx, began, ready, func(s station.Servers) {
		done, notes := saidServers(s)
		say("MCP servers of "+s.ID, done, notes)
	})
	done := []string{}
	if n := len(moved.Came); n > 0 {
		done = append(done, fmt.Sprintf("keys that came from another machine: %d", n))
	}
	if n := len(moved.Sealed); n > 0 {
		done = append(done, fmt.Sprintf("keys sealed for the group: %d", n))
	}
	if notes = nil; len(moved.Shut) > 0 {
		notes = append(notes, fmt.Sprintf("keys that came and do not open: %d", len(moved.Shut)))
	}
	if err != nil {
		notes = append(notes, "nothing more is done of them now: "+oneLine(err))
	}
	say("MCP servers of the profiles", done, notes)
	// So do the files that they carry.
	filesErr := st.FilesLoop(ctx, began, func(f station.Files) {
		done, notes := saidFiles(f)
		say("files of "+f.ID, done, notes)
	})
	if notes = nil; filesErr != nil {
		notes = []string{"which to bring together is not known: " + oneLine(filesErr)}
	}
	say("files of the profiles", nil, notes)
	if unknown {
		return
	}
	err = st.InstallLoop(ctx, began, claude, ready, func(i station.Installs) {
		done, notes := saidInstalls(i)
		say("plugins of "+i.Profile, done, notes)
	})
	if notes = nil; err != nil {
		notes = []string{fmt.Sprintf("of which to install them is not known: %v", err)}
	}
	say("plugins of the profiles", nil, notes)
}

// saidInstalls is what was installed in one profile, a line each, and apart
// what is missing still, which is the same at each cycle until it is tried
// again: the names are others', and so are said as they may be.
func saidInstalls(i station.Installs) (done, notes []string) {
	for _, d := range i.Done {
		done = append(done, fmt.Sprintf("installed %s, %s", pluginSaid(d.ID), versionSaid(plugins.Install{Version: d.Version})))
	}
	for _, id := range i.Undone {
		done = append(done, fmt.Sprintf("uninstalled while it came, and so it is: %s", pluginSaid(id)))
	}
	for _, l := range i.Left {
		notes = append(notes, fmt.Sprintf("not installed, %s: %s", pluginSaid(l.ID), absenceSaid(station.Absence{Hurdle: l.Hurdle, Stale: l.Stale, Cycle: true, Applied: true, Try: l.Try})))
	}
	for _, id := range slices.Sorted(maps.Keys(i.Leftovers)) {
		if l := i.Leftovers[id]; l.Tries > 0 {
			notes = append(notes, fmt.Sprintf("came with another that needs it, or after its uninstall, and its record could not be taken out yet, %s: %s", pluginSaid(id), triedSaid(l.Try)))
		}
	}
	for _, u := range i.Unloaded {
		notes = append(notes, fmt.Sprintf("installed and not loaded, %s: %s", pluginSaid(u.ID), needsSaid(u.Needs)))
	}
	if i.Err != nil {
		notes = append(notes, "nothing more is installed now: "+oneLine(i.Err))
	}
	return done, notes
}

// saidLooped is what was done of one profile, a line each, and apart what
// waits or is in the way, which is the same at each cycle while nothing
// changes. Neither has a value in it, nor the text of a rule.
func saidLooped(l station.Looped) (done, notes []string) {
	for _, c := range l.Result.Captured {
		now := "gone"
		if c.New != "" {
			sum := sha256.Sum256([]byte(c.New))
			now = "now " + hex.EncodeToString(sum[:4])
		}
		every := ""
		if strings.HasPrefix(c.Layer, "shared/") {
			every = ", for every Claude profile"
		}
		done = append(done, fmt.Sprintf("published %s in %s%s (capture %s, %s)", c.Name(), c.Layer, every, c.ID, now))
	}
	if n := len(l.Result.Resumed); n > 0 {
		resumed := fmt.Sprintf("published by a run before this one, which did not end: %d (config apply --profile %s --log has them)", n, l.ID)
		if l.Err != nil || len(l.Result.Plan.Gone) > 0 {
			notes = append(notes, resumed) // it is not remembered as done yet
		} else {
			done = append(done, resumed)
		}
	}
	if n := len(l.Result.Wrote); n > 0 {
		names := make([]string, 0, n)
		for _, ptr := range l.Result.Wrote {
			names = append(names, core.Name(ptr))
		}
		slices.Sort(names)
		done = append(done, fmt.Sprintf("written into the file (%d): %s", n, firstOf(slices.Compact(names))))
	}
	switch entry := "the entry of ruki-station notices " + saidEntry(l.Result.Entry, false); l.Result.Entry {
	case apply.EntryPut, apply.EntryTaken:
		done = append(done, entry)
	case apply.EntryGoes, apply.EntryRefused, apply.EntryOdd:
		notes = append(notes, entry)
	case apply.EntryLeft:
	}
	if n := len(l.Result.Plan.Gone); n > 0 {
		notes = append(notes, fmt.Sprintf("the file lost most of what it held (%d): nothing is done with it until it is settled", n))
	} else if n := len(l.Result.Plan.Held); n > 0 {
		why := map[string]int{}
		for _, h := range l.Result.Plan.Held {
			why[string(h.Why)]++
		}
		var counts []string
		for _, w := range slices.Sorted(maps.Keys(why)) {
			counts = append(counts, fmt.Sprintf("%d %s", why[w], w))
		}
		notes = append(notes, fmt.Sprintf("waiting for a word (%d): %s", n, strings.Join(counts, "; ")))
	}
	if l.Result.Unchecked != nil {
		notes = append(notes, fmt.Sprintf("nothing is written into the file: %v", l.Result.Unchecked))
	}
	if l.Result.NoRecords != nil {
		notes = append(notes, "its plugins are left as they are: "+unreadSaid(l.Result.NoRecords))
	}
	if l.Err != nil {
		notes = append(notes, l.Err.Error())
	}
	return done, notes
}
