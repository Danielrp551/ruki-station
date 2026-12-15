package skills

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// tree are files by their path, with what each holds.
type tree map[string]string

func (tr tree) in(t *testing.T, dir string) string {
	t.Helper()
	for p, s := range tr {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// treeOf is what dir holds, nothing followed; an empty folder ends in "/".
func treeOf(t *testing.T, dir string) tree {
	t.Helper()
	out := tree{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if des, _ := os.ReadDir(p); len(des) == 0 && rel != "." {
				out[rel+"/"] = ""
			}
			return nil
		}
		if !d.Type().IsRegular() {
			out[rel] = "a link"
			return nil
		}
		b, err := os.ReadFile(p)
		out[rel] = string(b)
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return out
}

func wantTree(t *testing.T, when, dir string, want tree) {
	t.Helper()
	if got := treeOf(t, dir); !maps.Equal(got, want) {
		t.Errorf("%s: %v, want %v", when, got, want)
	}
}

// realGit runs the machine's git, with nothing of the person's own set.
func realGit(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Stdin = strings.NewReader(string(stdin))
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out, exit.ExitCode(), nil
	}
	return out, 0, err
}

// later is a reader whose clock is past the minute in which a test's files
// are young.
func later() Reader {
	return Reader{Git: realGit, Now: func() time.Time { return time.Now().Add(time.Hour) }}
}

func read(t *testing.T, r Reader, dir string, known List) Here {
	t.Helper()
	h, err := r.Read(context.Background(), dir, false, workspace.Scan{}, known, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func opened(t *testing.T, files tree) *Zip {
	t.Helper()
	z, err := OpenZip(put(t, packed(t, listOf(t, files), files)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = z.Close() })
	return z
}

func TestWhatOfASkillTravels(t *testing.T) {
	t.Parallel()
	dir := tree{
		"SKILL.md": "m", "references/secrets.md": "how to keep them", "scripts/a.py": "x",
		".env": "KEY=1", "key.pem": "x", "node_modules/a/b.js": "x", "scripts/__pycache__/a.pyc": "x", ".venv/pyvenv.cfg": "x",
		"guide.md": "use -----BEGIN PRIVATE KEY-----", "a.tmp": "x", "lib/.git/HEAD": "x", "lib/a.md": "x",
	}.in(t, t.TempDir())
	h := read(t, later(), dir, nil)
	if want := listOf(t, tree{"SKILL.md": "m", "references/secrets.md": "how to keep them", "scripts/a.py": "x"}); !slices.Equal(h.List, want) {
		t.Errorf("travels %v, want %v", h.List, want)
	}
	if got, want := slices.Sorted(maps.Keys(h.Stays)), []string{".env", ".venv", "a.tmp", "guide.md", "key.pem", "lib", "node_modules", "scripts/__pycache__"}; !slices.Equal(got, want) {
		t.Errorf("stays %v, want %v", got, want)
	}
	for p, why := range h.Stays {
		if why == "" {
			t.Errorf("%s stays for no reason", p)
		}
	}
	if h.Young {
		t.Error("an hour old, it is young")
	}
}

func TestASkillSomebodyIsWriting(t *testing.T) {
	t.Parallel()
	dir := tree{"SKILL.md": "m", "a/b/c": "x", "node_modules/x.js": "x"}.in(t, t.TempDir())
	old := time.Now().Add(-time.Hour)
	set := func(p string, at time.Time) {
		t.Helper()
		if err := os.Chtimes(filepath.Join(dir, filepath.FromSlash(p)), at, at); err != nil {
			t.Fatal(err)
		}
	}
	r := Reader{Git: realGit, Now: time.Now}
	all := []string{"SKILL.md", "a/b/c", "a/b", "a", "node_modules/x.js", "node_modules", "."}
	for _, p := range all {
		set(p, old)
	}
	if read(t, r, dir, nil).Young {
		t.Error("all of it old, it is young")
	}
	for _, p := range all {
		for name, at := range map[string]time.Time{"now": time.Now(), "in half a minute": time.Now().Add(30 * time.Second)} {
			set(p, at)
			if got, want := read(t, r, dir, nil).Young, !strings.HasPrefix(p, "node_modules"); got != want {
				t.Errorf("%s changed %s: young %v, want %v", p, name, got, want)
			}
		}
		set(p, time.Now().Add(24*time.Hour)) // another time zone's, or a clock that moved
		if read(t, r, dir, nil).Young {
			t.Errorf("%s of tomorrow makes it young", p)
		}
		set(p, old)
	}
}

func clone(t *testing.T, files tree) string {
	t.Helper()
	dir := files.in(t, t.TempDir())
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=x", "-c", "user.email=x@example.invalid", "commit", "-qm", "x"}} {
		if out, code, err := realGit(context.Background(), dir, nil, args...); err != nil || code != 0 {
			t.Skipf("git %v: %s %d %v", args, out, code, err)
		}
	}
	return dir
}

// Of a clone, what git tracks or would take travels, and what it ignores
// stays, whichever way it goes.
func TestAClone(t *testing.T) {
	t.Parallel()
	dir := clone(t, tree{"SKILL.md": "m", ".gitignore": "out/\n*.log\n", "año.md": "ñ", "gone.md": "x"})
	tree{"out/a.mp4": "render", "new.md": "n", "a.log": "x"}.in(t, dir)
	if err := os.Remove(filepath.Join(dir, "gone.md")); err != nil {
		t.Fatal(err)
	}
	r := later()
	h := read(t, r, dir, listOf(t, tree{"gone.md": "x", "out/a.mp4": "render"}))
	if want := listOf(t, tree{"SKILL.md": "m", ".gitignore": "out/\n*.log\n", "año.md": "ñ", "new.md": "n"}); !slices.Equal(h.List, want) {
		t.Errorf("travels %v, want %v", h.List, want)
	}
	if h.Stays["out/a.mp4"] == "" || h.Stays["a.log"] == "" || h.Stays[".git"] == "" || h.Stays["gone.md"] != "" {
		t.Errorf("stays %v", h.Stays)
	}
	l := listOf(t, tree{"SKILL.md": "2", "out/b.mp4": "theirs", "ñ.md": "x", ".git/hooks/post-checkout": "run", ".env": "K", "secrets.md": "text"})
	takes, not, err := r.Takes(context.Background(), dir, l)
	if err != nil {
		t.Fatal(err)
	}
	if want := listOf(t, tree{"SKILL.md": "2", "ñ.md": "x", "secrets.md": "text"}); !slices.Equal(takes, want) {
		t.Errorf("takes %v, want %v", takes, want)
	}
	if got := slices.Sorted(maps.Keys(not)); !slices.Equal(got, []string{".env", ".git/hooks/post-checkout", "out/b.mp4"}) {
		t.Errorf("does not take %v", not)
	}
	if takes, _, err := r.Takes(context.Background(), dir, listOf(t, tree{"SKILL.md": "2"})); err != nil || len(takes) != 1 {
		t.Errorf("with none ignored: %v, %v", takes, err)
	}
	// A plain folder has no git to obey, and one that is not there neither.
	plain := tree{"SKILL.md": "m", ".gitignore": "*.log\n", "a.log": "published"}.in(t, t.TempDir())
	if h := read(t, Reader{Now: time.Now}, plain, nil); len(h.List) != 3 {
		t.Errorf("a plain folder: %v", h.List)
	}
	if takes, _, err := (Reader{}).Takes(context.Background(), filepath.Join(plain, "none"), l); err != nil || len(takes) != 4 {
		t.Errorf("into a folder that is not there: %v, %v", takes, err)
	}
}

func TestACloneWaitsForGit(t *testing.T) {
	t.Parallel()
	dir := tree{"SKILL.md": "m", ".git": "gitdir: elsewhere"}.in(t, t.TempDir())
	l := listOf(t, tree{"SKILL.md": "m"})
	for name, git := range map[string]Git{
		"none":         nil,
		"not starting": func(context.Context, string, []byte, ...string) ([]byte, int, error) { return nil, 0, errors.New("no") },
		"failing":      func(context.Context, string, []byte, ...string) ([]byte, int, error) { return nil, 128, nil },
	} {
		r := Reader{Git: git, Now: time.Now}
		if _, err := r.Read(context.Background(), dir, false, workspace.Scan{}, nil, nil); !errors.Is(err, ErrGit) {
			t.Errorf("%s, read: %v", name, err)
		}
		if _, _, err := r.Takes(context.Background(), dir, l); !errors.Is(err, ErrGit) {
			t.Errorf("%s, takes: %v", name, err)
		}
	}
}

// What was agreed and is not there is told from what is there and is not read.
func TestWhatIsGoneIsToldFromWhatStays(t *testing.T) {
	t.Parallel()
	dir := tree{"SKILL.md": "m", "b": "-----BEGIN PRIVATE KEY-----"}.in(t, t.TempDir())
	h := read(t, later(), dir, listOf(t, tree{"SKILL.md": "m", "a": "1", "b": "2", "c/d": "3"}))
	gone := slices.Sorted(slices.Values(h.Scan.Gone))
	if !slices.Equal(gone, []string{"a", "c/d"}) || h.Stays["b"] == "" || h.Stays["a"] != "" {
		t.Errorf("gone %v, stays %v", gone, h.Stays)
	}
}

func TestASkillIsWrittenOverWhatWasAgreed(t *testing.T) {
	t.Parallel()
	agreed := tree{"SKILL.md": "1", "a": "a1", "old/b": "b", "same": "s", "x": "was a file", "y/z": "was in a folder", "held": "h1"}
	dir := maps.Clone(agreed).in(t, t.TempDir())
	tree{"held": "-----BEGIN PRIVATE KEY-----", "node_modules/a.js": "mine"}.in(t, dir)
	next := tree{"SKILL.md": "2", "a": "a2", "same": "s", "new/c": "c", "x/in": "i", "y": "now a file", "held": "h2"}
	z := opened(t, next)
	was := listOf(t, agreed)
	h := read(t, later(), dir, was)
	if _, err := (coming{z: z, takes: z.List, may: []List{was}}).write(dir, h); err != nil {
		t.Fatal(err)
	}
	want := maps.Clone(next)
	want["held"], want["node_modules/a.js"] = "-----BEGIN PRIVATE KEY-----", "mine"
	wantTree(t, "after", dir, want)
}

func TestASkillIsWrittenWhereThereWasNone(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "x")
	z := opened(t, tree{"SKILL.md": "1", "a/b": "b", "not": "n"})
	takes := slices.DeleteFunc(slices.Clone(z.List), func(f File) bool { return f.Path == "not" })
	if _, err := (coming{z: z, takes: takes}).write(dir, Here{}); err != nil {
		t.Fatal(err)
	}
	wantTree(t, "after", dir, tree{"SKILL.md": "1", "a/b": "b"})
}

// A file that somebody wrote stops all of it, before anything is written; the
// owner's word writes over it.
func TestNothingIsWrittenOverWhatSomebodyWrote(t *testing.T) {
	t.Parallel()
	was := tree{"SKILL.md": "1", "a": "a1", "z": "z1"}
	dir := tree{"SKILL.md": "1", "a": "a1", "z": "mine", "new": "also mine"}.in(t, t.TempDir())
	z := opened(t, tree{"SKILL.md": "2", "a": "a2", "z": "z2", "new": "theirs"})
	h := read(t, later(), dir, nil)
	c := coming{z: z, takes: z.List, may: []List{listOf(t, was)}}
	before := treeOf(t, dir)
	if _, err := c.write(dir, h); !errors.Is(err, ErrEdited) {
		t.Errorf("written: %v", err)
	}
	wantTree(t, "refused", dir, before)
	c.force = true
	if _, err := c.write(dir, h); err != nil {
		t.Fatal(err)
	}
	wantTree(t, "by a word", dir, tree{"SKILL.md": "2", "a": "a2", "z": "z2", "new": "theirs"})
}

// What was cut goes on: the files there are of what was agreed or of what was
// coming.
func TestAWriteThatWasCutGoesOn(t *testing.T) {
	t.Parallel()
	was := tree{"SKILL.md": "1", "a": "a1", "b": "b1", "old": "o"}
	mid := tree{"SKILL.md": "2", "a": "a2", "b": "b2"}
	last := tree{"SKILL.md": "3", "a": "a2", "b": "b3"}
	dir := tree{"SKILL.md": "1", "a": "a2", "b": "b1", "old": "o"}.in(t, t.TempDir()) // a came, the rest did not
	z := opened(t, last)
	c := coming{z: z, takes: z.List, may: []List{listOf(t, was), listOf(t, mid)}}
	if _, err := c.write(dir, read(t, later(), dir, nil)); err != nil {
		t.Fatal(err)
	}
	wantTree(t, "after", dir, last)
}

func TestSkillMDIsWrittenLast(t *testing.T) {
	t.Parallel()
	dir := tree{"SKILL.md": "1", "z": "z1"}.in(t, t.TempDir())
	z := opened(t, tree{"SKILL.md": "2", "a": "a2", "z": "z2"})
	h := read(t, later(), dir, nil)
	// z is another by the time it is written: the writer refuses it.
	tree{"z": "changed"}.in(t, dir)
	if _, err := (coming{z: z, takes: z.List, may: []List{h.List}}).write(dir, h); err == nil {
		t.Fatal("written over a file that changed")
	}
	wantTree(t, "stopped", dir, tree{"SKILL.md": "1", "a": "a2", "z": "changed"})
}

func TestASkillIsTakenAway(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	files := tree{"x/SKILL.md": "m", "x/a/b": "b", "x/c": "mine", "x/node_modules/a.js": "x", "y/SKILL.md": "m", "y/a": "a"}
	files.in(t, folder)
	es, err := entries(folder)
	if err != nil {
		t.Fatal(err)
	}
	x, y := es["X"], es["Y"]
	agreed := listOf(t, tree{"SKILL.md": "m", "a/b": "b", "c": "what it was", "a": "a"})
	if err := takeAway(x, filepath.Join(folder, "x"), read(t, later(), x.dir, nil), nil, agreed); err != nil {
		t.Fatal(err)
	}
	if err := takeAway(y, filepath.Join(folder, "y"), read(t, later(), y.dir, nil), nil, agreed); err != nil {
		t.Fatal(err)
	}
	wantTree(t, "after", folder, tree{"x/c": "mine", "x/node_modules/a.js": "x"})
}

// Of a link only the link goes, and what it leads to is as it was.
func TestALinkIsTakenAwayAlone(t *testing.T) {
	t.Parallel()
	folder, other := t.TempDir(), t.TempDir()
	files := tree{"SKILL.md": "m", "a/b": "b"}
	files.in(t, other)
	place := filepath.Join(folder, "x")
	if err := link.Dir(place, other); err != nil {
		t.Skip(err)
	}
	es, err := entries(folder)
	if err != nil {
		t.Fatal(err)
	}
	e := es["X"]
	if !e.link || e.problem != "" {
		t.Fatalf("%+v", e)
	}
	h := read(t, later(), e.dir, nil)
	if len(h.List) != 2 {
		t.Errorf("through the link: %v", h.List)
	}
	if err := takeAway(e, place, h, nil, h.List); err != nil {
		t.Fatal(err)
	}
	wantTree(t, "the folder", folder, tree{})
	wantTree(t, "what it led to", other, files)
	// A folder in the place of the link, meanwhile, is not taken for one.
	tree{"x/SKILL.md": "m"}.in(t, folder)
	if err := takeAway(e, place, h, nil, h.List); err == nil {
		t.Error("a folder was taken for a link")
	}
	wantTree(t, "the folder in its place", folder, tree{"x/SKILL.md": "m"})
	// Nor an empty one, which the system would let go.
	if err := os.Remove(filepath.Join(place, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if err := takeAway(e, place, h, nil, h.List); err == nil {
		t.Error("an empty folder was taken for a link")
	}
}

func TestThePlacesOfSkills(t *testing.T) {
	t.Parallel()
	folder, gone := t.TempDir(), filepath.Join(t.TempDir(), "gone")
	tree{"x/SKILL.md": "m", "no-main/a": "a", ".trash/a": "a", ".dot/SKILL.md": "m", "synced/u/a/SKILL.md": "m", "manifest.json": "{}", "con.x/SKILL.md": "m"}.in(t, folder)
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(folder, "broken"), gone); err != nil {
		t.Skip(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	es, err := entries(folder)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"X": false, "NO-MAIN": false, "BROKEN": true, "MANIFEST.JSON": true, "CON.X": true}
	if len(es) != len(want) {
		t.Errorf("places %v", es)
	}
	for name, problem := range want {
		if e, ok := es[name]; !ok || (e.problem != "") != problem {
			t.Errorf("%s: %+v, %v", name, e, ok)
		}
	}
	if _, err := entries(gone); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a folder that is not there: %v", err)
	}
}

func TestWhetherAFolderHoldsSkills(t *testing.T) {
	t.Parallel()
	only := tree{"synced/a/b": "x", ".trash/a": "x"}.in(t, t.TempDir())
	for name, c := range map[string]struct {
		dir  string
		want bool
	}{
		"Claude Code's alone": {only, false},
		"none":                {filepath.Join(only, "none"), false},
		"empty":               {t.TempDir(), false},
		"one":                 {tree{"x/SKILL.md": "m"}.in(t, t.TempDir()), true},
	} {
		if got, err := Holds(c.dir); err != nil || got != c.want {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

func TestTheNameOfAZip(t *testing.T) {
	t.Parallel()
	for p, want := range map[string]struct {
		name       string
		isCopy, ok bool
	}{
		"skills/packed/x.zip":                   {"x", false, true},
		"skills/packed/a.b.zip":                 {"a.b", false, true},
		"skills/packed/x.conflict-0123abcd.zip": {"x", true, true},
		"skills/packed/x.txt":                   {"", false, false},
		"skills/packed/.zip":                    {"", false, false},
		"skills/packed/a/x.zip":                 {"", false, false},
		"skills/locked.json":                    {"", false, false},
	} {
		name, isCopy, ok := nameOf(p)
		if ok != want.ok || ok && (name != want.name || isCopy != want.isCopy) {
			t.Errorf("%s: %q %v %v", p, name, isCopy, ok)
		}
	}
	if name, _, ok := nameOf(zipPath("x")); !ok || name != "x" {
		t.Error("a zip's path is not read back")
	}
}

// Nothing of a clone's own is run when git is asked of it (48).
func TestGitIsAskedWithTheClonesProgramsOff(t *testing.T) {
	t.Parallel()
	dir := clone(t, tree{"SKILL.md": "1", ".gitignore": "out/\n"})
	asked := 0
	git := func(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, int, error) {
		asked++
		if line := strings.Join(args, " "); !strings.HasPrefix(line, "-c core.fsmonitor=false -c core.hooksPath="+os.DevNull+" ") {
			t.Errorf("git %s", line)
		}
		return realGit(ctx, dir, stdin, args...)
	}
	r := Reader{Git: git, Now: time.Now}
	h := read(t, r, dir, nil)
	if _, _, err := r.Takes(context.Background(), dir, h.List); err != nil || asked != 2 {
		t.Errorf("asked %d times, %v", asked, err)
	}
}
