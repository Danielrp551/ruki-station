package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	core "github.com/Danielrp551/ruki-station/internal/render"
	"github.com/Danielrp551/ruki-station/internal/station"
)

// settingsLoop brings together the settings of the profiles this machine's
// scheduled cycle is over (D14e-7), after a cycle of the config group that
// ended well and whole: one that failed brought nothing, one never approved
// waits for a person, whose preview is to stay what it was, and one cut was
// asked to make room. Each is said and logged as it ends, the cycle itself
// before them: this may be stopped in the middle.
func settingsLoop(ctx context.Context, g rootedCmd, st station.Station, o station.WorkspaceOptions, r reconcile.WorkspaceReport, cycleErr error, logPath string, stdout, stderr io.Writer) {
	if g.name != configCmd.name || !o.Unattended || cycleErr != nil || r.Cut || ctx.Err() != nil {
		return
	}
	say := func(of string, done, notes []string) {
		for _, line := range slices.Concat(done, notes) {
			fmt.Fprintf(stdout, "S%s: %s\n", of[1:], line)
		}
		if logPath == "" {
			return
		}
		if err := (cycleLog{path: logPath, limit: logLimit}).recordSettings(time.Now(), of, done, notes); err != nil {
			fmt.Fprintln(stderr, "ruki-station: the log could not be kept:", err)
		}
	}
	err := st.ApplyLoop(ctx, func(l station.Looped) {
		done, notes := saidLooped(l)
		say("settings of "+l.ID, done, notes)
	})
	var notes []string
	if err != nil {
		notes = []string{fmt.Sprintf("which to bring together is not known: %v", err)}
	}
	say("settings of the profiles", nil, notes)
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
