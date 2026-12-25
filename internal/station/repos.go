package station

import (
	"cmp"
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
	"github.com/Danielrp551/ruki-station/internal/diskspace"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/repos"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The repositories follow the workspace (design 83, step 16a): each machine
// keeps a record of those below its workspace root in the config group's
// root, and clones those of the others' records that it lacks, of owners
// the owner said yes to.

// reposDir is this machine's folder of its repositories: their state, the
// lock, an empty folder of hooks. It is of no group: a leave keeps it.
func (s Station) reposDir() string { return filepath.Join(s.Home, "repos") }

// ErrNoRepos reports a machine whose repositories cannot follow: they
// follow the workspace root, and the record goes by the config group.
var ErrNoRepos = errors.New("station: the repositories follow the workspace root, and their records go by the config group")

// ReposMachine is this machine as its repositories are to it.
func (s Station) ReposMachine() (repos.Machine, error) {
	var m repos.Machine
	root, err := s.Workspace().Root()
	if err != nil {
		return m, fmt.Errorf("%w: %w", ErrNoRepos, err)
	}
	rules, err := rootRules(root)
	if err != nil {
		return m, err
	}
	c := s.Config()
	id, err := c.identity(false)
	if err != nil {
		return m, fmt.Errorf("%w: %w", ErrNoRepos, err)
	}
	croot, err := c.Root()
	if err != nil {
		return m, fmt.Errorf("%w: %w", ErrNoRepos, err)
	}
	members, err := s.configMembers()
	if err != nil {
		return m, fmt.Errorf("%w: %w", ErrNoRepos, err)
	}
	exe, err := os.Executable()
	if err != nil {
		return m, fmt.Errorf("station: %w", err)
	}
	return repos.Machine{ID: id.Machine, Root: root, Rules: rules, Dir: s.reposDir(), ConfigRoot: croot, Others: members,
		Git: repos.Git{Askpass: exe}, Floor: floorOf(root), Free: diskspace.Free, Write: s.writeRecord(croot, id.Machine)}, nil
}

// rootRules are the rules of the ignore file at the workspace root, as it is
// on this machine's disk: a repository below a folder it ignores is neither
// named nor cloned.
func rootRules(root string) (workspace.Rules, error) {
	data, err := os.ReadFile(filepath.Join(root, workspace.IgnoreFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return workspace.Rules{}, nil
	case err != nil:
		return workspace.Rules{}, fmt.Errorf("station: %w", err)
	}
	r, errs := workspace.ParseRules(data)
	if len(errs) > 0 {
		return workspace.Rules{}, fmt.Errorf("station: %s: %w; fix it first", workspace.IgnoreFile, errors.Join(errs...))
	}
	return r, nil
}

// writeRecord puts this machine's record in the config group's root, beside
// its apply.json, under the group's lock: while a cycle or a person's
// command has it, the next turn does.
func (s Station) writeRecord(root, machine string) func([]byte) error {
	return func(data []byte) error {
		l, err := lockfile.Acquire(filepath.Join(s.Config().stateDir(), "lock"))
		if errors.Is(err, lockfile.ErrHeld) {
			return repos.ErrBusy
		}
		if err != nil {
			return fmt.Errorf("station: %w", err)
		}
		defer func() { _ = l.Release() }()
		full := filepath.Join(root, filepath.FromSlash(repos.RecordFile(machine)))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return fmt.Errorf("station: %w", err)
		}
		if err := atomicfile.Replace(full, data); err != nil {
			return fmt.Errorf("station: %w", err)
		}
		return nil
	}
}

// A turn of the repositories, after a config cycle: the scan stops by the
// fifth minute, no clone starts after the seventh, and one under way ends by
// the ninth, before the scheduled task is stopped at ten.
const (
	reposScanTime  = 5 * time.Minute
	reposCloneTime = 7 * time.Minute
	reposEndTime   = 9 * time.Minute
)

// ReposTurn is the scheduled turn of the repositories, in a config cycle
// that began at began. A machine whose repositories cannot follow does
// nothing, and says it by ErrNoRepos.
func (s Station) ReposTurn(ctx context.Context, began time.Time) (repos.TurnReport, error) {
	m, err := s.ReposMachine()
	if err != nil {
		return repos.TurnReport{}, err
	}
	return repos.Turn(ctx, m, repos.TurnOptions{ScanUntil: began.Add(reposScanTime), Until: began.Add(reposCloneTime), End: began.Add(reposEndTime)})
}

// ReposOpen takes this machine's repositories for a person's command.
func (s Station) ReposOpen() (*repos.Session, error) {
	m, err := s.ReposMachine()
	if err != nil {
		return nil, err
	}
	return repos.Open(m)
}

// reposSaid is what the notices said of the repositories, and when.
type reposSaid struct {
	Came     int64            `json:"came,omitempty"`
	Waiting  int64            `json:"waiting,omitempty"`
	Unread   int64            `json:"unread,omitempty"`
	SSO      int64            `json:"sso,omitempty"`
	Short    int64            `json:"short,omitempty"`
	Held     int64            `json:"held,omitempty"`
	NoRemote int              `json:"noRemote,omitempty"`
	Gone     []string         `json:"gone,omitempty"`
	Below    []string         `json:"below,omitempty"`
	Here     map[string]int64 `json:"here,omitempty"`
	There    map[string]int64 `json:"there,omitempty"`
}

// reposSaidEvery is how often a line of the repositories is said again at a
// session's start: once a day or so (design 83).
const reposSaidEvery = 20 * time.Hour

// reposSummaryFor is how old the last turn's summary may be for what it
// found to be said; reposSaidKept, how long what was said of a repository's
// work not pushed is kept.
const (
	reposSummaryFor = 24 * time.Hour
	reposSaidKept   = 30 * 24 * time.Hour
)

// reposToldMost is the most repositories with work not pushed said for one
// session, of this machine and of the other each.
const reposToldMost = 2

// reposGoneKept is how many paths said gone on the other machine are kept
// as said, the latest; reposSaidMost bounds what is read of what was said,
// which holds them (found by the independent review of 16a: 5,000 paths did
// not fit in 1 MiB).
const (
	reposGoneKept = 2000
	reposSaidMost = 4 << 20
)

func (s Station) reposSaidPath() string { return filepath.Join(s.reposDir(), "said.json") }

// reposWait is what the notices say of the repositories, for a session
// opened in cwd ("" for none known), and what makes said what of it was
// shown. It reads this machine's state, what was said, and the records of
// the config group's other machines as the last turn knew them: nothing is
// scanned, no git runs.
func (s Station) reposWait(cwd string, now time.Time) (add func(*notices.Waiting), remember func(notices.ReposShown) error, err error) {
	st, err := repos.LoadState(s.reposDir())
	if err != nil {
		return nil, nil, err
	}
	var said reposSaid
	if data, err := atomicfile.ReadFileLimit(s.reposSaidPath(), reposSaidMost); err == nil {
		_ = json.Unmarshal(data, &said) // said again, at the worst
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("station: %w", err)
	}
	stale := func(at int64) bool { return now.Sub(time.Unix(0, at)) >= reposSaidEvery }
	var r notices.Repos
	for _, c := range st.Came {
		if c.At*int64(time.Second) > said.Came {
			r.Came++
		}
	}
	// What waits is said from a summary of the last day alone, of a machine
	// still of the group: one that left, or whose turn stopped, is told
	// nothing it cannot act on (found by the independent review of 16a, N9).
	if t := st.Turn; t != nil && now.Sub(time.Unix(t.At, 0)) < reposSummaryFor && slices.Contains(st.Members, st.Machine) {
		if t.OuterHeld > 0 && stale(said.Held) {
			r.Held = t.OuterHeld
		}
		for _, b := range t.BelowGone {
			if !slices.Contains(said.Below, b) {
				r.BelowGone = append(r.BelowGone, b)
			}
		}
		if repos.Total(t.Waiting) > 0 && stale(said.Waiting) {
			r.Waiting, r.Inside = t.Waiting, t.Outer
		}
		if repos.Total(t.Unread) > 0 && stale(said.Unread) {
			r.Unread = t.Unread
		}
		if repos.Total(t.SSO) > 0 && stale(said.SSO) {
			r.SSO = t.SSO
		}
		if t.Short > 0 && stale(said.Short) {
			r.Short = t.Short
		}
		if t.NoURL > said.NoRemote {
			r.NoRemote = t.NoURL
		}
		for _, g := range t.GoneThere {
			if !slices.Contains(said.Gone, g) {
				r.GoneThere = append(r.GoneThere, g)
			}
		}
	}
	// What is not pushed here is as of the last whole scan, or of this
	// machine's record when its state was made anew from it; with neither,
	// it is not said (found by the independent review of 16a, R6: "as of
	// 1970").
	asOf := st.Scanned
	if asOf == 0 {
		asOf = st.Recorded
	}
	if rel, ok := s.sessionIn(cwd); ok {
		for _, k := range holding(st.Known, rel) {
			if asOf != 0 && stale(said.Here[k.Path]) && len(r.Here) < reposToldMost {
				r.Here = append(r.Here, unpushedOf(k, asOf))
			}
		}
		if croot, err := s.Config().Root(); err == nil {
			for _, rec := range othersRecords(croot, st) {
				for _, k := range holding(rec.Repos, rel) {
					if stale(said.There[k.Path]) && len(r.There) < reposToldMost {
						r.There = append(r.There, unpushedOf(k, rec.At))
					}
				}
			}
		}
	}
	add = func(w *notices.Waiting) { w.Repos = r }
	if r.Came == 0 && r.Waiting == nil && r.Unread == nil && r.SSO == nil && r.Short == 0 && r.NoRemote == 0 && r.Held == 0 &&
		len(r.GoneThere) == 0 && len(r.BelowGone) == 0 && len(r.Here) == 0 && len(r.There) == 0 {
		return add, nil, nil // nothing to say, nothing to remember
	}
	remember = func(shown notices.ReposShown) error {
		next := said
		next.Here, next.There = maps.Clone(said.Here), maps.Clone(said.There)
		if next.Here == nil {
			next.Here = map[string]int64{}
		}
		if next.There == nil {
			next.There = map[string]int64{}
		}
		at := now.UnixNano()
		if (shown.All || shown.Came) && r.Came > 0 {
			next.Came = at
		}
		if (shown.All || shown.Waiting) && r.Waiting != nil {
			next.Waiting = at
		}
		if (shown.All || shown.Unread) && r.Unread != nil {
			next.Unread = at
		}
		if (shown.All || shown.SSO) && r.SSO != nil {
			next.SSO = at
		}
		if (shown.All || shown.Short) && r.Short > 0 {
			next.Short = at
		}
		if (shown.All || shown.NoRemote) && r.NoRemote > 0 {
			next.NoRemote = r.NoRemote
		}
		if shown.All || shown.Gone {
			next.Gone = append(slices.Clone(next.Gone), r.GoneThere...)
		}
		if shown.All || shown.BelowGone {
			next.Below = append(slices.Clone(next.Below), r.BelowGone...)
		}
		if (shown.All || shown.Held) && r.Held > 0 {
			next.Held = at
		}
		for _, u := range r.Here {
			if shown.All || slices.Contains(shown.Here, u.Path) {
				next.Here[u.Path] = at
			}
		}
		for _, u := range r.There {
			if shown.All || slices.Contains(shown.There, u.Path) {
				next.There[u.Path] = at
			}
		}
		if over := len(next.Gone) - reposGoneKept; over > 0 {
			next.Gone = next.Gone[over:]
		}
		if over := len(next.Below) - reposGoneKept; over > 0 {
			next.Below = next.Below[over:]
		}
		// What was said of work not pushed long ago is said again anyway:
		// it is kept no longer (found by the independent review of 16a, N16).
		for _, m := range []map[string]int64{next.Here, next.There} {
			maps.DeleteFunc(m, func(_ string, said int64) bool { return now.Sub(time.Unix(0, said)) > reposSaidKept })
		}
		data, err := json.Marshal(next)
		if err != nil {
			return fmt.Errorf("station: %w", err)
		}
		if err := os.MkdirAll(s.reposDir(), 0o700); err != nil {
			return fmt.Errorf("station: %w", err)
		}
		if err := atomicfile.Replace(s.reposSaidPath(), data); err != nil {
			return fmt.Errorf("station: %w", err)
		}
		return nil
	}
	return add, remember, nil
}

// sessionIn is the folder a session opened in, below the workspace root,
// with "/": false for one not below it, or the root itself, which holds them
// all.
func (s Station) sessionIn(cwd string) (string, bool) {
	if cwd == "" || !filepath.IsAbs(cwd) {
		return "", false
	}
	root, err := s.Workspace().Root()
	if err != nil {
		return "", false
	}
	r, c := filepath.ToSlash(filepath.Clean(root)), filepath.ToSlash(filepath.Clean(cwd))
	if len(c) <= len(r)+1 || workspace.Fold(c[:len(r)]) != workspace.Fold(r) || c[len(r)] != '/' {
		return "", false
	}
	return c[len(r)+1:], true
}

// holding are the repositories with work not pushed that the folder rel
// holds, or that hold it, the most commits first.
func holding(list []repos.Repo, rel string) []repos.Repo {
	f := workspace.Fold(rel)
	var out []repos.Repo
	for _, k := range list {
		p := workspace.Fold(k.Path)
		if k.Unpushed() && (p == f || strings.HasPrefix(p, f+"/") || strings.HasPrefix(f, p+"/")) {
			out = append(out, k)
		}
	}
	slices.SortFunc(out, func(a, b repos.Repo) int {
		return cmp.Or(cmp.Compare(b.Commits, a.Commits), strings.Compare(a.Path, b.Path))
	})
	return out
}

func unpushedOf(r repos.Repo, at int64) notices.Unpushed {
	return notices.Unpushed{Path: r.Path, Commits: r.Commits, Stashes: r.Stashes, Changed: r.Changed, At: time.Unix(at, 0)}
}

// othersRecords are the records of the config group's other machines, as
// the last turn knew its members, those that read: never this machine's
// own, and none when no turn has run here (found by the independent review
// of 16a, B-F6 and C8: machines that left, and this one, were read).
func othersRecords(root string, st repos.State) []repos.Record {
	if st.Machine == "" {
		return nil
	}
	var out []repos.Record
	for _, m := range st.Members {
		if m == st.Machine {
			continue
		}
		data, err := atomicfile.ReadFileLimit(filepath.Join(root, filepath.FromSlash(repos.RecordFile(m))), 2<<20)
		if err != nil {
			continue
		}
		if rec, err := repos.DecodeRecord(m, data); err == nil {
			out = append(out, rec)
		}
	}
	return out
}
