package repos

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The tests of what the second round of the independent review of 16a found
// (research 87, R1 to R7, N10, N15).

// R1: below a repository gone here nothing comes, nor is its folder made
// again: a choice of its own.
func TestR1NothingBelowWhatIsGone(t *testing.T) {
	root := t.TempDir()
	st := State{Gone: []Gone{{Path: "work/outer", URL: "https://github.com/example-org/outer", At: 1}}}
	st.Approve("example-org", "lab-reader", 1)
	rec := Record{Machine: machineA, At: 1, Repos: []Repo{
		{Path: "work/outer", URL: "https://github.com/example-org/outer", By: ByOwner},
		{Path: "work/outer/new-inner", URL: "https://github.com/example-org/new-inner", By: ByOwner},
	}}
	got := map[string]Kind{}
	for _, ch := range (Chooser{Looker: Looker{Root: root}, State: st, Now: time.Now()}).Choose(context.Background(), []Record{rec}) {
		got[ch.Repo.Path] = ch.Kind
	}
	if got["work/outer"] != GoneHere || got["work/outer/new-inner"] != BelowGone {
		t.Errorf("chosen: %v", got)
	}
	if _, err := os.Lstat(filepath.Join(root, "work", "outer")); !os.IsNotExist(err) {
		t.Errorf("the folder gone was made again: %v", err)
	}
}

// R2 and R4: no clone has, nor is below, a name that begins with a dot but
// .github, another system's folder, or the workspace's own names.
func TestR2NoDotNamesButGitHubs(t *testing.T) {
	root := t.TempDir()
	l := Looker{Root: root}
	want := Remote{Owner: "example-org", Name: "x"}
	for _, p := range []string{".cargo", "x/.mvn", ".config/nvim", "x/.sl", "x/.helix", "x/.kiro", "x/_darcs", "x/.pijul",
		".rukiignore", "x/.RukiIgnore", ".ruki-root", "x/.ruki-root/y"} {
		if seen := l.Look(context.Background(), p, want); seen.Here != Fenced {
			t.Errorf("%s is %+v, not fenced", p, seen)
		}
	}
	for _, p := range []string{".github", "work/.github", "work/x"} {
		if seen := l.Look(context.Background(), p, want); seen.Here != Free {
			t.Errorf("%s is %+v, not free", p, seen)
		}
	}
}

// R3: what is gone is bounded in the record, the latest kept, and nothing
// put back from the record undoes the bound.
func TestR3TheBoundOfWhatIsGone(t *testing.T) {
	m := Machine{ID: machineB, Root: t.TempDir(), Dir: t.TempDir(), ConfigRoot: t.TempDir()}
	var st State
	for i := range maxGone + 1 {
		st.Gone = append(st.Gone, Gone{Path: "g/" + itoa(i), URL: "https://github.com/o/r", At: int64(i + 1)})
	}
	data, err := st.Record(m.ID, 1).Encode()
	if err != nil {
		t.Fatalf("a record of %d gone does not encode: %v", maxGone+1, err)
	}
	rec, err := DecodeRecord(m.ID, data)
	if err != nil || len(rec.Gone) != maxGone || rec.Gone[0].Path == "g/0" {
		t.Fatalf("%d gone, first %q, %v", len(rec.Gone), rec.Gone[0].Path, err)
	}
	// The record in the root holds the oldest too: put back, it is bounded
	// again, the oldest dropped.
	full := filepath.Join(m.ConfigRoot, filepath.FromSlash(RecordFile(m.ID)))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	old := Record{Machine: m.ID, At: 1, Gone: []Gone{{Path: "g/oldest", URL: "https://github.com/o/r", At: 0 + 1}}}
	oldData, err := old.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, oldData, 0o600); err != nil {
		t.Fatal(err)
	}
	st.trimGone()
	s := &Session{M: m, State: st}
	s.keepTombstones()
	if len(s.State.Gone) != maxGone || s.State.goneHere("g/oldest") {
		t.Errorf("%d gone after the record's were put back, the oldest kept %v", len(s.State.Gone), s.State.goneHere("g/oldest"))
	}
	if _, err := s.State.Record(m.ID, 1).Encode(); err != nil {
		t.Error(err)
	}
}

// R5: a partial clone is not sized by what may fetch lazily, nor asked its
// status: it is kept, and what is not known said.
func TestR5APartialCloneFetchesNothing(t *testing.T) {
	root := t.TempDir()
	dir := repoAt(t, root, "partial")
	plainGit(t, dir, "remote", "add", "origin", "https://github.com/example-org/partial")
	plainGit(t, dir, "config", "remote.origin.promisor", "true")
	plainGit(t, dir, "config", "extensions.partialClone", "origin")
	found, err := Scanner{Root: root, Git: scanGit(t)}.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Repos) != 1 || found.Repos[0].Tree != 0 || found.Repos[0].URL == "" {
		t.Fatalf("found %+v", found.Repos)
	}
	said := strings.Join(found.Problems, "\n")
	for _, want := range []string{"partial: the size of what it checks out is not known", "partial: whether its files changed is not known"} {
		if !strings.Contains(said, want) {
			t.Errorf("not said: %q in %v", want, found.Problems)
		}
	}
}

// R7: an inner repository waiting inside one of an owner said never to is
// said so, not left waiting unsaid.
func TestR7AnInnerHeldByANever(t *testing.T) {
	root := t.TempDir()
	st := State{}
	st.Decline("client-org", 1)
	st.Approve("example-org", "lab-reader", 1)
	rec := Record{Machine: machineA, At: 1, Repos: []Repo{
		{Path: "work/outer", URL: "https://github.com/client-org/outer", By: ByOwner},
		{Path: "work/outer/inner", URL: "https://github.com/example-org/inner", By: ByOwner},
	}}
	choices := (Chooser{Looker: Looker{Root: root}, State: st, Now: time.Now()}).Choose(context.Background(), []Record{rec})
	s := summarize(choices, nil, 1)
	if s.OuterHeld != 1 || s.Declined != 1 {
		t.Errorf("summary %+v, choices %+v", s, choices)
	}
}

// N10: a free space that cannot be read is said so, with no amount to free
// made up.
func TestN10AnUnreadDiskIsSaidSo(t *testing.T) {
	c := Cloner{Looker: Looker{Root: t.TempDir()}, Floor: 1 << 30, Free: func(string) (uint64, error) { return 0, errors.New("no disk") }}
	out, held := c.floor(1<<20, "the floor")
	if !held || out.Short != 0 || !strings.Contains(out.Why, "could not be read") {
		t.Errorf("%+v %v", out, held)
	}
}

// N15: a clone stopped anywhere is stopped, never a failure remembered.
func TestN15StoppedAnywhereIsStopped(t *testing.T) {
	m := Machine{ID: machineB, Root: t.TempDir(), Dir: t.TempDir(), ConfigRoot: t.TempDir(), Git: Git{Program: "no-git-here"}}
	write(t, m.Root, map[string]string{"tool/x": "a file in the way"})
	s := open(t, m)
	ctx, stop := context.WithCancel(context.Background())
	stop()
	out := s.Clone(ctx, choiceOf("example-org", "tool", "tool"), true, time.Minute)
	if out.Failure != FailStopped || len(s.State.Tries) != 0 {
		t.Errorf("%+v, tries %+v", out, s.State.Tries)
	}
	if _, err := os.Stat(filepath.Join(m.Root, "tool", "x")); err != nil {
		t.Error(err)
	}
}
