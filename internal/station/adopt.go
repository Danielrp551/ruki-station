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
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// The config group's own edits of its root (design 28, "Publishing
// adoption", "Conflicts, status and resolve"; R4, R5, R12): adoption,
// promotion and resolution, each a person's edit, written as the cycle
// would find a person's, which the next cycle publishes.

// ErrBlocking reports an adoption that has what must be settled first.
var ErrBlocking = errors.New("station: adoption has what must be settled before it is published")

// AdoptOptions say what an adoption writes: the whole layout, by default;
// this machine's layers alone (MachineOnly); one profile not yet declared
// (Profile).
type AdoptOptions struct {
	MachineOnly bool
	Profile     string
}

// AdoptReport is what an adoption did.
type AdoptReport struct {
	// Declarations are what adoption read from this machine's profiles.
	Declarations aiconfig.Declarations
	// Wrote are the paths it wrote below the root; Same, those already
	// there as it would write them (an adoption stopped midway, run again).
	Wrote, Same []string
	// Unapproved is set when it took back this machine's approval, so that
	// what it wrote is seen in a preview before any cycle sends it.
	Unapproved bool
}

// profilesFile is where a machine declares the profiles it enables.
func profilesFile(machine string) string { return "machines/" + machine + "/profiles.json" }

// AdoptConfig writes this machine's profiles' declarations into its config
// root, as a person's edit, judged against what the group has published as
// this machine read it, under the group's lock (design 28, "Publishing
// adoption"):
//   - the whole layout only on the machine that made the group, while the
//     group has published no declaration but machines' own (R4);
//   - --profile, one profile the group does not declare, once this machine
//     has read the group (R5);
//   - --machine-only, this machine's own layers.
//
// A file there that is not what it would write is refused, but this
// machine's profiles.json, where the ids it enables are added. Run again
// after a stop midway, it writes what is missing. It takes back this
// machine's approval before it writes anything: no cycle sends what it
// wrote before a person approves a preview of it (found by the independent
// review of step 14c4: after the first approval, the next scheduled cycle
// sent it unseen).
func (s Station) AdoptConfig(ctx context.Context, o AdoptOptions) (AdoptReport, error) {
	c := s.Config()
	m, err := c.member()
	if err != nil {
		return AdoptReport{}, err
	}
	root, err := c.Root()
	if err != nil {
		return AdoptReport{}, err
	}
	if _, err := c.checkRoot(root, c.recordedFolders()...); err != nil {
		return AdoptReport{}, err
	}
	d, err := aiconfig.Adopt(s.UserHome)
	if err != nil {
		return AdoptReport{}, err
	}
	self := m.Identity.Machine
	out, err := aiconfig.Layout(&d, s.UserHome, self, o.MachineOnly, o.Profile)
	r := AdoptReport{Declarations: d}
	if err != nil {
		return r, err
	}
	if len(d.Blocking) > 0 {
		return r, fmt.Errorf("%w:\n  %s", ErrBlocking, strings.Join(d.Blocking, "\n  "))
	}
	whole := !o.MachineOnly && o.Profile == ""
	if whole {
		founded, err := reconcile.Founded(ctx, m)
		if err != nil {
			return r, err
		}
		if !founded {
			return r, errors.New("station: the whole adoption is written by the machine that made the config group; here, config adopt --machine-only writes this machine's layers, and --profile <id> one profile the group lacks")
		}
	}
	lock := filepath.Join(c.stateDir(), "lock")
	// Kept outside the operation, which asPerson runs again when the lock
	// is held at its second taking: the approval taken on the first run is
	// none to take on the second (found by the independent review of step
	// 14e's first commit, the same gap in --create).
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
		published, err := reconcile.Published(m.Identity, c.stateDir())
		if err != nil {
			return err
		}
		if err := judge(o, whole, published); err != nil {
			return err
		}
		writes, same, err := planDeclarations(root, self, out, "adoption")
		if err != nil {
			return err
		}
		r.Same = same
		if len(writes) == 0 {
			return nil
		}
		// The approval goes first: a stop after it leaves nothing sent
		// unseen, and running adoption again finishes the writes.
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
		if writes, r.Same, err = planDeclarations(root, self, out, "adoption"); err != nil {
			return err
		}
		for _, rel := range declarationOrder(writes, profilesFile(self)) {
			full := filepath.Join(root, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
				return fmt.Errorf("station: %w", err)
			}
			if err := writeDeclaration(full, writes[rel]); err != nil {
				return err
			}
			r.Wrote = append(r.Wrote, rel)
		}
		return nil
	})
	r.Unapproved = taken
	return r, err
}

// judge refuses an adoption that would declare over what the group has
// published, as this machine read it.
func judge(o AdoptOptions, whole bool, published []string) error {
	switch {
	case whole:
		for _, p := range published {
			if !strings.HasPrefix(p, "machines/") {
				return fmt.Errorf("station: the config group has published declarations (%s and others): the whole adoption is its first publication; add a profile with --profile <id>, or this machine's layers with --machine-only", p)
			}
		}
	case o.Profile != "":
		if len(published) == 0 {
			return errors.New("station: this machine has read nothing of the config group yet: run a cycle first (config preview, then config sync --approve <code>), so that a profile is added only where the group lacks it")
		}
		for _, p := range published {
			if strings.HasPrefix(p, "profiles/"+o.Profile+"/") {
				return fmt.Errorf("station: the config group declares the profile %s already (%s): change it by an edit, config promote or config resolve", o.Profile, p)
			}
		}
	}
	return nil
}

// planDeclarations compares out, what who (adoption, --create) writes, with
// the root: what to write, and what is there as it would write it. A file
// there otherwise is refused; this machine's profiles.json takes the ids
// out adds, member by member.
func planDeclarations(root, self string, out map[string][]byte, who string) (writes map[string][]byte, same []string, err error) {
	writes = map[string][]byte{}
	var differ []string
	for _, rel := range slices.Sorted(maps.Keys(out)) {
		want := out[rel]
		there, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			writes[rel] = want
			continue
		case err != nil:
			return nil, nil, fmt.Errorf("station: %w", err)
		case rel == profilesFile(self):
			if want, err = addMembers(rel, there, want); err != nil {
				return nil, nil, err
			}
		}
		switch {
		case bytes.Equal(there, want):
			same = append(same, rel)
		case rel == profilesFile(self):
			writes[rel] = want
		default:
			differ = append(differ, rel)
		}
	}
	if len(differ) > 0 {
		return nil, nil, fmt.Errorf("station: the config root holds already, otherwise than %s writes them: %s; later changes come by an edit, config promote or config resolve", who, strings.Join(differ, ", "))
	}
	return writes, same, nil
}

// addMembers sets, in the declaration there, every member of add.
func addMembers(rel string, there, add []byte) ([]byte, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(add, &members); err != nil {
		return nil, fmt.Errorf("station: %s: %w", rel, err)
	}
	out := there
	for _, k := range slices.Sorted(maps.Keys(members)) {
		var err error
		if out, err = decl.Set(rel, out, Pointer(k), members[k]); err != nil {
			return nil, fmt.Errorf("station: %s: %w", rel, err)
		}
	}
	return out, nil
}

// editLocked changes the declaration at rel below root, the group's lock
// held: written in its place only if it still is what edit was given, the
// replacement prepared before the check (a person's editor saving
// meanwhile is not written over).
func editLocked(root, rel string, edit func([]byte) ([]byte, error)) error {
	full := filepath.Join(root, filepath.FromSlash(rel))
	data, err := atomicfile.ReadFileLimit(full, maxDeclaration)
	if errors.Is(err, fs.ErrNotExist) {
		data = nil
	} else if err != nil {
		return fmt.Errorf("station: %w", err)
	}
	out, err := edit(data)
	if err != nil {
		return err
	}
	if bytes.Equal(out, data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	pending, err := atomicfile.Prepare(full, out)
	if err != nil {
		return err
	}
	again, err := atomicfile.ReadFileLimit(full, maxDeclaration)
	if (err != nil && !errors.Is(err, fs.ErrNotExist)) || !bytes.Equal(again, data) {
		pending.Abort()
		return fmt.Errorf("station: %s changed while it was edited: run it again", rel)
	}
	return pending.Commit()
}

// asPersonLocked runs op as a person's command on the config group: the
// cycle asked to stop and waited for, the group's lock held.
func (s Station) asPersonLocked(ctx context.Context, op func(root string) error) error {
	c := s.Config()
	root, err := c.Root()
	if err != nil {
		return err
	}
	return c.asPerson(ctx, nil, func() error {
		l, err := lockfile.Acquire(filepath.Join(c.stateDir(), "lock"))
		if err != nil {
			return err
		}
		defer func() { _ = l.Release() }()
		return op(root)
	})
}

// ResolveConfig settles the unit at ptr of the declaration rel: to the
// competing value whose digest begins take, or to none for "absent" (R12).
// The next cycle publishes the resolution, which wins on every machine.
func (s Station) ResolveConfig(ctx context.Context, rel, ptr, take string) error {
	if !decl.Declaration(rel) {
		return fmt.Errorf("station: %s is no declaration of the config root", rel)
	}
	return s.asPersonLocked(ctx, func(root string) error {
		return editLocked(root, rel, func(data []byte) ([]byte, error) {
			if data == nil {
				return nil, fmt.Errorf("station: the config root holds no %s", rel)
			}
			return decl.Resolve(rel, data, ptr, take)
		})
	})
}

// Pointer is the JSON Pointer of a top-level member named key.
func Pointer(key string) string {
	return "/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(key)
}

// PromoteConfig moves each key into the shared layer, taking it out of
// every profile's settings layer the root declares (R5): a key adoption
// would offer (aiconfig.Promotable), one agreed value in every profile, of
// two profiles or more. Every key is judged before any file is written, and
// all under the group's lock; one moved already is left, and one a stop
// left in the shared layer and some profiles is finished (found by the
// independent review of step 14c4). Edits of agreed units, published by the
// next cycle.
func (s Station) PromoteConfig(ctx context.Context, keys []string) error {
	return s.asPersonLocked(ctx, func(root string) error {
		layers, err := filepath.Glob(filepath.Join(root, "profiles", "*", "settings.json"))
		if err != nil || len(layers) < 2 {
			return errors.New("station: the config root declares fewer than two profiles' settings: a key is promoted when every profile holds it, of two or more")
		}
		rels := make([]string, len(layers))
		for i, l := range layers {
			rel, _ := filepath.Rel(root, l)
			rels[i] = filepath.ToSlash(rel)
		}
		values := map[string]json.RawMessage{}
		for _, key := range keys {
			if !aiconfig.Promotable(key) {
				return fmt.Errorf("station: %s is never promoted: it would widen what a profile may do, or name a program it runs", key)
			}
			v, err := promotion(root, rels, key)
			if err != nil {
				return err
			}
			values[key] = v
		}
		for _, key := range keys {
			if err := editLocked(root, "shared/settings.json", func(data []byte) ([]byte, error) {
				if data == nil {
					data = []byte("{}")
				}
				return decl.Set("shared/settings.json", data, Pointer(key), values[key])
			}); err != nil {
				return err
			}
			for _, rel := range rels {
				if err := editLocked(root, rel, func(data []byte) ([]byte, error) {
					return decl.Set(rel, data, Pointer(key), nil)
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// promotion returns the value key moves with: one agreed value in every
// profile's layer, rels, and in the shared layer when a promotion stopped
// midway left it there.
func promotion(root string, rels []string, key string) (json.RawMessage, error) {
	read := func(rel string) (map[string]json.RawMessage, error) {
		data, err := atomicfile.ReadFileLimit(filepath.Join(root, filepath.FromSlash(rel)), maxDeclaration)
		if errors.Is(err, fs.ErrNotExist) {
			return map[string]json.RawMessage{}, nil
		}
		if err != nil {
			return nil, fmt.Errorf("station: %w", err)
		}
		cs, err := decl.Conflicts(rel, data)
		if err != nil {
			return nil, fmt.Errorf("station: %s: %w", rel, err)
		}
		if slices.ContainsFunc(cs, func(c decl.Conflict) bool { return strings.HasPrefix(c.Pointer+"/", Pointer(key)+"/") }) {
			return nil, fmt.Errorf("station: %s holds %s in conflict: resolve it first", rel, key)
		}
		var layer map[string]json.RawMessage
		if err := json.Unmarshal(data, &layer); err != nil {
			return nil, fmt.Errorf("station: %s: %w", rel, err)
		}
		return layer, nil
	}
	shared, err := read("shared/settings.json")
	if err != nil {
		return nil, err
	}
	value, inShared := shared[key]
	for _, rel := range rels {
		layer, err := read(rel)
		if err != nil {
			return nil, err
		}
		v, ok := layer[key]
		switch {
		case !ok && inShared:
			continue // moved already
		case !ok:
			return nil, fmt.Errorf("station: %s is not in %s: only a key every profile holds, with one value, is promoted", key, rel)
		case value == nil:
			value = v
		case !sameJSON(value, v):
			return nil, fmt.Errorf("station: %s differs between the profiles: only a key every profile holds, with one value, is promoted", key)
		}
	}
	return value, nil
}

// sameJSON tells whether a and b are one JSON value, numbers as written.
func sameJSON(a, b json.RawMessage) bool {
	canon := func(raw json.RawMessage) ([]byte, bool) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) != nil {
			return nil, false
		}
		out, err := decl.Encode(v)
		return out, err == nil
	}
	x, okx := canon(a)
	y, oky := canon(b)
	return okx && oky && bytes.Equal(x, y)
}

// ConflictValues returns the competing values of the setting at ptr of the
// declaration rel below the config root, each with its digest (R12).
func (s Station) ConflictValues(rel, ptr string) ([]decl.Value, error) {
	if !decl.Declaration(rel) {
		return nil, fmt.Errorf("station: %s is no declaration of the config root", rel)
	}
	root, err := s.Config().Root()
	if err != nil {
		return nil, err
	}
	data, err := atomicfile.ReadFileLimit(filepath.Join(root, filepath.FromSlash(rel)), maxDeclaration)
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	cs, err := decl.Conflicts(rel, data)
	if err != nil {
		return nil, fmt.Errorf("station: %s: %w", rel, err)
	}
	for _, c := range cs {
		if c.Pointer == ptr {
			return c.Values, nil
		}
	}
	return nil, fmt.Errorf("station: %s holds no setting in conflict at %s (config status lists them)", rel, ptr)
}
