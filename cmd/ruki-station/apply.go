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
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/apply"
	core "github.com/Danielrp551/ruki-station/internal/render"
	"github.com/Danielrp551/ruki-station/internal/station"
)

const applyUsage = `usage: ruki-station config apply --profile <id> [--preview] [--json] [--meet] [--take <name>=live|declared|keep]... [--claude <claude.exe>]
       ruki-station config apply --profile <id> --show <name> [--claude <claude.exe>] | --log [--json] | --widens [--json]
       ruki-station config apply --profile <id> --undo <capture> [--force]
       ruki-station config apply --profile <id> --repair [--preview] [--json] [--force] [--alone]
       ruki-station config apply --enable <id> | --disable <id>
       ruki-station config apply --hold-widening on|off
       ruki-station config apply --hold-received on|off
`

// takeFlag are the answers given, by the name of what each is for.
type takeFlag map[string]core.Take

func (t takeFlag) String() string { return "" }

func (t takeFlag) Set(v string) error {
	name, answer, _ := strings.Cut(v, "=")
	take, ok := map[string]core.Take{"live": core.TakeLive, "declared": core.TakeDeclared, "keep": core.TakeKeep}[answer]
	if !ok || name == "" {
		return errors.New("it is <name>=live, <name>=declared or <name>=keep")
	}
	if was, ok := t[name]; ok && was != take {
		return fmt.Errorf("%s is answered twice, each time otherwise", name)
	}
	t[name] = take
	return nil
}

// applyArgs are config apply's flags. way is the flag that says what is asked
// for, "" for an apply.
type applyArgs struct {
	way                                string
	profile, show, undo, claude        string
	widening, received                 string
	enable, disable                    string
	preview, asJSON, meet, log, repair bool
	widens                             bool
	force, alone                       bool
	take                               takeFlag
}

func parseApply(args []string, stderr io.Writer) (applyArgs, bool) {
	a := applyArgs{take: takeFlag{}}
	fs := flag.NewFlagSet("config apply", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	fs.StringVar(&a.profile, "profile", "", "the profile")
	fs.BoolVar(&a.preview, "preview", false, "say what it would do, changing nothing")
	fs.BoolVar(&a.asJSON, "json", false, "say it as JSON")
	fs.BoolVar(&a.meet, "meet", false, "take on a profile that has a settings file of its own already")
	fs.Var(a.take, "take", "answer what waits")
	fs.StringVar(&a.show, "show", "", "say what each side has of what waits")
	fs.BoolVar(&a.log, "log", false, "list what was published from this machine")
	fs.BoolVar(&a.widens, "widens", false, "say what the group gives the profile that widens what it may do")
	fs.StringVar(&a.undo, "undo", "", "take a capture back")
	fs.BoolVar(&a.repair, "repair", false, "make the settings file again")
	fs.BoolVar(&a.force, "force", false, "do it over what changed since")
	fs.BoolVar(&a.alone, "alone", false, "with --repair, with no copy that reads")
	fs.StringVar(&a.claude, "claude", "", "the real Claude Code")
	fs.StringVar(&a.enable, "enable", "", "have the scheduled cycle do it for this profile")
	fs.StringVar(&a.disable, "disable", "", "have it not")
	fs.StringVar(&a.widening, "hold-widening", "", "on or off")
	fs.StringVar(&a.received, "hold-received", "", "on or off")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return a, false
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	// What each way of it takes, beside itself, and whether it was given what
	// it needs: one given empty, or as false, is no apply.
	ways := map[string]struct {
		takes []string
		given bool
	}{
		"enable":        {nil, a.enable != ""},
		"disable":       {nil, a.disable != ""},
		"hold-widening": {nil, a.widening == "on" || a.widening == "off"},
		"hold-received": {nil, a.received == "on" || a.received == "off"},
		"show":          {[]string{"profile", "claude"}, a.show != ""},
		"log":           {[]string{"profile", "json"}, a.log},
		"widens":        {[]string{"profile", "json"}, a.widens},
		"undo":          {[]string{"profile", "force"}, a.undo != ""},
		"repair":        {[]string{"profile", "preview", "force", "alone", "json"}, a.repair},
		"":              {[]string{"profile", "preview", "json", "meet", "take", "claude"}, true},
	}
	for name := range ways {
		if set[name] {
			a.way = name // of two, either takes not the other
		}
	}
	for name := range set {
		if name != a.way && !slices.Contains(ways[a.way].takes, name) {
			return a, false
		}
	}
	return a, ways[a.way].given && (a.profile != "") == slices.Contains(ways[a.way].takes, "profile")
}

// applyRun brings a profile's settings file and what the config group
// declares of it together (design 35, step 14e).
func applyRun(args []string, stdout, stderr io.Writer) int {
	a, ok := parseApply(args, stderr)
	if !ok {
		fmt.Fprint(stderr, applyUsage)
		return 2
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	st.Waiting = waitingSaid(configCmd, stderr)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	switch {
	case strings.HasPrefix(a.way, "hold-"):
		return applyHold(ctx, st, a, stdout, stderr)
	case a.way == "enable":
		return applyLoop(ctx, st, a.enable, true, stdout, stderr)
	case a.way == "disable":
		return applyLoop(ctx, st, a.disable, false, stdout, stderr)
	}
	program := st.ClaudeCode()
	if a.claude != "" {
		if program, err = filepath.Abs(a.claude); err != nil {
			return fail(stderr, err)
		}
	}
	r, err := st.ProfileRun(a.profile, program)
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	r.Waiting = func() {
		fmt.Fprintln(stderr, "Another config apply is at this profile, the scheduled cycle's maybe: this waits for it, under a minute.")
	}
	switch a.way {
	case "log":
		return applyLog(r, a.asJSON, stdout, stderr)
	case "widens":
		return applyWidens(r, a.asJSON, stdout, stderr)
	case "undo":
		return applyUndo(ctx, r, a, stdout, stderr)
	case "repair":
		return applyRepair(ctx, r, a, stdout, stderr)
	}
	if d, ok := r.Doctor.(apply.Claude); ok {
		if err := d.Native(); err != nil {
			r.Doctor = nil
			if a.way == "" {
				fmt.Fprintf(stderr, "ruki-station: %v: nothing is written into the settings file (--claude names it)\n", err)
			}
		}
	}
	if a.way == "show" {
		return applyShow(ctx, r, a.show, stdout, stderr)
	}
	first, err := r.FirstOver()
	if err != nil {
		return fail(stderr, err)
	}
	if first && !a.meet {
		if on, ok, err := st.AdoptedOn(a.profile); err != nil {
			return fail(stderr, err)
		} else if ok {
			fmt.Fprintf(stderr, "ruki-station: %s was there before the config group's settings were ever applied to it. This machine adopted the profile on %s: with --meet (and --preview to see it first), what the group changed since is written, what is new in the file is published, and what is not as it was adopted waits for a word.\n", r.File, on.Local().Format(time.DateOnly))
			return 1
		}
		fmt.Fprintf(stderr, "ruki-station: %s was there before the config group's settings were ever applied to it. With --meet (and --preview to see it first), what only it has stays its own, what it says otherwise waits for a word, and the rest of what the group declares is written.\n", r.File)
		return 1
	}
	r.Policy.Take = a.take
	again := applyCommand(r.ID)
	if a.claude != "" {
		again += ` --claude "` + program + `"`
	}
	var res apply.Result
	if a.preview {
		res, err = r.Preview(ctx)
	} else {
		res, err = r.Apply(ctx)
	}
	if errors.Is(err, core.ErrTake) {
		fmt.Fprintf(stderr, "ruki-station: %v: nothing was done. See what waits now: %s --preview\n", err, again)
		return 1
	}
	if errors.Is(err, core.ErrDamaged) {
		fmt.Fprintf(stderr, "ruki-station: %v\nNothing is written into it, nor published. %s\n", err, mend(r))
		return 1
	}
	if err != nil {
		// What was done before it stays done, and the next run goes on.
		switch did := len(res.Captured)+len(res.Wrote)+len(res.Resumed) > 0; {
		case did && a.asJSON:
			sayJSON(stdout, stderr, applied(r, res, false))
		case did:
			sayApplied(stdout, r, res, false, again)
		}
		return workspaceFail(configCmd, stderr, err)
	}
	if !a.preview {
		if err := st.KeepEntry(r, res.Entry); err != nil {
			fmt.Fprintln(stderr, "ruki-station:", err)
		}
	}
	if a.asJSON {
		return sayJSON(stdout, stderr, applied(r, res, a.preview))
	}
	sayApplied(stdout, r, res, a.preview, again)
	return 0
}

// mend says how a settings file that does not read is mended.
func mend(r apply.Run) string {
	if !r.Known() {
		return "It was never applied, so there is nothing to make it again from: it is mended by hand."
	}
	return "To make it again as it was: " + applyCommand(r.ID) + " --repair --preview, then without --preview"
}

func applyCommand(id string) string { return "ruki-station config apply --profile " + id }

func sayJSON(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fail(stderr, err)
	}
	return 0
}

// waiting is one thing that waits, or stays here, as it is said.
type waiting struct {
	Name  string   `json:"name"`
	Of    string   `json:"of"`
	Why   string   `json:"why"`
	Since string   `json:"since,omitempty"`
	Found []string `json:"looksLike,omitempty"`
}

func waits(list []core.Held) []waiting {
	out := []waiting{}
	for _, h := range list {
		out = append(out, waiting{Name: h.ID(), Of: h.Name(), Why: string(h.Why), Since: string(h.Since), Found: h.Found})
	}
	return out
}

// published is a setting that went, or would go, into a layer.
type published struct {
	Capture string `json:"capture,omitempty"` // what --undo takes
	Of      string `json:"of"`
	Where   string `json:"where"`
	Gone    bool   `json:"gone,omitempty"`
}

// written is a setting of the group's that went, or would go, into the file,
// or, Gone, out of it.
type written struct {
	Of   string `json:"of"`
	Gone bool   `json:"gone,omitempty"`
}

// appliedJSON is what config apply found and did, with no value of any
// setting in it, nor the text of any rule.
type appliedJSON struct {
	Profile   string      `json:"profile"`
	File      string      `json:"file"`
	Preview   bool        `json:"preview"`
	Lost      []string    `json:"lost,omitempty"`
	Writes    []written   `json:"writes"`
	Publishes []published `json:"publishes"`
	Resumed   []written   `json:"publishedBefore,omitempty"` // by a run that did not end
	Waits     []waiting   `json:"waits"`
	Own       []waiting   `json:"own"`
	NotDone   []waiting   `json:"notDone,omitempty"`
	Late      []string    `json:"late,omitempty"`
	Apart     []string    `json:"notCompared,omitempty"`
	Unseen    []string    `json:"notShownToClaudeCode,omitempty"`
	Unchecked string      `json:"unchecked,omitempty"`
	NoRecords string      `json:"pluginsNotRead,omitempty"`
	Problems  int         `json:"claudeCodeRefuses,omitempty"`
	Copy      string      `json:"copy,omitempty"`
	Notices   string      `json:"noticesEntry,omitempty"`
}

func applied(r apply.Run, res apply.Result, preview bool) appliedJSON {
	out := appliedJSON{Profile: r.ID, File: r.File, Preview: preview, Lost: res.Plan.Gone, Writes: []written{}, Publishes: []published{},
		Waits: waits(res.Plan.Held), Own: waits(res.Plan.Kept), NotDone: waits(res.Plan.Untaken), Late: res.Late, Unseen: res.Unseen,
		Problems: len(res.Problems), Copy: res.Copy, Notices: saidEntry(res.Entry, preview)}
	wrote := res.Wrote
	if preview {
		wrote = res.Plan.Wrote
		for _, c := range res.Plan.Captures {
			out.Publishes = append(out.Publishes, published{Of: core.Name(c.Pointer), Where: where(c.Level), Gone: c.New == ""})
		}
	}
	for _, c := range res.Captured {
		out.Publishes = append(out.Publishes, published{Capture: c.ID, Of: c.Name(), Where: where(levelOf(c.Layer)), Gone: c.New == ""})
	}
	for _, ptr := range wrote {
		out.Writes = append(out.Writes, written{Of: core.Name(ptr), Gone: res.Plan.State.Base[ptr] == ""})
	}
	for _, ptr := range res.Resumed {
		out.Resumed = append(out.Resumed, written{Of: core.Name(ptr)})
	}
	for _, ptr := range res.Plan.Apart {
		out.Apart = append(out.Apart, core.Name(ptr))
	}
	if res.Unchecked != nil {
		out.Unchecked = res.Unchecked.Error()
	}
	if res.NoRecords != nil {
		out.NoRecords = unreadSaid(res.NoRecords)
	}
	return out
}

// saidEntry says what became of the entry that tells a session what waits.
func saidEntry(d apply.EntryDone, preview bool) string {
	would := func(done, planned string) string {
		if preview {
			return planned
		}
		return done
	}
	switch d {
	case apply.EntryPut:
		return would("put in the file", "would be put in the file")
	case apply.EntryTaken:
		return would("taken out of the file", "would be taken out of the file")
	case apply.EntryGoes:
		return "not put back any more today: it keeps going, most likely as a session writes an old copy of the settings"
	case apply.EntryRefused:
		return "not put in the file: Claude Code does not take it with it, or cannot be asked"
	case apply.EntryOdd:
		return "left as it is: the hooks of a session's start are no list in the file"
	case apply.EntryLeft:
	}
	return ""
}

// levelOf is the layer a file of the config root is.
func levelOf(rel string) core.Level {
	switch {
	case strings.HasPrefix(rel, "machines/"):
		return core.Machine
	case strings.HasPrefix(rel, "shared/"):
		return core.Shared
	}
	return core.Profile
}

func where(l core.Level) string {
	switch l {
	case core.Machine:
		return "this machine's layer"
	case core.Shared:
		return "every profile, on every machine"
	case core.Profile:
	}
	return "every machine"
}

// sayApplied says it for a person, or for Claude to say to them. again is the
// command that looks at the same, with the same Claude Code.
func sayApplied(w io.Writer, r apply.Run, res apply.Result, preview bool, again string) {
	v := applied(r, res, preview)
	would := func(done, preview string) string {
		if v.Preview {
			return preview
		}
		return done
	}
	fmt.Fprintf(w, "%s and what the config group declares of the profile %s%s.\n", v.File, v.Profile, would("", "; nothing is changed"))
	if len(v.Writes) > 0 {
		fmt.Fprintf(w, "\n%s into the file (%d):\n", would("Written", "Would be written"), len(v.Writes))
		sayCounted(w, v.Writes)
		if sessionOf(r) {
			fmt.Fprintln(w, "  This session runs in that profile: its permissions and hooks change at once.")
		}
	}
	if len(v.Publishes) > 0 {
		fmt.Fprintf(w, "\n%s from here (%d), for the next config cycle to send:\n", would("Published", "Would be published"), len(v.Publishes))
		for _, p := range v.Publishes {
			name, gone := "", ""
			if p.Capture != "" {
				name = p.Capture + "  "
			}
			if p.Gone {
				gone = ", gone"
			}
			fmt.Fprintf(w, "  %s%s%s (%s)\n", name, p.Of, gone, p.Where)
		}
		if !v.Preview {
			fmt.Fprintf(w, "  Any of them is taken back with %s --undo <its name>.\n", applyCommand(v.Profile))
		}
	}
	if len(v.Resumed) > 0 {
		fmt.Fprintf(w, "\nPublished from here by an earlier run, which did not end (%d; %s --log has the names):\n", len(v.Resumed), applyCommand(v.Profile))
		sayCounted(w, v.Resumed)
	}
	if len(v.Lost) > 0 {
		fmt.Fprintf(w, "\nThe file lost most of what it held (%d): %s.\nNothing is written into it, nor published of it, until it is settled. One of:\n", len(v.Lost), firstOf(v.Lost))
		fmt.Fprintf(w, "  %s --repair --preview   to make it again as it was (then without --preview)\n", applyCommand(v.Profile))
		fmt.Fprintf(w, "  %s --take %s=live   if it was meant: what is gone goes away on every machine\n", again, v.Waits[0].Name)
		sayNotDone(w, v)
		return
	}
	if v.Notices != "" {
		fmt.Fprintf(w, "\nThe entry that tells this profile's sessions what waits (ruki-station notices): %s.\n", v.Notices)
	}
	if len(v.Writes)+len(v.Publishes)+len(v.Resumed)+len(v.Waits)+len(v.Own)+len(v.NotDone)+len(v.Late)+len(v.Notices) == 0 {
		fmt.Fprintln(w, "They say the same: nothing to do.")
	}
	if len(v.Waits) > 0 {
		fmt.Fprintf(w, "\nWaiting for a word (%d):\n", len(v.Waits))
		sayWaits(w, v.Waits)
		fmt.Fprintf(w, "  Say what each is with %s --show <name>, and answer with --take <name>=<answer> there, as many as there are:\n", again)
		fmt.Fprintln(w, "    live      as it is in the file, for every machine\n    declared  as the group has it, in the file\n    keep      each stays as it is, and it is not asked again")
		if slices.ContainsFunc(v.Waits, func(h waiting) bool { return h.Why == string(core.InConflict) }) {
			fmt.Fprintln(w, "  One in conflict in the group has no single value there: --show says the command that tells them apart and settles it.")
		}
	}
	sayNotDone(w, v)
	if len(v.Own) > 0 {
		fmt.Fprintf(w, "\nKept as it is on this machine (%d):\n", len(v.Own))
		sayWaits(w, v.Own)
	}
	if len(v.Apart) > 0 {
		fmt.Fprintf(w, "\nLeft as it is, as it cannot be compared: %s.\n", firstOf(v.Apart))
	}
	if v.Unchecked != "" {
		fmt.Fprintf(w, "\nClaude Code could not check the file, so nothing is written into it: %s.\n", v.Unchecked)
	}
	if v.NoRecords != "" {
		fmt.Fprintf(w, "\nIts plugins and marketplaces were not looked at: %s\n", v.NoRecords)
	}
	if v.Problems > 0 {
		fmt.Fprintln(w, "\nClaude Code would refuse some of it, which waits: an update of it is asked again.")
	}
	if len(v.Unseen) > 0 {
		fmt.Fprintf(w, "\nWritten without Claude Code's check, as it runs what it is shown: %s.\n", firstOf(v.Unseen))
	}
	if v.Copy != "" {
		fmt.Fprintf(w, "\nWhat the file held is in %s.\n", v.Copy)
	}
}

// sayNotDone says the answers nothing came of.
func sayNotDone(w io.Writer, v appliedJSON) {
	if len(v.NotDone) > 0 {
		fmt.Fprintf(w, "\nAnswered, and not done (%d):\n", len(v.NotDone))
		sayWaits(w, v.NotDone)
	}
	if len(v.Late) > 0 {
		fmt.Fprintf(w, "\nAnswered for what changed meanwhile, so nothing was done of it: %s.\n", strings.Join(v.Late, ", "))
	}
}

func sayWaits(w io.Writer, list []waiting) {
	for _, h := range list {
		found := ""
		if len(h.Found) > 0 && h.Why != string(core.LooksSecret) {
			found = "; it looks like a secret"
		}
		fmt.Fprintf(w, "  %s  %s: %s%s\n", h.Name, h.Of, h.Why, found)
	}
}

// sayCounted lists what is written, those said the same counted.
func sayCounted(w io.Writer, list []written) {
	count := map[string]int{}
	for _, v := range list {
		if v.Gone {
			v.Of += ", taken out"
		}
		count[v.Of]++
	}
	for _, n := range slices.Sorted(maps.Keys(count)) {
		if count[n] > 1 {
			fmt.Fprintf(w, "  %s (%d)\n", n, count[n])
		} else {
			fmt.Fprintf(w, "  %s\n", n)
		}
	}
}

// firstOf says the first of names, and how many more there are.
func firstOf(names []string) string {
	if len(names) <= listed {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:listed], ", "), len(names)-listed)
}

// sessionOf tells whether this command runs in a session of the profile.
func sessionOf(r apply.Run) bool {
	if os.Getenv("CLAUDECODE") == "" {
		return false
	}
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		dir = filepath.Join(home, ".claude")
	}
	a, errA := os.Stat(dir) //nolint:gosec // G703: the session's own folder, compared and no more
	b, errB := os.Stat(filepath.Dir(r.File))
	return errA == nil && errB == nil && os.SameFile(a, b)
}

// typed is a pointer any shell hands over as it is, once it has no slash
// first: Git Bash takes one that has for a path of its own.
var typed = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)

func applyShow(ctx context.Context, r apply.Run, name string, stdout, stderr io.Writer) int {
	s, err := r.Show(ctx, name)
	if errors.Is(err, core.ErrSecret) {
		fmt.Fprintf(stdout, "%s  %s: %s.\nWhat each side has is not shown: it looks like a secret.\n", name, s.Name(), s.Why)
		return 0
	}
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	fmt.Fprintf(stdout, "%s  %s: %s.\n", name, s.Name(), s.Why)
	switch {
	case len(s.Gone) > 0:
		fmt.Fprintf(stdout, "  it has not any more (%d): %s\n", len(s.Gone), firstOf(s.Gone))
	case s.Conflict != "" && typed.MatchString(s.Pointer) && core.Name(s.Pointer) == s.Pointer:
		fmt.Fprintf(stdout, "  in the file: %s\n  in the group: in conflict; its values: ruki-station config resolve %s %s --show\n", orNothing(s.Live), s.Conflict, s.Pointer[1:])
	case s.Conflict != "":
		fmt.Fprintf(stdout, "  in the file: %s\n  in the group: in conflict, in %s\n", orNothing(s.Live), s.Conflict)
	default:
		fmt.Fprintf(stdout, "  in the file: %s\n  in the group: %s\n", orNothing(s.Live), orNothing(s.Declared))
	}
	return 0
}

// logged is a capture, as --log says it.
type logged struct {
	Capture string    `json:"capture"`
	At      time.Time `json:"at"`
	Of      string    `json:"of"`
	Where   string    `json:"where"`
	Gone    bool      `json:"gone,omitempty"`
}

func applyLog(r apply.Run, asJSON bool, stdout, stderr io.Writer) int {
	all, err := r.Captures()
	if err != nil {
		return fail(stderr, err)
	}
	out := []logged{}
	for _, c := range slices.Backward(all) {
		out = append(out, logged{Capture: c.ID, At: c.At, Of: c.Name(), Where: where(levelOf(c.Layer)), Gone: c.New == ""})
	}
	if asJSON {
		return sayJSON(stdout, stderr, out)
	}
	if path := r.Before(); path != "" {
		fmt.Fprintf(stdout, "The settings file as it was before any of this: %s\n", path)
	}
	if len(out) == 0 {
		fmt.Fprintf(stdout, "Nothing of the profile %s was published from this machine.\n", r.ID)
		return 0
	}
	fmt.Fprintf(stdout, "Published from this machine of the profile %s, the newest first:\n", r.ID)
	for i, c := range out {
		if i == 50 {
			fmt.Fprintf(stdout, "  and %d more (--json lists them all)\n", len(out)-i)
			break
		}
		gone := ""
		if c.Gone {
			gone = ", gone"
		}
		fmt.Fprintf(stdout, "  %s  %s  %s%s (%s)\n", c.Capture, c.At.Local().Format(time.DateTime), c.Of, gone, c.Where)
	}
	return 0
}

func applyUndo(ctx context.Context, r apply.Run, a applyArgs, stdout, stderr io.Writer) int {
	c, err := r.Undo(ctx, a.undo, a.force)
	switch {
	case errors.Is(err, apply.ErrNoCapture):
		fmt.Fprintf(stderr, "ruki-station: nothing was published from here by that name: see %s --log\n", applyCommand(r.ID))
		return 1
	case errors.Is(err, apply.ErrSince):
		fmt.Fprintf(stderr, "ruki-station: %v. With --force it is taken back over that\n", err)
		return 1
	case err != nil:
		return workspaceFail(configCmd, stderr, err)
	}
	fmt.Fprintf(stdout, "%s is as it was before %s, in the config root: the next config cycle publishes it, and it is taken back in turn with --undo %s.\n", c.Name(), a.undo, c.ID)
	if c.New == "" && core.LooksSecretAt(c.Pointer, c.Old) {
		fmt.Fprintln(stdout, "It looks like a secret, so this machine's file keeps it as its own.")
	} else {
		fmt.Fprintf(stdout, "Into this machine's file it goes with %s.\n", applyCommand(r.ID))
	}
	return 0
}

// repaired is what --repair found and did.
type repaired struct {
	Profile  string   `json:"profile"`
	File     string   `json:"file"`
	Preview  bool     `json:"preview"`
	Missing  []string `json:"missing"`
	Dropped  []string `json:"dropped"`
	Copy     string   `json:"newestCopy,omitempty"`
	Replaced string   `json:"replaced,omitempty"`
}

func applyRepair(ctx context.Context, r apply.Run, a applyArgs, stdout, stderr io.Writer) int {
	res, err := r.Repair(ctx, a.alone, a.force, a.preview)
	switch {
	case errors.Is(err, core.ErrNoCopy):
		if a.alone {
			fmt.Fprintf(stderr, "ruki-station: %v, and what was last applied is not known: there is nothing to make it again from.\n", err)
		} else {
			fmt.Fprintf(stderr, "ruki-station: %v. With --alone it is made from what was last applied, without what was this machine's own.\n", err)
		}
		return 1
	case errors.Is(err, apply.ErrWhole):
		fmt.Fprintf(stderr, "ruki-station: %v (--force takes it back to how the last run left it)\n", err)
		return 1
	case err != nil:
		return workspaceFail(configCmd, stderr, err)
	}
	v := repaired{Profile: r.ID, File: r.File, Preview: a.preview, Missing: append([]string{}, res.Missing...), Dropped: append([]string{}, res.Dropped...),
		Copy: res.Copy, Replaced: res.Replaced}
	if a.asJSON {
		return sayJSON(stdout, stderr, v)
	}
	if a.preview {
		fmt.Fprintf(stdout, "%s would be made again as the last run left it; nothing is changed.\n", v.File)
	} else {
		fmt.Fprintf(stdout, "%s is made again as the last run left it. What the group changed since goes in with %s.\n", v.File, applyCommand(r.ID))
	}
	if len(v.Missing) > 0 {
		fmt.Fprintf(stdout, "No copy has (%d): %s.\n", len(v.Missing), firstOf(v.Missing))
	}
	if len(v.Dropped) > 0 {
		fmt.Fprintf(stdout, "There now, and not in it (%d): %s.\n", len(v.Dropped), firstOf(v.Dropped))
	}
	if v.Replaced != "" {
		fmt.Fprintf(stdout, "What was there is in %s.\n", v.Replaced)
	}
	return 0
}

func applyHold(ctx context.Context, st station.Station, a applyArgs, stdout, stderr io.Writer) int {
	name, value, what := "holdWidening", a.widening, "A change made on this machine that widens what a profile may do"
	if a.way == "hold-received" {
		name, value, what = "holdReceived", a.received, "A change received from the group that widens what a profile may do"
	}
	if err := st.HoldConfig(ctx, name, value == "on"); err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	switch {
	case value == "off":
		fmt.Fprintf(stdout, "%s goes on by itself from now on, as any other; what waits for that now goes with the next config apply.\n", what)
	case a.way == "hold-received":
		fmt.Fprintf(stdout, "%s waits for a word from now on, but for a profile's first apply, whose preview says it.\n", what)
	default:
		fmt.Fprintf(stdout, "%s waits for a word from now on.\n", what)
	}
	return 0
}

// applyLoop says whether this machine's scheduled config cycle does it for a
// profile, after each one that ends well.
func applyLoop(ctx context.Context, st station.Station, id string, on bool, stdout, stderr io.Writer) int {
	changed, err := st.SetLoop(ctx, id, on)
	if errors.Is(err, station.ErrNeverApplied) {
		fmt.Fprintf(stderr, "ruki-station: the scheduled cycle goes on with a profile a person took on: first %s --preview, and then without --preview\n", applyCommand(id))
		return 1
	}
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	now := map[bool]string{true: "already", false: "from now on"}[!changed]
	if on {
		fmt.Fprintf(stdout, "The settings of the profile %s are brought together with the group's by this machine's scheduled config cycle, after each one (%s). What waits for a word still waits, and each change it publishes is in the cycle's log.\n", id, now)
		if err := (apply.Claude{Exe: st.ClaudeCode()}).Native(); err != nil {
			fmt.Fprintf(stdout, "It writes nothing into the file until Claude Code is where it looks for it, to check that first: %v.\n", err)
		}
	} else {
		fmt.Fprintf(stdout, "The settings of the profile %s are left to %s on this machine (%s).\n", id, applyCommand(id), now)
		if yes, err := st.ServersSaidYes(id); err == nil && yes {
			fmt.Fprintf(stdout, "Its MCP servers go on being kept alike, by a word of their own: ruki-station config mcp --give-back %s ends that.\n", id)
		}
	}
	return 0
}

// sayStandings says how the settings of each profile applied here stand, in
// config status: when they were, what waits, or what keeps them from it.
func sayStandings(w io.Writer, st station.Station) {
	ids, err := st.Applied()
	if err != nil {
		fmt.Fprintf(w, "Settings of the profiles: %v\n", err)
	}
	loop, err := st.Looping()
	if err != nil && !errors.Is(err, station.ErrNotSetUp) {
		fmt.Fprintf(w, "Settings brought together by the scheduled cycle: %v\n", err)
	}
	for _, id := range loop {
		if !slices.Contains(ids, id) {
			fmt.Fprintf(w, "Settings of %s: the scheduled cycle is to bring them together, and they were never applied whole here, or it is not remembered: see %s --preview\n", id, applyCommand(id))
		}
	}
	for _, id := range ids {
		r, err := st.ProfileRun(id, st.ClaudeCode())
		if err != nil {
			fmt.Fprintf(w, "Settings of %s: %v\n", id, err)
			continue
		}
		s, err := r.Stand()
		when := "applied " + s.Applied.Local().Format(time.DateTime)
		if slices.Contains(loop, id) {
			when += ", by the scheduled cycle after each one"
		}
		if s.Applied.IsZero() {
			when = "not applied whole yet"
		}
		fmt.Fprintf(w, "Settings of %s: ", id)
		switch {
		case err != nil:
			fmt.Fprintf(w, "%v\n", err)
		case s.Plan.Lost():
			fmt.Fprintf(w, "the file lost most of what it held: see %s --preview\n", applyCommand(id))
		default:
			fmt.Fprintf(w, "%s; %d to write, %d to publish, %d waiting for a word%s\n", when,
				len(s.Plan.Wrote), len(s.Plan.Captures), len(s.Plan.Held), map[bool]string{true: " (" + applyCommand(id) + " --preview)"}[len(s.Plan.Held) > 0])
		}
	}
}
