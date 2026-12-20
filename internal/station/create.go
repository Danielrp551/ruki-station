package station

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/profiles"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// config profiles --create (design 35, E17; D14e-1, D14e-15): a new Claude
// Code profile's folder, linked to this machine's stores, declared in the
// config root as a person's edit, and enabled here. It writes no settings
// file into the folder, no .claude.json and no launcher.

// CreateOptions say what a create makes: the profile ID; its profile layer
// taken from the declared profile Like, or empty when Like is ""; Preview
// says all of it and changes nothing.
type CreateOptions struct {
	ID, Like string
	Preview  bool
}

// CreateReport is what a create made, or would make.
type CreateReport struct {
	// Folder is the profile's folder, made with Links: each folder of
	// aiconfig.Shared that has a store on this machine, by the store it
	// leads to. Left are those with none, of which Claude Code makes a
	// folder of the profile's own at its first start. Resumed is set when
	// Folder is what a create stopped midway left (a folder holding only
	// links, each to this machine's store of its name), taken as made; Kept
	// are those links.
	Folder  string
	Links   map[string]string
	Left    []string
	Resumed bool
	Kept    []string
	// Declared is set when the config group declares the profile already
	// (made on another machine): it is only made and enabled here. Then
	// Undeclared are the links made here that its declaration does not list
	// as shared, and Unlinked those it lists with no store here: config profiles --join
	// normalizes both.
	Declared             bool
	Undeclared, Unlinked []string
	// Launcher is the name of the launcher the profile is declared with.
	Launcher string
	// Wrote are the declarations written below the root, or to write; Same,
	// those there already as a create writes them. Unapproved is set once
	// it took back this machine's approval, also when it failed after that.
	Wrote, Same []string
	Unapproved  bool
}

// The steps a test fails or comes between: a link made, a declaration
// written, and the moment between the two plans, the group's lock let go.
var (
	makeLink         = link.Dir
	writeDeclaration = atomicfile.Replace
	betweenPlans     = func() {}
)

// declaredProfile is what the group declares of a profile made elsewhere.
type declaredProfile struct {
	Shared   []string
	Launcher string
}

// CreateProfile makes the profile o names: its folder and links, then this
// machine's approval taken back, then its declarations, as AdoptConfig does
// for --profile, judged against what the group has published as this
// machine read it. A failure takes away the folder and links it made; the
// declarations it wrote stay, and a create run again finds them written.
func (s Station) CreateProfile(ctx context.Context, o CreateOptions) (CreateReport, error) {
	r := CreateReport{Links: map[string]string{}, Launcher: "claude-" + o.ID}
	if err := checkNewID(o.ID); err != nil {
		return r, err
	}
	if o.Like != "" && o.Like != "default" && aiconfig.ProfileID(".claude-"+o.Like) != o.Like {
		return r, fmt.Errorf("station: --like %q names no profile id", o.Like)
	}
	folder := ".claude-" + o.ID
	r.Folder = filepath.Join(s.UserHome, folder)
	stores, err := aiconfig.Stores(s.UserHome)
	if err != nil {
		return r, err
	}
	for _, st := range stores {
		if st.Folder == "" {
			r.Left = append(r.Left, st.Name)
			continue
		}
		r.Links[st.Name] = st.Folder
	}
	// The sessions of one profile are seen by the others through these
	// two (design 33, R1, as config launchers checks).
	for _, need := range []string{"projects", "sessions"} {
		if r.Links[need] == "" {
			return r, fmt.Errorf("station: no profile here has a %s folder for a new one to share: start Claude Code once in a profile, or see config profiles --preview", need)
		}
	}
	if r.Kept, r.Resumed, err = leftover(s.UserHome, o.ID, r.Links); err != nil {
		return r, err
	}
	c := s.Config()
	m, err := c.member()
	if err != nil {
		return r, err
	}
	root, err := c.Root()
	if err != nil {
		return r, err
	}
	if _, err := c.checkRoot(root, c.recordedFolders()...); err != nil {
		return r, err
	}
	self := m.Identity.Machine
	shared := slices.Sorted(maps.Keys(r.Links))
	plan := func() (map[string][]byte, error) {
		published, err := reconcile.Published(m.Identity, c.stateDir())
		if err != nil {
			return nil, err
		}
		out, declared, err := creation(root, self, o, published, shared)
		if err != nil {
			return nil, err
		}
		r.Declared = declared != nil
		if declared != nil {
			r.Launcher = declared.Launcher
			r.Undeclared, r.Unlinked = sharedDiffer(shared, declared.Shared)
		}
		writes, same, err := planDeclarations(root, self, out, "--create")
		if err != nil {
			return nil, err
		}
		r.Wrote, r.Same = slices.Sorted(maps.Keys(writes)), same
		return writes, nil
	}
	if o.Preview {
		// A preview stops no cycle and takes no lock: what it reads may
		// change before a create runs, which judges it all again.
		_, err := plan()
		return r, err
	}
	lock := filepath.Join(c.stateDir(), "lock")
	// Kept outside the operation, which asPerson runs again when the lock
	// is held at its second taking: the approval taken on the first run is
	// none to take on the second (found by the independent review of C1).
	taken := false
	err = c.asPerson(ctx, nil, func() error {
		l, err := lockfile.Acquire(lock)
		if err != nil {
			return err
		}
		held := true
		defer func() {
			if held {
				_ = l.Release()
			}
		}()
		writes, err := plan()
		if err != nil {
			return err
		}
		undo, err := makeProfileFolder(r)
		if err != nil {
			return err
		}
		done := false
		defer func() {
			if !done {
				undo()
			}
		}()
		if len(writes) == 0 {
			// Declared and enabled here already: the folder was all.
			done = true
			return nil
		}
		// The approval goes before the declarations, as adoption's does: a
		// stop after it leaves nothing sent unseen.
		held = false
		if err := l.Release(); err != nil {
			return err
		}
		unapproved, err := reconcile.Unapprove(m)
		taken = taken || unapproved
		if err != nil {
			return err
		}
		if l, err = lockfile.Acquire(lock); err != nil {
			return err
		}
		held = true
		betweenPlans()
		if writes, err = plan(); err != nil {
			return err
		}
		if err := writeAll(root, writes, profilesFile(self)); err != nil {
			return err
		}
		done = true
		return nil
	})
	r.Unapproved = taken
	return r, err
}

// checkNewID refuses an id no new profile can have.
func checkNewID(id string) error {
	switch {
	case id == "default":
		return errors.New("station: the default profile is ~/.claude, which --create never makes")
	case id == "codex":
		// Milestone 4 leaves Codex's profile as it is (design 33, L9).
		return errors.New("station: codex is Codex's profile, which milestone 4 leaves as it is")
	case aiconfig.ProfileID(".claude-"+id) != id:
		return fmt.Errorf("station: %q is no profile id: lower-case letters, digits, '-', '_' and '.', beginning with a letter or a digit", id)
	}
	// The id names profiles/<id>/ in the root, which every machine must be
	// able to hold (a device name, a last dot that Windows drops).
	if err := workspace.CheckPath("profiles/" + id + "/profile.json"); err != nil {
		return fmt.Errorf("station: %q cannot name a folder on every machine: %w", id, err)
	}
	if err := profiles.CheckLauncher("claude-" + id); err != nil {
		return fmt.Errorf("station: its launcher's name, claude-%s, %w", id, err)
	}
	return nil
}

// leftover returns the links a create stopped midway left at the profile's
// folder: a folder there (no link) holding only links, each to this
// machine's store of its name (an empty one, stopped right after it was
// made, holds none). Anything else in the home that names the id, in any
// case, a link or a file as much as a folder, is refused and never touched.
func leftover(home, id string, stores map[string]string) (kept []string, resumed bool, err error) {
	entries, err := os.ReadDir(home)
	if err != nil {
		return nil, false, fmt.Errorf("station: %w", err)
	}
	folder := ".claude-" + id
	found := ""
	for _, e := range entries {
		if strings.EqualFold(e.Name(), folder) || aiconfig.ProfileID(e.Name()) == id {
			if found != "" {
				return nil, false, fmt.Errorf("station: %s and %s are there already, both the profile %s's: --create touches neither", found, e.Name(), id)
			}
			found = e.Name()
		}
	}
	if found == "" {
		return nil, false, nil
	}
	path := filepath.Join(home, found)
	info, err := os.Lstat(path)
	// A folder of its own under the id's own name: Lstat's IsDir is false
	// for a symbolic link, and for a junction, which Go reports irregular.
	ownFolder := err == nil && found == folder && info.IsDir()
	refuse := func() ([]string, bool, error) {
		for _, f := range []string{".claude.json", "settings.json"} {
			if _, err := os.Lstat(filepath.Join(path, f)); ownFolder && err == nil {
				return nil, false, fmt.Errorf("station: %s is a Claude Code profile already: config adopt --profile %s declares it", path, id)
			}
		}
		return nil, false, fmt.Errorf("station: %s exists, and --create touches nothing there: move it away, or choose another id", path)
	}
	if !ownFolder {
		return refuse()
	}
	inside, err := os.ReadDir(path)
	if err != nil {
		return refuse()
	}
	for _, e := range inside {
		to, ok := link.Read(filepath.Join(path, e.Name()))
		store, known := stores[e.Name()]
		if !ok || !known || !sameFolder(to, store) {
			return refuse()
		}
		kept = append(kept, e.Name())
	}
	return kept, true, nil
}

// sameFolder tells whether a and b are one folder that exists.
func sameFolder(a, b string) bool {
	x, errA := os.Stat(a)
	y, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(x, y)
}

// sharedDiffer returns the names in linked and not in declared, and those in
// declared and not in linked.
func sharedDiffer(linked, declared []string) (onlyLinked, onlyDeclared []string) {
	for _, n := range linked {
		if !slices.Contains(declared, n) {
			onlyLinked = append(onlyLinked, n)
		}
	}
	for _, n := range declared {
		if !slices.Contains(linked, n) {
			onlyDeclared = append(onlyDeclared, n)
		}
	}
	return onlyLinked, onlyDeclared
}

// creation returns the declarations a create writes, in normal form, and,
// when the group declares the profile already, what it declares: then only
// this machine's profiles.json enables it. Judged as adoption judges
// --profile (R5), and by the config cycle's scan (R8).
func creation(root, self string, o CreateOptions, published, shared []string) (map[string][]byte, *declaredProfile, error) {
	if len(published) == 0 {
		return nil, nil, errors.New("station: this machine has read nothing of the config group yet: run a cycle first (config preview, then config sync --approve <code>), so that a profile is declared only where the group lacks it")
	}
	folder := ".claude-" + o.ID
	out := map[string][]byte{}
	put := func(rel string, v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		n, err := decl.Normal(rel, raw)
		if err != nil {
			return fmt.Errorf("station: %s: %w", rel, err)
		}
		out[rel] = n
		return nil
	}
	if err := put(profilesFile(self), map[string]string{o.ID: folder}); err != nil {
		return nil, nil, err
	}
	base := "profiles/" + o.ID + "/"
	if slices.ContainsFunc(published, func(p string) bool { return strings.HasPrefix(p, base) }) {
		if o.Like != "" {
			return nil, nil, fmt.Errorf("station: the config group declares the profile %s already, with its settings: --like has no say; without it, it is made and enabled here", o.ID)
		}
		d, err := declaredFolder(root, base+"profile.json", folder)
		if err != nil {
			return nil, nil, err
		}
		return out, d, nil
	}
	layer := json.RawMessage("{}")
	if o.Like != "" {
		var err error
		if layer, err = likeLayer(root, o.Like); err != nil {
			return nil, nil, err
		}
	}
	if err := put(base+"profile.json", map[string]any{"folder": folder, "default": false, "shared": shared, "launcher": "claude-" + o.ID}); err != nil {
		return nil, nil, err
	}
	if err := put(base+"settings.json", layer); err != nil {
		return nil, nil, err
	}
	held, err := aiconfig.Held(out)
	if err != nil {
		return nil, nil, err
	}
	if len(held) > 0 {
		for i, h := range held {
			held[i] = strings.TrimSuffix(h, "; rename or remove it in its profile")
		}
		return nil, nil, fmt.Errorf("station: the config cycle would hold what --create would declare, so nothing is made: choose another id, or mend the layer --like takes:\n  %s", strings.Join(held, "\n  "))
	}
	return out, nil, nil
}

// readDeclaration reads the declaration at rel below root as a person may
// leave it: a byte order mark first is dropped, as the next cycle drops it
// (decl.Edited) and profiles.Declared reads it.
func readDeclaration(root, rel string) ([]byte, error) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(root, filepath.FromSlash(rel)), maxDeclaration)
	if err != nil {
		return nil, err
	}
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), nil
}

// declaredFolder returns what the group declares of a profile made
// elsewhere, refusing it declared in another folder, or with its folder in
// conflict.
func declaredFolder(root, rel, folder string) (*declaredProfile, error) {
	data, err := readDeclaration(root, rel)
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	cs, err := decl.Conflicts(rel, data)
	if err != nil {
		return nil, fmt.Errorf("station: %s: %w", rel, err)
	}
	if slices.ContainsFunc(cs, func(c decl.Conflict) bool { return c.Pointer == "/folder" || c.Pointer == "/launcher" }) {
		return nil, fmt.Errorf("station: %s holds its folder or launcher in conflict: config resolve settles it", rel)
	}
	var p struct {
		Folder   string   `json:"folder"`
		Shared   []string `json:"shared"`
		Launcher string   `json:"launcher"`
	}
	if err := json.Unmarshal(data, &p); err != nil || p.Folder != folder {
		return nil, fmt.Errorf("station: %s names the folder %q, not %s", rel, p.Folder, folder)
	}
	if err := profiles.CheckLauncher(p.Launcher); err != nil {
		return nil, fmt.Errorf("station: %s: the launcher's name %q %w", rel, p.Launcher, err)
	}
	return &declaredProfile{Shared: p.Shared, Launcher: p.Launcher}, nil
}

// likeLayer returns the declared profile like's settings layer as a new
// profile takes it: refused while a unit of it is in conflict; its
// generations dropped, being the history of like's file; its removals kept.
// Its machine layers, MCP servers, launch env and local.json are not taken.
func likeLayer(root, like string) (json.RawMessage, error) {
	if _, err := os.Stat(filepath.Join(root, "profiles", like, "profile.json")); err != nil {
		return nil, fmt.Errorf("station: the config root declares no profile %s to take its settings from", like)
	}
	rel := "profiles/" + like + "/settings.json"
	data, err := readDeclaration(root, rel)
	if errors.Is(err, fs.ErrNotExist) {
		return json.RawMessage("{}"), nil
	}
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	cs, err := decl.Conflicts(rel, data)
	if err != nil {
		return nil, fmt.Errorf("station: %s: %w", rel, err)
	}
	if len(cs) > 0 {
		return nil, fmt.Errorf("station: %s holds %d settings in conflict: settle them with config resolve, then create", rel, len(cs))
	}
	// A removal there that names nothing, which an older release takes from a
	// person's hand, would hold the new file every cycle: it is not copied.
	layer, err := decl.Read(rel, data)
	if err != nil {
		return nil, fmt.Errorf("station: %s: %w", rel, err)
	}
	for _, ptr := range layer.RemovedUnknown {
		if data, err = decl.DropRemoval(rel, data, ptr); err != nil {
			return nil, fmt.Errorf("station: %s: %w", rel, err)
		}
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("station: %s: %w", rel, err)
	}
	if raw, ok := top[decl.Reserved]; ok {
		var r map[string]json.RawMessage
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, fmt.Errorf("station: %s: %w", rel, err)
		}
		delete(r, "generations")
		if len(r) == 0 {
			delete(top, decl.Reserved)
		} else if top[decl.Reserved], err = json.Marshal(r); err != nil {
			return nil, err
		}
	}
	return json.Marshal(top)
}

// declarationOrder returns the paths of writes in the order they are
// written: by name, last the one named last, which enables what the others
// declare. A stop between them leaves at worst a profile declared and not
// enabled, never one enabled and not declared (found by the independent
// review of step 14e's first commit).
func declarationOrder(writes map[string][]byte, last string) []string {
	order := slices.Sorted(maps.Keys(writes))
	if i := slices.Index(order, last); i >= 0 {
		order = append(slices.Delete(order, i, i+1), last)
	}
	return order
}

// writeAll writes each declaration of writes below root, in
// declarationOrder.
func writeAll(root string, writes map[string][]byte, last string) error {
	for _, rel := range declarationOrder(writes, last) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return fmt.Errorf("station: %w", err)
		}
		if err := writeDeclaration(full, writes[rel]); err != nil {
			return err
		}
	}
	return nil
}

// makeProfileFolder makes r's folder and its links, past what r.Kept says
// an earlier create left, and returns what takes away what it made: each
// link as a link (os.Remove never follows one), then the folder, only when
// it made it and only while empty.
func makeProfileFolder(r CreateReport) (func(), error) {
	madeFolder := !r.Resumed
	if err := os.Mkdir(r.Folder, 0o700); err != nil && (madeFolder || !errors.Is(err, fs.ErrExist)) {
		return nil, fmt.Errorf("station: %w", err)
	}
	var made []string
	undo := func() {
		for _, l := range slices.Backward(made) {
			_ = os.Remove(l)
		}
		if madeFolder {
			_ = os.Remove(r.Folder)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.Links)) {
		if slices.Contains(r.Kept, name) {
			continue
		}
		path := filepath.Join(r.Folder, name)
		if err := makeLink(path, r.Links[name]); err != nil {
			undo()
			return nil, fmt.Errorf("station: %w", err)
		}
		made = append(made, path)
	}
	return undo, nil
}
