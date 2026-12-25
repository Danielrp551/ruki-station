package notices

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Waiting is what waits for the owner on this machine, or needs their care:
// counted, and named by nothing that is a value, or the text of a rule.
type Waiting struct {
	// Approval is set when no cycle of the config group runs before a preview
	// of it is approved.
	Approval bool
	// Conflicts are the settings the group holds in conflict, by layer and
	// name, as they were given: said only when plainly a name.
	Conflicts []Conflict
	// Profiles are those applied here. Here is the one the session is of, ""
	// for none of them.
	Profiles []Profile
	Here     string
	// NoCheck is set when the Claude Code here cannot check a settings file:
	// nothing is written into one.
	NoCheck bool
	// Missing are the profiles that had this program's own entry, and do not
	// now: nothing is told in their sessions.
	Missing []string
	// Groups are those with no good cycle for longer than they should.
	Groups []Group
	// Stopped are the profiles the scheduled cycle is over, and whose
	// settings it has not brought together for longer than it should.
	Stopped []string
	// ServersStopped are those whose MCP servers it has not.
	ServersStopped []string
	// FilesStopped are those whose files it has not.
	FilesStopped []string
	// JoinWaits is set when the profiles' folders wait, for a day or more after
	// their owner's yes, for a moment with no Claude Code open.
	JoinWaits bool
	// JoinStuck is set when they were not joined for as long, for another reason.
	JoinStuck bool
	// Widened are the profiles for which the group published, since it was
	// last said, what widens what they may do.
	Widened []Widened
	// Came and Went are the plugins that came to profiles applied here since it
	// was last said, and those uninstalled in some of them alone; Last those
	// uninstalled in the one that still had them. Differ are those that this
	// machine's profiles have at more than one version, and that do not update
	// themselves; Absent those on in the session's profile and not installed
	// for longer than they should, and Behind those that its copy of their
	// marketplace does not have.
	Came, Went, Last       []Plugins
	Differ, Absent, Behind []string
	// Skills are the skills of which something is to be said.
	Skills Skills
	// Servers are the MCP servers that something is said of.
	Servers Servers
	// Files are the files of the profiles that something is said of.
	Files Files
	// DiskShort is how many bytes more the disk should have free for what came
	// of the conversations to be put together and added here: its floor keeps
	// them out (the owner's decision of 2026-12-23). A session's start says it
	// once a day or so: DiskToldToday is set when it was said in that time.
	DiskShort     uint64
	DiskToldToday bool
	// Leftover are the registrations of Claude Code that do not read and were
	// written before this machine last started, by their path: taken for
	// sessions gone with it, and left where they are (research 79). Said once.
	Leftover []string
	// Repos are the repositories that something is said of (design 83).
	Repos Repos
	// WidenedUnknown is set when what was last said of it does not read: what
	// is new cannot be told.
	WidenedUnknown bool
	// Unread are the parts that could not be read, or not in time.
	Unread []string
}

// Conflict is a setting in conflict in one layer.
type Conflict struct{ Layer, Name string }

// Profile is one profile applied here, and what waits of it.
type Profile struct {
	ID string
	// Held counts what waits for a word, by why.
	Held map[string]int
	// Lost is a settings file that lost most of what it held, Damaged one
	// that does not read, and Broken one that cannot be applied for another
	// reason.
	Lost, Damaged, Broken bool
	// NoRecords is set when Claude Code's records of its plugins do not read:
	// they are left as they are.
	NoRecords bool
}

// Plugins are some plugins, by id, and the profiles something is said of them
// in.
type Plugins struct{ IDs, Profiles []string }

// Skills are some skills, by name, and what is said of them.
type Skills struct {
	// Came are those that came from another machine since it was last said, and
	// Runs those that came, or changed, so that they may run programs by
	// themselves; Deleted, those deleted here as they were on another; Back,
	// those deleted here that another machine had changed, so they are here
	// again.
	Came, Runs, Deleted, Back []string
	// ToKeep wait for the owner to say which of two is kept; ToDelete and
	// ToSend are gone, or changed, here with too many others at once; ToLetIn
	// came from another machine to one that lets nothing in by itself.
	ToKeep, ToDelete, ToSend, ToLetIn []string
	// TwoFolders is set when the profiles read their skills in different
	// folders: nothing is done of any.
	TwoFolders bool
	// FolderAway is set when the skills folder of one is a link that leads
	// nowhere now: nothing is done of any either.
	FolderAway bool
	// Updated were brought up to date from their authors since it was last
	// said; ToUpdate have a newer version that waits for a word, and Held one
	// that would run programs with no question (design 50), each said once for
	// each version. TwoBring is set when two machines say that they bring the
	// updates, so none does.
	Updated, ToUpdate, Held []string
	TwoBring                bool
}

// Group is a group of files that does not synchronize, for how long, and
// why, when that is known (remote.Cause).
type Group struct {
	Name  string
	For   time.Duration
	Cause string
	// Idle is set when no cycle of it ended at all, rather than failed.
	Idle bool
}

// Widened counts, by kind, what widens a profile.
type Widened struct {
	Profile string
	Kinds   map[string]int
}

// Line is one thing said: what waits, and the command that looks at it.
type Line struct{ What, Command string }

const (
	maxLines = 6
	maxText  = 900
)

// Any writer of a declaration chooses the names in it, and this text is read
// by Claude: plain is what a setting's must be to be said, with no space to
// make words with, and id a profile's, as the group's layout has them.
var (
	plain = regexp.MustCompile(`^[A-Za-z0-9._@:/-]{1,40}$`)
	id    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)
	// plugin is a plugin's, which its author and its marketplace's chose.
	plugin = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}@[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)
	// skill is a skill's, which is its folder's.
	skill = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)
)

// plugins says the first of ids, those that may be said by name.
func plugins(ids []string) string {
	var out []string
	other := 0
	for _, p := range ids {
		if len(out) == 4 || !plugin.MatchString(p) {
			other++
			continue
		}
		out = append(out, p)
	}
	switch {
	case len(out) == 0:
		return "whose names are not plain"
	case other > 0:
		out = append(out, fmt.Sprintf("and %d more", other))
	}
	return strings.Join(out, ", ")
}

func pluginCount(n int) string {
	if n == 1 {
		return "a plugin"
	}
	return fmt.Sprintf("%d plugins", n)
}

// skillCount is how many skills, with the verb that goes with it.
func skillCount(n int, one, many string) string {
	if n == 1 {
		return "a skill " + one
	}
	return fmt.Sprintf("%d skills %s", n, many)
}

// skillNames are the first names that are plainly a skill's, which its author
// chose, and how many more there are.
func skillNames(all []string) string {
	const most = 5
	var said []string
	for _, n := range all {
		if skill.MatchString(n) && len(said) < most {
			said = append(said, n)
		}
	}
	if more := len(all) - len(said); more > 0 && len(said) > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(said, ", "), more)
	} else if more > 0 {
		return "with names that are not plain"
	}
	return strings.Join(said, ", ")
}

// wasOrWere is a count of plugins that something was done to.
func wasOrWere(n int) string {
	if n == 1 {
		return pluginCount(n) + " was"
	}
	return pluginCount(n) + " were"
}

// those says profiles by their ids.
func those(profiles []string) string {
	if len(profiles) == 1 {
		return the(profiles[0])
	}
	var out []string
	for _, p := range profiles {
		if !id.MatchString(p) {
			return fmt.Sprintf("%d profiles", len(profiles))
		}
		out = append(out, p)
	}
	return "the profiles " + strings.Join(out, ", ")
}

// setting is a setting's name, an entry's after the one it is in, when each
// may be said.
func setting(name string) string {
	parts := strings.Split(name, " ")
	if len(parts) > 2 || slices.ContainsFunc(parts, func(p string) bool { return !plain.MatchString(p) }) {
		return "a setting"
	}
	return name
}

// the says the profile id, when that is one.
func the(profile string) string {
	if id.MatchString(profile) {
		return "the profile " + profile
	}
	return "a profile"
}

// of is a command over a profile, or the one that says them all when its
// name is none to say.
func of(command, profile, then string) string {
	if !id.MatchString(profile) {
		return "ruki-station config status"
	}
	return command + " --profile " + profile + then
}

// Lines are what is said of w, none when nothing waits: one for each kind of
// thing, the most pressing first, at most six. all tells whether what is said
// once, what widened, is among them: the next time says it otherwise.
func Lines(w Waiting) (lines []Line, all bool) {
	var out []Line
	add := func(command, format string, args ...any) {
		out = append(out, Line{fmt.Sprintf(format, args...), command})
	}
	if w.Approval {
		add("ruki-station config preview", "the config group sends and takes nothing until a preview of it is approved")
	}
	if n := len(w.Conflicts); n > 0 {
		add("ruki-station config status", "%s in conflict between the machines, applied nowhere until one value is chosen: %s", settings(n), names(w.Conflicts))
	}
	var others []string
	for _, p := range w.Profiles {
		command := of("ruki-station config apply", p.ID, " --preview")
		switch {
		case p.Lost, p.Damaged:
			why := "does not read"
			if p.Lost {
				why = "lost most of what it held"
			}
			add(command, "the settings file of %s %s: nothing is written into it, nor taken from it, until it is settled", the(p.ID), why)
		case p.Broken:
			add("ruki-station config status", "the settings of %s cannot be applied", the(p.ID))
		case len(p.Held) == 0:
		case p.ID == w.Here:
			add(command, "%s of this profile %s for a word: %s", changes(sum(p.Held)), wait(sum(p.Held)), counted(p.Held))
		default:
			others = append(others, fmt.Sprintf("%s (%d)", strings.TrimPrefix(the(p.ID), "the profile "), sum(p.Held)))
		}
	}
	const look = "ruki-station config plugins"
	for _, p := range w.Profiles {
		if p.NoRecords {
			add(look, "Claude Code's records of the plugins of %s do not read: it may load none of them, and Ruki Station leaves them as they are", the(p.ID))
		}
	}
	if n := len(w.Absent); n > 0 {
		add(look, "%s on in this profile and not installed for a day or more: %s", map[bool]string{true: "a plugin is", false: fmt.Sprintf("%d plugins are", n)}[n == 1], plugins(w.Absent))
	}
	if n := len(w.Behind); n > 0 {
		add(look, "%s on in this profile, but not in its copy of the marketplace, which is fetched again at your word: %s", map[bool]string{true: "a plugin is", false: fmt.Sprintf("%d plugins are", n)}[n == 1], plugins(w.Behind))
	}
	const lookSkills = "ruki-station config skills"
	const lookServers = "ruki-station config mcp"
	if w.Skills.TwoFolders {
		add(lookSkills, "this machine's profiles read their skills in different folders, so none goes to the other machines, nor comes")
	}
	if w.Skills.TwoBring {
		add(lookSkills, "two machines say that they bring the skills' updates, so none does until one is chosen")
	}
	if w.Skills.FolderAway {
		add(lookSkills, "the skills folder of a profile is a link that leads nowhere now, so no skill goes to the other machines, nor comes")
	}
	if n := len(w.Skills.ToKeep); n > 0 {
		add(lookSkills, "%s changed here and on another machine, and what is here stays until one of the two is chosen: %s", skillCount(n, "was", "were"), skillNames(w.Skills.ToKeep))
	}
	if n := len(w.Skills.ToDelete); n > 0 {
		add(lookSkills, "%s gone from here at once, so nothing is deleted on the other machines until you say so: %s", skillCount(n, "is", "are"), skillNames(w.Skills.ToDelete))
	}
	if n := len(w.Skills.ToSend); n > 0 {
		add(lookSkills, "%s changed here at once, so nothing of it goes to the other machines until you say so: %s", skillCount(n, "was", "were"), skillNames(w.Skills.ToSend))
	}
	if n := len(w.Skills.ToLetIn); n > 0 {
		add(lookSkills, "%s from another machine, and %s for a word: %s", skillCount(n, "came", "came"), wait(n), skillNames(w.Skills.ToLetIn))
	}
	if len(others) > 0 {
		add("ruki-station config status", "changes wait for a word in other profiles: %s", strings.Join(others, ", "))
	}
	for _, g := range w.Groups {
		add("ruki-station "+map[bool]string{true: "", false: g.Name + " "}[g.Name == "memory"]+"status", "%s has not synchronized well for %s%s", g.Name, days(g.For), map[bool]string{true: ": no cycle of it ended here since", false: because(g.Cause)}[g.Idle])
	}
	for _, p := range w.Stopped {
		add(of("ruki-station config apply", p, " --preview"), "the scheduled cycle has not brought together the settings of %s for a day or more", the(p))
	}
	if w.JoinWaits {
		add("ruki-station config profiles --preview", "the folders that the profiles are to share wait for a moment with no Claude Code open: they are joined by the scheduled cycle, as right after Windows starts")
	}
	if w.JoinStuck {
		add("ruki-station config profiles --join", "the folders that the profiles are to share are not joined yet, a day or more after your yes: doing it now says why")
	}
	for _, p := range w.ServersStopped {
		add(lookServers, "the scheduled cycle has not brought together the MCP servers of %s for a day or more", the(p))
	}
	for _, p := range w.FilesStopped {
		add(lookFiles, "the scheduled cycle has not brought together the files of %s for a day or more", the(p))
	}
	if w.NoCheck {
		add("ruki-station config status", "the Claude Code installed here cannot check a settings file, so nothing is written into one")
	}
	for _, p := range w.Missing {
		add(of("ruki-station notices --install", p, " --preview"), "%s says nothing of this any more: its settings file lost the entry that does", the(p))
	}
	for _, l := range w.Servers.waiting() {
		add(lookServers, "%s", l)
	}
	for _, l := range w.Files.waiting() {
		add(lookFiles, "%s", l)
	}
	once := len(out)
	for _, c := range w.Came {
		add(look, "%s came to %s: %s", pluginCount(len(c.IDs)), those(c.Profiles), plugins(c.IDs))
	}
	for _, c := range w.Went {
		add(look, "%s uninstalled in %s, and stays in the others: %s", wasOrWere(len(c.IDs)), those(c.Profiles), plugins(c.IDs))
	}
	for _, c := range w.Last {
		add(look, "%s uninstalled in %s, and no other profile here has it: %s", wasOrWere(len(c.IDs)), those(c.Profiles), plugins(c.IDs))
	}
	if n := len(w.Differ); n > 0 {
		add(look, "%s not at one version in this machine's profiles, and %s for a word to be leveled: %s", map[bool]string{true: "a plugin is", false: fmt.Sprintf("%d plugins are", n)}[n == 1], wait(n), plugins(w.Differ))
	}
	if n := len(w.Skills.Updated); n > 0 {
		add(lookSkills, "%s brought up to date from %s: %s", skillCount(n, "was", "were"), map[bool]string{true: "its author", false: "their authors"}[n == 1], skillNames(w.Skills.Updated))
	}
	if n := len(w.Skills.ToUpdate); n > 0 {
		add(lookSkills, "%s a newer version from %s, which %s for a word: %s", skillCount(n, "has", "have"), map[bool]string{true: "its author", false: "their authors"}[n == 1], wait(n), skillNames(w.Skills.ToUpdate))
	}
	if n := len(w.Skills.Held); n > 0 {
		add(lookSkills, "%s a newer version that would run programs with no question, which %s for a word: %s", skillCount(n, "has", "have"), wait(n), skillNames(w.Skills.Held))
	}
	if n := len(w.Skills.Runs); n > 0 {
		add(lookSkills, "%s from another machine with programs that may run by themselves in every session: %s", skillCount(n, "came", "came"), skillNames(w.Skills.Runs))
	}
	if n := len(w.Skills.Came); n > 0 {
		add(lookSkills, "%s from another machine: %s", skillCount(n, "came", "came"), skillNames(w.Skills.Came))
	}
	if n := len(w.Skills.Deleted); n > 0 {
		add(lookSkills, "%s deleted here, as on another machine, and can be brought back: %s", skillCount(n, "was", "were"), skillNames(w.Skills.Deleted))
	}
	if n := len(w.Skills.Back); n > 0 {
		add(lookSkills, "%s deleted here, but changed on another machine, so here again: %s", skillCount(n, "was", "were"), skillNames(w.Skills.Back))
	}
	for _, l := range w.Servers.told() {
		add(lookServers, "%s", l)
	}
	for _, l := range w.Files.told() {
		add(lookFiles, "%s", l)
	}
	if w.DiskShort > 0 && !w.DiskToldToday {
		add("ruki-station conversations shadow", "the disk is too full for what came of the conversations from your other machine: free %.1f GB more on it for them to be put together and added here",
			float64(w.DiskShort)/(1<<30))
	}
	if n := len(w.Leftover); n > 0 {
		more := ""
		if n > 1 {
			more = fmt.Sprintf(" and %d more", n-1)
		}
		add("ruki-station conversations shadow", "%s of Claude Code %s not read and %s written before this machine last started, as a power cut leaves one: taken for %s gone with it, and left where %s: %s%s",
			map[bool]string{true: "a registration", false: fmt.Sprintf("%d registrations", n)}[n == 1], map[bool]string{true: "does", false: "do"}[n == 1],
			map[bool]string{true: "was", false: "were"}[n == 1], map[bool]string{true: "a session", false: "sessions"}[n == 1], map[bool]string{true: "it is", false: "they are"}[n == 1], w.Leftover[0], more)
	}
	for _, v := range w.Widened {
		add("ruki-station config versions profiles/"+v.Profile+"/settings.json", "what %s may do grew since this was last said: %s", the(v.Profile), counted(v.Kinds))
		if !id.MatchString(v.Profile) {
			out[len(out)-1].Command = "ruki-station config status"
		}
	}
	if w.WidenedUnknown {
		add("ruki-station config status", "what was last said of what the profiles may do does not read, so what grew since is not known: it is told again from now on")
	}
	once = len(out) - once
	end := len(out)
	if len(w.Unread) > 0 {
		add("ruki-station config status", "Ruki Station could not read all of its state in time: %s", strings.Join(w.Unread, ", "))
	}
	kept := capped(out)
	shown := len(kept)
	if len(kept) < len(out) {
		shown-- // the last line says how many more
	}
	// The repositories' lines go only in the room left, after all of it:
	// none ever displaces a line before them, nor takes the last place for
	// "and more" (found by the independent review of 16a, C1 and N1). Each is
	// remembered by itself as it is shown (ReposShown).
	if len(kept) == len(out) {
		for _, l := range reposLines(w.Repos) {
			next := append(slices.Clone(kept), l.Line)
			if len(next) > maxLines || len(text(next)) > maxText {
				break
			}
			kept = next
		}
	}
	return kept, once == 0 || shown >= end
}

// capped keeps the first lines, and says how many more there are: no more than
// six, nor more text than a screen takes.
func capped(lines []Line) []Line {
	for n := len(lines); n > 1; n-- {
		out := lines
		if n < len(lines) {
			out = append(slices.Clone(lines[:n-1]), Line{fmt.Sprintf("and %d things more", len(lines)-n+1), "ruki-station config status"})
		}
		if len(out) <= maxLines && len(text(out)) <= maxText {
			return out
		}
	}
	return lines
}

// text is what is shown on the owner's screen.
func text(lines []Line) string {
	var b strings.Builder
	for i, l := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("Ruki Station: " + l.What + " (" + l.Command + ")")
	}
	return b.String()
}

// Text is lines as a person reads them, "" for none.
func Text(lines []Line) string { return text(lines) }

// context is what Claude is told: the same, what to do with it, and where the
// program is, which the PATH may not say.
func context(lines []Line, program string) string {
	var b strings.Builder
	b.WriteString("Ruki Station, for the owner of this machine. Tell them, in their language, at the first chance, and ask in the chat before running anything that changes something; run it only on a yes.")
	if program != "" {
		b.WriteString(" ruki-station may not be on the PATH: it is " + program + ".")
	}
	for _, l := range lines {
		b.WriteString("\n- " + l.What + ". To look, changing nothing: " + l.Command)
	}
	return b.String()
}

// HookWith is Hook with word said first, on the owner's screen alone, as a
// conversation behind what another machine said opens (research 79): shown,
// never written, and nothing of it for Claude. "" says none.
func HookWith(word string, lines []Line, program string) (string, error) {
	if word == "" {
		return Hook(lines, program)
	}
	out := map[string]any{"systemMessage": word}
	if len(lines) > 0 {
		out["systemMessage"] = word + "\n" + text(lines)
		out["hookSpecificOutput"] = map[string]string{"hookEventName": "SessionStart", "additionalContext": context(lines, program)}
	}
	data, err := json.Marshal(out)
	if err != nil {
		return "", fmt.Errorf("notices: %w", err)
	}
	return string(data), nil
}

// Hook is what a SessionStart hook prints for lines: the same on the owner's
// screen and for Claude, who is told that this program is at program. "" for
// no lines: a session is not told that all is well.
func Hook(lines []Line, program string) (string, error) {
	if len(lines) == 0 {
		return "", nil
	}
	data, err := json.Marshal(map[string]any{
		"systemMessage":      text(lines),
		"hookSpecificOutput": map[string]string{"hookEventName": "SessionStart", "additionalContext": context(lines, program)},
	})
	if err != nil {
		return "", fmt.Errorf("notices: %w", err)
	}
	return string(data), nil
}

func settings(n int) string {
	if n == 1 {
		return "a setting is"
	}
	return fmt.Sprintf("%d settings are", n)
}

func changes(n int) string {
	if n == 1 {
		return "a change"
	}
	return fmt.Sprintf("%d changes", n)
}

func wait(n int) string {
	if n == 1 {
		return "waits"
	}
	return "wait"
}

// names says the first of cs, each by its layer.
func names(cs []Conflict) string {
	var out []string
	for i, c := range cs {
		if i == 4 {
			out = append(out, fmt.Sprintf("and %d more", len(cs)-i))
			break
		}
		layer := "a layer"
		if id.MatchString(c.Layer) {
			layer = c.Layer
		}
		out = append(out, layer+": "+setting(c.Name))
	}
	return strings.Join(out, ", ")
}

func sum(counts map[string]int) int {
	n := 0
	for _, c := range counts {
		n += c
	}
	return n
}

func counted(counts map[string]int) string {
	var out []string
	for _, what := range slices.Sorted(maps.Keys(counts)) {
		out = append(out, fmt.Sprintf("%d %s", counts[what], what))
	}
	return strings.Join(out, ", ")
}

func days(d time.Duration) string {
	if n := int(d / (24 * time.Hour)); n > 1 {
		return fmt.Sprintf("%d days", n)
	}
	return "more than a day"
}

// because says a cause, as remote.Cause names it.
func because(cause string) string {
	switch cause {
	case "clock":
		return ": the remote refuses this machine's clock, which is off"
	case "key":
		return ": the remote refuses this machine's access key"
	case "remote":
		return ": the remote is not reached"
	case "disk":
		return ": the disk is full"
	}
	return ""
}
