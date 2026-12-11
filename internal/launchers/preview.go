package launchers

import (
	"bytes"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/launch"
	"github.com/Danielrp551/ruki-station/internal/profiles"
)

// Profile is one profile this machine enables, as its config root declares
// it (profiles.Declared).
type Profile = profiles.Profile

// Unset are the variables every launcher clears, as the scripts it takes
// the place of did.
var Unset = []string{"CLAUDE_CODE_PLUGIN_CACHE_DIR"}

// LockName is the file in the launchers' folder that one Apply at a time
// holds; it is Ruki's own, never a leftover.
const LockName = ".ruki-launchers.lock"

// launchPackage is ruki-launch's package: every build of it, of any
// release, names it as its main in the Go build information it carries,
// which -s, -w and -trimpath leave in. That is how a launcher program is
// told apart from any other (found by the independent review of the second
// commit: a .launch beside a file, or one release's bytes, told it wrong).
const launchPackage = "github.com/Danielrp551/ruki-station/cmd/ruki-launch"

// checked are the folders of Shared a launcher's profile must take from the
// machine's store (design 33, L8; milestone 4, R1): memory and the sessions
// registry, which a profile writing elsewhere would split.
var checked = []string{"projects", "sessions"}

// Shells are the ways a name is looked up on a PATH, each in its own order,
// as Run's commands are: cmd tries PATHEXT's extensions in each folder;
// PowerShell a .ps1 first, then PATHEXT's; Git Bash a file of the name
// itself, then the name with .exe; Node and Python an .exe alone (found by
// the independent review of the second commit: one order was judged).
var Shells = []string{"cmd", "PowerShell", "Git Bash", "Node and Python"}

func (o Options) shellExts() [][]string {
	return [][]string{o.Exts, append([]string{".ps1"}, o.Exts...), {"", ".exe"}, {".exe"}}
}

// Search is one PATH a launcher's name is looked up in.
type Search struct {
	// Label says whose PATH it is, to a person: "new terminals".
	Label string
	Dirs  []string
	// Fixed is how many of Dirs come before the user PATH (the machine
	// PATH's folders): a folder put first in the user PATH still comes after
	// them. User is set for the search the PATH command changes.
	Fixed int
	User  bool
}

// Options are what a preview needs besides the profiles.
type Options struct {
	// Home is the user's home, where the profiles' folders are.
	Home string
	// Dir is the launchers' folder.
	Dir string
	// Source is the ruki-launch.exe the launchers are copies of.
	Source string
	// Program is the real claude.exe.
	Program string
	// Searches are the PATHs a name is looked up in.
	Searches []Search
	// Exts are the extensions a name is looked up with, PATHEXT's, with
	// their dots.
	Exts []string
}

// State is what Apply does to a launcher's file.
type State string

// The states: no file there, a file as it would be written (left), another
// (replaced).
const (
	New     State = "new"
	Same    State = "same"
	Changed State = "changed"
)

// Launcher is one launcher a preview makes.
type Launcher struct {
	Profile Profile
	File    launch.File
	// Exe and Launch are what Apply does to <name>.exe and <name>.launch.
	Exe, Launch State
	// Shadows are the commands its name runs today, in any shell, other than
	// the real program, that it comes before once its folder is first in the
	// user PATH: none of the machine PATH's.
	Shadows []string
}

// Kept is a profile no launcher is made for: its name runs a command today
// that a launcher does not take the place of (design 33, D14d-3).
type Kept struct {
	Profile Profile
	// Command is that command, and Shell the first of Shells that runs it.
	Command, Shell string
	Why            string
}

// Name is what one launcher's name runs, in each search.
type Name struct {
	Name string
	Runs []Run
}

// Run is what a name runs in one search.
type Run struct {
	Search string
	// Commands are what each of Shells runs, "" for nothing.
	Commands []string
	// Before are commands in a folder of the machine PATH: the launchers'
	// folder, first in the user PATH, still comes after them.
	Before []string
}

// Plan is what a preview found, and what Apply does.
type Plan struct {
	Dir, Source, Program string
	// SourceDigest is the SHA-256 of Source, which Apply checks again.
	SourceDigest string
	Launchers    []Launcher
	Kept         []Kept
	// Extra are launchers in Dir that no profile gets: left as they are.
	Extra []string
	// Leftovers are what an Apply leaves in Dir: launchers moved aside
	// while they ran, and writes stopped midway. Apply removes them when
	// nothing runs them.
	Leftovers []string
	// Foreign are files in Dir that Ruki did not make: Apply refuses while
	// any is there, and never touches one.
	Foreign []string
	// Problems are what keeps Apply from changing anything, each said.
	Problems []string
	Names    []Name
	// UserAt is where Dir stands in the user PATH, 0 for first; -1 when it
	// is not in it, or when no search is the user's.
	UserAt int
}

// leftover is the name of a launcher moved aside, or of one written beside
// its place and not yet put there.
var leftover = regexp.MustCompile(`(?i)^[A-Za-z0-9][A-Za-z0-9_.-]*\.exe\.(old|new)-[0-9TZ.]+$`)

// Preview plans the launchers for profiles in o.Dir, changing nothing.
func Preview(profiles []Profile, o Options) (Plan, error) {
	p := Plan{Dir: o.Dir, Source: o.Source, Program: o.Program, UserAt: -1}
	src, err := os.ReadFile(o.Source)
	switch {
	case err != nil:
		p.Problems = append(p.Problems, fmt.Sprintf("the launcher program %s does not read (%v): a release with ruki-launch installs it beside ruki-station", o.Source, err))
		src = nil
	case !bytes.HasPrefix(src, []byte("MZ")) || !IsLauncher(o.Source):
		p.Problems = append(p.Problems, fmt.Sprintf("the launcher program %s is not a Windows build of ruki-launch", o.Source))
		src = nil
	default:
		sum := sha256.Sum256(src)
		p.SourceDigest = hex.EncodeToString(sum[:])
		switch err := launch.Check(launch.File{Program: o.Program}, o.Source); {
		case err != nil:
			p.Problems = append(p.Problems, fmt.Sprintf("the real Claude Code: %v (--claude names it)", err))
		case IsLauncher(o.Program):
			p.Problems = append(p.Problems, fmt.Sprintf("the real Claude Code %s is a launcher, a build of ruki-launch (--claude names it)", o.Program))
		case sameFolder(filepath.Dir(o.Program), o.Dir):
			p.Problems = append(p.Problems, fmt.Sprintf("the real Claude Code %s is in the launchers' folder (--claude names it)", o.Program))
		}
	}
	ours, err := p.list()
	if err != nil {
		return p, err
	}
	stores, err := aiconfig.Stores(o.Home)
	if err != nil {
		return p, err
	}
	names := map[string]int{}
	for _, pr := range profiles {
		if pr.Launcher != "" {
			names[strings.ToLower(pr.Launcher)]++
		}
	}
	wanted := map[string]bool{}
	for _, pr := range profiles {
		if pr.Problem != "" {
			p.Problems = append(p.Problems, pr.ID+": "+pr.Problem)
			if pr.Launcher != "" {
				wanted[strings.ToLower(pr.Launcher)] = true
			}
			continue
		}
		if names[strings.ToLower(pr.Launcher)] > 1 {
			p.Problems = append(p.Problems, fmt.Sprintf("%s: its launcher's name %s is another profile's too", pr.ID, pr.Launcher))
			wanted[strings.ToLower(pr.Launcher)] = true
			continue
		}
		f := launch.File{Format: launch.Format, Tool: "claude", Program: o.Program, Unset: slices.Clone(Unset)}
		if !pr.Default {
			f.ConfigDir = filepath.Join(o.Home, pr.Folder)
		}
		if why := o.kept(pr, f); why != nil {
			// Its launcher, if one was made before, is no profile's now:
			// said as extra, since it still runs first for that name.
			p.Kept = append(p.Kept, *why)
			continue
		}
		wanted[strings.ToLower(pr.Launcher)] = true
		if problem := checkProfile(o.Home, pr, f, stores); problem != "" {
			p.Problems = append(p.Problems, pr.ID+": "+problem)
			continue
		}
		l, err := p.launcher(pr, f, src)
		if err != nil {
			return p, err
		}
		for _, s := range o.Searches {
			for _, c := range o.lookups(after(s), pr.Launcher, true) {
				if c != "" && !sameFile(c, o.Program) && !slices.Contains(l.Shadows, c) {
					l.Shadows = append(l.Shadows, c)
				}
			}
		}
		p.Launchers = append(p.Launchers, l)
	}
	for _, name := range ours {
		if !wanted[strings.ToLower(name)] {
			p.Extra = append(p.Extra, name)
		}
	}
	p.names(o)
	return p, nil
}

// IsLauncher tells whether the file at path is a build of ruki-launch, of
// any release.
func IsLauncher(path string) bool {
	bi, err := buildinfo.ReadFile(path)
	return err == nil && bi.Path == launchPackage
}

// list sorts what is in the launchers' folder: the names of Ruki's
// launchers are returned, leftovers and foreign files noted. Ruki's own are
// builds of ruki-launch, named <name>.exe, and the .launch files that read;
// leftovers are builds of ruki-launch moved aside or written beside their
// place, and atomicfile's temporary files; the lock is Ruki's too. Anything
// else, a folder or a link included, is foreign.
func (p *Plan) list() ([]string, error) {
	entries, err := os.ReadDir(p.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("launchers: %w", err)
	}
	ours := map[string]string{}
	for _, e := range entries {
		name := e.Name()
		path := filepath.Join(p.Dir, name)
		lower := strings.ToLower(name)
		switch {
		case !e.Type().IsRegular():
			p.Foreign = append(p.Foreign, path)
		case name == LockName:
		case strings.HasPrefix(name, atomicfile.TempPrefix):
			p.Leftovers = append(p.Leftovers, path)
		case leftover.MatchString(name):
			if !IsLauncher(path) {
				p.Foreign = append(p.Foreign, path+" (named as a launcher moved aside, but no build of ruki-launch)")
				continue
			}
			p.Leftovers = append(p.Leftovers, path)
		case strings.HasSuffix(lower, launch.Ext):
			if _, err := launch.Read(path); err != nil {
				p.Foreign = append(p.Foreign, path+" (it does not read as a launcher's file)")
				continue
			}
			base := name[:len(name)-len(launch.Ext)]
			ours[strings.ToLower(base)] = base
		case strings.HasSuffix(lower, ".exe"):
			if !IsLauncher(path) {
				p.Foreign = append(p.Foreign, path+" (no build of ruki-launch)")
				continue
			}
			base := name[:len(name)-len(".exe")]
			ours[strings.ToLower(base)] = base
		default:
			p.Foreign = append(p.Foreign, path)
		}
	}
	if len(p.Foreign) > 0 {
		p.Problems = append(p.Problems, fmt.Sprintf("%s holds files Ruki did not make: move them out of it", p.Dir))
	}
	var out []string
	for _, k := range slices.Sorted(maps.Keys(ours)) {
		out = append(out, ours[k])
	}
	return out, nil
}

// kept says why pr gets no launcher, nil when it gets one: what its name
// runs today, in any search and any shell, leaving the launchers' folder
// out, is neither nothing, the real program, a launcher of Ruki's (a build
// of ruki-launch whose .launch reads), nor a cmd script that only sets
// CLAUDE_CONFIG_DIR to this profile's folder and starts Claude Code.
func (o Options) kept(pr Profile, f launch.File) *Kept {
	for _, s := range o.Searches {
		for i, c := range o.lookups(s.Dirs, pr.Launcher, true) {
			if c == "" || sameFile(c, o.Program) {
				continue
			}
			if _, err := launch.Read(launch.FileFor(c)); err == nil && IsLauncher(c) {
				continue
			}
			switch strings.ToLower(filepath.Ext(c)) {
			case ".cmd", ".bat":
				if folder, plain := aiconfig.ScriptProfile(c, o.Home); plain && strings.EqualFold(folder, f.ConfigDir) {
					continue
				}
				return &Kept{Profile: pr, Command: c, Shell: Shells[i],
					Why: "it is not a script that only sets CLAUDE_CONFIG_DIR to this profile's folder and starts Claude Code"}
			}
			return &Kept{Profile: pr, Command: c, Shell: Shells[i], Why: "it is not a script a launcher takes the place of"}
		}
	}
	return nil
}

// checkProfile says what keeps a launcher for pr from starting it as
// declared: its folder missing, or a folder of checked that is not the
// machine's store, each read from the profile's own folder (found by the
// independent review of the second commit: a profile not yet started, with
// no settings, read as having none).
func checkProfile(home string, pr Profile, f launch.File, stores []aiconfig.Store) string {
	if f.ConfigDir != "" {
		if st, err := os.Stat(f.ConfigDir); err != nil || !st.IsDir() {
			return fmt.Sprintf("its folder %s is not there", f.ConfigDir)
		}
	}
	for _, s := range stores {
		if !slices.Contains(checked, s.Name) || s.Folder == "" {
			continue
		}
		path := filepath.Join(home, pr.Folder, s.Name)
		if _, err := os.Lstat(path); err != nil {
			return fmt.Sprintf("it has no %s folder, where this machine's profiles share %s: milestone 4 makes a profile's links first (R1)", s.Name, s.Folder)
		}
		real, err := claudestate.RealPath(path)
		if err != nil {
			return fmt.Sprintf("its %s is a link to a folder that is gone, where this machine's profiles share %s (R1)", s.Name, s.Folder)
		}
		if real = filepath.Clean(real); real != s.Folder {
			return fmt.Sprintf("its %s is %s, not %s, which this machine's profiles share: what it wrote would not be where theirs is (R1)", s.Name, real, s.Folder)
		}
	}
	return ""
}

// launcher plans pr's launcher: what Apply does to its two files.
func (p *Plan) launcher(pr Profile, f launch.File, src []byte) (Launcher, error) {
	l := Launcher{Profile: pr, File: f, Exe: New, Launch: New}
	want, err := launch.Encode(f)
	if err != nil {
		return l, err
	}
	exe := filepath.Join(p.Dir, pr.Launcher+".exe")
	if _, err := os.Lstat(exe); err == nil {
		l.Exe = Changed
		if src != nil && sameBytes(exe, src) {
			l.Exe = Same
		}
	}
	if have, err := os.ReadFile(filepath.Join(p.Dir, pr.Launcher+launch.Ext)); err == nil {
		l.Launch = Changed
		if bytes.Equal(have, want) {
			l.Launch = Same
		}
	}
	return l, nil
}

// names says what each launcher's name, made or kept, runs in each search,
// and where the launchers' folder stands in the user PATH.
func (p *Plan) names(o Options) {
	var all []string
	for _, l := range p.Launchers {
		all = append(all, l.Profile.Launcher)
	}
	for _, k := range p.Kept {
		all = append(all, k.Profile.Launcher)
	}
	for _, name := range all {
		n := Name{Name: name}
		for _, s := range o.Searches {
			r := Run{Search: s.Label, Commands: o.lookups(s.Dirs, name, false)}
			if s.Fixed > 0 && s.Fixed <= len(s.Dirs) {
				for _, c := range o.lookups(s.Dirs[:s.Fixed], name, true) {
					if c != "" && !slices.Contains(r.Before, c) {
						r.Before = append(r.Before, c)
					}
				}
			}
			n.Runs = append(n.Runs, r)
		}
		p.Names = append(p.Names, n)
	}
	for _, s := range o.Searches {
		if !s.User || s.Fixed > len(s.Dirs) {
			continue
		}
		for i, d := range s.Dirs[s.Fixed:] {
			if samePath(d, o.Dir) {
				p.UserAt = i
				break
			}
		}
	}
}

// after is the part of s a folder first in the user PATH comes before: the
// whole of it, but the machine PATH's folders.
func after(s Search) []string {
	if s.Fixed > 0 && s.Fixed <= len(s.Dirs) {
		return s.Dirs[s.Fixed:]
	}
	return s.Dirs
}

// lookups are what each of Shells runs for name in dirs, the launchers'
// folder left out when skip is set: "" for nothing.
func (o Options) lookups(dirs []string, name string, skip bool) []string {
	var out []string
	for _, exts := range o.shellExts() {
		out = append(out, o.first(dirs, name, exts, skip))
	}
	return out
}

// first is the first command named name in dirs, each folder tried with
// each of exts in turn, the launchers' folder left out when skip is set: ""
// for none.
func (o Options) first(dirs []string, name string, exts []string, skip bool) string {
	for _, d := range dirs {
		d = strings.Trim(strings.TrimSpace(d), `"`)
		if d == "" || !filepath.IsAbs(d) || skip && samePath(d, o.Dir) {
			continue
		}
		for _, ext := range exts {
			path := filepath.Join(d, name+ext)
			if st, err := os.Stat(path); err == nil && !st.IsDir() {
				return path
			}
		}
	}
	return ""
}

// samePath compares two folders' paths as Windows does, by spelling: a
// folder may be named in PATH without being there yet.
func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) || sameFolder(a, b)
}

// sameFolder compares two folders by identity.
func sameFolder(a, b string) bool {
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	return err == nil && sa.IsDir() && sb.IsDir() && os.SameFile(sa, sb)
}

// sameFile compares two files by identity.
func sameFile(a, b string) bool {
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	return err == nil && os.SameFile(sa, sb)
}

// sameBytes tells whether the file at path holds want.
func sameBytes(path string, want []byte) bool {
	st, err := os.Stat(path)
	if err != nil || st.Size() != int64(len(want)) {
		return false
	}
	have, err := os.ReadFile(path)
	return err == nil && bytes.Equal(have, want)
}
