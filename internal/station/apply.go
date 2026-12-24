package station

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/plugins"
	"github.com/Danielrp551/ruki-station/internal/profiles"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/render"
)

const (
	// applyQuiet is how long a settings file is still before it is read
	// (D14e-8), and applyPatience how long a run waits for that.
	applyQuiet    = 10 * time.Second
	applyPatience = 45 * time.Second
	// doctorTimeout bounds one check by Claude Code.
	doctorTimeout = 30 * time.Second
)

// ErrNotApplied reports a profile whose settings file this machine does not
// bring together with the config group.
var ErrNotApplied = errors.New("station: the profile's settings are not applied here")

// Applied returns the profiles a run was over on this machine, whatever its
// declarations say of them now.
func (s Station) Applied() ([]string, error) {
	entries, err := os.ReadDir(s.Config().appliedPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	var out []string
	for _, e := range entries {
		dir := filepath.Join(s.Config().appliedPath(), e.Name())
		if e.IsDir() && (apply.Run{Dir: dir}).Known() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// ProfileRun returns what brings together the settings file of the profile
// id and what the config group declares of it, on this machine (design 35,
// step 14e). claude is the Claude Code that checks the file, by its absolute
// path.
func (s Station) ProfileRun(id, claude string) (apply.Run, error) {
	of, _, err := s.profileRuns(claude)
	if err != nil {
		return apply.Run{}, err
	}
	return of(id)
}

// profileRuns is ProfileRun for several profiles, those that the machine's
// declaration names among them: what is the same for all is read once.
func (s Station) profileRuns(claude string) (of func(id string) (apply.Run, error), declared []profiles.Profile, err error) {
	root, machine, err := s.ConfigDeclarations()
	if err != nil {
		return nil, nil, err
	}
	if declared, err = profiles.Declared(root, machine); err != nil {
		return nil, nil, err
	}
	policy := sync.OnceValues(func() (render.Policy, error) {
		members, err := s.configMembers()
		if err != nil {
			return render.Policy{}, err
		}
		return applyPolicy(root, machine, members)
	})
	return func(id string) (apply.Run, error) { return s.profileRun(id, claude, root, machine, declared, policy) }, declared, nil
}

// plainRun is the profile id's run with what is declared of the profile itself,
// and nothing of how its settings are applied, which may not read: it is all that
// the turn of its MCP servers needs.
func (s Station) plainRun(id, root, machine string, declared []profiles.Profile) (apply.Run, error) {
	i := slices.IndexFunc(declared, func(p profiles.Profile) bool { return p.ID == id })
	switch {
	case id == "codex":
		return apply.Run{}, fmt.Errorf("%w: codex is no Claude Code profile", ErrNotApplied)
	case i < 0:
		return apply.Run{}, fmt.Errorf("%w: this machine enables no profile %s (config profiles --preview says which)", ErrNotApplied, id)
	case declared[i].Folder == "":
		return apply.Run{}, fmt.Errorf("%w: %s", ErrNotApplied, declared[i].Problem)
	case aiconfig.ProfileID(declared[i].Folder) != id:
		// What is remembered is the profile's: over another's folder it would
		// write one's settings into the other's file.
		return apply.Run{}, fmt.Errorf("%w: %s gives %s a folder that is another profile's, or none's", ErrNotApplied, "machines/"+machine+"/profiles.json", id)
	}
	return apply.Run{
		ID: id, File: filepath.Join(s.UserHome, declared[i].Folder, "settings.json"), Dir: filepath.Join(s.Config().appliedPath(), id),
		Root: root, Machine: machine,
		Locked: func(ctx context.Context, do func() error) error {
			return s.asPersonLocked(ctx, func(string) error { return do() })
		},
	}, nil
}

func (s Station) profileRun(id, claude, root, machine string, declared []profiles.Profile, policyOf func() (render.Policy, error)) (apply.Run, error) {
	r, err := s.plainRun(id, root, machine, declared)
	if err != nil {
		return apply.Run{}, err
	}
	policy, err := policyOf()
	if err != nil {
		return apply.Run{}, err
	}
	entry, err := s.noticesEntry(root, id)
	if err != nil {
		return apply.Run{}, err
	}
	talk, err := s.talkEntry(root, id)
	if err != nil {
		return apply.Run{}, err
	}
	r.Entry, r.Talk, r.Adopted, r.Policy, r.Home = entry, talk, s.adopted(id, machine), policy, aiconfig.HomeOf(s.UserHome)
	r.Quiet, r.Patience, r.Plugins = applyQuiet, applyPatience, s.pluginRecords(filepath.Dir(r.File))
	r.Doctor = apply.Claude{Exe: claude, Dir: filepath.Join(s.Config().appliedPath(), ".claude-code"), Timeout: doctorTimeout}
	return r, nil
}

// adoptionTime is how long what an adoption published is waited for.
const adoptionTime = time.Minute

// adoption is what this machine published when it adopted the profile id, false
// when it did not: it joined it, or made it. An adoption writes the profile's
// layer, its local.json and this machine's layer in one go, from a file that held
// what they say; a profile made here gets no local.json, and may get a layer of
// the machine before anything of it is sent, though its file held nothing. The
// shared layer is of it only as the first one that a whole adoption wrote: of a
// profile adopted later, the file never had what the others share by then, and
// would be taken to have lost it.
func (s Station) adoption(id, machine string) (reconcile.First, [3]string, bool, error) {
	paths := [3]string{"shared/settings.json", "profiles/" + id + "/settings.json", "machines/" + machine + "/" + id + "/settings.json"}
	c := s.Config()
	self, err := c.identity(false)
	if err != nil {
		return reconcile.First{}, paths, false, err
	}
	must := []string{paths[1], paths[2], "profiles/" + id + "/local.json"}
	first, ok, err := reconcile.FirstTogether(self, c.stateDir(), must, paths[:1])
	return first, paths, ok, err
}

// AdoptedOn is when this machine adopted the profile id, and false for one that
// it joined or made.
func (s Station) AdoptedOn(id string) (time.Time, bool, error) {
	_, machine, err := s.ConfigDeclarations()
	if err != nil {
		return time.Time{}, false, err
	}
	first, _, ok, err := s.adoption(id, machine)
	if err != nil || !ok {
		return time.Time{}, false, err
	}
	return first.At(), true, nil
}

// adopted gives a first look the layers as the adoption published them.
func (s Station) adopted(id, machine string) func(ctx context.Context) (*render.Sources, error) {
	return func(ctx context.Context) (*render.Sources, error) {
		first, paths, ok, err := s.adoption(id, machine)
		if err != nil || !ok {
			return nil, err
		}
		m, err := s.Config().member()
		if err != nil {
			return nil, err
		}
		ctx, stop := context.WithTimeout(ctx, adoptionTime)
		defer stop()
		had, err := first.Read(ctx, m, maxDeclaration)
		if err != nil {
			return nil, fmt.Errorf("station: what this machine adopted of %s is in the remote, and a first look goes by it: %w", id, err)
		}
		var out render.Sources
		for l, p := range paths {
			out[l].Path = p
			if data, ok := had[p]; ok {
				if out[l].Data, err = decl.Normal(p, data); err != nil {
					return nil, fmt.Errorf("station: %s as it was adopted: %w", p, err)
				}
			}
		}
		return &out, nil
	}
}

// pluginRecords reads what Claude Code's records say of the plugins of the
// profile whose folder is dir.
func (s Station) pluginRecords(dir string) func() (*render.Plugins, error) {
	return func() (*render.Plugins, error) {
		r, err := plugins.Read(dir)
		if err != nil {
			return nil, err
		}
		root, err := s.Workspace().Root()
		if err != nil {
			root = "" // no folder is the same on every machine, by what this one knows
		}
		return r.ForLook(root), nil
	}
}

// emptyParts is what a machine says in the keeps of its apply.json when its
// release keeps what is empty in a settings layer: one before it drops an
// empty list, or a value's empty part, as it merges (design 35, S8).
const emptyParts = "empty-parts"

// appliedPath is where what is remembered of each profile applied is kept. It
// is of one group: a leave moves it aside.
func (s Station) appliedPath() string { return filepath.Join(s.syncDir(), "applied") }

// configMembers are the machines of the config group, by what this one knows.
func (s Station) configMembers() ([]string, error) {
	st, err := s.Config().Status()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range st.Members {
		if !m.Left && !m.TakenAway {
			out = append(out, m.Machine)
		}
	}
	return out, nil
}

// applyPolicy is what this machine chose, and what the group's machines,
// members, can hold.
func applyPolicy(root, machine string, members []string) (render.Policy, error) {
	var p render.Policy
	mine, err := applyDeclared(root, machine)
	if err != nil {
		return p, err
	}
	p.HoldWidening, p.HoldReceived = mine.on("/holdWidening"), mine.on("/holdReceived")
	p.Ours, p.EmptyParts = notices.Ours, true
	for _, m := range members {
		// One that says nothing, or does not read, is one of an older release.
		says, err := applyDeclared(root, m)
		p.EmptyParts = p.EmptyParts && err == nil && slices.Contains(says.Sets["/keeps"], emptyParts)
	}
	return p, nil
}

type applyFile struct{ decl.Layer }

// on tells whether the setting at ptr is on: one in conflict is, as the more
// careful of the two.
func (f applyFile) on(ptr string) bool { return f.Units[ptr] == "true" || f.Undecided[ptr] }

func applyPath(machine string) string { return "machines/" + machine + "/apply.json" }

// applyDeclared reads a machine's apply.json, empty when it has none.
func applyDeclared(root, machine string) (applyFile, error) {
	rel := applyPath(machine)
	data, err := atomicfile.ReadFileLimit(filepath.Join(root, filepath.FromSlash(rel)), maxDeclaration)
	if errors.Is(err, fs.ErrNotExist) {
		data = []byte("{}")
	} else if err != nil {
		return applyFile{}, fmt.Errorf("station: %w", err)
	}
	l, err := decl.Read(rel, data)
	if err != nil {
		return applyFile{}, fmt.Errorf("station: %s: %w", rel, err)
	}
	return applyFile{l}, nil
}

// sayKeeps says, in this machine's apply.json, what its release keeps of a
// settings layer, for the others to know: nothing that an older one would
// drop is published before every machine says so. It is the config group's
// cycle that says it, on every machine, one that applies nothing too, once it
// is done: the next one sends it, so that none sends what its preview did not
// say. While another command is at the group it waits for the next.
func (s Station) sayKeeps(root, machine string) error {
	says, err := applyDeclared(root, machine)
	if err != nil || slices.Contains(says.Sets["/keeps"], emptyParts) {
		return err
	}
	l, err := lockfile.Acquire(filepath.Join(s.stateDir(), "lock"))
	if errors.Is(err, lockfile.ErrHeld) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("station: %w", err)
	}
	defer func() { _ = l.Release() }()
	rel := applyPath(machine)
	return editLocked(root, rel, func(data []byte) ([]byte, error) {
		if data == nil {
			data = []byte("{}")
		}
		return decl.AddElement(rel, data, "/keeps", emptyParts)
	})
}

// HoldConfig sets, for this machine, whether a change of a profile's settings
// that widens what it may do waits for a word: one made here (widening), or
// one received (D14e-23, D14e-24).
func (s Station) HoldConfig(ctx context.Context, name string, on bool) error {
	if name != "holdWidening" && name != "holdReceived" {
		return fmt.Errorf("station: no setting %s of apply.json", name)
	}
	_, machine, err := s.ConfigDeclarations()
	if err != nil {
		return err
	}
	var value json.RawMessage
	if on {
		value = json.RawMessage("true")
	}
	return s.asPersonLocked(ctx, func(root string) error {
		rel := applyPath(machine)
		return editLocked(root, rel, func(data []byte) ([]byte, error) {
			if data == nil {
				data = []byte("{}")
			}
			return decl.Set(rel, data, Pointer(name), value)
		})
	})
}

// ClaudeCode is where Claude Code is on this machine, unless said otherwise:
// its native install's.
func (s Station) ClaudeCode() string {
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(s.UserHome, ".local", "bin", name)
}
