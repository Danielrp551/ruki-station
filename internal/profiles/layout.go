package profiles

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/proc"
)

// What a shared folder of a profile is, against the machine's store of it.
const (
	// TheStore is the store itself: a folder of the profile's own that most
	// profiles' entries lead to (as the default profile's sessions).
	TheStore = "the store"
	// Linked is a link to the store: as milestone 4 wants it (M4-1).
	Linked = "linked to the store"
	// Elsewhere is a link to another folder than the store.
	Elsewhere = "linked elsewhere"
	// Own is a folder of the profile's own that is not the store: config
	// profiles --join makes it a link, and keeps it apart whole.
	Own = "a folder of its own"
	// Missing is no entry at all.
	Missing = "missing"
	// Gone is a link to a folder that is gone.
	Gone = "a link to a folder that is gone"
	// NotAFolder is an entry that is a file, or a link to one.
	NotAFolder = "not a folder"
	// Unreadable is an entry the system refuses to say anything of; Err
	// says why.
	Unreadable = "does not read"
)

// What a declared link of a profile is, against its declaration.
const (
	AsDeclared = "as declared"
	Other      = "leads elsewhere"
	NotALink   = "not a link"
	InConflict = "in conflict in the declaration"
)

// Layout is how the profiles the config group declares this machine enables
// stand on it (design 33, "The profile layout read", L7). Reading it changes
// nothing.
type Layout struct {
	Home string `json:"home"`
	// Stores are this machine's store of each folder of aiconfig.Shared:
	// the folder most profiles use, the default's on a tie.
	Stores []Store `json:"stores"`
	// Profiles are the declared profiles, in the declarations' order.
	Profiles []State `json:"profiles"`
	// Nested are the links one level inside the profiles' projects folders,
	// projects/<key>/memory: said, never touched.
	Nested []Nested `json:"nested"`
	// Running is how many Claude Code programs (claude.exe) run now, a
	// launcher and the program it started counted once; normalizing waits
	// for none (R2). -1 when this system does not say.
	Running int `json:"running"`
}

// Store is the machine's store of one shared folder, "" when no profile
// has it.
type Store struct {
	Name   string `json:"name"`
	Folder string `json:"folder"`
}

// State is one declared profile on the machine.
type State struct {
	ID     string `json:"id"`
	Folder string `json:"folder"`
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	// Problem is what its declaration does not say as it should.
	Problem string   `json:"problem,omitempty"`
	Shared  []Shared `json:"shared"`
	Links   []Link   `json:"links"`
	// Broken are its other top-level links, to folders that are gone.
	Broken []string `json:"broken"`
}

// Shared is one folder of aiconfig.Shared in a profile.
type Shared struct {
	Name string `json:"name"`
	// Declared is set when the profile's declaration shares it; M4-1
	// shares every one.
	Declared bool   `json:"declared"`
	Kind     string `json:"kind"`
	// Real is the folder it is or leads to; Via, for a link to the store,
	// the link it leads through first, when that is another link (another
	// profile's): replacing that one would break this one.
	Real string `json:"real,omitempty"`
	Via  string `json:"via,omitempty"`
	// Files and Bytes are what a folder of its own holds.
	Files int   `json:"files,omitempty"`
	Bytes int64 `json:"bytes,omitempty"`
	// Err is why an entry does not read.
	Err string `json:"err,omitempty"`
}

// Link is one of a profile's declared top-level links.
type Link struct {
	Name string `json:"name"`
	// Want is where its declaration says it leads, this machine's home put
	// back in; Have where it leads.
	Want string `json:"want"`
	Have string `json:"have,omitempty"`
	Kind string `json:"kind"`
	Err  string `json:"err,omitempty"`
}

// Nested is a link inside a projects folder.
type Nested struct {
	Path   string `json:"path"`
	Target string `json:"target"`
	Gone   bool   `json:"gone"`
}

// running counts the Claude Code programs running now; a test sets its own.
var running = func() int {
	snap, err := proc.Take()
	if err != nil {
		return -1
	}
	return count(snap, proc.Image)
}

// Running is how many Claude Code programs run now, -1 when this system does not
// say: not known is not none.
func Running() int { return running() }

// count counts the Claude Code programs in snap: those named claude.exe
// (claude elsewhere) whose parent is not one too, so that the default
// profile's launcher, named claude.exe, and the program it starts count once
// (found by the independent review of step 14d's third commit: they counted
// twice). Claude Code run through Node is not seen. The desktop application's
// program has the same name and is no Claude Code: it is told by its path, where
// Windows keeps the applications of its store, and one whose path cannot be read
// is counted. Any other is one, wherever it is: an editor's extension brings its
// own, and so does that application, which stands for none that it starts.
func count(snap proc.Snapshot, image func(pid int) (string, error)) int {
	claude := func(name string) bool { return strings.EqualFold(name, "claude.exe") || name == "claude" }
	code := map[int]bool{}
	for _, p := range snap {
		if !claude(p.Name) {
			continue
		}
		path, err := image(p.PID)
		code[p.PID] = err != nil || !strings.Contains(strings.ToLower(strings.ReplaceAll(path, `\`, "/")), "/windowsapps/claude_")
	}
	n := 0
	for _, p := range snap {
		if code[p.PID] && !code[p.PPID] {
			n++
		}
	}
	return n
}

// Read reads how declared, the profiles this machine enables, stand in home.
func Read(home string, declared []Profile) (Layout, error) {
	l := Layout{Home: home, Running: running()}
	stores, err := aiconfig.Stores(home)
	if err != nil {
		return l, err
	}
	store := map[string]string{}
	for _, s := range stores {
		l.Stores = append(l.Stores, Store{Name: s.Name, Folder: s.Folder})
		store[s.Name] = s.Folder
	}
	projects := map[string]bool{}
	for _, p := range declared {
		st := State{ID: p.ID, Folder: p.Folder, Problem: p.Problem}
		if p.Folder != "" {
			st.Path = filepath.Join(home, p.Folder)
			if info, err := os.Stat(st.Path); err == nil && info.IsDir() {
				st.Exists = true
			}
		}
		if st.Exists {
			for _, name := range aiconfig.Shared {
				sh := shared(filepath.Join(st.Path, name), store[name])
				sh.Name, sh.Declared = name, slices.Contains(p.Shared, name)
				if name == "projects" && sh.Real != "" && sh.Kind != NotAFolder {
					projects[sh.Real] = true
				}
				st.Shared = append(st.Shared, sh)
			}
			st.Links = links(home, st.Path, p)
			st.Broken = broken(st.Path, p)
		}
		l.Profiles = append(l.Profiles, st)
	}
	for _, dir := range slices.Sorted(maps.Keys(projects)) {
		l.Nested = append(l.Nested, nested(dir)...)
	}
	return l, nil
}

// shared says what the entry at path is, against the store.
func shared(path, store string) Shared {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return Shared{Kind: Missing}
	} else if err != nil {
		return Shared{Kind: Unreadable, Err: err.Error()}
	}
	via, linked := link.Read(path)
	real, err := claudestate.RealPath(path)
	switch {
	case err != nil && linked:
		return Shared{Kind: Gone}
	case err != nil:
		return Shared{Kind: Unreadable, Err: err.Error()}
	}
	real = filepath.Clean(real)
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return Shared{Kind: NotAFolder, Real: real}
	}
	isStore := store != "" && (real == store || sameFolder(real, store))
	switch {
	case linked && isStore:
		sh := Shared{Kind: Linked, Real: real}
		if _, chained := link.Read(via); chained {
			sh.Via = via
		}
		return sh
	case linked:
		return Shared{Kind: Elsewhere, Real: real}
	case isStore:
		return Shared{Kind: TheStore, Real: real}
	}
	files, bytes := size(path)
	return Shared{Kind: Own, Real: real, Files: files, Bytes: bytes}
}

// sameFolder compares two folders by identity: where the system keeps one
// spelling of a path apart from another (on macOS), by spelling alone two
// names of one folder would be two folders.
func sameFolder(a, b string) bool {
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	return err == nil && os.SameFile(sa, sb)
}

// size counts the files under dir and their bytes, links not followed; an
// entry that does not read is passed over, as a size is said, not acted on.
func size(dir string) (int, int64) {
	files, bytes := 0, int64(0)
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // passed over: the size is a guide for a person
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			files++
			bytes += info.Size()
		}
		return nil
	})
	return files, bytes
}

// links says each of p's declared links as it stands in its folder, path.
// A target declared relative is the link's own folder's, as the system
// reads it.
func links(home, path string, p Profile) []Link {
	var out []Link
	names := map[string]bool{}
	for name := range p.Links {
		names[name] = true
	}
	for _, name := range p.LinksInConflict {
		names[name] = true
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		l := Link{Name: name}
		if slices.Contains(p.LinksInConflict, name) {
			l.Kind = InConflict
			out = append(out, l)
			continue
		}
		l.Want = aiconfig.Render(p.Links[name], home)
		if !filepath.IsAbs(l.Want) {
			l.Want = filepath.Join(path, l.Want)
		}
		l.Want = filepath.Clean(l.Want)
		entry := filepath.Join(path, name)
		_, linked := link.Read(entry)
		_, err := os.Lstat(entry)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			l.Kind = Missing
		case err != nil:
			l.Kind, l.Err = Unreadable, err.Error()
		case !linked:
			l.Kind = NotALink
		default:
			real, err := claudestate.RealPath(entry)
			if err != nil {
				l.Kind = Gone
				break
			}
			l.Have = filepath.Clean(real)
			l.Kind = Other
			if want, err := claudestate.RealPath(l.Want); err == nil && (filepath.Clean(want) == l.Have || sameFolder(want, l.Have)) {
				l.Kind = AsDeclared
			}
		}
		out = append(out, l)
	}
	return out
}

// broken are the top-level links of the profile folder at path, other than
// its shared folders and declared links, to folders that are gone.
func broken(path string, p Profile) []string {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if slices.Contains(aiconfig.Shared, name) || p.Links[name] != "" || slices.Contains(p.LinksInConflict, name) {
			continue
		}
		entry := filepath.Join(path, name)
		if _, linked := link.Read(entry); !linked {
			continue
		}
		if _, err := claudestate.RealPath(entry); err != nil {
			out = append(out, entry)
		}
	}
	return out
}

// nested are the links in the projects folder dir, one level down, in the
// shape Claude Code's memory takes: <key>/memory.
func nested(dir string) []Nested {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Nested
	for _, e := range entries {
		memory := filepath.Join(dir, e.Name(), "memory")
		target, linked := link.Read(memory)
		if !linked {
			continue
		}
		_, err := claudestate.RealPath(memory)
		out = append(out, Nested{Path: memory, Target: target, Gone: err != nil})
	}
	return out
}
