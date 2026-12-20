package join

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/link"
)

var ctx = context.Background()

// place is a store, and a profile with a folder of its own.
type place struct {
	t *testing.T
	j Joiner
	f Folder
}

func newPlace(t *testing.T, name string) place {
	t.Helper()
	base := t.TempDir()
	p := place{t, Joiner{
		Dir: filepath.Join(base, "ruki"), None: func() bool { return true },
		Talks: func(s string) bool { return s != "idle" },
		Now:   func() time.Time { return time.Date(2026, 12, 20, 1, 2, 3, 0, time.UTC) },
	}, Folder{Profile: "work", Name: name, Path: filepath.Join(base, ".claude-work", name), Store: filepath.Join(base, "shared", name)}}
	p.write(p.f.Store, map[string]string{"both/a@v1": "one", "both/a@v2": "the store's", "theirs/x@v1": "x"})
	p.write(p.f.Path, map[string]string{"both/a@v1": "one", "both/a@v2": "the profile's", "both/a@v3": "three", "mine/b@v1": "b", "mine/in/c@v1": "c", "idle/d@v1": "d"})
	return p
}

func (p place) write(dir string, files map[string]string) {
	p.t.Helper()
	for name, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			p.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			p.t.Fatal(err)
		}
	}
}

// tree is what is below dir, a link to a folder entered as Claude Code does.
func (p place) tree(dir string) map[string]string {
	p.t.Helper()
	out := map[string]string{}
	if to, is := link.Read(dir); is {
		dir = to
	}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		rel, _ := filepath.Rel(dir, path)
		out[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		p.t.Fatal(err)
	}
	return out
}

var (
	mine   = map[string]string{"both/a@v1": "one", "both/a@v2": "the profile's", "both/a@v3": "three", "mine/b@v1": "b", "mine/in/c@v1": "c", "idle/d@v1": "d"}
	joined = map[string]string{"both/a@v1": "one", "both/a@v2": "the store's", "both/a@v3": "three", "theirs/x@v1": "x", "mine/b@v1": "b", "mine/in/c@v1": "c"}
)

// isJoined tells that the folder is one with the store, and that the profile's own
// is aside whole, with nothing under way.
func (p place) isJoined(more map[string]string) {
	p.t.Helper()
	want := maps.Clone(joined)
	maps.Copy(want, more)
	if _, is := link.Read(p.f.Path); !is || !maps.Equal(p.tree(p.f.Path), want) || !maps.Equal(p.tree(p.f.Store), want) {
		p.t.Errorf("a link %v, with %v", is, p.tree(p.f.Path))
	}
	done, err := p.j.Done()
	if err != nil || len(done) != 1 || len(done[0].Aside) == 0 || !maps.Equal(p.tree(done[0].Aside[0]), mine) {
		p.t.Fatalf("what was the profile's: %+v, %v", done, err)
	}
	if m, err := p.j.pending(); m != nil || err != nil {
		p.t.Errorf("under way still: %+v, %v", m, err)
	}
}

func TestAFolderIsJoined(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "file-history")
	say := func(o Outcome) string { return fmt.Sprintf("met %d idle %d apart %v", o.Met, o.Idle, o.Apart) }
	before := p.tree(p.f.Store)
	would, err := p.j.Preview(ctx, []Folder{p.f})
	if err != nil || len(would) != 1 || would[0].Linked != 3 || say(would[0]) != "met 1 idle 1 apart map[both:1]" {
		t.Errorf("a preview: %+v, %v", would, err)
	}
	if _, is := link.Read(p.f.Path); is || !maps.Equal(p.tree(p.f.Store), before) {
		t.Error("a preview did something")
	}
	o, err := p.j.Join(ctx, p.f)
	if err != nil || o.Linked != 3 || say(o) != "met 1 idle 1 apart map[both:1]" || len(o.Aside) != 1 {
		t.Errorf("%+v, %v", o, err)
	}
	p.isJoined(nil)
	if filepath.Dir(o.Aside[0]) != filepath.Dir(p.f.Path) || !strings.HasSuffix(o.Aside[0], "file-history.apart-20261220T010203Z") {
		t.Errorf("it is at %s", o.Aside[0])
	}
	// The time of a file is what Claude Code clears it by: it is the same file.
	a, err1 := os.Stat(filepath.Join(o.Aside[0], "mine", "b@v1"))
	b, err2 := os.Stat(filepath.Join(p.f.Store, "mine", "b@v1"))
	if err1 != nil || err2 != nil || !os.SameFile(a, b) {
		t.Errorf("another file, %v, %v", err1, err2)
	}
	// Again it has nothing to do, and loses nothing of what it remembers.
	if o, err = p.j.Join(ctx, p.f); err != nil || o.Linked+o.Met+len(o.Aside) != 0 {
		t.Errorf("again: %+v, %v", o, err)
	}
	p.isJoined(nil)
}

// A folder whose first level is no session's is joined whole.
func TestAFolderOfNoSessions(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "shell-snapshots")
	p.write(p.f.Path, map[string]string{"snapshot-1.sh": "s", "both.sh": "mine"})
	p.write(p.f.Store, map[string]string{"both.sh": "theirs"})
	o, err := p.j.Join(ctx, p.f)
	if err != nil || o.Idle != 0 || o.Linked != 5 || o.Apart[""] != 1 || o.Apart["both"] != 1 {
		t.Errorf("%+v, %v", o, err)
	}
	if got := p.tree(p.f.Store); got["idle/d@v1"] != "d" || got["snapshot-1.sh"] != "s" || got["both.sh"] != "theirs" {
		t.Errorf("%v", got)
	}
}

// One that the profile lacks gets the link, whatever runs.
func TestAFolderThatIsNotThere(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "tasks")
	p.j.None = func() bool { return false }
	if err := os.RemoveAll(p.f.Path); err != nil {
		t.Fatal(err)
	}
	o, err := p.j.Join(ctx, p.f)
	if _, is := link.Read(p.f.Path); err != nil || !is || len(o.Aside) != 0 {
		t.Fatalf("%+v, %v; a link %v", o, err, is)
	}
	p.j.None = func() bool { return true }
	if _, err := p.j.Back(ctx, "work", "tasks"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p.f.Path); !errors.Is(err, os.ErrNotExist) || len(p.tree(p.f.Store)) == 0 {
		t.Errorf("put back: %v", err)
	}
}

// A stop at any step is taken up by the next run, which ends as one with none
// does; and so is the way back.
func TestAStopAnywhereIsTakenUp(t *testing.T) {
	t.Parallel()
	errStop := errors.New("stopped")
	stopAt := func(name string, n int) func(string) error {
		return func(step string) error {
			if step == name {
				if n--; n < 0 {
					return errStop
				}
			}
			return nil
		}
	}
	for _, at := range []string{"bring", "move", "moved", "link", "end"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			p := newPlace(t, "file-history")
			p.j.at = stopAt(at, 0)
			if _, err := p.j.Join(ctx, p.f); !errors.Is(err, errStop) {
				t.Fatalf("%v", err)
			}
			p.j.at = nil
			// A session wrote something more in what it found.
			more := map[string]string{"mine/late@v1": "late"}
			where := p.f.Path
			if _, err := os.Lstat(where); err != nil {
				m, err := p.j.pending()
				if err != nil || m == nil || len(m.Aside) != 1 {
					t.Fatalf("a folder that is gone and that nothing remembers: %+v, %v", m, err)
				}
				where = m.Aside[0]
			}
			whole := maps.Equal(p.tree(p.f.Store), joined) && at == "end"
			if !whole {
				p.write(where, more)
			}
			o, err := p.j.Resume(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if o == nil { // nothing was begun
				if _, err := p.j.Join(ctx, p.f); err != nil {
					t.Fatal(err)
				}
			}
			want := maps.Clone(joined)
			if !whole {
				maps.Copy(want, more)
			}
			done, err := p.j.Done()
			if err != nil || len(done) != 1 || len(done[0].Aside) != 1 || !maps.Equal(p.tree(p.f.Store), want) || !maps.Equal(p.tree(p.f.Path), want) {
				t.Errorf("%+v, %v: %v", done, err, p.tree(p.f.Store))
			}
			if m, err := p.j.pending(); m != nil || err != nil {
				t.Errorf("under way still: %+v, %v", m, err)
			}
		})
	}
	for _, at := range []string{"unlink", "put back", "end back"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			p := newPlace(t, "file-history")
			if _, err := p.j.Join(ctx, p.f); err != nil {
				t.Fatal(err)
			}
			p.j.at = stopAt(at, 0)
			if _, err := p.j.Back(ctx, "work", "file-history"); !errors.Is(err, errStop) {
				t.Fatalf("%v", err)
			}
			p.j.at = nil
			if _, err := p.j.Join(ctx, p.f); err == nil {
				t.Error("a joining began over a way back that was under way")
			}
			if _, err := p.j.Resume(ctx); err != nil {
				t.Fatal(err)
			}
			if _, is := link.Read(p.f.Path); is || !maps.Equal(p.tree(p.f.Path), mine) || !maps.Equal(p.tree(p.f.Store), joined) {
				t.Errorf("a link %v, with %v", is, p.tree(p.f.Path))
			}
			if done, err := p.j.Done(); err != nil || len(done) != 0 {
				t.Errorf("%+v, %v", done, err)
			}
		})
	}
}

// A session that makes the folder again before the link is there loses nothing:
// what it wrote is joined too, and its folder kept aside as the first.
func TestAFolderMadeAgainMeanwhile(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "file-history")
	times := 0
	p.j.at = func(step string) error {
		if step == "link" && times < 2 {
			times++
			p.write(p.f.Path, map[string]string{fmt.Sprintf("new/n@v%d", times): "new"})
		}
		return nil
	}
	o, err := p.j.Join(ctx, p.f)
	if err != nil || len(o.Aside) != 3 {
		t.Fatalf("%+v, %v", o, err)
	}
	p.isJoined(map[string]string{"new/n@v1": "new", "new/n@v2": "new"})
	p.j.at = nil
	if _, err := p.j.Back(ctx, "work", "file-history"); err != nil {
		t.Fatal(err)
	}
	want := maps.Clone(mine)
	maps.Copy(want, map[string]string{"new/n@v1": "new", "new/n@v2": "new"})
	if !maps.Equal(p.tree(p.f.Path), want) {
		t.Errorf("put back: %v", p.tree(p.f.Path))
	}
	// One that is made again each time is let be, and taken up later.
	p.j.at = func(step string) error {
		if step == "link" {
			p.write(p.f.Path, map[string]string{"always/a@v1": "a"})
		}
		return nil
	}
	if _, err := p.j.Join(ctx, p.f); !errors.Is(err, ErrUse) {
		t.Errorf("made again each time: %v", err)
	}
	p.j.at = nil
	if _, err := p.j.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if got := p.tree(p.f.Path); got["always/a@v1"] != "a" || got["mine/b@v1"] != "b" {
		t.Errorf("%v", got)
	}
}

// Nothing is moved while Claude Code runs, or begins to while the files are
// linked, nor with a file of the folder open; and nothing is left under way.
func TestNothingIsMovedInUse(t *testing.T) {
	t.Parallel()
	untouched := func(p place, what string) {
		t.Helper()
		if _, is := link.Read(p.f.Path); is || !maps.Equal(p.tree(p.f.Path), mine) {
			t.Errorf("%s: a link %v, with %v", what, is, p.tree(p.f.Path))
		}
		if m, err := p.j.pending(); m != nil || err != nil {
			t.Errorf("%s: under way %+v, %v", what, m, err)
		}
		if got := p.tree(p.f.Store); got["both/a@v2"] != "the store's" {
			t.Errorf("%s: the store was written over: %v", what, got)
		}
	}
	p := newPlace(t, "file-history")
	p.j.None = func() bool { return false }
	if _, err := p.j.Join(ctx, p.f); !errors.Is(err, ErrRunning) {
		t.Errorf("%v", err)
	}
	untouched(p, "it runs")
	asked := 0
	p.j.None = func() bool { asked++; return asked == 1 }
	if _, err := p.j.Join(ctx, p.f); !errors.Is(err, ErrRunning) || asked != 2 {
		t.Errorf("%v, asked %d", err, asked)
	}
	untouched(p, "it began meanwhile")
	if runtime.GOOS == "windows" {
		p.j.None = func() bool { return true }
		f, err := os.Open(filepath.Join(p.f.Path, "mine", "b@v1"))
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.j.Join(ctx, p.f)
		if cerr := f.Close(); cerr != nil || !errors.Is(err, ErrUse) {
			t.Errorf("with a file open: %v, %v", err, cerr)
		}
		untouched(p, "a file is open")
	}
	if _, err := p.j.Join(ctx, p.f); err != nil && runtime.GOOS == "windows" {
		t.Errorf("once it is free: %v", err)
	}
}

// What is no folder of the profile's own to join is refused as it is.
func TestWhatIsNotJoined(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "file-history")
	own := p.f
	own.Store = own.Path
	if _, err := p.j.Join(ctx, own); err == nil {
		t.Error("the store was joined with itself")
	}
	file := p.f
	file.Path = filepath.Join(p.f.Path, "mine", "b@v1")
	if _, err := p.j.Join(ctx, file); err == nil {
		t.Error("a file was joined")
	}
	elsewhere := p.f
	elsewhere.Path += "-link"
	other := filepath.Join(t.TempDir(), "other")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(elsewhere.Path, other); err != nil {
		t.Fatal(err)
	}
	if _, err := p.j.Join(ctx, elsewhere); err == nil {
		t.Error("a link elsewhere was joined")
	}
	if !maps.Equal(p.tree(p.f.Path), mine) {
		t.Errorf("%v", p.tree(p.f.Path))
	}
	if _, err := p.j.Back(ctx, "work", "file-history"); err == nil {
		t.Error("one never joined was put back")
	}
	// A mark that does not read stops everything: what was moved is not known.
	p.write(p.j.Dir, map[string]string{markFile: "{"})
	if _, err := p.j.Join(ctx, p.f); !errors.Is(err, ErrMark) {
		t.Errorf("%v", err)
	}
	if _, err := p.j.Resume(ctx); !errors.Is(err, ErrMark) {
		t.Errorf("%v", err)
	}
}

// Two profiles joined one after the other: what the first brought is the store's
// for the second, and each goes back as it was.
func TestTwoProfilesInOneStore(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "file-history")
	q := p
	q.f.Profile, q.f.Path = "work-2", filepath.Join(filepath.Dir(filepath.Dir(p.f.Path)), ".claude-work-2", "file-history")
	second := map[string]string{"mine/b@v1": "another b", "second/z@v1": "z"}
	q.write(q.f.Path, second)
	// A preview of both says what both do: what the first brings meets the second.
	would, err := p.j.Preview(ctx, []Folder{p.f, q.f})
	if err != nil || len(would) != 2 {
		t.Fatalf("%+v, %v", would, err)
	}
	first, err := p.j.Join(ctx, p.f)
	if err != nil {
		t.Fatal(err)
	}
	o, err := q.j.Join(ctx, q.f)
	if err != nil || o.Linked != 1 || o.Apart["mine"] != 1 {
		t.Errorf("%+v, %v", o, err)
	}
	for i, did := range []Outcome{first, o} {
		did.Aside = nil
		if fmt.Sprintf("%+v", would[i]) != fmt.Sprintf("%+v", did) {
			t.Errorf("a preview said %+v, and it did %+v", would[i], did)
		}
	}
	if got := q.tree(q.f.Path); got["mine/b@v1"] != "b" || got["second/z@v1"] != "z" {
		t.Errorf("%v", got)
	}
	done, err := p.j.Done()
	if err != nil || len(done) != 2 || !slices.ContainsFunc(done, func(d Joined) bool { return d.Profile == "work" }) {
		t.Errorf("%+v, %v", done, err)
	}
	if _, err := q.j.Back(ctx, "work-2", "file-history"); err != nil || !maps.Equal(q.tree(q.f.Path), second) {
		t.Errorf("%v: %v", err, q.tree(q.f.Path))
	}
}

// What a session writes while the files are linked, before the folder is moved, is
// in the store too.
func TestWhatIsWrittenWhileItIsJoined(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "file-history")
	p.j.at = func(step string) error {
		if step == "move" {
			p.write(p.f.Path, map[string]string{"mine/late@v1": "late"})
		}
		return nil
	}
	o, err := p.j.Join(ctx, p.f)
	if err != nil || o.Linked != 4 || o.Met != 1 {
		t.Errorf("%+v, %v", o, err)
	}
	if got := p.tree(p.f.Path); got["mine/late@v1"] != "late" {
		t.Errorf("%v", got)
	}
}

// A folder that is the profile's own again some day is joined again, and both
// that were moved are remembered, the first one first: it is what goes back. The
// way back waits as the joining does.
func TestAFolderJoinedTwice(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "file-history")
	if _, err := p.j.Join(ctx, p.f); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p.f.Path); err != nil {
		t.Fatal(err)
	}
	p.write(p.f.Path, map[string]string{"again/r@v1": "r"})
	p.j.Now = func() time.Time { return time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC) }
	if _, err := p.j.Join(ctx, p.f); err != nil {
		t.Fatal(err)
	}
	p.isJoined(map[string]string{"again/r@v1": "r"})
	done, err := p.j.Done()
	if err != nil || len(done[0].Aside) != 2 || !strings.Contains(done[0].Aside[1], "apart-2027") {
		t.Fatalf("%+v, %v", done, err)
	}
	p.j.None = func() bool { return false }
	if _, err := p.j.Back(ctx, "work", "file-history"); !errors.Is(err, ErrRunning) {
		t.Errorf("%v", err)
	}
	p.isJoined(map[string]string{"again/r@v1": "r"})
	p.j.None = func() bool { return true }
	if _, err := p.j.Back(ctx, "work", "file-history"); err != nil {
		t.Fatal(err)
	}
	if got := p.tree(p.f.Path); got["again/r@v1"] != "r" || got["both/a@v2"] != "the profile's" {
		t.Errorf("%v", got)
	}
}

// Two files of one name and one size are held against each other by what they
// have.
func TestFilesOfOneSize(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "file-history")
	p.write(p.f.Store, map[string]string{"sized/a@v1": "12345", "sized/b@v1": "same"})
	p.write(p.f.Path, map[string]string{"sized/a@v1": "54321", "sized/b@v1": "same"})
	o, err := p.j.Join(ctx, p.f)
	if err != nil || o.Apart["sized"] != 1 || o.Met != 2 {
		t.Errorf("%+v, %v", o, err)
	}
	if got := p.tree(o.Aside[0]); got["sized/a@v1"] != "54321" || p.tree(p.f.Path)["sized/a@v1"] != "12345" {
		t.Errorf("%v", got)
	}
}

// A folder whose name is a file's in the store, or a link's, stays aside with all
// that it has, and the rest is joined.
func TestAFolderWhereTheStoreHasNone(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "file-history")
	p.write(p.f.Store, map[string]string{"afile": "x"})
	p.write(p.f.Path, map[string]string{"afile/in/a@v1": "a", "alink/b@v1": "b"})
	other := filepath.Join(t.TempDir(), "other")
	p.write(other, map[string]string{"theirs": "t"})
	if err := link.Dir(filepath.Join(p.f.Store, "alink"), other); err != nil {
		t.Fatal(err)
	}
	o, err := p.j.Join(ctx, p.f)
	if err != nil || o.Apart["afile"] != 1 || o.Apart["alink"] != 1 || o.Linked != 3 {
		t.Fatalf("%+v, %v", o, err)
	}
	if got := p.tree(o.Aside[0]); got["afile/in/a@v1"] != "a" || got["alink/b@v1"] != "b" {
		t.Errorf("aside: %v", got)
	}
	if got := p.tree(other); len(got) != 1 {
		t.Errorf("the link was followed: %v", got)
	}
}

// With nothing aside to put back the link stays, and that is said.
func TestBackWithTheFolderAsideRemoved(t *testing.T) {
	p := newPlace(t, "file-history")
	o, err := p.j.Join(ctx, p.f)
	if err != nil {
		t.Fatal(err)
	}
	if done, err := p.j.Done(); err != nil || len(done) != 1 || !maps.Equal(done[0].Apart, map[string]int{"both": 1}) {
		t.Errorf("which have other content is not kept: %+v, %v", done, err)
	}
	if err := os.RemoveAll(o.Aside[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := p.j.Back(ctx, "work", "file-history"); !errors.Is(err, ErrGone) {
		t.Errorf("%v", err)
	}
	if _, is := link.Read(p.f.Path); !is || len(p.tree(p.f.Path)) == 0 {
		t.Error("the profile has no folder at all")
	}
	if under, err := p.j.Under(); under || err != nil {
		t.Errorf("under way: %v, %v", under, err)
	}
}

// A way back that was cut, and a session that made the folder again: what it has
// is brought, and nothing stays in the way of the others.
func TestBackWithTheFolderMadeAgain(t *testing.T) {
	p := newPlace(t, "file-history")
	if _, err := p.j.Join(ctx, p.f); err != nil {
		t.Fatal(err)
	}
	stopped := errors.New("stopped")
	p.j.at = func(step string) error {
		if step == "put back" {
			return stopped
		}
		return nil
	}
	if _, err := p.j.Back(ctx, "work", "file-history"); !errors.Is(err, stopped) {
		t.Fatal(err)
	}
	p.j.at = nil
	p.write(p.f.Path, map[string]string{"new/z@v1": "z", "both/a@v2": "another's"})
	runs := p.j
	runs.None = func() bool { return false }
	if _, err := runs.Resume(ctx); !errors.Is(err, ErrRunning) {
		t.Errorf("with Claude Code open: %v", err)
	}
	o, err := p.j.Resume(ctx)
	if err != nil || o == nil || !o.Back {
		t.Fatalf("%+v, %v", o, err)
	}
	if len(o.Aside) != 1 || p.tree(o.Aside[0])["both/a@v2"] != "another's" { // what is there alone
		t.Errorf("the one that the session made is not named: %v", o.Aside)
	}
	want := maps.Clone(mine)
	want["new/z@v1"] = "z"
	if got := p.tree(p.f.Path); !maps.Equal(got, want) {
		t.Errorf("%v", got)
	}
	if done, err := p.j.Done(); err != nil || len(done) != 0 {
		t.Errorf("%+v, %v", done, err)
	}
	if under, err := p.j.Under(); under || err != nil {
		t.Errorf("under way: %v, %v", under, err)
	}
}

// One that cannot be moved back leaves the link as it was, and nothing under way.
func TestBackInUse(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses to move a folder in use")
	}
	p := newPlace(t, "file-history")
	o, err := p.j.Join(ctx, p.f)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(o.Aside[0], "mine", "b@v1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.j.Back(ctx, "work", "file-history"); !errors.Is(err, ErrUse) {
		t.Errorf("%v", err)
	}
	p.isJoined(nil)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.j.Back(ctx, "work", "file-history"); err != nil || !maps.Equal(p.tree(p.f.Path), mine) {
		t.Errorf("%v: %v", err, p.tree(p.f.Path))
	}
}

// A run that another got ahead of never takes the link for the profile's folder.
func TestALinkIsNotMovedAside(t *testing.T) {
	p := newPlace(t, "file-history")
	other, did := p.j, false
	other.Now = func() time.Time { return time.Date(2026, 12, 20, 1, 2, 9, 0, time.UTC) }
	p.j.at = func(step string) error {
		if step == "move" && !did {
			did = true
			if _, err := other.Resume(ctx); err != nil {
				t.Errorf("the other: %v", err)
			}
		}
		return nil
	}
	o, err := p.j.Join(ctx, p.f)
	if !errors.Is(err, ErrUse) {
		t.Errorf("%+v, %v", o, err)
	}
	p.isJoined(nil)
	if found, err := filepath.Glob(p.f.Path + ".apart-*"); err != nil || len(found) != 1 {
		t.Errorf("%v, %v", found, err)
	}
}

// A link that its owner made again by hand, to another folder, is told before
// anything is begun: nothing else waits for it.
func TestBackOverALinkOfItsOwners(t *testing.T) {
	p := newPlace(t, "file-history")
	if _, err := p.j.Join(ctx, p.f); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p.f.Path); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(p.f.Path, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.j.Back(ctx, "work", "file-history"); err == nil || !strings.Contains(err.Error(), "leads elsewhere") {
		t.Errorf("%v", err)
	}
	if under, err := p.j.Under(); under || err != nil {
		t.Errorf("under way: %v, %v", under, err)
	}
}
