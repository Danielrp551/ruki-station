package migrate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// BuildSweep describes what is left to rewrite after a finished move from
// opts.From to opts.To: references to the old folder in the moved projects'
// Claude Code folders, in every profile's state, and in the files inside the
// new folder. It changes nothing.
//
// The project folders are found under the new key and attributed by the
// working directory their transcripts record, as Build does, so a sibling
// whose key only shares the prefix is never swept.
func BuildSweep(opts Options) (*Plan, error) {
	opts = canonicalOptions(opts)
	for name, path := range map[string]string{"from": opts.From, "to": opts.To, "home": opts.Home} {
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("migrate: %s must be an absolute path, got %q", name, path)
		}
	}
	if _, err := os.Lstat(opts.From); err == nil && !bridged(opts.From, opts.To) {
		return nil, fmt.Errorf("migrate: %s still exists; a sweep finishes a move that already happened, and apply makes one", opts.From)
	}
	if info, err := os.Stat(opts.To); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("migrate: %s is not a folder that exists; a sweep needs the folder at its new place", opts.To)
	}
	if err := validateKeptOut(opts); err != nil {
		return nil, err
	}
	if err := validateAlso(opts.Also, opts.To, keptOut(opts)); err != nil {
		return nil, err
	}
	profiles, err := claudestate.Profiles(opts.Home)
	if err != nil {
		return nil, err
	}

	p := &Plan{From: opts.From, To: opts.To, sweep: true}
	for _, pr := range profiles {
		p.Profiles = append(p.Profiles, pr.Name)
	}
	p.setStateDirs(profiles, opts.ProgramDirs, opts.Journals)
	p.setHome(opts.Home)
	toKey := pathspell.ProjectKey(opts.To)
	seenMemory := map[string]bool{}
	for _, projects := range claudestate.ProjectsDirs(profiles) {
		entries, err := os.ReadDir(projects)
		if err != nil {
			return nil, fmt.Errorf("migrate: reading %s: %w", projects, err)
		}
		for _, e := range entries {
			key := e.Name()
			if !e.IsDir() || !strings.EqualFold(key, toKey) && !hasPrefixFold(key, toKey+"-") {
				continue
			}
			dir := filepath.Join(projects, key)
			cwd, err := recordedCwd(dir)
			if err != nil {
				return nil, err
			}
			ours := cwd != "" && (strings.EqualFold(cwd, opts.To) || within(cwd, opts.To)) ||
				cwd == "" && strings.EqualFold(key, toKey)
			if ours {
				p.markOwn(dir)
				p.planKeyFiles(dir, seenMemory)
			}
		}
	}
	for _, pr := range profiles {
		p.planProfileFiles(pr)
	}
	p.planOutside(profiles, seenMemory)
	p.planAlso(opts.Also)
	p.planWorkspaces(profiles, opts.Home)
	p.planLaunchers(opts.Home, opts.tasks)
	p.checkEntries(opts.Keep)
	for _, s := range claudestate.LiveSessions(profiles) {
		if c := filepath.Clean(s.Cwd); strings.EqualFold(c, opts.To) || within(c, opts.To) {
			p.Live = append(p.Live, s)
		}
	}
	inside, unscanned, venvs := p.scanInsideTree(opts.To, opts.From)
	p.InsideTree = inside
	p.Unscanned = append(p.Unscanned, unscanned...)
	p.VirtualEnvs = append(venvs, p.VirtualEnvs...)
	classifyByRepo(opts.To, p.InsideTree)

	sort.Slice(p.Rewrites, func(i, j int) bool { return p.Rewrites[i].Path < p.Rewrites[j].Path })
	return p, nil
}

// runSweep rewrites the files of a sweep plan where they are. Nothing moves,
// so the journal holds only rewrites, which Undo reverses like any other.
func (a *applier) runSweep() error {
	p := a.plan
	planJSON, err := json.Marshal(struct {
		From, To string
		Sweep    bool
	}{p.From, p.To, true})
	if err != nil {
		return err
	}
	if err := a.j.append(entry{Op: opPlan, Path: string(planJSON)}); err != nil {
		return err
	}
	for _, r := range p.Rewrites {
		if err := a.rewrite(r.Path); err != nil {
			return err
		}
	}
	for _, r := range p.InsideTree {
		if err := a.rewrite(r.Path); err != nil {
			return err
		}
	}
	a.verify()
	return a.j.append(entry{Op: opDone})
}
