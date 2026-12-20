package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/skills"
	"github.com/Danielrp551/ruki-station/internal/station"
)

const skillsUsage = "usage: ruki-station config skills [--json]\n" +
	"       ruki-station config skills --on [--preview] | --off\n" +
	"       ruki-station config skills --keep <skill> --here | --group\n" +
	"       ruki-station config skills --restore <skill> | --let-go\n" +
	"       ruki-station config skills --check | --update <skill> | --update-all\n" +
	"       ruki-station config skills --updates on | here | off | --trust <owner/repo> [--off]\n"

// skillsRun says how this machine's skills stand with the group's, and does what
// the owner asks of them (design 46).
func skillsRun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config skills", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "say it as JSON")
	on := fs.Bool("on", false, "keep this machine's skills alike with the group's from now on")
	off := fs.Bool("off", false, "no more: what is here stays, and so does the group's")
	preview := fs.Bool("preview", false, "with --on, say what would go and come, changing nothing")
	keep := fs.String("keep", "", "end a skill that differs here and in the group, or let one in")
	here := fs.Bool("here", false, "with --keep, what is here goes to every machine")
	group := fs.Bool("group", false, "with --keep, what the group has comes here")
	restore := fs.String("restore", "", "bring back a skill that was deleted, on every machine")
	letGo := fs.Bool("let-go", false, "delete, or send, what waits as too many at once")
	check := fs.Bool("check", false, "look now for newer versions of the skills' authors")
	update := fs.String("update", "", "bring now the newer version of a skill from its author")
	updateAll := fs.Bool("update-all", false, "bring now every newer version from the skills' authors")
	updates := fs.String("updates", "", "on, here or off: whether this machine brings the skills' updates")
	trust := fs.String("trust", "", "let the versions of a GitHub repository, owner/repo, come by themselves")
	usage := func() int { fmt.Fprint(stderr, skillsUsage); return 2 }
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return usage()
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	allowed := map[string][]string{"on": {"preview"}, "off": nil, "keep": {"here", "group"}, "restore": nil, "let-go": nil, "": {"json"},
		"check": nil, "update": nil, "update-all": nil, "updates": nil, "trust": {"off"}}
	doing := ""
	for _, name := range []string{"on", "keep", "restore", "let-go", "check", "update", "update-all", "updates", "trust", "off"} {
		if name == "off" && doing == "trust" {
			continue
		}
		if given[name] {
			if doing != "" {
				return usage()
			}
			doing = name
		}
	}
	for name := range given {
		if name != doing && !slices.Contains(allowed[doing], name) {
			return usage()
		}
	}
	if doing == "update" && *update == "" || doing == "trust" && *trust == "" || doing == "updates" && !slices.Contains([]string{"on", "here", "off"}, *updates) ||
		doing == "check" && !*check || doing == "update-all" && !*updateAll ||
		doing == "keep" && (*here == *group || *keep == "") || doing == "restore" && *restore == "" ||
		doing == "on" && !*on || doing == "off" && !*off || doing == "let-go" && !*letGo {
		return usage()
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	st.Waiting = waitingSaid(configCmd, stdout)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	switch doing {
	case "on":
		return skillsOn(ctx, st, *preview, stdout, stderr)
	case "off":
		if err := st.SetSkills(ctx, false); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintln(stdout, "This machine's skills are its own from now on: nothing of them goes or comes. What is here stays, and so does what the group has.")
		return 0
	case "keep":
		kept, err := st.KeepSkill(ctx, *keep, *here)
		if err != nil {
			return fail(stderr, errors.New(reasonSaid(err.Error())))
		}
		if *here {
			fmt.Fprintf(stdout, "What is here of %s is the one that stays, on every machine.\n", skills.SaidName(*keep))
		} else {
			fmt.Fprintf(stdout, "What the group has of %s is here now. What was here, if anything, is kept as a zip in %s.\n", skills.SaidName(*keep), kept)
		}
		return skillsCycle(ctx, st, false, stdout, stderr)
	case "restore":
		if err := st.RestoreSkill(ctx, *restore); err != nil {
			return fail(stderr, errors.New(reasonSaid(err.Error())))
		}
		fmt.Fprintf(stdout, "%s is brought back, here and on every machine, by its cycles.\n", skills.SaidName(*restore))
		return skillsCycle(ctx, st, false, stdout, stderr)
	case "let-go":
		return skillsCycle(ctx, st, true, stdout, stderr)
	case "check", "update", "update-all":
		names := map[string][]string{"update": {*update}, "update-all": {"*"}}[doing]
		did, err := st.UpdateSkills(ctx, names, doing == "check")
		if err != nil {
			return fail(stderr, err)
		}
		done, notes := saidSkilled(did)
		for _, l := range slices.Concat(done, notes) {
			fmt.Fprintf(stdout, "%s\n", l)
		}
		sayUpdates(stdout, did.Updates)
		return 0
	case "updates":
		if err := st.SetUpdates(ctx, *updates); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintln(stdout, map[string]string{
			"on":   "This machine brings the skills' updates from now on, once a day: those of trusted authors by themselves, the others at the owner's word.",
			"here": "This machine brings the skills' updates from now on, and no other does.",
			"off":  "No machine brings the skills' updates from now on: config skills --update still brings one at the owner's word.",
		}[*updates])
		return 0
	case "trust":
		if err := st.TrustSkills(ctx, *trust, !*off); err != nil {
			return fail(stderr, err)
		}
		if *off {
			fmt.Fprintf(stdout, "The versions of %s come at the owner's word from now on.\n", *trust)
		} else {
			fmt.Fprintf(stdout, "The versions of %s come by themselves from now on, two days after its author has them, unless they would run programs with no question.\n", *trust)
		}
		return 0
	}
	return skillsSay(ctx, st, *asJSON, stdout, stderr)
}

// skillsOn turns the skills on, and runs the first turn whole.
func skillsOn(ctx context.Context, st station.Station, preview bool, stdout, stderr io.Writer) int {
	all, place, err := st.Skills(ctx)
	if err != nil {
		return fail(stderr, err)
	}
	if preview {
		sayFirst(stdout, all, place)
		return 0
	}
	status, err := st.Config().WorkspaceStatus()
	if err != nil {
		return fail(stderr, err)
	}
	if status.Approved == "" {
		fmt.Fprintln(stderr, "ruki-station: the config group sends and takes nothing until a preview of it is approved (config preview, then config sync --approve <code>): nothing was turned on.")
		return 1
	}
	if err := st.SetSkills(ctx, true); err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "The skills in %s are kept alike with the group's from now on.\n", place.Folder)
	code := skillsCycle(ctx, st, false, stdout, stderr)
	if err := st.SkillsTold(time.Now()); err != nil { // what came now was asked for
		fmt.Fprintln(stderr, "ruki-station:", err)
	}
	return code
}

// sayFirst is what turning them on would do.
func sayFirst(w io.Writer, all []skills.Status, place station.SkillsPlace) {
	count := func(next skills.Next) (names []string, files int, bytes int64) {
		for _, s := range all {
			if s.Next == next {
				names, files, bytes = append(names, skills.SaidName(s.Name)), files+s.Files, bytes+s.Bytes
			}
		}
		return names, files, bytes
	}
	fmt.Fprintf(w, "Nothing is changed now. The skills folder of this machine is %s.\n", place.Folder)
	if len(place.Apart) > 0 {
		fmt.Fprintf(w, "Profiles that do not read it, so their sessions have none of these: %s.\n", strings.Join(place.Apart, ", "))
	}
	names, files, bytes := count(skills.ToGo)
	fmt.Fprintf(w, "Would go to every machine: %s, %d files, %.1f MB.\n", plural(len(names), "skill", "skills"), files, float64(bytes)/(1<<20))
	sayNames(w, names)
	names, _, _ = count(skills.ToCome)
	fmt.Fprintf(w, "Would come here: %s.\n", plural(len(names), "skill", "skills"))
	sayNames(w, names)
	if names, _, _ = count(skills.ToBeGone); len(names) > 0 {
		fmt.Fprintf(w, "Would be DELETED on every machine, as they are gone from here since they were last alike (config skills --restore brings one back): %s.\n", strings.Join(names, ", "))
	}
	if names, _, _ = count(skills.ToGoAway); len(names) > 0 {
		fmt.Fprintf(w, "Would be DELETED here, as they were on another machine: %s.\n", strings.Join(names, ", "))
	}
	if names, _, _ = count(skills.ToBeChosen); len(names) > 0 {
		fmt.Fprintf(w, "Here and in the group, and not alike, so they wait for a word: %s.\n", strings.Join(names, ", "))
	}
	sayStays(w, all)
	saySkillsWait(w, all)
}

func sayNames(w io.Writer, names []string) {
	if len(names) > 0 {
		fmt.Fprintf(w, "  %s\n", strings.Join(names, ", "))
	}
}

// sayStays says what is in the skills and does not travel, but for what is
// generated.
func sayStays(w io.Writer, all []skills.Status) {
	var lines []string
	for _, s := range all {
		for _, p := range slices.Sorted(maps.Keys(s.Stays)) {
			lines = append(lines, fmt.Sprintf("  %s: %s: %s", skills.SaidName(s.Name), skills.SaidPath(p), reasonSaid(s.Stays[p])))
		}
	}
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(w, "Stay on this machine (%d), beside what is generated and what a repository keeps:\n", len(lines))
	const most = 30
	for _, l := range lines[:min(most, len(lines))] {
		fmt.Fprintln(w, l)
	}
	if len(lines) > most {
		fmt.Fprintf(w, "  and %d more (--json has them all)\n", len(lines)-most)
	}
}

func saySkillsWait(w io.Writer, all []skills.Status) {
	for _, s := range all {
		if s.Waits != "" {
			fmt.Fprintf(w, "Waits: %s: %s.%s\n", skills.SaidName(s.Name), reasonSaid(s.Waits), wordSaid(s.Name, s.Word))
		}
	}
}

// wordSaid is the command that a skill waits for.
func wordSaid(name string, word skills.Word) string {
	switch word {
	case skills.ToKeep:
		return fmt.Sprintf(" At the owner's word: config skills --keep %s --here, or --group", skills.SaidName(name))
	case skills.ToLetIn, skills.ToMend:
		return fmt.Sprintf(" At the owner's word: config skills --keep %s --group", skills.SaidName(name))
	case skills.ToDelete, skills.ToSend:
		return " At the owner's word: config skills --let-go"
	}
	return ""
}

// printable is another's text on one line, with nothing in it that a terminal
// acts on.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, strings.Join(strings.Fields(s), " "))
}

// reasonSaid is a reason, or a path, on one line and of a bounded length: it may
// have a name that another machine's person chose.
func reasonSaid(s string) string {
	s = printable(s)
	if r := []rune(s); len(r) > 240 {
		s = string(r[:240]) + "..."
	}
	return s
}

// skillsCycle runs a person's cycle of the config group, with the turn around
// it, and says what it did of the skills.
func skillsCycle(ctx context.Context, st station.Station, letGo bool, stdout, stderr io.Writer) int {
	var did station.Skilled
	var err error
	var r reconcile.WorkspaceReport
	if letGo {
		r, did, err = st.LetGoSkills(ctx)
	} else {
		r, did, err = st.ConfigSync(ctx, station.WorkspaceOptions{}, time.Now())
	}
	done, notes := saidSkilled(did)
	for _, l := range slices.Concat(done, notes) {
		fmt.Fprintf(stdout, "  %s\n", l)
	}
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	if did.Err != nil {
		return 1
	}
	if !did.On {
		fmt.Fprintln(stdout, "The skills are not on here (config skills --on): what was done goes to the group, and nothing comes.")
	}
	if len(done)+len(notes) == 0 {
		fmt.Fprintln(stdout, "Nothing of the skills was to go or come.")
	}
	if n := len(r.Frozen); n > 0 {
		fmt.Fprintf(stdout, "The group left %s as they are: config sync says why.\n", plural(n, "file", "files"))
	}
	return 0
}

// saidSkilled is what a turn did, a line each, and apart what waits, which is the
// same at each cycle until something changes.
func saidSkilled(d station.Skilled) (done, notes []string) {
	for _, name := range slices.Sorted(maps.Keys(d.Out.Sent)) {
		done = append(done, fmt.Sprintf("sent %s, %s", skills.SaidName(name), plural(d.Out.Sent[name], "file", "files")))
	}
	for _, name := range d.Out.Dropped {
		done = append(done, fmt.Sprintf("deleted for every machine, as it is gone from here: %s", skills.SaidName(name)))
	}
	for _, n := range d.In.News {
		what := map[skills.Kind]string{
			skills.Came:    "came from another machine",
			skills.Changed: "changed on another machine, and so here",
			skills.Deleted: "deleted here, as it was on another machine (config skills --restore brings it back)",
			skills.Stays:   "deleted here, but changed on another machine, so it is back",
		}[n.Kind]
		if n.Runs {
			what += ", with programs that may run by themselves in every session"
		}
		done = append(done, fmt.Sprintf("%s: %s", what, skills.SaidName(n.Name)))
	}
	if why := d.Out.Again; why != "" {
		notes = append(notes, fmt.Sprintf("all the skills are met again, and none is deleted for it: %s", reasonSaid(why)))
	}
	waits := maps.Clone(d.Out.Waits)
	if d.InDone { // what the first half left may be done by now
		waits = maps.Clone(d.In.Waits)
		for name, why := range d.Out.Waits {
			if _, ok := waits[name]; !ok && !slices.ContainsFunc(d.In.News, func(n skills.News) bool { return n.Name == name }) {
				waits[name] = why
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(waits)) {
		notes = append(notes, fmt.Sprintf("waits, %s: %s", skills.SaidName(name), reasonSaid(waits[name])))
	}
	if d.Out.Late || d.In.Late {
		notes = append(notes, "the time ended before the last skill: the next cycle goes on")
	}
	if d.Err != nil {
		notes = append(notes, "nothing more is done of the skills now: "+reasonSaid(oneLine(d.Err)))
	}
	for _, name := range d.Updates.Brought {
		done = append(done, "brought up to date from its author: "+skills.SaidName(name))
	}
	if d.UpdatesErr != nil {
		notes = append(notes, "the skills' authors were not looked at: "+reasonSaid(oneLine(d.UpdatesErr)))
	}
	if why := d.Updates.Failed; why != "" {
		notes = append(notes, "the skills' authors were not all looked at: "+reasonSaid(why))
	}
	return done, notes
}

// sayUpdates says what was found of the skills' authors.
func sayUpdates(w io.Writer, r skills.UpdateReport) {
	for _, name := range slices.Sorted(maps.Keys(r.Newer)) {
		n := r.Newer[name]
		runs := ""
		if len(n.Held) > 0 {
			runs = "; " + reasonSaid(strings.Join(n.Held, "; "))
		}
		fmt.Fprintf(w, "Newer from its author: %s (%d files come, %d change, %d go%s): %s.%s\n", skills.SaidName(name), n.Come, n.Change, n.Gone, runs,
			reasonSaid(n.Waits), map[bool]string{true: " At the owner's word: config skills --update " + skills.SaidName(name), false: ""}[n.Waits != "" && !n.Never && !strings.Contains(n.Waits, "two days")])
	}
	for _, name := range slices.Sorted(slices.Values(r.Changed)) {
		fmt.Fprintf(w, "Changed here since its author's version came, so it is not brought up to date by itself: %s. At the owner's word: config skills --update %[1]s, which keeps what is here as a zip first\n", skills.SaidName(name))
	}
	for _, name := range slices.Sorted(maps.Keys(r.Gone)) {
		fmt.Fprintf(w, "Not looked for: %s: %s.\n", skills.SaidName(name), reasonSaid(r.Gone[name]))
	}
}

// skillsSay says how every skill stands.
func skillsSay(ctx context.Context, st station.Station, asJSON bool, stdout, stderr io.Writer) int {
	on, err := st.SkillsOn()
	if err != nil {
		return fail(stderr, err)
	}
	all, place, err := st.Skills(ctx)
	if err != nil {
		if errors.Is(err, station.ErrTwoFolders) || errors.Is(err, station.ErrFolderAway) {
			fmt.Fprintln(stderr, "ruki-station:", reasonSaid(oneLine(err)))
			return 1
		}
		return fail(stderr, err)
	}
	if asJSON {
		for i := range all {
			all[i].Name = skills.SaidName(all[i].Name)
			stays := map[string]string{}
			for p, why := range all[i].Stays {
				stays[skills.SaidPath(p)] = reasonSaid(why)
			}
			all[i].Stays, all[i].Waits = stays, reasonSaid(all[i].Waits)
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(struct {
			On     bool            `json:"on"`
			Folder string          `json:"folder"`
			Apart  []string        `json:"apart"`
			Skills []skills.Status `json:"skills"`
		}{on, place.Folder, append([]string{}, place.Apart...), all}); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	if !on {
		sayFirst(stdout, all, place)
		fmt.Fprintln(stdout, "The skills are not on here. At the owner's word: ruki-station config skills --on")
		return 0
	}
	alike, deleted := 0, []string{}
	var moves []string
	for _, s := range all {
		switch {
		case s.Next != "" && s.Next != skills.ToBeChosen:
			moves = append(moves, fmt.Sprintf("Is to %s in the next cycle: %s", s.Next, skills.SaidName(s.Name)))
		case s.Deleted && !s.Here:
			deleted = append(deleted, skills.SaidName(s.Name))
		case s.Waits == "" && s.Here && s.There:
			alike++
		}
	}
	fmt.Fprintf(stdout, "The skills in %s are kept alike with the group's: %d are.\n", place.Folder, alike)
	if len(place.Apart) > 0 {
		fmt.Fprintf(stdout, "Profiles that do not read it, so their sessions have none of these: %s.\n", strings.Join(place.Apart, ", "))
	}
	for _, m := range moves {
		fmt.Fprintln(stdout, m)
	}
	saySkillsWait(stdout, all)
	sayStays(stdout, all)
	if len(deleted) > 0 {
		fmt.Fprintf(stdout, "Deleted, and can be brought back (config skills --restore <skill>): %s\n", strings.Join(deleted, ", "))
	}
	if set, err := st.Updates(); err == nil {
		last, at := st.LastUpdates()
		switch {
		case set.InConflict:
			fmt.Fprintln(stdout, "Two machines say that they bring the skills' updates, so none does: config skills --updates here, on the one.")
		case set.Machine == "":
			fmt.Fprintln(stdout, "No machine brings the skills' updates (config skills --updates on).")
		case !at.IsZero():
			fmt.Fprintf(stdout, "The skills' authors were last looked at %s.\n", at.Format("2006-01-02 15:04"))
		}
		sayUpdates(stdout, last)
	}
	return 0
}

// runCycle runs one cycle of the group of g, with the skills' turn around the
// config group's.
func runCycle(ctx context.Context, g rootedCmd, st station.Station, o station.WorkspaceOptions, began time.Time) (reconcile.WorkspaceReport, station.Skilled, error) {
	if g.name == configCmd.name {
		return st.ConfigSync(ctx, o, began)
	}
	r, err := g.of(st).WorkspaceSync(ctx, o)
	return r, station.Skilled{}, err
}

// skillsLoop says and logs what a cycle did of the skills.
func skillsLoop(d station.Skilled, logPath string, stdout, stderr io.Writer) {
	if !d.On {
		return
	}
	done, notes := saidSkilled(d)
	for _, l := range slices.Concat(done, notes) {
		fmt.Fprintf(stdout, "Skills: %s\n", l)
	}
	if logPath == "" {
		return
	}
	if err := (cycleLog{path: logPath, limit: logLimit}).recordSettings(time.Now(), "skills", done, notes); err != nil {
		fmt.Fprintln(stderr, "ruki-station: the log could not be kept:", err)
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
