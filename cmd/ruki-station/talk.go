package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/station"
)

// talkCmd is the conversations group's commands (design 67): the workspace's
// verbs, and one that says what the last cut and putting together found.
var talkCmd = rootedCmd{name: "conversations", of: station.Station.Talk, fixed: true}

const talkUsage = `ruki-station conversations init|request|enroll|join|status|preview|sync|leave ...
  Keeps Claude Code's conversations alike on every machine (design 67). The
  same verbs as the workspace's; before each preview and cycle, what this
  machine's conversations added is cut into pieces of the group's root, and
  what came is put back together in a folder of this program's own. Nothing
  of Claude Code is touched until placing is turned on (below).
ruki-station conversations shadow
  Says what the last cut and putting together found: what was cut, what
  came, what was placed into Claude Code's folder and what was not, and why.
ruki-station conversations place --on | --off
  Puts into Claude Code's folder, from the next cycle on, the conversations
  that came and that this machine has none of, where claude --resume finds
  them: never one it had and has no more, nor one older than it keeps, nor
  one open here. A conversation this machine has is not written into yet.
  Off until a person turns it on, on each machine.
`

func conversationsRun(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "shadow" {
		return conversationsShadow(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "place" {
		return conversationsPlace(args[1:], stdout, stderr)
	}
	if code, ok := rootedRun(talkCmd, args, stdout, stderr); ok {
		return code
	}
	fmt.Fprint(stderr, talkUsage)
	return 2
}

func conversationsShadow(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprint(stderr, "usage: ruki-station conversations shadow\n")
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	sayTalk(stdout, st, true)
	return 0
}

func conversationsPlace(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || (args[0] != "--on" && args[0] != "--off") {
		fmt.Fprint(stderr, "usage: ruki-station conversations place --on | --off\n")
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	on := args[0] == "--on"
	if err := st.SetPlacing(on); err != nil {
		return fail(stderr, err)
	}
	if on {
		fmt.Fprintln(stdout, "From the next cycle on, the conversations that come, and that this machine has none of, go into Claude Code's folder.")
	} else {
		fmt.Fprintln(stdout, "From the next cycle on, the conversations that come are put together in this program's folder alone.")
	}
	return 0
}

// sayTalk says what the last cut and putting together did; all says every
// file named, else a few.
func sayTalk(w io.Writer, st station.Station, all bool) {
	c, sh := st.LastTalk()
	if c.At.IsZero() && sh.At.IsZero() {
		fmt.Fprintln(w, "Conversations: nothing cut nor put together yet.")
		return
	}
	if !c.At.IsZero() {
		r := c.Report
		fmt.Fprintf(w, "Cut %s: %d files looked at, %d gave %d pieces of %s", c.At.Format(time.DateTime), r.Files, r.Cut, r.Pieces, sizeOf(r.Bytes))
		if r.Left > 0 {
			fmt.Fprintf(w, "; %d left for the next", r.Left)
		}
		fmt.Fprintln(w, ".")
		if c.Err != "" {
			fmt.Fprintf(w, "  It failed: %s\n", c.Err)
		}
		list(w, "Written anew since they were cut", r.Anew, all)
		list(w, "Could not be read", r.Problems, all)
	}
	if sh.At.IsZero() {
		return
	}
	r := sh.Report
	fmt.Fprintf(w, "Put together %s: %d files in the root, %d with pieces of another machine; %d pieces, %d of them this machine's.\n",
		sh.At.Format(time.DateTime), r.Files, r.Foreign, r.Pieces, r.Mine)
	if on, err := st.Placing(); err == nil && on {
		fmt.Fprintf(w, "  Placed in Claude Code's folder: %d files, %s.\n", r.Placed, sizeOf(r.PlacedBytes))
	} else {
		fmt.Fprintln(w, "  Placing is off: nothing goes into Claude Code's folder (conversations place --on).")
	}
	var why []string
	for k, n := range r.NotPlaced {
		why = append(why, fmt.Sprintf("%d %s", n, k))
	}
	sort.Strings(why)
	if len(why) > 0 {
		fmt.Fprintf(w, "  Not placed: %s.\n", strings.Join(why, ", "))
	}
	fmt.Fprintf(w, "  The shadow holds %d files, %s; this turn wrote %d, %s. Waiting for a piece: %d.\n", r.Held, sizeOf(r.HeldBytes), r.Written, sizeOf(r.Bytes), r.Incomplete)
	fmt.Fprintf(w, "  Against Claude Code's files here: %d alike, %d ahead, %d behind, %d apart, %d not compared now. This machine's own: %d as cut, %d not.\n",
		r.Alike, r.Ahead, r.Behind, r.Apart, len(r.Unsettled), r.OwnAlike, r.OwnOff)
	if r.Temporary > 0 {
		fmt.Fprintf(w, "  Files of temporary folders that another machine sent, left alone: %d.\n", r.Temporary)
	}
	fmt.Fprintf(w, "  The chain checked where one machine's words follow another's: %d, %d failed.\n", r.ChainChecks, len(r.ChainFails))
	if sh.Err != "" {
		fmt.Fprintf(w, "  It failed: %s\n", sh.Err)
	}
	var forks []string
	for _, f := range r.Forks {
		forks = append(forks, fmt.Sprintf("%s: %d ends, %d said something; %s", f.File, f.Heads, f.Said, f.Would))
	}
	list(w, "More than one end", forks, all)
	list(w, "The chain failed", r.ChainFails, all)
	list(w, "Apart: writing would make two of", r.ApartFiles, all)
	list(w, "Behind: what came would be added at their end", r.BehindFiles, all)
	list(w, "Would wait, open here now", r.WouldWait, all)
	list(w, "Not compared now", r.Unsettled, all)
	list(w, "Not put together, the disk would be too full", r.NoRoom, all)
	list(w, "Problems", r.Problems, all)
}

// list says items under title, a few unless all.
func list(w io.Writer, title string, items []string, all bool) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(w, "  %s (%d):\n", title, len(items))
	for i, it := range items {
		if !all && i == 5 {
			fmt.Fprintf(w, "    and %d more (conversations shadow)\n", len(items)-i)
			break
		}
		fmt.Fprintf(w, "    %s\n", it)
	}
}
