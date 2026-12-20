package profiles

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/proc"
)

func mkdir(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func mklink(t *testing.T, path, target string) {
	t.Helper()
	if err := link.Dir(path, target); err != nil {
		t.Fatal(err)
	}
}

// gone makes path a link to a folder that is then removed.
func gone(t *testing.T, path string) {
	t.Helper()
	target := mkdir(t, filepath.Join(t.TempDir(), "soon-gone"))
	mklink(t, path, target)
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
}

func realPath(t *testing.T, path string) string {
	t.Helper()
	r, err := claudestate.RealPath(path)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(r)
}

// The layout read says, for each declared profile, what each shared folder
// is against the machine's store, its declared links against their
// declaration, its broken links, the links inside the projects folders, and
// the Claude Code programs running; it changes nothing.
func TestReadSaysHowEachProfileStands(t *testing.T) {
	old := running
	t.Cleanup(func() { running = old })
	running = func() int { return 3 }
	home := t.TempDir()
	def, work, codex := filepath.Join(home, ".claude"), filepath.Join(home, ".claude-work"), filepath.Join(home, ".claude-codex")
	for _, p := range []string{def, work, codex} {
		write(t, filepath.Join(p, "settings.json"), "{}")
	}
	// projects: a store apart, every profile linked to it. sessions: the
	// default's own folder, the others linked to it. file-history: the
	// default's own, work's own, codex's linked to work's, which most use.
	// tasks: the default's own, work's linked to it, codex's elsewhere.
	store := mkdir(t, filepath.Join(home, ".claude-shared", "projects"))
	for _, p := range []string{def, work, codex} {
		mklink(t, filepath.Join(p, "projects"), store)
	}
	sessions := mkdir(t, filepath.Join(def, "sessions"))
	mklink(t, filepath.Join(work, "sessions"), sessions)
	mklink(t, filepath.Join(codex, "sessions"), sessions)
	history := mkdir(t, filepath.Join(def, "file-history"))
	write(t, filepath.Join(history, "a", "one"), "12345")
	write(t, filepath.Join(history, "two"), "12")
	workHistory := mkdir(t, filepath.Join(work, "file-history"))
	write(t, filepath.Join(workHistory, "three"), "1")
	mklink(t, filepath.Join(codex, "file-history"), workHistory)
	tasks := mkdir(t, filepath.Join(def, "tasks"))
	mklink(t, filepath.Join(work, "tasks"), tasks)
	mklink(t, filepath.Join(codex, "tasks"), mkdir(t, filepath.Join(home, "other-tasks")))
	// work: a broken session-env, shell-snapshots that is a file.
	gone(t, filepath.Join(work, "session-env"))
	write(t, filepath.Join(work, "shell-snapshots"), "a file")
	// codex: declared links in each state, a broken link of its own, and
	// one that works.
	agents := mkdir(t, filepath.Join(def, "agents"))
	mklink(t, filepath.Join(codex, "agents"), agents)
	mklink(t, filepath.Join(codex, "elsewhere"), mkdir(t, filepath.Join(home, "x")))
	mkdir(t, filepath.Join(codex, "plain"))
	gone(t, filepath.Join(codex, "gone"))
	gone(t, filepath.Join(codex, "old-thing"))
	mklink(t, filepath.Join(codex, "working"), mkdir(t, filepath.Join(home, "w")))
	mklink(t, filepath.Join(codex, "rel"), filepath.Join(home, "x"))
	// chain: its projects is a link to the default's, itself a link to the
	// store.
	chain := filepath.Join(home, ".claude-chain")
	write(t, filepath.Join(chain, "settings.json"), "{}")
	mklink(t, filepath.Join(chain, "projects"), filepath.Join(def, "projects"))
	// Links inside projects: one to a folder, one to a folder gone, a
	// memory folder of its own, a link two levels down.
	memory := mkdir(t, filepath.Join(home, ".claude-shared-memory"))
	mkdir(t, filepath.Join(store, "k1"))
	mklink(t, filepath.Join(store, "k1", "memory"), memory)
	mkdir(t, filepath.Join(store, "k2"))
	gone(t, filepath.Join(store, "k2", "memory"))
	mkdir(t, filepath.Join(store, "k3", "memory"))
	mkdir(t, filepath.Join(store, "k4", "memory", "deeper"))
	mklink(t, filepath.Join(store, "k4", "memory", "deeper", "memory"), memory)

	token := func(p string) string {
		s, _ := aiconfig.Tokenize(p, home)
		return s
	}
	declared := []Profile{
		{ID: "codex", Folder: ".claude-codex", Launcher: "claude-codex", Shared: []string{"projects", "sessions"},
			Links: map[string]string{"agents": token(agents), "elsewhere": token(filepath.Join(home, "y")), "plain": token(filepath.Join(home, "p")),
				"gone": token(filepath.Join(home, "g")), "absent": token(filepath.Join(home, "a")), "rel": filepath.Join("..", "x")},
			LinksInConflict: []string{"c"}},
		{ID: "default", Folder: ".claude", Default: true, Launcher: "claude", Shared: []string{"projects"}},
		{ID: "gone", Folder: ".claude-gone", Launcher: "claude-gone", Problem: "a problem said"},
		{ID: "work", Folder: ".claude-work", Launcher: "claude-work", Shared: []string{"projects", "sessions"}},
		{ID: "chain", Folder: ".claude-chain", Launcher: "claude-chain", Shared: []string{"projects"}},
	}
	l, err := Read(home, declared)
	if err != nil {
		t.Fatal(err)
	}
	if l.Running != 3 || l.Home != home || len(l.Profiles) != 5 {
		t.Fatalf("layout %+v", l)
	}
	stores := map[string]string{}
	for _, s := range l.Stores {
		stores[s.Name] = s.Folder
	}
	if stores["projects"] != realPath(t, store) || stores["sessions"] != realPath(t, sessions) || stores["file-history"] != realPath(t, workHistory) || stores["tasks"] != realPath(t, tasks) || stores["skills"] != "" {
		t.Errorf("stores %v", stores)
	}
	kinds := func(s State) map[string]Shared {
		out := map[string]Shared{}
		for _, sh := range s.Shared {
			out[sh.Name] = sh
		}
		return out
	}
	c, d, g, w := l.Profiles[0], l.Profiles[1], l.Profiles[2], l.Profiles[3]
	for name, want := range map[string]Shared{
		"projects":     {Name: "projects", Declared: true, Kind: Linked, Real: realPath(t, store)},
		"sessions":     {Name: "sessions", Declared: true, Kind: Linked, Real: realPath(t, sessions)},
		"file-history": {Name: "file-history", Kind: Linked, Real: realPath(t, workHistory)},
		"tasks":        {Name: "tasks", Kind: Elsewhere, Real: realPath(t, filepath.Join(home, "other-tasks"))},
		"skills":       {Name: "skills", Kind: Missing},
	} {
		if got := kinds(c)[name]; got != want {
			t.Errorf("codex %s: %+v, want %+v", name, got, want)
		}
	}
	for name, want := range map[string]Shared{
		"projects":     {Name: "projects", Declared: true, Kind: Linked, Real: realPath(t, store)},
		"sessions":     {Name: "sessions", Kind: TheStore, Real: realPath(t, sessions)},
		"file-history": {Name: "file-history", Kind: Own, Real: realPath(t, history), Files: 2, Bytes: 7},
		"tasks":        {Name: "tasks", Kind: TheStore, Real: realPath(t, tasks)},
	} {
		if got := kinds(d)[name]; got != want {
			t.Errorf("default %s: %+v, want %+v", name, got, want)
		}
	}
	for name, want := range map[string]Shared{
		"file-history":    {Name: "file-history", Kind: TheStore, Real: realPath(t, workHistory)},
		"tasks":           {Name: "tasks", Kind: Linked, Real: realPath(t, tasks)},
		"session-env":     {Name: "session-env", Kind: Gone},
		"shell-snapshots": {Name: "shell-snapshots", Kind: NotAFolder, Real: realPath(t, filepath.Join(work, "shell-snapshots"))},
	} {
		if got := kinds(w)[name]; got != want {
			t.Errorf("work %s: %+v, want %+v", name, got, want)
		}
	}
	if g.Exists || g.Problem != "a problem said" || len(g.Shared) != 0 || g.Path != filepath.Join(home, ".claude-gone") {
		t.Errorf("a profile whose folder is gone: %+v", g)
	}
	links := map[string]Link{}
	for _, k := range c.Links {
		links[k.Name] = k
	}
	for name, kind := range map[string]string{"agents": AsDeclared, "elsewhere": Other, "plain": NotALink, "gone": Gone, "absent": Missing, "c": InConflict, "rel": AsDeclared} {
		if links[name].Kind != kind {
			t.Errorf("link %s: %+v, want %s", name, links[name], kind)
		}
	}
	if links["agents"].Have != realPath(t, agents) || links["agents"].Want != agents || links["elsewhere"].Have != realPath(t, filepath.Join(home, "x")) {
		t.Errorf("links %+v", links)
	}
	if !slices.Equal(c.Broken, []string{filepath.Join(codex, "old-thing")}) {
		t.Errorf("broken %v", c.Broken)
	}
	if len(l.Nested) != 2 || l.Nested[0].Path != filepath.Join(realPath(t, store), "k1", "memory") || l.Nested[0].Gone ||
		!l.Nested[1].Gone || l.Nested[1].Path != filepath.Join(realPath(t, store), "k2", "memory") {
		t.Errorf("nested %+v", l.Nested)
	}
	// A link to the store through another profile's link is said so: the
	// one it leads through, replaced, would break it (found by the
	// independent review).
	if sh := kinds(l.Profiles[4])["projects"]; sh.Kind != Linked || sh.Via != filepath.Join(def, "projects") || sh.Real != realPath(t, store) {
		t.Errorf("chain projects: %+v", sh)
	}
	if kinds(c)["projects"].Via != "" {
		t.Error("a direct link said through another")
	}
	if _, err := Read(filepath.Join(home, "absent"), declared); err == nil {
		t.Error("an absent home read")
	}
}

// The Claude Code programs counted are those named claude.exe (claude
// elsewhere) whose parent is not one: the default profile's launcher, named
// claude.exe, and the program it starts count once.
func TestCountCountsEachClaudeCodeOnce(t *testing.T) {
	snap := proc.Snapshot{
		{PID: 1, Name: "explorer.exe"},
		{PID: 2, PPID: 1, Name: "warp.exe"},
		{PID: 10, PPID: 2, Name: "claude.exe"},       // a launcher named claude.exe
		{PID: 11, PPID: 10, Name: "claude.exe"},      // the program it started
		{PID: 20, PPID: 2, Name: "claude-work.exe"},  // a work launcher
		{PID: 21, PPID: 20, Name: "CLAUDE.EXE"},      // its program
		{PID: 30, PPID: 2, Name: "claude.exe"},       // started directly
		{PID: 40, PPID: 99, Name: "claude"},          // elsewhere, its parent gone
		{PID: 50, PPID: 2, Name: "node.exe"},         // through Node: not seen
		{PID: 60, PPID: 2, Name: "claude.exe.old.1"}, // not the name
	}
	image := func(pid int) (string, error) { return "", errors.New("not read") }
	if n := count(snap, image); n != 4 {
		t.Errorf("counted %d, want 4", n)
	}
	if n := count(nil, image); n != 0 {
		t.Errorf("none counted %d", n)
	}
	// The desktop application's program is no Claude Code, and an editor's is.
	image = func(pid int) (string, error) {
		switch pid {
		case 10:
			return `C:\Program Files\WindowsApps\Claude_1.2.3.0_x64__abc\app\Claude.exe`, nil
		case 30:
			return `C:\Users\u\.vscode\extensions\anthropic.claude-code\claude.exe`, nil
		}
		return "", errors.New("not read")
	}
	if n := count(snap, image); n != 4 { // its own, 11, counts too
		t.Errorf("counted %d with the desktop application open, want 4", n)
	}
	desktop := proc.Snapshot{{PID: 10, PPID: 2, Name: "claude.exe"}, {PID: 11, PPID: 10, Name: "claude.exe"}}
	if n := count(desktop, func(int) (string, error) {
		return `C:\Program Files\WindowsApps\Claude_1.2.3.0_x64__abc\app\Claude.exe`, nil
	}); n != 0 {
		t.Errorf("counted %d with the desktop application alone, want 0", n)
	}
}
