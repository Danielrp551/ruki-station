package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/station"
)

// What a status says of the other group, and of the workspace group's last
// cycle (design, step 13, 13e and R12): a status, once its own group reads,
// says the other group too, each read as its own status reads it.

// ago says how long before now t was, roughly.
func ago(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "under a minute ago"
	case d < 2*time.Hour:
		return fmt.Sprintf("%d minutes ago", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours ago", int(d/time.Hour))
	}
	return fmt.Sprintf("%d days ago", int(d/(24*time.Hour)))
}

// sayLastCycle says what the workspace group's last cycle did, and a cycle
// under way, each line begun with indent.
func sayLastCycle(w io.Writer, s station.WorkspaceStatus, indent string, now time.Time) {
	switch {
	case s.LastErr != nil:
		fmt.Fprintf(w, "%sLast cycle: %v; run status again.\n", indent, s.LastErr)
	case !s.HasLast:
		fmt.Fprintf(w, "%sLast cycle: none yet.\n", indent)
	default:
		l := s.Last
		how := l.Outcome
		switch l.Outcome {
		case "cut":
			how = "cut, the next goes on"
		case "failed":
			// An error of several joined is said on the line (found by the
			// independent review of step 13e).
			how = "failed: " + strings.ReplaceAll(l.Error, "\n", "; ")
		}
		// How long ago: a cycle that last ran days ago says the task stopped
		// running it (found by the independent review of step 13e).
		fmt.Fprintf(w, "%sLast cycle: %s to %s, %s: read %d, published %d, written %d, removed %d, merged %d, copies %d, conflicts %d; %s.\n",
			indent, l.Began.Local().Format(time.DateTime), l.Ended.Local().Format(time.DateTime), ago(l.Ended, now),
			l.Read, l.Published, l.Written, l.Removed, l.Merged, l.Copies, l.Conflicts, how)
	}
	// The mark of the cycle the last result is of, read between the two, is
	// no cycle under way.
	if !s.UnderWay || s.HasLast && !s.Began.IsZero() && s.Began.Equal(s.Last.Began.Truncate(time.Second)) {
		return
	}
	switch {
	case s.Began.IsZero():
		fmt.Fprintf(w, "%sA cycle's mark is here, when it began not kept: one runs now, or one did not end, which the next says.\n", indent)
	case now.Sub(s.Began) > reconcile.StopWait:
		// No cycle runs that long: the deadline, the requests' own and the
		// scheduled task's ten minutes end it before.
		fmt.Fprintf(w, "%sA cycle that began at %s did not end: it was stopped hard, or the machine stopped; the next says so.\n", indent, s.Began.Local().Format(time.DateTime))
	default:
		fmt.Fprintf(w, "%sA cycle began at %s and has not returned: it runs now, or it was stopped hard, which the next says.\n", indent, s.Began.Local().Format(time.DateTime))
	}
}

// members counts the members of a group that have neither left nor been
// taken away.
func members(ms []reconcile.MemberStatus) int {
	n := 0
	for _, m := range ms {
		if !m.Left && !m.TakenAway {
			n++
		}
	}
	return n
}

// sayRootedGroup says, after another group's status, g's: read without
// its lock, as its own status reads it.
func sayRootedGroup(g rootedCmd, w io.Writer, st station.Station) {
	s, err := g.of(st).WorkspaceStatus()
	switch {
	case errors.Is(err, station.ErrNotSetUp):
		fmt.Fprintln(w, g.say("\nWorkspace group: none here (workspace init, or workspace request, sets one up)."))
		return
	case err != nil:
		fmt.Fprintf(w, g.say("\nWorkspace group: its status does not read now: %v\n"), err)
		return
	case s.Asked:
		fmt.Fprintf(w, g.say("\nWorkspace group: this machine has asked to join the one at %s, for the files under %s.\n"), s.Remote, s.Root)
		return
	}
	approval := "none"
	if s.Approved != "" {
		approval = s.Approved
	}
	fmt.Fprintf(w, g.say("\nWorkspace group: %s, for the files under %s: %d files, %d members; approval %s; %d to resolve (workspace status lists them).\n"),
		s.Remote, s.Root, s.Files, members(s.Members), approval, len(s.Copies)+len(s.Marked)+len(s.KeyConflicts))
	sayLastCycle(w, s, "  ", time.Now())
}

// sayMemoryGroup says, after the workspace group's status, memory's group:
// read as memory's status reads it, under its lock, tried a few times.
func sayMemoryGroup(w io.Writer, st station.Station) {
	s, err := st.StatusNow()
	switch {
	case errors.Is(err, station.ErrNotSetUp):
		fmt.Fprintln(w, "\nMemory's group: none here (init, or request, sets one up).")
	case errors.Is(err, reconcile.ErrNoState):
		// Asked to join, not joined (found by the independent review of
		// step 13e: it was told to request again).
		fmt.Fprintln(w, "\nMemory's group: this machine has asked to join it and joins once a member enrolls it (ruki-station status says more).")
	case errors.Is(err, station.ErrBusy):
		fmt.Fprintln(w, "\nMemory's group: busy now, a cycle holds its lock: run status again.")
	case err != nil:
		fmt.Fprintf(w, "\nMemory's group: its status does not read now: %v\n", err)
	default:
		fmt.Fprintf(w, "\nMemory's group: %s: %d files, %d members (ruki-station status says more).\n", s.Remote, s.Files, members(s.Members))
	}
}
