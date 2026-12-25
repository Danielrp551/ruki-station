// Package repos makes the repositories of one machine be there on the other
// (design 83, step 16a). The workspace group leaves every git repository's
// folder out, since git keeps it; so each machine says, in a record of its
// own, which repositories it has below the workspace root and where each
// comes from, and another machine clones the ones it lacks, into a folder
// that is free. Nothing is ever pushed, pulled, fetched, switched, stashed,
// committed, deleted or moved in a repository the owner works in.
package repos

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// RecordFormat is the format of a record this program writes and reads. A
// reader refuses one of a later format rather than misread it.
const RecordFormat = 1

// RecordFile is where a machine's record is, in the config group's root:
// beside its apply.json, in a root that is this program's own, so that it
// travels sealed and signed as every file there does, and a release that
// does not know it carries it as a plain file (84, B2).
func RecordFile(machine string) string { return "machines/" + machine + "/repos.json" }

// Bounds of a record, which comes from another machine (S4).
const (
	maxRecord  = 2 << 20
	maxRepos   = 5000
	maxGone    = 5000
	maxText    = 256
	maxSize    = 1 << 42
	maxCount   = 10_000_000
	machineLen = 32
)

// ErrRecord reports a record that does not read: it is taken whole or not at
// all.
var ErrRecord = errors.New("repos: the record does not read")

// ErrNewer reports a record of a later format than this program reads.
var ErrNewer = errors.New("repos: the record is of a newer format than this program reads: update it on this machine")

// Record is what one machine says of the repositories below its workspace
// root (design 83, "What each machine keeps"). It holds nothing that changes
// at every commit but what is not pushed, as of its time.
type Record struct {
	Format int `json:"format"`
	// Machine is the machine whose record it is, as its id.
	Machine string `json:"machine"`
	// At is when it was made, in seconds since 1970.
	At int64 `json:"at"`
	// Repos are the repositories it has, sorted by path.
	Repos []Repo `json:"repos"`
	// Gone are those it had and has no more (84, B1): never cloned back.
	Gone []Gone `json:"gone"`
}

// Repo is one repository a machine has.
type Repo struct {
	// Path is below the root, with "/".
	Path string `json:"path"`
	// URL is its remote, https://github.com/<owner>/<repo>, the fetch URL of
	// origin or of its only remote; "" when it has none that is.
	URL string `json:"url,omitempty"`
	// Remote, when there is no URL, says why: none, or other (another host,
	// another scheme, several remotes and none of them origin).
	Remote string `json:"remote,omitempty"`
	// Git and Tree are the bytes of its .git and of what is checked out.
	Git  int64 `json:"git"`
	Tree int64 `json:"tree"`
	// By is who made it on this machine: the owner, or this program by
	// cloning it.
	By string `json:"by"`
	// NoPush tells that its remote's pushurl turns pushing off; Name and
	// Email are its own user.name and user.email (D16-8).
	NoPush bool   `json:"noPush,omitempty"`
	Name   string `json:"name,omitempty"`
	Email  string `json:"email,omitempty"`
	// LFS tells that some of its files are kept by Git LFS, which a clone
	// leaves as pointers.
	LFS bool `json:"lfs,omitempty"`
	// Commits are those on a local branch that no remote-tracking ref holds,
	// agents' branches left out; Stashes, its stashes; Changed, tracked files
	// changed: what is not pushed as of the record's time (D16-5).
	Commits int  `json:"commits,omitempty"`
	Stashes int  `json:"stashes,omitempty"`
	Changed bool `json:"changed,omitempty"`
}

// The values of Repo.By and Repo.Remote.
const (
	ByOwner     = "owner"
	ByRuki      = "ruki"
	RemoteNone  = "none"
	RemoteOther = "other"
)

// Unpushed tells whether the repository had work that is on no remote.
func (r Repo) Unpushed() bool { return r.Commits > 0 || r.Stashes > 0 || r.Changed }

// Gone is a repository a machine had and has no more.
type Gone struct {
	Path string `json:"path"`
	URL  string `json:"url,omitempty"`
	// At is when it was found gone, in seconds since 1970.
	At int64 `json:"at"`
}

// Encode returns the record as it is written: its lists sorted, so that
// two records saying the same are the same bytes.
func (r Record) Encode() ([]byte, error) {
	r.Format = RecordFormat
	r.Repos = slices.Clone(r.Repos)
	r.Gone = slices.Clone(r.Gone)
	if r.Repos == nil {
		r.Repos = []Repo{}
	}
	if r.Gone == nil {
		r.Gone = []Gone{}
	}
	slices.SortFunc(r.Repos, func(a, b Repo) int { return strings.Compare(a.Path, b.Path) })
	slices.SortFunc(r.Gone, func(a, b Gone) int { return strings.Compare(a.Path, b.Path) })
	if err := r.check(); err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(r, "", " ")
	if err != nil {
		return nil, fmt.Errorf("repos: %w", err)
	}
	return append(data, '\n'), nil
}

// Same tells whether two records say the same but for when they were made.
func (r Record) Same(o Record) bool {
	r.At, o.At = 1, 1
	a, errA := r.Encode()
	b, errB := o.Encode()
	return errA == nil && errB == nil && bytes.Equal(a, b)
}

// DecodeRecord reads the record of machine, as it came: every field is taken
// as hostile (84, S4), and one that does not hold makes the whole of it
// unread.
func DecodeRecord(machine string, data []byte) (Record, error) {
	if len(data) > maxRecord {
		return Record{}, fmt.Errorf("%w: it is larger than %d bytes", ErrRecord, maxRecord)
	}
	var head struct {
		Format int `json:"format"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return Record{}, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	if head.Format > RecordFormat {
		return Record{}, ErrNewer
	}
	if head.Format != RecordFormat {
		return Record{}, fmt.Errorf("%w: its format is %d", ErrRecord, head.Format)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var r Record
	if err := dec.Decode(&r); err != nil {
		return Record{}, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	if dec.More() {
		return Record{}, fmt.Errorf("%w: something follows it", ErrRecord)
	}
	if r.Machine != machine {
		return Record{}, fmt.Errorf("%w: it names machine %q, and is in the place of %q", ErrRecord, r.Machine, machine)
	}
	if err := r.check(); err != nil {
		return Record{}, err
	}
	return r, nil
}

// check tells whether every field of r holds.
func (r Record) check() error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrRecord, fmt.Sprintf(format, args...))
	}
	switch {
	case !isMachine(r.Machine):
		return bad("its machine %q is not a machine's id", r.Machine)
	case r.At <= 0:
		return bad("it has no time")
	case len(r.Repos) > maxRepos:
		return bad("it names %d repositories, more than %d", len(r.Repos), maxRepos)
	case len(r.Gone) > maxGone:
		return bad("it names %d repositories gone, more than %d", len(r.Gone), maxGone)
	}
	paths := map[string]bool{}
	for _, e := range r.Repos {
		if err := checkPath(e.Path); err != nil {
			return bad("%v", err)
		}
		if paths[workspace.Fold(e.Path)] {
			return bad("it names %q twice", e.Path)
		}
		paths[workspace.Fold(e.Path)] = true
		switch {
		case e.URL != "" && e.Remote != "":
			return bad("%s has a URL and says it has none", e.Path)
		case e.URL == "" && e.Remote != RemoteNone && e.Remote != RemoteOther:
			return bad("%s has no URL and does not say why", e.Path)
		case e.By != ByOwner && e.By != ByRuki:
			return bad("%s says it was made by %q", e.Path, e.By)
		case e.Git < 0 || e.Git > maxSize || e.Tree < 0 || e.Tree > maxSize:
			return bad("%s has a size out of bounds", e.Path)
		case e.Commits < 0 || e.Commits > maxCount || e.Stashes < 0 || e.Stashes > maxCount:
			return bad("%s has a count out of bounds", e.Path)
		case !plainText(e.Name) || !plainText(e.Email):
			return bad("%s has a user name or e-mail that is not plain text", e.Path)
		}
		if e.URL != "" {
			if _, err := ParseURL(e.URL); err != nil {
				return bad("%s: %v", e.Path, err)
			}
		}
	}
	gone := map[string]bool{}
	for _, g := range r.Gone {
		if err := checkPath(g.Path); err != nil {
			return bad("%v", err)
		}
		if gone[workspace.Fold(g.Path)] {
			return bad("it names %q gone twice", g.Path)
		}
		gone[workspace.Fold(g.Path)] = true
		if g.At <= 0 {
			return bad("%s is gone with no time", g.Path)
		}
		if g.URL != "" {
			if _, err := ParseURL(g.URL); err != nil {
				return bad("%s: %v", g.Path, err)
			}
		}
	}
	return nil
}

// checkPath is the workspace's check of a path every machine can hold,
// below the root, and no control character of any range: a path is shown on
// a console (found by the independent review of 16a, A14).
func checkPath(p string) error {
	if err := workspace.CheckPath(p); err != nil {
		return err
	}
	if strings.IndexFunc(p, unicode.IsControl) >= 0 {
		return fmt.Errorf("%w: %q holds a control character", workspace.ErrPath, p)
	}
	// A clone is made beside its folder, under a name a little longer.
	if err := workspace.CheckPath(p + StagingSuffix); err != nil {
		return err
	}
	return nil
}

// plainText is a user name or an e-mail as git's configuration may hold one
// and a person may read: short, UTF-8, no control character.
func plainText(s string) bool {
	return len(s) <= maxText && utf8.ValidString(s) && strings.TrimSpace(s) == s &&
		strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }) < 0
}

// isMachine tells whether id is a machine's id: 32 lower hex digits.
func isMachine(id string) bool {
	if len(id) != machineLen {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
