package launchers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/launch"
	"github.com/Danielrp551/ruki-station/internal/link"
)

// launcherA and launcherB are two Windows builds of ruki-launch, of two
// versions, made once for the tests as a release makes them.
var launcherA, launcherB string

// TestMain builds the launcher programs; and lets the test binary, started
// as a launcher's program, run until a file appears.
func TestMain(m *testing.M) {
	if stop := os.Getenv("RUKI_LAUNCHERS_TEST_STOP"); stop != "" {
		deadline := time.Now().Add(time.Minute)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(stop); err == nil {
				os.Exit(0)
			}
			time.Sleep(50 * time.Millisecond)
		}
		os.Exit(1)
	}
	dir, err := os.MkdirTemp("", "ruki-launchers-test-")
	if err != nil {
		fmt.Println(err)
		os.Exit(2)
	}
	launcherA, launcherB = filepath.Join(dir, "a", "ruki-launch.exe"), filepath.Join(dir, "b", "ruki-launch.exe")
	for out, version := range map[string]string{launcherA: "a", launcherB: "b"} {
		build := exec.CommandContext(context.Background(), "go", "build", "-trimpath", "-ldflags", "-s -w -X main.version="+version, "-o", out, launchPackage) //nolint:gosec // G204: the module's own package
		build.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
		if b, err := build.CombinedOutput(); err != nil {
			fmt.Printf("building ruki-launch: %v\n%s", err, b)
			os.Exit(2)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// world is a machine as a preview sees it: a home with the default profile
// and work, which links its projects and sessions to the default's; the
// launchers' folder; a scripts folder on the PATH; the launcher program and
// the real one.
type world struct {
	home, dir, scripts, source, program string
}

func newWorld(t *testing.T) world {
	t.Helper()
	base := t.TempDir()
	w := world{home: t.TempDir(), dir: filepath.Join(base, "launchers"), scripts: filepath.Join(base, "scripts"),
		source: filepath.Join(base, "station", "ruki-launch.exe")}
	w.program = filepath.Join(w.home, ".local", "bin", "claude.exe")
	write(t, w.source, read(t, launcherA))
	write(t, w.program, "MZ the real Claude Code")
	write(t, filepath.Join(w.home, ".claude", "settings.json"), "{}")
	w.profile(t, ".claude-work")
	if err := os.MkdirAll(w.scripts, 0o700); err != nil {
		t.Fatal(err)
	}
	return w
}

// profile makes a profile folder whose projects and sessions are links to
// the default profile's.
func (w world) profile(t *testing.T, folder string) {
	t.Helper()
	write(t, filepath.Join(w.home, folder, "settings.json"), "{}")
	for _, name := range checked {
		store := filepath.Join(w.home, ".claude", name)
		if err := os.MkdirAll(store, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := link.Dir(filepath.Join(w.home, folder, name), store); err != nil {
			t.Fatal(err)
		}
	}
}

func (w world) options() Options {
	return Options{Home: w.home, Dir: w.dir, Source: w.source, Program: w.program,
		Searches: []Search{{Label: "new terminals", Dirs: []string{w.scripts}, User: true}},
		Exts:     []string{".com", ".exe", ".bat", ".cmd"}}
}

func twoProfiles() []Profile {
	return []Profile{{ID: "default", Folder: ".claude", Default: true, Launcher: "claude"},
		{ID: "work", Folder: ".claude-work", Launcher: "claude-work"}}
}

// The scripts today's launchers are: each sets or clears the variable and
// starts the real program.
func (w world) scriptsToday(t *testing.T) {
	t.Helper()
	write(t, filepath.Join(w.scripts, "claude.cmd"), "@echo off\r\nset \"CLAUDE_CONFIG_DIR=\"\r\n\"%USERPROFILE%\\.local\\bin\\claude.exe\" %*\r\n")
	write(t, filepath.Join(w.scripts, "claude-work.bat"), "@echo off\r\nset \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\n\"%USERPROFILE%\\.local\\bin\\claude.exe\" %*\r\n")
}

func preview(t *testing.T, ps []Profile, o Options) Plan {
	t.Helper()
	p, err := Preview(ps, o)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func apply(t *testing.T, p Plan) Done {
	t.Helper()
	d, err := Apply(p, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func states(p Plan) string {
	var out []string
	for _, l := range p.Launchers {
		out = append(out, l.Profile.Launcher+":"+string(l.Exe)+"/"+string(l.Launch))
	}
	return strings.Join(out, " ")
}

// A preview says each launcher, what it comes before, and changes nothing;
// Apply makes them; then they are the same, until the program or the
// launcher program changes.
func TestPreviewThenApply(t *testing.T) {
	w := newWorld(t)
	w.scriptsToday(t)
	o := w.options()
	p := preview(t, twoProfiles(), o)
	if len(p.Problems) > 0 || len(p.Kept) > 0 || len(p.Foreign) > 0 || len(p.Extra) > 0 {
		t.Fatalf("a clean preview: %+v", p)
	}
	if got := states(p); got != "claude:new/new claude-work:new/new" {
		t.Errorf("states %s", got)
	}
	if _, err := os.Stat(w.dir); !errors.Is(err, os.ErrNotExist) {
		t.Error("the preview made the folder")
	}
	if want := []string{filepath.Join(w.scripts, "claude.cmd")}; !slices.Equal(p.Launchers[0].Shadows, want) {
		t.Errorf("claude shadows %v", p.Launchers[0].Shadows)
	}
	if want := []string{filepath.Join(w.scripts, "claude-work.bat")}; !slices.Equal(p.Launchers[1].Shadows, want) {
		t.Errorf("claude-work shadows %v", p.Launchers[1].Shadows)
	}
	cmd := filepath.Join(w.scripts, "claude.cmd")
	if want := []string{cmd, cmd, "", ""}; p.UserAt != -1 || len(p.Names) != 2 || !slices.Equal(p.Names[0].Runs[0].Commands, want) {
		t.Errorf("names %+v, user at %d", p.Names, p.UserAt)
	}

	d := apply(t, p)
	if !slices.Equal(d.Exes, []string{"claude", "claude-work"}) || !slices.Equal(d.Launches, []string{"claude", "claude-work"}) || len(d.Removed)+len(d.Running) > 0 {
		t.Errorf("done %+v", d)
	}
	for _, c := range []struct{ name, dir string }{{"claude", ""}, {"claude-work", filepath.Join(w.home, ".claude-work")}} {
		f, err := launch.Read(filepath.Join(w.dir, c.name+launch.Ext))
		if err != nil {
			t.Fatal(err)
		}
		if f.Program != w.program || f.ConfigDir != c.dir || !slices.Equal(f.Unset, Unset) || f.Tool != "claude" {
			t.Errorf("%s.launch: %+v", c.name, f)
		}
		if got := read(t, filepath.Join(w.dir, c.name+".exe")); got != read(t, launcherA) {
			t.Errorf("%s.exe is not the launcher program", c.name)
		}
	}

	// Once made, the folder first in the user PATH: the same, nothing done.
	o.Searches = []Search{{Label: "new terminals", Dirs: []string{"/machine", w.dir, w.scripts}, Fixed: 1, User: true}}
	p = preview(t, twoProfiles(), o)
	if got := states(p); got != "claude:same/same claude-work:same/same" || p.UserAt != 0 {
		t.Errorf("again: %s, user at %d", got, p.UserAt)
	}
	exe := filepath.Join(w.dir, "claude.exe")
	if r := p.Names[0].Runs[0]; !slices.Equal(r.Commands, []string{exe, exe, exe, exe}) || len(r.Before) > 0 {
		t.Errorf("claude runs %+v", r)
	}
	if d := apply(t, p); len(d.Exes)+len(d.Launches)+len(d.Removed) > 0 {
		t.Errorf("an apply with nothing to do did %+v", d)
	}
	o.Searches[0] = Search{Label: "new terminals", Dirs: []string{w.scripts, w.dir}, User: true}
	if p := preview(t, twoProfiles(), o); p.UserAt != 1 {
		t.Errorf("second in the user PATH: %d", p.UserAt)
	}
	// A plain script in the machine PATH stays first: said, and not among
	// what the launcher comes before (found by the independent review).
	machine := t.TempDir()
	write(t, filepath.Join(machine, "claude-work.bat"), read(t, filepath.Join(w.scripts, "claude-work.bat")))
	o.Searches[0] = Search{Label: "new terminals", Dirs: []string{machine, w.dir, w.scripts}, Fixed: 1, User: true}
	p = preview(t, twoProfiles(), o)
	if len(p.Kept) > 0 || len(p.Launchers) != 2 {
		t.Fatalf("kept %+v", p.Kept)
	}
	if r := p.Names[1].Runs[0]; !slices.Equal(r.Before, []string{filepath.Join(machine, "claude-work.bat")}) {
		t.Errorf("claude-work runs %+v", r)
	}
	if want := []string{filepath.Join(w.scripts, "claude-work.bat")}; !slices.Equal(p.Launchers[1].Shadows, want) {
		t.Errorf("claude-work shadows %v", p.Launchers[1].Shadows)
	}

	// Another real program: the .launch changes, the program does not.
	o = w.options()
	other := filepath.Join(w.home, "bin", "claude.exe")
	write(t, other, "MZ another Claude Code")
	o.Program = other
	if got := states(preview(t, twoProfiles(), o)); got != "claude:same/changed claude-work:same/changed" {
		t.Errorf("another program: %s", got)
	}
	// Another launcher program: the program changes; the one it replaces,
	// which nothing runs, is removed.
	write(t, w.source, read(t, launcherB))
	p = preview(t, twoProfiles(), w.options())
	if got := states(p); got != "claude:changed/same claude-work:changed/same" {
		t.Errorf("another launcher program: %s", got)
	}
	d = apply(t, p)
	if !slices.Equal(d.Exes, []string{"claude", "claude-work"}) || len(d.Launches) > 0 || len(d.Removed) != 2 || len(d.Running) > 0 {
		t.Errorf("done %+v", d)
	}
	if read(t, exe) != read(t, launcherB) {
		t.Error("claude.exe is not the new launcher program")
	}
	if entries, _ := os.ReadDir(w.dir); len(entries) != 4 {
		t.Errorf("the folder holds %d files", len(entries))
	}
}

// What a name runs today, in any shell, that a launcher does not take the
// place of is kept, said, and gets no launcher (found by the independent
// review: a script doing more, and the shells' other lookup orders).
func TestPreviewKeepsWhatItDoesNotReplace(t *testing.T) {
	work := []Profile{{ID: "work", Folder: ".claude-work", Launcher: "claude-work"}}
	plain := "set \"CLAUDE_CONFIG_DIR=%USERPROFILE%\\.claude-work\"\r\nclaude.exe %*\r\n"
	node := "@goto #_undefined_# 2>NUL || \"C:\\Program Files\\nodejs\\node.exe\" \"C:\\Scripts\\l.mjs\" %*\r\n"
	for _, c := range []struct {
		name  string
		files map[string]string // in the first folder of the PATH
		later map[string]string // in the second
		kept  string            // the file kept, "later/" for the second folder; "" for none
		shell string
		why   string
	}{
		{"nothing on the PATH", nil, nil, "", "", ""},
		{"a plain script", map[string]string{"claude-work.bat": plain}, nil, "", "", ""},
		{"a Node launcher", map[string]string{"claude-work.cmd": node}, nil, "claude-work.cmd", "cmd", "only sets"},
		{"another folder", map[string]string{"claude-work.bat": strings.Replace(plain, "claude-work", "claude-other", 1)}, nil, "claude-work.bat", "cmd", "only sets"},
		{"a script doing more", map[string]string{"claude-work.bat": "set \"HTTPS_PROXY=http://proxy\"\r\n" + plain}, nil, "claude-work.bat", "cmd", "only sets"},
		{"a PowerShell script", map[string]string{"claude-work.ps1": "& node launcher.mjs @args\r\n"}, nil, "claude-work.ps1", "PowerShell", "not a script a launcher"},
		{"a plain script beside a PowerShell one", map[string]string{"claude-work.cmd": plain, "claude-work.ps1": "& node l.mjs @args\r\n"}, nil, "claude-work.ps1", "PowerShell", "not a script a launcher"},
		{"a PowerShell script before a Node one", map[string]string{"claude-work.ps1": "& node l.mjs @args\r\n"}, map[string]string{"claude-work.cmd": node}, "later/claude-work.cmd", "cmd", "only sets"},
		{"a plain script before a program", map[string]string{"claude-work.bat": plain}, map[string]string{"claude-work.exe": "MZ a program of someone's"}, "later/claude-work.exe", "Git Bash", "not a script a launcher"},
		{"a file of the name itself", map[string]string{"claude-work.bat": plain}, map[string]string{"claude-work": "#!/bin/sh\nnode x\n"}, "later/claude-work", "Git Bash", "not a script a launcher"},
		{"another program", map[string]string{"claude-work.exe": "MZ another program"}, nil, "claude-work.exe", "cmd", "not a script a launcher"},
		{"a program beside a .launch", map[string]string{"claude-work.exe": "MZ another program", "claude-work.launch": "{}"}, nil, "claude-work.exe", "cmd", "not a script a launcher"},
		{"a program beside a .launch that reads", map[string]string{"claude-work.exe": "MZ another program", "claude-work.launch": "@L"}, nil, "claude-work.exe", "cmd", "not a script a launcher"},
		{"a launcher of Ruki's without its .launch", map[string]string{"claude-work.exe": "@A"}, nil, "claude-work.exe", "cmd", "not a script a launcher"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			later := t.TempDir()
			for dir, files := range map[string]map[string]string{w.scripts: c.files, later: c.later} {
				for name, text := range files {
					switch text {
					case "@A":
						text = read(t, launcherA)
					case "@L":
						text = string(must(launch.Encode(launch.File{Format: 1, Tool: "claude", Program: w.program})))
					}
					write(t, filepath.Join(dir, name), text)
				}
			}
			o := w.options()
			o.Searches[0].Dirs = []string{w.scripts, later}
			p := preview(t, work, o)
			if c.kept == "" {
				if len(p.Kept) > 0 || len(p.Launchers) != 1 {
					t.Errorf("kept %+v", p.Kept)
				}
				return
			}
			want := filepath.Join(w.scripts, c.kept)
			if rest, ok := strings.CutPrefix(c.kept, "later/"); ok {
				want = filepath.Join(later, rest)
			}
			if len(p.Kept) != 1 || len(p.Launchers) != 0 || p.Kept[0].Command != want || p.Kept[0].Shell != c.shell || !strings.Contains(p.Kept[0].Why, c.why) {
				t.Fatalf("kept %+v, launchers %+v", p.Kept, p.Launchers)
			}
			if len(p.Names) != 1 || p.Names[0].Name != "claude-work" || len(p.Problems) > 0 {
				t.Errorf("names %+v, problems %v", p.Names, p.Problems)
			}
		})
	}
	// What any search finds counts: this shell's, too.
	w := newWorld(t)
	w.scriptsToday(t)
	o := w.options()
	shell := t.TempDir()
	write(t, filepath.Join(shell, "claude-work.cmd"), node)
	o.Searches = append(o.Searches, Search{Label: "this shell", Dirs: []string{shell, w.scripts}})
	if p := preview(t, twoProfiles(), o); len(p.Kept) != 1 || p.Kept[0].Command != filepath.Join(shell, "claude-work.cmd") || len(p.Launchers) != 1 {
		t.Errorf("this shell's: kept %+v", p.Kept)
	}
	// The real program, and a launcher of Ruki's elsewhere with its .launch,
	// are taken the place of.
	o = w.options()
	o.Searches[0].Dirs = []string{filepath.Dir(w.program), w.scripts}
	other := t.TempDir()
	write(t, filepath.Join(other, "claude-work.exe"), read(t, launcherB))
	write(t, filepath.Join(other, "claude-work.launch"), string(must(launch.Encode(launch.File{Format: 1, Tool: "claude", Program: w.program}))))
	o.Searches = append(o.Searches, Search{Label: "this shell", Dirs: []string{other}})
	p := preview(t, twoProfiles(), o)
	if len(p.Kept) > 0 || len(p.Launchers) != 2 {
		t.Fatalf("kept %+v", p.Kept)
	}
	if want := []string{filepath.Join(w.scripts, "claude-work.bat"), filepath.Join(other, "claude-work.exe")}; !slices.Equal(p.Launchers[1].Shadows, want) {
		t.Errorf("shadows %v", p.Launchers[1].Shadows)
	}
	if len(p.Launchers[0].Shadows) > 0 {
		t.Errorf("claude shadows %v: the real program, first, runs in every shell", p.Launchers[0].Shadows)
	}
	// A launcher made before, for a name kept now, is said as extra: it
	// still runs first.
	w = newWorld(t)
	apply(t, preview(t, twoProfiles(), w.options()))
	write(t, filepath.Join(w.scripts, "claude-work.cmd"), node)
	p = preview(t, twoProfiles(), w.options())
	if len(p.Kept) != 1 || !slices.Equal(p.Extra, []string{"claude-work"}) {
		t.Errorf("kept %+v, extra %v", p.Kept, p.Extra)
	}
}

// What would start a profile other than as declared keeps Apply from
// changing anything, each said.
func TestPreviewSaysWhatKeepsApplyFromChangingAnything(t *testing.T) {
	w := newWorld(t)
	// A profile with projects of its own, one with none, one whose folder is
	// gone, one whose projects link is broken, two with one launcher's name;
	// and one not started yet, no settings, its links right.
	write(t, filepath.Join(w.home, ".claude-own", "settings.json"), "{}")
	if err := os.MkdirAll(filepath.Join(w.home, ".claude-own", "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(w.home, ".claude-own", "sessions"), filepath.Join(w.home, ".claude", "sessions")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(w.home, ".claude-none", "settings.json"), "{}")
	if err := os.MkdirAll(filepath.Join(w.home, ".claude-broken"), 0o700); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(w.home, ".claude-broken", "projects"), gone); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	// Skills of work's own, which no other profile has: no launcher's
	// concern, only projects and sessions are.
	if err := os.MkdirAll(filepath.Join(w.home, ".claude-work", "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	w.profile(t, ".claude-a")
	w.profile(t, ".claude-b")
	w.profile(t, ".claude-fresh")
	if err := os.Remove(filepath.Join(w.home, ".claude-fresh", "settings.json")); err != nil {
		t.Fatal(err)
	}
	ps := append(twoProfiles(),
		Profile{ID: "own", Folder: ".claude-own", Launcher: "claude-own"},
		Profile{ID: "none", Folder: ".claude-none", Launcher: "claude-none"},
		Profile{ID: "gone", Folder: ".claude-gone", Launcher: "claude-gone"},
		Profile{ID: "broken", Folder: ".claude-broken", Launcher: "claude-broken"},
		Profile{ID: "a", Folder: ".claude-a", Launcher: "claude-ab"},
		Profile{ID: "b", Folder: ".claude-b", Launcher: "Claude-AB"},
		Profile{ID: "fresh", Folder: ".claude-fresh", Launcher: "claude-fresh"},
		Profile{ID: "bad", Problem: "profiles/bad/profile.json names no launcher"})
	p := preview(t, ps, w.options())
	for _, want := range []string{
		"own: its projects is ",
		"none: it has no projects folder",
		"gone: its folder " + filepath.Join(w.home, ".claude-gone") + " is not there",
		"broken: its projects is a link to a folder that is gone",
		"a: its launcher's name claude-ab is another profile's too",
		"b: its launcher's name Claude-AB is another profile's too",
		"bad: profiles/bad/profile.json names no launcher",
	} {
		if !slices.ContainsFunc(p.Problems, func(s string) bool { return strings.Contains(s, want) }) {
			t.Errorf("no problem %q in %v", want, p.Problems)
		}
	}
	if len(p.Problems) != 7 || states(p) != "claude:new/new claude-work:new/new claude-fresh:new/new" {
		t.Errorf("problems %v, launchers %s", p.Problems, states(p))
	}
	if _, err := Apply(p, time.Now()); !errors.Is(err, ErrProblems) {
		t.Errorf("apply with problems: %v", err)
	}
	if _, err := os.Stat(w.dir); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused apply made the folder")
	}

	// The launcher program and the real one.
	for _, c := range []struct {
		name string
		set  func(o *Options)
		want string
	}{
		{"no launcher program", func(o *Options) { o.Source = filepath.Join(w.home, "absent.exe") }, "the launcher program"},
		{"a launcher program that is no program", func(o *Options) {
			o.Source = filepath.Join(w.home, "text.exe")
			write(t, o.Source, "not a program")
		}, "is not a Windows build of ruki-launch"},
		{"a launcher program that is another program", func(o *Options) {
			o.Source = filepath.Join(w.home, "other.exe")
			write(t, o.Source, "MZ another program")
		}, "is not a Windows build of ruki-launch"},
		{"no real program", func(o *Options) { o.Program = filepath.Join(w.home, "absent", "claude.exe") }, "the real Claude Code: the program"},
		{"a real program that is the launcher", func(o *Options) {
			o.Program = filepath.Join(w.home, "copy", "claude.exe")
			write(t, o.Program, read(t, launcherA))
		}, "is this launcher, or a copy of it"},
		{"a real program that is another launcher", func(o *Options) {
			o.Program = filepath.Join(w.home, "copy", "claude.exe")
			write(t, o.Program, read(t, launcherB))
		}, "is a launcher, a build of ruki-launch"},
		{"a real program that is a script", func(o *Options) {
			o.Program = filepath.Join(w.home, "copy", "claude.cmd")
			write(t, o.Program, "MZ")
		}, "is not an .exe"},
		{"a real program in the launchers' folder", func(o *Options) {
			o.Program = filepath.Join(o.Dir, "claude-real.exe")
			write(t, o.Program, "MZ the real one, moved")
		}, "is in the launchers' folder"},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := w.options()
			o.Dir = filepath.Join(t.TempDir(), "launchers")
			c.set(&o)
			p := preview(t, twoProfiles(), o)
			if !slices.ContainsFunc(p.Problems, func(s string) bool { return strings.Contains(s, c.want) }) {
				t.Errorf("no problem %q in %v", c.want, p.Problems)
			}
			if _, err := Apply(p, time.Now()); !errors.Is(err, ErrProblems) {
				t.Errorf("apply: %v", err)
			}
		})
	}
}

// The folder holds Ruki's launchers alone, told by what they are: anything
// else is said and refused, never touched; leftovers are removed, and
// launchers no profile gets are left as they are.
func TestTheFolderHoldsOnlyLaunchers(t *testing.T) {
	w := newWorld(t)
	apply(t, preview(t, twoProfiles(), w.options()))
	write(t, filepath.Join(w.dir, LockName), "")
	aside := "claude.exe.old-20261211T000000.000000000Z"
	for name, text := range map[string]string{
		"notes.txt":     "mine",
		"tool.exe":      "MZ a program of mine",
		"broken.launch": "{",
		aside:           "MZ a program of mine, named as an aside",
	} {
		write(t, filepath.Join(w.dir, name), text)
	}
	for _, sub := range []string{"sub", "claude.exe.new-20261211T000000.000000000Z", ".tmp-folder"} {
		if err := os.Mkdir(filepath.Join(w.dir, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	before := listing(t, w.dir)
	p := preview(t, twoProfiles(), w.options())
	if len(p.Foreign) != 7 || len(p.Problems) != 1 || !strings.Contains(p.Problems[0], "files Ruki did not make") {
		t.Fatalf("foreign %v, problems %v", p.Foreign, p.Problems)
	}
	if _, err := Apply(p, time.Now()); !errors.Is(err, ErrProblems) {
		t.Errorf("apply: %v", err)
	}
	if after := listing(t, w.dir); after != before {
		t.Errorf("a refused apply changed the folder:\n%s\n%s", before, after)
	}
	for _, name := range []string{"notes.txt", "tool.exe", "broken.launch", aside, "sub", "claude.exe.new-20261211T000000.000000000Z", ".tmp-folder"} {
		if err := os.RemoveAll(filepath.Join(w.dir, name)); err != nil {
			t.Fatal(err)
		}
	}

	// Another program over a launcher, beside its .launch: foreign, and
	// never moved aside (found by the independent review).
	launcher := read(t, filepath.Join(w.dir, "claude-work.exe"))
	write(t, filepath.Join(w.dir, "claude-work.exe"), "MZ a program of mine")
	p = preview(t, twoProfiles(), w.options())
	if len(p.Foreign) != 1 || !strings.Contains(p.Foreign[0], "claude-work.exe") {
		t.Fatalf("foreign %v", p.Foreign)
	}
	if _, err := Apply(p, time.Now()); !errors.Is(err, ErrProblems) || read(t, filepath.Join(w.dir, "claude-work.exe")) != "MZ a program of mine" {
		t.Errorf("apply: %v", err)
	}
	write(t, filepath.Join(w.dir, "claude-work.exe"), launcher)

	// A launcher no profile gets, one of another release whose .launch a
	// stopped write did not make, and leftovers.
	write(t, filepath.Join(w.dir, "old.exe"), read(t, launcherB))
	write(t, filepath.Join(w.dir, "old.launch"), string(must(launch.Encode(launch.File{Format: 1, Tool: "claude", Program: w.program}))))
	write(t, filepath.Join(w.dir, "half.exe"), read(t, launcherB))
	aside = filepath.Join(w.dir, aside)
	staged := filepath.Join(w.dir, "claude.exe.new-20261211T000000.000000000Z")
	temp := filepath.Join(w.dir, ".tmp-123")
	write(t, aside, read(t, launcherB))
	write(t, staged, read(t, launcherA))
	write(t, temp, "MZ")
	p = preview(t, twoProfiles(), w.options())
	if len(p.Problems) > 0 || !slices.Equal(p.Extra, []string{"half", "old"}) || len(p.Leftovers) != 3 {
		t.Fatalf("problems %v, extra %v, leftovers %v", p.Problems, p.Extra, p.Leftovers)
	}
	d := apply(t, p)
	slices.Sort(d.Removed)
	if want := []string{temp, staged, aside}; !slices.Equal(d.Removed, want) {
		t.Errorf("removed %v, want %v", d.Removed, want)
	}
	for _, name := range []string{"old.exe", "old.launch", "half.exe", LockName} {
		if _, err := os.Stat(filepath.Join(w.dir, name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A file named as an aside that comes after the preview, and is no
	// launcher, is not removed.
	p = preview(t, twoProfiles(), w.options())
	mine := filepath.Join(w.dir, "claude.exe.old-20261212T000000.000000000Z")
	write(t, mine, "MZ mine")
	if d := apply(t, p); len(d.Removed) > 0 || read(t, mine) != "MZ mine" {
		t.Errorf("done %+v", d)
	}
	if err := os.Remove(mine); err != nil {
		t.Fatal(err)
	}
	// A write stopped before its .launch, of another release, with the
	// folder first on the PATH: Ruki's, finished, not kept.
	if err := os.Remove(filepath.Join(w.dir, "claude-work"+launch.Ext)); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(w.dir, "claude-work.exe"), read(t, launcherB))
	o := w.options()
	o.Searches[0].Dirs = []string{w.dir, w.scripts}
	p = preview(t, twoProfiles(), o)
	if len(p.Kept) > 0 || len(p.Foreign) > 0 || states(p) != "claude:same/same claude-work:changed/new" {
		t.Errorf("kept %+v, foreign %v, %s", p.Kept, p.Foreign, states(p))
	}
	apply(t, p)
	if read(t, filepath.Join(w.dir, "claude-work.exe")) != read(t, launcherA) {
		t.Error("the launcher of another release was not replaced")
	}
}

// Apply changes nothing when the launcher program is not the one previewed;
// stops at the first write it cannot make, leaving each launcher whole; and
// writes a launcher's program before its .launch (design 33, L10).
func TestApplyStopsBeforeAnythingHalfMade(t *testing.T) {
	w := newWorld(t)
	p := preview(t, twoProfiles(), w.options())
	write(t, w.source, read(t, launcherB))
	if _, err := Apply(p, time.Now()); err == nil || !strings.Contains(err.Error(), "changed since the preview") {
		t.Errorf("a changed launcher program: %v", err)
	}
	if _, err := os.Stat(w.dir); !errors.Is(err, os.ErrNotExist) {
		t.Error("the folder was made")
	}
	apply(t, preview(t, twoProfiles(), w.options()))
	write(t, w.source, read(t, launcherA))
	p = preview(t, twoProfiles(), w.options())
	now := time.Date(2026, 12, 11, 1, 2, 3, 4, time.UTC)
	// A write beside claude-work.exe already there under the name it takes.
	taken := filepath.Join(w.dir, "claude-work.exe.new-20261211T010203.000000004Z")
	write(t, taken, read(t, launcherA))
	d, err := Apply(p, now)
	if err == nil || !slices.Equal(d.Exes, []string{"claude"}) {
		t.Fatalf("done %+v, %v", d, err)
	}
	for name, want := range map[string]string{"claude.exe": launcherA, "claude-work.exe": launcherB} {
		if read(t, filepath.Join(w.dir, name)) != read(t, want) {
			t.Errorf("%s is not %s", name, want)
		}
	}
	// The next apply finishes, and takes the leftovers away.
	d = apply(t, preview(t, twoProfiles(), w.options()))
	if !slices.Equal(d.Exes, []string{"claude-work"}) || len(d.Removed) != 3 {
		t.Errorf("done %+v", d)
	}

	// The program first: a .launch that cannot be written stops Apply after
	// its program is in place.
	w = newWorld(t)
	p = preview(t, twoProfiles(), w.options())
	if err := os.MkdirAll(filepath.Join(w.dir, "claude"+launch.Ext), 0o700); err != nil {
		t.Fatal(err)
	}
	d, err = Apply(p, time.Now())
	if err == nil || !slices.Equal(d.Exes, []string{"claude"}) || len(d.Launches) > 0 {
		t.Errorf("done %+v, %v", d, err)
	}
}

// When the new program cannot be put in place, the old one is put back; if
// that fails too, the error says where it is, and the next Apply makes the
// launcher (found by the independent review).
func TestApplyPutsTheOldLauncherBack(t *testing.T) {
	w := newWorld(t)
	one := twoProfiles()[:1]
	apply(t, preview(t, one, w.options()))
	exe := filepath.Join(w.dir, "claude.exe")
	old := rename
	t.Cleanup(func() { rename = old })
	fails := map[int]bool{}
	calls := 0
	rename = func(from, to string) error {
		calls++
		if fails[calls] {
			return errors.New("refused")
		}
		return old(from, to)
	}
	write(t, w.source, read(t, launcherB))
	fails[2] = true
	_, err := Apply(preview(t, one, w.options()), time.Now())
	if err == nil || !strings.Contains(err.Error(), "the launcher it replaces is back") || read(t, exe) != read(t, launcherA) {
		t.Errorf("put back: %v", err)
	}
	calls, fails = 0, map[int]bool{2: true, 3: true}
	_, err = Apply(preview(t, one, w.options()), time.Now())
	if err == nil || !strings.Contains(err.Error(), "could not be put back") || !strings.Contains(err.Error(), "claude.exe.old-") {
		t.Errorf("not put back: %v", err)
	}
	if _, err := os.Stat(exe); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("claude.exe: %v", err)
	}
	calls, fails = 0, map[int]bool{}
	p := preview(t, one, w.options())
	if got := states(p); got != "claude:new/same" || len(p.Leftovers) != 1 {
		t.Errorf("%s, leftovers %v", got, p.Leftovers)
	}
	if d := apply(t, p); len(d.Removed) != 1 || read(t, exe) != read(t, launcherB) {
		t.Errorf("done %+v", d)
	}
	// One that is no launcher's, put there after the preview, is not moved.
	write(t, w.source, read(t, launcherA))
	p = preview(t, one, w.options())
	write(t, exe, "MZ mine")
	if _, err := Apply(p, time.Now()); err == nil || !strings.Contains(err.Error(), "no build of ruki-launch") || read(t, exe) != "MZ mine" {
		t.Errorf("another program: %v", err)
	}
}

// What the tests run as launchers is what a release builds, and the
// package the builds are told by is the module's own.
func TestTheLauncherProgramIsToldByItsBuild(t *testing.T) {
	for path, want := range map[string]bool{launcherA: true, launcherB: true, os.Args[0]: false} {
		if IsLauncher(path) != want {
			t.Errorf("%s: %v", path, !want)
		}
	}
	other := filepath.Join(t.TempDir(), "x.exe")
	write(t, other, "MZ")
	if IsLauncher(other) || IsLauncher(filepath.Join(t.TempDir(), "absent.exe")) {
		t.Error("no program is a launcher")
	}
	mod := read(t, filepath.Join("..", "..", "go.mod"))
	if module, _, _ := strings.Cut(strings.TrimPrefix(mod, "module "), "\n"); launchPackage != strings.TrimSpace(module)+"/cmd/ruki-launch" {
		t.Errorf("the module is %q", module)
	}
}

func listing(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	for _, e := range entries {
		info, _ := e.Info()
		b.WriteString(e.Name())
		if info != nil {
			b.WriteString(" " + info.ModTime().String())
		}
		b.WriteString("\n")
	}
	return b.String()
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
