package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/join"
	"github.com/Danielrp551/ruki-station/internal/station"
)

// The history folders of the profiles made one (design 58, B6): config profiles
// --join, its way back, and what the scheduled cycle says of it.

// foldersJoin previews, or does at the owner's word, what can be done now: the
// rest is the first cycle's that finds no Claude Code.
func foldersJoin(st station.Station, preview bool, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	would, all, err := st.PreviewJoin(ctx)
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	if len(all.Own)+len(all.Missing) == 0 {
		fmt.Fprintln(stdout, "The profiles' folders are one already: there is nothing to join.")
		sayOdd(stdout, all.Odd)
		return 0
	}
	fmt.Fprintln(stdout, "The folders that would be one with those the other profiles share:")
	for _, o := range would {
		for _, line := range joinSaid(o, true) {
			fmt.Fprintf(stdout, "  %s\n", line)
		}
	}
	for _, f := range all.Missing {
		fmt.Fprintf(stdout, "  %s of %s: it has none, and gets the link\n", f.Name, f.Profile)
	}
	sayOdd(stdout, all.Odd)
	if preview {
		fmt.Fprintln(stdout, "Nothing is written over, and nothing is deleted: each profile's own folder is kept beside, whole. It is done when no Claude Code runs: at the owner's word, config profiles --join.")
		return 0
	}
	if err := st.JoinYes(); err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintln(stdout)
	err = st.JoinFolders(ctx, func(o join.Outcome) {
		for _, line := range joinSaid(o, false) {
			fmt.Fprintln(stdout, line)
		}
	})
	if errors.Is(err, join.ErrRunning) {
		fmt.Fprintln(stdout, "Claude Code runs now, and a folder in use is not moved: the first scheduled cycle that finds none open does the rest, as the one at the start of Windows.")
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "ruki-station: the next scheduled cycle tries again what could not be done:", oneLine(err))
		return 1
	}
	fmt.Fprintln(stdout, "The profiles' folders are one. To put a profile's back as they were: config profiles --apart <id>")
	return 0
}

func sayOdd(w io.Writer, odd []string) {
	for _, s := range odd {
		fmt.Fprintf(w, "  left as it is: %s\n", s)
	}
}

// joinSaid is what is said of a folder: counts, and the sessions that keep
// another content aside.
func joinSaid(o join.Outcome, would bool) []string {
	of := fmt.Sprintf("%s of %s", o.Name, o.Profile)
	if o.Path == "" {
		return nil
	}
	if len(o.Aside) == 0 && !would {
		return []string{of + ": linked to the one that the others share"}
	}
	verb := map[bool]string{true: "would be brought", false: "brought"}[would]
	out := []string{fmt.Sprintf("%s: %d files %s, %d there already, the same", of, o.Linked, verb, o.Met)}
	if n := len(o.Apart); n > 0 {
		files := 0
		for _, some := range o.Apart {
			files += some
		}
		names := slices.Sorted(maps.Keys(o.Apart))
		out = append(out, fmt.Sprintf("  %d files of %d sessions have other content there and stay in the profile's own folder; a rewind in one of these to a point made in the other profile may put back the other's: %s", files, n, reasonSaid(strings.Join(names, ", "))))
	}
	if o.Idle > 0 {
		out = append(out, fmt.Sprintf("  %d sessions have no conversation any more, and stay in the profile's own folder", o.Idle))
	}
	if o.Skipped > 0 {
		out = append(out, fmt.Sprintf("  %d links and the like stay there too", o.Skipped))
	}
	if len(o.Aside) > 0 {
		out = append(out, "  the profile's own folder is kept at "+strings.Join(o.Aside, ", "))
	}
	return out
}

func foldersApart(st station.Station, id string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	back, err := st.FoldersApart(ctx, id)
	for _, d := range back {
		if len(d.Aside) == 0 {
			fmt.Fprintf(stdout, "%s of %s: it had none of its own, and has none again.\n", d.Name, id)
			continue
		}
		fmt.Fprintf(stdout, "%s of %s is its own again, as it was. What was written since is in the folder that the others share, and is not found from this profile, as a point made since to go back to.\n", d.Name, id)
	}
	switch {
	case errors.Is(err, join.ErrRunning):
		fmt.Fprintln(stderr, "ruki-station: Claude Code runs: close it, and run this again")
		return 1
	case err != nil:
		return fail(stderr, err)
	case len(back) == 0:
		fmt.Fprintf(stdout, "No folder of %s was joined on this machine.\n", reasonSaid(id))
	}
	return 0
}
