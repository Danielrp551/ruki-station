package station

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/mcp"
	"github.com/Danielrp551/ruki-station/internal/mcpkey"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/profiles"
)

// What the owner asks of the MCP servers, and what they are told of them
// (design 54).

// freely reads the group's root with no lock, for a look that changes nothing.
func freely(_ context.Context, do func() error) error { return do() }

// serversLook is what a look over the servers of every profile of this machine
// reads, each thing once: the start of a session waits for it.
type serversLook struct {
	// ids are the profiles that may have servers kept alike.
	ids  []string
	runs map[string]apply.Run
	m    mcp.Machine
	kept mcpkey.Kept
	told map[string]mcp.Told
}

func (s Station) serversLook() (*serversLook, error) {
	root, machine, err := s.ConfigDeclarations()
	if err != nil {
		return nil, err
	}
	declared, err := profiles.Declared(root, machine)
	if err != nil {
		return nil, err
	}
	l := &serversLook{runs: map[string]apply.Run{}, told: map[string]mcp.Told{}}
	for _, p := range declared {
		if r, err := s.plainRun(p.ID, root, machine, declared); err == nil {
			l.ids, l.runs[p.ID] = append(l.ids, p.ID), r
		}
	}
	if l.m, err = s.serversMachine(); err != nil {
		return nil, err
	}
	l.kept = mcpkey.KeptIn(l.m.Ruki).Once()
	return l, nil
}

// turn is what looks at the servers of the profile id, and tells what is
// remembered of it.
func (s Station) lookAt(l *serversLook, id string) (t mcp.Turn, told mcp.Told, err error) {
	if t, err = s.serversTurn(l.runs[id], l.m, l.kept, freely); err != nil {
		return t, told, err
	}
	told, ok := l.told[id]
	if !ok {
		if told, err = t.Told(); err != nil {
			return t, told, err
		}
		l.told[id] = told
	}
	return t, told, nil
}

// ServersProfiles are the profiles of this machine that may have servers kept
// alike, by id.
func (s Station) ServersProfiles() ([]string, error) {
	l, err := s.serversLook()
	if err != nil {
		return nil, err
	}
	return l.ids, nil
}

// ServersSaidYes tells whether somebody said yes to keeping the servers of the
// profile id alike on this machine.
func (s Station) ServersSaidYes(id string) (bool, error) {
	l, err := s.serversLook()
	if err != nil || l.runs[id].ID == "" {
		return false, err
	}
	_, told, err := s.lookAt(l, id)
	return !told.Yes.IsZero(), err
}

// ServersOfProjects are the servers that each profile has in its own file for one
// project alone, by the profile's id: they are kept alike with none.
func (s Station) ServersOfProjects() (map[string][]mcp.Project, error) {
	l, err := s.serversLook()
	if err != nil {
		return nil, err
	}
	out := map[string][]mcp.Project{}
	for _, id := range l.ids {
		t, err := s.serversTurn(l.runs[id], l.m, l.kept, freely)
		if err != nil {
			return nil, err
		}
		if some, err := t.Projects(); err == nil && len(some) > 0 { // one that does not read is said of its own
			out[id] = some
		}
	}
	return out, nil
}

// ServersNow is how a profile's servers stand.
type ServersNow struct {
	ID string
	mcp.Told
	Result mcp.Result
	Err    error
}

// ServersNow looks at the servers of each profile, and changes nothing. It takes
// no lock and starts nothing.
func (s Station) ServersNow(ctx context.Context) ([]ServersNow, error) {
	l, err := s.serversLook()
	if err != nil {
		return nil, err
	}
	return s.serversNow(ctx, l, false), nil
}

// serversNow looks at the servers of each profile of l. With said, it looks no
// further into one than to know that nobody said yes to it.
func (s Station) serversNow(ctx context.Context, l *serversLook, said bool) []ServersNow {
	out := make([]ServersNow, 0, len(l.ids))
	for _, id := range l.ids {
		n := ServersNow{ID: id}
		t, told, err := s.lookAt(l, id)
		if n.Told, n.Err = told, err; err == nil && (!said || !n.Yes.IsZero()) {
			n.Result, n.Err = t.Preview(ctx)
		}
		out = append(out, n)
	}
	return out
}

// ServersFirst tells what the first yes to the servers of the profile id would do
// where the group has no list for it: one is begun, with those that it has.
func (s Station) ServersFirst(ctx context.Context, id string) (mcp.Result, error) {
	t, err := s.ServersTurn(id, freely)
	if err != nil {
		return mcp.Result{}, err
	}
	declared := t.Declared
	t.Declared = func(ctx context.Context) ([]byte, error) {
		data, err := declared(ctx)
		if err == nil && data == nil {
			data = []byte("{}")
		}
		return data, err
	}
	return t.Preview(ctx)
}

// RunServers is a person's turn over the profile id: with yes, the first. The
// keys that came are opened before it, and those it keeps are sealed after.
func (s Station) RunServers(ctx context.Context, id string, o mcp.Options) (mcp.Result, error) {
	var begun []string
	if o.Yes {
		begun = []string{id}
	}
	if _, err := s.SealKeys(ctx, begun...); err != nil {
		return mcp.Result{}, err
	}
	if o.Yes {
		if err := s.BeginServers(ctx, id); err != nil {
			return mcp.Result{}, err
		}
	}
	t, err := s.ServersTurn(id, nil)
	if err != nil {
		return mcp.Result{}, err
	}
	r, err := t.Run(ctx, o)
	if err != nil {
		return r, err
	}
	_, err = s.SealKeys(ctx)
	return r, err
}

// ErrNoCode reports a code that names nothing that waits.
var ErrNoCode = errors.New("station: nothing waits with that code now: look at it again")

// AnswerServer does what the owner says of what waits with code, in the profile
// where it does.
func (s Station) AnswerServer(ctx context.Context, code string, a mcp.Answer) (id string, r mcp.Result, err error) {
	now, err := s.ServersNow(ctx)
	if err != nil {
		return "", r, err
	}
	for _, n := range now {
		if slices.ContainsFunc(n.Result.Steps, func(d mcp.Done) bool { return d.What == mcp.Wait && d.Code(n.ID) == code }) {
			r, err = s.RunServers(ctx, n.ID, mcp.Options{Take: map[string]mcp.Answer{code: a}})
			return n.ID, r, err
		}
	}
	return "", r, ErrNoCode
}

// Behind is a server that names a key which another took the place of in another
// profile: one key of many profiles, changed in one.
type Behind struct {
	Server, Field string
	// Profiles are those that name the earlier key still, and Changed those
	// where the later one is.
	Profiles, Changed []string
	// Earlier and Later are the keys' ids, and next is the one that took the
	// place of Earlier, which another may have taken the place of since.
	Earlier, Later, next string
}

// Code names it as it is now, for the owner's word.
func (b Behind) Code() string {
	sum := sha256.Sum256([]byte(strings.Join([]string{b.Server, b.Field, b.Earlier, b.Later, strings.Join(b.Profiles, " ")}, "\x00")))
	return hex.EncodeToString(sum[:4])
}

// units are the servers of a list, by name, as they are declared.
func units(root, id string) (map[string]string, error) {
	data, err := declaredList(root, serversList(id))
	if err != nil || data == nil {
		return nil, err
	}
	l, err := decl.Read(serversList(id), data)
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	out := map[string]string{}
	for ptr, unit := range l.Units {
		if parts, err := decl.Tokens(ptr); err == nil && len(parts) == 1 {
			out[parts[0]] = unit
		}
	}
	return out, nil
}

// KeyedServers are the names of the servers that have a key, in the lists of every
// profile of the group.
func (s Station) KeyedServers() ([]string, error) {
	root, _, err := s.ConfigDeclarations()
	if err != nil {
		return nil, err
	}
	lists, err := filepath.Glob(filepath.Join(root, "profiles", "*", "mcp.json"))
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	var out []string
	for _, path := range lists {
		servers, err := units(root, filepath.Base(filepath.Dir(path)))
		if err != nil {
			return nil, err
		}
		for name, unit := range servers {
			if len(mcp.KeyFields(unit)) > 0 {
				out = append(out, name)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// KeysBehind are the servers that were left with an earlier key.
func (s Station) KeysBehind(ctx context.Context) ([]Behind, error) {
	l, err := s.serversLook()
	if err != nil {
		return nil, err
	}
	return s.keysBehind(ctx, l)
}

func (s Station) keysBehind(ctx context.Context, l *serversLook) ([]Behind, error) {
	ids := l.ids
	apart, err := s.keysApart()
	if err != nil {
		return nil, err
	}
	lists, later := map[string]map[string]string{}, map[string]string{}
	for _, id := range ids {
		if lists[id], err = units(l.runs[id].Root, id); err != nil {
			return nil, err
		}
		_, told, err := s.lookAt(l, id)
		if err != nil {
			return nil, err
		}
		for key, to := range told.Replaced {
			if !apart[key+" "+to] {
				later[key] = to
			}
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	last := func(id string) string {
		for range len(later) {
			to, ok := later[id]
			if !ok || to == "" {
				break
			}
			id = to
		}
		return id
	}
	found := map[[4]string]*Behind{}
	for _, id := range ids {
		for server, unit := range lists[id] {
			for field, key := range mcp.KeyFields(unit) {
				to := last(key)
				if to == key || !mcpkey.ValidID(to) {
					continue
				}
				// It is the later key of this very server, to this very place: one
				// kept for another is another's.
				was, err1 := l.kept.Load(key)
				is, err2 := l.kept.Load(to)
				if err1 != nil || err2 != nil || was.Place != is.Place || is.Field != field {
					continue
				}
				k := [4]string{server, field, key, to}
				if found[k] == nil {
					found[k] = &Behind{Server: server, Field: field, Earlier: key, Later: to, next: later[key]}
				}
				found[k].Profiles = append(found[k].Profiles, id)
			}
		}
	}
	out := make([]Behind, 0, len(found))
	for _, b := range found {
		for _, id := range ids {
			if mcp.KeyFields(lists[id][b.Server])[b.Field] == b.Later {
				b.Changed = append(b.Changed, id)
			}
		}
		out = append(out, *b)
	}
	slices.SortFunc(out, func(a, b Behind) int { return strings.Compare(a.Server+a.Field+a.Earlier, b.Server+b.Field+b.Earlier) })
	return out, nil
}

// behind is the one that has code now.
func (s Station) behind(ctx context.Context, code string) (Behind, error) {
	all, err := s.KeysBehind(ctx)
	if err != nil {
		return Behind{}, err
	}
	i := slices.IndexFunc(all, func(b Behind) bool { return b.Code() == code })
	if i < 0 {
		return Behind{}, ErrNoCode
	}
	return all[i], nil
}

// KeyEverywhere gives the later key to the servers that were left with the
// earlier one, as the owner says of what has code: their lists name it, and each
// profile's turn writes it.
func (s Station) KeyEverywhere(ctx context.Context, code string) (Behind, error) {
	b, err := s.behind(ctx, code)
	if err != nil {
		return b, err
	}
	b.Profiles, err = s.nameKey(ctx, b.Profiles, b.Server, b.Field, b.Earlier, b.Later)
	return b, err
}

// KeysApart keeps the two keys of what has code as they are, at the owner's
// word: two accounts of one service, each in its profiles.
func (s Station) KeysApart(ctx context.Context, code string) (Behind, error) {
	b, err := s.behind(ctx, code)
	if err != nil {
		return b, err
	}
	return b, s.asPersonLocked(ctx, func(string) error {
		apart, err := s.keysApart()
		if err != nil {
			return err
		}
		apart[b.Earlier+" "+b.next] = true
		data, err := json.Marshal(slices.Sorted(maps.Keys(apart)))
		if err != nil {
			return fmt.Errorf("station: %w", err)
		}
		return atomicfile.Replace(s.keysApartPath(), append(data, '\n'))
	})
}

func (s Station) keysApartPath() string {
	return filepath.Join(s.Config().syncDir(), "servers-apart.json")
}

// keysApart are the keys kept apart from the one that took their place in
// another profile, each as the two ids.
func (s Station) keysApart() (map[string]bool, error) {
	out := map[string]bool{}
	data, err := atomicfile.ReadFileLimit(s.keysApartPath(), maxDeclaration)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	var pairs []string
	if err := json.Unmarshal(data, &pairs); err != nil {
		return out, nil //nolint:nilerr // asked again, at the worst
	}
	for _, p := range pairs {
		out[p] = true
	}
	return out, nil
}

// nameKey has the server of each profile's list name the key to where it names
// was, and gives the profiles where it did: in another, its list names one that
// came meanwhile.
func (s Station) nameKey(ctx context.Context, ids []string, server, field, was, to string) (named []string, err error) {
	err = s.asPersonLocked(ctx, func(root string) error {
		for _, id := range ids {
			list, ptr := serversList(id), decl.Pointer(server)
			if err := editLocked(root, list, func(data []byte) ([]byte, error) {
				l, err := decl.Read(list, data)
				if err != nil {
					return nil, fmt.Errorf("station: %w", err)
				}
				unit, had, err := mcp.WithKey(l.Units[ptr], field, to)
				if err != nil {
					return nil, err
				}
				if had != was {
					return data, nil // it names another by now
				}
				named = append(named, id)
				return decl.Set(list, data, ptr, json.RawMessage(unit))
			}); err != nil {
				return err
			}
		}
		_, err := s.MoveKeys(root)
		return err
	})
	return named, err
}

// KeyPlace is a key that a server of the group's lists takes.
type KeyPlace struct {
	Server, Field string
	// Profiles are those whose server names ID there: "" for one that nobody
	// gave yet.
	Profiles []string
	ID       string
	place    mcpkey.Place
}

// KeyPlaces are the keys that the server name takes, in the profiles given, all
// for none. Those that share one key are one.
func (s Station) KeyPlaces(name string, only []string) ([]KeyPlace, error) {
	root, _, err := s.ConfigDeclarations()
	if err != nil {
		return nil, err
	}
	ids, err := s.ServersProfiles()
	if err != nil {
		return nil, err
	}
	m, err := s.serversMachine()
	if err != nil {
		return nil, err
	}
	var out []KeyPlace
	for _, id := range ids {
		if len(only) > 0 && !slices.Contains(only, id) {
			continue
		}
		list, err := units(root, id)
		if err != nil {
			return nil, err
		}
		unit, ok := list[name]
		if !ok {
			continue
		}
		f, err := mcp.Declared(name, unit, m)
		if err != nil {
			return nil, fmt.Errorf("station: %s of %s: %w", name, id, err)
		}
		for _, field := range slices.Sorted(maps.Keys(f.Keys)) {
			key := f.Keys[field]
			i := slices.IndexFunc(out, func(p KeyPlace) bool { return p.Field == field && p.ID == key && p.place == f.Place })
			if i < 0 {
				out = append(out, KeyPlace{Server: name, Field: field, ID: key, place: f.Place})
				i = len(out) - 1
			}
			out[i].Profiles = append(out[i].Profiles, id)
		}
	}
	return out, nil
}

// GiveKey keeps value as the key that p takes, in place of the one there, if any,
// in every profile that shares it, and gives those that have it now.
func (s Station) GiveKey(ctx context.Context, p KeyPlace, value string) ([]string, error) {
	k, err := mcpkey.New(p.Field, p.place, value)
	if err != nil {
		return nil, err
	}
	if had, err := s.Kept().Load(p.ID); err == nil && had == k {
		return p.Profiles, nil
	}
	id := mcpkey.NewID()
	if err := s.Kept().Save(id, k); err != nil {
		return nil, err
	}
	return s.nameKey(ctx, p.Profiles, p.Server, p.Field, p.ID, id)
}

// ErrNamed reports a key that something names still.
var ErrNamed = errors.New("station: a server names that key still, here or in the group: it is not forgotten")

// KeysUnnamed are the keys kept here that no list names, nor what is remembered
// or written of any profile of this machine.
func (s Station) KeysUnnamed() ([]string, error) {
	root, _, err := s.ConfigDeclarations()
	if err != nil {
		return nil, err
	}
	named, err := namedKeys(root)
	if err != nil {
		return nil, err
	}
	kept, err := s.Kept().IDs()
	if err != nil {
		return nil, err
	}
	profiles, err := s.ServersProfiles()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, id := range kept {
		if slices.Contains(named, id) {
			continue
		}
		here := false
		for _, p := range profiles {
			t, err := s.ServersTurn(p, freely)
			if err != nil {
				return nil, err
			}
			yes, err := t.Remembers(id)
			if err != nil {
				return nil, err
			}
			here = here || yes
		}
		if !here {
			out = append(out, id)
		}
	}
	return out, nil
}

// ForgetKey takes away a key that nothing names, here and in the group's root.
// What the remote has of it stays there, sealed, as all that it has.
func (s Station) ForgetKey(ctx context.Context, id string) error {
	return s.asPersonLocked(ctx, func(root string) error {
		unnamed, err := s.KeysUnnamed()
		if err != nil {
			return err
		}
		if !slices.Contains(unnamed, id) {
			if _, err := s.Kept().Load(id); errors.Is(err, mcpkey.ErrNotKept) {
				return err
			}
			return ErrNamed
		}
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(sealedPath(id)))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("station: %w", err)
		}
		return s.Kept().Forget(id)
	})
}

// GiveServersBack puts the servers of the profile id back with their keys in
// them, and keeps them alike no more on this machine.
func (s Station) GiveServersBack(ctx context.Context, id string) (mcp.Back, error) {
	t, err := s.ServersTurn(id, nil)
	if err != nil {
		return mcp.Back{}, err
	}
	return t.GiveBack(ctx)
}

// serversSaid is until when the news of each profile's servers were told, and
// which lasting things were.
type serversSaid struct {
	Until map[string]time.Time `json:"until"`
	Once  map[string]bool      `json:"once"`
}

func (s Station) serversSaidPath() string {
	return filepath.Join(s.Config().syncDir(), "notices-servers.json")
}

// serversWait reads what is to be said of the MCP servers: what waits for a word
// each time, and what came, went or is to be done elsewhere once.
func (s Station) serversWait(ctx context.Context) (add func(*notices.Waiting), remember func() error, err error) {
	if serversHelper() == "" {
		return nil, nil, nil
	}
	look, err := s.serversLook()
	if errors.Is(err, ErrNotSetUp) || errors.Is(err, profiles.ErrNoProfiles) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	said := serversSaid{}
	if data, err := atomicfile.ReadFileLimit(s.serversSaidPath(), maxDeclaration); err == nil {
		_ = json.Unmarshal(data, &said) // told again, at the worst
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("station: %w", err)
	}
	next := serversSaid{Until: map[string]time.Time{}, Once: map[string]bool{}}
	var out notices.Servers
	// once says what lasts until it is settled elsewhere, the first time.
	once := func(into *[]string, id, name, why string) {
		key := id + " " + name + " " + why
		next.Once[key] = true
		if !said.Once[key] {
			*into = append(*into, name)
		}
	}
	var errs []error
	for _, n := range s.serversNow(ctx, look, true) {
		if n.Err != nil {
			errs = append(errs, fmt.Errorf("the MCP servers of %s: %w", n.ID, n.Err))
			// What was told of it is remembered, or it would be told again.
			if at, ok := said.Until[n.ID]; ok {
				next.Until[n.ID] = at
			}
			for key := range said.Once {
				if strings.HasPrefix(key, n.ID+" ") {
					next.Once[key] = true
				}
			}
			continue
		}
		if n.Yes.IsZero() {
			continue
		}
		next.Until[n.ID] = said.Until[n.ID]
		var news []mcp.News
		for _, w := range n.News {
			if w.At.After(said.Until[n.ID]) {
				news, next.Until[n.ID] = append(news, w), w.At
			}
		}
		for _, w := range mcp.Settled(news) {
			into := map[mcp.Kind]*[]string{mcp.Came: &out.Came, mcp.Starts: &out.Starts, mcp.Changed: &out.Changed,
				mcp.Went: &out.Went, mcp.Passed: &out.Passed, mcp.Sent: &out.Sent, mcp.Gone: &out.Gone, mcp.Sealed: &out.Sealed, mcp.SignIn: &out.SignIn}[w.Kind]
			if into != nil {
				*into = append(*into, w.Name)
			}
		}
		for _, d := range n.Result.Steps {
			switch {
			case d.What != mcp.Wait || d.Why == mcp.HereOnly:
			case d.Why.Asks() || d.Why == mcp.InConflict:
				out.Asks = append(out.Asks, d.Name)
			case d.Why == mcp.NoProgram:
				once(&out.NoProgram, n.ID, d.Name, "program")
			case d.Why == mcp.LeftAsItIs && d.LiveLeft != "":
				once(&out.Left, n.ID, d.Name, d.LiveLeft)
			}
		}
		out.Shut = out.Shut || len(n.Result.Shut) > 0
	}
	behind, err := s.keysBehind(ctx, look)
	if err != nil {
		errs = append(errs, err)
	}
	for _, b := range behind {
		out.Behind = append(out.Behind, b.Server)
	}
	for _, l := range []*[]string{&out.Came, &out.Starts, &out.Changed, &out.Went, &out.Passed, &out.Sent, &out.Gone, &out.Sealed, &out.SignIn, &out.Asks, &out.NoProgram, &out.Left, &out.Behind} {
		slices.Sort(*l)
		*l = slices.Compact(*l)
	}
	remember = func() error {
		if maps.Equal(next.Once, said.Once) && maps.EqualFunc(next.Until, said.Until, time.Time.Equal) {
			return nil
		}
		data, err := json.Marshal(next)
		if err != nil {
			return fmt.Errorf("station: %w", err)
		}
		return atomicfile.Replace(s.serversSaidPath(), data)
	}
	return func(w *notices.Waiting) { w.Servers = out }, remember, errors.Join(errs...)
}
