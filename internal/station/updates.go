package station

import (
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
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/github"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/skills"
)

// The skills brought up to date from their authors (design 50).

const (
	versionsPath = "skills/versions.json"
	updatesPath  = "skills/updates.json"
	// updateTime is how long the scheduled cycle goes on bringing updates.
	updateTime = 60 * time.Second
)

// ErrUpdatesElsewhere reports that another machine brings the updates.
var ErrUpdatesElsewhere = errors.New("station: another machine brings the skills' updates")

func (s Station) updatesDir() string { return filepath.Join(s.skillsDir(), "updates") }

// skillsWords are what a person's cycle is asked to do of the skills beside
// keeping them alike.
type skillsWords struct {
	letGo bool
	// update are the skills to bring now, "*" for all; check looks now.
	update []string
	check  bool
}

// UpdatesSetting is who brings the skills' updates, and whose come by
// themselves.
type UpdatesSetting struct {
	// Machine is the id of the machine that brings, "" for none; InConflict
	// tells that two say they do, so none does until a person says which.
	Machine    string
	InConflict bool
	Trusted    []string
}

// Updates reads the group's setting of the skills' updates.
func (s Station) Updates() (UpdatesSetting, error) {
	root, _, err := s.ConfigDeclarations()
	if err != nil {
		return UpdatesSetting{}, err
	}
	return readUpdates(root)
}

func readUpdates(root string) (UpdatesSetting, error) {
	l, err := readDecl(root, updatesPath)
	if err != nil {
		return UpdatesSetting{}, err
	}
	out := UpdatesSetting{InConflict: l.Undecided["/machine"], Trusted: l.Sets["/trusted"]}
	if v := l.Units["/machine"]; v != "" {
		_ = json.Unmarshal([]byte(v), &out.Machine)
	}
	return out, nil
}

// readDecl reads a declaration of the root, empty when there is none.
func readDecl(root, rel string) (decl.Layer, error) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(root, filepath.FromSlash(rel)), maxDeclaration)
	if errors.Is(err, fs.ErrNotExist) {
		data = []byte("{}")
	} else if err != nil {
		return decl.Layer{}, fmt.Errorf("station: %w", err)
	}
	l, err := decl.Read(rel, data)
	if err != nil {
		return decl.Layer{}, fmt.Errorf("station: %s: %w", rel, err)
	}
	return l, nil
}

// versions reads the group's records of the skills' sources, with what this
// machine has still to write there over them.
func (s Station) versions(root string) (map[string]skills.Version, error) {
	l, err := readDecl(root, versionsPath)
	if err != nil {
		return nil, err
	}
	out := map[string]skills.Version{}
	for ptr, v := range l.Units {
		toks, err := decl.Tokens(ptr)
		if err != nil || len(toks) != 1 {
			continue
		}
		var rec skills.Version
		if json.Unmarshal([]byte(v), &rec) == nil {
			out[toks[0]] = rec
		}
	}
	maps.Copy(out, s.pending())
	return out, nil
}

func (s Station) pendingPath() string { return filepath.Join(s.updatesDir(), "pending.json") }

// pending are the records that this machine has to write in the group's.
func (s Station) pending() map[string]skills.Version {
	out := map[string]skills.Version{}
	if data, err := atomicfile.ReadFileLimit(s.pendingPath(), maxDeclaration); err == nil {
		_ = json.Unmarshal(data, &out)
	}
	return out
}

func (s Station) savePending(p map[string]skills.Version) error {
	if len(p) == 0 {
		if err := os.Remove(s.pendingPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("station: %w", err)
		}
		return nil
	}
	data, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("station: %w", err)
	}
	if err := os.MkdirAll(s.updatesDir(), 0o700); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	return atomicfile.Replace(s.pendingPath(), data)
}

// note adds records to what this machine has to write: whole ones, and the sums
// of the zips that the turn put in the root for a version brought.
func (s Station) note(root string, records, sums map[string]skills.Version) error {
	if len(records)+len(sums) == 0 {
		return nil
	}
	known, err := s.versions(root)
	if err != nil {
		return err
	}
	p := s.pending()
	maps.Copy(p, records)
	for name, v := range sums {
		if v.Source != "" { // the whole record, as it was brought
			p[name] = v
			continue
		}
		rec, ok := p[name]
		if !ok {
			rec, ok = known[name]
		}
		if ok && rec.Tree == v.Tree {
			rec.Sum = v.Sum
			p[name] = rec
		}
	}
	return s.savePending(p)
}

// flush writes what this machine has to write in the group's records, if the
// group's lock is free now: else it stays to be written next time. On the
// machine that brings, a record that two machines wrote apart is settled by
// itself, never by the owner (design 50). What the turn's memory said of a
// version brought is forgotten once the record says it.
func (s Station) flush(root, machine string) error {
	p := s.pending()
	set, err := readUpdates(root)
	brings := err == nil && set.Machine == machine && !set.InConflict
	if len(p) == 0 && (!brings || !versionsInConflict(root)) {
		return nil
	}
	l, err := lockfile.Acquire(filepath.Join(s.Config().stateDir(), "lock"))
	if errors.Is(err, lockfile.ErrHeld) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("station: %w", err)
	}
	defer func() { _ = l.Release() }()
	err = editLocked(root, versionsPath, func(data []byte) ([]byte, error) {
		if data == nil {
			data = []byte("{}")
		}
		for _, name := range slices.Sorted(maps.Keys(p)) {
			v, err := json.Marshal(p[name])
			if err != nil {
				return nil, fmt.Errorf("station: %w", err)
			}
			if data, err = decl.Set(versionsPath, data, decl.Pointer(name), v); err != nil {
				return nil, fmt.Errorf("station: %w", err)
			}
		}
		if brings {
			return settleVersions(data, skills.AgreedSums(s.skillsMemory()))
		}
		return data, nil
	})
	if err != nil {
		return err
	}
	if err := skills.Recorded(s.skillsMemory(), p); err != nil {
		return err
	}
	return s.savePending(nil)
}

func versionsInConflict(root string) bool {
	l, err := readDecl(root, versionsPath)
	return err == nil && len(l.Undecided) > 0
}

// settleVersions takes, of each record in conflict, the value whose sum is what
// this machine's skill was last alike with; else the first that has a value.
func settleVersions(data []byte, agreed map[string]string) ([]byte, error) {
	conflicts, err := decl.Conflicts(versionsPath, data)
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	for _, c := range conflicts {
		toks, err := decl.Tokens(c.Pointer)
		if err != nil || len(toks) != 1 {
			continue
		}
		take := ""
		for _, v := range c.Values {
			var rec skills.Version
			if v.Absent || json.Unmarshal([]byte(v.JSON), &rec) != nil {
				continue
			}
			if take == "" || rec.Sum != "" && rec.Sum == agreed[toks[0]] {
				take = v.Digest
			}
		}
		if take == "" {
			take = "absent"
		}
		if data, err = decl.Resolve(versionsPath, data, c.Pointer, take); err != nil {
			return nil, fmt.Errorf("station: %w", err)
		}
	}
	return data, nil
}

// updater is the updater of this machine, over the root's records.
func (s Station) updater(root, machine string, w skillsWords) (*skills.Updater, bool, error) {
	set, err := readUpdates(root)
	if err != nil {
		return nil, false, err
	}
	versions, err := s.versions(root)
	if err != nil {
		return nil, false, err
	}
	brings := set.Machine == machine && !set.InConflict
	if !brings && len(w.update) == 0 && !w.check {
		return nil, false, nil
	}
	gh := s.github
	if gh == nil {
		gh = github.New()
	}
	u := &skills.Updater{GitHub: gh, Versions: versions, Trusted: set.Trusted, Brings: brings, Asked: w.update, Check: w.check,
		State: filepath.Join(s.updatesDir(), "state.json")}
	if lock := skills.CLILockPath(s.UserHome); fileThere(lock) {
		u.Lock = lock
	}
	if store := filepath.Join(s.UserHome, ".agents", "skills"); fileThere(store) {
		u.Store = store
	}
	return u, true, nil
}

func fileThere(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// updates is the cycle's step that brings what is due from the skills'
// authors, before the first half.
func (s Station) updates(ctx context.Context, w skillsWords, unattended bool, began time.Time) (skills.UpdateReport, error) {
	root, machine, err := s.ConfigDeclarations()
	if err != nil {
		return skills.UpdateReport{}, err
	}
	u, run, err := s.updater(root, machine, w)
	if err != nil || !run {
		return skills.UpdateReport{}, err
	}
	t, err := s.skillsTurn()
	if err != nil {
		return skills.UpdateReport{}, err
	}
	if unattended {
		until := time.Now().Add(updateTime)
		if end := began.Add(taskTime); end.Before(until) {
			until = end
		}
		var stop context.CancelFunc
		ctx, stop = context.WithDeadline(ctx, until)
		defer stop()
	}
	r, err := u.Run(ctx, t)
	if nerr := s.note(root, r.Records, nil); err == nil {
		err = nerr
	}
	if serr := s.sayUpdates(r); err == nil {
		err = serr
	}
	return r, err
}

// SetUpdates says which machine brings the skills' updates: "on" makes it this
// one if none does, "here" this one whatever was said, "off" none.
func (s Station) SetUpdates(ctx context.Context, how string) error {
	_, machine, err := s.ConfigDeclarations()
	if err != nil {
		return err
	}
	return s.asPersonLocked(ctx, func(root string) error {
		set, err := readUpdates(root)
		if err != nil {
			return err
		}
		var value json.RawMessage
		switch how {
		case "on":
			if set.Machine != "" && set.Machine != machine && !set.InConflict {
				return fmt.Errorf("%w: config skills --updates here makes it this one", ErrUpdatesElsewhere)
			}
			value, _ = json.Marshal(machine)
		case "here":
			value, _ = json.Marshal(machine)
		case "off":
		default:
			return fmt.Errorf("station: %q is no way of the updates", how)
		}
		return editLocked(root, updatesPath, func(data []byte) ([]byte, error) {
			if data == nil {
				data = []byte("{}")
			}
			return decl.Set(updatesPath, data, "/machine", value)
		})
	})
}

// TrustSkills says that the versions of repo, owner/name, come by themselves on
// the machine that brings them, or that they do not.
func (s Station) TrustSkills(ctx context.Context, repo string, on bool) error {
	if !validRepo(repo) {
		return fmt.Errorf("station: %q is no GitHub repository: owner/name", repo)
	}
	return s.asPersonLocked(ctx, func(root string) error {
		return editLocked(root, updatesPath, func(data []byte) ([]byte, error) {
			if data == nil {
				data = []byte("{}")
			}
			if on {
				return decl.AddElement(updatesPath, data, "/trusted", repo)
			}
			return decl.RemoveElement(updatesPath, data, "/trusted", repo)
		})
	})
}

func validRepo(repo string) bool {
	owner, name, ok := cutRepo(repo)
	return ok && owner != "" && name != ""
}

func cutRepo(repo string) (owner, name string, ok bool) {
	for i := range len(repo) {
		c := repo[i]
		if c == '/' {
			if ok {
				return "", "", false
			}
			owner, ok = repo[:i], true
			continue
		}
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' && c != '.' {
			return "", "", false
		}
	}
	if !ok || owner == "." || owner == ".." {
		return "", "", false
	}
	name = repo[len(owner)+1:]
	return owner, name, name != "." && name != ".."
}

// UpdateSkills brings now the skills named, "*" for all that have a newer
// version, and with check looks for newer versions now: in a person's cycle,
// with the turn around it.
func (s Station) UpdateSkills(ctx context.Context, names []string, check bool) (Skilled, error) {
	_, did, err := s.configSync(ctx, WorkspaceOptions{}, time.Now(), skillsWords{update: names, check: check})
	return did, err
}

// updatesSaid is what was last found of the skills' authors, for the notices and
// config skills, with the skills brought lately and when.
type updatesSaid struct {
	Report  skills.UpdateReport  `json:"report"`
	At      time.Time            `json:"at"`
	Brought map[string]time.Time `json:"brought,omitempty"`
}

func (s Station) updatesSaidPath() string { return filepath.Join(s.updatesDir(), "said.json") }

func (s Station) sayUpdates(r skills.UpdateReport) error {
	var was updatesSaid
	if data, err := atomicfile.ReadFileLimit(s.updatesSaidPath(), maxDeclaration); err == nil {
		_ = json.Unmarshal(data, &was)
	}
	now := time.Now()
	brought := map[string]time.Time{}
	for name, at := range was.Brought {
		if now.Sub(at) < 30*24*time.Hour {
			brought[name] = at
		}
	}
	for _, name := range r.Brought {
		brought[name] = now
	}
	// What was not looked at now is as the last look found it.
	merged := was.Report
	if merged.Newer == nil {
		merged.Newer, merged.Gone = map[string]skills.Newer{}, map[string]string{}
	}
	if merged.Gone == nil {
		merged.Gone = map[string]string{}
	}
	for _, name := range slices.Concat(r.Looked, r.Brought) {
		delete(merged.Newer, name)
		delete(merged.Gone, name)
	}
	for name := range r.Gone {
		delete(merged.Newer, name) // nothing can come of it
	}
	maps.Copy(merged.Newer, r.Newer)
	maps.Copy(merged.Gone, r.Gone)
	judged := slices.Concat(r.Judged, r.Brought)
	merged.Changed = slices.DeleteFunc(merged.Changed, func(n string) bool { return slices.Contains(judged, n) })
	merged.Changed = append(merged.Changed, r.Changed...)
	slices.Sort(merged.Changed)
	merged.Changed = slices.Compact(merged.Changed)
	merged.Brought, merged.Failed = r.Brought, r.Failed
	at := was.At
	if len(r.Looked) > 0 || at.IsZero() {
		at = now
	}
	data, err := json.Marshal(updatesSaid{Report: merged, At: at, Brought: brought})
	if err != nil {
		return fmt.Errorf("station: %w", err)
	}
	if err := os.MkdirAll(s.updatesDir(), 0o700); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	return atomicfile.Replace(s.updatesSaidPath(), data)
}

// LastUpdates is what the last look at the skills' authors found, and when; a
// zero time for none.
func (s Station) LastUpdates() (skills.UpdateReport, time.Time) {
	said := s.lastSaid()
	return said.Report, said.At
}

func (s Station) lastSaid() updatesSaid {
	var said updatesSaid
	if data, err := atomicfile.ReadFileLimit(s.updatesSaidPath(), maxDeclaration); err == nil {
		_ = json.Unmarshal(data, &said)
	}
	return said
}

func (s Station) toldPath() string { return filepath.Join(s.updatesDir(), "told.json") }

// updatesTold puts in out what is to be said of the skills' authors: what was
// brought since until, and each newer version that waits for a word, once; and
// returns what notes that it was said, and when the last that it says was
// brought.
func (s Station) updatesTold(out *notices.Skills, until time.Time) (remember func() error, last time.Time) {
	if set, err := s.Updates(); err == nil {
		out.TwoBring = set.InConflict
	}
	said := s.lastSaid()
	r := said.Report
	for _, name := range slices.Sorted(maps.Keys(said.Brought)) {
		if at := said.Brought[name]; at.After(until) {
			out.Updated = append(out.Updated, name)
			if at.After(last) {
				last = at
			}
		}
	}
	told := map[string]string{}
	if data, err := atomicfile.ReadFileLimit(s.toldPath(), maxDeclaration); err == nil {
		_ = json.Unmarshal(data, &told)
	}
	now := maps.Clone(told)
	for _, name := range slices.Sorted(maps.Keys(r.Newer)) {
		n := r.Newer[name]
		if told[name] == n.Tree || n.Never || strings.Contains(n.Waits, "two days") {
			continue // nothing that the owner may say changes it now
		}
		now[name] = n.Tree
		if len(n.Held) > 0 {
			out.Held = append(out.Held, name)
		} else {
			out.ToUpdate = append(out.ToUpdate, name)
		}
	}
	return func() error {
		if maps.Equal(now, told) {
			return nil
		}
		data, err := json.Marshal(now)
		if err != nil {
			return fmt.Errorf("station: %w", err)
		}
		if err := os.MkdirAll(s.updatesDir(), 0o700); err != nil {
			return fmt.Errorf("station: %w", err)
		}
		return atomicfile.Replace(s.toldPath(), data)
	}, last
}
