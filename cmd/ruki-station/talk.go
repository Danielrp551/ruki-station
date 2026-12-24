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
  came, what was placed into Claude Code's folder or added to a conversation
  there, what was not, and why.
ruki-station conversations place --on | --off
  Puts into Claude Code's folder, from the next cycle on, what another
  machine said: a conversation this machine has none of goes there, where
  claude --resume finds it; one it has gets what the other machine said
  added at its end, when it is closed here, was not open in the last two
  minutes, and nobody wrote it in the last minute. Never one it had and has
  no more, nor one older than it keeps, nor where something was said on both
  machines since they went on apart; nor a piece whose first message does
  not name the end of what the other machine had sent, or whose last prompt
  names a line on another branch: such a piece is added on no machine, and
  said. A window left here with nothing said after the other machine went
  on (an exit, a /clear, a /rename, a prompt stopped by a hook) leaves a
  silent end: under the same conditions its lines are set aside into this
  program's folder, kept 30 days, and the file is made the other machine's,
  where the conversation goes on. A name given in that window is carried
  by the other machine, once the conversation is closed there, unless it
  was renamed there since. Off until a person turns it on, on each machine.
  Each turn leaves for the hooks of notices --install --talk which windows
  here are behind what the other machine said; place --off, and a leave,
  let every prompt go at once.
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
		fmt.Fprintln(stdout, "From the next cycle on, what another machine said goes into Claude Code's folder: the conversations this machine has none of, and what was said in one it has, added at its end once it is closed here; a window left here with nothing said after the other machine went on has its lines set aside, kept 30 days.")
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
		list(w, "Left alone, a writing of this program's waits in them", r.Noted, all)
		list(w, "Projects not carried, of temporary folders", r.Skipped, all)
		list(w, "Could not be read", r.Problems, all)
		f := c.Forward
		if n := len(f.Kept) + len(f.Finished) + len(f.CutBack) + len(f.Waiting) + len(f.Dropped); n > 0 || c.ForwardErr != "" {
			fmt.Fprintf(w, "  Notes of a writing that a turn left, taken forward: %d.\n", n)
		}
		if c.ForwardErr != "" {
			fmt.Fprintf(w, "  They could not be taken forward: %s\n", c.ForwardErr)
		}
		list(w, "Written whole before, now known", f.Finished, all)
		list(w, "Already known", f.Kept, all)
		list(w, "This program's own bytes cut back, to be added again", f.CutBack, all)
		list(w, "Waiting", f.Waiting, all)
		list(w, "Dropped", f.Dropped, all)
		list(w, "Problems of the notes", f.Problems, all)
	}
	if sh.At.IsZero() {
		return
	}
	r := sh.Report
	fmt.Fprintf(w, "Put together %s: %d files in the root, %d with pieces of another machine; %d pieces, %d of them this machine's.\n",
		sh.At.Format(time.DateTime), r.Files, r.Foreign, r.Pieces, r.Mine)
	if on, err := st.Placing(); err == nil && on {
		fmt.Fprintf(w, "  Placed in Claude Code's folder: %d files, %s. Added at the end of a conversation there: %d files, %s. Side files put in place: %d, %s. Silent ends set aside: %d, %s.\n",
			r.Placed, sizeOf(r.PlacedBytes), r.Added, sizeOf(r.AddedBytes), r.SidePut, sizeOf(r.SidePutBytes), r.SetAside, sizeOf(r.SetAsideBytes))
	} else {
		fmt.Fprintln(w, "  Placing is off: nothing goes into Claude Code's folder (conversations place --on).")
	}
	if len(r.ChainFails) > 0 {
		// Said first, and loudly: a machine's words that name no end of what
		// the other had sent hid them there (research 73).
		fmt.Fprintf(w, "  ATTENTION: %d pieces name no end of what another machine had sent: their machine did not see it when they were said. They are added on no machine; each machine keeps its own words in sight.\n", len(r.ChainFails))
		for _, f := range r.ChainFails {
			fmt.Fprintf(w, "    %s\n", f)
		}
	}
	if r.Doubt != "" {
		fmt.Fprintf(w, "  Which conversations are open here could not be told, so all were taken for open: %s\n", r.Doubt)
	}
	// Said, and never a doubt: Claude Code's folder is not this program's to
	// clean (research 79).
	list(w, "Registrations of Claude Code that do not read, written before this machine last started: taken for sessions gone with it, and left where they are", r.Leftover, all)
	var why []string
	for k, n := range r.NotPlaced {
		why = append(why, fmt.Sprintf("%d %s", n, k))
	}
	sort.Strings(why)
	if len(why) > 0 {
		fmt.Fprintf(w, "  Not placed: %s.\n", strings.Join(why, ", "))
	}
	why = why[:0]
	for k, n := range r.NotAdded {
		why = append(why, fmt.Sprintf("%d %s", n, k))
	}
	sort.Strings(why)
	if len(why) > 0 {
		fmt.Fprintf(w, "  Not added nor put in place here: %s.\n", strings.Join(why, ", "))
	}
	fmt.Fprintf(w, "  The shadow holds %d files, %s; this turn wrote %d, %s. Waiting for a piece: %d.\n", r.Held, sizeOf(r.HeldBytes), r.Written, sizeOf(r.Bytes), r.Incomplete)
	fmt.Fprintf(w, "  Against Claude Code's files here: %d alike, %d ahead, %d behind, %d apart, %d not compared now. This machine's own: %d as cut, %d not.\n",
		r.Alike, r.Ahead, r.Behind, r.Apart, len(r.Unsettled), r.OwnAlike, r.OwnOff)
	if r.SideAlike+r.SideOther+r.TwoMachinesNow > 0 {
		fmt.Fprintf(w, "  Side files of conversations here: %d the group's newest, %d not; %d versions changed on two machines.\n", r.SideAlike, r.SideOther, r.TwoMachinesNow)
	}
	if r.TemporaryOwn+r.TemporaryOther > 0 {
		fmt.Fprintf(w, "  Files of temporary folders' projects in the root, left alone: %d this machine's own, %d another machine sent.\n", r.TemporaryOwn, r.TemporaryOther)
	}
	fmt.Fprintf(w, "  The chain checked where one machine's words follow another's: %d, %d failed.\n", r.ChainChecks, len(r.ChainFails))
	if sh.Err != "" {
		fmt.Fprintf(w, "  It failed: %s\n", sh.Err)
	}
	var forks []string
	settled := 0
	for _, f := range r.Forks {
		if f.Settled {
			// A silent end set aside stays in the group for good.
			settled++
			continue
		}
		forks = append(forks, fmt.Sprintf("%s: %d ends, %d said something; %s", f.File, f.Heads, f.Said, f.Would))
	}
	if settled > 0 {
		fmt.Fprintf(w, "  Conversations here on their end's way, with an end set aside before: %d.\n", settled)
	}
	list(w, "Silent ends set aside, their lines kept 30 days", r.SetAsideFiles, all)
	list(w, "Names given where an end was set aside, carried here", r.NamesCarried, all)
	list(w, "May have been opened as it was written", r.MayHaveBeenOpened, all)
	list(w, "A writing met another", r.MetAnother, all)
	list(w, "Side files changed on two machines, each kept as it is here, said once", r.TwoMachines, all)
	list(w, "More than one end", forks, all)
	list(w, "Apart: writing would make two of", r.ApartFiles, all)
	list(w, "Behind: what came is to be added at their end", r.BehindFiles, all)
	list(w, "Behind, and open here now", r.WouldWait, all)
	list(w, "A prompt typed in their window here is stopped, or the window told, where the profile has the hooks (notices --install --talk)", r.Named, all)
	list(w, "Not compared now", r.Unsettled, all)
	list(w, "Not put together, the disk would be too full", r.NoRoom, all)
	if r.Short > 0 {
		fmt.Fprintf(w, "  The disk keeps free a twentieth of its size, between 20 and 50 GB: free %.1f GB more on it for what came to be put together and added here.\n", float64(r.Short)/(1<<30))
	}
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
