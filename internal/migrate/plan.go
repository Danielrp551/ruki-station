// Package migrate moves a workspace folder to a new path without breaking
// the Claude Code state that refers to it.
//
// Moving the folder is the easy part. Claude Code names each project's
// session and memory folder after the project's absolute path, records that
// path in every transcript line, in ~/.claude.json and in permission rules,
// and git worktrees inside the folder record absolute paths of their own. A
// move that leaves any of those behind makes old sessions unresumable and
// memory unreachable, silently.
//
// Build only reads, and describes what a move would change. Applying it is a
// separate step, so that the plan can be read, and refused, first.
package migrate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// Kinds of file a migration rewrites.
const (
	KindTranscript = "transcript"
	KindToolResult = "tool-result"
	KindMemory     = "memory"
	KindState      = "state"
	KindSettings   = "settings"
	KindHistory    = "history"
	KindPlugins    = "plugins"
	// KindOtherMemory is the memory of a project that is not moving but
	// mentions the folder that is.
	KindOtherMemory = "other-memory"
	// KindInstructions is a profile's own CLAUDE.md, skills, agents,
	// commands, output styles and hooks.
	KindInstructions = "instructions"
)

// Options says what to move.
type Options struct {
	// Home is the user's home directory, where Claude Code profiles live.
	Home string
	// From is the workspace folder to move, an absolute path.
	From string
	// To is where it goes, an absolute path that does not exist yet.
	To string
	// Claim names folders inside From whose project keys have no transcript
	// to attribute them by. The owner vouches for them, and the key derived
	// from each folder moves with it.
	Claim []string
	// Leave names project keys the owner chose not to move.
	Leave []string
	// Also names files and folders outside From that refer to it and that no
	// tool the plan knows owns, such as a plugin sync manifest or a
	// launcher. They are rewritten with the rest.
	Also []string
	// Keep names, by its exact key, the project entry to keep in a Claude
	// Code state file where the move would make several name one folder.
	// The others are cut out.
	Keep []string

	// Journals is the folder that holds migration journals. No walk ever
	// enters it: a journal's backups are the originals undo puts back, and
	// rewriting them would make undo restore the wrong content.
	Journals string
	// ProgramDirs are this program's own folders: the one in use, which
	// holds every group's state, the versions each kept and what each left,
	// and the default one, where the scheduled tasks' logs may be. No walk
	// ever enters them, by any spelling or through a link, a migration
	// refuses to move one or to move a folder into one, and --also may not
	// name a path inside one. Before, this package kept out ~/.ruki-station
	// by name, which missed a folder RUKI_STATION_HOME named elsewhere
	// (design 31, C3). None given, none is kept out.
	ProgramDirs []string

	// tasks, when set, stands in for the operating system's scheduler.
	tasks func() (map[string][]taskAction, error)
}

// Plan is what a move would change.
type Plan struct {
	From, To string
	// Profiles are the Claude Code profiles found, by name.
	Profiles []string
	// KeyRenames are project folders to rename, in the projects folders the
	// profiles use.
	KeyRenames []KeyRename
	// Rewrites are files that refer to From, with how many references each.
	Rewrites []Rewrite
	// Worktrees are git worktree links with an end inside From. Both ends
	// record the other's absolute path, so each needs `git worktree repair`
	// after the move.
	Worktrees []Worktree
	// InsideTree are files inside From that mention From: scripts, notes and
	// settings of the projects themselves. They are rewritten at their new
	// location. Those tracked by git show up afterwards as uncommitted
	// changes, for their owner to review before committing.
	InsideTree []Rewrite
	// Unscanned are text files inside From too large to scan in memory.
	Unscanned []string
	// VirtualEnvs are Python virtual environments the move affects: those
	// inside From that record their own path in it, which Python cannot move
	// (activate and the launchers pip writes keep the old path), and those
	// anywhere with an editable install of a project inside From. They are
	// left whole, never partly rewritten, for their owner to rebuild with the
	// steps each one carries.
	VirtualEnvs []VirtualEnv
	// Live are Claude Code sessions running inside From right now. Moving the
	// folder under them would split their transcripts across two keys, so
	// the move is refused until they are closed.
	Live []claudestate.Session
	// Busy are other processes working inside From, such as a shell or an
	// editor. On Windows each holds a handle that stops the folder from being
	// renamed, so the move is refused until they close or leave it.
	// Processes started by a session in Live are listed there, not here.
	Busy []Busy
	// OtherTools are files of other AI tools that refer to From. They keep
	// the path inside SQLite databases, where replacing bytes corrupts the
	// file, so they are reported and not changed.
	OtherTools []Rewrite
	// Workspaces are the other folders Claude Code has worked in, searched for
	// files that mention the folder being moved.
	Workspaces []string
	// Tasks are scheduled tasks that name the folder or run scripts that do.
	Tasks []ScheduledTask
	// RelativeMentions are files of code or configuration that mention the
	// folder below the home folder, left for the owner to review. In memory
	// and prose such mentions are rewritten with the rest.
	RelativeMentions []RelativeMention
	// Drops are project entries cut out of Claude Code state files before
	// the rewrite, so that one folder keeps one entry: the owner named, with
	// Keep, the entry that stays.
	Drops []Drop
	// Warnings are worth reading but do not stop the move.
	Warnings []string
	// Problems are things the plan refused to decide. Apply refuses a plan
	// that has any.
	Problems []string

	// sweep marks a plan for a move that already happened, whose sessions
	// run in To rather than From.
	sweep bool
	// own holds the lowered paths of the project folders that belong to the
	// move, so the search for references from outside leaves them out.
	own map[string]bool
	// stateDirs are the profiles' folders and the projects folders they use.
	// Walks for files that mention the move never enter them: Claude Code's
	// state is planned by what knows its layout, and other projects'
	// transcripts are history that is left alone.
	stateDirs []string
	// historyDirs are the projects folders, this program's folders and the
	// journals: never entered even through a link from an instruction
	// folder, which may otherwise lead into a profile's own shared folders.
	historyDirs []string
	// relTail is the folder's path below the home folder, empty when it is not
	// inside it, and relNewTail the new one's, empty when that is not.
	relTail, relNewTail string
	// keptOut are this program's folders and the journals, each also where
	// it leads when it is a link: no file in them is ever planned, however
	// a walk reached it (found by the independent review of C3: an
	// instruction folder linked into one, a memory junction and --also all
	// reached them unchecked).
	keptOut []string
}

func (p *Plan) setStateDirs(profiles []claudestate.Profile, programDirs []string, journals string) {
	for _, pr := range profiles {
		p.stateDirs = append(p.stateDirs, filepath.Clean(pr.ConfigDir))
	}
	history := claudestate.ProjectsDirs(profiles)
	for _, d := range append(slices.Clone(programDirs), journals) {
		if d == "" {
			continue
		}
		// A folder that is a link is kept out where it leads as well: found
		// by the independent review of C3, a walk reaching the real folder
		// by its own path entered it.
		p.keptOut = append(p.keptOut, filepath.Clean(d))
		if real, err := claudestate.RealPath(d); err == nil && !strings.EqualFold(filepath.Clean(real), filepath.Clean(d)) {
			p.keptOut = append(p.keptOut, filepath.Clean(real))
		}
	}
	history = append(history, p.keptOut...)
	for _, d := range history {
		p.historyDirs = append(p.historyDirs, filepath.Clean(d))
	}
	p.stateDirs = append(p.stateDirs, p.historyDirs...)
}

// inState reports whether dir is Claude Code's state, this program's
// folders or the journals, or inside them.
func (p *Plan) inState(dir string) bool {
	return inAny(dir, p.stateDirs)
}

// inHistory reports whether dir is a projects folder, this program's
// folders or the journals, or inside one.
func (p *Plan) inHistory(dir string) bool {
	return inAny(dir, p.historyDirs)
}

func inAny(dir string, roots []string) bool {
	c := filepath.Clean(dir)
	for _, r := range roots {
		if strings.EqualFold(c, r) || within(c, r) {
			return true
		}
	}
	return false
}

// inMove reports whether dir is the folder being moved or inside it, or, in
// a sweep, the folder it moved to: both are scanned as the tree.
func (p *Plan) inMove(dir string) bool {
	c := filepath.Clean(dir)
	if strings.EqualFold(c, p.From) || within(c, p.From) {
		return true
	}
	return p.sweep && (strings.EqualFold(c, p.To) || within(c, p.To))
}

func (p *Plan) markOwn(dir string) {
	if p.own == nil {
		p.own = map[string]bool{}
	}
	p.own[strings.ToLower(filepath.Clean(dir))] = true
}

// Ready reports whether the plan can be applied as it stands.
func (p *Plan) Ready() error {
	switch {
	case len(p.Live) > 0:
		where := p.From
		if p.sweep {
			where = p.To
		}
		return fmt.Errorf("migrate: %s running inside %s; close first (sessions resume afterwards)", count(len(p.Live), "Claude Code session", "Claude Code sessions"), where)
	case len(p.Busy) > 0:
		b := p.Busy[0]
		return fmt.Errorf("migrate: %s working inside %s would stop the move. The first: pid %d (%s) in %s: %s", count(len(p.Busy), "process", "processes"), p.From, b.PID, b.Name, b.Cwd, b.Advice())
	case len(p.Problems) > 0:
		return fmt.Errorf("migrate: the plan has %d unresolved problems, the first: %s", len(p.Problems), p.Problems[0])
	}
	return nil
}

// KeyRename is one Claude Code project folder to rename.
type KeyRename struct {
	ProjectsDir string
	OldKey      string
	NewKey      string
	// Cwd is the working directory the project's transcripts record, which is
	// how the folder was attributed to the move.
	Cwd string
}

// Rewrite is one file that refers to the folder being moved.
type Rewrite struct {
	Path   string
	Kind   string
	Bytes  int64
	Counts pathspell.Counts
	// Repo is the git repository a file inside the tree belongs to, if any,
	// and Tracked whether git tracks it.
	Repo    string `json:",omitempty"`
	Tracked bool   `json:",omitempty"`
	// Approx marks a count taken without path boundaries, for files only
	// reported.
	Approx bool `json:",omitempty"`
	// Relative counts the mentions written below the home folder, rewritten
	// with the rest in memory and prose.
	Relative int `json:",omitempty"`
}

// Build describes what moving opts.From to opts.To would change. It does not
// change anything.
func Build(opts Options) (*Plan, error) {
	opts = canonicalOptions(opts)
	if err := validate(opts); err != nil {
		return nil, err
	}
	profiles, err := claudestate.Profiles(opts.Home)
	if err != nil {
		return nil, err
	}

	p := &Plan{From: opts.From, To: opts.To}
	for _, pr := range profiles {
		p.Profiles = append(p.Profiles, pr.Name)
	}
	p.setStateDirs(profiles, opts.ProgramDirs, opts.Journals)
	p.setHome(opts.Home)
	p.warnSiblings()

	d := newDecisions(opts)
	seenMemory := map[string]bool{}
	for _, projects := range claudestate.ProjectsDirs(profiles) {
		if err := p.planProjects(projects, seenMemory, d); err != nil {
			return nil, err
		}
	}
	p.Problems = append(p.Problems, d.unused()...)
	for _, pr := range profiles {
		p.planProfileFiles(pr)
	}
	p.planOutside(profiles, seenMemory)
	p.planAlso(opts.Also)
	p.planWorkspaces(profiles, opts.Home)
	p.planLaunchers(opts.Home, opts.tasks)
	for _, s := range claudestate.LiveSessions(profiles) {
		if c := filepath.Clean(s.Cwd); strings.EqualFold(c, p.From) || within(c, p.From) {
			p.Live = append(p.Live, s)
		}
	}
	p.planBusy()
	p.Worktrees = findWorktrees(opts.From)
	inside, unscanned, venvs := p.scanInsideTree(opts.From, opts.From)
	p.InsideTree = inside
	p.Unscanned = append(p.Unscanned, unscanned...)
	p.VirtualEnvs = append(venvs, p.VirtualEnvs...)
	classifyByRepo(opts.From, p.InsideTree)
	p.OtherTools = scanOtherTools(opts.Home, opts.From)
	p.checkEntries(opts.Keep)

	sort.Slice(p.KeyRenames, func(i, j int) bool { return p.KeyRenames[i].OldKey < p.KeyRenames[j].OldKey })
	sort.Slice(p.Rewrites, func(i, j int) bool { return p.Rewrites[i].Path < p.Rewrites[j].Path })
	return p, nil
}

func validate(opts Options) error {
	for name, path := range map[string]string{"from": opts.From, "to": opts.To, "home": opts.Home} {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("migrate: %s must be an absolute path, got %q", name, path)
		}
	}
	info, err := os.Stat(opts.From)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("migrate: %s is not a folder that exists", opts.From)
	}
	if _, err := os.Stat(opts.To); err == nil {
		return fmt.Errorf("migrate: %s already exists; the destination has to be new", opts.To)
	}
	if !strings.EqualFold(filepath.VolumeName(opts.From), filepath.VolumeName(opts.To)) {
		return fmt.Errorf("migrate: %s and %s are on different volumes; a move between volumes is a copy, which this does not do", opts.From, opts.To)
	}
	if within(opts.To, opts.From) {
		return fmt.Errorf("migrate: %s is inside %s", opts.To, opts.From)
	}
	for _, c := range opts.Claim {
		if !filepath.IsAbs(c) || !strings.EqualFold(filepath.Clean(c), filepath.Clean(opts.From)) && !within(c, opts.From) {
			return fmt.Errorf("migrate: a claimed folder has to be an absolute path inside %s, got %q", opts.From, c)
		}
	}
	if err := validateKeptOut(opts); err != nil {
		return err
	}
	if err := validateAlso(opts.Also, opts.From, keptOut(opts)); err != nil {
		return err
	}
	for _, path := range []string{opts.From, opts.To} {
		if pathspell.LongKey(path) {
			return fmt.Errorf("migrate: the project key of %s is longer than 200 characters, and Claude Code shortens such keys in a way its documentation does not specify", path)
		}
	}
	return nil
}

// keptOut returns this program's folders and the journals, as named.
func keptOut(opts Options) []string {
	var dirs []string
	for _, d := range append(slices.Clone(opts.ProgramDirs), opts.Journals) {
		if d != "" {
			dirs = append(dirs, filepath.Clean(d))
		}
	}
	return dirs
}

// validateKeptOut refuses a folder kept out that is not an absolute path,
// and one that holds the folder moved or its new place, or lies inside
// either: a migration never moves this program's own folder, nor a folder
// into it (found by the independent review of C3: a program folder inside
// the folder moved had its files rewritten, and a move on Linux carried its
// open journal along, so the rollback could not read it).
func validateKeptOut(opts Options) error {
	for _, d := range keptOut(opts) {
		if !filepath.IsAbs(d) {
			return fmt.Errorf("migrate: this program's folder must be an absolute path, got %q", d)
		}
		for _, f := range []string{opts.From, opts.To} {
			if strings.EqualFold(d, filepath.Clean(f)) || within(d, f) || within(f, d) {
				return fmt.Errorf("migrate: this program's folder %s and %s hold one another; a migration never moves this program's own folder: set RUKI_STATION_HOME to a folder outside it first", d, f)
			}
		}
	}
	return nil
}

// planProjects attributes project folders to the move by the working
// directory their transcripts record, never by the folder name alone. A key
// is the path with separators turned into '-', so REPOS-old (a sibling) and
// REPOS\old (a subfolder) have the same key prefix.
func (p *Plan) planProjects(projects string, seenMemory map[string]bool, d *decisions) error {
	fromKey := pathspell.ProjectKey(p.From)
	entries, err := os.ReadDir(projects)
	if err != nil {
		return fmt.Errorf("migrate: reading %s: %w", projects, err)
	}
	for _, e := range entries {
		key := e.Name()
		if !e.IsDir() || !strings.EqualFold(key, fromKey) && !hasPrefixFold(key, fromKey+"-") {
			continue
		}
		dir := filepath.Join(projects, key)
		cwd, err := recordedCwd(dir)
		if err != nil {
			return err
		}
		inside := cwd != "" && (strings.EqualFold(cwd, p.From) || within(cwd, p.From))
		if inside || cwd == "" {
			// Moved, left on request, or refused: either way not a project
			// whose memory merely mentions the folder.
			p.markOwn(dir)
		}
		switch {
		case inside:
			newPath := p.To + cwd[len(p.From):]
			newKey := pathspell.ProjectKey(newPath)
			if _, err := os.Stat(filepath.Join(projects, newKey)); err == nil {
				p.Problems = append(p.Problems, fmt.Sprintf("%s cannot become %s: that project folder already exists", key, newKey))
				continue
			}
			p.KeyRenames = append(p.KeyRenames, KeyRename{ProjectsDir: projects, OldKey: key, NewKey: newKey, Cwd: cwd})
			p.planKeyFiles(dir, seenMemory)
		case cwd != "":
			// A sibling that only shares the prefix. Not ours.
		case strings.EqualFold(key, fromKey):
			// No transcript, but the name is exactly the workspace's.
			p.KeyRenames = append(p.KeyRenames, KeyRename{ProjectsDir: projects, OldKey: key, NewKey: pathspell.ProjectKey(p.To), Cwd: p.From})
			p.planKeyFiles(dir, seenMemory)
		default:
			if folder, ok := d.claimed(key); ok {
				newKey := pathspell.ProjectKey(p.To + folder[len(p.From):])
				if _, err := os.Stat(filepath.Join(projects, newKey)); err == nil {
					p.Problems = append(p.Problems, fmt.Sprintf("%s cannot become %s: that project folder already exists", key, newKey))
					continue
				}
				p.KeyRenames = append(p.KeyRenames, KeyRename{ProjectsDir: projects, OldKey: key, NewKey: newKey, Cwd: folder})
				p.planKeyFiles(dir, seenMemory)
				continue
			}
			if d.left(key) {
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s is left untouched, as asked", key))
				continue
			}
			p.Problems = append(p.Problems, fmt.Sprintf("%s has no transcript recording its folder, so it cannot be told whether it belongs to %s; left untouched. If it belongs to a folder inside, claim that folder with --claim; to move without it, --leave %s", key, p.From, key))
		}
	}
	return nil
}

// count is n followed by the singular or the plural noun.
func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// planBusy finds the processes working inside From, leaving out the live
// sessions and everything they started (shells, MCP servers), which the owner
// closes by closing the session.
func (p *Plan) planBusy() {
	busy, err := busyIn(p.From, nil)
	if err != nil {
		p.Warnings = append(p.Warnings, fmt.Sprintf("cannot tell which processes work inside the folder (%v); one that does makes the move fail, and the move then undoes itself", err))
		return
	}
	owned := map[int]bool{}
	for _, s := range p.Live {
		owned[s.PID] = true
	}
	// Descendants are found by repeated passes, since a parent may come after
	// its child in the list.
	for changed := true; changed; {
		changed = false
		for _, b := range busy {
			if !owned[b.PID] && owned[b.PPID] {
				owned[b.PID] = true
				changed = true
			}
		}
	}
	for _, b := range busy {
		if !owned[b.PID] {
			p.Busy = append(p.Busy, b)
		}
	}
}

// decisions are the owner's answers to keys the plan cannot attribute, and
// remember which were used so that one matching nothing is reported.
type decisions struct {
	claims map[string]string // lowered key -> claimed folder
	leaves map[string]string // lowered key -> key as given
	used   map[string]bool
}

func newDecisions(opts Options) *decisions {
	d := &decisions{claims: map[string]string{}, leaves: map[string]string{}, used: map[string]bool{}}
	for _, c := range opts.Claim {
		c = filepath.Clean(c)
		d.claims[strings.ToLower(pathspell.ProjectKey(c))] = c
	}
	for _, k := range opts.Leave {
		d.leaves[strings.ToLower(k)] = k
	}
	return d
}

func (d *decisions) claimed(key string) (string, bool) {
	k := strings.ToLower(key)
	folder, ok := d.claims[k]
	if ok {
		d.used["claim:"+k] = true
	}
	return folder, ok
}

func (d *decisions) left(key string) bool {
	k := strings.ToLower(key)
	_, ok := d.leaves[k]
	if ok {
		d.used["leave:"+k] = true
	}
	return ok
}

// unused reports each claim and leave that matched no key without a
// transcript, in a stable order.
func (d *decisions) unused() []string {
	var out []string
	for k, folder := range d.claims {
		if !d.used["claim:"+k] {
			out = append(out, fmt.Sprintf("--claim %s matched no project folder that lacks a transcript", folder))
		}
	}
	for k, key := range d.leaves {
		if !d.used["leave:"+k] {
			out = append(out, fmt.Sprintf("--leave %s matched no project folder that lacks a transcript", key))
		}
	}
	sort.Strings(out)
	return out
}

// planKeyFiles counts references in a project folder's transcripts, tool
// results and memory. Memory that is a junction to a shared folder is
// counted once, at its real location.
func (p *Plan) planKeyFiles(dir string, seenMemory map[string]bool) {
	memory := filepath.Join(dir, "memory")
	if real, err := claudestate.RealPath(memory); err == nil && !strings.EqualFold(filepath.Clean(real), filepath.Clean(memory)) {
		if k := strings.ToLower(filepath.Clean(real)); !seenMemory[k] {
			seenMemory[k] = true
			p.countTree(real, func(string) string { return KindMemory })
		}
	}
	p.countTree(dir, func(path string) string {
		rel, _ := filepath.Rel(dir, path)
		switch {
		case strings.HasPrefix(rel, "memory"+string(filepath.Separator)):
			return KindMemory
		case strings.HasSuffix(path, ".jsonl"):
			return KindTranscript
		default:
			return KindToolResult
		}
	})
}

// countTree counts references in every text file under root, without
// following junctions or links, which are counted where they point.
func (p *Plan) countTree(root string, kind func(string) string) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // an unreadable entry is skipped, not fatal to planning
		}
		if d.Type()&fs.ModeSymlink != 0 || d.IsDir() && path != root && isLink(path) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !isText(path) {
			return nil
		}
		p.countFile(path, kind(path))
		return nil
	})
}

func (p *Plan) countFile(path, kind string) {
	if inAny(path, p.keptOut) || !isText(path) {
		return
	}
	b, ok := readText(path)
	if !ok {
		return
	}
	counts := pathspell.Count(string(b), p.From)
	if rewrite, rel := p.planned(path, kind, counts.Total(), p.relativeCount(string(b))); rewrite {
		p.Rewrites = append(p.Rewrites, Rewrite{Path: path, Kind: kind, Bytes: int64(len(b)), Counts: counts, Relative: rel})
	}
}

// planProfileFiles counts references in the files of a profile that refer to
// projects by path. Machine identity in ~/.claude.json is never touched,
// because the rewrite only replaces the moved folder's path.
func (p *Plan) planProfileFiles(pr claudestate.Profile) {
	p.countFile(pr.StateFile, KindState)
	for _, name := range []string{"settings.json", "settings.local.json"} {
		p.countFile(filepath.Join(pr.ConfigDir, name), KindSettings)
	}
	p.countFile(filepath.Join(pr.ConfigDir, "history.jsonl"), KindHistory)
	for _, name := range []string{"installed_plugins.json", "known_marketplaces.json"} {
		p.countFile(filepath.Join(pr.ConfigDir, "plugins", name), KindPlugins)
	}
}

// recordedCwd returns the working directory recorded by the first transcript
// line that has one, or "" when no transcript records it.
func recordedCwd(dir string) (string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return "", err
	}
	sort.Strings(files)
	for _, f := range files {
		if cwd := firstCwd(f); cwd != "" {
			return filepath.Clean(cwd), nil
		}
	}
	return "", nil
}

func firstCwd(path string) string {
	fh, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = fh.Close() }() // read only
	r := bufio.NewReaderSize(fh, 1<<20)
	for range 200 {
		line, err := r.ReadBytes('\n')
		if bytes.Contains(line, []byte(`"cwd"`)) {
			var rec struct {
				Cwd string `json:"cwd"`
			}
			if json.Unmarshal(line, &rec) == nil && rec.Cwd != "" {
				return rec.Cwd
			}
		}
		if errors.Is(err, io.EOF) || err != nil {
			return ""
		}
	}
	return ""
}

// Worktree is a link between a repository and one of its linked worktrees.
type Worktree struct {
	// CommonDir is the repository's git directory, usually <main>/.git.
	CommonDir string
	// Linked is the linked worktree's folder.
	Linked string
}

// findWorktrees finds every worktree link with an end inside root: linked
// worktrees inside it, whatever repository they belong to, and repositories
// inside it whose linked worktrees live elsewhere.
func findWorktrees(root string) []Worktree {
	seen := map[string]bool{}
	var out []Worktree
	add := func(w Worktree) {
		w.CommonDir, w.Linked = filepath.Clean(w.CommonDir), filepath.Clean(w.Linked)
		if k := strings.ToLower(w.Linked); !seen[k] {
			seen[k] = true
			out = append(out, w)
		}
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // unreadable folders are skipped
		}
		if d.Name() != ".git" {
			if d.IsDir() && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			// A repository: its linked worktrees, wherever they are.
			admins, _ := filepath.Glob(filepath.Join(path, "worktrees", "*", "gitdir"))
			for _, a := range admins {
				if target := readPointer(a, ""); target != "" {
					add(Worktree{CommonDir: path, Linked: filepath.Dir(target)})
				}
			}
			return filepath.SkipDir
		}
		// A linked worktree: .git is a file naming its admin folder.
		admin := readPointer(path, "gitdir:")
		if admin == "" {
			return nil
		}
		common := filepath.Join(admin, "..", "..")
		if rel := readPointer(filepath.Join(admin, "commondir"), ""); rel != "" {
			if filepath.IsAbs(rel) {
				common = rel
			} else {
				common = filepath.Join(admin, rel)
			}
		}
		add(Worktree{CommonDir: common, Linked: filepath.Dir(path)})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Linked < out[j].Linked })
	return out
}

// readPointer reads a one-line file that holds a path, after an optional
// prefix such as "gitdir:". Git writes these with forward slashes.
func readPointer(path, prefix string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(b))
	if prefix != "" {
		if !strings.HasPrefix(line, prefix) {
			return ""
		}
		line = strings.TrimSpace(line[len(prefix):])
	}
	if line == "" {
		return ""
	}
	return filepath.Clean(filepath.FromSlash(line))
}

// maxInMemory is the largest file rewritten in memory. Rewriting holds the
// file, a lowered copy and the result at once, so this bounds memory at about
// a gigabyte. Larger text files are listed, never silently passed over.
const maxInMemory = 256 << 20

// KindProjectFile is a file of the projects themselves, inside the tree.
const KindProjectFile = "project-file"

// scanInsideTree finds project files inside root that mention needle, the
// text files too large to scan, and the Python virtual environments that
// record needle. A plan looks for the folder itself, so both are the folder
// being moved; a sweep walks the new folder looking for the old one. A virtual
// environment is told by its pyvenv.cfg, not by its name, and is never
// scanned for files to rewrite.
func (p *Plan) scanInsideTree(root, needle string) (found []Rewrite, unscanned []string, venvs []VirtualEnv) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // unreadable entries are skipped
		}
		if d.IsDir() {
			if inAny(path, p.keptOut) {
				return filepath.SkipDir
			}
			if isVirtualEnv(path) {
				if recordsPath(path, needle) {
					venvs = append(venvs, VirtualEnv{Path: path, Python: venvPython(path), Editable: venvEditables(path, needle)})
				}
				return filepath.SkipDir
			}
			if skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		// A .git file is a linked worktree's pointer to its repository. Git
		// rewrites it when the worktree is repaired, which keeps both ends of
		// the link in step; rewriting it here as well would be a second writer.
		if !d.Type().IsRegular() || d.Name() == ".git" || !isText(path) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil //nolint:nilerr // vanished between listing and reading
		}
		if info.Size() > maxInMemory {
			unscanned = append(unscanned, path)
			return nil
		}
		// G122: a link swapped in after the walk could make this read another
		// file of the same user, who is the one running the tool. Apply
		// renames over the path, which replaces a link and never writes
		// through it.
		b, ok := readText(path)
		if !ok {
			return nil // unreadable, or binary past its first bytes
		}
		counts := pathspell.Count(string(b), needle)
		if rewrite, rel := p.planned(path, KindProjectFile, counts.Total(), p.relativeCount(string(b))); rewrite {
			found = append(found, Rewrite{Path: path, Kind: KindProjectFile, Bytes: info.Size(), Counts: counts, Relative: rel})
		}
		return nil
	})
	return found, unscanned, venvs
}

// isVirtualEnv reports whether dir is a Python virtual environment, which
// PEP 405 marks with a pyvenv.cfg at its top.
func isVirtualEnv(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "pyvenv.cfg"))
	return err == nil && info.Mode().IsRegular()
}

// recordsPath reports whether the virtual environment at dir records root in
// the files that hold its location: pyvenv.cfg and the activate scripts of
// Windows (Scripts) and POSIX (bin) layouts.
func recordsPath(dir, root string) bool {
	for _, name := range []string{
		"pyvenv.cfg",
		filepath.Join("Scripts", "activate"),
		filepath.Join("Scripts", "activate.bat"),
		filepath.Join("bin", "activate"),
	} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil && pathspell.Count(string(b), root).Total() > 0 {
			return true
		}
	}
	return false
}

// classifyByRepo records, for each file, the git repository that holds it and
// whether git tracks it, so the owner knows which changes will show up in
// `git status` after the move.
func classifyByRepo(root string, files []Rewrite) {
	tracked := map[string]map[string]bool{}
	for i := range files {
		repo := enclosingRepo(root, filepath.Dir(files[i].Path))
		if repo == "" {
			continue
		}
		files[i].Repo = repo
		set, ok := tracked[repo]
		if !ok {
			set = gitTracked(repo)
			tracked[repo] = set
		}
		rel, err := filepath.Rel(repo, files[i].Path)
		if err == nil {
			files[i].Tracked = set[strings.ToLower(filepath.ToSlash(rel))]
		}
	}
}

// enclosingRepo is the nearest folder from dir up to root that holds a .git
// entry, a repository or a worktree.
func enclosingRepo(root, dir string) string {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		if strings.EqualFold(filepath.Clean(dir), filepath.Clean(root)) {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir || !within(parent, root) && !strings.EqualFold(parent, root) {
			return ""
		}
		dir = parent
	}
}

// gitTracked lists the files git tracks in repo, lowered for comparison on a
// case-insensitive file system. A repository git cannot read yields an empty
// set, which reports its files as untracked: the cautious reading, since the
// owner is told to review untracked changes as well.
func gitTracked(repo string) map[string]bool {
	out, err := runGit(false, "-C", repo, "-c", "core.quotepath=off", "ls-files", "-z")
	set := map[string]bool{}
	if err != nil {
		return set
	}
	for _, f := range bytes.Split(out, []byte{0}) {
		if len(f) > 0 {
			set[strings.ToLower(string(f))] = true
		}
	}
	return set
}

// otherTools are the state folders of AI coding tools other than Claude Code,
// relative to the home directory. Their references are reported so that the
// owner knows what a move leaves behind; migrating them needs each tool's own
// schema and is not done here.
var otherTools = []struct{ name, dir string }{
	{"codex", ".codex"},
	{"opencode", filepath.Join(".local", "share", "opencode")},
	{"opencode", filepath.Join(".config", "opencode")},
}

// scanOtherTools counts references to from in other tools' state. The counts
// are taken by streaming, without path boundaries, because the largest of
// these files are databases of gigabytes; they are marked approximate.
// Backups those tools keep are history, not state, and are not counted: one
// OpenCode backup listing every project made each plan report the same 25.
func scanOtherTools(home, from string) []Rewrite {
	var out []Rewrite
	for _, t := range otherTools {
		root := filepath.Join(home, t.dir)
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() && path != root && strings.EqualFold(d.Name(), "backups") {
				return filepath.SkipDir
			}
			if err != nil || !d.Type().IsRegular() {
				return nil //nolint:nilerr // unreadable entries are skipped
			}
			n, size := pathspell.CountStream(path, from)
			if n > 0 {
				var c pathspell.Counts
				c[pathspell.Windows] = n
				out = append(out, Rewrite{Path: path, Kind: t.name, Bytes: size, Counts: c, Approx: true})
			}
			return nil
		})
	}
	return out
}

// isLink reports whether path is a junction or a symbolic link.
func isLink(path string) bool {
	real, err := claudestate.RealPath(path)
	return err == nil && !strings.EqualFold(filepath.Clean(real), filepath.Clean(path))
}

func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) &&
		hasPrefixFold(filepath.Clean(path), filepath.Clean(dir)+string(filepath.Separator))
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// warnSiblings warns about folders beside the one being moved whose names
// continue its name past a character that is not a letter or a digit, such as
// REPOS-old or REPOS_old next to REPOS. A project key turns every such
// character into '-', so in the key form a mention of the sibling's project
// folder reads exactly like a subfolder of the moved one, and is rewritten
// as one. The paths themselves are told apart; only mentions of the keys are
// at risk.
func (p *Plan) warnSiblings() {
	parent, name := filepath.Dir(p.From), filepath.Base(p.From)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() || len(n) <= len(name) || !strings.EqualFold(n[:len(name)], name) || isASCIIAlnum(n[len(name)]) {
			continue
		}
		sib := filepath.Join(parent, n)
		p.Warnings = append(p.Warnings, fmt.Sprintf("%s sits beside the folder and its project key, %s, starts like the key of a subfolder of it; a mention of that key in text is rewritten as if it were one", sib, pathspell.ProjectKey(sib)))
	}
}

func isASCIIAlnum(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}
