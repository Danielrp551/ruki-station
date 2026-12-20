package station

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/mcp"
	"github.com/Danielrp551/ruki-station/internal/mcpkey"
	"github.com/Danielrp551/ruki-station/internal/profiles"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// The MCP servers of this machine's Claude profiles (design 54): each profile's
// are kept alike with the list that the config group has for it, and their keys
// go from machine to machine sealed, beside the lists.

// serversTime is how long the scheduled cycle goes on with the servers of all
// the profiles.
var serversTime = 30 * time.Second

// ErrNoHelper reports that ruki-mcp, which gives the servers their keys, is not
// installed: nothing is done of any server, as none with a key could work.
var ErrNoHelper = errors.New("station: ruki-mcp is not installed beside this program, and it is what gives the servers their keys")

// serversHelper is the installed ruki-mcp, "" when there is none. A build that
// is not installed is never named in a profile, as with the notices.
func serversHelper() string {
	program := noticesProgram()
	if program == "" {
		return ""
	}
	helper := filepath.Join(filepath.Dir(program), "ruki-mcp.exe")
	if info, err := os.Stat(helper); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return helper
}

// Kept are the keys of servers kept on this machine.
func (s Station) Kept() mcpkey.Kept { return mcpkey.KeptIn(s.Home) }

// serversMachine is what the servers' forms need to know of this machine.
func (s Station) serversMachine() (mcp.Machine, error) {
	home, err := filepath.Abs(s.Home)
	if err != nil {
		return mcp.Machine{}, fmt.Errorf("station: %w", err)
	}
	return mcp.Machine{Home: aiconfig.HomeOf(s.UserHome), Folder: s.UserHome, Exe: serversHelper(), Ruki: home, Windows: runtime.GOOS == "windows"}, nil
}

// serversList is the path of a profile's list in the group's root.
func serversList(id string) string { return "profiles/" + id + "/mcp.json" }

// ServersTurn returns what brings the servers of the profile id and the group's
// together on this machine. locked runs what reads or writes the group's root
// with nothing else at it.
func (s Station) ServersTurn(id string, locked func(ctx context.Context, do func() error) error) (mcp.Turn, error) {
	root, machine, err := s.ConfigDeclarations()
	if err != nil {
		return mcp.Turn{}, err
	}
	declared, err := profiles.Declared(root, machine)
	if err != nil {
		return mcp.Turn{}, err
	}
	r, err := s.plainRun(id, root, machine, declared)
	if err != nil {
		return mcp.Turn{}, err
	}
	m, err := s.serversMachine()
	if err != nil {
		return mcp.Turn{}, err
	}
	if locked == nil {
		locked = r.Locked
	}
	return s.serversTurn(r, m, mcpkey.KeptIn(m.Ruki), locked)
}

func (s Station) serversTurn(r apply.Run, m mcp.Machine, kept mcpkey.Kept, locked func(ctx context.Context, do func() error) error) (mcp.Turn, error) {
	if m.Exe == "" {
		return mcp.Turn{}, ErrNoHelper
	}
	id := r.ID
	folder, file := filepath.Dir(r.File), filepath.Join(filepath.Dir(r.File), ".claude.json")
	if id == "default" {
		folder, file = "", filepath.Join(s.UserHome, ".claude.json")
	}
	list := serversList(id)
	return mcp.Turn{
		ID: id, File: file, Dir: r.Dir, Machine: m, Kept: kept,
		Claude: mcp.CLI{Exe: s.ClaudeCode(), Profile: folder, Dir: s.PluginCalls()},
		Comes:  s.comes(r.Root),
		Finds:  programIsHere,
		Declared: func(ctx context.Context) (data []byte, err error) {
			err = locked(ctx, func() error {
				data, err = declaredList(r.Root, list)
				return err
			})
			return data, err
		},
		Edit: func(ctx context.Context, edit func([]byte) ([]byte, error)) error {
			return locked(ctx, func() error { return editLocked(r.Root, list, edit) })
		},
	}, nil
}

// BeginServers makes an empty list for the profile id where the group has none,
// at a person's yes: a list that is not there says nothing, and nothing would
// ever go to it.
func (s Station) BeginServers(ctx context.Context, id string) error {
	return s.asPersonLocked(ctx, func(root string) error {
		return editLocked(root, serversList(id), func(data []byte) ([]byte, error) {
			if data != nil {
				return data, nil
			}
			return decl.Normal(serversList(id), []byte("{}"))
		})
	})
}

// declaredList reads a list as the next cycle writes it, nil when there is none.
func declaredList(root, rel string) ([]byte, error) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(root, filepath.FromSlash(rel)), maxDeclaration)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	if normal, err := decl.Normal(rel, data); err == nil && len(data) > 0 {
		return normal, nil
	}
	return append([]byte{}, data...), nil
}

// programIsHere tells whether a server's program is on this machine: by its
// path, or on the PATH.
func programIsHere(program string) bool {
	_, err := exec.LookPath(program)
	return err == nil || errors.Is(err, exec.ErrDot)
}

// sealedKey is a server's key in the group's root: sealed for the group, on the
// disk too, as the group's own sealing covers what is in the remote alone.
type sealedKey struct {
	Format int    `json:"format"`
	Sealed string `json:"sealed"`
}

const (
	sealedFormat = 1
	sealedFolder = "sealed"
	// sealedUse is what the group's key seals a server's for.
	sealedUse = "mcp key"
)

// sealedPath is where the key id is in the group's root. The folder has no name
// of those that never leave a machine ("secrets").
func sealedPath(id string) string { return sealedFolder + "/" + id + ".json" }

// KeysMoved is what became of the servers' keys.
type KeysMoved struct {
	// Came are the ids opened and kept here, and Sealed those put in the root.
	Came, Sealed []string
	// Shut are those that came and do not open.
	Shut []string
}

// MoveKeys opens and keeps the keys that came with the group and that the lists
// name of the profiles somebody said yes to on this machine, or is about to, in
// begun: those of another profile stay sealed. It seals for the group those kept
// here that it does not have, whichever list names them: the copy here is the one
// that counts, so a root that is new, or one that lost some, has them again. One
// of the two that is damaged is made again from the other. Both sides of a
// conflict name theirs. It deletes none.
func (s Station) MoveKeys(root string, begun ...string) (KeysMoved, error) {
	var out KeysMoved
	ids, err := namedKeys(root)
	if err != nil || len(ids) == 0 {
		return out, err
	}
	kept := s.Kept()
	var key seal.EpochKey
	opened := false
	wanted := sync.OnceValues(func() (map[string]bool, error) { return s.keysWanted(root, begun) })
	for _, id := range ids {
		path := filepath.Join(root, filepath.FromSlash(sealedPath(id)))
		_, notThere := os.Stat(path)
		k, err := kept.Load(id)
		here := err == nil
		// It is here and does not open: the turn says so, unless the group's does.
		damaged := !here && !errors.Is(err, mcpkey.ErrNotKept)
		if !here && notThere != nil {
			continue // it has still to come
		}
		if !here {
			if want, err := wanted(); err != nil {
				return out, err
			} else if !want[id] {
				continue // nobody here said yes to what it is for
			}
		}
		if !opened {
			id, err := s.Config().identity(false)
			if err != nil {
				return out, err
			}
			if key, err = reconcile.GroupKey(id, s.Config().stateDir()); err != nil {
				return out, err
			}
			opened = true
		}
		came, err := mcpkey.Key{}, errNotSealed
		if notThere == nil {
			came, err = openSealed(path, key, id)
		}
		switch {
		case here && (err == nil || errors.Is(err, errLaterRelease)):
		case here:
			if err := putSealed(path, key, id, k); err != nil {
				return out, err
			}
			out.Sealed = append(out.Sealed, id)
		case err != nil:
			out.Shut = append(out.Shut, id)
		default:
			if err := kept.Mend(id, came); err != nil && damaged {
				out.Shut = append(out.Shut, id) // as it was
				continue
			} else if err != nil {
				return out, err
			}
			out.Came = append(out.Came, id)
		}
	}
	return out, nil
}

// namedKeys are the ids that the lists of every profile name, also those of
// profiles that this machine does not enable: another may.
func namedKeys(root string) ([]string, error) {
	lists, err := filepath.Glob(filepath.Join(root, "profiles", "*", "mcp.json"))
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	ids := map[string]bool{}
	for _, path := range lists {
		if err := addNamed(ids, path); err != nil {
			return nil, err
		}
	}
	return slices.Sorted(maps.Keys(ids)), nil
}

// addNamed adds to ids those that the list at path names.
func addNamed(ids map[string]bool, path string) error {
	data, err := atomicfile.ReadFileLimit(path, maxDeclaration)
	if err != nil {
		return fmt.Errorf("station: %w", err)
	}
	for _, id := range mcp.Named(data) {
		ids[id] = true
	}
	return nil
}

// keysWanted are the ids that the lists name of the profiles that this machine
// enables and that somebody said yes to here, or is about to, in begun.
func (s Station) keysWanted(root string, begun []string) (map[string]bool, error) {
	_, machine, err := s.ConfigDeclarations()
	if err != nil {
		return nil, err
	}
	declared, err := profiles.Declared(root, machine)
	if errors.Is(err, profiles.ErrNoProfiles) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	out := map[string]bool{}
	for _, p := range declared {
		if !slices.Contains(begun, p.ID) {
			// One whose memory does not read says so at its turn, and takes none.
			told, err := mcp.Turn{ID: p.ID, Dir: filepath.Join(s.Config().appliedPath(), p.ID)}.Told()
			if err != nil || told.Yes.IsZero() {
				continue
			}
		}
		if err := addNamed(out, filepath.Join(root, filepath.FromSlash(serversList(p.ID)))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return out, nil
}

// comes opens a key as the group has it, and keeps nothing.
func (s Station) comes(root string) func(id string) (mcpkey.Key, bool) {
	group := sync.OnceValues(func() (seal.EpochKey, error) {
		id, err := s.Config().identity(false)
		if err != nil {
			return seal.EpochKey{}, err
		}
		return reconcile.GroupKey(id, s.Config().stateDir())
	})
	return func(id string) (mcpkey.Key, bool) {
		path := filepath.Join(root, filepath.FromSlash(sealedPath(id)))
		if _, err := os.Stat(path); err != nil {
			return mcpkey.Key{}, false
		}
		key, err := group()
		if err != nil {
			return mcpkey.Key{}, false
		}
		k, err := openSealed(path, key, id)
		return k, err == nil
	}
}

func putSealed(path string, key seal.EpochKey, id string, k mcpkey.Key) error {
	plain, err := k.Encode()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(sealedKey{Format: sealedFormat, Sealed: base64.StdEncoding.EncodeToString(seal.Alike(key, sealedUse, plain, id))}, "", "  ")
	if err != nil {
		return fmt.Errorf("station: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	if err := atomicfile.Replace(path, append(data, '\n')); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	return nil
}

var (
	errNotSealed = errors.New("station: the group has no copy of the key")
	// errLaterRelease is of a sealed key that only a later release reads: it is
	// not damaged, and this one leaves it.
	errLaterRelease = errors.New("station: a later release sealed the key")
)

func openSealed(path string, key seal.EpochKey, id string) (mcpkey.Key, error) {
	data, err := atomicfile.ReadFileLimit(path, maxDeclaration)
	if err != nil {
		return mcpkey.Key{}, fmt.Errorf("station: %w", err)
	}
	var f sealedKey
	if err := json.Unmarshal(data, &f); err != nil || f.Format < sealedFormat {
		return mcpkey.Key{}, fmt.Errorf("station: the sealed key %s does not read", id)
	}
	if f.Format > sealedFormat {
		return mcpkey.Key{}, fmt.Errorf("%w %s", errLaterRelease, id)
	}
	sealed, err := base64.StdEncoding.DecodeString(f.Sealed)
	if err != nil {
		return mcpkey.Key{}, fmt.Errorf("station: the sealed key %s does not read", id)
	}
	plain, err := seal.OpenAlike(key, sealedUse, sealed, id)
	if err != nil {
		return mcpkey.Key{}, err
	}
	return mcpkey.Decode(plain)
}

// Servers is what the scheduled cycle did of one profile's servers.
type Servers struct {
	ID     string
	Result mcp.Result
	Err    error
}

// ServersLoop brings together the servers of each profile of this machine whose
// owner said yes to them, whatever is done of its settings, in a cycle that began
// at began: the keys that came are opened first, and those that it keeps are sealed
// last, to go with the lists in the next cycle. ready tells whether Claude Code
// can be asked, and is called once, when a profile has anything to do. each is
// told of one profile as it ends.
func (s Station) ServersLoop(ctx context.Context, began time.Time, ready func(context.Context) error, each func(Servers)) (KeysMoved, error) {
	root, _, err := s.ConfigDeclarations()
	if err != nil {
		return KeysMoved{}, err
	}
	var moved KeysMoved
	move := func() error {
		return s.ifFree(ctx, func() error {
			m, err := s.MoveKeys(root)
			moved.Came, moved.Sealed, moved.Shut = append(moved.Came, m.Came...), append(moved.Sealed, m.Sealed...), m.Shut
			return err
		})
	}
	if err := move(); errors.Is(err, apply.ErrBusy) {
		return moved, nil // the next cycle does it
	} else if err != nil {
		return moved, err
	}
	if serversHelper() == "" {
		return moved, nil
	}
	ids, err := s.ServersProfiles()
	if errors.Is(err, profiles.ErrNoProfiles) {
		return moved, nil
	}
	if err != nil {
		return moved, err
	}
	until := time.Now().Add(serversTime)
	if last := began.Add(taskTime); last.Before(until) {
		until = last
	}
	ctx, stop := context.WithDeadline(ctx, until)
	defer stop()
	once := asked(ctx, ready)
	for _, id := range ids {
		if asked, _ := reconcile.StopAsked(s.Config().stopPath(), time.Now()); asked || ctx.Err() != nil {
			break
		}
		if out, ok := s.serversOf(ctx, id, once); ok {
			each(out)
		}
	}
	if err := move(); err != nil && !errors.Is(err, apply.ErrBusy) {
		return moved, err
	}
	return moved, nil
}

// serversOf is one profile's turn in the loop. It is false when there is nothing
// to say of it.
func (s Station) serversOf(ctx context.Context, id string, ready func() error) (Servers, bool) {
	out := Servers{ID: id}
	t, err := s.ServersTurn(id, s.ifFree)
	if err != nil {
		out.Err = err
		return out, true
	}
	if told, err := t.Told(); err == nil && told.Yes.IsZero() {
		return out, false // nobody said yes to it
	}
	// A look costs nothing, and at rest there is nothing to ask Claude Code.
	before, err := t.Preview(ctx)
	if errors.Is(err, apply.ErrBusy) {
		return out, false
	}
	writes := func(d mcp.Done) bool {
		return d.What == mcp.Write || d.What == mcp.Remove || d.What == mcp.Rewrite || d.What == mcp.Capture
	}
	if err == nil && slices.ContainsFunc(before.Steps, writes) {
		if err := ready(); err != nil {
			out.Result, out.Err = before, err
			return out, true
		}
	}
	out.Result, out.Err = t.Run(ctx, mcp.Options{})
	if errors.Is(out.Err, mcp.ErrBusy) || errors.Is(out.Err, apply.ErrBusy) {
		return out, false
	}
	return out, true
}

// AsPerson is what a person's command takes the group's root with: the cycle is
// asked to make room, and waited for.
func (s Station) AsPerson(ctx context.Context, do func() error) error {
	return s.asPersonLocked(ctx, func(string) error { return do() })
}

// SealKeys opens the keys that came, those that a yes to begun brings among them,
// and seals those kept here for the group, as a person's command does after it.
func (s Station) SealKeys(ctx context.Context, begun ...string) (moved KeysMoved, err error) {
	err = s.asPersonLocked(ctx, func(root string) error {
		moved, err = s.MoveKeys(root, begun...)
		return err
	})
	return moved, err
}

// Proposed is what adoption would declare of this machine's profiles.
func (s Station) Proposed() (aiconfig.Declarations, error) {
	return aiconfig.AdoptWith(s.UserHome, s.plainServer)
}

// plainServer gives the entry of a server as the group declares it, when it has
// this program's own form, nil when it was changed so that it is not understood;
// false for any other. What adopts a profile, or looks into it, takes such an
// entry for what it stands for: a new group is never given a path of this
// machine, nor loses which keys there are.
func (s Station) plainServer(name string, entry json.RawMessage) (json.RawMessage, bool) {
	m, err := s.serversMachine()
	if err != nil {
		return nil, false
	}
	f, err := mcp.Live(name, entry, m, mcp.Ring{})
	if err != nil || !f.Wrapped {
		return nil, mcp.Ours(entry)
	}
	// One written in it beside those kept apart is declared as a key that there
	// is, with no value: the first turn keeps it.
	ids := map[string]string{}
	for field, id := range f.Keys {
		if id == mcp.Unkept {
			ids[field] = mcp.Old
		}
	}
	if f, err = f.With(ids); err != nil {
		return nil, true
	}
	return json.RawMessage(f.Shape), true
}

// PlainCopies counts the copies that Claude Code keeps of a profile's file in
// which a key kept here is written as it is.
func (s Station) PlainCopies() (int, error) {
	ids, err := s.Kept().IDs()
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	var values []string
	for _, id := range ids {
		if k, err := s.Kept().Load(id); err == nil {
			// Claude Code writes &, < and > as they are, and Go's JSON does not.
			var v strings.Builder
			enc := json.NewEncoder(&v)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(k.Value); err != nil {
				return 0, fmt.Errorf("station: %w", err)
			}
			text := strings.TrimSpace(v.String())
			values = append(values, text[1:len(text)-1])
		}
	}
	found, err := claudestate.Profiles(s.UserHome)
	if err != nil {
		return 0, err
	}
	seen, n := map[string]bool{}, 0
	for _, p := range found {
		copies, _ := filepath.Glob(filepath.Join(p.ConfigDir, "backups", ".claude.json.*"))
		for _, path := range copies {
			if real, err := claudestate.RealPath(path); err == nil {
				path = real
			}
			if seen[path] {
				continue
			}
			seen[path] = true
			data, err := atomicfile.ReadFileLimit(path, 64<<20)
			if err == nil && slices.ContainsFunc(values, func(v string) bool { return strings.Contains(string(data), v) }) {
				n++
			}
		}
	}
	return n, nil
}
