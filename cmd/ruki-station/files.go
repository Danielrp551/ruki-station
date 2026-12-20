package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/carried"
	"github.com/Danielrp551/ruki-station/internal/station"
)

const filesUsage = "usage: ruki-station config files [--json]\n" +
	"       ruki-station config files --preview <profile> | --apply <profile> | --disable <profile>\n" +
	"       ruki-station config files --take <code>=mine|group|apart [--take ...]\n"

// takes are the answers of a command, by code.
type takes map[string]carried.Answer

func (t takes) String() string { return "" }

func (t takes) Set(v string) error {
	code, side, _ := strings.Cut(v, "=")
	a, ok := map[string]carried.Answer{"mine": carried.TakeMine, "group": carried.TakeGroup, "apart": carried.TakeApart}[side]
	if _, twice := t[code]; !ok || code == "" || twice {
		return errors.New("<code>=mine, group or apart, each code once")
	}
	t[code] = a
	return nil
}

// filesRun says how the files that this machine's profiles carry stand with the
// group's, and does what the owner asks of them (design 61).
func filesRun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config files", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "say it as JSON")
	preview := fs.String("preview", "", "what keeping a profile's files alike would do, changing nothing")
	apply := fs.String("apply", "", "keep a profile's files alike with the group's from now on")
	disable := fs.String("disable", "", "keep a profile's files alike no more")
	take := takes{}
	fs.Var(take, "take", "settle what waits: <code>=mine, group or apart")
	usage := func() int { fmt.Fprint(stderr, filesUsage); return 2 }
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return usage()
	}
	ways := 0
	for _, on := range []bool{*asJSON, *preview != "", *apply != "", *disable != "", len(take) > 0} {
		if on {
			ways++
		}
	}
	if ways > 1 || ways == 0 && len(args) > 0 {
		return usage()
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	st.Waiting = waitingSaid(configCmd, stdout)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	c := filesCmd{st: st, stdout: stdout, stderr: stderr}
	switch {
	case *apply != "":
		return c.apply(ctx, *apply)
	case *disable != "":
		return c.disable(*disable)
	case len(take) > 0:
		return c.take(ctx, take)
	}
	return c.look(ctx, *preview, *asJSON)
}

type filesCmd struct {
	st             station.Station
	stdout, stderr io.Writer
}

func (c filesCmd) say(format string, a ...any) { fmt.Fprintf(c.stdout, format+"\n", a...) }

// fileJSON is a file that is not alike, for a program.
type fileJSON struct {
	Path   string `json:"path"`
	Does   string `json:"does"`
	Why    string `json:"why,omitempty"`
	Code   string `json:"code,omitempty"`
	Runs   bool   `json:"mayRun,omitempty"`
	Secret bool   `json:"looksSecret,omitempty"`
}

type filesJSON struct {
	Profile string     `json:"profile"`
	On      bool       `json:"on"`
	Alike   int        `json:"alike"`
	Files   []fileJSON `json:"files"`
	Error   string     `json:"error,omitempty"`
}

// fileDoes is each step in a word.
var fileDoes = map[carried.What]string{carried.Remember: "alike", carried.Forget: "gone", carried.Publish: "send", carried.Drop: "send gone",
	carried.Write: "write", carried.Remove: "take out", carried.PutBack: "put back", carried.Wait: "wait", carried.Later: "later", carried.Leave: "leave"}

// look says how the files stand: of the profile only, or of every one.
func (c filesCmd) look(ctx context.Context, only string, asJSON bool) int {
	now, err := c.st.FilesNow(ctx)
	if err != nil {
		return workspaceFail(configCmd, c.stderr, err)
	}
	if only != "" {
		if now = slices.DeleteFunc(now, func(n station.FilesNow) bool { return n.ID != only }); len(now) == 0 {
			return c.failed(station.ErrNoProfile)
		}
	}
	if asJSON {
		return sayJSON(c.stdout, c.stderr, filesSaidJSON(now))
	}
	code := 0
	for _, n := range now {
		switch {
		case n.Err != nil:
			c.say("%s: %s", n.ID, oneLine(n.Err))
			code = 1
			continue
		case !n.Yes.IsZero():
			c.say("%s: its files are kept alike with the group's: %d alike.", n.ID, n.Result.Alike)
		case len(n.Result.Steps) == 0:
			c.say("%s: it carries no file, and the group has none for it.", n.ID)
			continue
		default:
			c.say("%s: its files are not kept alike. At a yes:", n.ID)
		}
		for _, s := range n.Result.Steps {
			c.say("  %s", fileWould(s, !n.Yes.IsZero()))
		}
		if n.Yes.IsZero() {
			c.say("  From now on, and in every cycle, what changes on one side goes to the other: config files --apply %s", n.ID)
		}
	}
	return code
}

func filesSaidJSON(now []station.FilesNow) []filesJSON {
	out := []filesJSON{}
	for _, n := range now {
		p := filesJSON{Profile: n.ID, On: !n.Yes.IsZero(), Alike: n.Result.Alike, Files: []fileJSON{}}
		if n.Err != nil {
			p.Error = oneLine(n.Err)
		}
		for _, s := range n.Result.Steps {
			f := fileJSON{Path: s.Path, Does: fileDoes[s.What], Why: string(s.Why), Runs: s.Runs, Secret: s.Secret}
			if s.Takes() && p.On {
				f.Code = s.Code
			}
			p.Files = append(p.Files, f)
		}
		out = append(out, p)
	}
	return out
}

func fileName(s carried.Step) string { return printable(s.Path) }

// answers are those that it takes.
func answers(s carried.Step) string {
	var out []string
	switch {
	case s.Why == carried.Copy:
		return fmt.Sprintf("To let the other versions go, with a copy kept here: config files --take %s=group", s.Code)
	case s.Why == carried.Refused, !s.Here && s.Why != carried.ManyGone:
	case s.Here:
		out = append(out, "mine")
	default:
		out = append(out, "mine (it goes from every machine)")
	}
	switch {
	case s.Why == carried.InConflict: // it would be written with both texts in it
	case s.There:
		out = append(out, "group")
	default:
		out = append(out, "group (it goes from here)")
	}
	if s.Why != carried.KeptApart {
		out = append(out, "apart")
	}
	return fmt.Sprintf("config files --take %s=%s", s.Code, strings.Join(out, " | "))
}

// fileWould is what is to be done of a file, and the answers that it takes, once
// its profile has a yes.
func fileWould(s carried.Step, yes bool) string {
	name, runs, how := fileName(s), "", ""
	if s.Takes() && yes {
		how = ". " + answers(s)
	}
	if s.Runs {
		runs = " (it may have programs run)"
	}
	switch s.What {
	case carried.Remember:
		return name + ": alike already"
	case carried.Forget:
		return name + ": on neither side any more"
	case carried.Publish:
		return name + ": goes to the group"
	case carried.Drop:
		return name + ": is deleted here, and goes from the group"
	case carried.Write:
		if s.Here {
			return name + ": is written as the group has it, with a copy of this one kept" + runs
		}
		return name + ": comes from the group" + runs
	case carried.Remove:
		return name + ": the group has it no more: it is taken out, with a copy kept"
	case carried.PutBack:
		return name + ": " + string(s.Why)
	case carried.Wait:
		more := ""
		if s.Secret && s.Why != carried.Secret && s.Why != carried.Refused {
			more += "; what is here holds what looks like a secret, and would go with it"
		}
		if s.Beside > 0 {
			more += fmt.Sprintf("; other versions beside it in the group: %d", s.Beside)
		}
		if s.Detail != "" {
			more += ": " + printable(s.Detail)
		}
		if s.Why == carried.InConflict {
			more += "; the other machine's is taken with \"mine\" there"
		}
		return fmt.Sprintf("%s: waits: %s%s%s", name, s.Why, more, how)
	case carried.Later:
		return name + ": the next cycle's: " + string(s.Why)
	}
	return name + ": left: " + string(s.Why) + how
}

// saidFiles is what was done of one profile's files, a line for each, and apart
// what waits.
func saidFiles(f station.Files) (done, notes []string) {
	waits := map[string][]string{}
	for _, s := range f.Result.Steps {
		name, kept, runs := fileName(s), "", ""
		if s.Kept != "" {
			kept = "; what was there is kept at " + printable(s.Kept)
		}
		if s.Runs {
			runs = " (it may have programs run)"
		}
		switch {
		case s.Err != nil:
			notes = append(notes, fmt.Sprintf("not done of %s: %s", name, oneLine(s.Err)))
		case s.What == carried.Wait:
			waits[string(s.Why)] = append(waits[string(s.Why)], name)
		case !s.Did:
		case s.What == carried.Publish:
			done = append(done, "sent to the group: "+name)
		case s.What == carried.Drop:
			done = append(done, "deleted here, and so from the group: "+name+kept)
		case s.What == carried.Write:
			done = append(done, "written as the group has it: "+name+runs+kept)
		case s.What == carried.Remove:
			done = append(done, "taken out, as the group has it no more: "+name+kept)
		case s.What == carried.PutBack:
			done = append(done, "put back in the group's folder, which lost it: "+name)
		}
	}
	for _, why := range slices.Sorted(maps.Keys(waits)) {
		notes = append(notes, fmt.Sprintf("waits, %s: %s", strings.Join(waits[why], ", "), why))
	}
	if f.Result.More {
		notes = append(notes, "the rest is the next cycle's")
	}
	if f.Err != nil {
		notes = append(notes, "nothing more is done now: "+oneLine(f.Err))
	}
	return done, notes
}

// did says what a person's command did, and what it left.
func (c filesCmd) did(id string, r carried.Result) {
	done, _ := saidFiles(station.Files{ID: id, Result: r})
	for _, line := range done {
		c.say("%s", line)
	}
	for _, s := range r.Steps {
		switch {
		case s.Err != nil:
			c.say("not done of %s: %s", fileName(s), oneLine(s.Err))
		case !s.Did:
			c.say("%s", fileWould(s, true))
		}
	}
}

func (c filesCmd) apply(ctx context.Context, id string) int {
	r, err := c.st.RunFiles(ctx, id, carried.Options{Yes: true})
	c.did(id, r)
	if err != nil {
		return c.failed(err)
	}
	c.say("The files of %s are kept alike with the group's from now on: what goes to it is sent in the next cycle. No more: config files --disable %[1]s", id)
	return 0
}

func (c filesCmd) take(ctx context.Context, take takes) int {
	all, err := c.st.AnswerFiles(ctx, take)
	for _, id := range slices.Sorted(maps.Keys(all)) {
		c.did(id, all[id])
	}
	if err != nil {
		return c.failed(err)
	}
	return 0
}

func (c filesCmd) disable(id string) int {
	was, err := c.st.StopFiles(id)
	if err != nil {
		return c.failed(err)
	}
	if !was {
		c.say("The files of %s were not kept alike.", id)
		return 0
	}
	c.say("The files of %s are kept alike no more: each side stays as it is.", id)
	return 0
}

func (c filesCmd) failed(err error) int {
	switch {
	case errors.Is(err, station.ErrNoProfile):
		fmt.Fprintln(c.stderr, "ruki-station: this machine has no such Claude Code profile: config profiles says which it has")
	case errors.Is(err, carried.ErrNotMine):
		fmt.Fprintln(c.stderr, "ruki-station: this machine's cannot be given to the group: it has none, or the group would never send it. Take the group's, or leave each its own (apart)")
	case errors.Is(err, carried.ErrMarks):
		fmt.Fprintln(c.stderr, "ruki-station: the group has both texts in one, with its marks, and a profile never gets it so: take this machine's (mine), or say mine on the other one")
	case errors.Is(err, carried.ErrBusy):
		fmt.Fprintln(c.stderr, "ruki-station: the scheduled cycle, or another command, is at them: run this again in a moment")
	default:
		return workspaceFail(configCmd, c.stderr, err)
	}
	return 1
}
