package skills

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // G505: git names a blob by its SHA-1, which is what is compared
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/github"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Version is what is known of a skill's source, as the config group's
// skills/versions.json has it (design 50): its repository, the ref asked for
// ("" for the default branch), the path of its folder there ("" for the
// root), the tree of the version that it was last brought to, and the sum of
// the zip's list that this version made in the turn ("" for not known yet).
type Version struct {
	Source string `json:"source"`
	Ref    string `json:"ref,omitempty"`
	Path   string `json:"path"`
	Tree   string `json:"tree"`
	Sum    string `json:"sum,omitempty"`
}

const (
	// checkEvery is how often a repository is asked whether it changed.
	checkEvery = 24 * time.Hour
	// trustAfter is how long a trusted author's version is to have been the
	// author's before it is brought by itself (D14g-9).
	trustAfter = 48 * time.Hour
	// sayAfter is how long a failure or a mark goes on before it is said.
	sayAfter = 7 * 24 * time.Hour
	// lookAgain is how long what a version was found to change is taken as
	// found: a later release of this program may judge it otherwise.
	lookAgain = 7 * 24 * time.Hour
	// updatingNow is said of a skill that is being brought up to date.
	updatingNow = "it is being brought up to date from its author"
)

// Updater looks for newer versions of the skills of known source, and brings
// them (design 50). It works over a turn, with the skills' lock held.
type Updater struct {
	GitHub *github.Client
	// Versions are the config group's records, by skill.
	Versions map[string]Version
	// Trusted are the repositories whose versions come by themselves, on the
	// machine that brings (Brings).
	Trusted []string
	Brings  bool
	// Asked are the skills that the owner asked to bring now; "*" for all.
	Asked []string
	// Check makes the check now, whenever the last one was.
	Check bool
	// State is the file of what this machine saw of the authors; the trees
	// are kept in a folder beside it.
	State string
	// Lock is the skills CLI's lock, and Store its folder of skills: "" on a
	// machine that has none.
	Lock, Store string
}

// UpdateReport is what an updater found and did.
type UpdateReport struct {
	// Brought are the skills brought up to date.
	Brought []string
	// Newer are the skills whose author has a version that was not brought.
	Newer map[string]Newer
	// Changed are the skills changed here since their version came, which
	// wait for a word.
	Changed []string
	// Gone are the skills whose source moved or is gone, and how.
	Gone map[string]string
	// Records are what skills/versions.json is to say of some skills.
	Records map[string]Version
	// Failed says why the check did not end, "" when it did.
	Failed string
	// Looked are the skills whose authors were asked; Judged, those whose
	// folders were held against their versions.
	Looked, Judged []string
}

// Newer is a version of a skill's author that was not brought.
type Newer struct {
	Tree               string
	Come, Change, Gone int
	Held               []string
	Trusted            bool
	Waits              string
	// Never tells that what the version is keeps it from being brought at all, at
	// the owner's word too: Waits says what.
	Never bool `json:",omitempty"`
}

// updateState is what a machine saw of the authors.
type updateState struct {
	// Repos are, by repository and ref, the commit last seen and when.
	Repos map[string]repoSeen `json:"repos"`
	// Seen are, by skill, when its author's newest version was first seen.
	Seen map[string]seenTree `json:"seen"`
	// Lock are the CLI's hashes last read, by skill: a change of one is the
	// owner's doing.
	Lock map[string]string `json:"lock,omitempty"`
	// Pause is until when each host of GitHub's is left alone, for its limit or
	// its silence, and Off what it had no good answer to, by what was asked:
	// each cycle is a process of its own, and would ask it all again.
	Pause map[github.Host]putOff `json:"pause,omitempty"`
	Off   map[string]putOff      `json:"off,omitempty"`
}

type repoSeen struct {
	Commit  string    `json:"commit"`
	Checked time.Time `json:"checked"`
	// Began is when the look that did not end yet got the commit, zero for none:
	// the next goes on with it, and does not ask for another.
	Began time.Time `json:"began,omitzero"`
	// Failing is since when it has not been read, zero when it was.
	Failing time.Time `json:"failing,omitzero"`
}

type seenTree struct {
	Tree  string    `json:"tree"`
	First time.Time `json:"first"`
	// Found is what it was found to change of the tree From, nil for not looked
	// at: what waits is not fetched again at each look.
	From   string    `json:"from,omitempty"`
	Found  *Newer    `json:"found,omitempty"`
	Looked time.Time `json:"looked,omitzero"`
	// Failing is since when the files of its newer versions do not come, zero
	// when they did: its author may have made several by then.
	Failing time.Time `json:"failing,omitzero"`
}

// Updating is a skill that is being brought up to date: from one tree to
// another, at a commit, with the files of the new version that this machine
// writes, and since when.
type Updating struct {
	From, To string
	Commit   string
	Path     string
	Source   string
	Ref      string `json:",omitempty"`
	// Over tells that it was asked for over what is here, which was kept
	// first: every file of the new version that is not as it has it is written.
	Over bool `json:",omitempty"`
	// Word tells that the owner asked for it: it ends, however long it takes.
	Word  bool `json:",omitempty"`
	Write []UFile
	Since time.Time
}

// UFile is a file of a version: its path below the skill, its git blob hash
// and mode, its size, and once fetched, the SHA-256 of what it holds.
type UFile struct {
	Path string `json:"path"`
	Blob string `json:"blob"`
	Mode string `json:"mode,omitempty"`
	Size int64  `json:"size,omitempty"`
	Hash string `json:"hash,omitempty"`
}

// list is what an update writes, as a list of the turn: what was coming, if it
// is dropped.
func (u *Updating) list() List {
	files := make([]File, 0, len(u.Write))
	for _, f := range u.Write {
		if f.Hash != "" {
			files = append(files, File{Path: f.Path, Hash: f.Hash})
		}
	}
	l, _ := NewList(files)
	return l
}

// Run judges, checks and brings, as is due.
func (u *Updater) Run(ctx context.Context, t *Turn) (UpdateReport, error) {
	r := UpdateReport{Newer: map[string]Newer{}, Gone: map[string]string{}, Records: map[string]Version{}}
	if err := t.begin(ctx); err != nil {
		return r, err
	}
	all, err := t.judge(ctx, true)
	if err != nil {
		return r, err
	}
	st := u.loadState()
	u.GitHub.Begin()
	trees := &treeCache{dir: filepath.Join(filepath.Dir(u.State), "trees"), gh: u.GitHub, st: st, now: t.Reader.Now}
	u.seed(all, st, &r)
	byRepo := map[string][]*judged{}
	forced := map[string]bool{}
	stop := false
	fail := func(name string, err error) {
		switch {
		case ctx.Err() != nil:
			r.Failed, stop = why(err), true
		case errors.Is(err, github.ErrMoved), errors.Is(err, github.ErrGone):
			r.Gone[name] = why(err) // the others go on
		default:
			r.Failed = why(err) // as do they here: nothing more is asked of a host that refused
		}
	}
	for _, j := range all {
		v, ok := u.version(j.name, &r)
		if !ok || !j.there || stop {
			continue
		}
		trees.let(u.Check || u.asked(j))
		if up := j.s.Updating; up != nil && !up.Word && due(t.Reader.Now(), up.Since) && !up.began(j.e.dir) {
			// Something here kept it from writing anything for a day: its author may
			// have taken it back. The next look begins another, if it is there still.
			j.s.Updating = nil
			continue
		} else if up != nil {
			// It ends at its own version, whatever the record says now: what it
			// wrote is half of that version, and nobody's change.
			key, since := "update "+j.name, t.Reader.Now().Sub(up.Since)
			if err := trees.ask(ctx, key, func() error { return u.bring(ctx, t, j, up, nil, up.Over, trees, &r) }); err != nil {
				if since < soon {
					delete(st.Off, key)
				}
				fail(j.name, err)
				if since >= sayAfter {
					r.Gone[j.name] = "its update from its author could not end in a week: " + why(err)
				}
			}
			continue
		}
		if !settled(j) {
			continue
		}
		u.follow(ctx, j, v, trees)
		if v.Sum == "" || v.Sum != j.s.Agreed.Group {
			if !u.Brings && !u.asked(j) {
				continue // the machine that brings judges it; here it may be on its way
			}
			same, err := u.asBrought(ctx, j.e.dir, v, trees, agreedPaths(j))
			if err != nil {
				fail(j.name, err)
				continue
			}
			r.Judged = append(r.Judged, j.name)
			if !same && !u.named(j) {
				r.Changed = append(r.Changed, j.name)
				continue
			}
			if same {
				v.Sum = j.s.Agreed.Group
				r.Records[j.name] = v
			} else {
				forced[j.name] = true // the owner said that the author's is right
			}
		} else {
			r.Judged = append(r.Judged, j.name)
		}
		key := v.Source + "\n" + v.Ref
		byRepo[key] = append(byRepo[key], j)
	}
	if !stop {
		u.check(ctx, t, st, trees, byRepo, forced, &r)
	}
	trees.pause()
	trees.dropOld()
	if err := u.saveState(st, t.Reader.Now()); err != nil {
		return r, err
	}
	return r, t.end()
}

// agreedPaths are the paths of the files that a skill was last alike with.
func agreedPaths(j *judged) map[string]bool {
	out := map[string]bool{}
	for _, f := range agreedHere(j.s.Agreed) {
		out[workspace.Fold(f.Path)] = true
	}
	return out
}

// settled tells whether a skill is as the group has it, with nothing coming,
// going or waiting.
func settled(j *judged) bool {
	s := j.s
	return s.Agreed != nil && s.Sending == nil && s.Coming == nil && !s.Removing && len(s.Deleting) == 0 && j.waits == "" && j.do == leave
}

// version is the record of a skill, as it is to be after this run.
func (u *Updater) version(name string, r *UpdateReport) (Version, bool) {
	if v, ok := r.Records[name]; ok {
		return v, true
	}
	v, ok := u.Versions[name]
	return v, ok
}

// seed writes the records of the skills of the CLI's lock that the folder has,
// on the machine that has one: one that is not known, and one that the owner
// changed with the CLI since it was last read.
func (u *Updater) seed(all []*judged, st *updateState, r *UpdateReport) {
	if u.Lock == "" {
		return
	}
	lock, err := readCLILock(u.Lock)
	if err != nil {
		return
	}
	for _, j := range all {
		e, ok := lock[j.name]
		if !ok || !j.there || e.SourceType != "github" || !repoOK(e.Source) || !validHash(e.SkillFolderHash) {
			continue
		}
		dir := path.Dir(strings.ReplaceAll(e.SkillPath, "\\", "/"))
		if dir == "." {
			dir = ""
		}
		was, known := u.Versions[j.name]
		seen := st.Lock[j.name]
		st.Lock[j.name] = e.SkillFolderHash
		if known && (seen == "" || seen == e.SkillFolderHash || was.Tree == e.SkillFolderHash) {
			continue
		}
		r.Records[j.name] = Version{Source: e.Source, Ref: e.Ref, Path: dir, Tree: e.SkillFolderHash}
	}
}

// asBrought tells whether the folder dir is as the version v had it, file by
// file (design 50): what the CLI copies and this machine carries, each as its
// raw bytes or with CRLF read as LF. A file that no version has is the skill's
// own output, and no change; one of the version that is not here is a change
// only where this machine had it (agreed, nil for any).
func (u *Updater) asBrought(ctx context.Context, dir string, v Version, trees *treeCache, agreed map[string]bool) (bool, error) {
	files, err := trees.files(ctx, v.Source, v.Tree)
	if err != nil {
		return false, err
	}
	for _, f := range files {
		if rules.Path(f.Path) != workspace.Kept {
			continue // this machine does not carry it
		}
		raw, lf, ok := blobsAt(dir, f.Path)
		if !ok && agreed != nil && !agreed[workspace.Fold(f.Path)] {
			continue // it never was here
		}
		if !ok || f.Blob != raw && f.Blob != lf {
			return false, nil
		}
	}
	return true, nil
}

// blobsAt returns the git blob hashes of the file at p below dir, as it is and
// with CRLF read as LF.
func blobsAt(dir, p string) (raw, lf string, ok bool) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(dir, filepath.FromSlash(p)), github.MaxFile)
	if err != nil {
		return "", "", false
	}
	return blobOf(data), blobOf(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))), true
}

func blobOf(data []byte) string {
	h := sha1.New() //nolint:gosec // G401: git's name of a blob
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// check asks each repository that is due what it has now, and brings what is
// due. forced are the skills changed here that the owner named. A look that a
// limit, a silence or the end of the time cuts is not done: the next goes on.
func (u *Updater) check(ctx context.Context, t *Turn, st *updateState, trees *treeCache, byRepo map[string][]*judged, forced map[string]bool, r *UpdateReport) {
	now := t.Reader.Now()
	for _, key := range slices.Sorted(maps.Keys(byRepo)) {
		repo, ref, _ := strings.Cut(key, "\n")
		seen := st.Repos[key]
		asked := slices.ContainsFunc(byRepo[key], u.asked)
		if !u.Check && !asked && (!u.Brings || !due(now, seen.Checked)) {
			continue
		}
		trees.let(u.Check || asked)
		var err error
		fresh := u.Check || asked || seen.Began.IsZero() || due(now, seen.Began)
		if fresh {
			var commit string
			if commit, err = trees.head(ctx, repo, ref); err == nil {
				if seen.Commit != commit {
					forgetCommit(st, trees, key, seen.Commit)
				}
				seen.Commit, seen.Began = commit, now
			}
		}
		commit := seen.Commit
		paths := make([]string, 0, len(byRepo[key]))
		for _, j := range byRepo[key] {
			v, _ := u.version(j.name, r)
			paths = append(paths, v.Path)
		}
		var folders map[string]string
		if err == nil {
			folders, err = trees.commit(ctx, repo, commit, paths)
		}
		switch {
		case err == nil:
			seen.Failing = time.Time{}
		case interrupted(ctx, err):
			r.Failed = why(err)
			st.Repos[key] = seen
			continue
		case errors.Is(err, github.ErrMoved), errors.Is(err, github.ErrGone):
			for _, j := range byRepo[key] {
				r.Gone[j.name] = why(err)
			}
			if _, kept := errors.AsType[putOffError](err); !kept {
				st.Repos[key] = repoSeen{Checked: now}
			}
			continue
		default:
			if seen.Failing.IsZero() {
				seen.Failing = now
			}
			st.Repos[key] = seen
			if now.Sub(seen.Failing) >= sayAfter {
				r.Failed = why(err)
			}
			continue
		}
		// The look may have begun hours ago: nothing comes by itself unless the
		// author has that version still, whatever else they pushed meanwhile.
		has, theirs := "", map[string]string(nil)
		still := func(p, tree string) (err error) {
			if fresh {
				return nil
			}
			if has == "" {
				if has, err = trees.head(ctx, repo, ref); err != nil {
					return err
				}
			}
			if theirs == nil { // kept already, if it is the same commit
				if theirs, err = trees.commit(ctx, repo, has, paths); err != nil {
					theirs = nil
					return err
				}
			}
			newest, err := trees.folder(ctx, repo, has, p, theirs)
			if errors.Is(err, github.ErrGone) || err == nil && newest != tree {
				return errAnother
			}
			return err
		}
		whole, another := true, false
		for _, j := range byRepo[key] {
			v, _ := u.version(j.name, r)
			tree, err := trees.folder(ctx, repo, commit, v.Path, folders)
			switch {
			case errors.Is(err, github.ErrGone):
				r.Gone[j.name] = "its folder is gone from its repository"
				delete(st.Seen, j.name) // if it is there again, its two days begin then
				err = nil
			case err != nil:
			case tree == v.Tree && !forced[j.name]:
				delete(st.Seen, j.name)
			default:
				err = u.consider(ctx, t, j, v, commit, tree, st, trees, forced[j.name], still, r)
			}
			if errors.Is(err, errAnother) {
				whole, another = false, true // the next cycle goes on with the commit that they have now
				continue
			}
			if err != nil {
				r.Failed, whole = why(err), false // it is looked at again for nothing: what was found is kept
				continue
			}
			r.Looked = append(r.Looked, j.name)
		}
		if whole {
			seen.Checked, seen.Began = seen.Began, time.Time{}
		}
		if another {
			forgetCommit(st, trees, key, commit)
			seen.Commit, seen.Began = has, now
		} else if has != "" && has != commit {
			forgetCommit(st, trees, key, has)
		}
		st.Repos[key] = seen
	}
}

// forgetCommit takes away the folders that are kept of commit, unless the look of
// another than key is at it.
func forgetCommit(st *updateState, trees *treeCache, key, commit string) {
	for k, s := range st.Repos {
		if k != key && s.Commit == commit {
			return
		}
	}
	trees.forget(commit)
}

// due tells whether what was looked at then is to be looked at again: a day
// later, or when this machine's clock went back.
func due(now, then time.Time) bool {
	d := now.Sub(then)
	return d >= checkEvery || d < 0
}

// errAnother reports that the author has not the version that a look found any
// more.
var errAnother = errors.New("skills: its author has another version by now")

// interrupted tells whether err is of the moment, and not of what was asked:
// the limit, GitHub out of reach, or the end of the cycle's time.
func interrupted(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, github.ErrLimited) || errors.Is(err, github.ErrUnreachable)
}

// named tells whether the owner asked for the skill by its name.
func (u *Updater) named(j *judged) bool {
	return slices.ContainsFunc(u.Asked, func(n string) bool { return workspace.Fold(n) == workspace.Fold(j.name) })
}

func (u *Updater) asked(j *judged) bool {
	return slices.Contains(u.Asked, "*") || slices.ContainsFunc(u.Asked, func(n string) bool { return workspace.Fold(n) == workspace.Fold(j.name) })
}

// consider looks at the author's version tree of one skill, and brings it if it
// is due. forced tells that the folder was changed here and the owner named it:
// what is here is kept first, and written over. still tells whether the author
// has it still, nil for yes.
func (u *Updater) consider(ctx context.Context, t *Turn, j *judged, v Version, commit, tree string, st *updateState, trees *treeCache, forced bool, still func(p, tree string) error, r *UpdateReport) error {
	now := t.Reader.Now()
	seen := st.Seen[j.name]
	if seen.Tree != tree || seen.First.After(now) {
		seen = seenTree{Tree: tree, First: now, Failing: seen.Failing} // what was seen before is no more the author's
		st.Seen[j.name] = seen
	}
	trusted := slices.Contains(u.Trusted, v.Source)
	if d := now.Sub(seen.Looked); seen.Found != nil && seen.From == v.Tree && d >= 0 && d < lookAgain {
		n := *seen.Found
		n.Trusted = trusted
		if u.hold(j, &n, now.Sub(seen.First)) {
			r.Newer[j.name] = n
			return nil
		}
	}
	n := Newer{Tree: tree, Trusted: trusted}
	up := &Updating{From: v.Tree, To: tree, Commit: commit, Path: v.Path, Source: v.Source, Ref: v.Ref, Since: now, Over: forced, Word: u.asked(j)}
	data, err := u.plan(ctx, j.e.dir, v, up, trees, &n)
	if err != nil {
		if seen.Failing.IsZero() || seen.Failing.After(now) {
			seen.Failing = now
			st.Seen[j.name] = seen
		}
		if seen.Found != nil && seen.From == v.Tree {
			// They came before, so what it changes is known, and what holds it: that
			// is said still.
			n = *seen.Found
			n.Trusted = trusted
			u.hold(j, &n, now.Sub(seen.First))
		}
		if n.Waits == "" && now.Sub(seen.Failing) >= sayAfter {
			n.Waits = "its files did not come in a week: " + why(err)
		}
		if n.Waits != "" {
			r.Newer[j.name] = n
		}
		return err
	}
	found := n
	seen.From, seen.Found, seen.Looked, seen.Failing = v.Tree, &found, now, time.Time{}
	st.Seen[j.name] = seen
	if u.hold(j, &n, now.Sub(seen.First)) {
		trees.drop(up.Write)
		r.Newer[j.name] = n
		return nil
	}
	if err := still(v.Path, tree); err != nil {
		return errors.Join(err, trees.put(up.Write, data))
	}
	if forced {
		if err := t.keep(j); err != nil {
			return err
		}
	}
	j.s.Updating = up
	if err := t.save(); err != nil {
		return err
	}
	return u.bring(ctx, t, j, up, data, forced, trees, r)
}

// hold says in n, as it was found, what it waits for and whether anything brings
// it, and tells whether it waits.
func (u *Updater) hold(j *judged, n *Newer, since time.Duration) bool {
	n.Never = n.Waits != ""
	n.Waits = u.waits(j, *n, since)
	return n.Waits != ""
}

// waits says what the version n of the skill j, first seen so long ago, waits
// for, "" for nothing.
func (u *Updater) waits(j *judged, n Newer, since time.Duration) string {
	switch {
	case n.Waits != "":
		return n.Waits // what it is keeps it from being brought at all
	case len(n.Held) > 0 && !u.named(j):
		return "held: " + strings.Join(n.Held, "; ")
	case u.asked(j):
		return ""
	case u.Check:
		return "looked at alone" // --check brings nothing
	case !u.Brings || !n.Trusted:
		return "brought at the owner's word"
	case since < trustAfter:
		return "brought by itself once its author has had it two days"
	}
	return ""
}

// began tells whether something of the version was written in dir, or may have
// been.
func (up *Updating) began(dir string) bool {
	return len(up.Write) == 0 || slices.ContainsFunc(up.Write, func(f UFile) bool {
		raw, _, ok := blobsAt(dir, f.Path)
		return ok && raw == f.Blob
	})
}

// cliSkips are the folders and files that the skills CLI never copies.
var (
	cliSkipDirs  = []string{".git", "__pycache__", "__pypackages__"}
	cliSkipFiles = []string{"metadata.json"}
)

// copied tells whether the CLI copies a file at p below a skill.
func copied(p string) bool {
	parts := strings.Split(p, "/")
	for _, d := range parts[:len(parts)-1] {
		if slices.Contains(cliSkipDirs, d) {
			return false
		}
	}
	return !slices.Contains(cliSkipFiles, parts[len(parts)-1])
}

// plan puts in up what bringing its tree writes, and says in n what it changes
// and what holds it. It fetches what comes, to judge what would run.
func (u *Updater) plan(ctx context.Context, dir string, v Version, up *Updating, trees *treeCache, n *Newer) (map[string][]byte, error) {
	newFiles, err := trees.files(ctx, v.Source, up.To)
	if err != nil {
		return nil, err
	}
	oldFiles, err := trees.files(ctx, v.Source, up.From)
	if err != nil {
		return nil, err
	}
	oldBy := map[string]UFile{}
	for _, f := range oldFiles {
		oldBy[f.Path] = f
	}
	folds := map[string]bool{}
	var total int64
	for _, f := range newFiles {
		switch {
		case f.Mode == "120000":
			n.Waits = "its new version has a link, which is not brought"
		case f.Mode == "160000":
			n.Waits = "its new version has a repository within it, which is not brought"
		case workspace.CheckPath(f.Path) != nil || folds[workspace.Fold(f.Path)]:
			n.Waits = "its new version has a file whose name some machine cannot hold"
		}
		if n.Waits != "" {
			return nil, nil
		}
		folds[workspace.Fold(f.Path)] = true
		total += f.Size
		if rules.Path(f.Path) != workspace.Kept {
			continue
		}
		old, had := oldBy[f.Path]
		if had && old.Blob == f.Blob && !up.Over {
			continue
		}
		if raw, lf, there := blobsAt(dir, f.Path); up.Over && there && (raw == f.Blob || lf == f.Blob) {
			continue
		}
		up.Write = append(up.Write, f)
		if had {
			n.Change++
		} else {
			n.Come++
		}
	}
	switch {
	case len(newFiles) > maxFiles || total > maxBytes:
		n.Waits = tooLarge
		return nil, nil
	case !slices.ContainsFunc(newFiles, func(f UFile) bool { return f.Path == Main }):
		n.Waits = "its new version has no " + Main
		return nil, nil
	}
	newSet := map[string]bool{}
	for _, f := range newFiles {
		newSet[f.Path] = true
	}
	for _, f := range oldFiles {
		if !newSet[f.Path] && rules.Path(f.Path) == workspace.Kept {
			n.Gone++
		}
	}
	var data map[string][]byte
	if err := trees.ask(ctx, "new "+v.Source+"\n"+up.To, func() (err error) {
		data, err = u.fetch(ctx, up, trees)
		return err
	}); err != nil {
		return nil, err
	}
	if main := data[Main]; main != nil {
		if name := frontKeys(frontOf(main))["name"]; name != "" && !strings.EqualFold(strings.Trim(name, `"'`), filepath.Base(dir)) {
			n.Waits = "its new version is of another skill, by its name"
			return nil, nil
		}
	}
	changes := make([]Change, 0, len(up.Write))
	for _, f := range up.Write {
		changes = append(changes, Change{Path: f.Path, Data: data[f.Path], Mode: f.Mode})
	}
	n.Held = HeldBy(func(p string) []byte {
		b, err := atomicfile.ReadFileLimit(filepath.Join(dir, filepath.FromSlash(p)), github.MaxFile)
		if err != nil {
			return nil
		}
		return b
	}, changes)
	return data, nil
}

// frontOf is the frontmatter of a SKILL.md, "" for none.
func frontOf(data []byte) string {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	if rest, ok := strings.CutPrefix(text, "---\n"); ok {
		if front, _, ok := strings.Cut(rest, "\n---"); ok {
			return front
		}
	}
	return ""
}

// errPartly reports that some of the files came, and were kept: the next cycle
// goes on with the others.
var errPartly = errors.New("skills: the time ended before all of its files came")

// fetch gets each file that up writes from its author, at its commit, checks
// that its git blob hash is the tree's, and notes its SHA-256 in up. What came
// before a failure is kept for the next time.
func (u *Updater) fetch(ctx context.Context, up *Updating, trees *treeCache) (map[string][]byte, error) {
	out, came := map[string][]byte{}, 0
	for i, f := range up.Write {
		data, had := trees.get(f)
		if !had {
			full := f.Path
			if up.Path != "" {
				full = up.Path + "/" + f.Path
			}
			var err error
			if data, err = u.GitHub.File(ctx, up.Source, up.Commit, full); err == nil && blobOf(data) != f.Blob {
				err = fmt.Errorf("%w: %s is not what its author's tree says", github.ErrAnswer, SaidPath(f.Path))
			}
			if err != nil {
				if kerr := trees.put(up.Write, out); kerr == nil && came > 0 && ctx.Err() != nil {
					err = fmt.Errorf("%w: %w", errPartly, err)
				}
				return nil, err
			}
			came++
		}
		sum := sha256.Sum256(data)
		up.Write[i].Hash = hex.EncodeToString(sum[:])
		out[f.Path] = data
	}
	return out, nil
}

// bring writes the version that up names where the skill is, and, by D14g-6,
// in the CLI's copy and lock; then the mark ends, and the turn's first half
// sends the skill. data are its files if they were fetched already. It goes on
// from what is there: a file that is as the new version has it is left. With
// force, a file that somebody wrote is written over (it was kept first).
func (u *Updater) bring(ctx context.Context, t *Turn, j *judged, up *Updating, data map[string][]byte, force bool, trees *treeCache, r *UpdateReport) error {
	var err error
	if data == nil {
		if data, err = u.fetch(ctx, up, trees); err != nil {
			return err
		}
	}
	oldFiles, err := trees.files(ctx, up.Source, up.From)
	if err != nil {
		return err
	}
	newFiles, err := trees.files(ctx, up.Source, up.To)
	if err != nil {
		return err
	}
	from := Version{Source: up.Source, Ref: up.Ref, Path: up.Path, Tree: up.From}
	store := ""
	if u.Store != "" && !cliAtWork() {
		if s := filepath.Join(u.Store, j.name); !samePlace(s, j.e.dir) {
			if ok, err := u.asBrought(ctx, s, from, trees, nil); err == nil && ok {
				store = s
			}
		}
	}
	if err := writeVersion(j.e.dir, oldFiles, newFiles, up, data, force, t.stepping); err != nil {
		if errors.Is(err, ErrEdited) { // nothing was written
			trees.drop(up.Write)
			j.s.Updating = nil
			r.Changed = append(r.Changed, j.name)
			return t.save()
		}
		return errors.Join(err, trees.put(up.Write, data))
	}
	trees.drop(up.Write)
	inStore := u.Store != "" && samePlace(filepath.Join(u.Store, j.name), j.e.dir)
	if store != "" && writeVersion(store, oldFiles, newFiles, up, data, false, nil) == nil {
		inStore = true
	}
	if inStore && u.Lock != "" {
		_ = setCLILock(u.Lock, j.name, up.To, t.Reader.Now()) // the CLI's to mend, if it cannot be written now
	}
	rec := Version{Source: up.Source, Ref: up.Ref, Path: up.Path, Tree: up.To}
	j.s.Updating, j.s.Brought = nil, &rec
	r.Brought = append(r.Brought, j.name)
	r.Records[j.name] = rec
	return t.save()
}

// follow brings, on the machine that has the CLI's lock, the CLI's copy and lock
// to a version that another machine brought, once the turn has it here
// (D14g-6, 52, 9).
func (u *Updater) follow(ctx context.Context, j *judged, v Version, trees *treeCache) {
	if u.Lock == "" || v.Sum == "" || v.Sum != j.s.Agreed.Group || cliAtWork() {
		return
	}
	lock, err := readCLILock(u.Lock)
	if err != nil {
		return
	}
	e, ok := lock[j.name]
	if !ok || e.SkillFolderHash == v.Tree || !validHash(e.SkillFolderHash) || e.Source != v.Source {
		return
	}
	from := Version{Source: v.Source, Ref: v.Ref, Path: v.Path, Tree: e.SkillFolderHash}
	store := filepath.Join(u.Store, j.name)
	if u.Store != "" && !samePlace(store, j.e.dir) && fileThere(store) {
		if ok, err := u.asBrought(ctx, store, from, trees, nil); err != nil || !ok {
			return // the store's copy is somebody's: the CLI's to bring
		}
		up := &Updating{From: from.Tree, To: v.Tree, Path: v.Path, Source: v.Source}
		oldFiles, err1 := trees.files(ctx, v.Source, from.Tree)
		newFiles, err2 := trees.files(ctx, v.Source, v.Tree)
		if err1 != nil || err2 != nil {
			return
		}
		data := map[string][]byte{}
		for _, f := range newFiles {
			if rules.Path(f.Path) != workspace.Kept {
				continue
			}
			b, err := atomicfile.ReadFileLimit(filepath.Join(j.e.dir, filepath.FromSlash(f.Path)), github.MaxFile)
			if err != nil || blobOf(b) != f.Blob && blobOf(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))) != f.Blob {
				return
			}
			data[f.Path] = b
			if old, ok := filesByPath(oldFiles)[f.Path]; !ok || old.Blob != f.Blob {
				up.Write = append(up.Write, f)
			}
		}
		if writeVersion(store, oldFiles, newFiles, up, data, false, nil) != nil {
			return
		}
	}
	if u.Store == "" || samePlace(store, j.e.dir) || fileThere(store) {
		_ = setCLILock(u.Lock, j.name, v.Tree, time.Now())
	}
}

func filesByPath(files []UFile) map[string]UFile {
	out := make(map[string]UFile, len(files))
	for _, f := range files {
		out[f.Path] = f
	}
	return out
}

func fileThere(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// writeVersion writes in dir the files of up that are not as the new version
// has them, each only if it is as the old version had it or is not there; then
// takes away what the old version had and the new has not, if it is as it was.
// Every path is asked first, so that a file that is neither stops it before
// anything is written (ErrEdited); with force, such a file is written over. A
// file or a folder of the old version that is in the way of the new goes first.
func writeVersion(dir string, oldFiles, newFiles []UFile, up *Updating, data map[string][]byte, force bool, step func()) error {
	oldBy, newBy := filesByPath(oldFiles), filesByPath(newFiles)
	asOld := func(p string) (there, as bool) {
		raw, lf, ok := blobsAt(dir, p)
		old, had := oldBy[p]
		return ok, ok && had && (raw == old.Blob || lf == old.Blob)
	}
	var writes, removes []UFile
	for _, f := range up.Write {
		raw, lf, there := blobsAt(dir, f.Path)
		if there && (raw == f.Blob || lf == f.Blob) {
			continue
		}
		if _, as := asOld(f.Path); there && !as && !force {
			return inFile{f.Path, ErrEdited}
		}
		if isReadOnly(dir, f.Path) {
			return inFile{f.Path, ErrReadOnly}
		}
		writes = append(writes, f)
	}
	for _, f := range oldFiles {
		if _, keep := newBy[f.Path]; keep || rules.Path(f.Path) != workspace.Kept {
			continue
		}
		if _, as := asOld(f.Path); as {
			removes = append(removes, f)
		}
	}
	// What is in the way: a file where a folder of the new version is to be,
	// and the files of a folder where a file of it is to be. Each must be of the
	// old version, and is taken away first.
	var first []UFile
	for _, f := range writes {
		for d := path.Dir(f.Path); d != "."; d = path.Dir(d) {
			if info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(d))); err == nil && !info.IsDir() {
				if _, as := asOld(d); !as && !force {
					return inFile{d, ErrEdited}
				}
				first = append(first, UFile{Path: d})
			}
		}
		if info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(f.Path))); err == nil && info.IsDir() {
			err := filepath.WalkDir(filepath.Join(dir, filepath.FromSlash(f.Path)), func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				rel, _ := filepath.Rel(dir, p)
				rel = filepath.ToSlash(rel)
				if _, as := asOld(rel); !as && !force {
					return inFile{rel, ErrEdited}
				}
				first = append(first, UFile{Path: rel})
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	for _, f := range slices.Concat(first, removes) {
		if isReadOnly(dir, f.Path) {
			return inFile{f.Path, ErrReadOnly}
		}
	}
	slices.SortStableFunc(writes, func(a, b UFile) int { return order(isMain(a.Path)) - order(isMain(b.Path)) })
	w, err := writer(dir)
	if err != nil {
		return err
	}
	defer func() { _ = w.Close() }()
	hashAt := func(p string) (string, error) {
		now, err := atomicfile.ReadFileLimit(filepath.Join(dir, filepath.FromSlash(p)), github.MaxFile)
		if errors.Is(err, os.ErrNotExist) {
			return workspace.Absent, nil
		}
		if err != nil {
			return "", inFile{p, err}
		}
		sum := sha256.Sum256(now)
		return hex.EncodeToString(sum[:]), nil
	}
	remove := func(f UFile) error {
		if info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(f.Path))); err != nil || info.IsDir() {
			return nil //nolint:nilerr // gone already, or a folder of the new version now
		}
		at, err := hashAt(f.Path)
		if err != nil || at == workspace.Absent {
			return err
		}
		if step != nil {
			step()
		}
		if err := w.Remove(f.Path, at); err != nil {
			return inFile{f.Path, err}
		}
		return nil
	}
	for _, f := range first {
		if err := remove(f); err != nil {
			return err
		}
	}
	for _, f := range writes {
		if info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(f.Path))); err == nil && info.IsDir() {
			_ = os.RemoveAll(filepath.Join(dir, filepath.FromSlash(f.Path))) // emptied above: folders alone
		}
		at, err := hashAt(f.Path)
		if err != nil {
			return err
		}
		if step != nil {
			step()
		}
		if _, err := w.Write(workspace.Put{Path: f.Path, Data: bytes.NewReader(data[f.Path]), Expect: at}); err != nil {
			return inFile{f.Path, err}
		}
	}
	for _, f := range removes {
		if err := remove(f); err != nil {
			return err
		}
	}
	return nil
}

// samePlace tells whether two paths are one folder.
func samePlace(a, b string) bool {
	ra, err1 := claudestate.RealPath(a) // a junction too, which EvalSymlinks does not follow
	rb, err2 := claudestate.RealPath(b)
	return err1 == nil && err2 == nil && strings.EqualFold(filepath.Clean(ra), filepath.Clean(rb))
}

// treeCache keeps the files of each tree of an author's, by its hash, and the
// folders of each commit, for good: neither ever changes. What is not in it is
// asked of GitHub, when it may be asked. Beside them it keeps the contents that
// came of a version whose others did not, until they do.
type treeCache struct {
	dir  string
	gh   *github.Client
	st   *updateState
	now  func() time.Time
	word bool
}

// came is the folder of the contents that are kept, and nothing else is in it.
func (c *treeCache) came() string { return filepath.Join(filepath.Dir(c.dir), "came") }

// content is the file that keeps what came of f, whose hash is valid.
func (c *treeCache) content(f UFile) string { return filepath.Join(c.came(), f.Blob) }

// get returns what is kept of f.
func (c *treeCache) get(f UFile) ([]byte, bool) {
	if !validHash(f.Blob) {
		return nil, false
	}
	data, err := atomicfile.ReadFileLimit(c.content(f), github.MaxFile)
	return data, err == nil && blobOf(data) == f.Blob
}

// put keeps the contents data of files, by their paths.
func (c *treeCache) put(files []UFile, data map[string][]byte) error {
	for _, f := range files {
		b, came := data[f.Path]
		if _, had := c.get(f); !came || had || !validHash(f.Blob) {
			continue
		}
		if err := os.MkdirAll(c.came(), 0o700); err != nil {
			return fmt.Errorf("skills: %w", err)
		}
		if err := atomicfile.Replace(c.content(f), b); err != nil {
			return fmt.Errorf("skills: %w", err)
		}
	}
	return nil
}

// drop takes away what is kept of files.
func (c *treeCache) drop(files []UFile) {
	for _, f := range files {
		if validHash(f.Blob) {
			_ = os.Remove(c.content(f))
		}
	}
}

// dropOld takes away the contents of versions that never came whole.
func (c *treeCache) dropOld() {
	entries, err := os.ReadDir(c.came())
	if err != nil {
		return
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) >= lookAgain {
			_ = os.Remove(filepath.Join(c.came(), e.Name()))
		}
	}
}

// truncatedMark is the key of a commit's folders that says that its tree did
// not come whole, so a folder not in it is to be asked for alone.
const truncatedMark = "\x00truncated"

// files returns the files of the tree hash of repo, below it, that the CLI
// copies.
func (c *treeCache) files(ctx context.Context, repo, hash string) ([]UFile, error) {
	if !validHash(hash) {
		return nil, fmt.Errorf("%w: %q is no tree", github.ErrAnswer, hash)
	}
	var out []UFile
	if c.read(hash+".files", &out) {
		return out, nil
	}
	err := c.ask(ctx, repo+"\n"+hash, func() error {
		t, err := c.gh.TreeOf(ctx, repo, hash, "")
		if err != nil {
			return err
		}
		if t.Truncated {
			return fmt.Errorf("%w: a tree of %s does not come whole", github.ErrAnswer, SaidName(path.Base(repo)))
		}
		out = filesBelow(t.Entries, "")
		return c.write(hash+".files", out)
	})
	return out, err
}

// filesBelow are the files of entries below the folder dir, "" for all, that
// the CLI copies.
func filesBelow(entries []github.Entry, dir string) []UFile {
	out := []UFile{}
	for _, e := range entries {
		p := e.Path
		if dir != "" {
			var below bool
			if p, below = strings.CutPrefix(p, dir+"/"); !below {
				continue
			}
		}
		if e.Type != "tree" && copied(p) {
			out = append(out, UFile{Path: p, Blob: e.SHA, Mode: e.Mode, Size: e.Size})
		}
	}
	return out
}

// head returns the commit that repo has now at ref.
func (c *treeCache) head(ctx context.Context, repo, ref string) (commit string, err error) {
	err = c.ask(ctx, repo+"\nref "+ref, func() (err error) {
		commit, err = c.gh.Commit(ctx, repo, ref)
		return err
	})
	return commit, err
}

// commit returns the hash of each folder of commit in repo, by its path, ""
// for the root, and notes the files below each of paths: one answer has those
// of all the skills.
func (c *treeCache) commit(ctx context.Context, repo, commit string, paths []string) (map[string]string, error) {
	out := map[string]string{}
	if c.read(commit+".folders", &out) {
		return out, nil
	}
	out = map[string]string{}
	err := c.ask(ctx, repo+"\n"+commit, func() error {
		t, err := c.gh.TreeOf(ctx, repo, commit, "")
		if err != nil {
			return err
		}
		out[""] = t.SHA
		for _, e := range t.Entries {
			if e.Type == "tree" {
				out[e.Path] = e.SHA
			}
		}
		if t.Truncated {
			out[truncatedMark] = "1"
			paths = nil
		}
		for _, p := range paths {
			var had []UFile
			if hash := out[p]; validHash(hash) && !c.read(hash+".files", &had) {
				if err := c.write(hash+".files", filesBelow(t.Entries, p)); err != nil {
					return err
				}
			}
		}
		return c.write(commit+".folders", out)
	})
	return out, err
}

// folder returns the hash of the folder p of commit in repo, of which folders
// are the ones known; one asked for alone is known from then on.
func (c *treeCache) folder(ctx context.Context, repo, commit, p string, folders map[string]string) (string, error) {
	tree, known := folders[p]
	if !known && folders[truncatedMark] != "" {
		err := c.ask(ctx, repo+"\n"+commit+":"+p, func() error {
			t, err := c.gh.TreeOf(ctx, repo, commit, p)
			if err != nil && !errors.Is(err, github.ErrGone) {
				return err
			}
			if tree = t.SHA; tree != "" && !t.Truncated {
				if err := c.write(tree+".files", filesBelow(t.Entries, "")); err != nil {
					return err
				}
			}
			folders[p] = tree // "" for gone
			return c.write(commit+".folders", folders)
		})
		if err != nil {
			return "", err
		}
	}
	if tree == "" {
		return "", github.ErrGone
	}
	return tree, nil
}

const (
	// retryAfter is how long GitHub is left alone once it did not answer, and
	// what it answered badly is not asked again; twice as long each time.
	retryAfter = 30 * time.Minute
	// soon is how long an update that could not end is tried in each cycle.
	soon = time.Hour
)

// putOff is something not to be asked of GitHub until a time, and why.
type putOff struct {
	Until time.Time     `json:"until"`
	Wait  time.Duration `json:"wait,omitempty"`
	Kind  string        `json:"kind,omitempty"`
	Why   string        `json:"why"`
}

// on tells whether it is put off now: never for longer than a day, whatever
// this machine's clock said then.
func (p putOff) on(now time.Time) bool {
	d := p.Until.Sub(now)
	return d > 0 && d <= checkEvery
}

// putOffError is what was found when it was asked.
type putOffError struct{ putOff }

func (e putOffError) Error() string { return "skills: put off: " + e.Why }
func (e putOffError) Unwrap() error { return offKinds[e.Kind] }

var offKinds = map[string]error{"moved": github.ErrMoved, "gone": github.ErrGone, "limited": github.ErrLimited, "silent": github.ErrUnreachable, "answer": github.ErrAnswer}

func newPutOff(now time.Time, wait time.Duration, err error) putOff {
	p := putOff{Until: now.Add(wait), Wait: wait, Why: why(err)}
	for kind, is := range offKinds {
		if errors.Is(err, is) {
			p.Kind = kind
		}
	}
	return p
}

// let tells whether what follows is at the owner's word, which neither a pause
// nor what was put off keeps from being asked.
func (c *treeCache) let(word bool) {
	c.word, c.gh.Patience = word, 0
	if word {
		c.gh.Patience = 2
	}
	for _, h := range []github.Host{github.API, github.Raw} {
		var held error
		if p := c.st.Pause[h]; !word && p.on(c.now()) {
			held = putOffError{p}
		}
		c.gh.Hold(h, held)
	}
}

// ask does f, which asks GitHub for what key names, unless that is put off; and
// puts it off if it fails for what was asked, and not for the moment. One that
// a whole cycle's time did not suffice for is put off too: the others go first.
func (c *treeCache) ask(ctx context.Context, key string, f func() error) error {
	off := c.st.Off[key]
	if !c.word && off.on(c.now()) {
		return putOffError{off}
	}
	if err := ctx.Err(); err != nil {
		return err // nothing is learnt of it
	}
	before := c.gh.Asked()
	err := f()
	wait := 2 * off.Wait
	if c.word {
		wait = off.Wait // the owner may ask as often as they like
	}
	switch {
	case err == nil:
		delete(c.st.Off, key)
	case c.gh.Asked() == before, errors.Is(ctx.Err(), context.Canceled), ctx.Err() != nil && before > 0, errors.Is(err, github.ErrLimited), errors.Is(err, errPartly), github.NoConnection(err):
	case errors.Is(err, github.ErrMoved), errors.Is(err, github.ErrGone):
		c.st.Off[key] = newPutOff(c.now(), checkEvery, err)
	default:
		// More than the pause that a silence brings: whatever else there is to
		// ask goes first then.
		c.st.Off[key] = newPutOff(c.now(), min(max(wait, retryAfter+retryAfter/3), checkEvery), err)
	}
	return err
}

// pause notes until when each host is left alone, as this run found it; one that
// answered is not.
func (c *treeCache) pause() {
	for _, h := range []github.Host{github.API, github.Raw} {
		wait, err := c.gh.Refused(h)
		switch {
		case err != nil && wait < 0:
			c.st.Pause[h] = newPutOff(c.now(), retryAfter, err)
		case err != nil:
			c.st.Pause[h] = newPutOff(c.now(), wait, err)
		case c.gh.AskedOf(h) > 0 || !c.st.Pause[h].on(c.now()):
			delete(c.st.Pause, h)
		}
	}
}

func (c *treeCache) read(name string, v any) bool {
	data, err := atomicfile.ReadFileLimit(filepath.Join(c.dir, name+".json"), 64<<20)
	return err == nil && json.Unmarshal(data, v) == nil
}

func (c *treeCache) write(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	if err := atomicfile.Replace(filepath.Join(c.dir, name+".json"), data); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	return nil
}

// forget takes away what was kept of a commit that is not the newest.
func (c *treeCache) forget(commit string) {
	if validHash(commit) {
		_ = os.Remove(filepath.Join(c.dir, commit+".folders.json"))
	}
}

func validHash(h string) bool {
	if len(h) != 40 {
		return false
	}
	_, err := hex.DecodeString(h)
	return err == nil
}

func repoOK(repo string) bool {
	owner, name, ok := strings.Cut(repo, "/")
	return ok && owner != "" && name != "" && !strings.Contains(name, "/") && !strings.Contains(repo, "..")
}

func (u *Updater) loadState() *updateState {
	st := &updateState{}
	if data, err := atomicfile.ReadFileLimit(u.State, 16<<20); err == nil {
		_ = json.Unmarshal(data, st) // begun again, at the worst: it costs some requests
	}
	if st.Repos == nil {
		st.Repos = map[string]repoSeen{}
	}
	if st.Seen == nil {
		st.Seen = map[string]seenTree{}
	}
	if st.Lock == nil {
		st.Lock = map[string]string{}
	}
	if st.Pause == nil {
		st.Pause = map[github.Host]putOff{}
	}
	if st.Off == nil {
		st.Off = map[string]putOff{}
	}
	return st
}

func (u *Updater) saveState(st *updateState, now time.Time) error {
	maps.DeleteFunc(st.Off, func(_ string, p putOff) bool { return !p.on(now) && !p.on(now.Add(-checkEvery)) })
	data, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(u.State), 0o700); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	if err := atomicfile.Replace(u.State, data); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	return nil
}
