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
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/plugins"
	core "github.com/Danielrp551/ruki-station/internal/render"
	"github.com/Danielrp551/ruki-station/internal/station"
)

const pluginsUsage = "usage: ruki-station config plugins [--json]\n" +
	"       ruki-station config plugins --share [--preview]\n" +
	"       ruki-station config plugins --trust <marketplace> [--off]\n" +
	"       ruki-station config plugins --update <plugin>@<marketplace> [--preview] [--claude <claude.exe>]\n" +
	"       ruki-station config plugins --install <plugin>@<marketplace> [--preview] [--claude <claude.exe>]\n" +
	"       ruki-station config plugins --remove <plugin>@<marketplace>\n"

// marketName is a marketplace's name as it may be given, and said.
var marketName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)

// pluginsRun says how the plugins stand in this machine's Claude profiles, and
// does what the owner asks of one (design 38).
func pluginsRun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("config plugins", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "say it as JSON")
	share := fs.Bool("share", false, "say once, in the shared layer, what every Claude profile has alike")
	trust := fs.String("trust", "", "let Claude Code bring this marketplace's plugins up to date by itself, in every profile")
	off := fs.Bool("off", false, "with --trust, no more")
	update := fs.String("update", "", "bring this plugin to what its author has now, in every profile here that has it")
	install := fs.String("install", "", "install this plugin now in every profile applied here where it is on and missing, its marketplace fetched again first")
	remove := fs.String("remove", "", "take this plugin out of every profile, on every machine")
	preview := fs.Bool("preview", false, "with --share, --update and --install, say what it would do, changing nothing")
	claude := fs.String("claude", "", "with --update and --install, the Claude Code to use, when it is not the native install's")
	usage := func() int { fmt.Fprint(stderr, pluginsUsage); return 2 }
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return usage()
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	allowed := map[string][]string{"share": {"preview"}, "trust": {"off"}, "update": {"preview", "claude"}, "install": {"preview", "claude"}, "remove": nil, "": {"json"}}
	doing := ""
	for _, name := range []string{"share", "trust", "update", "install", "remove"} {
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
	st, err := newStation()
	if err != nil {
		return fail(stderr, err)
	}
	st.Waiting = waitingSaid(configCmd, stdout)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	switch {
	case *share:
		return pluginsShare(ctx, st, *preview, stdout, stderr)
	case doing == "trust":
		return pluginsTrust(ctx, st, *trust, !*off, stdout, stderr)
	case doing == "update":
		return pluginsUpdate(ctx, st, *update, *claude, *preview, stdout, stderr)
	case doing == "install":
		return pluginsInstall(ctx, st, *install, *claude, *preview, stdout, stderr)
	case doing == "remove":
		return pluginsRemove(ctx, st, *remove, stdout, stderr)
	case doing != "":
		return usage()
	}
	return pluginsSay(st, *asJSON, stdout, stderr)
}

// pluginSaid is a plugin's id, or a marketplace's name, when it may be said:
// others choose it, and Claude reads this.
func pluginSaid(id string) string {
	if plugins.ID.MatchString(id) || marketName.MatchString(id) {
		return id
	}
	return "one whose name is not plain"
}

// plainly is the report as it may be read by Claude: every name and version
// in it that is not plain is said to be so, and no folder is named.
func plainly(r station.PluginsReport) station.PluginsReport {
	out := station.PluginsReport{Plugins: []station.PluginStand{}, Markets: []station.MarketStand{}}
	for _, p := range r.Plugins {
		p.ID = pluginSaid(p.ID)
		if p.Market != "" {
			p.Market = pluginSaid(p.Market)
		}
		uses := []station.PluginUse{}
		for _, u := range p.Uses {
			if u.User != nil {
				i := plugins.Install{Scope: u.User.Scope, Version: versionPlain.FindString(u.User.Version), Commit: versionPlain.FindString(u.User.Commit), Auto: u.User.Auto}
				u.User = &i
			}
			var needs []string
			for _, id := range u.Needs {
				needs = append(needs, pluginSaid(id))
			}
			u.Needs = needs
			if u.Missing != nil && !codePlain.MatchString(u.Missing.Code) {
				m := *u.Missing
				m.Code = ""
				u.Missing = &m
			}
			uses = append(uses, u)
		}
		p.Uses = uses
		out.Plugins = append(out.Plugins, p)
	}
	for _, m := range r.Markets {
		m.Name = pluginSaid(m.Name)
		out.Markets = append(out.Markets, m)
	}
	return out
}

// versionPlain is a version, which its author writes, when it may be said.
var versionPlain = regexp.MustCompile(`^[0-9A-Za-z.+-]{1,40}$`)

func versionSaid(i plugins.Install) string {
	v := "a version"
	if versionPlain.MatchString(i.Version) {
		v = i.Version
	}
	if len(i.Commit) >= 8 && versionPlain.MatchString(i.Commit) && !strings.HasPrefix(i.Commit, i.Version) {
		v += " (" + i.Commit[:8] + ")"
	}
	return v
}

func pluginsSay(st station.Station, asJSON bool, stdout, stderr io.Writer) int {
	r, err := st.Plugins()
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	if asJSON {
		r = plainly(r)
		unread := map[string]string{}
		for id, err := range r.Unread {
			unread[id] = unreadSaid(err)
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(struct {
			station.PluginsReport
			Unread map[string]string `json:"unread,omitempty"`
		}{r, unread}); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	for _, id := range slices.Sorted(maps.Keys(r.Unread)) {
		fmt.Fprintf(stdout, "%s: %s\n", id, unreadSaid(r.Unread[id]))
	}
	if len(r.Plugins) == 0 {
		fmt.Fprintln(stdout, "No Claude profile of this machine has a plugin.")
	} else {
		fmt.Fprintf(stdout, "Plugins of this machine's Claude profiles (%d):\n", len(r.Plugins))
	}
	var differ, missing []string
	for _, p := range r.Plugins {
		said := pluginSaid(p.ID)
		fmt.Fprintf(stdout, "  %s%s\n", said, pluginNotes(p))
		for _, line := range usesSaid(p) {
			fmt.Fprintf(stdout, "    %s\n", line)
		}
		if p.Differs && !p.Levels && plugins.ID.MatchString(p.ID) {
			differ = append(differ, p.ID)
		}
		if slices.ContainsFunc(p.Uses, func(u station.PluginUse) bool { return u.Missing != nil && waitsForTheOwner(*u.Missing) }) {
			missing = append(missing, p.ID) // plain: what is not is never counted as missing
		}
	}
	if len(r.Markets) > 0 {
		fmt.Fprintln(stdout, "Marketplaces:")
		for _, m := range r.Markets {
			itself := "waits for a word to update"
			if m.Levels {
				itself = "updates itself in each profile that is used"
			}
			in := "declared for every profile"
			switch {
			case m.Shared:
			case len(m.Profiles) > 0:
				in = "declared for " + strings.Join(m.Profiles, ", ")
			case m.Here:
				in = "for this machine alone"
			default:
				in = "declared for none"
			}
			fmt.Fprintf(stdout, "  %s: %s; %s\n", pluginSaid(m.Name), itself, in)
			for _, id := range slices.Sorted(maps.Keys(m.Waits)) {
				fmt.Fprintf(stdout, "    in %s it waits: %s\n", id, m.Waits[id])
			}
		}
	}
	for _, id := range missing {
		fmt.Fprintf(stdout, "To install it now where it is missing, at the owner's word:\n  ruki-station config plugins --install %s\n", id)
	}
	for _, id := range differ {
		fmt.Fprintf(stdout, "To bring every profile to what its author has now, at the owner's word:\n  ruki-station config plugins --update %s\n", id)
	}
	return 0
}

// unreadSaid is why nothing is known of a profile's plugins.
func unreadSaid(err error) string {
	switch {
	case errors.Is(err, plugins.ErrNoMarkets):
		return "Claude Code loads no plugin in it, and does not say so: plugins/known_marketplaces.json is empty. With that file moved aside, it makes it again from the settings at the next start."
	case errors.Is(err, plugins.ErrRecords):
		return "its records of plugins do not read, so its plugins are left as they are: " + err.Error()
	}
	return err.Error()
}

func pluginNotes(p station.PluginStand) string {
	switch {
	case p.Folder:
		return ", loaded from a folder of this machine as it is there"
	case p.Differs && p.Levels:
		return ", not at one version: each profile updates it as it is used"
	case p.Differs:
		return ", not at one version"
	case p.Edited:
		return ", at one version whose author changed it since: no command brings those together"
	}
	return ""
}

// usesSaid are how a plugin stands in each profile, those that are alike on
// one line.
func usesSaid(p station.PluginStand) []string {
	by := map[string][]string{}
	var order []string
	for _, u := range p.Uses {
		var parts []string
		switch {
		case u.File == u.Layers && u.File != "":
			parts = append(parts, u.File)
		case u.File == "":
			parts = append(parts, "not in its settings")
		default:
			parts = append(parts, u.File)
		}
		if u.File != u.Layers {
			says := map[string]string{"": "nothing", "conflict": "two things, in conflict"}[u.Layers]
			if says == "" {
				says = u.Layers
			}
			parts = append(parts, "the config group says "+says)
		}
		switch {
		case u.User != nil:
			said := versionSaid(*u.User)
			if u.NoFiles {
				said += " by its record, and its files are not here"
			}
			parts = append(parts, said)
		case p.Market != "" && u.File == "on" && u.Missing == nil: // not looked at, or not the group's
			parts = append(parts, "not installed yet: a session of it does that")
		}
		if u.Missing != nil {
			parts = append(parts, "not installed: "+absenceSaid(*u.Missing))
		}
		if len(u.Needs) > 0 {
			parts = append(parts, "not loaded: "+needsSaid(u.Needs))
		}
		if u.Elsewhere > 0 {
			parts = append(parts, fmt.Sprintf("%d more for one folder each", u.Elsewhere))
		}
		if u.Waits != "" {
			parts = append(parts, "waits: "+string(u.Waits))
		}
		line := strings.Join(parts, ", ")
		if by[line] == nil {
			order = append(order, line)
		}
		by[line] = append(by[line], u.Profile)
	}
	var out []string
	for _, line := range order {
		out = append(out, strings.Join(by[line], ", ")+": "+line)
	}
	return out
}

// needsSaid is why a plugin that is installed is not loaded.
func needsSaid(needs []string) string {
	var out []string
	for _, id := range needs {
		out = append(out, pluginSaid(id))
	}
	return "it needs what is not on here: " + strings.Join(out, ", ")
}

// absenceSaid is what is to come of a plugin that is missing in a profile, and
// what came of it.
func absenceSaid(a station.Absence) string {
	next := "a session of it does that"
	switch {
	case a.Hurdle == station.OfItsMarket:
		return "its marketplace waits for a word"
	case a.Hurdle == station.Undeclared:
		return "no marketplace of that name is declared, so no session loads it"
	case a.Code == station.NotOffered && (a.Hurdle == station.OfItsCopy || a.Stale):
		next = "its marketplace does not have it, as last fetched, so it may be turned off, or taken out of all"
	case a.Hurdle == station.OfItsName:
		return "only a session of it may, as its name is not plain"
	case a.Hurdle == station.OfASession:
		next = "a session of it fetches its marketplace first"
	case a.Hurdle == station.OfItsCopy:
		next = "its copy of the marketplace does not have it, and is fetched again at the owner's word"
	case a.Cycle:
		next = "the scheduled cycle does that"
	case a.Applied:
		next = "a session of it may, and the owner's word does"
	}
	if a.Tries == 0 {
		return next
	}
	return next + "; " + triedSaid(a.Try)
}

// triedSaid is how many times something was tried, and what came of the last.
func triedSaid(t station.Try) string {
	code := t.Code
	switch {
	case code == "":
		code = "not waited for to its end"
	case !codePlain.MatchString(code):
		code = "for a reason that is not plain"
	}
	times := "once"
	if t.Tries > 1 {
		times = fmt.Sprintf("%d times", t.Tries)
	}
	return fmt.Sprintf("tried %s, the last at %s: %s", times, t.At.Local().Format(time.DateTime), code)
}

var codePlain = regexp.MustCompile(`^[a-z_]{1,40}$`)

// waitsForTheOwner tells whether the owner's word is what installs it, or may
// where the scheduled cycle could not.
func waitsForTheOwner(a station.Absence) bool {
	return a.Applied && a.Hurdle.ByWord() && (a.Hurdle == station.OfItsCopy || a.Tries > 0 || !a.Cycle)
}

func pluginsShare(ctx context.Context, st station.Station, preview bool, stdout, stderr io.Writer) int {
	r, err := st.SharePlugins(ctx, preview)
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	did := "Said in the shared layer now"
	if preview {
		did = "Would be said in the shared layer (nothing is changed now)"
	}
	if len(r.Moved) == 0 {
		fmt.Fprintln(stdout, "Nothing to share: no plugin is on in every Claude profile's own layer.")
	} else {
		fmt.Fprintf(stdout, "%s, for every Claude profile, and no more in each of %s:\n", did, strings.Join(r.Profiles, ", "))
		for _, ptr := range r.Moved {
			fmt.Fprintf(stdout, "  %s\n", memberSaid(ptr))
		}
	}
	if len(r.Stays) > 0 {
		fmt.Fprintln(stdout, "Stay in the profiles:")
		for _, s := range r.Stays {
			fmt.Fprintf(stdout, "  %s: %s\n", memberSaid(s.Pointer), s.Why)
		}
	}
	if !preview && len(r.Moved) > 0 {
		fmt.Fprintln(stdout, "The next config cycle publishes it.")
	}
	return 0
}

func memberSaid(ptr string) string {
	if id, _ := core.Plugin(ptr); id != "" {
		return pluginSaid(id)
	}
	return "the marketplace " + pluginSaid(core.Market(ptr))
}

func pluginsTrust(ctx context.Context, st station.Station, name string, on bool, stdout, stderr io.Writer) int {
	if !marketName.MatchString(name) {
		fmt.Fprint(stderr, pluginsUsage)
		return 2
	}
	if err := st.TrustMarket(ctx, name, on); err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	if on {
		fmt.Fprintf(stdout, "The plugins of %s update themselves from now on, in each Claude profile that is used, on every machine: what their author publishes runs at the next session, with nobody asked. --off takes it back.\n", name)
	} else {
		fmt.Fprintf(stdout, "The plugins of %s stay as they are until the owner says otherwise.\n", name)
	}
	fmt.Fprintln(stdout, "The next config cycle publishes it; each profile's settings file has it once it is brought together.")
	return 0
}

func pluginsRemove(ctx context.Context, st station.Station, id string, stdout, stderr io.Writer) int {
	if !plugins.ID.MatchString(id) {
		fmt.Fprint(stderr, pluginsUsage)
		return 2
	}
	had, err := st.RemovePlugin(ctx, id)
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	fmt.Fprintf(stdout, "Taken out of what the config group declares, for every Claude profile on every machine: %s (%d of its files said something of it).\n", id, len(had))
	fmt.Fprintln(stdout, "Each profile's settings file loses it once it is brought together. What is installed stays on the disk, not loaded, with its data.")
	return 0
}

func pluginsUpdate(ctx context.Context, st station.Station, id, exe string, preview bool, stdout, stderr io.Writer) int {
	if !plugins.ID.MatchString(id) {
		fmt.Fprint(stderr, pluginsUsage)
		return 2
	}
	r, err := st.Plugins()
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	i := slices.IndexFunc(r.Plugins, func(p station.PluginStand) bool { return p.ID == id })
	switch {
	case i < 0:
		return workspaceFail(configCmd, stderr, station.ErrNoPlugin)
	case r.Plugins[i].Folder:
		fmt.Fprintf(stdout, "%s is loaded from a folder of this machine, as it is there: there is nothing to update.\n", id)
		return 0
	}
	if preview {
		fmt.Fprintf(stdout, "%s would be brought, in each of these, to what its author has now (nothing is changed now, and no version can be asked for):\n", id)
		for _, u := range r.Plugins[i].Uses {
			if u.User != nil {
				fmt.Fprintf(stdout, "  %s: %s\n", u.Profile, versionSaid(*u.User))
			}
		}
		return 0
	}
	if exe == "" {
		exe = st.ClaudeCode()
	}
	if err := pluginProgram(exe); err != nil {
		return fail(stderr, err)
	}
	code := 0
	ended := map[string]bool{}
	err = st.LevelPlugin(ctx, plugins.Claude{Exe: exe, Dir: st.PluginCalls(), Env: pluginEnv()}, id, func(l station.Leveled) {
		switch {
		case l.Err != nil:
			code = 1
			fmt.Fprintf(stdout, "  %s: %v", l.Profile, l.Err)
			if errors.Is(l.Err, plugins.ErrUnderWay) {
				fmt.Fprint(stdout, ". Run this again later: what is done is not done twice")
			}
			fmt.Fprintln(stdout)
			return
		case l.Before.Version == l.After.Version && l.Before.Commit == l.After.Commit:
			fmt.Fprintf(stdout, "  %s: at %s already, the last its author numbered\n", l.Profile, versionSaid(l.After))
		default:
			fmt.Fprintf(stdout, "  %s: %s, from %s\n", l.Profile, versionSaid(l.After), versionSaid(l.Before))
		}
		ended[versionSaid(l.After)] = true
		if len(l.Besides) > 0 {
			var names []string
			for _, other := range l.Besides {
				names = append(names, pluginSaid(other))
			}
			fmt.Fprintf(stdout, "    turned on with it, as it needs them: %s\n", strings.Join(names, ", "))
		}
		if l.Behind > 0 {
			fmt.Fprintf(stdout, "    %d record(s) of it for one folder stay at another version: a session started there loads that one\n", l.Behind)
		}
	})
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	if len(ended) > 1 {
		fmt.Fprintln(stdout, "They are not all at the same: its author changed it meanwhile, or without a new version. Run this again, or leave it.")
	}
	if len(ended) > 0 {
		fmt.Fprintln(stdout, "A session has it at its next start.")
	}
	return code
}

// pluginProgram tells whether the Claude Code at exe can be asked to do
// something with a plugin.
func pluginProgram(exe string) error {
	if err := (apply.Claude{Exe: exe}).Native(); err != nil {
		return err
	}
	if v := claudeVersion(exe); !plugins.Enough(v) {
		return fmt.Errorf("the Claude Code at %s is %q: plugins are installed and updated with %s or later", exe, v, plugins.Least)
	}
	return nil
}

func pluginsInstall(ctx context.Context, st station.Station, id, exe string, preview bool, stdout, stderr io.Writer) int {
	if !plugins.ID.MatchString(id) {
		fmt.Fprint(stderr, pluginsUsage)
		return 2
	}
	said := func(l station.Left) string {
		return absenceSaid(station.Absence{Hurdle: l.Hurdle, Stale: l.Stale, Applied: true, Try: l.Try})
	}
	if preview {
		lefts, runs, err := st.MissingIn(id)
		if err != nil {
			return workspaceFail(configCmd, stderr, err)
		}
		fmt.Fprintf(stdout, "%s is missing in these (nothing is changed now). Where it can be, its marketplace's copy would be fetched again first, and then the plugin, as its author has it now:\n", id)
		for i, l := range lefts {
			would := "would be installed"
			if !l.Hurdle.ByWord() {
				would = "would not be: " + said(l)
			}
			fmt.Fprintf(stdout, "  %s: %s\n", runs[i].ID, would)
		}
		return 0
	}
	if exe == "" {
		exe = st.ClaudeCode()
	}
	if err := pluginProgram(exe); err != nil {
		return fail(stderr, err)
	}
	code := 0
	err := st.InstallPlugin(ctx, plugins.Claude{Exe: exe, Dir: st.PluginCalls(), Env: pluginEnv()}, id, func(p station.Placed) {
		if p.Did.ID != "" {
			fmt.Fprintf(stdout, "  %s: installed, %s. A session has it at its next start.\n", p.Profile, versionSaid(plugins.Install{Version: p.Did.Version}))
		}
		switch {
		case p.Err != nil:
			fmt.Fprintf(stdout, "  %s: %s\n", p.Profile, oneLine(p.Err))
		case p.Did.ID != "":
			return
		case p.Already:
			fmt.Fprintf(stdout, "  %s: it is installed already, meanwhile\n", p.Profile)
			return
		case p.Gone:
			fmt.Fprintf(stdout, "  %s: it is not on there any more\n", p.Profile)
			return
		default:
			fmt.Fprintf(stdout, "  %s: not installed: %s\n", p.Profile, said(p.Left))
		}
		code = 1
	})
	if err != nil {
		return workspaceFail(configCmd, stderr, err)
	}
	return code
}

// oneLine is an error in one line, however many there are in it.
func oneLine(err error) string { return strings.ReplaceAll(err.Error(), "\n", "; ") }

// pluginEnv is what a plugin command runs with beside the rest; a test sets
// its own.
var pluginEnv = func() []string { return nil }
