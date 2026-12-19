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

	"github.com/Danielrp551/ruki-station/internal/mcp"
	"github.com/Danielrp551/ruki-station/internal/mcpkey"
	"github.com/Danielrp551/ruki-station/internal/station"
)

const serversUsage = "usage: ruki-station config mcp [--json]\n" +
	"       ruki-station config mcp --preview <profile> | --apply <profile>\n" +
	"       ruki-station config mcp --check <server>\n" +
	"       ruki-station config mcp --take <code>=live|declared|here | --allow <code>\n" +
	"       ruki-station config mcp --everywhere <code> | --apart <code>\n" +
	"       ruki-station config mcp --key <server> [--profile <profile>]\n" +
	"       ruki-station config mcp --forget <key id> | --give-back <profile>\n"

// serversRun says how the MCP servers of this machine's profiles stand with the
// group's, and does what the owner asks of them (design 54). No key is in
// anything it says.
func serversRun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "say it as JSON")
	profile := fs.String("profile", "", "with --key, the one profile it is for")
	does := map[string]*string{}
	for name, what := range map[string]string{
		"preview":    "what keeping a profile's servers alike would do, changing nothing",
		"apply":      "keep a profile's servers alike with the group's from now on",
		"check":      "whether the keys of a server are kept, open, and are for it",
		"take":       "settle what waits: <code>=live, declared or here",
		"allow":      "let the key of a server go to its new address or command",
		"everywhere": "give a key changed in one profile to the others that had the same",
		"apart":      "keep a key changed in one profile to it, as another account's",
		"key":        "type a new key for a server, in your own terminal",
		"forget":     "take away a kept key that nothing names",
		"give-back":  "put a profile's servers back with their keys in them, in your own terminal",
	} {
		does[name] = fs.String(name, "", what)
	}
	usage := func() int { fmt.Fprint(stderr, serversUsage); return 2 }
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return usage()
	}
	doing := ""
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	for name, v := range does {
		if !given[name] {
			continue
		}
		if doing != "" || *v == "" {
			return usage()
		}
		doing = name
	}
	if given["json"] && doing != "" || given["profile"] && (doing != "key" || *profile == "") {
		return usage()
	}
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	st.Waiting = waitingSaid(configCmd, stdout)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	c := serversCmd{st: st, stdout: stdout, stderr: stderr}
	if doing == "" {
		return c.all(ctx, *asJSON)
	}
	arg := *does[doing]
	switch doing {
	case "preview":
		return c.preview(ctx, arg)
	case "apply":
		return c.apply(ctx, arg)
	case "check":
		return c.check(ctx, arg)
	case "take":
		code, side, _ := strings.Cut(arg, "=")
		a, ok := map[string]mcp.Answer{"live": mcp.TakeLive, "declared": mcp.TakeDeclared, "here": mcp.TakeHere}[side]
		if !ok {
			return usage()
		}
		return c.answer(ctx, code, a)
	case "allow":
		return c.answer(ctx, arg, mcp.TakeAllow)
	case "everywhere":
		return c.everywhere(ctx, arg)
	case "apart":
		return c.apart(ctx, arg)
	case "key":
		return c.key(ctx, arg, *profile)
	case "forget":
		return c.forget(ctx, arg)
	}
	return c.giveBack(ctx, arg)
}

type serversCmd struct {
	st             station.Station
	stdout, stderr io.Writer
}

func (c serversCmd) say(format string, a ...any) { fmt.Fprintf(c.stdout, format+"\n", a...) }

// serverName is a server's name as it may be said: it is another's text until
// Claude Code took it.
func serverName(name string) string { return reasonSaid(fmt.Sprintf("%.64s", name)) }

// all says how every profile's servers stand.
func (c serversCmd) all(ctx context.Context, asJSON bool) int {
	now, err := c.st.ServersNow(ctx)
	if err != nil {
		return fail(c.stderr, err)
	}
	behind, err := c.st.KeysBehind(ctx)
	if err != nil && !errors.Is(err, station.ErrNoHelper) {
		return fail(c.stderr, err)
	}
	if asJSON {
		return c.json(now, behind)
	}
	for _, n := range now {
		c.profile(n)
	}
	for _, b := range behind {
		c.say("The key of %s was changed in %s, and %s still %s the earlier one. At the owner's word, for all: config mcp --everywhere %s; or, as two accounts, each its own: config mcp --apart %[5]s",
			serverName(b.Server), strings.Join(b.Changed, ", "), strings.Join(b.Profiles, ", "), map[bool]string{true: "has", false: "have"}[len(b.Profiles) == 1], b.Code())
	}
	if unnamed, err := c.st.KeysUnnamed(); err == nil && len(unnamed) > 0 {
		c.say("Kept keys that nothing names any more: %s. At the owner's word, each: config mcp --forget <id>", strings.Join(unnamed, ", "))
	}
	if n, err := c.st.PlainCopies(); err == nil && n > 0 {
		c.say("Claude Code keeps %d earlier copies of the profiles' files with a key in them as it was. A key that was in a file is best made anew at its service.", n)
	}
	return 0
}

func (c serversCmd) profile(n station.ServersNow) {
	switch {
	case n.Err != nil:
		c.say("%s: %s", n.ID, reasonSaid(n.Err.Error()))
		return
	case n.Result.NoList:
		c.say("%s: the group has no list of its servers. To begin one, with those it has: config mcp --preview %[1]s, and --apply", n.ID)
		return
	case n.Yes.IsZero():
		c.say("%s: its servers are not kept alike with the group's yet. To see what that would do: config mcp --preview %[1]s", n.ID)
		return
	}
	c.say("%s: kept alike with the group's, %d:", n.ID, len(n.Result.Steps))
	for _, d := range n.Result.Steps {
		c.say("  %s: %s", serverName(d.Name), standing(n, d))
	}
	if !n.Looped {
		c.say("  %s", byHand(n.ID))
	}
	if len(n.Result.Shut) > 0 {
		c.say("  %d kept keys do not open on this machine. Each server that has one needs its key again: config mcp --key <server>, in your own terminal", len(n.Result.Shut))
	}
}

// byHand is said of a profile whose servers are alike only when it is asked.
func byHand(id string) string {
	return fmt.Sprintf("The scheduled cycle does not cover this profile: its servers are brought alike only when you run config mcp --apply %s. At the owner's word, in every cycle, its settings too: config apply --enable %[1]s", id)
}

// when is when what is to be done of the servers of n is.
func when(n station.ServersNow) string {
	if n.Looped {
		return "in the next cycle"
	}
	return "with config mcp --apply " + n.ID
}

// standing is how one server stands, and the command that its owner's word runs.
func standing(n station.ServersNow, d mcp.Done) string {
	id, next := n.ID, when(n)
	keys := ""
	if f := d.Live; f != nil && len(f.Keys) > 0 {
		keys = map[bool]string{true: ", its key in the file still", false: ", its key kept apart"}[f.Open]
	}
	switch d.What {
	case mcp.Nothing, mcp.Remember, mcp.Forget:
		return "alike" + keys
	case mcp.Rewrite:
		if d.Live.Foreign && !d.Live.Open {
			return "it names ruki-mcp as another machine has it, and has no key here: it is written again " + next
		}
		return string(map[bool]mcp.Why{true: mcp.HereOnly, false: "alike"}[d.Own]) + keys + ": it is taken out " + next
	case mcp.Write:
		if d.Own {
			return string(mcp.HereOnly) + ", and is written again " + next
		}
		return "the group's comes here " + next
	case mcp.Remove:
		return "gone from the group, and from here " + next
	case mcp.Capture:
		return "goes to the group " + next + keys
	case mcp.CaptureGone:
		return "gone from here, and from the group " + next
	case mcp.Wait:
	}
	why := string(d.Why)
	if d.Why == mcp.LeftAsItIs {
		why += ": " + reasonSaid(d.LiveLeft+d.DeclaredLeft)
	}
	code := d.Code(id)
	switch d.Why {
	case mcp.AnotherPlace:
		return fmt.Sprintf("waits: %s. At the owner's word: config mcp --allow %s", why, code)
	case mcp.HereOnly:
		return fmt.Sprintf("%s%s. To keep it alike again: config mcp --take %s=live, or =declared", why, keys, code)
	case mcp.NoProgram:
		if !n.Looped {
			return fmt.Sprintf("%s. Once it is installed: config mcp --apply %s", why, id)
		}
		return fmt.Sprintf("%s. Once it is installed, it comes %s. When a terminal of yours finds the program and the cycle does not, run it there: config mcp --apply %s", why, next, id)
	case mcp.InConflict:
		return fmt.Sprintf("waits: %s. At the owner's word: config mcp --take %s=live, for what is here", why, code)
	}
	switch {
	case !d.Why.Asks():
		return why
	case d.Live == nil && d.LiveLeft == "":
		return fmt.Sprintf("waits: it is gone from here: %s. At the owner's word: config mcp --take %s=live, to take it out of the group too, or =declared, to put it back here", why, code)
	case d.Declared == nil && d.DeclaredLeft == "":
		return fmt.Sprintf("waits: it is here, and not in the group: %s. At the owner's word: config mcp --take %s=live, to give it to the group, =declared, to take it out here too, or =here, for this machine alone", why, code)
	}
	return fmt.Sprintf("waits: %s. At the owner's word: config mcp --take %s=live, for what is here, =declared, for the group's, or =here, for each its own", why, code)
}

// wouldBe is what a turn would do of one server.
func wouldBe(n station.ServersNow, d mcp.Done) string {
	switch d.What {
	case mcp.Nothing, mcp.Remember:
		return "is alike"
	case mcp.Rewrite:
		if d.Live.Foreign && !d.Live.Open {
			return "is written again, as it names ruki-mcp as another machine has it"
		}
		if d.Own {
			return "is this machine's own, and its key goes out of the file"
		}
		return "is alike, and its key goes out of the file"
	case mcp.Write:
		if d.Live == nil {
			return "comes here from the group"
		}
		return "changes to what the group has"
	case mcp.Remove:
		return "goes from here, as the group has it no more"
	case mcp.Capture:
		if d.Live != nil && d.Live.Open {
			return "goes to the group, with its key sealed, which goes out of the file"
		}
		return "goes to the group"
	case mcp.CaptureGone:
		return "goes from the group, as it is gone from here"
	case mcp.Forget:
		return "is gone from both"
	case mcp.Wait:
	}
	return standing(n, d)
}

// sendsKey tells that d would give the group a key that is in the file: that of a
// server that is alike too, as a list that was adopted names keys it has not.
func sendsKey(d mcp.Done) bool {
	return (d.What == mcp.Capture || d.What == mcp.Rewrite) && !d.Own && d.Live != nil && d.Live.Open
}

func (c serversCmd) now(ctx context.Context, id string) (station.ServersNow, bool) {
	now, err := c.st.ServersNow(ctx)
	if err != nil {
		fail(c.stderr, err)
		return station.ServersNow{}, false
	}
	i := slices.IndexFunc(now, func(n station.ServersNow) bool { return n.ID == id })
	if i < 0 {
		fmt.Fprintf(c.stderr, "ruki-station: this machine enables no Claude profile %s\n", reasonSaid(id))
		return station.ServersNow{}, false
	}
	if now[i].Err != nil {
		fail(c.stderr, now[i].Err)
		return station.ServersNow{}, false
	}
	return now[i], true
}

func (c serversCmd) preview(ctx context.Context, id string) int {
	n, ok := c.now(ctx, id)
	if !ok {
		return 1
	}
	if n.Result.NoList {
		c.say("The group has no list of the servers of %s: one would be begun, with those it has.", id)
		var err error
		if n.Result, err = c.st.ServersFirst(ctx, id); err != nil {
			return fail(c.stderr, err)
		}
	}
	c.say("What keeping the MCP servers of %s alike would do now (nothing is changed):", id)
	for _, d := range n.Result.Steps {
		c.say("  %s: %s", serverName(d.Name), wouldBe(n, d))
	}
	if len(n.Result.Steps) == 0 {
		c.say("  there is none, here or in the group")
	}
	if slices.ContainsFunc(n.Result.Steps, sendsKey) {
		c.say("A key that goes out of the file is kept apart on this machine, and goes sealed to the group: each of its machines can open it, for a profile somebody says yes to there. A machine that is taken away from the group keeps those it has.")
	}
	switch {
	case !n.Looped:
		if n.Yes.IsZero() || slices.ContainsFunc(n.Result.Steps, func(d mcp.Done) bool { return d.What != mcp.Nothing && d.What != mcp.Wait }) {
			c.say("At the owner's word: config mcp --apply %s", id)
		}
		c.say("%s", byHand(id))
	case n.Yes.IsZero():
		c.say("At the owner's word, from now on and in every cycle: config mcp --apply %s", id)
	}
	return 0
}

func (c serversCmd) apply(ctx context.Context, id string) int {
	n, ok := c.now(ctx, id)
	if !ok {
		return 1
	}
	r, err := c.st.RunServers(ctx, id, mcp.Options{Yes: true})
	code := c.did(id, r, err)
	if code != 0 {
		return code
	}
	if n.Looped {
		c.say("The servers of %s are kept alike with the group's from now on.", id)
	} else {
		c.say("%s", byHand(id))
	}
	c.say("A session that is open has the servers it began with: a new one has them all.")
	return 0
}

// did says what a person's turn did.
func (c serversCmd) did(id string, r mcp.Result, err error) int {
	done, notes := saidServers(station.Servers{ID: id, Result: r, Err: err})
	for _, l := range slices.Concat(done, notes) {
		c.say("%s", l)
	}
	if err != nil {
		return 1
	}
	return 0
}

// saidServers is what was done of a profile's servers, a line each, and apart
// what waits or is in the way, which is the same at each cycle while nothing
// changes. No key is in either.
func saidServers(s station.Servers) (done, notes []string) {
	waits := map[string][]string{}
	for _, d := range s.Result.Steps {
		name := serverName(d.Name)
		sealed := ""
		if d.Sealed > 0 {
			sealed = ", its key kept apart and out of the file"
		}
		switch {
		case d.What == mcp.Wait:
			waits[string(d.Why)] = append(waits[string(d.Why)], name)
		case d.Err != nil:
			notes = append(notes, fmt.Sprintf("not done of %s: %s", name, oneLine(d.Err)))
		case !d.Did || d.What == mcp.Nothing || d.What == mcp.Remember || d.What == mcp.Forget:
		case d.What == mcp.Capture:
			done = append(done, fmt.Sprintf("sent to the group: %s%s", name, sealed))
		case d.What == mcp.CaptureGone:
			done = append(done, fmt.Sprintf("gone from here, and so from the group: %s", name))
		case d.What == mcp.Rewrite:
			line := "its key taken out of the file: "
			if d.Sealed == 0 {
				line = "written again, with its key given here: "
			}
			done = append(done, line+name)
		case d.What == mcp.Write:
			line := "written as the group has it: " + name
			if d.SignIn {
				line += " (it may have to be signed in to again, with /mcp)"
			}
			done = append(done, line)
		case d.What == mcp.Remove:
			done = append(done, fmt.Sprintf("taken out, as the group has it no more: %s", name))
		}
	}
	for _, why := range slices.Sorted(maps.Keys(waits)) {
		notes = append(notes, fmt.Sprintf("waits, %s: %s", strings.Join(waits[why], ", "), why))
	}
	if n := len(s.Result.Shut); n > 0 {
		notes = append(notes, fmt.Sprintf("kept keys that do not open here: %d", n))
	}
	if s.Result.NoList {
		notes = append(notes, "the group has no list of its servers: nothing is done")
	}
	if s.Result.More {
		notes = append(notes, "the rest is the next cycle's")
	}
	if s.Err != nil {
		notes = append(notes, "nothing more is done now: "+oneLine(s.Err))
	}
	return done, notes
}

func (c serversCmd) check(ctx context.Context, name string) int {
	now, err := c.st.ServersNow(ctx)
	if err != nil {
		return fail(c.stderr, err)
	}
	found, bad := false, false
	for _, n := range now {
		for _, d := range n.Result.Steps {
			if d.Name != name {
				continue
			}
			found = true
			f := d.Live
			if f == nil {
				c.say("%s: it is not in the file: %s", n.ID, standing(n, d))
				continue
			}
			if f.Foreign {
				c.say("%s: its entry names ruki-mcp as another machine has it, and gets no key here: it is written again %s", n.ID, when(n))
				bad = true
			}
			for _, field := range slices.Sorted(maps.Keys(f.Keys)) {
				how := ""
				k, err := c.st.Kept().Load(f.Keys[field])
				switch {
				case f.Keys[field] == mcp.Unkept || f.Open:
					how = "is in the file as it is, and not kept apart"
				case errors.Is(err, mcpkey.ErrNotKept):
					how, bad = "is not kept on this machine", true
				case err != nil:
					how, bad = "is kept, and does not open", true
				case k.Place != f.Place:
					how, bad = fmt.Sprintf("is for another place: %s", reasonSaid(k.Place.String())), true
				default:
					how = fmt.Sprintf("is kept, opens, and is for %s", reasonSaid(k.Place.String()))
				}
				c.say("%s: the key in its %s %s", n.ID, field, how)
			}
			if len(f.Keys) == 0 {
				c.say("%s: no key is given to it by this program", n.ID)
			}
		}
	}
	if !found {
		fmt.Fprintf(c.stderr, "ruki-station: no profile here has a server %s\n", serverName(name))
		return 1
	}
	if bad {
		return 1
	}
	return 0
}

func (c serversCmd) answer(ctx context.Context, code string, a mcp.Answer) int {
	id, r, err := c.st.AnswerServer(ctx, code, a)
	if err != nil {
		return fail(c.stderr, err)
	}
	c.did(id, r, nil)
	if a == mcp.TakeHere {
		c.say("It is this machine's own from now on: what either does of it stays where it is.")
	}
	return 0
}

func (c serversCmd) everywhere(ctx context.Context, code string) int {
	b, err := c.st.KeyEverywhere(ctx, code)
	if err != nil {
		return fail(c.stderr, err)
	}
	if len(b.Profiles) == 0 {
		return fail(c.stderr, station.ErrNoCode)
	}
	c.say("%s has the later key in %s too: the next cycle writes it, here and on every machine.", serverName(b.Server), strings.Join(b.Profiles, ", "))
	return 0
}

func (c serversCmd) apart(ctx context.Context, code string) int {
	b, err := c.st.KeysApart(ctx, code)
	if err != nil {
		return fail(c.stderr, err)
	}
	c.say("%s keeps a key in %s and another in %s: it is not asked again of these two.", serverName(b.Server), strings.Join(b.Profiles, ", "), strings.Join(b.Changed, ", "))
	return 0
}

// key takes a new key from the owner's terminal, and from nowhere else: what a
// session runs has its input and its output in the conversation.
func (c serversCmd) key(ctx context.Context, name, profile string) int {
	var only []string
	if profile != "" {
		only = []string{profile}
	}
	places, err := c.st.KeyPlaces(name, only)
	if err != nil {
		return fail(c.stderr, err)
	}
	if len(places) == 0 {
		fmt.Fprintf(c.stderr, "ruki-station: the group has no server %s that takes a key\n", serverName(name))
		return 1
	}
	if !secretIsTerminal() {
		fmt.Fprintln(c.stderr, "ruki-station: a key is typed by its owner in a terminal of their own, and not here")
		return 1
	}
	code := 0
	for _, p := range places {
		fmt.Fprintf(c.stdout, "The key of %s, in its %s, of %s (nothing is shown as it is typed; enter alone leaves it): ", serverName(p.Server), p.Field, strings.Join(p.Profiles, ", "))
		v, err := readHiddenSecret()
		fmt.Fprintln(c.stdout)
		if err != nil {
			return fail(c.stderr, errors.New("the key could not be read"))
		}
		value := strings.TrimSpace(string(v))
		if value == "" {
			continue
		}
		given, err := c.st.GiveKey(ctx, p, value)
		if err != nil {
			return fail(c.stderr, err)
		}
		if left := slices.DeleteFunc(slices.Clone(p.Profiles), func(id string) bool { return slices.Contains(given, id) }); len(left) > 0 {
			fmt.Fprintf(c.stderr, "ruki-station: %s of %s has another key since this began: it is left with it. Look at it again: config mcp\n", serverName(p.Server), strings.Join(left, ", "))
			code = 1
		}
		if len(given) > 0 {
			c.say("Kept. The next cycle gives it to the server, here and on every machine.")
		}
	}
	return code
}

func (c serversCmd) forget(ctx context.Context, id string) int {
	if err := c.st.ForgetKey(ctx, id); err != nil {
		return fail(c.stderr, err)
	}
	c.say("The key %s is gone from this machine, and from the group's files in the next cycle. What the remote has of it stays there, sealed.", id)
	return 0
}

func (c serversCmd) giveBack(ctx context.Context, id string) int {
	if _, ok := c.now(ctx, id); !ok {
		return 1
	}
	if !secretIsTerminal() {
		fmt.Fprintln(c.stderr, "ruki-station: this puts the keys back in the profile's file as they are: its owner does it, in a terminal of their own")
		return 1
	}
	b, err := c.st.GiveServersBack(ctx, id)
	for _, name := range b.Given {
		c.say("given back, with its key in the file: %s", serverName(name))
	}
	for _, name := range slices.Sorted(maps.Keys(b.Left)) {
		c.say("left as it is, %s: %s", serverName(name), reasonSaid(b.Left[name]))
	}
	if err != nil {
		return fail(c.stderr, err)
	}
	c.say("The servers of %s are kept alike no more on this machine. What the group has of them stays.", id)
	return 0
}

// json says it all for a program: names, how each stands, and no key.
func (c serversCmd) json(now []station.ServersNow, behind []station.Behind) int {
	type server struct {
		Name string   `json:"name"`
		What string   `json:"what"`
		Why  string   `json:"why,omitempty"`
		Code string   `json:"code,omitempty"`
		Keys []string `json:"keys,omitempty"`
		Open bool     `json:"keyInFile,omitempty"`
	}
	type profile struct {
		ID      string    `json:"id"`
		Yes     time.Time `json:"since,omitzero"`
		Looped  bool      `json:"inCycle"`
		Problem string    `json:"problem,omitempty"`
		Servers []server  `json:"servers"`
	}
	out := struct {
		Profiles []profile `json:"profiles"`
		Behind   []string  `json:"earlierKey"`
	}{Profiles: []profile{}, Behind: []string{}}
	for _, n := range now {
		p := profile{ID: n.ID, Yes: n.Yes, Looped: n.Looped, Servers: []server{}}
		if n.Err != nil {
			p.Problem = reasonSaid(n.Err.Error())
		}
		for _, d := range n.Result.Steps {
			s := server{Name: d.Name, What: wouldBe(n, d), Why: string(d.Why)}
			if d.What == mcp.Wait {
				s.Code = d.Code(n.ID)
			}
			if d.Live != nil {
				s.Keys, s.Open = slices.Sorted(maps.Keys(d.Live.Keys)), d.Live.Open
			}
			p.Servers = append(p.Servers, s)
		}
		out.Profiles = append(out.Profiles, p)
	}
	for _, b := range behind {
		out.Behind = append(out.Behind, b.Server)
	}
	enc := json.NewEncoder(c.stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		return fail(c.stderr, err)
	}
	return 0
}
