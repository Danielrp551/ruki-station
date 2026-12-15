package skills

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// MaxZip is the largest zip that goes to the group, which takes files of 64
// MB; a file larger than it does not travel.
const MaxZip = 60 << 20

// young is how near to now, on either side, a change is for its skill to be
// one that somebody is writing.
const young = time.Minute

// ErrGit reports a clone of which git did not say what travels: it waits.
var ErrGit = errors.New("skills: it is a git clone, and git did not answer")

// Git runs git in the folder dir with args, in its input what stdin has, and
// returns what it wrote and the code it ended with. An error is one of
// starting it.
type Git func(ctx context.Context, dir string, stdin []byte, args ...string) (out []byte, code int, err error)

// Reader reads what travels of the skills of this machine, and says what may be
// written in them: one set of rules for both ways (design 46).
type Reader struct {
	Git Git
	// Empty is a folder where an empty repository is kept, made when it is
	// needed: with it git says what a .gitignore names where there is no clone.
	Empty string
	// Now is the clock.
	Now func() time.Time
}

// Here is what a skill's folder holds.
type Here struct {
	// Scan is the reading, given to the next one so that only what changed is
	// read again.
	Scan workspace.Scan
	// List are the files that travel.
	List List
	// Stays are what is there and does not travel now, and why, by path; a
	// folder stands for all that is in it.
	Stays map[string]string
	// Young tells that something that travels, or a folder on its way, changed
	// within a minute of now: somebody may be writing it.
	Young bool
}

// rules are what a skill's files are judged by, whichever way they go.
var rules = workspace.Rules{}.Documents()

// isClone tells whether the folder dir is kept by git.
func isClone(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// Read reads the skill in the folder dir, a real one: a junction to it is the
// caller's to follow. last is its reading before, and known are files that must
// be told of, there or not: what was agreed. clone tells that the skill is a git
// clone on some machine: its .gitignore is obeyed here too, but for what was
// agreed and for what is in the zip, as git obeys it but for what it tracks.
func (r Reader) Read(ctx context.Context, dir string, clone bool, last workspace.Scan, known, zip List) (Here, error) {
	had := map[string]bool{}
	for _, f := range last.Files {
		had[f.Path] = true
	}
	last.Files = slices.Clone(last.Files)
	for _, f := range known {
		if !had[f.Path] { // with no time: it is read, if it is there
			last.Files = append(last.Files, workspace.File{Path: f.Path, Hash: f.Hash, Size: -1})
		}
	}
	scan, err := workspace.Scanner{Root: dir, Rules: rules, MaxSize: MaxZip, Own: true}.Scan(ctx, last)
	if err != nil {
		return Here{}, fmt.Errorf("skills: %w", err)
	}
	h := Here{Scan: scan, Stays: map[string]string{}}
	for _, n := range slices.Concat(scan.Held, scan.Problems) {
		why := problemSaid(n.Problem)
		if why == "" {
			why = n.Why.String()
		}
		h.Stays[strings.TrimSuffix(n.Path, "/")] = why
	}
	for _, p := range scan.Unknown { // each was said above, or is there and cannot be taken
		if p = strings.TrimSuffix(p, "/"); h.Stays[p] == "" {
			h.Stays[p] = notRead
		}
	}
	files := scan.Files
	if clone || isClone(dir) {
		if files, err = r.tracked(ctx, dir, files, slices.Concat(known, zip), h.Stays); err != nil {
			return Here{}, err
		}
	}
	list := make([]File, 0, len(files))
	for _, f := range files {
		list = append(list, File{Path: f.Path, Hash: f.Hash, Zone: f.Zone})
	}
	if h.List, err = NewList(list); err != nil {
		return Here{}, err
	}
	h.Young, err = r.isYoung(dir, files)
	return h, err
}

// tracked returns, of files, those that git keeps in the clone dir or would
// take, and says in stays those that it ignores. Where dir is no clone, those
// known are as kept.
func (r Reader) tracked(ctx context.Context, dir string, files []workspace.File, known List, stays map[string]string) ([]workspace.File, error) {
	out, code, err := r.git(ctx, dir, nil, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil || code != 0 {
		return nil, errors.Join(fmt.Errorf("%w (%d)", ErrGit, code), err)
	}
	keeps := map[string]bool{}
	for p := range bytes.SplitSeq(out, []byte{0}) {
		keeps[workspace.Fold(string(p))] = true
	}
	if !isClone(dir) {
		for _, f := range known {
			keeps[workspace.Fold(f.Path)] = true
		}
	}
	var kept []workspace.File
	for _, f := range files {
		if !keeps[workspace.Fold(f.Path)] {
			stays[f.Path] = ignoredByGit
			continue
		}
		kept = append(kept, f)
	}
	return kept, nil
}

const ignoredByGit = "git ignores it in this clone"

// git runs git in dir with what could run a program of the clone's turned off.
// Where dir is no clone it is given an empty repository, over dir, and none of
// what the person ignores everywhere.
func (r Reader) git(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, int, error) {
	if r.Git == nil {
		return nil, 0, errors.New("there is no git")
	}
	with := []string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull}
	if !isClone(dir) {
		if err := r.emptyRepository(); err != nil {
			return nil, 0, err
		}
		with = append(with, "-c", "core.excludesFile=", "--git-dir="+r.Empty, "--work-tree=.")
	}
	return r.Git(ctx, dir, stdin, slices.Concat(with, args)...)
}

// emptyRepository makes in Empty what git takes for a repository with nothing
// in it.
func (r Reader) emptyRepository() error {
	if r.Empty == "" {
		return errors.New("no folder for an empty repository")
	}
	for _, d := range []string{"objects", "refs"} {
		if err := os.MkdirAll(filepath.Join(r.Empty, d), 0o700); err != nil {
			return fmt.Errorf("skills: %w", err)
		}
	}
	head := filepath.Join(r.Empty, "HEAD")
	if _, err := os.Stat(head); err == nil {
		return nil
	}
	if err := os.WriteFile(head, []byte("ref: refs/heads/none\n"), 0o600); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	return nil
}

func (r Reader) isYoung(dir string, files []workspace.File) (bool, error) {
	now := r.Now()
	near := func(t time.Time) bool { return now.Sub(t).Abs() < young }
	folders := map[string]bool{"": true}
	for _, f := range files {
		if near(time.Unix(0, f.ModTime)) {
			return true, nil
		}
		for d := path.Dir(f.Path); d != "." && !folders[d]; d = path.Dir(d) {
			folders[d] = true
		}
	}
	for _, d := range slices.Sorted(maps.Keys(folders)) {
		info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(d)))
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil // taken away since it was read
		}
		if err != nil {
			return false, fmt.Errorf("skills: %w", err)
		}
		if near(info.ModTime()) {
			return true, nil
		}
	}
	return false, nil
}

// foldedStays are Stays by the folds of their paths, for stayed.
func (h Here) foldedStays() map[string]string {
	out := make(map[string]string, len(h.Stays))
	for p, why := range h.Stays {
		out[workspace.Fold(p)] = why
	}
	return out
}

// stayed returns why path, which is there, does not travel now, "" when that is
// not known of it: it travels, or is not there. A folder above it says it too.
func stayed(stays map[string]string, path string) string {
	for p := workspace.Fold(path); ; {
		if why := stays[p]; why != "" {
			return why
		}
		i := strings.LastIndexByte(p, '/')
		if i < 0 {
			return ""
		}
		p = p[:i]
	}
}

// Takes returns, of l, another machine's list, the files that this machine
// carries in the folder dir, and why it does not each of the others. dir may not
// be there yet. Where it is a clone, git's word is asked; where it is none it is
// not, as what is in the zip was tracked where it is one, though its .gitignore
// may name it (48, 5).
func (r Reader) Takes(ctx context.Context, dir string, l List) (List, map[string]string, error) {
	var takes List
	not := map[string]string{}
	for _, f := range l {
		if why := rules.Path(f.Path); why != workspace.Kept {
			not[f.Path] = why.String()
			continue
		}
		takes = append(takes, f)
	}
	if !isClone(dir) || len(takes) == 0 {
		return takes, not, nil
	}
	var in bytes.Buffer
	for _, f := range takes {
		in.WriteString(f.Path)
		in.WriteByte(0)
	}
	// 0: some are ignored, and said. 1: none is. Any other: it cannot tell.
	out, code, err := r.git(ctx, dir, in.Bytes(), "check-ignore", "-z", "--stdin")
	if err != nil || code != 0 && code != 1 {
		return nil, nil, errors.Join(fmt.Errorf("%w (%d)", ErrGit, code), err)
	}
	ignored := map[string]bool{}
	for p := range bytes.SplitSeq(out, []byte{0}) {
		ignored[string(p)] = true
	}
	takes = slices.DeleteFunc(takes, func(f File) bool {
		if ignored[f.Path] {
			not[f.Path] = ignoredByGit
		}
		return ignored[f.Path]
	})
	return takes, not, nil
}
